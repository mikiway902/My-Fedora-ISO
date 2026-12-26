#!/bin/bash
# shellcheck disable=SC2034
# The server does not inherit workstation or ThinkPad packages.
SERVER_PACKAGES=(
    kernel kernel-modules kernel-modules-extra linux-firmware
    amd-ucode-firmware amd-gpu-firmware nvidia-gpu-firmware
    mt7xxx-firmware realtek-firmware iwlwifi-mvm-firmware iwlwifi-mld-firmware
    NetworkManager NetworkManager-wifi wpa_supplicant wireless-regdb bluez iproute
    alsa-utils alsa-sof-firmware mesa-vulkan-drivers vulkan-loader
    nvme-cli smartmontools lm_sensors pciutils usbutils ethtool
    glibc-langpack-ru initial-setup sudo openssh-server firewalld
    selinux-policy-targeted policycoreutils dnf5 dnf5-plugins
    efibootmgr mokutil dracut kmod kernel-devel-matched distribution-gpg-keys
    polkit podman zram-generator-defaults btrfs-progs chrony tuned
    python3 python3-aiohttp python3-pip python3.14
    git-core openssl ca-certificates curl tar gzip xz unzip
    make nasm binutils libgomp numactl-libs libatomic btop nvtop
)
