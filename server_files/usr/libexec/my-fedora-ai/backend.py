"""Boot-time hardware decision and runtime CPU fallback shared by all workers."""
import json
from pathlib import Path
import subprocess

FALLBACK = Path("/run/ai-router/cpu")
MODE = Path("/run/my-fedora-ai/backend")
CATALOG = Path("/etc/my-fedora-ai/profiles.json")
READY = Path("/var/lib/my-fedora-ai/ready")


def has_nvidia(pci=Path("/sys/bus/pci/devices")):
    for device in pci.iterdir():
        try:
            if ((device / "vendor").read_text().strip() == "0x10de" and
                    (device / "class").read_text().startswith(("0x03", "0x12"))):
                return True
        except FileNotFoundError:  # removed during enumeration
            continue
    return False


def detect():
    if not has_nvidia():
        return "cpu", "no NVIDIA GPU on PCI"
    try:
        for arguments in (["-c", "0"], ["-u", "-c", "0"]):
            subprocess.run(["/usr/bin/nvidia-modprobe", *arguments], check=True, timeout=15)
        result = subprocess.run(["/usr/bin/nvidia-smi", "--query-gpu=uuid", "--format=csv,noheader"],
                                check=True, capture_output=True, text=True, timeout=15)
        if any(line.startswith("GPU-") for line in result.stdout.splitlines()):
            return "cuda", "NVIDIA driver ready"
    except (OSError, subprocess.SubprocessError) as exc:
        return "cpu", f"NVIDIA initialization failed ({exc}), check driver and Secure Boot"
    return "cpu", "NVIDIA driver did not report a GPU"


def mode():
    if FALLBACK.is_file():
        return "cpu"
    value = MODE.read_text().strip()
    if value not in ("cpu", "cuda"):
        raise RuntimeError("Invalid inference backend")
    return value


def profiles(device):
    catalog = json.loads(CATALOG.read_text())
    if device == "cpu":
        # A .basalt pack is not a GGUF. The long-context GGUF profile also
        # requires CUDA and cannot promise the same window on the CPU.
        catalog = {k: v for k, v in catalog.items() if not v.get("cuda_only")}
        for profile in catalog.values():
            if "cpu_weights_from" in profile:
                source = catalog[profile["cpu_weights_from"]]
                profile["weights"] = source["weights"]
                profile["weights_mib"] = source["weights_mib"]
            profile["engine"] = "llama-cpu"
    return catalog


def ready_names(catalog, device):
    # A CUDA-prepared GGUF already has its weights. Strata Compact uses a
    # different pack. Conversely CPU preparation skips native engine setup.
    ready = set()
    for name, profile in catalog.items():
        if device == "cpu" and profile.get("cuda_only"):
            continue
        marker = READY / device / name
        if device == "cpu" and "cpu_weights_from" not in profile and not marker.exists():
            marker = READY / "cuda" / name
        if marker.is_file() and marker.read_text().strip() == "ready":
            ready.add(name)
    return ready


if __name__ == "__main__":
    device, reason = detect()
    MODE.write_text(device + "\n")
    print(f"Inference backend: {device} ({reason})")
