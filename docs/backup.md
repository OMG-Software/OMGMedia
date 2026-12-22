# Backing up, restoring and updating

## What's worth keeping

`omgmedia backup` puts all of this in one file:

- **The database:** accounts, libraries, titles and pictures that you changed, playlists, stars, history, and what's in the trash.
- **The key for app passwords,** so that music apps still get in after a restore.
- **The key for TMDB,** if you gave the server one for posters of films.
- **Your own device profiles.**
- **The settings file,** if there is one.

These aren't in it:

- **Your media.** Back that up yourself.
- Thumbnails, extracted subtitles, and [prepared copies](../README.md#copies-for-devices-that-cant-play-a-film), which the server makes again.
- **Posters and album covers from the internet.** The server gets them again, for the libraries that have this turned on. Those that you turned down stay turned down.
- **A certificate** and its key, if you set `web.tls_cert` and `web.tls_key`.

The server can go on running meanwhile. The command never replaces a file, so give each backup a new name.

**Keep a backup as safe as the server itself.** It holds the app passwords, the key for TMDB and everyone's history. The passwords of accounts are only there as hashes. On Linux, nobody but you can open the file that it makes.

## Make a backup

**The service from the Linux packages.** Root can read its data:

```bash
sudo omgmedia -config /etc/omgmedia/config.toml backup ~/omgmedia-$(date +%F).tar.gz
```

**A program that you run yourself on Linux:**

```bash
omgmedia backup ~/omgmedia-$(date +%F).tar.gz
```

**Windows,** in a terminal (PowerShell):

```powershell
& "$env:LOCALAPPDATA\Programs\OMGMedia\omgmedia.exe" backup "$HOME\omgmedia-$(Get-Date -Format yyyy-MM-dd).tar.gz"
```

**A container:** see [the page about it](container.md#back-it-up).

If you start the server with `-data-dir` or `-config`, or with settings in the environment, give the command the same ones.

## Restore one

Only into a place without a server's data. The command refuses if there is any, or if the backup is damaged or from a newer version of OMGMedia. Then nothing changes.

**The service,** on a new computer after installing the package, or on the same one:

```bash
sudo systemctl stop omgmedia
```

```bash
sudo mv /var/lib/omgmedia /var/lib/omgmedia.old
```

```bash
sudo install -d -o omgmedia -g omgmedia -m 700 /var/lib/omgmedia
```

```bash
sudo omgmedia -config /etc/omgmedia/config.toml restore ~/omgmedia-2026-12-22.tar.gz
```

```bash
sudo systemctl start omgmedia
```

**A program that you run yourself,** on Linux or Windows: stop it, rename its data directory (`~/.local/share/omgmedia`, or `%LocalAppData%\omgmedia` on Windows), and use `restore` in place of `backup` in the command above.

Afterwards:

- Everyone has to log in again. Passwords and app passwords are as they were when the backup was made.
- The settings file isn't put back, as the new computer may need others. To see the old one: `tar -xzOf BACKUP config.toml`.
- Your media has to be in the same folders as before. What isn't there shows as missing, and comes back when the folder does.
- Devices take it for the same server as before. So don't run the old one and the restored one on one network.

Once all is well, you can delete the old data directory.

## Update

Make a backup, then install the newer package, or replace the program. The server brings its database up to date when it starts. From then on an older version can't open it, so **the way back is a backup from before**.

Every push to the project tests that a database from each earlier version still works, with its accounts, edits, playlists and progress.
