#!/usr/bin/env bash
# Builds the container image for this computer's kind of processor, with the
# program from a tgz that build-packages.sh made.
#
#   packaging/container/build.sh TGZ IMAGE VERSION
set -euo pipefail
tgz=$1 image=$2 version=$3
here=$(dirname "$0")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
tar -xzf "$tgz" -C "$work" --strip-components=1
label=org.opencontainers.image
docker build --pull --no-cache --file "$here/Containerfile" --tag "$image" \
    --label "$label.title=OMGMedia" \
    --label "$label.description=DLNA-compatible media server with a web interface" \
    --label "$label.source=https://github.com/OMG-Software/OMGMedia" \
    --label "$label.licenses=GPL-3.0-only" \
    --label "$label.version=$version" \
    --label "$label.revision=${GITHUB_SHA:-unknown}" \
    "$work"
