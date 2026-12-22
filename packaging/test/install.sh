#!/usr/bin/env bash
# Installs a package in a container, as someone would who follows the README.
# Never run it on your own computer: it adds software sources.
#
#   packaging/test/install.sh PACKAGE [FFMPEG]
#
# FFMPEG says where to get one that can convert films, where the system's own
# can't: rpmfusion, rhel, none to do without, or the name of Packman's folder for openSUSE.
set -euxo pipefail
package=$(realpath "$1") ffmpeg=${2:-}

# Mirrors are sometimes out for a moment.
try() { for _ in 1 2 3; do "$@" && return; sleep 15; done; return 1; }

# openSUSE's are for longer: while a new snapshot of Tumbleweed arrives, its
# index names files that aren't there yet.
try_long() { for wait in 15 30 60 120 180 180; do "$@" && return; sleep "$wait"; done; "$@"; }

case $package in
    *.rpm)
        if command -v zypper >/dev/null; then
            if [[ -n $ffmpeg ]]; then
                zypper --non-interactive addrepo --refresh --priority 90 \
                    "https://ftp.gwdg.de/pub/linux/misc/packman/suse/openSUSE_$ffmpeg/Essentials/" packman
                try_long zypper --non-interactive --gpg-auto-import-keys refresh
                try zypper --non-interactive install --allow-vendor-change --from packman ffmpeg
            fi
            # 106 means that it's installed, but that a source was left out.
            try zypper --non-interactive install --allow-unsigned-rpm "$package" curl || [[ $? == 106 ]]
        else
            fusion=https://download1.rpmfusion.org/free
            case $ffmpeg in
                rpmfusion) try dnf install -y "$fusion/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm" ;;
                none)
                    rpm --install --nodeps "$package"
                    exit
                    ;;
                rhel)
                    try dnf install -y dnf-plugins-core
                    dnf config-manager --set-enabled crb
                    try dnf install -y https://dl.fedoraproject.org/pub/epel/epel-release-latest-10.noarch.rpm
                    try dnf install -y "$fusion/el/rpmfusion-free-release-10.noarch.rpm"
                    ;;
            esac
            if [[ $ffmpeg == r* ]]; then try dnf install -y ffmpeg; fi
            try dnf install -y --nogpgcheck "$package"
        fi
        ;;
    *.deb)
        try apt-get update
        try apt-get install -y --no-install-recommends "$package" curl
        ;;
    *.pkg.tar.zst)
        try pacman -Syu --noconfirm
        pacman -U --noconfirm "$package"
        ;;
esac
