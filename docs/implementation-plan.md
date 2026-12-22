# OMGMedia implementation plan

Status: **M0 to M5 are built, though neither M4 nor M5 has been tried on a real TV; M6 is next**. Last updated 2026-12-22.

Day-to-day rules and protocol constants are in [AGENTS.md](../AGENTS.md). This file covers what gets built, in what order, and how we know each part is done.

## 1. Goal

A single Go server that:

1. Is found by TVs, consoles and apps on the LAN, which can browse and play its library over DLNA.
2. Has a web interface for managing the media on the server.
3. Plays media in the browser.
4. Hands playback from the browser to a TV ("Play to"), keeping the position, and hands it back again.
5. Remuxes or transcodes whatever a given device can't play directly, including subtitles.

### In scope

Video, music and photos. DLNA media server and controller, web UI, accounts, media management, playlists, resume positions, transcoding with hardware acceleration, subtitles, per-device workarounds, and Chromecast. AirPlay gets a time-boxed feasibility spike.

### Out of scope

- Live TV, tuners and DVR.
- DRM-protected media.
- Access from outside the LAN. Use a VPN; the DLNA listener must never face the internet.
- Acting as a DLNA renderer, where other apps cast *to* OMGMedia.
- Official DLNA certification. Describe the project as "DLNA-compatible".
- Fetching metadata from online services (see decision D6).

## 2. Decisions

Defaults the plan is built on. Those marked **open** are the project owner's to confirm; "Needed by" is when changing them starts to cost rework.

| ID | Decision | Default | Why | Needed by |
|---|---|---|---|---|
| D1 | Go module path | `github.com/OMG-Software/OMGMedia` | Matches the sibling projects. Confirmed by the owner | Settled |
| D2 | Web UI stack | React, TypeScript, Vite, embedded with `go:embed` | The player, queue and live cast state suit a client-side app; embedding keeps one binary. Accepted by the owner | Settled |
| D3 | Target devices | **Open.** No physical devices named yet | Decides which workarounds matter. M4 and M5 were built and tested without any, so nothing depends on this yet | M6 exit |
| D4 | Changing files on disk | **Open.** Libraries are read-only unless write access is enabled for that library | Rename and delete bugs destroy user data | M8 |
| D5 | Libraries visible over DLNA | Explicit choice when a library is created | DLNA has no login, so shared means visible to the whole LAN. Built this way in M4 | Settled |
| D6 | Online metadata (film posters, album data) | **Open.** Not included; use embedded tags and local artwork | Sends library contents to third parties and needs API keys | After M8 |
| D7 | Project licence | GPLv3 | Chosen by the owner; matches TheWatcher and Merovingian. Dependencies must be compatible, as MIT, BSD and Apache 2.0 are | Settled |
| D8 | Database | SQLite through `modernc.org/sqlite` | No separate service, no CGo, simple cross-compiling. FTS5 confirmed by a test | Settled |
| D9 | Transcoder | External `ffmpeg` and `ffprobe` processes | A crash can't take the server down | Settled |
| D10 | SSDP | Our own `internal/ssdp` | Needs a per-interface `LOCATION`, response jitter and injectable clocks and sockets | Settled |
| D11 | Controller SOAP client | Our own, in `internal/upnp`. Changed in M5 from `github.com/huin/goupnp` | M4 had already written most of the SOAP code. goupnp reads answers of any size, and has no time limits or checks on the addresses a device gives | Settled |
| D12 | Eventing (GENA) | Our own `internal/gena`, server and client | No subscription support was found in goupnp's docs | Settled |
| D13 | Config file | TOML, through `github.com/BurntSushi/toml` | Allows comments, reports line numbers, no further dependencies | Settled |
| D14 | Migrations | Our own, numbered SQL files and `user_version` | About 60 lines; a library would add many dependencies | Settled |
| D15 | Symbolic links inside a library | Ignored. The library's own folder may be one | They can lead outside the library or in circles | Settled |
| D16 | Forgetting missing files | Never automatic | An unplugged drive looks the same as a deletion; M8 can offer it to an admin | M8 |
| D17 | Password hashing | Argon2id, through `golang.org/x/crypto` | The standard library only has PBKDF2, which is easier to crack with graphics cards | Settled |
| D18 | Multicast sockets | `golang.org/x/net/ipv4` | One socket has to join the group on several interfaces and say which one a packet came in by. The standard library can't without code for each system | Settled |
| D19 | DLNA when first installed | On, on every local network | It's the point of the program, and shows only libraries that someone chose to share. `dlna.enabled` turns it off | Settled |
| D20 | DLNA object IDs | `l3` for a library, `l3-album` for a view of it, `c42` for a container, `i99` for an item | Something keeps one ID wherever it's listed, instead of one for each place it can be found | Settled |
| D21 | Who may control a cast | Anyone who is logged in sees and controls every session, like a remote control on the table. Progress is saved for whoever started it | Everyone in the room is watching the same TV, and every user can already see every library | Settled |
| D22 | Casting when `dlna.enabled` is off | Off too, and the buttons for it are hidden | Devices fetch from the DLNA listener, which is then closed. To cast without sharing, leave DLNA on and share no library | Settled |

`github.com/anacrolix/dms` is a useful reference Go server (BSD-3-Clause), not a dependency.

## 3. Architecture

### 3.1 No protocol redirect

A browser can't speak DLNA and nothing can redirect it there. "Play on TV" works like this:

```mermaid
sequenceDiagram
    participant B as Browser
    participant S as OMGMedia
    participant T as TV (MediaRenderer)
    S->>T: SSDP search, read description, GetProtocolInfo
    B->>S: POST /api/v1/cast/sessions (item, renderer, position)
    S->>S: Choose direct play, remux or transcode for this TV
    S->>T: SetAVTransportURI(media URL, DIDL-Lite)
    S->>T: Play
    T->>S: GET media URL
    S->>T: Seek(position) once PLAYING
    T-->>S: Events, plus polled position
    S-->>B: Live state over SSE
```

### 3.2 Two listeners

| Listener | Default | Serves | Protection |
|---|---|---|---|
| Web | `:8080` | UI, JSON API, browser streams | Login, cross-origin checks, `Host` allowlist, optional TLS |
| DLNA | `:8200`, plain HTTP | Device description, SOAP, events, media for devices | LAN source addresses only, no admin routes, no CORS |

They are separate because TVs can't log in and usually can't use HTTPS. SSDP uses UDP 1900.

### 3.3 Package layout

```text
cmd/omgmedia/         main: flags, wiring, shutdown
internal/config/      load and validate configuration
internal/lifecycle/   run tasks, stop them and child processes in time
internal/store/       SQLite access, migrations/
internal/library/     scanning, watching, matching moved files, titles and grouping
internal/media/       media model shared by everything; no I/O
internal/ffmpeg/      safe ffmpeg and ffprobe arguments, limited output
internal/probe/       ffprobe wrapper, EXIF
internal/artwork/     thumbnails, covers, cache
internal/playback/    capability profiles and the Decide function
internal/transcode/   ffmpeg supervisor, HLS, progressive streams, hardware detection
internal/subtitle/    discovery, extraction, conversion
internal/stream/      media handlers used by both listeners
internal/lan/         network interfaces, and which addresses are local
internal/ssdp/        discovery: advertise, respond, search
internal/upnp/        device descriptions, SOAP server and client, DIDL-Lite
internal/gena/        event publisher and subscriber
internal/mediaserver/ ContentDirectory, ConnectionManager, MS registrar
internal/renderer/    Renderer interface, registry
internal/renderer/dlna/  AVTransport and RenderingControl
internal/renderer/cast/  Chromecast
internal/renderer/renderertest/  the tests that every Renderer must pass
internal/fakerenderer/   a pretend TV for tests, and faketv/, which runs it as a program
internal/testnet/     a network in memory, for tests with a fake clock
internal/session/     cast sessions, queue, handoff
internal/device/      device matching and workarounds
internal/testmedia/   generates the media samples (make samples)
internal/auth/        users, sessions, signed media URLs
internal/api/         JSON API, SSE and the web listener's protections
internal/events/      passes news to connected browsers
internal/httpserver/  runs a listener as a lifecycle task
web/                  web UI source, embed.go and browser tests; dist/ is embedded
testdata/             generated samples and captured device traffic
```

Dependency rule: `playback` imports nothing that does I/O, `api` never imports `renderer/dlna` or `renderer/cast`, and DLNA types never leave `upnp`, `mediaserver` and `renderer/dlna`.

### 3.4 Two interfaces that shape everything

**Playback decision.** One pure function serves browsers, DLNA devices and Chromecast:

```go
// Decide picks the cheapest way for a device to play an item.
// Order: direct play, remux, transcode audio only, transcode video.
func Decide(m Media, caps Capabilities, prefs Preferences) (Decision, error)

type Decision struct {
    Method    Method // Direct, Remux, Transcode
    Container string
    Video     TrackPlan // copy, or codec, size, bitrate, tone mapping
    Audio     TrackPlan
    Subtitle  SubtitlePlan // none, sidecar, embedded, burn-in
    Seek      SeekMode     // Bytes, Time, None
    Reasons   []string     // shown in the UI and logs
}
```

**Renderer.** Hides the casting protocol from sessions and the API:

```go
type Renderer interface {
    Info() Info // stable ID, name, model, kind
    Capabilities(ctx context.Context) (playback.Capabilities, error)
    Load(ctx context.Context, item Playable) error
    Play(ctx context.Context) error
    Pause(ctx context.Context) error
    Stop(ctx context.Context) error
    Seek(ctx context.Context, pos time.Duration) error
    SetVolume(ctx context.Context, percent int) error
    SetMute(ctx context.Context, muted bool) error
    Watch(ctx context.Context) (<-chan State, error) // merges events and polling
}
```

`State` repeats the ID given to `Load`, so news about the last film isn't taken for news about this one. An error is a `RefusedError` if the device said no; any other means that it couldn't be asked.

### 3.5 Data model

| Table | Purpose |
|---|---|
| `libraries` | Root path, media kind, `writable`, `dlna_visible` |
| `items` | One playable thing: kind, title, dates, duration |
| `files` | Path relative to the library, size, mtime, fingerprint, artwork beside it, probe result with its tracks (JSON), `missing_since` |
| `visible_items` | View of the items that can be played now. Anything shown to users must use it |
| `shared_items`, `shared_containers` | Views of what devices may see: the same, but only in libraries with `dlna_visible` set. Read through `store.Shared` |
| `containers`, `container_items` | Folders, albums, artists, series, photo albums |
| `playlists`, `playlist_items` | User playlists, ordered |
| `metadata_overrides` | User edits, kept apart so a rescan can't overwrite them |
| `users`, `web_sessions` | Accounts and logins |
| `watch_state` | Position and completion, per user and item |
| `devices` | Seen clients and renderers, assigned profile, access setting |
| `server_state` | Device UUID, `SystemUpdateID`, URL signing key |
| `items_fts` | FTS5 search index |

Object IDs come from database keys, never paths. TVs cache IDs, so they must survive renames and rescans.

### 3.6 API outline

All under `/api/v1`, on the web listener.

| Area | Endpoints |
|---|---|
| Auth | `/setup`, `POST /login`, `POST /logout`, `GET /me`, `PUT /me/password`, `/users` |
| Libraries | `/libraries`, `POST /libraries/{id}/scan`, `GET /folders` |
| Browse | `GET /libraries/{id}/items`, `GET /libraries/{id}/containers?kind=`, `GET /containers/{id}`, `GET /containers/{id}/children`, `GET /containers/{id}/artwork`, `GET /items/{id}`, `GET /items/{id}/artwork`, `GET /search` |
| Manage | `PATCH /items/{id}`, `POST /items/{id}/move`, `DELETE /items/{id}`, `/uploads`, `/trash`, `/playlists` |
| Play | `POST /items/{id}/playback` (browser sends capabilities, gets a decision and URL), `GET /items/{id}/stream`, `PUT /items/{id}/progress` |
| Cast | `GET /renderers`, `GET /cast/sessions`, `POST /cast/sessions`, `GET /cast/sessions/{id}`, `POST /cast/sessions/{id}/commands` |
| Live | `GET /events` (SSE: scans, renderers, cast state, transcodes) |
| Admin | `/devices`, `/transcodes`, `/settings`, `GET /healthz` |

## 4. Milestones

```mermaid
flowchart LR
    M0[M0 Foundations] --> M1[M1 Library]
    M1 --> M2[M2 API and streaming]
    M2 --> M3[M3 Web UI]
    M2 --> M4[M4 DLNA server]
    M2 --> M6[M6 Transcoding]
    M3 --> M5[M5 Play to]
    M4 --> M5
    M5 --> M8[M8 Management]
    M3 --> M6
    M4 --> M6
    M6 --> M7[M7 Subtitles]
    M5 --> M9[M9 Device profiles]
    M7 --> M9
    M5 --> M10[M10 Chromecast]
    M7 --> M10
    M8 --> M11[M11 Release]
    M9 --> M11
    M10 --> M11
```

M3 and M4 can run in parallel after M2, as can M5 and M6 after those. In M8, only editing (M8.1) and playlists (M8.5) need the DLNA work, so uploads and file operations can start once M3 is done. After M5, discovery, browser playback and Play to all work for media that devices can already play. M6 and M7 extend that to everything else, and M8 completes media management.

Every task includes its tests. A milestone is done when its exit check passes.

### M0: Foundations (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M0.1 | Git repository, Go module, layout, `Makefile`, `.gitignore`, linting | D1 | `make check` runs format, vet, lint and race tests from a clean checkout |
| M0.2 | Config from file, environment and flags | M0.1 | Bad values stop startup with a message naming the key |
| M0.3 | Structured logging with `log/slog`, graceful shutdown | M0.1 | Ctrl-C stops every goroutine and child process within 10 s |
| M0.4 | SQLite store and embedded migrations | M0.1 | A new database migrates; an existing one reopens unchanged |
| M0.5 | Confirm FTS5 works in the chosen SQLite driver | M0.4 | A test creates and queries an FTS5 table, or a fallback is recorded in section 2 |
| M0.6 | Script to generate media samples with ffmpeg | M0.1 | Samples cover the matrix in section 5; nothing copyrighted is committed |
| M0.7 | CI | M0.1 | Same checks as `make check`, run on every push |

### M1: Library (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M1.1 | ffprobe wrapper and media model | M0.6 | Every sample parses; corrupt files and `disguised-playlist.avi` return an error and don't stop a scan |
| M1.2 | Scanner with bounded concurrency | M0.4, M1.1 | A second scan of an unchanged library runs no ffprobe processes |
| M1.3 | Stable identity through moves | M1.2 | Renaming a file keeps its item ID, edits and watch state |
| M1.4 | File watching and scheduled rescans | M1.2 | New files appear without a manual scan; watch-limit errors fall back to rescans |
| M1.5 | Missing-file handling | M1.2 | An unmounted drive marks items missing and deletes nothing |
| M1.6 | Tags, artwork and thumbnails | M1.1 | Embedded and sidecar artwork found; thumbnail cache has a size limit |
| M1.7 | Grouping into albums, artists, series, folders and dates | M1.6 | Samples land in the expected containers |
| M1.8 | Search index | M0.5, M1.2 | Title, artist and album matches return in stable order |

Notes:

- Fingerprint = size plus hashes of the first and last blocks. If two candidates match, treat the file as new instead of guessing.
- `fsnotify` isn't recursive, and network mounts often send no events. Scheduled rescans are required, not optional.
- Wait until a file's size stops changing before probing it.

**Exit check:** scan a real library, rename a folder, unmount and remount the drive, and see that IDs and counts are unchanged. *Passed on 2026-12-22 with generated samples and a real mount. Not yet tried on a real library.*

Known limits: identical copies that are all moved at once become new items, and an album whose tracks have different artists is split up unless it has an album artist or compilation tag.

### M2: API and streaming (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M2.1 | First-run setup, users, password hashing, sessions, admin and viewer roles | M0.4 | Only setup works before an admin exists; repeated failed logins are throttled |
| M2.2 | Web listener middleware: cross-origin protection, `Host` allowlist, limits | M0.2 | Requests with a foreign `Host` or cross-origin writes are rejected |
| M2.3 | Browse, item and search endpoints with paging | M1.7, M1.8, M2.1 | A 50,000-item library pages without loading it all into memory |
| M2.4 | Direct media handler: `GET`, `HEAD`, ranges, correct MIME type | M1.1 | Passes the range tests in section 5 |
| M2.5 | `playback.Decide`, returning direct play or a clear "unsupported" | M1.1 | Table tests cover every sample against every built-in profile |
| M2.6 | Watch state and resume position | M2.1 | Position survives a restart and is separate per user |
| M2.7 | SSE event stream | M2.1 | Reconnecting clients get current state; slow clients don't block others |

Notes:

- `Decide` returns only direct play or a list of reasons so far. The rest of the design in section 3.4 comes with M6.2.
- First-run setup needs a code from the server's log, unless the request comes from the same machine. Otherwise anyone on the network could claim a new server.
- `omgmedia library add` talks to the database, not to a running server, which only notices such a library when it restarts. The API has no such limit.
- Paging uses offsets. With 50,000 items a page took at most 0.2 s and about 90 KB, wherever it was in the list.

**Exit check:** log in with `curl`, browse, and seek within a file using range requests. *Passed on 2026-12-22.*

### M3: Web UI (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M3.1 | App shell, embedding, dev proxy | M2.1, D2 | One binary serves the UI; dev mode reloads live |
| M3.2 | Setup, login and library screens | M3.1 | A new user can go from first start to a scanned library in the UI |
| M3.3 | Browsing and search for video, music and photos | M2.3 | Large lists scroll smoothly; works at phone width and by keyboard |
| M3.4 | Player with resume, queue and media keys | M2.4, M2.5, M2.6 | Direct-play samples play in current Firefox, Chromium and Safari |
| M3.5 | Send real browser capabilities to the server | M2.5 | Decisions use `mediaCapabilities` results, not user-agent guesses |
| M3.6 | Browser end-to-end tests | M3.4 | Login, browse, play and resume run in CI |

Notes:

- TypeScript stays at 6 until typescript-eslint supports 7.
- Adding a library uses `GET /folders`, which lets an admin look through the server's folders.
- A queue is a place in a list, not a copy of one. M5 moves queues for casting to the server.
- Chrome plays H.264 in MKV itself, so many MKV films work before M6.

**Exit check:** first-run setup to watching a film using only the browser. *Passed on 2026-12-22 in Chromium, as an automated test.* Firefox and WebKit are run by CI only. Real Safari and a real phone haven't been tried.

### M4: DLNA media server (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M4.1 | SSDP advertise, respond and `byebye` | M0.3 | Each interface advertises its own reachable `LOCATION`; the UUID survives restarts |
| M4.2 | DLNA listener, LAN filter, device and service descriptions | M4.1 | A control point reads every advertised URL |
| M4.3 | SOAP server with UPnP errors | M4.2 | Bad actions and arguments return the right fault with HTTP 500 |
| M4.4 | DIDL-Lite writer | M1.7 | Output matches golden files, including `&`, quotes, emoji and right-to-left titles |
| M4.5 | ContentDirectory: `Browse`, `Search` and capability actions | M4.3, M4.4 | Paging, sorting and `BrowseMetadata` pass; private libraries never appear |
| M4.6 | ConnectionManager and Microsoft registrar stub | M4.3 | `GetProtocolInfo` lists formats we really serve |
| M4.7 | DLNA media responses: `protocolInfo`, headers, transfer modes | M2.4 | Header names go out with exact casing, checked on the raw socket |
| M4.8 | GENA publisher | M4.3 | Library changes notify subscribers; callback URLs outside the subscriber's LAN are refused |
| M4.9 | Interface changes: DHCP, Wi-Fi, sleep and resume | M4.1 | Devices find the server again without a restart |

Notes:

- Announce as UPnP 1.0, `MediaServer:1` and version 1 services. Old devices handle these best.
- Only send `DLNA.ORG_PN` when ffprobe data proves the profile. No profile is safer than a wrong one.
- Thumbnails need JPEG versions in DLNA sizes.
- Every file is listed and sent as it is, whatever the device can play. `playback.Decide` has no part in this until M6.
- An answer holds at most 5,000 objects, even if everything was asked for. `TotalMatches` tells the device to ask for more.

**Exit check:** browse, play and seek from VLC, Kodi and at least one real TV. Capture the traffic into `testdata/`. *Only partly done, on 2026-12-22, with generated samples in a private network.*

- GUPnP 1.6, a control point that isn't ours, found the server, read its descriptions, browsed every folder, fetched a range of every file, searched, and got an event when a file was added.
- It also followed the server to a new address, and noticed it stopping.
- ffmpeg played a film from its DLNA address and started another part-way through. GStreamer played it to the end.
- Their requests are in `testdata/captures/` in `internal/mediaserver`, and `testdata/` in `internal/ssdp`. Tests replay them.
- **Not tested:** VLC, Kodi, any TV or console, Windows, Wi-Fi, and a real computer going to sleep. Do these before relying on it, and fill in section 6.

Known limits:

- IPv4 only, as DLNA devices are.
- Searching one view of a library, such as its albums, searches the whole library.
- When a library stops being shared, a film that's already being sent carries on to its end. Everything else stops at once.
- The LAN filter goes by address, so it can't tell visitors that a router disguises as local. Never forward the DLNA port from the internet.
- Devices are told that something changed, but not which folder.
- An album or artist with no picture still lists one, which answers 404.

### M5: Play to (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M5.1 | Renderer discovery and registry | M4.1 | Devices appear and disappear in the UI without a refresh |
| M5.2 | DLNA renderer: load, transport, volume | M5.1 | Passes the shared renderer tests against the fake renderer |
| M5.3 | Capabilities from `GetProtocolInfo` | M2.5, M5.2 | Unknown or malformed entries are skipped, not fatal |
| M5.4 | GENA subscriber with polling fallback | M4.8, M5.2 | State stays right when a renderer never sends events |
| M5.5 | Reachable, signed media URLs | M4.7 | URL uses the address that routes to that renderer; tampered or expired URLs fail |
| M5.6 | Cast sessions and server-side queue | M5.2, M5.4 | The queue continues with every browser closed |
| M5.7 | Handoff both ways | M3.4, M5.6 | Browser to TV and back resumes within 5 s of the old position |
| M5.8 | Cast controls in the UI | M5.6 | Two browsers show the same state and can both control it |
| M5.9 | Fake renderer for tests | M4.3 | Can simulate slow, silent, rejecting and disconnecting devices |

Notes:

- Seek only after the renderer reports `PLAYING`. Many reject or ignore it earlier.
- `STOPPED` is ambiguous. Treat it as finished only near the end of the item; otherwise the user stopped it with the remote and the queue must not advance.
- Find the local address with a UDP `net.Dial` to the renderer, which sends no packet. Never use `localhost` or the browser's `Host` header.
- Signed URLs must outlast long pauses: renew validity while a session is active.
- If another app takes over the TV, end our session. Don't fight for control.
- With DLNA on, the server searches for renderers when it starts and every two minutes.
- A queue is a list's API path and an index, read 100 entries at a time. Another kind of list, such as a playlist or a shuffled one, goes in `listAt` in `internal/session`.
- Songs always carry on to the next. A film only does so within its series. Whatever the device can't play is skipped, with a message.
- Casting uses `/cast/<token>/` on the DLNA listener, for libraries that aren't shared too. A token lasts for the item's length and an hour more, or as long as its session.
- What a device can play comes only from `GetProtocolInfo`, which seldom gives sizes, bit depths or HDR. A device may still turn down something we thought it could play.

**Exit check:** start a film in the browser, move it to a TV, pause with the TV remote, see that in the browser, and move it back. *Passed on 2026-12-22 with a pretend TV only, as an automated browser test.* No real device has been tried.

- The browser tests use the real server and the pretend TV in `internal/fakerenderer`. They also cover two browsers controlling one TV, an album that plays on with every browser closed, and TVs that come, go and refuse.
- Rygel 46, a renderer that isn't ours, was found, played, paused, moved, turned down, muted and stopped in a private network, with its picture and sound thrown away. A short film played to its end and was marked as watched. Its answers are in `internal/renderer/dlna/testdata/rygel/`, and a test replays them.
- **Not tested:** any TV or speaker, Wi-Fi, a computer with several networks, and real Safari or a real phone as the remote control. Do these before relying on it, and fill in section 6.

Known limits:

- Photos can't be cast yet.
- A device that can't play a format gets a reason instead of the film until M6.
- Sessions end when the server stops. The position is saved.
- After a session ends, its address keeps working until the token expires.
- Films are sent without subtitles until M7.

### M6: Remuxing and transcoding

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M6.1 | ffmpeg supervisor: limits, cancellation, logs, temp cleanup | M0.3 | No processes or temp files remain after client disconnects, cancellation or a crash |
| M6.2 | Full `Decide`: remux, audio-only and video transcode | M2.5 | Never re-encodes a track the device can play |
| M6.3 | HLS for browsers | M6.1, M6.2, M3.4 | Seeking anywhere starts within 5 s on the reference machine |
| M6.4 | Progressive streams for DLNA | M6.1, M6.2, M4.7 | Time seek works; `HEAD` never starts ffmpeg |
| M6.5 | Hardware encoding: VAAPI, NVENC, QSV, with software fallback | M6.1 | Each encoder is proved by a test encode at startup, not by being listed |
| M6.6 | HDR to SDR tone mapping, 10-bit, rotation, audio downmix | M6.2 | Samples look and sound right on an SDR stereo device |
| M6.7 | Quality choice and bandwidth limits | M6.3 | User can cap quality; the choice is remembered per device |
| M6.8 | Transcode status page | M6.1, M2.7 | Shows reason, speed and progress; admin can stop a job |

Notes:

- With video copied, HLS segments can only start at existing keyframes. Index the keyframes first or use a growing playlist; evenly spaced segments are only safe when re-encoding.
- A live transcode has no known length: no `Content-Length`, no byte ranges, `DLNA.ORG_OP=10`, `DLNA.ORG_CI=1`.
- Offer the original and a transcoded `res` in DIDL-Lite, best match first. Many TVs only try the first.
- Run ffmpeg slower than unlimited once enough is buffered, or it fills the disk.

**Exit check:** every generated sample plays in a browser and on the test TV, with the decision reasons matching what happened.

### M7: Subtitles

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M7.1 | Find sidecar and embedded tracks, detect language and flags | M1.2 | Common naming patterns work, including forced and hearing-impaired |
| M7.2 | Character set detection, conversion to WebVTT and SRT | M7.1 | Non-UTF-8 samples display correctly |
| M7.3 | Track selection in the browser player | M7.2, M6.3 | Switching doesn't restart playback, except for burn-in |
| M7.4 | DLNA delivery: extra `res`, Samsung and LG extensions | M7.2, M4.5 | Text subtitles show on supported TVs |
| M7.5 | Burn-in for PGS, VobSub and complex ASS | M6.2 | Used only when the device can't show the track |

**Exit check:** text and image subtitles both work in a browser and on a TV.

### M8: Media management

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M8.1 | Edit metadata and artwork | M2.3, M4.5 | Edits survive a full rescan and reach DLNA clients |
| M8.2 | Resumable uploads | M2.1, D4 | An interrupted upload resumes; a partial file never enters the library |
| M8.3 | Rename and move | M1.3, D4 | Item ID kept; name collisions refused; can't leave the library root |
| M8.4 | Delete through a trash folder, with restore | M1.5, D4 | Restore brings back file, edits and watch state |
| M8.5 | Playlists | M2.3, M4.5, M5.6 | Playable in browser, castable, and browsable over DLNA |
| M8.6 | Bulk actions | M8.1, M8.3, M8.4 | Partial failures are listed per item |

Notes:

- Use `os.Root` for every file change, so paths and symlinks can't escape the library.
- Items being played or transcoded can't be moved or deleted.
- Permanent deletion is a separate, admin-only action that needs confirmation.

**Exit check:** upload, edit, rename, delete and restore a file while a TV is browsing the library.

### M9: Device profiles

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M9.1 | Profile format and matching by headers and description | M4.7, M5.3 | Profiles are data files; users can override without rebuilding |
| M9.2 | Built-in profiles for the D3 devices | M9.1, M7.4 | Each has a captured trace and a regression test |
| M9.3 | Devices page: assign profile, rename, block | M9.1 | Changes apply to the next request |
| M9.4 | Diagnostic recording for one device | M9.3 | Produces a bundle with tokens and private paths removed |

**Exit check:** complete the compatibility table in section 6 for every D3 device.

### M10: Chromecast and AirPlay

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M10.1 | Pick a Go Cast library or write a minimal client | M5.2 | Choice recorded in section 2 with reasons |
| M10.2 | Chromecast renderer, including HLS and subtitles | M10.1, M6.3, M7.2 | Passes the shared renderer tests and works on a real device |
| M10.3 | AirPlay feasibility spike | M5.2 | Written go or no-go; no production code |

Notes:

- `vishen/go-chromecast` last released in April 2025, so check it is maintained before depending on it.
- Chromecast discovery is mDNS, not SSDP, and its web receiver needs CORS headers on HLS and subtitle URLs. Allow that only on signed cast URLs.

### M11: Hardening and release

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M11.1 | Security review and fuzzing of SSDP, SOAP, DIDL-Lite and range parsing | M4–M10 | Findings fixed or recorded; fuzz targets run in CI |
| M11.2 | Load and soak tests | M6 | 72 h of browsing and casting with flat memory, goroutines and file handles |
| M11.3 | Packages: static binary, systemd unit, container image | M0.7 | Each installs on a clean machine; container docs require host networking |
| M11.4 | Backup, restore and upgrade path | M0.4 | A database from each earlier release upgrades in CI |
| M11.5 | User docs: install, firewall, troubleshooting | M11.3 | Someone new can install and reach a TV using only the docs |

## 5. Testing

| Layer | Approach |
|---|---|
| Unit | Table tests for `Decide`, parsers, URL signing and session state |
| Time-based | `testing/synctest` with fake connections for SSDP refresh, event expiry and session timeouts |
| Protocol | Golden XML plus replayed requests captured from real devices |
| Renderer contract | One shared suite run against every `Renderer` implementation |
| Integration | Real SQLite, real ffmpeg, generated samples, temporary directories |
| Browser | End-to-end tests of the main journeys |
| Manual | Section 6, on real devices at each milestone exit |

**Sample matrix:** MP4, MKV, WebM, MPEG-TS and AVI; H.264, HEVC, 10-bit HDR, AV1 and MPEG-2; AAC, AC-3, E-AC-3, DTS, FLAC, MP3 and Opus; text and image subtitles; rotated, variable frame rate, truncated and zero-length files. Use the smallest useful size. The list is `Samples` in `internal/testmedia`, which checks each file with ffprobe after making it.

**Range tests:** no range, first bytes, middle, open-ended, suffix, past the end (416), and `HEAD`, each comparing exact bytes.

**Tools:** `gupnp-tools` for inspecting devices, VLC and Kodi as clients, Wireshark for captures. None of gupnp-tools, VLC or Kodi is on the development machine's `PATH` yet.

## 6. Compatibility record

Fill in with observed results only. Never infer a pass from a spec sheet.

| Device and firmware | Finds server | Browse | Direct play | Seek | Transcode | Subtitles | Play to | Date |
|---|---|---|---|---|---|---|---|---|
| *(none tested yet)* | | | | | | | | |

## 7. Risks

| Risk | Effect | Response |
|---|---|---|
| Devices depart from the standard | Works in VLC, fails on a TV | Test on a real TV before M6 is done, as M4 and M5 had none; keep captures; profiles as data |
| No target devices named | Profiles built on guesswork | Settle D3 before leaving M6 |
| Multicast blocked by VLANs, guest Wi-Fi, containers or firewalls | Server is invisible | Startup diagnostics, host networking docs, adding a renderer by address |
| Transcoding overloads the machine | Stuttering for everyone | Job limits, hardware encoding, prefer remuxing |
| File operations lose data | Unrecoverable | Read-only by default, trash, `os.Root`, fault-injection tests |
| DLNA has no authentication | Anyone on the LAN can browse shared libraries | Per-library visibility, separate listener, LAN filter, device blocking |
| Malicious media exploits ffmpeg | Code execution or file disclosure | Separate process, allowed formats and protocols only, timeouts, systemd sandboxing |

## 8. References

Checked on 2026-12-22:

- [ContentDirectory:1 specification](https://openconnectivity.org/wp-content/uploads/2015/11/UPnP-av-ContentDirectory-v1-Service.pdf) (read for M4, along with ConnectionManager:1 and the UPnP Device Architecture 1.0)
- [goupnp av1 package](https://pkg.go.dev/github.com/huin/goupnp/dcps/av1), v1.3.1 (not used; see D11)
- [anacrolix/dms](https://github.com/anacrolix/dms), v1.9.1
- [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), v1.64.0
- [async-upnp-client DLNA constants](https://github.com/StevenLooman/async_upnp_client/blob/development/async_upnp_client/profiles/dlna.py), for flag and seek bits
- [MiniDLNA](https://sourceforge.net/projects/minidlna/) and [Gerbera](https://github.com/gerbera/gerbera), for how servers that work with TVs behave
- [CallStranger, CVE-2020-12695](https://github.com/yunuscadirci/CallStranger), for event callback abuse

The full DLNA guidelines are a paid standard and weren't consulted. DLNA-specific values in this project come from open-source implementations and general knowledge, so confirm them against real devices.
