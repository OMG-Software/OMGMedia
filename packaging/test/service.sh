#!/usr/bin/env bash
# Checks the service of an installed package, on a computer with systemd and a
# firewall: its user, updating it and removing it. Run it as root.
# Never on your own computer: it removes the package, and shares a film.
#
#   packaging/test/service.sh PACKAGE firewalld|ufw
set -euxo pipefail
package=$(realpath "$1") firewall=$2
unit=omgmedia.service

update() {
    case $package in
        *.rpm) rpm --upgrade --replacepkgs --nodeps --nosignature "$package" ;;
        *.deb) dpkg --install "$package" ;;
    esac
}
remove() {
    case $package in
        *.rpm) rpm --erase omgmedia ;;
        *.deb) dpkg --remove omgmedia ;;
    esac
}
is_open() {
    case $firewall in
        firewalld) firewall-cmd --query-service=omgmedia && firewall-cmd --permanent --query-service=omgmedia ;;
        ufw) ufw show added | grep "allow OMGMedia" ;;
    esac
}
close() {
    case $firewall in
        firewalld) firewall-cmd --permanent --remove-service=omgmedia && firewall-cmd --reload ;;
        ufw) ufw delete allow OMGMedia ;;
    esac
}
answers() {
    for _ in $(seq 60); do
        if [[ $(curl -fsS http://127.0.0.1:8080/ 2>/dev/null) == *"<title>OMGMedia"* ]]; then return; fi
        sleep 1
    done
    journalctl --no-pager -u $unit
    return 1
}

# Installing made the user and opened the firewall, but started nothing.
id omgmedia
[[ $(getent passwd omgmedia | cut -d: -f6,7) == /var/lib/omgmedia:*nologin ]]
if systemctl is-active $unit || systemctl is-enabled $unit; then exit 1; fi
is_open

# Tests keep to this computer.
sed -i 's|^# \[dlna\]|[dlna]|; s|^# listen = ":8200"|listen = "127.0.0.1:8200"|' /etc/omgmedia/config.toml
grep '^listen = "127' /etc/omgmedia/config.toml

systemctl enable --now $unit
answers
pid=$(systemctl show --property MainPID --value $unit)
[[ $(ps -o user= -p "$pid") == omgmedia ]]
[[ $(stat -c '%U:%G %a' /var/lib/omgmedia) == "omgmedia:omgmedia 700" ]]

# It converts a film, as its own user.
mkdir -p /srv/films
ffmpeg -v error -f lavfi -i testsrc2=size=320x180:rate=25:duration=4 -f lavfi -i sine=duration=4 \
    -c:v mpeg4 -c:a pcm_s16le /srv/films/Film.mkv
touch -d '1 hour ago' /srv/films/Film.mkv
chmod -R a+rX /srv/films
runuser -u omgmedia -- omgmedia -config /etc/omgmedia/config.toml library add -kind videos -dlna yes /srv/films
systemctl restart $unit
answers
for _ in $(seq 60); do
    # As MPEG-TS, as an MP4 can hold this picture as it is.
    curl -fsS --max-time 60 -o /tmp/converted http://127.0.0.1:8200/converted/i1.ts 2>/dev/null && break
    sleep 1
done
[[ $(ffprobe -v error -show_entries stream=codec_name -of csv=p=0 /tmp/converted) == *h264* ]]

# As the documentation says: back it up while it runs, lose everything, and put
# it back.
omgmedia -config /etc/omgmedia/config.toml backup /root/omgmedia-backup.tar.gz
[[ $(stat -c '%U %a' /root/omgmedia-backup.tar.gz) == "root 600" ]]
systemctl stop $unit
find /var/lib/omgmedia -mindepth 1 -delete
omgmedia -config /etc/omgmedia/config.toml restore /root/omgmedia-backup.tar.gz
[[ -z $(find /var/lib/omgmedia ! -user omgmedia) ]]
systemctl start $unit
answers
[[ $(runuser -u omgmedia -- omgmedia -config /etc/omgmedia/config.toml library list) == */srv/films* ]]

# An update restarts it, keeps the settings, and leaves a closed firewall closed.
close
pid=$(systemctl show --property MainPID --value $unit)
update
answers
[[ $(systemctl show --property MainPID --value $unit) != "$pid" ]]
systemctl is-enabled $unit
grep '^listen = "127' /etc/omgmedia/config.toml
if is_open; then exit 1; fi

# Removing it stops it, closes the firewall, and keeps the data and its user.
rm /var/lib/misc/omgmedia-firewall
update
is_open
remove
if systemctl is-active $unit || is_open; then exit 1; fi
[[ ! -e /usr/bin/omgmedia && ! -e /var/lib/misc/omgmedia-firewall ]]
[[ $(stat -c %U /var/lib/omgmedia/omgmedia.db) == omgmedia ]]
echo "the service works"
