#!/usr/bin/env bash
# Tries the container image: it runs without rights, converts a film, is found
# to be well, can be backed up, and keeps its data when it's replaced.
#
#   packaging/test/container.sh IMAGE VERSION
#
# It only uses this computer's own address.
set -euxo pipefail
image=$1 version=$2
work=$(mktemp -d)
finish() {
    status=$?
    if ((status)); then docker logs omgmedia-test || :; fi
    docker rm --force omgmedia-test || :
    docker volume rm omgmedia-test omgmedia-test-2 || :
    rm -rf "$work"
    exit $status
}
trap finish EXIT

[[ $(docker run --rm "$image" -version) == "omgmedia $version "* ]]
[[ $(docker image inspect --format '{{.Config.User}}' "$image") == 1000:1000 ]]
docker run --rm --entrypoint test "$image" -s /etc/ssl/certs/ca-certificates.crt # for pictures from the internet
docker image inspect --format 'size: {{.Size}}' "$image"

chmod 755 "$work"
mkdir -m 777 "$work/films" "$work/backups"
docker run --rm --volume "$work/films:/films" --entrypoint ffmpeg "$image" -v error -f lavfi -i testsrc2=size=320x180:rate=25:duration=4 \
    -f lavfi -i sine=duration=4 -c:v mpeg4 -c:a pcm_s16le /films/Film.mkv

# As the documentation says, but with even fewer rights.
start() {
    docker run --detach --name omgmedia-test --network host --read-only --cap-drop ALL --security-opt no-new-privileges \
        --volume "$1:/data" --volume "$work/films:/films:ro" --volume "$work/backups:/backups" \
        --env OMGMEDIA_WEB_LISTEN=127.0.0.1:18080 --env OMGMEDIA_DLNA_LISTEN=127.0.0.1:18200 --health-interval 2s "$image"
    for _ in $(seq 60); do
        [[ $(docker inspect --format '{{.State.Health.Status}}' omgmedia-test) == healthy ]] && return
        sleep 1
    done
    docker inspect --format '{{json .State}}' omgmedia-test
    return 1
}
converted() {
    for _ in $(seq 60); do
        curl -fsS --max-time 60 -o "$work/converted.ts" http://127.0.0.1:18200/converted/i1.ts 2>/dev/null && break
        sleep 1
    done
    docker run --rm --volume "$work:/work:ro" --entrypoint ffprobe "$image" -v error -show_entries stream=codec_name -of csv=p=0 /work/converted.ts | grep h264
    rm "$work/converted.ts"
}
start omgmedia-test
[[ $(curl -fsS http://127.0.0.1:18080/) == *"<title>OMGMedia"* ]]
docker exec omgmedia-test omgmedia library add -kind videos -dlna yes /films
docker restart omgmedia-test
converted
if docker logs omgmedia-test 2>&1 | grep 'level=ERROR'; then exit 1; fi

# Stopping it is quick and clean, and its data stays.
docker stop -t 15 omgmedia-test
[[ $(docker inspect --format '{{.State.ExitCode}}' omgmedia-test) == 0 ]]
docker rm omgmedia-test
start omgmedia-test
[[ $(docker exec omgmedia-test omgmedia library list) == *films* ]]

# A backup of the running server goes into a new volume.
docker exec omgmedia-test omgmedia backup /backups/omgmedia.tar.gz
docker rm --force omgmedia-test
docker run --rm --user 0 --volume omgmedia-test-2:/data --volume "$work/backups:/backups:ro" "$image" restore /backups/omgmedia.tar.gz
start omgmedia-test-2
converted
echo "the container works"
