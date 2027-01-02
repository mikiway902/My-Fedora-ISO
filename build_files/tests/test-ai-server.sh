#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export HARDWARE_PROFILE=ai-nvidia
bash build_files/generate-kickstarts.sh "$work" server
ks=$work/server.ks
for name in 'skipx' 'firstboot --enable' '@core' '    python3-aiohttp' '    kernel-modules-extra' \
        '    realtek-firmware' '    mt7xxx-firmware' '    amd-ucode-firmware' '    initial-setup'; do
    grep -Fxq "$name" "$ks"
done
if grep -Eq '^(clearpart|zerombr|autopart|part|partition|raid|volgroup|logvol|ignoredisk|user)\b|gnome|workstation|@multimedia' "$ks"; then
    echo "Unexpected desktop or disk setup" >&2
    exit 1
fi
for pair in ai-nvidia:gnome ai-nvidia:both desktop-nvidia:server generic:server; do
    if HARDWARE_PROFILE=${pair%:*} bash build_files/generate-kickstarts.sh "$work" "${pair#*:}" 2>/dev/null; then
        exit 1
    fi
done
bash build_files/server/payload.sh "$work"
tar -tzf "$work/system_files.tar.gz" > "$work/list"
grep -q 'ai-router.service$' "$work/list"
grep -q 'lan.py$' "$work/list"
grep -Fxq '    iproute' "$ks"
grep -Fq 'lan.py --install-firewall' "$work/classic-post.sh"
grep -Fxq 'IPAddressAllow=localhost 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16' \
    server_files/usr/lib/systemd/system/ai-router.service
grep -Fxq 'IPAddressAllow=localhost' server_files/usr/lib/systemd/system/ai-gateway.service
grep -q 'ai-gpu.service$' "$work/list"
grep -q 'ai-power@.service$' "$work/list"
grep -q 'release_cache.py$' "$work/list"
grep -Fxq '    tuned' "$ks"
grep -q 'ai-update.timer$' "$work/list"
if grep -E 'management.json|gateway.env|private_key|__pycache__|gnome|skel|flatpak|\.(gguf|basalt)$' "$work/list"; then exit 1; fi
grep -q 'akmod-nvidia' "$work/classic-post.sh"
grep -q 'enable .*ai-update.timer' "$work/classic-post.sh"
for script in build_files/server/*.sh server_files/usr/sbin/aictl server_files/usr/libexec/my-fedora-ai/{update,verify-kernels}; do
    bash -n "$script"
done
python3 -B - <<'PY'
import ast, json, re
from pathlib import Path
conf = Path("server_files/etc/my-fedora-ai")
profiles = json.loads((conf / "profiles.json").read_text())
downloads = json.loads((conf / "downloads.json").read_text())
assert {p["engine"] for p in profiles.values()} == {"asm","poly","rust","strata","llama","basalt"}
assert {"basalt", "cublas", "rust", "nvrtc"} <= downloads.keys()
for name, profile in profiles.items():
    assert re.fullmatch("[a-z0-9-]+",name)
    assert set(profile["weights"]) <= downloads.keys()
for name, data in downloads.items():
    assert "/" not in name
    assert data["url"].startswith("https://")
    assert re.fullmatch("[a-f0-9]{64}",data["sha256"])
for path in Path("server_files").rglob("*.py"):
    ast.parse(path.read_text())
PY
# A broken module must fail the install before regenerating initramfs.
cat > "$work/driver" <<'DRIVER'
set -eu
rpm() { echo 7.test.x86_64; }
dnf5() { :; }
akmods() { :; }
depmod() { :; }
modinfo() { if [[ $1 != -k || $2 != 7.test.x86_64 ]]; then exit 2; fi; echo "$SIGNER"; }
dracut() { echo "dracut $*"; }
source server_files/usr/libexec/my-fedora-ai/verify-kernels install
DRIVER
SIGNER='test' bash "$work/driver" | grep -Fxq 'dracut --force --kver 7.test.x86_64'
if SIGNER='' bash "$work/driver" > "$work/unsigned" 2>&1 || grep -q dracut "$work/unsigned"; then exit 1; fi
python3 -B build_files/server/test_backend.py
python3 -B build_files/server/test_operations.py
if python3 -B -c 'import aiohttp' 2>/dev/null; then
    python3 -B build_files/server/test_api.py
else
    echo 'Skipping dispatcher lifecycle tests (python3-aiohttp unavailable)'
fi
echo 'AI server profile: OK'
