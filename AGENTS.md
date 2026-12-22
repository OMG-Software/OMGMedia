# OMGMedia

A DLNA media server in Go with a web interface. Devices on the LAN find and browse it; the web UI manages media, plays it in the browser, and sends it to TVs, Chromecasts and FCast receivers. Music apps can use it too.

**Status: every milestone is built**: libraries, API, web UI, DLNA server, "Play to", converting, subtitles, media management, device profiles, Chromecast, FCast, OpenSubsonic for music apps, prepared copies of films, posters and album covers from the internet, packages, a container image and backups. No real TV, Chromecast, FCast receiver or music app has been tried, TMDB hasn't been asked with a real key, and the load test hasn't run for its 72 hours. [The plan](docs/implementation-plan.md#whats-left-for-the-owner) lists what's left. AirPlay was looked into and left out ([docs/airplay.md](docs/airplay.md)). Update this line when that changes.

## Before you start work

- Read section 2 (decisions) and your milestone in [docs/implementation-plan.md](docs/implementation-plan.md). Refer to tasks by ID, such as `M4.5`.
- Decisions marked **open** belong to the project owner. Ask before building something that is costly to reverse on top of one.
- If the work changes a decision, package boundary or milestone, update the plan in the same change.

## Commands

| Target | Purpose |
|---|---|
| `make check` | Formatting, `go.mod`, vet, staticcheck, race tests, and the web UI's types, lint and unit tests. Must pass before work is called done |
| `make e2e` | Build, then try the server in a browser. Run it after changing the API or `web/` |
| `make fmt` | Fix formatting |
| `make dev` | Run the server with its data in `.dev/` |
| `make web-dev` | Serve the web UI with live reloading on port 5173, alongside `make dev` |
| `packaging/build-packages.sh 1 /tmp/dist` | Build every package. Its first lines say what it needs. CI does this for each push |
| `make fuzz` | Look for input that breaks a parser, for 30 s each. CI does it for 20 s |
| `go run ./internal/loadtest -dir NEW_FOLDER` | Use a real server for half an hour, and look for leaks. Use a folder in `/var/tmp` |
| `make samples` | Generate test media in `testdata/media/` (about a second) |
| `make web` | Build the web UI into `web/dist`, which the server embeds |
| `make build` | Build the static binary, `bin/omgmedia`, web UI included |

To try the server, add a library, then start it:

```bash
go run ./cmd/omgmedia -data-dir .dev library add -kind videos -dlna no testdata/media
```

Starting it also announces it to every device on the network. To keep an experiment to this machine, add `-dlna-listen 127.0.0.1:8200`, or `-dlna-enabled false`. Both keep the search for Chromecasts and FCast receivers (mDNS) off the network too. Tests must always do one of these. To try discovery between machines, use a private network: `unshare -rn` and a `veth` pair.

The web UI and API are on `:8080`. A plain `go run` or `go build` includes the web UI only if `make web` has been run.

`make check` needs Node, a C compiler for the race detector, and ffmpeg for the sample test, which is skipped without it except in CI.

## Terms

| Term | Meaning |
|---|---|
| DMS, media server | What we are to TVs: advertises and serves the library |
| DMC, controller | What we are during "Play to": commands a renderer |
| DMR, renderer | A TV or speaker that fetches and plays a URL |
| Direct play / remux / transcode | Send as is / change container only / re-encode |
| Online picture | A poster or album cover from the internet, for a library whose `online_pictures` is on |
| Prepared copy | A film that was converted beforehand, into a file that nearly every device plays |

There is no redirect from a browser to DLNA. The browser asks our server, and our server commands the TV.

## Architecture rules

- **Two listeners.** Web (`:8080`) needs a login. DLNA (`:8200`) is plain HTTP, LAN only, with no login. Never put admin routes, API routes or permissive CORS on the DLNA listener. The one exception to the last is what's at `/cast/<token>/` once the token has been found valid, through `openToPages`, as Chromecasts and some FCast receivers play things in a web page.
- **Every API route needs a login** unless `api.Handler` lists it as public, or as one for guests (below). Changes need the admin role, apart from a user's own password, progress, choice of sound and subtitles, and playlists. Add new routes to `TestWhoMayDoWhat`.
- **Guests only see public libraries,** and only while guest access is on. A route is closed to them unless it's registered with `store.Guest`, and `guestMay` in `internal/api` then checks what each ID is of. A route that lists or finds things has to leave out what isn't public by itself, and so does news (`guestNews`). Guests change nothing, have no user ID (it's 0), and get a case in `TestWhoMayDoWhat` and `TestGuests`.
- **Music apps only get in with app passwords,** and those only work at `/rest/` (`internal/subsonic`), on the web listener. A user's own password must never work there, nor an app password anywhere else. Add nothing to `/rest/` that isn't about music, and give nobody admin rights there.
- **Never change what an ID at `/rest/` means.** Apps keep them. `ids.go` in `internal/subsonic` lists them.
- **Sending a song isn't playing it.** Only `scrobble` counts.
- **Devices only see `store.Shared`.** `internal/mediaserver` must never be given a `*store.Store`. Every query in `Shared` goes through the `shared_items`, `shared_containers` and `shared_playlists` views, so guessing an ID finds nothing.
- **Say when shared things change.** A write that alters what devices can see must call `sharedChanged` in the same transaction. It raises `SystemUpdateID`.
- **One decision point.** Only `playback.Decide` chooses between direct play, a prepared copy, remux and transcode, which sound track is played, and how subtitles are shown. It does no I/O. Don't add format checks elsewhere. Its reasons are shown to people, so they must match what happens.
- **One place that converts.** Only `internal/transcode` runs ffmpeg for playback. It limits how many run at once, shares them, holds them back and cleans up. Always give it an `Owner`, and never start a conversion for a `HEAD` request.
- **A copy is never worse.** Nobody may get worse sound or picture because a film has a prepared copy. `suits` in `internal/playback` sees to that.
- **Only `internal/prepared` makes and deletes copies.** It deletes a file only if its name is exactly like ours, and never writes to a library. A copy is only used once it has been checked and is on record. Give a new step a case in `TestCrashes` there. Say what a copy is for by the content of the film, never by its path.
- **Background work gives way.** Whatever nobody is waiting for runs with `ffmpeg.StartLow` or `Rewrite`, and stands still while something is converted for a person.
- **Workarounds are data.** Device-specific behaviour goes in a device profile (`internal/device/profiles`), never `if samsung` in a handler. A profile says what its evidence is, and is `tested` only if someone tried it on the device. [docs/device-profiles.md](docs/device-profiles.md) explains the format to users, so change both together.
- **Every request from a device goes through `welcome`** in `internal/mediaserver`, which finds its profile and turns away blocked ones. Get the profile from `visitor(r)`, never from the `User-Agent`. Add new routes to `TestBlockedDevices`. Sessions refuse blocked renderers.
- **Protocol stays at the edge.** Sessions and the API use the `renderer.Renderer` interface and never see SOAP, DIDL-Lite, Cast or FCast messages.
- **The server owns cast sessions and queues.** They must continue when every browser is closed. Every user sees and controls every session (D21).
- **`internal/mediaserver` never gets the full store.** It reads shared libraries through `store.Shared`. Cast files come from `Config.Cast`, which needs a valid token.
- **Subtitles are read in one place.** `subtitle.Cache` reads files and takes tracks out of films. Only its `Cue`s are written out again, so nothing in a file reaches a browser or TV as it was. Never pass on the bytes of a file.
- **Only `internal/online` contacts the internet,** and only for libraries with `online_pictures` on, or to try a key that an admin saves. It gets pictures and nothing else: no titles, descriptions or ratings (D6). Never start it from a request that somebody waits for, except to try that key.
- **A wrong picture is worse than none.** `choose` in `internal/online/match.go` decides, does no I/O, and takes nothing if it's unsure. Give each new case a line in its table test.
- **Which picture wins** is decided in `internal/stream/artwork.go`: a user's, one beside the file, one inside it, an online one, a frame. Nothing online is asked for when there's one of the first three. An episode never gets its series' poster.
- **Object IDs are database keys, never paths.** TVs cache them, so they survive renames, rescans and restarts. Never change what a DLNA object ID means; `objectID` in `internal/mediaserver` lists them. The device UUID is persistent too.
- **User metadata edits live in `metadata_overrides`,** and pictures that users choose in `item_pictures`. A scan must never overwrite them. Editing never changes a file, so it works in read-only libraries.
- **Only `internal/manage` changes the files in a library.** It never overwrites, and it survives a crash at any point. Give a new kind of change its own entry in `changes`, written before the first file is touched, and a case in `TestCrashes`.
- **Say who uses a file.** Whatever plays, sends or converts one must show up in `Manager.Using` in `internal/manage`, or it can be deleted meanwhile. Whoever sends a copy says so for both the film and the copy. Making a copy is no use: `Manager.LetGo` stops it instead.

## Safety rules

- Open a file in a library with `rootfile.Open`, or `stream.Open`, which uses it. Looking first and opening then can be tricked with a link, or wait for ever on a pipe.
- Both listeners are wrapped in `httpserver.Limit`, which limits each address. On the DLNA listener, whatever asks the database or runs a program gets its place from `shares`, so that one machine can't keep the TVs out.
- A handler that waits, for a body or anything else, may outlive its user's rights. `api.allowed` checks them once the body is there.
- Whatever reads something from others needs a limit on size, number and time, and a fuzz target in `fuzz_test.go`. `packaging/test/fuzz.sh` finds it by itself.
- Libraries are read-only unless `writable` is set. Do all file changes through `os.Root`. Delete means move to trash.
- Never rename or create over something that exists: use `renameNew` in `internal/manage`, not `Root.Rename`, and `O_EXCL`. Checking first isn't enough, as someone else can be quicker, and some drives ignore case.
- Never write to a library without its marker (`.omgmedia`), as it may be the empty folder that a drive is mounted on.
- Never use `RemoveAll` in a library. Delete only files that the trash or an upload has on record. Nothing empties the trash by itself.
- A missing file or an empty library root may be an unmounted drive. Mark items missing; don't delete their records.
- Never run tests or experiments against a real media library. Use generated samples in a temporary directory.
- Run ffmpeg and ffprobe with an argument slice, never a shell. Open library files only with the arguments from `ffmpeg.Input`, or better, `stream.Open` and `ffmpeg.OpenInput`, which hand over the open file so that a link can't lead out of the library. Run them with `ffmpeg.Run`, `RunOn` or `Start`. They limit both the formats (never `concat`, `hls` or `image2`) and the protocols. A file named `.avi` can be a playlist that reads other files, and the protocol list alone doesn't stop it: the `disguised-playlist.avi` sample proves this. Always set a context and a limit on output.
- Never place user filenames in an ffmpeg filter string. Give it a second open file with `ffmpeg.Start`, and name `ffmpeg.OtherFile` in the filter. Text to draw is always a file that we wrote.
- Never let ffmpeg use fonts from a film or a subtitle file. Only installed ones.
- Treat everything from the network as hostile, LAN included: SSDP packets, `LOCATION` URLs, SOAP bodies, device descriptions, event callbacks. Cap sizes, set timeouts, and only contact LAN addresses.
- Accept a GENA callback only if it points back to the subscriber's own LAN address (CallStranger, CVE-2020-12695).
- The client in `internal/online` allows HTTPS to the hosts in its list and no others, also after a redirect, and only public addresses, checked when it connects. It ignores proxies and keeps no cookies. Never give another package its client, make a host or an address a setting, or use `http.DefaultClient` anywhere.
- What goes to the internet is a title, an artist or a year, and our version. Never a path, a file name as it is, an ID of ours, or anything about people.
- Titles, keys and full addresses never go in an error or the log: use `problem` in `internal/online`. The key for TMDB (`tmdb.key`) stays out of the database, the log and the API, like that for app passwords.
- Pictures from the internet go through `artwork.ImportOnline` before they're kept. Never pass on the bytes that came.
- What came from TMDB is refreshed or deleted within 180 days, also when TMDB can't be reached, and deleted with the key. Its terms ask for that, and for the credits in Settings. Keep both.
- Media URLs for casting are signed and expire. Never log the full URL: a new secret in a path on the DLNA listener must go through `loggable`.
- Music apps put their login in the address. Log a request to `/rest/` only by `subsonic.Name`, and never put a parameter in an error or a message. Methods get a request without them.
- Any website may use `/rest/`, and none may use `/api/`. That's safe only while `/rest/` ignores cookies.
- The key for app passwords (`app-passwords.key`) stays out of the database, the log and the API.
- Contact DLNA renderers only through the client in `internal/upnp`, Chromecasts only through `internal/castv2`, and FCast receivers only through `internal/fcast`. They keep to the device's own LAN address and limit size and time.
- `InsecureSkipVerify` is in two places, and no others: never make it a setting, or share the TLS configuration. A Chromecast's certificate can't be checked, so `castv2.Dial` doesn't. `fcast.Dial` compares the receiver's key with the one that it announced instead, in `VerifyConnection`. That keeps out people who listen, but not someone who announces a receiver of their own.
- Never fall back to an older version of FCast with a receiver that announced version 4, as that turns encryption off.
- Names that mDNS gives go through `nearby.Plain` before they're shown.
- Never search for, or send commands to, real devices from tests or experiments. Listening on `127.0.0.1` keeps discovery on this machine; `unshare -rn` gives a private network.
- Read items for users through the `visible_items` view, which leaves out missing and unreadable files.
- The DLNA listener answers only local addresses, and only a `Host` that is an IP address or our own name. The second stops websites from reaching it through a visitor's browser.
- Libraries with `dlna_visible` off must not appear in `Browse`, `Search`, artwork or direct URLs on the DLNA listener.
- What devices say about themselves is untrusted, and stored: `device.Book` limits how much and how often.
- A recording keeps only what's on the lists in `internal/diagnostics`, and replaces the rest. Add a header, element or attribute there only if nothing private can be in it, with a case in the tests.
- Don't commit copyrighted media. Remove serial numbers, UUIDs and private addresses from device captures.

## Protocol data

Values marked † were checked against the [async_upnp_client source](https://github.com/StevenLooman/async_upnp_client/blob/development/async_upnp_client/profiles/dlna.py). Those marked ‡ were checked against the UPnP specifications (Device Architecture 1.0, ContentDirectory:1 and ConnectionManager:1), and those marked § against the source of MiniDLNA or Gerbera. The rest are from general knowledge: confirm them when you implement them. None has been checked against a real TV.

### Discovery (SSDP)

- Multicast `239.255.255.250`, UDP port `1900`.
- Announce as UPnP 1.0 with `CACHE-CONTROL: max-age=1800`; repeat `ssdp:alive` well before half that time, and send `ssdp:byebye` on shutdown. ‡
- Announce each of: `upnp:rootdevice`, `uuid:<id>`, the device type, and every service type. ‡
- Reply to `M-SEARCH` by unicast after a random delay of up to `MX` seconds. Echo the requested `ST`. Include an empty `EXT:` header. Ignore a search without `MX`. ‡
- `LOCATION` must use the address of the interface the packet leaves by.

### Types

| Thing | Identifier |
|---|---|
| Media server | `urn:schemas-upnp-org:device:MediaServer:1` |
| Renderer | `urn:schemas-upnp-org:device:MediaRenderer:1` |
| Browsing | `urn:schemas-upnp-org:service:ContentDirectory:1` |
| Formats | `urn:schemas-upnp-org:service:ConnectionManager:1` |
| Transport | `urn:schemas-upnp-org:service:AVTransport:1` |
| Volume | `urn:schemas-upnp-org:service:RenderingControl:1` |
| Microsoft clients | `urn:microsoft.com:service:X_MS_MediaReceiverRegistrar:1` |

### ContentDirectory

- Root object ID is `0`; its parent is `-1`. ‡
- `RequestedCount=0` means all results. Always return a correct `TotalMatches`. ‡
- `dc:title` comes first in an object. A `storageFolder` must have `upnp:storageUsed`, where `-1` is unknown. ‡
- `res@bitrate` is in bytes a second, whatever its name suggests. ‡
- `Result` is DIDL-Lite XML escaped as text inside the SOAP response.
- Errors use HTTP 500 with a `UPnPError` body: `401` invalid action, `402` invalid arguments, `501` failed, `701` no such object, `708` bad search, `709` bad sort, `710` no such container, `720` can't process. ‡

### Media metadata

`protocolInfo` format: `http-get:*:<mime>:<DLNA parameters>`

| Parameter | Values |
|---|---|
| `DLNA.ORG_PN` | Media profile. Leave out unless ffprobe data proves it; put it first when used |
| `DLNA.ORG_OP` † | `01` byte seek, `10` time seek, `11` both, `00` neither |
| `DLNA.ORG_CI` † | `0` original, `1` transcoded |
| `DLNA.ORG_FLAGS` † | 8 hex digits followed by 24 zeros |

Audio and video use flags `01700000`: streaming (`01000000`), background (`00400000`), connection stalling (`00200000`) and DLNA 1.5 (`00100000`). † Images use interactive (`00800000`) in place of streaming, giving `00F00000`.

| Case | OP | CI | `Content-Length` and ranges |
|---|---|---|---|
| Original file | `01` | `0` | Yes |
| Live transcode | `10` | `1` | No; seek with `TimeSeekRange.dlna.org: npt=…` |

Response headers: `contentFeatures.dlna.org` (required when asked with `getcontentFeatures.dlna.org: 1`; we always send it, as MiniDLNA does §) and `transferMode.dlna.org` (`Streaming`, `Interactive` or `Background`).

Answer `406` to a transfer mode that doesn't suit the file, and to `TimeSeekRange.dlna.org` without `Range` on an original. §

### Subtitles

All of this is from the source of MiniDLNA or Gerbera §. No device has confirmed it.

- As a resource of the film: `<res protocolInfo="http-get:*:text/srt:*">`.
- Samsung, in DIDL-Lite: `<sec:CaptionInfoEx sec:type="srt">` with the address, where `sec` is `http://www.sec.co.kr/dlna`.
- Samsung, when it fetches the film: answer `getCaptionInfo.sec: 1` with `CaptionInfo.sec: <address>`.
- For devices that ask, said to be LG's among others: `pv:subtitleFileType="SRT"` and `pv:subtitleFileUri` on the film's own `res`, where `pv` is `http://www.pv.com/pvns/`.
- Devices ask for these with `sec:CaptionInfoEx`, `res@pv:subtitleFileType` and `res@pv:subtitleFileUri` in `Filter`.
- LG's older software (`LGE_DLNA_SDK`, but not `/1.6.0`) wants a dot in `dc:title`.
- Declare the namespaces only when they're used. A browsing device gets what its profile says, and whatever its `Filter` names. A cast gets every form.

### Controlling a renderer

- `InstanceID` is `0` and `Speed` is `"1"`. Seek with unit `REL_TIME` and target `H:MM:SS`.
- Always send DIDL-Lite in `CurrentURIMetaData`; many TVs reject a URL without it.
- States †: `STOPPED`, `PLAYING`, `TRANSITIONING`, `PAUSED_PLAYBACK`, `PAUSED_RECORDING`, `RECORDING`, `NO_MEDIA_PRESENT`. Accept unknown values.
- Seek only once `PLAYING`. Always poll the position; events are optional extras.
- `STOPPED` means finished only near the end of the item. Otherwise the user stopped it, so don't advance the queue.
- Give the renderer an address it can route to, never `localhost` or the browser's `Host` value.

### Google Cast

Checked against Google's documents (supported media, media messages), pychromecast's source, and Chromium's openscreen for the limits. No device has been tried.

- mDNS: `_googlecast._tcp.local` on `224.0.0.251:5353`. TXT has `id`, `fn` (name), `md` (model) and `ca` (bits: 1 shows video, 32 is a group). Groups have ports of their own.
- TLS on TCP 8009 with a self-made certificate. A message is a 4-byte big-endian length, at most 64 KiB, and a protobuf `CastMessage` with JSON in it.
- Namespaces start with `urn:x-cast:com.google.cast.`: `tp.connection` (`CONNECT`, to the device and again to each app), `tp.heartbeat` (`PING`, `PONG`), `receiver` (`LAUNCH`, `STOP`, `SET_VOLUME`) and `media` (`LOAD`, `PLAY`, `PAUSE`, `SEEK`).
- Google's own player is the app `CC1AD845`, and the idle screen `E8C28D3C`.
- `LOAD` starts at once, unlike `SetAVTransportURI`, and is answered once the file has been opened.
- HLS with fMP4 needs `hlsSegmentFormat` and `hlsVideoSegmentFormat` set to `fmp4`. HEVC doesn't work in MPEG-TS.
- `IDLE` comes with a reason: `FINISHED`, `CANCELLED`, `INTERRUPTED` (something else was loaded) or `ERROR`.
- Files, playlists, segments and subtitles need CORS headers. Subtitles have to be WebVTT.

### OpenSubsonic

Checked against the [OpenSubsonic documentation](https://opensubsonic.netlify.app/docs/) and the [Subsonic API](https://www.subsonic.org/pages/api.jsp). No app has been tried.

- `/rest/<method>`, with or without `.view`, as `GET` or as a form with `POST`. `v` and `c` are required. The answer is XML unless `f=json`.
- Logins: `u` and `p` (plain, or `enc:` and hex), `u`, `t` and `s` where `t` is `md5(password + s)`, or `apiKey` without `u`.
- An error has HTTP status 200. Codes: `0` any, `10` missing parameter, `20` and `30` versions, `40` wrong login, `43` more than one kind of login, `44` wrong API key, `50` not allowed, `70` not found.
- `getOpenSubsonicExtensions` works without a login. List only what's built.
- In JSON, a list that's empty is `[]`, never `null` or missing.

### FCast

Read in the documentation and in the source of the released receivers: [docs.fcast.org](https://docs.fcast.org/) and [futo-org/fcast](https://github.com/futo-org/fcast). No receiver has been tried.

- mDNS: `_fcast._tcp.local`, usually with TCP port 46899. The name is all that stays the same. Version 4 has `v=4` and `fp`, the SHA-256 of the receiver's public key in Base64, which changes each time it starts. Older ones have `version`, `appName` and `appVersion`.
- A packet is a 4-byte **little-endian** length that counts what follows, one byte for its kind, and a body. At most 32,000 bytes, or 512 KiB in version 4. Send each in one write, as some receivers misread parts.
- Both sides send `Version` (11) first, and the older one is used. Then version 3 wants `Initial` (14), and version 4 starts TLS 1.3 on the same connection, where the sender is the client, and wants an introduction.
- `Ping` (12) and `Pong` (13) are in every version from 2, and are answered in order.
- Up to version 3: `Play` 1, `Pause` 2, `Resume` 3, `Stop` 4, `Seek` 5, `PlaybackUpdate` 6 (state 0 idle, 1 playing, 2 paused), `VolumeUpdate` 7, `SetVolume` 8, `PlaybackError` 9, `PlayUpdate` 15, `SubscribeEvent` 17 and `Event` 19, all with JSON. Times are in seconds, and the volume goes from 0 to 1.
- The end of a film is only certain from the event `MediaItemEnd` (1), which has to be subscribed to. Android's says that it's paused just before.
- In version 4 everything is `Flatbuf` (20). Pausing is `PlaybackStateChanged`, moving `ProgressChanged` in microseconds, and the same messages come back as news. `Error` names the packet that it's about, counted from 0, with those before TLS included.
- `Load` and `Stop` are only told to others, never to who sent them. Older receivers tell nobody that they've stopped.
- No version can mute, and only version 4 takes subtitles beside a film.
- HLS is only recognised as `application/vnd.apple.mpegurl`. A start of `0` counts as none.

### Pictures from the internet

Checked against each service's documentation, and with a few requests to all but TMDB, for which nobody had a key.

- MusicBrainz: `/ws/2/release-group?query=…&fmt=json`, with the fields `releasegroup` and `artist` in Lucene's language. At most one request a second, and `503` for more or when it's busy. It wants a `User-Agent` that names the program and where to find it.
- Cover Art Archive: `/release-group/<MBID>/front-1200` answers `307` to `archive.org`, which answers `302` to a host below it. `404` is none.
- TVmaze: `/search/shows?q=…`, with pictures on `static.tvmaze.com`. At most 20 requests in 10 s, and `429` for more. CC BY-SA, and it wants a link.
- TMDB: `/3/search/movie`, and `/3/authentication` to try a key, with pictures at `https://image.tmdb.org/t/p/w780<poster_path>`. A long token goes in `Authorization: Bearer`, and a short key of 32 hex digits in `api_key`.

### Events (GENA)

- `SUBSCRIBE` with `CALLBACK`, `NT: upnp:event` and `TIMEOUT: Second-1800`. Renew with only `SID` and `TIMEOUT`. ‡
- Send the full state as the first event with `SEQ: 0`, after the reply to `SUBSCRIBE`. After the maximum, `SEQ` wraps to `1`. ‡
- Answer `400` if `SID` comes with `NT` or `CALLBACK`, and `412` if `CALLBACK`, `NT` or `SID` is missing or wrong. ‡

## Go traps in this project

- Google's Go library for FlatBuffers panics at a bad offset, as it has no verifier. Read what a device sends with `internal/fcast/flat`.
- `http.Transport` asks its `Proxy` for each request, and a proxy looks up names itself, which would get around a check of addresses. `internal/online` has none.
- `Header.Set` changes case: `contentFeatures.dlna.org` becomes `Contentfeatures.dlna.org`, and some devices are case-sensitive. Assign to the map directly: `w.Header()["contentFeatures.dlna.org"] = []string{v}`. Reading with `Header.Get` works for incoming headers.
- `encoding/xml` rewrites namespace prefixes, and TVs often expect the usual `dc:`, `upnp:` and `s:`. It also writes quotes as `&#34;`, which simple parsers may not know. `internal/upnp` has its own writer for output; compare it with golden files (`go test ./internal/upnp ./internal/mediaserver -update`). Reading with `encoding/xml` is fine.
- Don't set `WriteTimeout` on a server that streams media. Set `ReadHeaderTimeout`, and use `http.ResponseController` for per-write deadlines.
- A write deadline stays on the connection after the handler returns. Clear it, or it can cut off the next film.
- A read deadline that passes while a handler runs cancels the request. Clear it once the body has been read.
- Use `http.ServeContent` for files. Set `Content-Type` yourself, since system MIME tables differ.
- A closed connection must cancel its ffmpeg process and wait for it to exit.
- `HEAD` on a transcode URL must never start ffmpeg.
- FFmpeg can only put an MP4's index at the front of a file that it can seek in. `ffmpeg.Rewrite` runs it in the folder with a plain name, so no path is among its arguments.
- On Linux, a process gets the priority of the thread that starts it, and setting it later misses its other threads.
- FFmpeg fails with an ordinary `ExitError` if the drive is full, which isn't the film's fault. Ask `DriveFull`.
- Windows can't delete or rename a file that's open. Close a copy, and stop whatever reads a film, before touching either.
- Transactions take SQLite's write lock at once. Pass `sql.TxOptions{ReadOnly: true}` for ones that only read, or they wait for the writer.
- A list and its total have to come from one read transaction, or a change in between makes them disagree.
- SQLite allows one writer. Keep write transactions short, and never hold one while running ffprobe.
- File names on Linux needn't be valid UTF-8, and `io/fs` rejects those that aren't. Use `os` functions for library paths, and `printable` before showing a name.
- A rename is only safe from a power cut once both folders have been synced.
- `fsnotify` isn't recursive and often misses changes on network mounts.
- Port 5353 belongs to whichever mDNS service the system has. Never bind it on `0.0.0.0` with `SO_REUSEPORT`, which takes answers away from that service: `lan.ListenShared` binds the group's address instead.
- `http.Transport` keeps connecting after the request that wanted it is cancelled. Give the dialler its own time limit.
- After `-ss`, ffmpeg copies packets from before that point too, so copied sound starts early. Give `-copypriorss 0`.
- `zscale` finds no way to convert colours that a file doesn't name. State its output in full, matrix and primaries included.
- A copied picture can only start at a keyframe. Use `Job.Start`, not the time that was asked for.
- With a growing playlist, hls.js takes it for live television and starts at the end. Always set `startPosition`.
- hls.js replaces the media source after some errors, even ones it doesn't call fatal. That pauses the media element without a `pause` event, so `hls.ts` presses play again.
- The `ass` filter goes by the time in the film, but after `-ss` the clock starts at 0. Move it with `setpts` before and after, by a whole number of time base units, or the picture's times drift.
- AAC from MPEG-TS needs `-bsf:a aac_adtstoasc` to be copied into MP4 or HLS.
- ffmpeg needs `-fix_sub_duration` to see where VobSub and DVB subtitles end.
- Answer `503` with `Retry-After`, never `404`, for something that will work later. A TV may remember a `404`.
- A text track can't be taken away from a media element again. The player makes only one, and empties it.
- WebKit says that it refused a style sheet whenever a `<select>` appears. That's its own, and not a hole in our content policy.
- `ffmpeg -encoders` lists what was compiled in, not what the hardware can do. Run a test encode.

## Testing

- Every bug found on a device gets a regression test built from its captured request. The simplest is a recording from the Devices page, unpacked into `internal/mediaserver/testdata/devices/<profile id>/`, where `TestRecordedDevices` replays it.
- Browser tests that run at once share `127.0.0.1`, and see each other's pretend TVs. A pretend device that browses needs an address of its own, such as `127.0.0.9`.
- A film that a browser test plays and that has to be converted gets a copy soon after, and may be played from that the next time.
- Browser tests are in `web/e2e`, each with its own server and generated media. Tests share that media, so one that changes files needs a copy: use `addWritable`. They also check accessibility, so call `checkAccessibility` on new screens. The controls over a film hide themselves, so use `pressControl` and `seek`.
- The controls over a film hide after 3 s, and a click on a hidden one waits. Use `pressControl` in browser tests.
- The connections of `internal/testnet` have no buffer, unlike real ones. If both sides write first, as in FCast, one has to read meanwhile.
- Use `testing/synctest` for timers and expiry. No `time.Sleep` in tests.
- No test may contact the internet. `internal/fakeonline` is a pretend one. Go tests give `internal/online` another dialler through unexported fields. Browser tests build a server of their own with the tag `pretendonline`, which can reach only a program on this machine. A released program must never have that switch, and a browser test looks for it.
- Every `Renderer` implementation runs the shared contract tests in `internal/renderer/renderertest`.
- `internal/fakerenderer` is a pretend TV, `internal/fakecast` a pretend Chromecast and `internal/fakefcast` a pretend FCast receiver, which can be slow, silent, stubborn or gone. Browser tests run them as programs, `faketv`, `fakechromecast` and `fakefcastreceiver`; they must never be part of `omgmedia`.
- Real sockets don't work in a `synctest` bubble, as waiting on one stops the fake clock. Use `internal/testnet`.
- Passing in VLC doesn't prove a TV works. Only record results in the plan's compatibility table after testing on that device, and say clearly what wasn't tested.

## Code conventions

- The version is in `internal/version`, and nowhere else. CI adds the number of its run.
- CI (`.github/workflows/ci.yml`) tests on Linux and Windows, builds every package, and installs each on its own system, where `packaging/test/smoke.sh` converts a film. If all of it passes on `main`, `packaging/publish-latest.sh` replaces the `latest` release. So whatever lands on `main` reaches people: never push there without `make check`.
- The Linux packages' service runs as the user `omgmedia`, so it often can't open what the person at the keyboard can. When something isn't allowed, say who the server runs as (`whoMayNot` in `internal/library`).
- The container image gets its program from the tgz, and is published just as it was tested. It has no bash or curl. Build it only in CI, or where its base may be downloaded.
- In `windows.nsi`, use labels, never jumps like `+2` over a macro, which may be several instructions.
- The scripts in `packaging/linux` run on rpm, dpkg and pacman, each with other arguments, and inside a function on Arch: no `exit`. They open the firewall only once, and close only what they opened. A port that's new has to be in `firewalld.xml`, `ufw.profile`, `windows.nsi` and the README. Never try them on this machine, as they change it: use a container, or CI.
- Windows can only pass a program its input and its two outputs. Give ffmpeg files only through `ffmpeg.OpenInput`, `ffmpeg.OtherFile` and `hand`, never `ExtraFiles` or `/dev/fd`. Tests that need a shell script or a signal skip Windows.
- After changing how files are probed or described, raise `scanVersion` in `internal/library`, or existing libraries keep the old results.
- Add a setting by adding one entry to `settings` in `internal/config`. Its file key, environment variable and flag all follow from that.
- Long-lived parts of the server are `lifecycle.Task`s started in `serve`. Start child processes with `lifecycle.Command`, never `exec.Command`, so they stop within the 10 s limit.
- Standard library first. A new dependency needs a reason in the change description and a licence compatible with GPLv3, which this project uses.
- SonarCloud skips every line with `NOSONAR`, for all of its rules. Fix what it finds. Add another only with the owner's word, with the reason after it.
- No CGo. The result is one static binary with the web UI embedded; ffmpeg and ffprobe are external.
- Pass `context.Context` first. Every goroutine needs an owner that stops it.
- Wrap errors with `%w` and useful context. Log with `log/slog`, once, where the error is handled.
- Migrations are `internal/store/migrations/NNNN_name.sql`, numbered without gaps, and only go forward. Never edit one that has been released. Each needs `internal/store/testdata/upgrade/NNNN.sql`, with something in every new table and column, for `TestUpgrades`.
- Something new in the data directory that can't be made again belongs in `internal/backup`, and in [docs/backup.md](docs/backup.md).
- The web UI is in `web/`: React, TypeScript, Vite and plain CSS. Server data lives in the query cache (`data.ts`) and live events keep it fresh (`live.ts`). The player (`player/player.ts`) is outside React. In converted films the media element's clock starts at `offset`, so take times from the player's state, never from the element.
- Colours are OMG Software's brand, as variables at the top of `styles.css`. Write none elsewhere, except for what lies over a film. [docs/brand](docs/brand/README.md) says which to use for what. `checkAccessibility` checks the contrast in both themes.
- An answer and a live event can arrive in either order. Casts carry a `revision`, and the web UI keeps the newer.
- A list that changes by itself must not move what someone may be about to press, as in the list of devices (`steady` in `cast/cast.ts`). A film once started on the wrong TV because of that.
- Lists can be huge, so refer to them by API path and index, as `Queue` does, and never load a whole one. The rules for what plays next are in both `internal/session/queue.go` and `web/src/player/queue.ts`: change them together.
- The web UI must work over plain HTTP on a LAN address, which browsers don't treat as secure: no service workers, `crypto.randomUUID` or clipboard. The content policy also forbids inline scripts, styles, workers and `data:` addresses. `blob:` works for media only.
- Describe the product as "DLNA-compatible", never "DLNA certified".

## Development machine

Recorded 2026-12-22. Check again before relying on it.

- Fedora, Go 1.27.5, ffmpeg 9.0.3 with `libx264`, `libx265`, VAAPI, NVENC and QSV compiled in.
- NVIDIA RTX 5080 and an AMD integrated GPU, so there are two `/dev/dri/renderD*` devices. Don't assume `renderD128`. NVENC works. VAAPI can't encode H.264 on either, as Fedora's Mesa leaves it out and NVIDIA has no driver for it, and there is no Intel GPU for testing QSV.
- Node, npm and Podman are installed. Docker, VLC, Kodi and gupnp-tools aren't on the `PATH`.
- The `FedoraWorkstation` firewall zone opens TCP and UDP 1025–65535, so SSDP and both listeners work here. Other systems will usually need rules, so don't take local success as proof.
