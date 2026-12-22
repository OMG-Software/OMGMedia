# Running OMGMedia in a container

The image is `ghcr.io/omg-software/omgmedia`, for x86_64 and aarch64 processors. It's Alpine Linux with OMGMedia and an ffmpeg that can make H.264. Each change to the project that passes its tests makes a new `latest`. There's also a tag for each version, such as `0.1.0-123`.

> [!NOTE]
> If Docker answers `denied` or `unauthorized`, the image isn't public yet. Until it is, use [a package or the tgz](../README.md#install-it).

It has only been tested with Docker on Linux, on GitHub's computers. No TV has been tried.

## Start it

Put your own folders in place of `/srv/films` and `/srv/music`:

```bash
docker run --detach --name omgmedia --restart unless-stopped \
  --network host \
  --volume omgmedia:/data \
  --volume /srv/films:/media/films:ro \
  --volume /srv/music:/media/music:ro \
  ghcr.io/omg-software/omgmedia:latest
```

Or with Compose:

```yaml
services:
  omgmedia:
    image: ghcr.io/omg-software/omgmedia:latest
    restart: unless-stopped
    network_mode: host
    volumes:
      - omgmedia:/data
      - /srv/films:/media/films:ro
      - /srv/music:/media/music:ro
    # It needs no rights beyond those of its user.
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    read_only: true
volumes:
  omgmedia:
```

Then open <http://localhost:8080> on that computer, and go on with [the first account](../README.md#set-up-the-first-account). In the web page, your films are in `/media/films`. From another computer you also need the `setup_code`, which `docker logs omgmedia` shows.

[Open the firewall](../README.md#let-other-devices-reach-it) yourself, as no package does it for you.

## Why it needs the host's network

TVs, Chromecasts and FCast receivers are found with multicast, which Docker's own networks don't pass on. They also have to be told an address that they can reach, and inside such a network the server only knows its address there. So with `--publish` in place of `--network host`, the web page works, but devices don't find the server, and it doesn't find them.

- **Docker Desktop,** on Windows and macOS, runs containers in a virtual machine. Even with its own setting for host networking, that machine isn't on your home network, so don't expect devices to be found. On Windows, use [the installer](../README.md#install-it) instead. There's no package for macOS.
- **A `macvlan` network** gives the container an address of its own on your network, and should do. We haven't tried it.

Other media servers on the same computer may want the same ports. Choose others with `--env OMGMEDIA_WEB_LISTEN=:8090` and `--env OMGMEDIA_DLNA_LISTEN=:8201`.

## Who it runs as

It runs as user and group 1000, never as root. That's the first person on most Linux computers, so it can usually read what's yours. If your media belongs to someone else, let everyone read it, or run it as them with `--user 1001:1001`. The data then needs a folder that they own, in place of the volume: `--volume /srv/omgmedia:/data`.

To upload, rename or delete files from the web page, leave out `:ro` for that folder, and make sure that the user may write there.

With SELinux, as on Fedora and RHEL, a container can't read your files until they're labelled for it. `--security-opt label=disable` leaves the labels as they are, which is better for a folder that other programs use too.

## Settings

Everything in [the settings](../README.md#settings) can be given as an environment variable, such as `--env OMGMEDIA_DLNA_NAME="Living room server"`.

The image has no drivers for graphics cards, so films are converted by the processor. For one that can help, use a package instead.

Docker checks every half minute if the server is well. `docker ps` shows the result.

## Update it

```bash
docker pull ghcr.io/omg-software/omgmedia:latest
```

Then `docker rm --force omgmedia`, and start it again with the same command as before. With Compose, it's `docker compose pull` and `docker compose up --detach`. The data stays in its volume.

## Back it up

[What's in a backup](backup.md), and what isn't. This makes one while the server runs, and copies it out:

```bash
docker exec omgmedia omgmedia backup /data/backup.tar.gz
docker cp omgmedia:/data/backup.tar.gz ./omgmedia-backup.tar.gz
docker exec omgmedia rm /data/backup.tar.gz
```

To restore it, use a new volume, and then start the server with that one:

```bash
docker run --rm --volume omgmedia-new:/data --volume "$PWD:/backup:ro" --user 0 \
  ghcr.io/omg-software/omgmedia:latest restore /backup/omgmedia-backup.tar.gz
```

## What's in it

The image holds [Alpine's own ffmpeg](https://pkgs.alpinelinux.org/packages?name=ffmpeg), which is under the GPL, as x264 is. Alpine publishes [its source and how it's built](https://gitlab.alpinelinux.org/alpine/aports). OMGMedia's licence, and those of what's in it, are in `/usr/share/licenses/omgmedia`.

It's only built again when OMGMedia changes, so between two builds it doesn't get Alpine's newest fixes.

## For the owner of the repository

CI publishes the image in the job **Publish the container image**, after the release. A new package on GitHub starts out private, whatever the repository is. Until it's made public, only people with access can fetch it: open the package's page under the organisation's **Packages**, then **Package settings → Change visibility → Public**. If that's greyed out, an owner of the organisation has to allow public packages first, under **Settings → Packages**.

If GitHub refuses to publish, the job says so in a warning, and the release isn't affected. That happened the first time, on 2026-12-22, and running the job again was enough. If it isn't, check under the organisation's **Settings → Actions → General** that workflows may be given write access, and in the package's settings, under **Manage Actions access**, that this repository has the role **Write**.
