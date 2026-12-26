#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
work=${1:?absolute work directory}
# Reuse the Classic transport contract without shipping any desktop files.
cp build_files/server/packages.sh "$work/"
cp build_files/server/post.sh "$work/classic-post.sh"
tar -C server_files --exclude=__pycache__ --exclude='*.pyc' -czf "$work/system_files.tar.gz" \
    etc/my-fedora-ai/{downloads,profiles}.json etc/polkit-1/rules.d/60-my-fedora-ai.rules \
    usr/lib/systemd/system usr/libexec/my-fedora-ai usr/sbin/aictl
