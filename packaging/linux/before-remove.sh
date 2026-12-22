#!/bin/sh
# Runs before the package's files go, and with some systems, before an update
# too. rpm says how many will be left, dpkg what it's doing, and Arch only calls
# this to remove it, with the version. It can't use exit there.
case $1 in
    0 | remove | *.*)
        if [ -d /run/systemd/system ]; then systemctl disable --now omgmedia.service; fi
        note=/var/lib/misc/omgmedia-firewall
        if [ -e "$note" ]; then
            read -r firewall zone <"$note"
            if [ "$firewall" = ufw ]; then
                ufw delete allow OMGMedia >/dev/null
            elif firewall-cmd --state >/dev/null 2>&1; then
                firewall-cmd --quiet --permanent --zone="$zone" --remove-service=omgmedia
                firewall-cmd --quiet --reload
            else
                firewall-offline-cmd --quiet --zone="$zone" --remove-service-from-zone=omgmedia
            fi
            rm -f "$note"
        fi
        ;;
esac
# The user stays, as its files do: /var/lib/omgmedia has the accounts, edits and
# playlists. Something else could be given its number otherwise.
true
