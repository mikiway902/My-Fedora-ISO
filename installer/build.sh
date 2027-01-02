#!/bin/bash
# CGO-free builds use the system web view at run time.
set -euo pipefail
cd "$(dirname "$0")"
out=${MY_FEDORA_OUTPUT:-"$PWD/../output/my-fedora"}
[[ $out == /* ]] || out="$PWD/$out"
version=${MY_FEDORA_VERSION:-0.1.2}
number='(0|[1-9][0-9]{0,8})'
if [[ ! $version =~ ^$number\.$number\.$number$ ]]; then
    echo "Invalid My Fedora release version: $version" >&2
    exit 1
fi
flags="-s -w -X main.appVersion=$version"
mkdir -p "$out"
# Stage just the portable recipes, never the user's home directory or the
# full system overlay. All pins come from the same sources as the ISO.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -r ./*.go go.mod go.sum editor.html favorites.json data ui "$stage/"
cp ../cosign.pub "$stage/data/"
cp ../system_files/usr/share/my-fedora/{vendor-flatpaks.tsv,python-requirements.txt} "$stage/data/"
cp -r ../system_files/etc/skel/.local/share/gnome-shell/extensions "$stage/data/"
(
    # shellcheck disable=SC1091
    source ../build_files/packages.sh
    printf '%s\t%s\t%s\n' happ "$HAPP_URL" "$HAPP_SHA256" \
        pi-desktop "$PI_DESKTOP_URL" "$PI_DESKTOP_SHA256" \
        Sunshine "$SUNSHINE_URL" "$SUNSHINE_SHA256" \
        opencode "$OPENCODE_URL" "$OPENCODE_SHA256"
) > "$stage/data/releases.tsv"
cd "$stage"
export CGO_ENABLED=0
go test ./...
for arch in amd64 arm64; do
    GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="$flags" \
        -o "$out/my-fedora-linux-$arch" .
    GOOS=windows GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="$flags -H=windowsgui" \
        -o "$out/my-fedora-windows-$arch.exe" .
done
if [[ $(go env GOOS) == linux ]]; then
    test "$("$out/my-fedora-linux-$(go env GOARCH)" --version)" = "$version"
fi
go run -ldflags="$flags" . --html > "$out/my-fedora.html"
if command -v sha256sum >/dev/null; then
    (cd "$out"
        printf '# my-fedora-v%s\n' "$version"
        sha256sum my-fedora-linux-{amd64,arm64} my-fedora-windows-{amd64,arm64}.exe my-fedora.html
    ) > "$out/SHA256SUMS"
fi
