#!/bin/sh
# Runs once the package's files are there, at first and after each update. In
# Arch's packages this is the inside of a function, so it can't use exit.

# The user and group that the service runs as.
if command -v systemd-sysusers >/dev/null; then
    systemd-sysusers omgmedia.conf
else
    getent group omgmedia >/dev/null || groupadd --system omgmedia
    getent passwd omgmedia >/dev/null || useradd --system --gid omgmedia --no-create-home \
        --home-dir /var/lib/omgmedia --shell /usr/sbin/nologin --comment "OMGMedia media server" omgmedia
    for group in video render; do
        if getent group "$group" >/dev/null; then usermod --append --groups "$group" omgmedia; fi
    done
fi

if [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    systemctl try-restart omgmedia.service # only if it was running
fi

# Let the network in, but only once: if someone closes it again, an update must
# leave it closed. What was opened is noted, so that removing the package closes
# that and nothing else.
note=/var/lib/misc/omgmedia-firewall
if [ ! -e "$note" ]; then
    opened=
    if command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
        zone=$(firewall-cmd --get-default-zone)
        # The first time it reads what the service is, and the second what's allowed.
        firewall-cmd --quiet --reload &&
            firewall-cmd --quiet --permanent --zone="$zone" --add-service=omgmedia &&
            firewall-cmd --quiet --reload &&
            opened="firewalld $zone"
    elif command -v ufw >/dev/null; then
        # It's kept for later if ufw isn't turned on.
        ufw allow OMGMedia >/dev/null && opened=ufw
    elif command -v firewall-offline-cmd >/dev/null; then
        zone=$(firewall-offline-cmd --get-default-zone)
        firewall-offline-cmd --quiet --zone="$zone" --add-service=omgmedia && opened="firewalld $zone"
    fi
    if [ -n "$opened" ]; then
        mkdir -p /var/lib/misc
        echo "$opened" >"$note"
        echo "OMGMedia: opened the firewall for TCP ports 8080 and 8200, and UDP ports 1900, 5353 and 8200 ($opened)."
    fi
fi

if ! systemctl is-enabled --quiet omgmedia.service 2>/dev/null; then
    echo "OMGMedia: to start it, now and with the computer: sudo systemctl enable --now omgmedia"
fi
# Whatever else went wrong, the service can't do without its user.
getent passwd omgmedia >/dev/null
