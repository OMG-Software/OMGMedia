#!/usr/bin/env bash
# Checks that an installed omgmedia works with this system's own ffmpeg: it
# starts, has its web interface, converts a film, and can be backed up.
#
#   packaging/test/smoke.sh PROGRAM VERSION [basic|none]
#
# With "basic", ffmpeg has no libx264, as in some systems' own packages. Then it
# checks that the film is found, and that the log says what's missing. With
# "none", there's no ffmpeg at all, and the program has to say so.
#
# It needs curl, and only uses this computer's own address.
set -euo pipefail
program=$1 version=$2 ffmpeg=${3:-full}
work=$(mktemp -d)
pid=
finish() {
    status=$?
    if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || :; wait "$pid" 2>/dev/null || :; fi
    if ((status)); then echo "--- failed. The server's log:"; cat "$work/log" || :; fi
    rm -rf "$work" || :
    exit $status
}
trap finish EXIT

"$program" -version
[[ $("$program" -version) == "omgmedia $version "* ]]
if [[ $ffmpeg == none ]]; then
    "$program" -data-dir "$work/data" -dlna-listen 127.0.0.1:18200 -web-listen 127.0.0.1:18080 >"$work/log" 2>&1 && exit 1
    grep 'ffprobe is needed' "$work/log"
    exit 0
fi
ffmpeg -version | sed -n 1p

# Old formats, which have to be converted for a TV.
mkdir "$work/films"
ffmpeg -v error -f lavfi -i testsrc2=size=320x180:rate=25:duration=4 -f lavfi -i sine=duration=4 \
    -c:v mpeg4 -c:a pcm_s16le "$work/films/Film.mkv"
native() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else echo "$1"; fi; }
run=("$program" -data-dir "$(native "$work/data")")
"${run[@]}" library add -kind videos -dlna yes "$(native "$work/films")"
"${run[@]}" -web-listen 127.0.0.1:18080 -dlna-listen 127.0.0.1:18200 >"$work/log" 2>&1 &
pid=$!

for _ in $(seq 60); do
    curl -fsS -o "$work/page" http://127.0.0.1:18080/ 2>/dev/null && break
    kill -0 "$pid"
    sleep 1
done
grep -q '<title>OMGMedia' "$work/page"

for _ in $(seq 60); do
    grep -q 'checked how pictures' "$work/log" && break
    sleep 1
done
grep 'checked how pictures' "$work/log"
if [[ $ffmpeg == basic ]]; then
    grep 'needs libx264' "$work/log"
    [[ $("${run[@]}" library list) == *films* ]]
    echo "it works, apart from converting films"
    exit 0
fi

for _ in $(seq 60); do
    # As MPEG-TS, as an MP4 can hold this picture as it is.
    curl -fsS --max-time 60 -o "$work/converted" http://127.0.0.1:18200/converted/i1.ts 2>/dev/null && break
    sleep 1
done
made=$(ffprobe -v error -show_entries stream=codec_name -of csv=p=0 "$work/converted" | tr -d '\r' | sort -u | tr '\n' ' ')
echo "converted to: $made"
[[ $made == *h264* ]]

# A backup of the running server has its library.
"${run[@]}" -web-listen 127.0.0.1:18080 health
"${run[@]}" backup "$(native "$work/backup.tar.gz")"
"$program" -data-dir "$(native "$work/restored")" restore "$(native "$work/backup.tar.gz")"
[[ $("$program" -data-dir "$(native "$work/restored")" library list) == *films* ]]
echo "it works"
