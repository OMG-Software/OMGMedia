#!/usr/bin/env bash
# Publishes images that were built and tested as one, for both kinds of
# processor.
#
#   packaging/container/publish.sh REPOSITORY VERSION BUILD LOCAL_IMAGE...
#
# LOCAL_IMAGE is a name such as omgmedia:amd64, where what follows the colon is
# the processor. "latest" only moves on to a newer build. If GitHub doesn't let
# us publish, that's a warning, as only the owner can change it. Anything else
# that goes wrong is an error.
set -euo pipefail
repository=$1 version=$2 build=$3
shift 3
tag=$version-$build

published=$(docker buildx imagetools inspect "$repository:latest" --format '{{json .Image}}' 2>/dev/null |
    grep -o '"org.opencontainers.image.version":"[^"]*"' | head -n 1 | sed 's/.*-\([0-9]*\)"$/\1/') || published=
if [[ $published =~ ^[0-9]+$ && $published -gt $build ]]; then
    echo "latest has build $published, which is newer than $build; not publishing this one"
    exit 0
fi

parts=()
for image in "$@"; do
    part=$repository:$tag-${image##*:}
    docker tag "$image" "$part"
    if ! docker push "$part" 2>&1 | tee push.log; then
        if grep -qiE 'denied|forbidden|permission' push.log; then
            echo "::warning title=The container image wasn't published::GitHub refused it. See docs/container.md, \"For the owner of the repository\"."
            exit 0
        fi
        exit 1
    fi
    parts+=("$part")
done
docker buildx imagetools create --tag "$repository:$tag" --tag "$repository:latest" "${parts[@]}"
docker buildx imagetools inspect "$repository:latest"
echo "published $repository:$tag, also as latest"
