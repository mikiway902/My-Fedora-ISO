#!/bin/bash
set -euo pipefail
REPO=$(cd "$(dirname "$0")/../.." && pwd)
python3 - "$REPO" <<'PY'
from pathlib import Path
import re
import sys

repo = Path(sys.argv[1])
helper = (repo / "system_files/usr/libexec/my-fedora-install-tools").read_text()
assert "python3.14 -m venv /usr/share/my-fedora/python-tools" in helper
assert "sha256sum -c -" in helper
assert "--nogpgcheck" not in helper
assert not re.search(r"systemctl\s+(enable|start)", helper)
for forbidden in (".ssh", ".kube", "tailscale up", "authkey", ".env", "sunshine_state"):
    assert forbidden not in helper, forbidden
names = (repo / "system_files/usr/share/my-fedora/python-requirements.txt").read_text().splitlines()
assert all(re.fullmatch(r"[A-Za-z0-9_.-]+", name) for name in names)
normalized = {re.sub(r"[-_.]+", "-", name.lower()) for name in names}
assert len(names) == len(normalized) and {"numpy", "platformio", "ipykernel"} <= normalized
assert "omniroute" not in normalized
assert "--engine-strict" in helper and "rea-agents@" not in helper
assert "stable-1.37.txt" in helper and "sha512sum -c -" in helper
atomic = (repo / "build_files/build.sh").read_text()
classic = (repo / "build_files/classic-post.sh").read_text()
assert '\nbash /usr/libexec/my-fedora-install-tools\n' in atomic
assert 'run_optional "$component" bash /usr/libexec/my-fedora-install-tools "$component"' in classic
manifest = (repo / "system_files/usr/share/my-fedora/vendor-flatpaks.tsv").read_text().splitlines()
bundles = [row.split("\t") for row in manifest if row and not row.startswith("#")]
assert len(bundles) == len({row[0] for row in bundles}) == 9
assert {"ai.storyteller.figcraft", "cz.viceverse.serein"} <= {row[0] for row in bundles}
flathub = (repo / "system_files/usr/share/my-fedora/flatpaks").read_text().splitlines()
assert "com.discordapp.Discord" not in set(flathub) | {row[0] for row in bundles}
for _, version, url, sha in bundles:
    assert f"/download/v{version}/" in url and re.fullmatch(r"[a-f0-9]{64}", sha)
for name in ("chatgpt", "tailscale", "google-chrome"):
    config = (repo / f"system_files/etc/yum.repos.d/{name}.repo").read_text()
    assert "gpgcheck=1" in config
    assert "baseurl=https://" in config
print("desktop tools: OK")
PY
