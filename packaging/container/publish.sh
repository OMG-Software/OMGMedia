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

# The build that "latest" has. Docker writes this JSON with spaces.
latest_build() {
    local image
    image=$(docker buildx imagetools inspect "$repository:latest" --format '{{json .Image}}') || return
    sed -nE 's/.*"org\.opencontainers\.image\.version": *"[^"]*-([0-9]+)".*/\1/p' <<<"$image" | sort -n | tail -n 1
}

if found=$(docker buildx imagetools inspect "$repository:latest" 2>&1); then
    published=$(latest_build) || published=
    if [[ ! $published =~ ^[0-9]+$ ]]; then
        echo "::error::Can't tell which build latest has, and it may be a newer one; not publishing"
        exit 1
    fi
    if ((published > build)); then
        echo "latest has build $published, which is newer than $build; not publishing this one"
        exit 0
    fi
elif ! grep -qiE 'not found|denied|forbidden' <<<"$found"; then
    echo "::error::Can't look at latest: $found"
    exit 1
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
# The next run relies on this.
[[ $(latest_build) == "$build" ]] || { echo "::error::latest doesn't say that it has build $build"; exit 1; }
echo "published $repository:$tag, also as latest"
