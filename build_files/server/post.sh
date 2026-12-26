#!/bin/bash
set -euo pipefail
[[ ${HARDWARE_PROFILE:-}:$1 == ai-nvidia:server ]]
cd /root/my-fedora-payload
tar --no-overwrite-dir --no-same-owner -C / -xzf system_files.tar.gz
systemctl set-default multi-user.target
if ! awk -F: '$3>=1000 && $3<60000 {found=1} END{exit !found}' /etc/passwd; then
    systemctl enable initial-setup.service
fi

# shellcheck disable=SC1091
. /etc/os-release
for repo in free nonfree; do
    rpm --import "/usr/share/distribution-gpg-keys/rpmfusion/RPM-GPG-KEY-rpmfusion-$repo-fedora-$VERSION_ID"
done
dnf5 -y --setopt=localpkg_gpgcheck=1 install "https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-${VERSION_ID}.noarch.rpm" \
    "https://mirrors.rpmfusion.org/nonfree/fedora/rpmfusion-nonfree-release-${VERSION_ID}.noarch.rpm"
dnf5 -y --setopt=install_weak_deps=False install akmods
kmodgenca -a
dnf5 -y --setopt=install_weak_deps=False install akmod-nvidia nvidia-modprobe xorg-x11-drv-nvidia-cuda xorg-x11-drv-nvidia-cuda-libs.x86_64
/usr/libexec/my-fedora-ai/verify-kernels install

for account in ai-engine ai-gateway ai-router; do
    useradd --system --user-group --create-home --home-dir "/var/lib/$account" --shell /usr/sbin/nologin "$account"
done
usermod -aG video,render ai-engine
install -o ai-router -g ai-router -m 0600 /dev/null /var/lib/ai-router/gpu.lock
install -d -o ai-engine -g ai-engine -m 0750 /srv/ai/models
install -d -m 0755 /var/lib/my-fedora-ai/ready/{cuda,cpu}
python3 /usr/libexec/my-fedora-ai/install.py base
python3 /usr/libexec/my-fedora-ai/lan.py --install-firewall
systemctl enable ai-gateway.service ai-router.service ai-update.timer ai-tls.timer ai-backup.timer ai-engines.timer fstrim.timer chronyd.service tuned.service
