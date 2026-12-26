"""Weekly GitHub release updates. Verify assets before touching the live installation."""
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import urllib.request

import backend
import backup
import install
from gateway import CONFIG

REPOS = {"gateway": "QuantumNous/new-api", "rust": "RustingStudio/RustingStrata",
         "strata": "Niko1221/Strata", "llama": "ggml-org/llama.cpp",
         "poly": "simplexai-labs/PolyStrata", "asm": "alesha-pro/llm.asm"}
INITIAL = {"gateway": "v1.0.0-rc.53", "rust": "v1.8.9", "strata": "v0.2.43",
           "llama": "b13712", "poly": "v0.2.20-poly.18", "asm": "v0.0.0"}


def version(tag):
    if not re.fullmatch(r"b[0-9]+|v[0-9]+\.[0-9]+\.[0-9]+(?:-(?:rc|poly)\.[0-9]+)?", tag):
        return ()
    base, _, suffix = tag[1:].partition("-")
    return (*map(int, base.split(".")), 0 if suffix.startswith("rc") else 1,
            int(suffix.split(".")[-1]) if suffix else 0)


def assets(engine, release):
    tag = release["tag_name"]
    patterns = {
        "gateway": {"new-api": "new-api-" + re.escape(tag)},
        "rust": {"rustingstrata": "rustingstrata-linux-x86_64"},
        "strata": {"strata.tar.gz": r"strata-control-[0-9.]+-linux-x86_64\.tar\.gz"},
        "llama": {"llama-cpu": rf"llama-{tag}-bin-ubuntu-x64\.tar\.gz",
                  "llama": rf"llama-{tag}-bin-ubuntu-cuda-12\.8-x64\.tar\.gz",
                  "cudart": rf"cudart-llama-{tag}-bin-ubuntu-cuda-12\.8-x64\.tar\.gz"}}
    files = {}
    for key, pattern in patterns[engine].items():
        matches = [a for a in release["assets"] if re.fullmatch(pattern, a["name"])]
        if len(matches) != 1:
            return {}
        asset = matches[0]
        url = f'https://github.com/{REPOS[engine]}/releases/download/{tag}/{asset["name"]}'
        digest = asset.get("digest") or ""
        if url != asset["browser_download_url"] or not re.fullmatch("sha256:[a-f0-9]{64}", digest):
            return {}
        files[key] = {"url": url, "sha256": digest[7:]}
    return files


def candidates(current):
    for engine, repo in REPOS.items():
        url = f"https://api.github.com/repos/{repo}/releases?per_page=10"
        with urllib.request.urlopen(url, timeout=30) as resp:
            releases = json.load(resp)
        for item in sorted(releases, key=lambda x: version(x["tag_name"]), reverse=True):
            tag = item["tag_name"]
            if item["draft"] or (item["prerelease"] and engine != "llama"):
                continue
            if tag.startswith("b") != (engine == "llama") or version(tag) <= version(current[engine]):
                continue
            if engine in install.REVISIONS:
                rev = item["target_commitish"]
                if not re.fullmatch("[a-f0-9]{40}", rev):
                    continue
                yield engine, tag, rev
            else:
                files = assets(engine, item)
                if not files:
                    continue
                yield engine, tag, files
            break


def stage(files, root):
    destinations = set()
    for key, spec in files.items():
        archive = root / ("download-" + key)
        install.fetch(key, archive, spec)
        name = "llama" if key == "cudart" else key
        dest = root / name
        if key in ("llama", "llama-cpu", "cudart"):
            with tarfile.open(archive) as tar:
                tar.extractall(dest, filter="data")
        else:
            if key == "strata.tar.gz":
                with tarfile.open(archive) as tar:
                    tar.getmember("bin/strata")
            archive.chmod(0o644 if key.endswith(".gz") else 0o755)
            archive.replace(dest)
        destinations.add(name)
    return destinations


def smoke(changed, targets):
    for name in targets & {"llama", "llama-cpu", "rustingstrata"}:
        path = install.BIN / name
        cmd = [path, "--help"]
        if name.startswith("llama"):
            libs = ":".join(sorted({str(p.parent) for p in path.rglob("*.so*")}))
            binary = next(path.rglob("llama-server"))
            cmd = ["env", "LD_LIBRARY_PATH=" + libs, binary, "--version"]
        subprocess.run(["runuser", "-u", "ai-engine", "--", *cmd], cwd=install.HOME,
                       stdout=subprocess.DEVNULL, check=True, timeout=45)
    for name, profile in backend.profiles("cuda").items():
        if profile["engine"] in (changed & {"asm", "poly", "strata"}) and (
                backend.READY / "cuda" / name).is_file():
            if backend.mode() != "cuda":
                raise RuntimeError("Cannot migrate prepared GPU engines while running on CPU")
            subprocess.run(["runuser", "-u", "ai-engine", "--", "python3", install.__file__,
                            "prepare", name], cwd=install.HOME, check=True, timeout=1800)


def deploy(root, targets, changed):
    old = root / "previous"
    old.mkdir()
    with (backup.ROOT / ".lock").open("a") as guard, backup.LOCK.open("r") as lock:
        fcntl.flock(guard, fcntl.LOCK_EX)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        backup.services("stop")
        replaced = []
        try:
            snapshot = backup.snapshot()
            try:
                for name in sorted(targets):
                    path = install.BIN / name
                    if path.exists():
                        path.rename(old / name)
                    replaced.append(name)
                    (root / name).rename(path)
                    subprocess.run(["restorecon", "-R", path], check=True)
                smoke(changed, targets)
                backup.services("start")
                subprocess.run(["systemctl", "is-active", "--quiet", "ai-router"], check=True)
            except Exception:
                backup.services("stop")
                for name in reversed(replaced):
                    path = install.BIN / name
                    if path.exists():
                        path.rename(root / name)
                    if (old / name).exists():
                        (old / name).rename(path)
                if "gateway" in changed:
                    backup.replace_database(snapshot)
                raise
        finally:
            backup.services("start")


def main(check):
    state = INITIAL.copy()
    if install.RELEASES.exists():
        state.update(json.loads(install.RELEASES.read_text()))
    updates = list(candidates(state))
    for engine, tag, _ in updates:
        print(engine, state[engine], "->", tag, flush=True)
    if not updates:
        print("No newer compatible releases")
    if check or not updates:
        return
    backup.ROOT.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=install.BIN) as temp:
        root = Path(temp)
        targets = {install.RELEASES.name}
        for engine, tag, spec in updates:
            if isinstance(spec, str):
                state[engine + "_revision"] = spec
            else:
                targets.update(stage(spec, root))
            state[engine] = tag
        (root / install.RELEASES.name).write_text(json.dumps(state))
        deploy(root, targets, {u[0] for u in updates})


if __name__ == "__main__":
    os.umask(0o022)
    main("--check" in sys.argv)
