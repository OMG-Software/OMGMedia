#!/usr/bin/env bash
# Gives every fuzz target in the repository the same time, several at once.
#
#   packaging/test/fuzz.sh [TIME] [PART/PARTS]
#
# TIME is for each, such as 30s, which is the default. PART/PARTS does only some
# of them, such as 1/3. Go keeps the input of a crash in testdata/fuzz beside the
# test, and from then on every "go test" tries it.
set -euo pipefail
time=${1:-30s} part=${2:-1/1}
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

mapfile -t targets < <(grep -rHoE --include='*_test.go' '^func Fuzz[A-Za-z0-9_]*' cmd internal | sed -E 's|/[^/]*:func | |' | sort)
((${#targets[@]} > 30)) || { echo "only found ${#targets[@]} targets" >&2; exit 1; }
mine=()
for i in "${!targets[@]}"; do
    if ((i % ${part#*/} == ${part%/*} - 1)); then mine+=("${targets[i]}"); fi
done
echo "${#mine[@]} of ${#targets[@]} targets, $time each"

one() {
    read -r folder name <<<"$1"
    log=$2/${folder//\//.}.$name
    if go test "./$folder" -run '^$' -fuzz "^$name\$" -fuzztime "$3" -parallel 2 >"$log" 2>&1; then
        echo "ok   $folder $name: $(grep -o 'execs: [0-9]*' "$log" | tail -n 1)"
    else
        echo "FAIL $folder $name"
        cat "$log"
        return 1
    fi
}
export -f one
printf '%s\0' "${mine[@]}" | xargs -0 -P "$((($(nproc) + 1) / 2))" -I '{}' bash -c 'one "$@"' _ '{}' "$work" "$time"
