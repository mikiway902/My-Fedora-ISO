"""Run cold, serialized model probes via the internal dispatcher."""
import argparse
import json
import os
import random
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


def prompt(size):
    task = "Count from one to one hundred."
    if not size:
        return task + " /no_think", None
    # Each space-prefixed word is a single Qwen4 token. Avoid repeated pages
    # which can greatly inflate speculative decoding and cache hit rates.
    rng = random.Random(4060)
    words = "blue red green table book train road bird cat house tree rain cloud water dog music".split()
    filler = rng.choices(words, k=size)
    code = "71928463"
    filler.insert(size // 3, f"\nThe verification code is {code}.\n")
    return ("Read these records.\n" + " ".join(filler)
            + "\nPrint the eight-digit verification code first. Then " + task.lower()), code


def probe(name, count, threads, prompt_tokens=0):
    text, code = prompt(prompt_tokens)
    data = {"messages": [{"role": "user", "content": text}],
            "model": name, "temperature": 0, "max_tokens": count, "stream": True,
            "stream_options": {"include_usage": True}}
    if code:
        data["reasoning_effort"] = "none"
    req = urllib.request.Request("http://127.0.0.1:18089/benchmark", json.dumps(data).encode(),
        {"Authorization": "Bearer " + (CONFIG / "internal").read_text(),
         "Content-Type": "application/json", "X-Threads": str(threads)})
    values = {"model": name, "peak_ram_mib": 0}
    stop = threading.Event()
    sampler = threading.Thread(target=sample, args=(stop, values, backend.mode() == "cuda"), daemon=True)
    sampler.start()
    start = time.monotonic()
    first = tokens = received = None
    answer = []
    finished = False
    try:
        http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with http.open(req, timeout=3630) as response:
            for line in response:
                if not line.startswith(b"data:"):
                    continue
                chunk = line[5:].strip()
                if chunk == b"[DONE]":
                    finished = True
                    break
                msg = json.loads(chunk)
                usage = msg.get("usage") or {}
                tokens = usage.get("completion_tokens") or tokens
                received = usage.get("prompt_tokens") or received
                for choice in msg.get("choices", []):
                    delta = choice.get("delta", {})
                    answer.append(delta.get("content") or "")
                    if delta.get("content") or delta.get("reasoning_content") or delta.get("reasoning"):
                        first = first or time.monotonic()
        end = time.monotonic()
        if not first or not finished:
            raise RuntimeError("Incomplete SSE response")
        values.update(json.loads(capacity.PLAN.read_bytes()))
        if code:
            values.update(requested_prompt_tokens=prompt_tokens, prompt_tokens=received,
                          retrieved=code in "".join(answer),
                          full_prompt=bool(received and received >= prompt_tokens))
        values.update(ttft_s=round(first - start, 3), total_s=round(end - start, 3),
                      tokens=tokens, tokens_s=round((tokens - 1) / max(end - first, 0.001), 2)
                      if tokens and tokens > 1 else None)
        return values
    finally:
        stop.set()
        sampler.join()


def thread_choices(profile, limit):
    if "threads" in profile:
        default = profile["threads"]
        return sorted({min(limit, max(1, default + delta)) for delta in (-1, 0, 1)})
    return sorted({max(1, limit // 2), limit})


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("models", nargs="*")
    parser.add_argument("--tokens", type=int, default=64)
    parser.add_argument("--tune", action="store_true", help="compare and save CPU thread counts")
    parser.add_argument("--prompt-tokens", type=int, default=0,
                        help="Qwen4 long-context retrieval probe, 1024 to 260000 filler tokens")
    args = parser.parse_args()
    mode = backend.mode()
    profiles = backend.profiles(mode)
    ready = backend.ready_names(profiles, mode)
    if not ready or not set(args.models) <= ready or not 8 <= args.tokens <= 512:
        parser.error("Choose prepared models and 8 to 512 tokens")
    if args.prompt_tokens and (not 1024 <= args.prompt_tokens <= 260000 or not args.models
                              or any("disk_ple_mib" not in profiles[m] for m in args.models)):
        parser.error("Use --prompt-tokens 1024..260000 with prepared 256K profiles only")
    failures = 0
    for name in args.models or sorted(ready):
        tune = args.tune and (profiles[name]["engine"] in ("llama", "llama-cpu")
                              or "threads" in profiles[name])
        n = len(os.sched_getaffinity(0))
        choices = thread_choices(profiles[name], n) if tune else [0]
        scores = {}
        for threads in choices:
            try:
                runs = []
                for _ in range(2 if tune else 1):
                    result = probe(name, args.tokens, threads, args.prompt_tokens)
                    print(json.dumps(result), flush=True)
                    if args.prompt_tokens and not (result["retrieved"] and result["full_prompt"]):
                        raise RuntimeError("Could not verify the full prompt and code retrieval")
                    if result["tokens_s"]:
                        runs.append(result["tokens_s"])
                if runs and (not tune or len(runs) == 2):
                    scores[threads] = statistics.mean(runs)
            except (OSError, ValueError, RuntimeError) as error:
                print(name, error, file=sys.stderr)
                failures += 1
        if tune and not scores:
            print(name, "No usable token counts for tuning", file=sys.stderr)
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
