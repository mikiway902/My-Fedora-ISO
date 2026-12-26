"""Run cold, serialized model probes via the internal dispatcher."""
import argparse
import json
import os
import statistics
import subprocess
import sys
import threading
import time
import urllib.request
from pathlib import Path

import backend
import capacity
from gateway import CONFIG


def sample(stop, values, cuda):
    while not stop.is_set():
        for path in Path("/sys/fs/cgroup").glob(
                f"**/ai-model@{values['model']}.service/memory.peak"):
            try:
                values["peak_ram_mib"] = max(values["peak_ram_mib"], int(path.read_text()) // 2**20)
            except (OSError, ValueError):
                pass
        if cuda:
            try:
                values["gpu_used_mib"] = max(values.get("gpu_used_mib", 0), capacity.gpu("used"))
            except (OSError, ValueError, subprocess.SubprocessError):
                pass
        stop.wait(0.25)


def probe(name, count, threads):
    data = {"messages": [{"role": "user", "content": "Count from one to one hundred. /no_think"}],
            "model": name, "temperature": 0, "max_tokens": count, "stream": True,
            "stream_options": {"include_usage": True}}
    req = urllib.request.Request("http://127.0.0.1:18089/benchmark", json.dumps(data).encode(),
        {"Authorization": "Bearer " + (CONFIG / "internal").read_text(),
         "Content-Type": "application/json", "X-Threads": str(threads)})
    values = {"model": name, "peak_ram_mib": 0}
    stop = threading.Event()
    sampler = threading.Thread(target=sample, args=(stop, values, backend.mode() == "cuda"), daemon=True)
    sampler.start()
    start = time.monotonic()
    first = tokens = None
    finished = False
    try:
        http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with http.open(req, timeout=930) as response:
            for line in response:
                if not line.startswith(b"data:"):
                    continue
                chunk = line[5:].strip()
                if chunk == b"[DONE]":
                    finished = True
                    break
                msg = json.loads(chunk)
                tokens = (msg.get("usage") or {}).get("completion_tokens") or tokens
                for choice in msg.get("choices", []):
                    delta = choice.get("delta", {})
                    if delta.get("content") or delta.get("reasoning_content"):
                        first = first or time.monotonic()
        end = time.monotonic()
        if not first or not finished:
            raise RuntimeError("Incomplete SSE response")
        values.update(json.loads(capacity.PLAN.read_bytes()))
        values.update(ttft_s=round(first - start, 3), total_s=round(end - start, 3),
                      tokens=tokens, tokens_s=round((tokens - 1) / max(end - first, 0.001), 2)
                      if tokens and tokens > 1 else None)
        return values
    finally:
        stop.set()
        sampler.join()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("models", nargs="*")
    parser.add_argument("--tokens", type=int, default=64)
    parser.add_argument("--tune", action="store_true", help="compare and save llama.cpp CPU thread counts")
    args = parser.parse_args()
    mode = backend.mode()
    profiles = backend.profiles(mode)
    ready = backend.ready_names(profiles, mode)
    if not ready or not set(args.models) <= ready or not 8 <= args.tokens <= 512:
        parser.error("Choose prepared models and 8 to 512 tokens")
    failures = 0
    for name in args.models or sorted(ready):
        tune = args.tune and profiles[name]["engine"] in ("llama", "llama-cpu")
        n = len(os.sched_getaffinity(0))
        choices = sorted({max(1, n // 2), n}) if tune else [0]
        scores = {}
        for threads in choices:
            try:
                runs = []
                for _ in range(2 if tune else 1):
                    result = probe(name, args.tokens, threads)
                    print(json.dumps(result), flush=True)
                    if result["tokens_s"]:
                        runs.append(result["tokens_s"])
                if runs:
                    scores[threads] = statistics.mean(runs)
            except (OSError, ValueError, RuntimeError) as error:
                print(name, error, file=sys.stderr)
                failures += 1
        if tune and scores:
            best = max(scores, key=scores.get)
            target = capacity.TUNING / mode / name
            target.parent.mkdir(mode=0o755, parents=True, exist_ok=True)
            tmp = target.with_suffix(".tmp")
            tmp.write_text(str(best))
            tmp.chmod(0o644)
            tmp.replace(target)
            print(json.dumps({"model": name, "selected_threads": best}))
    return bool(failures)


if __name__ == "__main__":
    sys.exit(main())
