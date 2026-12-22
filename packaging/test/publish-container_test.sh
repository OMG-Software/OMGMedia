#!/usr/bin/env bash
# Tries packaging/container/publish.sh with a pretend Docker, so it publishes
# nothing. An older build must never take the place of a newer one.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

cat >"$work/docker" <<'DOCKER'
#!/usr/bin/env bash
echo "$*" >>"$WORK/calls"
case "$*" in
*"inspect"*"--format"*) printf '{\n  "linux/amd64": {\n    "config": {\n      "Labels": {\n        "org.opencontainers.image.version": "%s"\n' "$(cat "$WORK/latest")" ;;
*"inspect"*) [[ -s $WORK/latest ]] || { cat "$WORK/problem" >&2; exit 1; } ;;
*"imagetools create"*) echo "$NEW" >"$WORK/latest" ;;
esac
DOCKER
chmod +x "$work/docker"

# try WHAT LATEST PROBLEM BUILD EXIT LATEST_AFTERWARDS
try() {
    printf '%s' "$2" >"$work/latest"
    echo "$3" >"$work/problem"
    : >"$work/calls"
    local status=0
    (cd "$work" && WORK=$work NEW=0.1.0-$4 PATH=$work:$PATH "$here/container/publish.sh" example.test/omgmedia 0.1.0 "$4" omgmedia:amd64) >"$work/out" 2>&1 || status=$?
    if [[ $status != "$5" || $(cat "$work/latest") != "$6" ]]; then
        echo "FAIL: $1: exit $status, latest is $(cat "$work/latest")"
        cat "$work/out"
        exit 1
    fi
    echo "ok: $1"
}

try "a newer build" 0.1.0-9 "" 10 0 0.1.0-10
try "an older build" 0.1.0-48 "" 45 0 0.1.0-48
try "the same build again" 0.1.0-45 "" 45 0 0.1.0-45
try "the first build" "" "example.test/omgmedia:latest: not found" 1 0 0.1.0-1
try "a latest that doesn't say its build" unknown "" 45 1 unknown
try "a registry that doesn't answer" "" "i/o timeout" 45 1 ""
