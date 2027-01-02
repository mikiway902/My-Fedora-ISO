"""Conservative admission estimates in MiB. The model cgroup is the hard limit."""
import json
import os
from pathlib import Path
import subprocess

PLAN = Path("/run/ai-router/plan.json")
TUNING = Path("/var/lib/my-fedora-ai/tuning")


class InsufficientMemory(RuntimeError):
    pass


def memory():
    values = {}
    for line in Path("/proc/meminfo").read_text().splitlines():
        if line.startswith(("MemTotal:", "MemAvailable:")):
            values[line.split(":")[0]] = int(line.split()[1]) // 1024
    return values["MemTotal"], values["MemAvailable"]


def gpu(field):
    value = subprocess.check_output(
        ["nvidia-smi", "-i", "0", "--query-gpu=memory." + field, "--format=csv,noheader,nounits"],
        text=True, timeout=6)
    return int(value.strip())


def qwen4_budget(profile):
    """Fixed-window profiles. Budget all non-PLE weights on host, even if offloaded."""
    host = profile["weights_mib"] - profile["disk_ple_mib"] + 2048  # runtime, scratch
    ctx = profile["context"]
    if profile["engine"] == "rust" and profile["kv"] == "q4":
        # Ten full-attention layers. Round Q4 with scales up to 6 KiB/token.
        host += 1024  # --cache-ram
        gpu_mib = 5120 + (ctx * 6 + 1023) // 1024
    elif profile["engine"] == "basalt" and profile["kv"] == "int8":
        # The streamed cache keeps a full pinned host copy plus a GPU window.
        # Allow 12 KiB/token including scales, and room for the DFlash 2 drafter.
        host += (ctx * 12 + 1023) // 1024
        gpu_mib = 6144 + (min(ctx, profile["kv_resident"]) * 12 + 1023) // 1024
    else:
        raise ValueError("Unsupported Qwen4 memory layout")
    return host, gpu_mib + profile["vram_margin_mib"]


def estimate(profile, total, available, vram=0):
    cpu = profile["engine"] == "llama-cpu"
    # Allow for display/driver allocations, host runtime, KV cache and OS services.
    usable = min(available - max(1024, total // 12), total * 9 // 10)
    if "disk_ple_mib" in profile:
        needed, gpu_mib = qwen4_budget(profile)
        if vram < gpu_mib or usable < needed:
            raise InsufficientMemory(
                f"Fixed {profile['context']}-token window needs about {needed} MiB RAM "
                f"and {gpu_mib} MiB free VRAM, available after OS reserve: "
                f"{usable} MiB RAM and {vram} MiB VRAM")
        return dict(context=profile["context"], ram_mib=needed, available_mib=available,
                    free_vram_mib=vram, required_vram_mib=gpu_mib, kv=profile["kv"])
    if not cpu and vram < 1024:
        raise InsufficientMemory("Less than 1 GiB VRAM free")
    weights = profile["weights_mib"]
    host = weights if cpu else max(weights // 10, weights - max(0, vram - 768))
    context = profile["context"]
    while context >= 1024:
        needed = host + 640 + context // 4
        if needed <= usable:
            return dict(context=context, ram_mib=needed, available_mib=available,
                        free_vram_mib=vram)
        # PolyStrata has a pre-generated context in its setup configuration.
        if profile["engine"] == "poly":
            break
        context //= 2
    raise InsufficientMemory(f"Need about {needed} MiB RAM, budget {usable} MiB after reserve")


def plan(name, profile, device, threads=None):
    if "weights_mib" not in profile:
        return
    fit = estimate(profile, *memory(), gpu("free") if device == "cuda" else 0)
    if profile["engine"] in ("llama", "llama-cpu") or "threads" in profile:
        limit = len(os.sched_getaffinity(0))
        saved = TUNING / device / name
        if not threads:
            threads = int(saved.read_text()) if saved.exists() else profile.get("threads", limit // 2)
        fit["threads"] = max(1, min(threads, limit))
    fit.update(name=name, device=device, engine=profile["engine"])
    tmp = PLAN.with_suffix(".tmp")
    tmp.write_text(json.dumps(fit))
    tmp.replace(PLAN)
