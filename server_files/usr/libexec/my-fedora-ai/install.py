"""Install pinned releases. Only base provisioning runs as root, in Anaconda."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tarfile
import tempfile

import backend
import capacity
from gateway import CONFIG

HOME = Path("/var/lib/ai-engine")
MODELS = Path("/srv/ai/models")
BIN = Path("/opt/my-fedora-ai")
PORT = "18100"


def fetch(name, dest, spec=None):
    if spec is None:
        spec = json.loads((CONFIG / "downloads.json").read_text())[name]

    def valid(path):
        with path.open("rb") as f:
            return hashlib.file_digest(f, "sha256").hexdigest() == spec["sha256"]

    if dest.exists() and valid(dest):
        return
    part = dest.with_name(dest.name + ".part")
    subprocess.run(["curl", "-fsSL", "--proto", "=https", "--retry", "4", "--connect-timeout",
                    "20", "--speed-limit", "1024", "--speed-time", "120", "-C", "-",
                    "-o", part, spec["url"]], check=True)
    if not valid(part):
        part.unlink()
        raise ValueError(f"Bad SHA256: {name}")
    part.replace(dest)


def unpack(name, dest):
    with tempfile.TemporaryDirectory(dir=dest.parent) as tmp:
        archive = Path(tmp) / "download"
        fetch(name, archive)
        with tarfile.open(archive) as compressed:
            compressed.extractall(dest, filter="data")


def secret(path, value):
    with path.open("x") as f:
        f.write(value)


def base():
    os.umask(0o022)
    BIN.mkdir(exist_ok=True, parents=True)
    fetch("gateway", BIN / "new-api")
    (BIN / "new-api").chmod(0o755)
    fetch("rust", BIN / "rustingstrata")
    (BIN / "rustingstrata").chmod(0o755)
    unpack("nvrtc", BIN / "nvrtc")
    unpack("cudart", BIN / "llama")
    unpack("llama", BIN / "llama")
    unpack("llama-cpu", BIN / "llama-cpu")
    # Terminal needs a writable private data directory. No model or API keys in the ISO.
    fetch("strata", BIN / "strata.tar.gz")
    os.umask(0o077)
    internal = secrets.token_hex(32)
    accounts = {role: dict(username="fedora" + role, password=secrets.token_hex(20))
                for role in ("owner", "admin")}
    secret(CONFIG / "management.json", json.dumps(dict(accounts, internal=internal)))
    secret(CONFIG / "internal", internal)
    secret(CONFIG / "gateway.env", f"SESSION_SECRET={secrets.token_hex(32)}\n"
           f"CRYPTO_SECRET={secrets.token_hex(32)}\n")


def checkout(name, repo, revision):
    path = HOME / name
    if not path.exists():
        with tempfile.TemporaryDirectory(dir=HOME) as tmp:
            tree = Path(tmp) / "src"
            subprocess.run(["git", "init", "-q", tree], check=True)
            subprocess.run(["git", "fetch", "-q", "--depth=1", "https://github.com/" + repo,
                            revision], cwd=tree, check=True)
            subprocess.run(["git", "checkout", "-q", "--detach", revision], cwd=tree, check=True)
            tree.rename(path)
    if subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=path, text=True).strip() != revision:
        raise ValueError("Unexpected engine revision")
    return path


REVISIONS = {"poly": "1d358f5cc985e559ff9ec0517c23836cb659e4a5",
             "asm": "55aa033a3bbcfe01d0e5300ba50d48f1c0d372a5"}
RELEASES = BIN / "releases.json"


def revision(engine):
    state = json.loads(RELEASES.read_text()) if RELEASES.exists() else {}
    return state.get(engine + "_revision", REVISIONS[engine])


def source_dir(engine):
    return engine + "-" + revision(engine)


def strata_dir():
    # Versioned private writable copies avoid changing a running worker.
    path = HOME / ("strata-" + str((BIN / "strata.tar.gz").stat().st_mtime_ns))
    if not path.exists():
        with tempfile.TemporaryDirectory(dir=HOME) as temp:
            with tarfile.open(BIN / "strata.tar.gz") as archive:
                archive.extractall(temp, filter="data")
            Path(temp).rename(path)
    return path


def prepare(profile):
    engine = profile["engine"]
    for weight in profile["weights"]:
        fetch(weight, MODELS / weight)
    if engine == "strata":
        strata_dir()
    elif engine == "asm":
        tree = checkout(source_dir(engine), "alesha-pro/llm.asm", revision(engine))
        subprocess.run(["make", "linux", "TARGET=nvidia-ad10x"], cwd=tree / "00-engine", check=True)
    elif engine == "poly":
        tree = checkout(source_dir(engine), "simplexai-labs/PolyStrata", revision(engine)) / "terminal"
        python = tree / ".venv/bin/python"
        subprocess.run(["python3.14", "-m", "venv", ".venv"], cwd=tree, check=True)
        subprocess.run([python, "-m", "pip", "install", "-r", "requirements.txt"], cwd=tree, check=True)
        name = profile["weights"][0]
        spec = json.loads((CONFIG / "downloads.json").read_text())[name]
        setup = [python, tree / "setup.py"]
        if profile["family"] == "nemochonk":
            setup = [python, Path(__file__).with_name("poly_setup.py"), name, spec["sha256"]]
        subprocess.run([*setup, "--setup", "--yes", "--no-start", "--no-browser",
                        "--family", profile["family"], "--model", profile["quant"], "--gguf-dir", MODELS, "--data-dir", HOME / "poly-data",
                        "--context", str(profile["context"]), "--vision", "no", "--port", PORT],
                       cwd=tree, check=True)


def launch(profile):
    ctx = str(profile["context"])
    model = MODELS / next(iter(profile["weights"]), "")
    engine = profile["engine"]
    addr = "127.0.0.1"
    if engine == "strata":
        cmd = [strata_dir() / "bin/strata", "launch", "--family", "qwen4-35b-a3b",
               "--model", "Compact", "--ple", "q4", "--context", ctx, "--vision", "off",
               "--access", "local", "--data-dir", MODELS / "strata", "--port", PORT,
               "--parallel", "1", "--yes", "--no-tui"]
    elif engine == "poly":
        tree = HOME / source_dir(engine) / "terminal"
        cmd = [tree / ".venv/bin/python", tree / "serve/server.py", "--engine", "strata", "--host", addr,
               "--config", tree / f"strata-{profile['family']}-{profile['quant'].lower()}.json", "--port", PORT]
    elif engine == "rust":
        nvrtc = next((BIN / "nvrtc").glob("*/lib/libnvrtc.so"))
        os.environ["STRATA_NVRTC"] = str(nvrtc)
        os.environ["LD_LIBRARY_PATH"] = str(nvrtc.parent)
        cmd = [BIN / "rustingstrata", "serve", "--backend", "cuda", "--model", model,
               "--ctx", ctx, "--addr", addr + ":" + PORT, "--parallel", "1"]
    elif engine in ("llama", "llama-cpu"):
        binary = next((BIN / engine).rglob("llama-server"))
        paths = {str(f.parent) for f in (BIN / engine).rglob("*.so*")}
        os.environ["LD_LIBRARY_PATH"] = ":".join(sorted(paths))
        cmd = [binary, "-m", model, "--host", addr, "--port", PORT, "-c", ctx,
               "--parallel", "1", "--no-webui"]
        if "threads" in profile:
            cmd.extend(["--threads", str(profile["threads"])])
        if engine == "llama-cpu":
            cmd.extend(["--device", "none", "-ngl", "0"])
        else:
            cmd.extend(["--fit", "on", "--fit-target", "768"])
    elif engine == "asm":
        cmd = [HOME / source_dir(engine) / "00-engine/bin/llm-asm", "serve", model, "--", "--host", addr, "--port", PORT]
    else:
        raise ValueError("Unknown engine")
    os.execv(cmd[0], list(map(str, cmd)))


if __name__ == "__main__":
    if sys.argv[1:] == ["base"]:
        base()
    else:
        if os.getuid() == 0:
            sys.exit("Run model operations as ai-engine")
        profile = backend.profiles(backend.mode())[sys.argv[2]]
        if sys.argv[1] == "launch":
            fit = json.loads(capacity.PLAN.read_text())
            if fit["name"] != sys.argv[2] or fit["engine"] != profile["engine"]:
                sys.exit("Missing matching memory plan")
            profile.update(fit)
            launch(profile)
        elif sys.argv[1] == "prepare":
            prepare(profile)
        else:
            sys.exit("Expected prepare or launch")
