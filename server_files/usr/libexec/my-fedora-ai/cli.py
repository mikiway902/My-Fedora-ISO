import fcntl
import json
import subprocess
import sys
import urllib.error
import urllib.request

import backend
from gateway import CONFIG


def main(args):
    device = backend.mode()
    profiles = backend.profiles(device)
    if args == ["models"]:
        ready = backend.ready_names(profiles, device)
        for name, profile in profiles.items():
            print(name, profile["engine"], "ready" if name in ready else "inactive",
                  f"max_ctx={profile['context']}")
    elif (len(args) == 2 and args[0] in ("prepare", "check") and device == "cpu"
          and args[1] in backend.profiles("cuda") and args[1] not in profiles):
        sys.exit(f"{args[1]} requires CUDA. Check nvidia-smi and aictl status.")
    elif len(args) == 2 and args[0] in ("prepare", "check") and args[1] in profiles:
        name = args[1]
        marker = backend.READY / device / name
        marker.write_text("pending")
        marker.chmod(0o644)
        if args[0] == "prepare":
            with open("/var/lib/ai-router/gpu.lock", "r") as lock:
                fcntl.flock(lock, fcntl.LOCK_EX)
                subprocess.run(["runuser", "-u", "ai-engine", "--", "python3",
                                "/usr/libexec/my-fedora-ai/install.py", "prepare", name],
                               cwd="/var/lib/ai-engine", check=True)
        body = {"model": name, "messages": [{"role": "user", "content": "Hello"}],
                "stream": False, "max_tokens": 8}
        req = urllib.request.Request("http://127.0.0.1:18089/check", json.dumps(body).encode(),
            {"Authorization": "Bearer " + (CONFIG / "internal").read_text(),
             "Content-Type": "application/json"})
        http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        try:
            with http.open(req, timeout=7250) as response:
                result = json.load(response)
                if result.get("ready") != name:
                    sys.exit("Model probe failed")
        except urllib.error.HTTPError as error:
            detail = json.load(error)["error"]["message"]
            sys.exit(f"{name}: {detail}. See journalctl -u ai-router -u ai-model@{name}")
        marker.write_text("ready")
        print(name, "ready", f"ctx={result['context']}")
    else:
        sys.exit("aictl models | prepare NAME | check NAME | key create NAME [--models a,b] "
                 "[--days 365] [--quota N] | key list | key revoke ID | url | ca | update | engines | backup | restore DIR | benchmark [NAME] [--tune] | status")


if __name__ == "__main__":
    main(sys.argv[1:])
