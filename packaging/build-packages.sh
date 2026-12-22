#!/usr/bin/env bash
# Builds every package from the source that's checked out.
#
#   packaging/build-packages.sh BUILD OUT_DIR
#
# BUILD is a number that's higher than the last build's, so that a package
# replaces an older one. CI uses the number of its run. The version comes from
# internal/version.
#
# It needs Go, Node, nfpm (or NFPM=/path/to/it) and makensis. To get nfpm as CI
# does:
#   go -C packaging/tools build -o /tmp/nfpm github.com/goreleaser/nfpm/v2/cmd/nfpm
#
# File names leave out the version, so that links to the rolling "latest"
# release always work. The version is inside each package.
set -euo pipefail

if [[ $# -ne 2 || ! $1 =~ ^[0-9]+$ ]]; then
    echo "usage: $0 BUILD OUT_DIR" >&2
    exit 2
fi
build=$1
mkdir -p "$2"
out=$(realpath "$2")
nfpm=${NFPM:-nfpm}
cd "$(dirname "$0")/.."
version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/version/version.go)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

make web

compile() { # compile GOOS GOARCH FILE
    echo "compiling for $1/$2"
    CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath \
        -ldflags "-s -w -X github.com/OMG-Software/OMGMedia/internal/version.build=$build" -o "$3" ./cmd/omgmedia
}
compile linux amd64 "$work/omgmedia-amd64"
compile linux arm64 "$work/omgmedia-arm64"
compile windows amd64 "$work/omgmedia.exe"

# Whoever passes on a program has to pass on the licences of what's in it.
third_party=$work/THIRD-PARTY-LICENSES.txt
{
    echo "OMGMedia contains the software below, each under its own licence."
    printf '\n==== The Go programming language ====\n\n'
    # Fedora keeps it with the other licences.
    cat "$(go env GOROOT)/LICENSE" 2>/dev/null || cat /usr/share/licenses/golang/LICENSE
    for system in linux windows; do
        GOOS=$system go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/omgmedia
    done | sort -u | while read -r path v dir; do
        printf '\n==== %s %s ====\n\n' "$path" "$v"
        texts=$(find "$dir" -maxdepth 1 -type f \( -iname 'LICEN[CS]E*' -o -iname 'COPYING*' -o -iname 'NOTICE*' \) | sort)
        [[ -n $texts ]] || { echo "no licence found for $path" >&2; exit 1; }
        while read -r text; do cat "$text"; done <<<"$texts"
    done
    printf '\n==== The web interface ====\n\n'
    cat web/dist/licenses.md
} >"$third_party"

# Fedora, RHEL and openSUSE have several packages with ffmpeg, so what's asked
# for there is the programs.
programs="/usr/bin/ffmpeg /usr/bin/ffprobe"
# name         packager   end of the release   needs
targets=(
    "fedora44    rpm       .fc44          $programs"
    "fedora45    rpm       .fc45          $programs"
    "rhel10      rpm       .el10          $programs"
    "opensuse    rpm       -              $programs"
    "ubuntu24.04 deb       ~ubuntu24.04   ffmpeg"
    "ubuntu26.04 deb       ~ubuntu26.04   ffmpeg"
    "debian13    deb       ~debian13      ffmpeg"
    "arch        archlinux -              ffmpeg"
)

for arch in amd64 arm64; do
    other=x86_64
    [[ $arch == arm64 ]] && other=aarch64
    for t in "${targets[@]}"; do
        read -r name packager suffix depends <<<"$t"
        [[ $suffix == - ]] && suffix=
        case $packager in
            deb) file=omgmedia-$name-$arch.deb ;;
            rpm) file=omgmedia-$name-$other.rpm ;;
            archlinux)
                [[ $arch == arm64 ]] && continue # Arch itself is only for x86_64
                file=omgmedia-$name-$other.pkg.tar.zst
                ;;
        esac
        config=$work/nfpm.yaml
        list=$(printf '  - %s\\n' $depends)
        sed -e "s|@BINARY@|$work/omgmedia-$arch|" -e "s|@THIRD_PARTY@|$third_party|" -e "s|^@DEPENDS@$|${list%\\n}|" \
            packaging/nfpm.yaml >"$config"
        PKG_ARCH=$arch PKG_VERSION=$version PKG_RELEASE=$build$suffix \
            "$nfpm" package --config "$config" --packager "$packager" --target "$out/$file"
    done

    # To extract and run in place.
    dir=omgmedia-$version-$build-linux-$other
    mkdir -p "$work/$dir/docs"
    install -m 0755 "$work/omgmedia-$arch" "$work/$dir/omgmedia"
    install -m 0644 README.md LICENSE "$third_party" "$work/$dir/"
    install -m 0644 docs/{airplay,backup,container,device-profiles}.md "$work/$dir/docs/"
    tar -C "$work" --owner=0 --group=0 --numeric-owner -czf "$out/omgmedia-linux-$other.tgz" "$dir"
done

dir=omgmedia-$version-$build-windows-x86_64
mkdir -p "$work/$dir/docs"
cp "$work/omgmedia.exe" "$third_party" "$work/$dir/"
cp docs/{airplay,backup,container,device-profiles}.md "$work/$dir/docs/"
# Old versions of Notepad need Windows line endings.
sed 's/$/\r/' LICENSE >"$work/$dir/LICENSE.txt"
sed 's/$/\r/' README.md >"$work/$dir/README.md"
(cd "$work" && zip -qr "$out/omgmedia-windows-x86_64.zip" "$dir")
makensis -V2 "-DVERSION=$version" "-DBUILD=$build" "-DFILES=$work/$dir" "-DOUT=$out/omgmedia-windows-x86_64-setup.exe" packaging/windows.nsi

cd "$out"
sha256sum -- *.rpm *.deb *.pkg.tar.zst *.tgz *.zip *.exe >SHA256SUMS
echo "built $version-$build:"
ls -l
