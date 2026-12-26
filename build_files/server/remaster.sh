#!/bin/bash
# Fedora Everything x86_64 uses a second, appended EFI partition. Keep both
# copies of the GRUB config in sync, without mounting the ISO or touching EFI binaries.
set -euo pipefail
export LC_ALL=C
source_iso=$1
work=$2
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
esp() {
    local start blocks
    read -r start blocks < <(xorriso -indev "$1" -report_system_area plain 2>/dev/null |
        awk '/^GPT start and size : +2 /{print $7, $8}')
    [[ $start =~ ^[0-9]+$ && $blocks =~ ^[0-9]+$ ]]
    dd if="$1" of="$2" bs=512 skip="$start" count="$blocks" status=none
}
key=/usr/share/distribution-gpg-keys/fedora/RPM-GPG-KEY-fedora-$FEDORA_VERSION-primary
release=${source_iso##*netinst-x86_64-}
gpg --dearmor < "$key" > "$tmp/fedora.gpg"
gpgv --output "$tmp/verified" --keyring "$tmp/fedora.gpg" "${source_iso%/*}/Fedora-Everything-${release%.iso}-x86_64-CHECKSUM"
(cd "${source_iso%/*}" && grep -F "(${source_iso##*/})" "$tmp/verified" | sha256sum -c -)
esp "$source_iso" "$tmp/efi.img"
files=(/EFI/BOOT/grub.cfg /boot/grub2/grub.cfg)
maps=()
for path in "${files[@]}"; do
    mkdir -p "$tmp${path%/*}"
    xorriso -indev "$source_iso" -osirrox on -extract "$path" "$tmp$path"
    sed -i -E '/inst.rescue/!s@(inst.stage2=hd:LABEL=([^ ]+))@\1 inst.ks=hd:LABEL=\2:/server.ks@; s/([iI]nstall) Fedora /\1 My Fedora AI Server /g' "$tmp$path"
    grep -q 'inst.ks=hd:LABEL=.*:/server.ks' "$tmp$path"
    maps+=(-map "$tmp$path" "$path")
done
for cfg in grub.cfg BOOT.conf; do
    mcopy -oi "$tmp/efi.img" "$tmp/EFI/BOOT/grub.cfg" "::/EFI/BOOT/$cfg"
done
for file in server.ks classic-post.sh packages.sh system_files.tar.gz driftwm-runtime.tar.gz; do
    maps+=(-map "$work/$file" "/$file")
done
xorriso -indev "$source_iso" -outdev "$work/out.iso" "${maps[@]}" \
    -boot_image any replay -append_partition 2 0xef "$tmp/efi.img" -commit -end
implantisomd5 --force "$work/out.iso"
checkisomd5 "$work/out.iso"
esp "$work/out.iso" "$tmp/result.img"
cmp "$tmp/efi.img" "$tmp/result.img"
