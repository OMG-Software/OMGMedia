#!/usr/bin/env bash
# Writes the text of the rolling "latest" release.
#
#   packaging/release-notes.sh VERSION
#
# It needs GH_REPO, and GITHUB_SHA, which Actions sets.
set -euo pipefail
base=https://github.com/$GH_REPO/releases/download/latest
cat <<EOF
Version **$1**, built from [\`${GITHUB_SHA:0:12}\`](https://github.com/$GH_REPO/commit/$GITHUB_SHA). Every change to \`main\` that passes its tests replaces this release, and these links always get the newest build.

| System | x86_64 | aarch64 |
|---|---|---|
| Windows 10 and 11 | [installer]($base/omgmedia-windows-x86_64-setup.exe), [zip]($base/omgmedia-windows-x86_64.zip) | |
| Fedora 44 | [rpm]($base/omgmedia-fedora44-x86_64.rpm) | [rpm]($base/omgmedia-fedora44-aarch64.rpm) |
| Fedora 45 | [rpm]($base/omgmedia-fedora45-x86_64.rpm) | [rpm]($base/omgmedia-fedora45-aarch64.rpm) |
| RHEL 10, and AlmaLinux, Rocky and CentOS Stream 10 | [rpm]($base/omgmedia-rhel10-x86_64.rpm) | [rpm]($base/omgmedia-rhel10-aarch64.rpm) |
| openSUSE Leap 16 and Tumbleweed | [rpm]($base/omgmedia-opensuse-x86_64.rpm) | [rpm]($base/omgmedia-opensuse-aarch64.rpm) |
| Ubuntu 24.04 | [deb]($base/omgmedia-ubuntu24.04-amd64.deb) | [deb]($base/omgmedia-ubuntu24.04-arm64.deb) |
| Ubuntu 26.04 | [deb]($base/omgmedia-ubuntu26.04-amd64.deb) | [deb]($base/omgmedia-ubuntu26.04-arm64.deb) |
| Debian 13 | [deb]($base/omgmedia-debian13-amd64.deb) | [deb]($base/omgmedia-debian13-arm64.deb) |
| Arch Linux | [package]($base/omgmedia-arch-x86_64.pkg.tar.zst) | |
| Any other Linux: extract and run | [tgz]($base/omgmedia-linux-x86_64.tgz) | [tgz]($base/omgmedia-linux-aarch64.tgz) |

There's also [a container image](https://github.com/$GH_REPO/blob/main/docs/container.md).

[How to install and start it](https://github.com/$GH_REPO#set-it-up). It needs ffmpeg, and to convert films, one with \`libx264\`. The packages aren't signed. To check a download, compare it with \`SHA256SUMS\`.
EOF
