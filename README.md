# OMGMedia

OMGMedia is a media server for your home. It takes the films, music and photos on one computer and makes them available to everything else on your network:

- **In a web browser**, on any computer, phone or tablet. This is also where you manage your media.
- **On TVs, consoles and media players**, which find the server by themselves and browse it with their own menus. It's DLNA-compatible.
- **Sent from the browser to a TV, speaker, Chromecast or FCast receiver.** The web page becomes the remote control, and playing goes on when you close it.

What a device can't play is converted as it plays, with your graphics card if it can help. The next time, there's a [copy ready](#copies-for-devices-that-cant-play-a-film). Your media stays on your network, there's no subscription, and it's all one program. It contacts nothing on the internet unless you turn on [posters and album covers](#posters-and-album-covers-from-the-internet) for a library.

> [!IMPORTANT]
> **OMGMedia is new, and hasn't been tried on a real TV, console, speaker, Chromecast or FCast receiver yet.** It has only been tested with browsers, other software and pretend devices. [Tell us](https://github.com/OMG-Software/OMGMedia/issues) how it goes with yours.

**Contents:** [What it does](#what-it-does) · [Set it up](#set-it-up) · [Use it on your devices](#use-it-on-your-devices) · [Privacy and safety](#privacy-and-safety) · [Update, back up and remove](#update-back-up-and-remove) · [Settings](#settings) · [When something doesn't work](#when-something-doesnt-work) · [Development](#development)

## What it does

- Plays films, series, music and photos, and remembers where each person stopped.
- Moves a film from the browser to a TV and back, at the same place.
- Shows subtitles, from files beside a film or from inside it, and lets you choose the sound track.
- Keeps itself up to date when files are added, renamed or removed.
- Gets posters and album covers from the internet, for the libraries that you choose. No library does at first.
- Lets you edit titles and pictures, upload, rename, move, delete and restore, if you allow that.
- Has playlists, search, and accounts for the people at home.

It doesn't do live TV, copy-protected media or access from outside your home, and it doesn't fetch descriptions, ratings or titles from the internet.

## Set it up

### What you need

- A computer that stays on while you're watching, with **Linux** or **Windows 10 or 11**. It's developed and mostly used on Linux.
- **ffmpeg** with `ffprobe`, which reads and converts your media. The steps below install it.

### Install it

Everything is on the [**latest release**](https://github.com/OMG-Software/OMGMedia/releases/tag/latest) page, which is replaced each time the project changes and passes its tests. Download the file for your system, open a terminal where it is, and use the commands for it here. If you aren't sure which processor you have, it's `x86_64`, also called `amd64`, in nearly every PC, and `aarch64` or `arm64` in a Raspberry Pi.

The packages aren't signed yet, so your system may warn you about that. The page has a `SHA256SUMS` file to check them with.

<details>
<summary><b>Windows</b></summary>

1. Install ffmpeg: open **Terminal** and type `winget install Gyan.FFmpeg`.
2. Run `omgmedia-windows-x86_64-setup.exe`. As it isn't signed, Windows may say that it protected your PC. Choose **More info**, then **Run anyway**. It offers to open Windows' firewall for private networks.
3. Open **OMGMedia server** in the Start menu. Keep its window open: closing it stops the server.
4. If Windows asks whether it may use the network, allow **private networks**.

Or extract `omgmedia-windows-x86_64.zip` anywhere, and run `omgmedia.exe`.

</details>

<details>
<summary><b>Fedora 44 and 45</b></summary>

Fedora's own ffmpeg can't make H.264, which converting films needs. The one from [RPM Fusion](https://rpmfusion.org/) can:

```bash
sudo dnf install "https://download1.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm"
sudo dnf install --allowerasing ffmpeg
sudo dnf install --nogpgcheck ./omgmedia-fedora$(rpm -E %fedora)-$(uname -m).rpm
```

</details>

<details>
<summary><b>RHEL 10, AlmaLinux, Rocky Linux and CentOS Stream 10</b></summary>

ffmpeg comes from [EPEL](https://docs.fedoraproject.org/en-US/epel/) and [RPM Fusion](https://rpmfusion.org/). They need the CodeReady Builder repository, which is called `crb`. On RHEL itself, EPEL's page says how to turn it on in place of the first line.

```bash
sudo dnf config-manager --set-enabled crb
sudo dnf install https://dl.fedoraproject.org/pub/epel/epel-release-latest-10.noarch.rpm
sudo dnf install https://download1.rpmfusion.org/free/el/rpmfusion-free-release-10.noarch.rpm
sudo dnf install ffmpeg
sudo dnf install --nogpgcheck ./omgmedia-rhel10-$(uname -m).rpm
```

</details>

<details>
<summary><b>openSUSE Leap 16 and Tumbleweed</b></summary>

openSUSE's own ffmpeg can't make H.264, which converting films needs. The one from [Packman](https://en.opensuse.org/Additional_package_repositories#Packman) can. For Leap, put `Leap_16.0` in place of `Tumbleweed`:

```bash
sudo zypper addrepo -cfp 90 https://ftp.gwdg.de/pub/linux/misc/packman/suse/openSUSE_Tumbleweed/Essentials/ packman
sudo zypper install --allow-vendor-change --from packman ffmpeg
sudo zypper install --allow-unsigned-rpm ./omgmedia-opensuse-$(uname -m).rpm
```

</details>

<details>
<summary><b>Ubuntu 24.04 and 26.04, and Debian 13</b></summary>

This installs ffmpeg too. Put in the name of the file that you downloaded:

```bash
sudo apt install ./omgmedia-ubuntu26.04-amd64.deb
```

</details>

<details>
<summary><b>Arch Linux</b></summary>

This installs ffmpeg too:

```bash
sudo pacman -U omgmedia-arch-x86_64.pkg.tar.zst
```

</details>

<details>
<summary><b>Any other Linux, without installing</b></summary>

Install ffmpeg with your system's own tools. Then extract and run it:

```bash
tar -xzf omgmedia-linux-x86_64.tgz
cd omgmedia-*-linux-x86_64
./omgmedia
```

</details>

<details>
<summary><b>Docker or another container</b></summary>

[Running OMGMedia in a container](docs/container.md) has the commands. It has to use the host's network, or devices won't find it. So it's for Linux: with Docker Desktop on Windows or macOS, only the web page can be expected to work.

</details>

<details>
<summary><b>From source</b></summary>

You need **Go 1.27.5** or newer, **Node.js 24**, `git`, `make` and ffmpeg.

```bash
git clone https://github.com/OMG-Software/OMGMedia.git
cd OMGMedia
make build
./bin/omgmedia
```

That makes one program, `bin/omgmedia`, which has everything in it. You can copy it anywhere.

</details>

### Start it

On Windows, use the Start menu. If you extracted or built it on Linux, run `omgmedia`, and it runs as you.

The Linux packages come with a service, which runs as a user of its own, `omgmedia`. This starts it now, and with the computer:

```bash
sudo systemctl enable --now omgmedia
```

- **Its settings** are in `/etc/omgmedia/config.toml`, and its data is in `/var/lib/omgmedia`.
- **Its log:** `sudo journalctl -u omgmedia`.
- **After a change to its settings:** `sudo systemctl restart omgmedia`.

#### Let it read your media

The user `omgmedia` can only open what everyone on the computer can, which often leaves out home folders. If your films are in `~/Videos`, this lets it pass through your home folder, without seeing what's there, and read the films:

```bash
sudo setfacl -m u:omgmedia:x "$HOME"
```

```bash
sudo setfacl -R -m u:omgmedia:rX,d:u:omgmedia:rX ~/Videos
```

If you want to upload, rename or delete files in the web page as well, use this for the second one. It also lets you change what `omgmedia` puts there:

```bash
sudo setfacl -R -m u:omgmedia:rwX,d:u:omgmedia:rwX,d:u:$USER:rwX ~/Videos
```

`setfacl` is in the package `acl`. A drive that your desktop opens when you click on it is often for you alone, and only there while you're logged in. For media, add it to `/etc/fstab` instead.

<details>
<summary><b>If you had a package from before 22 December 2026</b></summary>

Those ran the service as you. Stop that one first, before you install the new package:

```bash
systemctl --user disable --now omgmedia
```

Then install the new package, and before you start it, take your accounts and libraries along:

```bash
sudo install -d -o omgmedia -g omgmedia -m 700 /var/lib/omgmedia
```

```bash
sudo cp -a ~/.local/share/omgmedia/. /var/lib/omgmedia/ && sudo chown -R omgmedia:omgmedia /var/lib/omgmedia
```

If you had settings in `~/.config/omgmedia/config.toml`, put them in `/etc/omgmedia/config.toml`.

</details>

### Set up the first account

Starting it tells the devices on your network that it's there. They only see libraries that you choose to share.

1. On the same computer, open **<http://localhost:8080>**. From another one, open `http://` followed by [the server's address](#use-it-on-your-devices) and `:8080`.
2. Choose a name and a password. This first account is an admin, and **whoever gets there first makes it**. So do this right after you start the server, and before you put a proxy in front of it.
3. Choose **Add your first library**. Say whether it holds videos, music or photos, pick the folder, and decide whether TVs may see it.

Things appear while the folder is being read. You can add more libraries under **Settings**, and accounts for other people under **Settings → People**.

If it can't open the folder, [let it read your media](#let-it-read-your-media).

### Let other devices reach it

The computer's firewall has to let these in from your home network:

| Port | For |
|---|---|
| TCP 8080 | The web page |
| TCP 8200 | TVs, speakers, consoles, Chromecasts and FCast receivers |
| UDP 1900 | Being found by TVs |
| UDP 5353 | Finding Chromecasts and FCast receivers |
| UDP 8200 | Answers from TVs, when the server looks for them |

- **The Linux packages open them** when they're installed, if you have `firewalld` (Fedora, RHEL, openSUSE) or `ufw` (Ubuntu, Debian, Arch). With `firewalld`, that's in the default zone. They do it once, so if you close them again, an update leaves them closed.
- **The Windows installer offers to open them** for private networks, and Windows asks for permission. If you say no, or use the zip, Windows asks when OMGMedia first starts. If other devices still can't reach it, check that Windows has your home network as private, under **Settings → Network & internet**.
- **If you extracted or built it on Linux,** or choose other ports in the settings, open them yourself. With `firewalld`:

  ```bash
  sudo firewall-cmd --permanent --add-port={8080/tcp,8200/tcp,1900/udp,5353/udp,8200/udp} && sudo firewall-cmd --reload
  ```

  With `ufw`, putting in your own network's address:

  ```bash
  sudo ufw allow from 192.168.1.0/24
  ```

To close what a package opened, use `sudo firewall-cmd --permanent --remove-service=omgmedia && sudo firewall-cmd --reload`, or `sudo ufw delete allow OMGMedia`.

**Never forward these ports on your router.** Port 8200 has no login. To watch from elsewhere, use a VPN to your home.

## Use it on your devices

Find the server's address first. On Linux, `ip -brief address` shows it, for example `192.168.1.20`, and on Windows, `ipconfig` does, as the IPv4 address. Devices have to be on the same network, and not on a guest Wi-Fi.

| Device | How |
|---|---|
| Computer, phone or tablet | [Web browser](#computers-phones-and-tablets) |
| Smart TV | [Its own media player](#tvs-consoles-and-media-players), or [send to it from the browser](#send-it-to-a-tv-speaker-or-chromecast) |
| Chromecast, Google TV | [Send to it from the browser](#send-it-to-a-tv-speaker-or-chromecast) |
| Computer, Android TV or other screen with an [FCast](https://fcast.org) receiver app | [Send to it from the browser](#send-it-to-a-tv-speaker-or-chromecast) |
| Games console, streaming stick or box | [An app that supports DLNA](#tvs-consoles-and-media-players) |
| Network speaker or receiver | [Send to it from the browser](#send-it-to-a-tv-speaker-or-chromecast), if it supports DLNA or Google Cast |
| Music app on a phone or computer | [Apps for Subsonic servers](#music-apps) |
| Apple TV | [An app that supports DLNA](#tvs-consoles-and-media-players), such as VLC. AirPlay [isn't supported](docs/airplay.md) |

### Computers, phones and tablets

Open `http://` followed by the server's address and `:8080`, such as `http://192.168.1.20:8080`, and log in. There's nothing to install. On a phone, add the page to the home screen to find it again easily.

In the player, choose the quality, subtitles and sound track with the buttons at the bottom. With a keyboard:

| Key | Does |
|---|---|
| Space or `k` | Play or pause |
| ← → | Back or forward 10 seconds |
| ↑ ↓ | Volume |
| `m` | Sound off or on |
| `f` | Full screen |
| `c` | Subtitles off or on |
| `n`, `p` | Next, previous |
| Esc | Leave the player |

### TVs, consoles and media players

These need a library that you chose to share. You can change that at any time by editing it under **Settings → Libraries**.

1. On the device, open its media player, or the list of inputs or sources. The name differs: look for "Media Player", "Media Servers", "Connected devices" or "DLNA".
2. Choose **OMGMedia**, followed by the name of the computer.
3. Browse to something, and play it.

If the device has no such thing, install an app that supports DLNA or UPnP. **VLC** and **Kodi** are free and exist for most systems:

- **VLC on a computer:** View → Playlist → Local Network → Universal Plug'n'Play.
- **VLC on a phone or TV:** look for the local network under Browse or Network.
- **Kodi:** Videos → Files → Add videos → Browse → UPnP devices.

### Send it to a TV, speaker or Chromecast

1. In the browser, open a film, song or playlist, and choose **Play on…**. You can also use the cast button in the player while something is playing.
2. Choose the device. It has to be on, and can take a few seconds to appear.
3. Use the bar at the bottom of the page to pause, move, change the volume, or choose subtitles and sound. **Play here instead** brings it back to the browser.

You can close the browser, and it plays on. Anyone who's logged in can control it. This works for libraries that aren't shared too: only the thing you play is made available to the device, for a limited time.

Chromecasts need an internet connection to start, because they load their player from Google. The media itself stays on your network. FCast receivers don't need the internet for this.

An **FCast receiver** is a free app that makes a computer or TV box a screen to send things to. Install it there and start it, and it appears in the list like a TV. The server connects to it on TCP port 46899, so a firewall on *that* machine has to let this in, along with UDP 5353. Older ones can't be sent subtitles, so those are drawn onto the picture. Like a TV, a receiver does as anyone on your network says.

Photos can't be sent to a device yet.

### Music apps

Apps made for Subsonic, OpenSubsonic or Navidrome servers can play your music, with your playlists and stars, and most can save songs for when you're away. No real app has been tried with OMGMedia yet, so [tell us](https://github.com/OMG-Software/OMGMedia/issues) how yours does.

1. In the browser, open **Settings → Music apps**, and choose **Make an app password**. Your own password doesn't work in apps.
2. In the app, add a server of the kind OpenSubsonic, Subsonic or Navidrome. Type the address of the web page, such as `http://192.168.1.20:8080`, your user name, and the app password.

Make a password for each app. If you lose a phone, remove its password on the same page, and it's cut off at once. An app password opens your music, playlists and stars, but not the web page, your films or your settings.

With an address that starts with `http`, the app password isn't encrypted on its way, so only use apps on a network that you trust.

### Let people in without a login

Visitors can look around and play things without an account. An admin turns this on in two steps, both under **Settings**:

1. **Edit** each library that they may see, and tick **Make this library public**.
2. Under **Guests**, tick **Enable guest access**.

Anyone who can open the web page then sees the public libraries, and only those. Guests can't change anything, send things to a TV, or see playlists and what others are playing. The server doesn't remember where they stopped. Everything else still needs a login, which is at the top of the page.

This is apart from sharing a library with TVs, which never log in. A library can be either, both or neither.

### Manage your media

Titles, tags and pictures can be edited at once, and your files aren't touched by that.

To upload files, open the library, or a folder in it, and press **Upload**. Only admins can. New libraries are read-only, so the first time you're asked whether to allow it.

That also lets admins rename, move and delete files. It's the same as **Let admins change the files** when you edit the library under **Settings → Libraries**, where you can turn it off again. Try it on a copy first. Deleted files wait in the library's trash until an admin deletes them for good.

### Posters and album covers from the internet

A library can get pictures from the internet for whatever has none of its own. It's off for every library at first. An admin can turn it on when adding one, or later under **Settings → Libraries → Edit**, with **Get posters from the internet** or **Get album covers from the internet**. It's for that library only. The browser, TVs and music apps then all show them.

| For | It asks | What's sent |
|---|---|---|
| Films | [TMDB](https://www.themoviedb.org), with a key of your own | Title and year |
| Series | [TVmaze](https://www.tvmaze.com) | Name |
| Albums | [MusicBrainz](https://musicbrainz.org) and the [Cover Art Archive](https://coverartarchive.org) | Artist and album |

- **What leaves your network** is what's in the table, and nothing about you, your files or what you play. As with any website, these services see your internet address. If a library's names are private, leave it off.
- **Your own pictures come first:** one that you chose, then one beside the file, then one inside it. Nothing is asked about what has one of these. Your files never change.
- **It only takes a picture if it's sure** that it's the right one, so some things stay without. It goes by titles, so correcting one makes it look again.
- **A wrong one:** choose **Edit** on the page of a film or song, or **Picture** on that of an album or series, and then **Not this one**. It isn't taken again, unless you choose **Look again** there.
- **It takes its time.** The services want no more than about one question a second, so a big library can take hours.
- **Turning it off** stops it at once, and deletes the pictures that came from the internet.

**Films need a key,** as TMDB wants to know who asks. It's free for personal use:

1. Make an account at [TMDB](https://www.themoviedb.org/signup), and ask for a key in its [API settings](https://www.themoviedb.org/settings/api).
2. Paste the API key or the API read access token under **Settings → Pictures from the internet**. The server tries it before it keeps it.

The key stays on the server, and isn't shown again. Removing it deletes the posters that came from TMDB. That section also shows how much was found, and the last problem.

This product uses the TMDB API but is not endorsed or certified by TMDB. Posters of series come from TVmaze, under [CC BY-SA](https://creativecommons.org/licenses/by-sa/4.0/).

### Copies for devices that can't play a film

Converting a film while it plays is hard work for a small computer, and moving about in it doesn't work on every TV. So after a film had to be converted for someone, the server makes a copy of it that nearly every device plays, when it has nothing better to do. Your own files are never changed.

Edit a library under **Settings → Libraries** to choose which of its films get one:

- **None.**
- **Those that had to be converted when someone played them.** This is the default.
- **Every film that common devices can't play.** For a large library this can take days, and a lot of room.

**Settings → Prepared copies** shows what's being made and how much room the copies take, and lets an admin delete them. A film's own page has a button to make its copy at once.

Two hours in 1080p take about 4 to 7 GB. By default all copies together take at most 100 GB, and always leave 10 GB free on the drive. When there's no more room, the one that was played longest ago goes first. They're in `prepared` in the data directory. To keep them on another drive, set `prepared.dir` to a folder outside your libraries that no other server uses, and where the server may write. For the service, give it to its user: `sudo chown omgmedia: /mnt/big/copies`.

A copy is in 1080p at most, with sound in stereo, unless the film's own sound suits. Devices that can play something better still get that.

### Devices that misbehave

**Settings → Devices** lists what has connected. For each device, an admin can limit the quality, draw subtitles onto the picture, choose another profile, or block it. [Device profiles](docs/device-profiles.md) are small text files that say how to treat a device, and you can write your own.

## Privacy and safety

- **Guest access is off at first.** With it, everyone who can open the web page sees your public libraries. If people can reach that page from outside your home, so can guests.
- **Everyone on your network can open what you share with devices**, because TVs can't log in. Keep a library private if that's not what you want. It then only shows to people who log in.
- **The web page uses plain HTTP** unless you give it a certificate, so passwords could be read by others on the network. Set `web.tls_cert` and `web.tls_key` to use HTTPS.
- **Libraries are read-only** until an admin says otherwise.
- **Nothing goes to the internet,** unless an admin lets a library [get pictures from there](#posters-and-album-covers-from-the-internet) or saves a key for it. Then only names and years are sent. Chromecasts contact Google by themselves.

## Update, back up and remove

**Update:** make a backup, and then install the newer file as you did the first one. On Windows, close the server's window first. On Linux, the service restarts by itself if it's running. An older version can't open the data of a newer one, so the backup is your way back.

**Back up:** accounts, edits, playlists and history go into one file, while the server runs. For the service in the Linux packages:

```bash
sudo omgmedia -config /etc/omgmedia/config.toml backup ~/omgmedia-$(date +%F).tar.gz
```

[Backing up, restoring and updating](docs/backup.md) has the commands for other systems, what's in the file, and how to put it back. Keep it safe, as whoever has it can use your app passwords for music and your key for TMDB. Your media isn't in it.

**Remove:** your media is never touched, and what OMGMedia kept about it stays until you delete that yourself.

- **Fedora, RHEL:** `sudo dnf remove omgmedia`. **openSUSE:** `sudo zypper remove omgmedia`. **Ubuntu, Debian:** `sudo apt remove omgmedia`. **Arch:** `sudo pacman -R omgmedia`. That stops the service, and closes the firewall if the package opened it.
- **Windows:** under **Settings → Apps**, or in the Start menu.

What's left is the data (`/var/lib/omgmedia`, `~/.local/share/omgmedia`, or `%LocalAppData%\omgmedia` on Windows), the settings, and on Linux the user `omgmedia`. To delete those of the Linux packages for good:

```bash
sudo rm -r /var/lib/omgmedia /etc/omgmedia; sudo userdel omgmedia
```

## Settings

The defaults suit most homes. Settings go in `/etc/omgmedia/config.toml` for the service in the Linux packages, in `~/.config/omgmedia/config.toml` if you run it yourself, or on Windows, in `%AppData%\omgmedia\config.toml`:

```toml
data_dir = "/srv/omgmedia"   # default: ~/.local/share/omgmedia, or %LocalAppData%\omgmedia. The service uses /var/lib/omgmedia

[web]
listen = ":8080"

[dlna]
name = "Living room server"  # what TVs show
# enabled = false            # not found by devices, and can't play on them

[transcode]
max_jobs = 2                 # how much is converted at once

[prepared]
max_gb = 100                 # most room for copies of films, or 0 for none
leave_gb = 10                # always left free on their drive
# dir = "/mnt/big/copies"    # default: prepared, in the data directory
```

Each one is also a flag and an environment variable: `web.listen` is `-web-listen` and `OMGMEDIA_WEB_LISTEN`. To see them all:

```bash
omgmedia -help
```

## When something doesn't work

| Problem | Try |
|---|---|
| Another device can't open the web page | Check the address and the firewall. Use `http://`, not `https://` |
| "This server doesn't go by that name" | Use the IP address, or add the name to `web.allowed_hosts` |
| The TV doesn't list the server | Is a library shared? Is the TV on the same network, not guest Wi-Fi? Is UDP 1900 open? Then turn the TV off and on |
| The TV finds the server but can't open it | Open TCP 8200 |
| A TV, Chromecast or FCast receiver isn't under **Play on…** | Turn it on and wait two minutes. Is UDP 8200 open for a TV, or UDP 5353 for the others? |
| It runs in a container or virtual machine, and no devices are found | Use the host's network, or a bridged one. Devices are found with multicast, which others don't pass on. [More about containers](docs/container.md#why-it-needs-the-hosts-network) |
| `dlna.listen: address already in use` | Another media server is running. Stop it, or choose another port with `-dlna-listen :8201` |
| "permission denied" for a folder, and "the server runs as the user omgmedia" | [Let it read your media](#let-it-read-your-media) |
| "ffprobe is needed to read media" | Install ffmpeg, as described above. On Windows, then open a new window |
| Films that need converting don't play, and the log says "needs libx264" | Your ffmpeg can't make H.264. Install one that can, as described for your system above |
| A film won't play, or stutters | Choose a lower quality. **Settings → Converting** shows what's being converted, and why |
| "There isn't enough room" for a copy | Raise `prepared.max_gb`, free some room, or set `prepared.dir` to a folder on a larger drive |
| Films have no posters, but series do | Films need a [key for TMDB](#posters-and-album-covers-from-the-internet) |
| No subtitles on the TV | Turn on **Draw them onto the picture**, in the subtitle choices |

If that doesn't help, start the server with `-log-level debug`, or make a recording of the device under **Settings → Devices**. It leaves out private details, but look through it before you add it to an [issue](https://github.com/OMG-Software/OMGMedia/issues).

## Development

```bash
make check   # formatting, linters and tests
make dev     # run it, with its data in .dev/
```

- [AGENTS.md](AGENTS.md) has the commands, rules and protocol details.
- [The implementation plan](docs/implementation-plan.md) has the design, what's built and what comes next.

## Licence

[GPLv3](LICENSE). OMGMedia isn't certified by, or connected with, the DLNA organisation, Google or Apple.

This application is an independent community implementation of the FCast protocol. It is not affiliated with FUTO. FCast is a registered trademark of FUTO.
