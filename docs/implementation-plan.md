# OMGMedia implementation plan

Status: **all milestones are built, though nobody has tried M15 with a real key for TMDB, and nothing since M4 has been tried on a real TV, Chromecast or FCast receiver, nor M12 with a real music app. The profiles for real devices (M9.2) wait for some, and the 72 hours of M11.2 haven't been run. [What's left for the owner](#whats-left-for-the-owner) lists it all**. Last updated 2026-12-22.

Day-to-day rules and protocol constants are in [AGENTS.md](../AGENTS.md). This file covers what gets built, in what order, and how we know each part is done.

## 1. Goal

A single Go server that:

1. Is found by TVs, consoles and apps on the LAN, which can browse and play its library over DLNA.
2. Has a web interface for managing the media on the server.
3. Plays media in the browser.
4. Hands playback from the browser to a TV ("Play to"), keeping the position, and hands it back again.
5. Remuxes or transcodes whatever a given device can't play directly, including subtitles.

### In scope

Video, music and photos. DLNA media server and controller, web UI, accounts, media management, playlists, resume positions, transcoding with hardware acceleration, subtitles, per-device workarounds, Chromecast, FCast, music apps that use OpenSubsonic, and posters and album covers from the internet. AirPlay was looked into, and isn't included ([why](airplay.md)).

### Out of scope

- Live TV, tuners and DVR.
- DRM-protected media.
- Access from outside the LAN. Use a VPN; the DLNA listener must never face the internet.
- Acting as a DLNA renderer, where other apps cast *to* OMGMedia.
- Official DLNA certification. Describe the project as "DLNA-compatible".
- Fetching descriptions, ratings or titles from online services. Only pictures are fetched, for libraries that ask for it (see decision D6).

## 2. Decisions

Defaults the plan is built on. Those marked **open** are the project owner's to confirm; "Needed by" is when changing them starts to cost rework.

| ID | Decision | Default | Why | Needed by |
|---|---|---|---|---|
| D1 | Go module path | `github.com/OMG-Software/OMGMedia` | Matches the sibling projects. Confirmed by the owner | Settled |
| D2 | Web UI stack | React, TypeScript, Vite, embedded with `go:embed` | The player, queue and live cast state suit a client-side app; embedding keeps one binary. Accepted by the owner | Settled |
| D3 | Target devices | **Open.** No physical devices named yet | Decides which workarounds matter. M4 to M9 were built and tested without any, with cautious guesses for a device that says little about itself (D26). M9 says how to add one | Whenever there's a device |
| D4 | Changing files on disk | Libraries are read-only until an admin allows changes in Settings, for each library. M8 was built on this default | Rename and delete bugs destroy user data | Settled |
| D5 | Libraries visible over DLNA | Explicit choice when a library is created | DLNA has no login, so shared means visible to the whole LAN. Built this way in M4 | Settled |
| D6 | Online metadata (film posters, album data) | Pictures only: posters and album covers, for libraries where an admin ticks a box (M15, D95 to D103). No descriptions, ratings or corrected titles; those come from tags and what users edit | Asked for by the owner on 2026-12-22. It sends names to third parties, so it's off until someone turns it on | Settled |
| D7 | Project licence | GPLv3 | Chosen by the owner; matches TheWatcher and Merovingian. Dependencies must be compatible, as MIT, BSD and Apache 2.0 are | Settled |
| D8 | Database | SQLite through `modernc.org/sqlite` | No separate service, no CGo, simple cross-compiling. FTS5 confirmed by a test | Settled |
| D9 | Transcoder | External `ffmpeg` and `ffprobe` processes | A crash can't take the server down | Settled |
| D10 | SSDP | Our own `internal/ssdp` | Needs a per-interface `LOCATION`, response jitter and injectable clocks and sockets | Settled |
| D11 | Controller SOAP client | Our own, in `internal/upnp`. Changed in M5 from `github.com/huin/goupnp` | M4 had already written most of the SOAP code. goupnp reads answers of any size, and has no time limits or checks on the addresses a device gives | Settled |
| D12 | Eventing (GENA) | Our own `internal/gena`, server and client | No subscription support was found in goupnp's docs | Settled |
| D13 | Config file | TOML, through `github.com/BurntSushi/toml` | Allows comments, reports line numbers, no further dependencies | Settled |
| D14 | Migrations | Our own, numbered SQL files and `user_version` | About 60 lines; a library would add many dependencies | Settled |
| D15 | Symbolic links inside a library | Ignored. The library's own folder may be one | They can lead outside the library or in circles | Settled |
| D16 | Forgetting missing files | Never automatic | An unplugged drive looks the same as a deletion. M8 doesn't offer it to an admin either, as it wasn't one of its tasks | Any time |
| D17 | Password hashing | Argon2id, through `golang.org/x/crypto` | The standard library only has PBKDF2, which is easier to crack with graphics cards | Settled |
| D18 | Multicast sockets | `golang.org/x/net/ipv4` | One socket has to join the group on several interfaces and say which one a packet came in by. The standard library can't without code for each system | Settled |
| D19 | DLNA when first installed | On, on every local network | It's the point of the program, and shows only libraries that someone chose to share. `dlna.enabled` turns it off | Settled |
| D20 | DLNA object IDs | `l3` for a library, `l3-album` for a view of it, `c42` for a container, `i99` for an item | Something keeps one ID wherever it's listed, instead of one for each place it can be found | Settled |
| D21 | Who may control a cast | Anyone who is logged in sees and controls every session, like a remote control on the table. Progress is saved for whoever started it | Everyone in the room is watching the same TV, and every user can already see every library | Settled |
| D22 | Casting when `dlna.enabled` is off | Off too, and the buttons for it are hidden | Devices fetch from the DLNA listener, which is then closed. To cast without sharing, leave DLNA on and share no library | Settled |
| D23 | HLS for browsers | A playlist that grows, starting at the place asked for. Seeking beyond what has been made starts a new one | A complete playlist in advance needs evenly spaced segments, which a copied picture can't give, or an index of every keyframe, which takes long to read from a big file | Settled |
| D24 | HLS in browsers that lack it | `hls.js` 1.7.5, the light build (Apache-2.0) | All but Apple's need a script. It's loaded only when something is converted. The content policy allows `blob:`, for media only | Settled |
| D25 | What we convert to | H.264, 8-bit, at most 1080p60 and 10 Mbit/s, with AAC in stereo, or Dolby Digital 5.1 where the device plays it | Everything plays it, and most machines can make it in time | Settled |
| D26 | Devices that say little about themselves | One that browses gets the converted version first if few TVs would play the original, as the `default` profile has it. Another profile can say otherwise. In "Play to", unknown sound formats are converted, but the picture is sent as it is, and converted only if the device refuses it or doesn't play it | A film with no sound looks as if it works, but one that doesn't start is noticed and tried again | Settled, as a profile can change it |
| D27 | Moving about in a converted film on a TV | The TV gets a new address that starts there | It works on any device. `TimeSeekRange.dlna.org` is offered too, for those that browse | Settled |
| D28 | Subtitles on a renderer that doesn't say if it shows them | Sent as text, in every known form. The remote control says it isn't sure, and offers to draw them onto the picture instead, which is remembered for the device | Drawing means converting the whole film, which is a lot to do on a guess. No TV has been tried, but a profile can settle it for one | Settled |
| D29 | Subtitles that are pictures, and styled ones | Pictures are drawn onto the film, as nothing else shows them. ASS is sent as text with simple styles, and drawn if someone asks | A film should play as it is where possible | Settled |
| D30 | Fonts inside films | Never used. ffmpeg gets only fonts that are installed | They're data from strangers, for a font parser with a history of holes | Settled |
| D31 | Which subtitles to show at first | Each user's last choice of language, or none. Forced text in the language of the sound is shown even without a choice | People choose the same nearly every time | Settled |
| D32 | Character sets | `golang.org/x/text` (BSD-3) for the tables, and our own detection | Go has no tables of its own. Detectors for web pages expect a page | Settled |
| D33 | Proof that a library is there before changing it | Allowing changes writes a marker to `.omgmedia` in the library, and tries a rename there. Nothing is changed without the marker | A drive that isn't mounted leaves an empty folder, which would otherwise be filled | Settled |
| D34 | Pictures that users choose | JPEGs of up to 1600×1600 in the database, one for all items that share it | It works in read-only libraries, and is in the same backup as other edits | Settled |
| D35 | Trash | `.omgmedia/trash/<id>/` in the library itself, with the path each file had. Nothing empties it except an admin who confirms it | A rename in the same filesystem is instant and can't fail half-way. The files stay with their drive | Settled |
| D36 | Moving | Within a library, on one filesystem. Anything else is refused | Copying and then deleting has more ways to go wrong. Identity ends at a library's edge too | Settled |
| D37 | Files that go along with a film or song | Its subtitles, and files named after it with a picture, subtitle, `.idx`, `.nfo` or `.lrc` ending. Covers for a whole folder stay | They mean nothing without it | Settled |
| D38 | Who owns a playlist | Whoever made it. Only they can change it, admins included. One switch shares it with the other users and with devices | Everyone can play what's shared, but nobody finds their own list changed | Settled |
| D39 | Files in use | Can't be renamed, moved or deleted while they're played here, cast, converted or sent. The message says to whom. A browser has to say so again within 75 s, or it no longer counts | A closed browser can't say goodbye | Settled |
| D40 | Uploads | Parts of up to 64 MiB, each with a CRC-32, straight to a hidden folder in the library. The whole file is probed before it's moved into place | HTTP over plain connections has no better way to resume, and browsers have no other checksum without HTTPS. No protocol such as tus is needed for our own client | Settled |
| D41 | Format of device profiles | TOML files, read strictly, with `internal/device/profiles` built in and `<data_dir>/profiles` on top. What one leaves out comes from `default` | The settings file is TOML too, so there's one format to learn and no new dependency | Settled |
| D42 | Built-in profiles without the device | Only facts that MiniDLNA's or Gerbera's source or Google's list of supported media states, or our own captures. Each says which, and all but ffmpeg's are marked as untested. No profile recognises a renderer by its maker, as neither source says how | A wrong guess is worse than the cautious default, and nobody could tell where it came from | When there are devices |
| D43 | Who's who among devices | A renderer by its UUID, and anything else by its address. No MAC addresses | Devices that browse send nothing else that's reliable. Phones change their MACs, and reading them needs code for each system | Settled |
| D44 | What blocking promises | It covers every route of the DLNA listener, and casting. It's by address, and the UI says what that can't promise. A block follows a renderer that has moved, once it's found again | DLNA has no login. A library that has to stay private shouldn't be shared (D5) | Settled |
| D45 | What a recording leaves out | It keeps only headers, elements and attributes from a list, and replaces the rest. It's in memory only, one at a time | A list of what's private would always miss something | Settled |
| D46 | Choosing the sound track | The server picks it and sends only that one, with the picture copied. The first or default track of an original is sent as it is | Hardly any browser can switch, and DLNA has no way to ask a TV to | Settled |
| D47 | Google Cast client | Our own: `internal/castv2` for the protocol, `internal/mdns` for finding devices, `internal/renderer/cast` for the rest. No new dependency | See the notes of M10. No Go library limits what a device can make it read, or checks addresses, and most bring many dependencies | Settled |
| D48 | Proof that a Chromecast is one | None. The connection is encrypted, but anyone on the network could pose as one | They make their own certificates, for a few days each, so there's nothing to compare. Google's device authentication only shows that something was certified, not which one it is. A false one learns a title and an address for one file, as a false TV does with DLNA | Settled |
| D49 | Chromecasts and the DLNA settings | They follow `dlna.enabled`, `dlna.listen` and `dlna.interfaces`, with no setting of their own | They fetch from the same listener (D22), so they need it on, and the same networks. Turning DLNA off, or limiting it to this machine, also keeps mDNS off the network | Settled |
| D50 | Web pages from other sites on the DLNA listener | Allowed at `/cast/<token>/…` with a valid token, and nowhere else | A Chromecast plays things in a web page from Google. Whoever knows the token may have that file anyway | Settled |
| D51 | Moving about in a converted film on a Chromecast | As on a TV (D27): from here, it gets a new address that starts there. On the device itself, people can move within what has been made so far | The playlist has only what has been made (D23), and this works the same everywhere | Settled |
| D52 | What Chromecasts are sent | What Google says that every model plays, and more for models with a profile. Speakers and groups get sound only | They don't say what they play. Several models only call themselves "Chromecast", so they're treated as the oldest until someone chooses a profile | When there are devices |
| D53 | AirPlay | No, for video and for sound | Not documented by Apple, changed in tvOS 26 with no released open-source sender that keeps up, and no device to test with. [airplay.md](airplay.md) has the details, and when to look again | When its conditions are met |
| D54 | Logging in from music apps (OpenSubsonic) | Generated passwords, one for each app, that only work there and can be revoked | Many apps send a hash that can only be checked by someone who has the password itself. Users' own are only kept as Argon2id hashes, and that must stay so | Settled |
| D55 | Order of the last milestones | M12, M13 and M14 before M11 | The owner asked for all three after M10. The security review and the soak test then cover them too | Settled |
| D56 | Keeping app passwords | 20 random characters (100 bits), encrypted with AES-256-GCM and found by an HMAC. The key is in `app-passwords.key` in the data directory, not in the database. A user can have 50, and they survive a change of the user's own password | The server has to know them (D54). A copy of the database alone lets nobody in. Whoever can read both files can read them, and then gets at that user's music, playlists and stars, but not at the web interface. If the key is lost, apps need new passwords | Settled |
| D57 | Wrong logins from music apps | Counted by address with the rules of the web login, but apart from it. Only failures count | An app with an old password tries again and again, and mustn't lock its owner out of the web interface | Settled |
| D58 | Web pages from other sites at `/rest/` | Any may ask and read the answer (`Access-Control-Allow-Origin: *`, never with credentials). Nothing changes for `/api/`, and the `Host` check covers both. No JSONP | Many music apps are web pages. The login is always in the request, never in a cookie, so a page can't use a visitor's. JSONP runs an answer as a program, and isn't needed with this | Settled |
| D59 | What music apps see | Songs in libraries of the kind music, whether or not devices may see them. Nobody is an admin there. Of a playlist, they see the songs that can be played, and leave the rest as it is | It's all that these apps are for, and a lost phone gives away the least | Settled |
| D60 | What songs are converted to for apps | MP3 or AAC (ADTS), at 32 to 320 kbit/s, and only if the app asks for a format or a limit. Any other format becomes MP3. Two at once for each app password, and films go first | An app doesn't say what it plays, and asks if it can't. Both can be sent as they're made | Settled |
| D61 | What counts as playing a song | `scrobble` from an app adds to a count for each user, which the song's page shows. It doesn't mark the song as watched | Apps fetch songs early and keep copies, so sending one means nothing | Settled |
| D62 | Downloads | One rolling prerelease with the tag `latest`, replaced by every revision of `main` that passes. Version `0.1.0` from `internal/version`, and the number of the CI run, so that each package replaces the one before | Asked for by the owner on 2026-12-22. Like the owner's `omg-review-bot`. File names have no version, so links to them stay the same. The packages aren't signed | When there's a first numbered release |
| D63 | What the packages start | Nothing. They contain a service, which someone turns on. *At first it was one for whoever turned it on, and ran as them. See D79* | Nothing is announced on a network without someone asking for it | Settled |
| D64 | Windows | Supported, with an installer for one user and a zip. No service: it runs in a window | Asked for by the owner. Every Go test runs there too. ffmpeg gets the open file as its input, as Windows can't pass on more than that | If people ask for a service |
| D65 | Converting ahead of time | A copy beside the original, only of films that need it, in our own data directory. The original is never changed or replaced. Converting while playing stays, for whatever has no copy that suits | Asked for by the owner on 2026-12-22. A copy can be sent like any file, so moving about works on every TV, and a slow computer can keep up. Replacing originals would lose HDR, 4K and surround sound for good, and libraries are read-only (D4) | Settled |
| D66 | What prepared copies are | MP4 with H.264, 8-bit, at most 1080p, and AAC in stereo, with its index at the front. A picture that's already like that is copied, not converted again | Nearly everything plays it. Many 4K TVs play HEVC too, but older ones and some browsers don't, and those that do can have the original | After a real TV has been tried |
| D67 | FCast versions | 4 for receivers that announce it, and else 3, or 2 for the oldest. Not 1. One that announces version 4 is never spoken to in an older one | On 2026-12-22 the released app for computers speaks 4 (3.0.3 and later) and still accepts 3. Those for Android (2.1.5) and webOS (2.0.1) and the older one for computers (2.2.4) speak 3, and Tizen's (1.0.0) speaks 2. So 3 alone would nearly do, but only 4 says what a receiver plays, takes subtitles beside a film, and encrypts. 1 has no way to tell whether something arrived. Going back to 3 would let anyone on the way turn encryption off | Settled |
| D68 | FCast client | Our own: `internal/fcast` for the protocol, with a small reader and writer of FlatBuffers in `internal/fcast/flat`, and `internal/renderer/fcast` for the rest. No new dependency | There's no Go library for it. Google's for FlatBuffers has no check of what it reads, and stops the program at a bad offset. We need a dozen tables | Settled |
| D69 | Proof that an FCast receiver is one | With version 4, the key in its certificate has to be the one that it announced. With 2 and 3, none, and nothing is encrypted | It's all that the protocol has. It keeps out those who only listen. Announcements are signed by nobody, so it doesn't keep out someone who announces a receiver of their own, who learns a title and an address for one file, as in D48 | Settled |
| D70 | Which FCast receiver is which | By the name that it announces. A receiver with another name is another device, and what was chosen for it stays with the old name | Nothing else stays the same: it makes a new key each time it starts, and may get another address. A newcomer with the same name is only believed if the one that we know no longer answers | If the protocol gets an ID |
| D71 | FCast receivers and the DLNA settings | As for Chromecasts (D49 to D51): no setting of their own, the same listener and networks, and HLS for what has to be converted | The same reasons. Receivers built on a browser also need what D50 allows | Settled |
| D72 | Subtitles on FCast receivers | With version 4, sent as text if the receiver says that it takes them, and the remote control says that it isn't sure. With 2 and 3, drawn onto the picture | Only version 4 has a way to send them. A receiver can still turn them down once it knows the film, and does so for one that it takes for live | When there are receivers to try |
| D73 | 5.1 and prepared copies (completes D66) | A copy has one sound track, the one that plays unless someone chooses another. AAC in the film is kept with all its channels, and anything else becomes AAC in stereo, at 256 kbit/s. A device that would get more channels, or the original picture, from live converting isn't sent the copy | Nobody may get worse sound or picture because there's a copy. A second track would leave that to each device's choice, which few let people make, and would make every copy larger for a few devices. Live converting still serves those as well as before | When a TV has shown that it picks the right one of two tracks |
| D74 | How the picture of a copy is converted | `libx264` in software, `medium`, CRF 20, at most 10 Mbit/s, with a keyframe every 2 s. Never with a graphics card | The figures are under M14. It was never worse than live converting (`veryfast`, CRF 21), and clearly better in dark scenes. `slow` took from a fifth longer to over twice as long, and only did better in the dark scene. Measured on generated pictures, which aren't real films | After trying it on real films |
| D75 | Which copies make room | Those that were asked for, or whose film was played, push out the one played longest ago, but never one that's being played or was in the last hour. A library that prepares everything stops when there's no more room. What was pushed out may be made again; what an admin deleted isn't, unless someone plays the film or asks | A library larger than the limit would otherwise be converted in circles for ever | Settled |
| D76 | When a copy is given up | FFmpeg failing twice, or the server stopping three times in the middle of it, or a result that's too short or has the wrong tracks. Then only an admin can have it tried again. A stopping server, a missing film or a lack of room that we knew of doesn't count | One bad file could otherwise keep the computer busy for ever, or bring the server down each time | Settled |
| D77 | The folder for copies | Has a file, `omgmedia-copies.txt`, that shows it's the right one. Without it, nothing is made, used or forgotten, apart from in the data directory, where it means that someone cleared the folder. One that's inside a library isn't used, and a library can't be added around it. Only files named exactly like ours are ever deleted | It may be on a drive that isn't always there, and hold other things. Scans would take copies for films | Settled |
| D78 | Copies for TVs that browse | At `/prepared/i<ID>.mp4`, in place of the converted version, with byte ranges (`OP=01`) and marked as converted (`CI=1`). Addresses of the converted version that a TV remembers go on working. A film counts as played on a TV once it has been sent for a minute | Object IDs stay as they are, as TVs remember them. Many TVs open the start of every film in a list, which would otherwise ask for a copy of each | After a real TV has been tried |
| D79 | Who the service runs as | A user and group of its own, `omgmedia`, which the Linux packages make, and which are also in `video` and `render`. The data is in `/var/lib/omgmedia`, the settings in `/etc/omgmedia`. Both stay when the package is removed, and so does the user | Asked for by the owner on 2026-12-22. It runs without anyone logged in, and a hole in it or in ffmpeg can't reach what everyone here isn't allowed to. The price is that people have to let it read their media, so messages say who it runs as | Settled |
| D80 | The firewall | The packages open `firewalld` (in the default zone) or `ufw`, and the Windows installer its firewall for private networks. Only once, so that an update never opens what someone closed. Removing them closes it again | Asked for by the owner on 2026-12-22. What was opened is noted in `/var/lib/misc/omgmedia-firewall`, and on Windows in the registry | Settled |
| D81 | Where searches for TVs leave from | UDP, at the number of the DLNA port, or any other if that's taken | TVs answer to where the search came from, and a firewall can only let that in if it's always the same | Settled |
| D82 | A new password from an admin | Also removes that user's app passwords. Users who change their own keep them | An admin does this when somebody else got in, and they may have made an app password meanwhile | Settled |
| D83 | Limits for one address | At most 32 connections to the DLNA listener and 256 to the web listener, of 256 and 1024 in all. The computer itself has no limit, as it may be a proxy. On the DLNA listener, one address can also only have a few calls answered at once | Anyone on the network can connect to the DLNA listener without a login, and could otherwise keep every TV out | Settled |
| D84 | Web pages and the DLNA listener | Requests that a browser says come from another site are refused, except at `/cast/` with a valid token | No TV sends such headers, and a page has no business there. An old browser that sends none still gets through, but can't read the answer | After a real TV has been tried |
| D85 | Known vulnerabilities | `govulncheck` and `npm audit` run in a workflow of their own, with each push and each Monday. It fails if there's something, but doesn't hold back a release | A new advisory is about the release that people have too, and holding back the next might keep a fix from them. As it fails by itself, it isn't lost among other steps, and GitHub sends a message | Settled |
| D86 | Fuzzing in CI | Every target gets 20 s with each push, in four jobs side by side. A crash fails the run and holds back the release, and its input is kept with the run | A crash there is a way for anyone on the network to stop the server. Rerunning the job searches anew, so it can't block for ever | Settled |
| D87 | Backups | `omgmedia backup FILE` makes one `.tar.gz` while the server runs, with a copy of the database made by SQLite (`VACUUM INTO`), the key for app passwords, own profiles and the settings. `restore` only works where there's no data, logs everyone out, and leaves the settings to people | Copying the files of a database in use can give a broken one. A web login in an old backup may be one that somebody ended for a reason. Another computer needs other settings | Settled |
| D88 | The container image | Alpine with its own ffmpeg, as user 1000, with the data in `/data`, and no drivers for graphics cards. It has the program from the tgz, and what's published is the very image that was tested. Tags are `latest` and the version with its build | Alpine's ffmpeg can make H.264, and is much smaller than Debian's. User 1000 is the first person on most computers, whose media it is. Drivers would make it several times as large, and couldn't be tested | When someone asks for a graphics card |
| D89 | What the service may do | No capabilities, no new namespaces, a limited set of system calls, and no view of other processes. Not `PrivateDevices`, `ProtectClock` or `MemoryDenyWriteExecute`, and home folders stay readable | The first three would take away the graphics card, or could. Media is often in home folders, where the rights of the user `omgmedia` decide | Settled |
| D90 | The first account | Whoever opens the web page first makes it, from any machine. There's no code from the log any more | The owner's choice, on 2026-12-22. Until it's made, someone else on the network could get there first, so the README says to do it right away, and the log warns | Settled |
| D91 | Guest access | A setting for admins, off at first. With it, anyone who can open the web page sees and plays what's in public libraries. Each library has its own tick box for that, also off at first, and apart from sharing with devices | Asked for by the owner on 2026-12-22. TVs and visitors are different people, so one tick box for both would open libraries by surprise | Settled |
| D92 | What guests may do | Browse, search and play. Not change anything, cast, see playlists, or hear what others play. Their conversions leave room for users, and don't lead to prepared copies | Anyone could be one, so nothing that they do may last, or get in the way of others | Settled |
| D95 | Which services | MusicBrainz and the Cover Art Archive for albums, TVmaze for series, and TMDB for films. TMDB needs a key, which each admin gets for free. Without one, films get no posters | The first three want no key, and say how fast one may ask. No lawful source of film posters without a key was found. A key of ours in an open program would be everyone's, and TMDB's terms are with whoever holds it | Settled |
| D96 | What leaves the network | Titles and years of films, names of series, and artists and names of albums, only for a library whose box is ticked and only for what has no picture of its own. Each tick box is off at first, for libraries that exist too | The owner asked for a box on each library. Names of films say something about people, so nobody should send them by surprise | Settled |
| D97 | Which picture wins | One that a user chose, then one beside the file, one inside it, one from the internet, and a frame of the film. A series and its seasons show the series' poster, an album and its songs the cover, and episodes keep their frame | What people put there themselves is right more often than a search. A frame says which episode it is, and ten equal posters don't | Settled |
| D98 | When a match is good enough | The title has to be the same, apart from case, accents, punctuation, a leading article, "&", and words such as "Remastered". For films, also the year, within one, and for albums the artist. If two fit equally well, none is taken. A film without a year needs a title of three words or more. Names from cameras and the like aren't sent | A wrong poster is worse than none | After trying it on a real collection |
| D99 | Where online pictures are kept | As files in `online/` in the data directory, at most 1024×1024, named after their content. The database keeps what was asked and what came of it. They aren't in backups, and are fetched again after a restore. The key for TMDB is in the backup, like that for app passwords | A big library has thousands, which would make the database and every backup large. TMDB's terms also limit how long a copy may be kept, and nobody would clean up old backups | Settled |
| D100 | TMDB's six months | Its posters are asked for again after 150 days, and deleted after 175 if that didn't work, whether or not TMDB can be reached. Removing the key deletes them at once, with what's known about the films there | Its terms allow no more than 6 months, and ask for this when the use ends | If TMDB changes its terms |
| D101 | How the server gets to the internet | One package, `internal/online`, with a client of its own: HTTPS on port 443, to a fixed list of hosts, and only at public addresses, checked when it connects. Only the Cover Art Archive may redirect, to `archive.org`. No cookies, and **no proxy**, even if the environment names one | A proxy looks up names itself, so the check of addresses would check nothing. A server that can only get out through a proxy gets no pictures | If someone needs a proxy |
| D102 | How tests pretend to be the internet | A build tag, `pretendonline`, for the server that browser tests use. It then knows only a program on this machine. Go tests set unexported fields | A setting would let whoever can change it send the server elsewhere. A browser test checks that the ordinary program doesn't have it | Settled |
| D103 | Turned down pictures | **Not this one** is remembered for that title, also if the library is turned off and on again or the file goes away. Only **Look again** at that very thing undoes it | Otherwise the same wrong poster would come back each time | Settled |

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
| Web | `:8080` | UI, JSON API, browser streams, and `/rest/` for music apps | Login, cross-origin checks, `Host` allowlist, optional TLS. `/rest/` takes app passwords only, and web pages from anywhere may use it (D58) |
| DLNA | `:8200`, plain HTTP | Device description, SOAP, events, media for devices | LAN source addresses only, no admin routes, no CORS except for signed cast addresses (D50) |

They are separate because TVs can't log in and usually can't use HTTPS. SSDP uses UDP 1900. Looking for Chromecasts uses UDP 5353 (mDNS), which is shared with other programs, and TCP 8009 to reach them.

### 3.3 Package layout

```text
cmd/omgmedia/         main: flags, wiring, shutdown
internal/config/      load and validate configuration
internal/backup/      one file with all that can't be made again, and putting it back
internal/lifecycle/   run tasks, stop them and child processes in time
internal/store/       SQLite access, migrations/
internal/library/     scanning, watching, matching moved files, titles and grouping
internal/media/       media model shared by everything; no I/O
internal/ffmpeg/      safe ffmpeg and ffprobe arguments, limited output
internal/probe/       ffprobe wrapper, EXIF
internal/artwork/     thumbnails, covers, cache
internal/online/      posters and album covers from the internet; the only one that goes there
internal/fakeonline/  a pretend internet for tests, and pretendservices/, which runs it as a program
internal/manage/      changes to the files in a library: move, trash, restore, upload
internal/playback/    capability profiles and the Decide function
internal/transcode/   ffmpeg supervisor, HLS, progressive streams, hardware detection
internal/prepared/    copies of films made beforehand: which, when, where, and for how long
internal/disk/        how much room a drive has
internal/subtitle/    discovery, extraction, conversion
internal/rootfile/    opens a file in a folder, never one outside it, and never waits
internal/stream/      media handlers used by both listeners
internal/lan/         network interfaces, and which addresses are local
internal/ssdp/        discovery: advertise, respond, search
internal/mdns/        looks for services by multicast DNS
internal/castv2/      connections to Google Cast devices, and their messages
internal/fcast/       connections to FCast receivers, their messages, and flat/ for FlatBuffers
internal/upnp/        device descriptions, SOAP server and client, DIDL-Lite
internal/gena/        event publisher and subscriber
internal/mediaserver/ ContentDirectory, ConnectionManager, MS registrar
internal/renderer/    Renderer interface, registry
internal/renderer/dlna/  AVTransport and RenderingControl
internal/renderer/cast/  Chromecast
internal/renderer/fcast/ FCast receivers
internal/renderer/nearby/ keeps the list of devices that mDNS finds
internal/renderer/renderertest/  the tests that every Renderer must pass
internal/fakerenderer/   a pretend TV for tests, and faketv/, which runs it as a program
internal/fakecast/    a pretend Chromecast for tests, and fakechromecast/, which runs it as a program
internal/fakefcast/   a pretend FCast receiver for tests, and fakefcastreceiver/, which runs it as a program
internal/testnet/     a network in memory, for tests with a fake clock
internal/session/     cast sessions, queue, handoff
internal/device/      device profiles, profiles/, and the book of devices that we've met
internal/diagnostics/ recordings of one device, and taking out what's private
internal/loadtest/    uses a real server for hours, and looks for leaks
internal/testmedia/   generates the media samples (make samples)
internal/auth/        users, sessions, app passwords, signed media URLs
internal/subsonic/    the OpenSubsonic API for music apps, at /rest/
internal/api/         JSON API, SSE and the web listener's protections
internal/events/      passes news to connected browsers
internal/httpserver/  runs a listener as a lifecycle task, and limits each address
web/                  web UI source, embed.go and browser tests; dist/ is embedded
testdata/             generated samples and captured device traffic
```

Dependency rule: `playback` imports nothing that does I/O, `api` never imports `renderer/dlna`, `renderer/cast` or `renderer/fcast`, DLNA types never leave `upnp`, `mediaserver` and `renderer/dlna`, those of Google Cast never leave `castv2` and `renderer/cast`, and those of FCast never leave `fcast` and `renderer/fcast`. The pretend devices are never part of the program.

### 3.4 Two interfaces that shape everything

**Playback decision.** One pure function serves browsers, DLNA devices and Chromecast:

```go
// Decide picks how a device with these capabilities should be sent m. It
// prefers the original, then a copy that was prepared, then a new container,
// then converting only the sound, and only then converting the picture.
func Decide(m Media, caps Capabilities, prefs Preferences) Decision

type Preferences struct {
    Outputs []string // containers it can be converted to, best first
    Quality Quality  // the most that someone wants
    Failed  bool     // the original didn't play, whatever the device says
}

type Decision struct {
    Method       Method   // Direct, Prepared, Remux, Transcode, None
    Reasons      []string // why it isn't sent as it is, in plain words
    Container    string
    Video, Audio *Track   // copy, or codec, size, bit rate, tone mapping
}
```

`Preferences` also has the track of subtitles that someone wants, whether they want it drawn onto the picture, and whether this server can do that. `Decision.Subtitle` says how the track gets to be seen (`text`, `draw` or `hidden`), why, and whether that's a guess. The sound track that someone wants works the same way: `Preferences.Sound` asks for one, and `Decision.Sound` says which is played, and why if it's another.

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
| `libraries` | Root path, media kind, `writable`, `dlna_visible`, which films get a copy (`prepare`), `public`, and whether it gets pictures from the internet (`online_pictures`) |
| `items` | One playable thing: kind, title, dates, duration |
| `files` | Path relative to the library, size, mtime, fingerprint, artwork beside it, probe result with its tracks (JSON), `missing_since` |
| `subtitles` | Files with subtitles beside a film: path, size, mtime, language and flags. A film's own tracks are in `files` |
| `visible_items` | View of the items that can be played now. Anything shown to users must use it |
| `shared_items`, `shared_containers` | Views of what devices may see: the same, but only in libraries with `dlna_visible` set. Read through `store.Shared` |
| `containers`, `container_items` | Folders, albums, artists, series, photo albums |
| `playlists`, `playlist_items` | User playlists, ordered. An item can be in one more than once |
| `shared_playlists` | View of the playlists that devices may see: those that are shared, with something in them that's shared too |
| `metadata_overrides` | User edits, kept apart so a rescan can't overwrite them. One row for each field of an item |
| `item_pictures`, `pictures` | Pictures that users chose |
| `online_questions` | What was asked on the internet about an album, series or film, once for all libraries: the names, what came of it, the picture's name, and when to ask again |
| `online_links` | Which items and containers a question is about |
| `item_online_pictures` | View of the online picture of each item |
| `changes` | Changes to files that have begun, so that a crash can be put right |
| `prepared` | Copies of films: which content each is for, whether it's waiting, ready, failed or deleted, where it is, what's in it, and when it was last played. Its row outlives that of the film until the copy has gone |
| `trash` | What's in the trash, and where it was. Its rows in `files` count as missing |
| `uploads` | Files that are being sent to us, and how much of them has arrived |
| `users`, `web_sessions` | Accounts, with the subtitles and the language of the sound that each user chose last, and logins |
| `watch_state` | Position and completion, per user and item, and how often and when apps played it |
| `app_passwords` | For music apps: name, encrypted password, and when which app last used it (D56) |
| `item_stars`, `container_stars` | What each user has given a star |
| `play_queues`, `play_queue_items` | What each user last played in an app, to go on with in another |
| `devices` | Renderers, and devices that have browsed: what they say about themselves, their address, and when they were last seen. And what was chosen for each: name, profile, whether it's blocked, the most to send to it, and whether to draw subtitles onto the picture |
| `server_state` | Device UUID, `SystemUpdateID`, URL signing key |
| `items_fts` | FTS5 search index |

Object IDs come from database keys, never paths. TVs cache IDs, so they must survive renames and rescans.

### 3.6 API outline

All under `/api/v1`, on the web listener.

| Area | Endpoints |
|---|---|
| Auth | `/setup`, `POST /login`, `POST /logout`, `GET /me`, `PUT /me/password`, `PUT /me/subtitles` and `PUT /me/sound` (languages for the next film), `/users` |
| Libraries | `/libraries`, `POST /libraries/{id}/scan`, `GET /folders` |
| Browse | `GET /libraries/{id}/items`, `GET /libraries/{id}/containers?kind=`, `GET /containers/{id}`, `GET /containers/{id}/children`, `GET /containers/{id}/artwork`, `GET /items/{id}`, `GET /items/{id}/artwork`, `GET /search` |
| Manage | `PATCH /items/{id}`, `GET /items/{id}/edits`, `PUT` and `DELETE /items/{id}/artwork`, `POST /items/{id}/move`, `DELETE /items/{id}` (to the trash), `POST /items/bulk`, `GET /libraries/{id}/folders`, `GET /trash`, `POST /trash/restore`, `POST /trash/delete` (for good) |
| Prepared copies | `GET /items/{id}/prepared/{copy}` plays one. For admins: `POST` (make one now) and `DELETE /items/{id}/prepared`, `GET` and `DELETE /prepared` (all of them), `GET /prepared/ready`, `/waiting` and `/failed` |
| Pictures from the internet | For admins only: `GET /online` (counts and problems), `PUT` and `DELETE /online/key`, `POST /libraries/{id}/online` (look again), and at `/items/{id}/online` and `/containers/{id}/online`: `GET`, `DELETE` (not this one) and `POST` (look again) |
| Uploads | `GET` and `POST /uploads`, `GET`, `PUT` (one part) and `DELETE /uploads/{id}`, `POST /uploads/{id}/finish` |
| Playlists | `/playlists`, `/playlists/{id}`, `GET /playlists/{id}/artwork`, `GET` and `POST /playlists/{id}/items`, `POST /playlists/{id}/remove`, `POST /playlists/{id}/move` |
| Play | `POST /items/{id}/playback` (browser sends capabilities, quality, sound track, subtitles and position, gets a decision and URL), `GET /items/{id}/stream`, `GET /items/{id}/subtitles/{track}` (lines as JSON, and whether there'll be more), `GET /streams/{id}/{name}` (HLS), `DELETE /players/{player}` (done with it), `PUT /items/{id}/playing` (so that nobody deletes it), `PUT /items/{id}/progress`. Lists of a library, container or playlist take `?shuffle=<number>` |
| Cast | `GET /renderers` (with `kind`, and `sound_only` for speakers), `PATCH /renderers/{id}` (quality, drawing subtitles), `GET /cast/sessions`, `POST /cast/sessions`, `GET /cast/sessions/{id}`, `POST /cast/sessions/{id}/commands` |
| Music apps | `GET` and `POST /me/apps` (the password is only in the answer to `POST`), `DELETE /me/apps/{id}`, `PUT /items/{id}/star`, `PUT /containers/{id}/star` |
| Live | `GET /events` (SSE: scans, renderers, cast state, changed items and playlists, stars, app passwords, prepared copies, pictures from the internet) |
| Devices | `GET /devices`, `PATCH` and `DELETE /devices/{id}`, `POST /devices/{id}/recording`, `POST /recording/stop`, `GET /recording/bundle`, `DELETE /recording`, `GET /profiles`, `POST /profiles/reload`. For admins only |
| Admin | `GET /transcodes`, `DELETE /transcodes/{id}`, `/settings`, `GET /healthz` |

What users play on devices is on the DLNA listener, at `/cast/<token>/`: the file (`media.<ending>`, `prepared.mp4` or `converted.<ending>`), or `index.m3u8` with its parts beside it; `subtitles.srt`, `.vtt` and others; and `art.jpg`. `GET`, `HEAD` and `OPTIONS` only.

Music apps use `/rest/` on the same listener, as OpenSubsonic has it. See M12 for what's there.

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
    M10 --> M13[M13 FCast]
    M6 --> M12[M12 OpenSubsonic]
    M8 --> M12
    M12 --> M11
    M13 --> M14[M14 Prepared copies]
    M6 --> M14
    M14 --> M11
    M8 --> M15[M15 Online pictures]
    M11 --> M15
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

- First-run setup needed a code from the server's log at first, unless the request came from the same machine. The owner had that taken out (D90).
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
- Chrome plays H.264 in MKV itself, so many MKV films needn't be converted for it.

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
- In CI's first run, one Firefox test stayed at the beginning of a converted recording, and passed when tried again. No recording of it was kept. A damaged piece of film caused the same symptom, and that's fixed, but it isn't known to be the same fault.
- **Not tested:** any TV or speaker, Wi-Fi, a computer with several networks, and real Safari or a real phone as the remote control. Do these before relying on it, and fill in section 6.

Known limits:

- Photos can't be cast yet.
- Sessions end when the server stops. The position is saved.
- After a session ends, its address keeps working until the token expires.

### M6: Remuxing and transcoding (built)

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
- ffmpeg writes to a pipe, and the server divides that into files in `<data_dir>/transcode`. Once it's 90 s ahead, or 64 MB for a device, the server stops reading and ffmpeg waits. If the server is killed, ffmpeg's next write fails and it ends too. Files left by a crash are deleted at the start.
- ffmpeg gets the open file, not its path, so a link can't lead it out of the library. It's also told which format the file was when it was scanned.
- `transcode.max_jobs` (3), `transcode.cache_mb` (4 GB) and `transcode.encoder` (`auto`) set the limits. Requests for the same thing share a job. A browser page or a cast has one job at a time and a device that browses has two, and those devices always leave one place free for people who log in.
- A job ends when its player closes, or after 3 minutes without requests (20 s for a device that browses). Something that has been paused for a minute gives up its place if someone else needs it, and starts again when it's wanted.
- Each encoder has to convert a few frames, in the background, when the server starts. If one fails later on, software carries on from the same place, and the hardware is tested again.
- A converted cast keeps its settings in the session. The token in its address still holds only an item and an expiry.
- The player's clock is `offset` plus the time in the media element. The UI and saved progress only see times in the film.
- If a browser or TV can't play the original after all, it's tried once more, converted.
- **Known fault in CI's WebKit:** now and then a converted film doesn't start in Playwright's WebKit, and plays on the second try. Traces of such tests show the whole page standing still from the moment the first two or three pieces have been handed to the media element: no script runs, no timer fires and no test gets an answer, though the spinner, which WebKit draws elsewhere, keeps turning. The player has nothing running that could do that, so the fault seems to be in WebKit's media code. It hasn't been seen in other browsers and couldn't be tried in real Safari. `expectPlaying` in the browser tests says "the page has stopped answering" if that's what happened, and otherwise what the media element was doing.

**Exit check:** every generated sample plays in a browser and on the test TV, with the decision reasons matching what happened. *Passed on 2026-12-22 in Chromium, and in CI in Playwright's Firefox and WebKit too, as an automated test, but there's no test TV.*

- All 14 video samples that can be read play in each of them. The test compares the reasons shown with what the server decided, and with what no browser plays. Other tests check the picture against the time shown after seeking, moving to a pretend TV and back, resuming, changing quality, and an admin stopping it.
- ffprobe checks what comes out: codecs, length, sound and picture within 80 ms of each other after seeking, brightness after tone mapping, and which way up it is.
- Time from a click to a moving picture, on the development machine, in films made for this. Each has five starts:

| Film | Made into | NVENC | Software |
|---|---|---|---|
| 20 min, 1080p H.264 with DTS, 9.4 Mbit/s | Same picture, AAC | 0.6–1.3 s | 0.6–1.3 s |
| The same | 720p | 0.7–1.0 s | 0.5–0.9 s |
| 1 min, 4K HDR10 HEVC with E-AC-3 | 1080p, tone mapped | 2.0–2.8 s | 2.5–3.4 s |

- While it had nothing else to do, the 4K film was converted 3.9 times as fast as it plays with NVENC, and 2.6 times in software.
- curl, ffprobe and GStreamer fetched and decoded converted films from the DLNA listener, on the same machine.
- NVENC works here. VAAPI fails its test on both graphics cards: Fedora's Mesa can't encode H.264, and NVIDIA has no VAAPI driver. **VAAPI encoding has therefore never run, and nor has QSV**, as there's no Intel GPU.
- **Not tested:** any TV or speaker, VLC, Kodi, real Safari and its own HLS player, a real phone, Dolby Vision, and slower machines than this one.

Known limits:

- A device that browses gets the converted version first when the `default` profile wouldn't play the original. Kodi and VLC would play the original, but may take the first. There's no profile for them, as neither has been captured.
- Pictures are decoded in software, even if hardware encodes them.
- MP3 sound in a film is converted again for browsers, as hls.js doesn't recognise it in this kind of file.
- Tone mapping leaves films a little darker than their normal versions. Dolby Vision without an HDR10 layer (profile 5) comes out in the wrong colours.
- If hardware fails part-way through MKV or MP4 for a TV, the film stops there, as two results can't be joined. MPEG-TS, which is offered first, and HLS carry on.

### M7: Subtitles (built)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M7.1 | Find sidecar and embedded tracks, detect language and flags | M1.2 | Common naming patterns work, including forced and hearing-impaired |
| M7.2 | Character set detection, conversion to WebVTT and SRT | M7.1 | Non-UTF-8 samples display correctly |
| M7.3 | Track selection in the browser player | M7.2, M6.3 | Switching doesn't restart playback, except for burn-in |
| M7.4 | DLNA delivery: extra `res`, Samsung and LG extensions | M7.2, M4.5 | Text subtitles show on supported TVs |
| M7.5 | Burn-in for PGS, VobSub and complex ASS | M6.2 | Used only when the device can't show the track |

Notes:

- Files are found beside a film and in a folder called `Subs`, `Sub`, `Subtitles` or `Subtitle`, directly or in a folder there with the film's name. A change to one is noticed by a scan or the watcher, without probing the film again.
- SRT, WebVTT, ASS, SSA and MicroDVD files are read, of up to 16 MB. The character set comes from a byte order mark, then from whether it's valid UTF-8, then from a score for each likely set, with the language as a hint.
- Text goes to the browser as a list of lines in JSON, not as a file. The page makes `VTTCue`s of them, moved by `offset`, in one text track. So they can be shown while the rest is still being read from the film, and switching never touches the film.
- To get at a track inside a film, ffmpeg has to read all of it. That happens once, when someone first wants one, for all its text tracks, one film at a time. The result is kept in `<data_dir>/subtitles`, limited by `subtitles.cache_mb` (128 MB). A cast waits up to 3 s for them before it starts, and the TV's own request waits for the rest.
- A converted cast that starts part-way through gets subtitles moved to match, at a new address.
- For drawing, ffmpeg gets text as a file that we wrote, through a descriptor, so that no name is in the filter. It uses only fonts that are installed. Pictures are laid over the film by `overlay`. The server tries drawing text at the start, and logs a warning if ffmpeg lacks libass or there's no font. Then text is only sent beside a film.
- Forced tracks in the language of the sound are shown to everyone who hasn't chosen others, if they're text. Forced pictures aren't, as the whole film would have to be converted for a few lines.
- Browsing devices get `/subtitles/i{item}/{track}.srt` for shared libraries, and casts `/cast/<token>/subtitles.srt`. Device profiles say which devices get which extensions.

**Exit check:** text and image subtitles both work in a browser and on a TV. *Passed for a browser on 2026-12-22, as automated tests in Chromium, on a desktop and a phone-sized screen, and in CI in Playwright's Firefox and WebKit too. There's no test TV, so that part is only tested with a pretend one.*

- In the browser: text from files beside a film, one of them in Windows-1252, and from inside an MKV. The line shown is checked against the time, after seeking and in a converted film that starts part-way. Switching asks the server for nothing but the lines. Drawn text and PGS are checked by the brightness of the picture where they should be.
- ffmpeg's results are checked by pixels for SRT, ASS, PGS, VobSub and DVB, with and without an offset: there when they should be, and gone when they shouldn't.
- The pretend TV fetches the subtitles sent with a film, gets another track, and gets a film with them drawn on. Golden files hold each form of DIDL-Lite.
- The samples have PGS that we write ourselves, as ffmpeg can't, and VobSub and DVB from ffmpeg.
- **Not tested:** any TV or console, so whether one shows text subtitles, and in which of the three forms, is unknown. Nor have VLC, Kodi, real Safari with its own HLS player, a real phone, films longer than two minutes, or files of subtitles from the wild been tried.

Known limits:

- Taking tracks out of a big film on a slow disk takes minutes. In the browser, lines appear as they're found, so after moving far ahead there's a wait. A TV may give up on its first request; choosing the track again later works.
- ASS shown as text keeps only bold, italic, underline and top or bottom. Fonts inside a film are never used, so drawn ASS may look different too.
- VobSub (`.idx` and `.sub`) and PGS (`.sup`) files beside a film aren't supported.
- A device that browses hears only of text files beside a film. It gets the original, with the tracks inside it, but a converted film has none.
- Drawing takes as much work as converting the picture, even if everything else could stay as it is.

### M8: Media management (built)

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
- Nothing is ever overwritten. Files are renamed with `renameat2` and `RENAME_NOREPLACE`, or, where that's missing, linked to the new name and then unlinked from the old. This holds on drives that ignore case too.
- Before a file is touched, what's about to happen is written to `changes`. Then the files are renamed, the film or song last, the folders are flushed to disk, and the result is saved in the same transaction that takes the entry out of `changes`. After a crash, `settle` looks at where the film or song is: if it has moved, the rest follows, and if not, everything goes back. It runs before every scan and every change to that library.
- A scan and a change to a library never run at the same time. The watcher may ask for a scan after a change of our own, which then finds nothing new, as the rows were updated in place.
- What happens to files:

| Action | Files | Database |
|---|---|---|
| Edit, or choose a picture | Untouched, also in read-only libraries | `metadata_overrides`, `item_pictures`. Undone field by field |
| Rename or move | Renamed within the library, with the files that belong to it. The ending can't be changed | Same rows, new paths, so all IDs stay |
| Delete | Renamed into `.omgmedia/trash` | Marked missing. Edits, watch state and places in playlists stay |
| Restore | Renamed back, unless something else is there now | No longer missing |
| Delete for good | Only the files that the trash has on record are removed, one by one, never a whole folder | The item goes, with all that belongs to it |
| Upload | Written to `.omgmedia/uploads`, checked, then renamed into place | A new item, or an old one if exactly one missing file is the same |

- An upload is limited by `library.max_upload_gb` (100) and has to leave 256 MiB free. There can be 200 unfinished ones, and those that nobody touched for a week are cleared away. Each read has a time limit, but the whole upload has none.
- After a reload the browser can't open a file by itself, so the page asks for it again, and checks its name, size and date.
- A playlist has the DLNA ID `p7`, in the folder `p`, which is only listed if there are any. Items keep their own IDs in it.
- What's shuffled is a list path with a number in it, such as `/libraries/1/items?shuffle=5`. The order belongs to the number, so a queue stays an index in a path, here and on a TV.
- Playlists and anything shuffled carry on from one item to the next, films too. If the item that's playing is taken out of the list, whatever has taken its place comes next.
- Bulk actions take 100 items a request. The web UI sends 20 at a time, to show progress and to be able to stop.
- Devices read a list and its total in one transaction. The exit check found that they could disagree if something was changed in between.

**Exit check:** upload, edit, rename, delete and restore a file while a TV is browsing the library. *Passed on 2026-12-22 with a scripted DLNA client in place of the TV, as an automated test in Chromium, on a desktop and a phone-sized screen.*

- The client browses the whole directory over and over, and fetches part of every other film. After each step it has to get through it again, with totals that match. The film keeps its DLNA ID and address throughout, and after a full scan.
- It comes back from the trash with its new title, its name on disk, its subtitles and its watched mark, and with the same content.
- Go tests stop each kind of change at every step, as a crash would, and then scan. They also cover links that lead out of the library, collisions, drives that ignore case, bare mount points, read-only libraries, two admins at once, and uploads that are cut off or sent twice.
- Other browser tests cover an upload that goes on after losing the connection, a restart and a reload; several songs at once, with one that fails; files in use; and a playlist that's put in order by keyboard, mouse and touch, and played here and on a pretend TV.
- Playwright's Firefox and WebKit pass the same browser tests in CI. The Go test for drives that ignore case is skipped there, as GitHub's machines don't allow the mount that it needs. It passes on the development machine.
- **Not tested:** any TV, a real power cut, network drives (SMB and NFS), exFAT and NTFS, files of many gigabytes, real phones, and choosing files on one.

Known limits:

- A film with a different kind of thing next to it in a playlist, such as a song, carries on with the next of its own kind.
- On a drive that can't rename without overwriting, a crash can leave one file with two names. Both stay, and show up as two items.
- Files that couldn't be read have no item, so they can't be moved or deleted here. Nor can folders, and those that a move leaves empty stay.
- Moving to another library, and making the server forget missing files, aren't offered.
- Removing a library leaves its trash on the drive, in `.omgmedia`, where nothing lists it any more.
- A film that's paused in a browser doesn't count as in use.
- All admins see each other's uploads.

### M9: Device profiles (built, except for profiles of real devices)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M9.1 | Profile format and matching by headers and description | M4.7, M5.3 | Profiles are data files; users can override without rebuilding |
| M9.2 | Built-in profiles for the D3 devices. **Waiting for devices** | M9.1, M7.4 | Each has a captured trace and a regression test |
| M9.3 | Devices page: assign profile, rename, block | M9.1 | Changes apply to the next request |
| M9.4 | Diagnostic recording for one device | M9.3 | Produces a bundle with tokens and private paths removed |
| M9.5 | Choose the sound track, here and on a TV | M6.2, M7.3 | Every track can be played, the picture is copied where possible, the position stays, and each user's language is remembered |

Notes:

- [device-profiles.md](device-profiles.md) explains the format to users, and how to add a device. Profiles now hold everything that was fixed in the code: what an unknown TV plays, which version comes first, the sound that a renderer is trusted with, ways to mention subtitles, the dot that LG needs, and other names for MIME types.
- A user's own profile comes before ours, and then the longest match counts. A file that's broken is left out, with its faults on the Devices page and in the log.
- For a renderer, what it says about itself in `GetProtocolInfo` stands, except for what its profile is explicit about.
- A device often fetches a film with other software than it browses with. What we know about its address counts for fetching, and for requests without a `User-Agent`. Someone who asks for a list under another `User-Agent` is judged by that alone, as several programs can share a computer.
- The addresses of converted films hold the container. One that was given out before a profile changed still works.
- Up to 200 devices are kept. New ones take the place of the one that was seen longest ago, apart from renderers that are there now and devices for which something was chosen. What has changed is saved once a minute at most. Reading the description alone doesn't count as a visit, as everything on a network does that.
- Blocking ends what's being sent, subscriptions and casts at once, and answers 403 to everything else, the description included. Announcements still go to the whole network.
- A recording has at most 500 requests, 4 MB and 15 minutes. It holds what the device asks of us and what we ask of it, but never films, songs or pictures. Announcements by multicast aren't in it.
- The same private thing gets the same replacement all through a recording, so that it can be replayed. What stays: maker, model, `User-Agent`, how folders are arranged, and sizes and lengths. What a device puts in a place where nothing private belongs, such as an owner's name in a model number, may stay as well, so people are told to look first.
- A sound track is sent alone. If someone wants another than the first or default one, the film is remuxed, or only its sound converted. Where no choice was made, the language that the user chose last is used. Titles of MP4 tracks are read from `handler_name`, so libraries are probed once more after this update.

Built-in profiles, of which only the first has been tried with the software itself:

| Profile | Evidence |
|---|---|
| `ffmpeg` | Our own capture |
| `samsung`, `samsung-older`, `samsung-disc-player` | MiniDLNA and Gerbera |
| `samsung-pc` | Gerbera |
| `lg`, `lg-1.6`, `sony-disc-player`, `playstation-3`, `xbox-360` | MiniDLNA |
| `default` | General knowledge; ffmpeg, GStreamer, GUPnP's tools and Rygel worked with it |

**Exit check:** complete the compatibility table in section 6 for every D3 device. *Not passed: there are no D3 devices.* For each device that turns up:

1. Browse and play on it, and cast to it, while recording it from the Devices page. Look through the recording.
2. Write a profile from what it shows, put it in the data directory, and try again until it works.
3. Move the profile to `internal/device/profiles`, with `tested = true` and the evidence, and the recording to `internal/mediaserver/testdata/devices/<id>/`, where `TestRecordedDevices` replays it.
4. Fill in its row in section 6 with what was seen.

- Tested without devices: matching, overriding and broken files; that the golden files for unknown devices are the same as before; blocking on every route, of a film that's being sent, of subscriptions and of casts; a real recording of ffmpeg that's replayed; redaction, with a fuzz test; and sound tracks in Chromium and on a pretend TV.
- **Not tested:** any TV or console. So nobody knows whether a built-in profile is right for the device that it names.

Known limits:

- TVs that are renderers get a profile by themselves only if they also browse, or if a user's profile matches their description.
- A computer with several players is one device, if they only browse. A device with IPv4 and IPv6 addresses can be two.
- Blocking doesn't keep a device from learning the server's name, and a new address is a new device if it only browses.
- Devices that browse can't choose a sound track. They get the original with all of them, or a converted one with the first or default.
- Choosing sound in the browser starts the film again at the same place, which takes about as long as seeking.

### M10: Chromecast and AirPlay (built, but never tried on a real Chromecast)

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M10.1 | Pick a Go Cast library or write a minimal client | M5.2 | Choice recorded in section 2 with reasons. *Done: D47* |
| M10.2 | Chromecast renderer, including HLS and subtitles. **Waiting for a device** | M10.1, M6.3, M7.2 | Passes the shared renderer tests (*it does*) and works on a real device (*not known*) |
| M10.3 | AirPlay feasibility spike | M5.2 | Written go or no-go; no production code. *Done: [no-go](airplay.md)* |

Notes:

- The libraries that were looked at, on 2026-12-22:

  | Library | Licence | State | Why not |
  |---|---|---|---|
  | [vishen/go-chromecast](https://github.com/vishen/go-chromecast) | Apache-2.0 | Changed in October 2026, last released in April 2025 | It's a program first. It brings Google's cloud libraries for speech, reads a message of whatever length the device names (up to 4 GB), stops with a nil pointer at a binary one, and has no time limits or address checks |
  | [barnybug/go-cast](https://github.com/barnybug/go-cast) | MIT | Changed in July 2026, last released in 2018 | The same faults in reading |
  | ninjasphere/go-castv2, AndreasAbdi/gochromecast | — | Untouched since 2016 and 2018 | Not maintained |

  What we need of the protocol is a length, one message with five fields, and JSON. That's less code than wrapping one of these safely.
- Everything a device says is limited: 64 KiB for a message, 200 messages a second, 15 s of silence, and time limits for connecting, starting the player (20 s, as it may come from Google), loading (30 s) and other commands (10 s). Only LAN addresses are contacted, and only the one that an announcement came from. The addresses inside it are ignored.
- The relaxed TLS setting is in one function, `castv2.Dial`, and nothing else can use it.
- Google's Default Media Receiver plays the film. It's a web page that the device loads from Google, so **a Chromecast needs the internet to start**, though the film never leaves the network. The device tells Google what it likes. We don't.
- `mdns` only asks. It asks from a port of its own, so it never takes answers that are meant for Avahi or systemd-resolved, and also listens on the shared port to hear devices that arrive or leave. If it can't share the port, which it can't outside Linux, it does without and hears of changes at the next question, every 2 minutes.
- The state comes from the device's messages, with a question every second while something loads, and every 5 s after that. A lost connection is tried again for 20 s before the cast counts as lost.
- "Another app" means another receiver app, another media session in the same app, or something loaded by someone else. A cast ends then, and we never stop what someone else started.
- Films are sent as they are where the model can play them, and else as HLS with fMP4 segments. Songs too: a Chromecast has no way to play an MP3 stream without a length. Subtitles go beside either, as WebVTT that's shifted to match.
- A Chromecast is told to begin at 0 of a converted film, which is where the conversion starts. Without that, a player may take a growing playlist for a live channel and begin near its end.
- Everything with a valid token at `/cast/<token>/` is sent with `Access-Control-Allow-Origin: *`, `Access-Control-Expose-Headers: Accept-Ranges, Content-Length, Content-Range` and `Cross-Origin-Resource-Policy: cross-origin`. `OPTIONS` adds `Access-Control-Allow-Methods: GET, HEAD`, `Access-Control-Allow-Headers: Accept-Encoding, Content-Type, Range` and `Access-Control-Max-Age: 600`. Every other answer of the DLNA listener has `Cross-Origin-Resource-Policy: same-origin` and nothing else of the kind. A blocked device gets 403 before any of this.
- In the web interface, Chromecasts are in the same list as other devices. Speakers can't be chosen for films. A TV that has both DLNA and Google Cast is listed twice, and the second says Chromecast.

Profiles, all from [Google's list](https://developers.google.com/cast/docs/media) and none tried: `chromecast` (the first two, and whatever only calls itself that), `chromecast-ultra`, `chromecast-google-tv` (has to be chosen by hand), `google-tv-streamer`, `nest-hub` and `nest-hub-max`.

- Tested without a device: the shared renderer tests, against a pretend Chromecast that's perfect, slow, says little, answers differently or is taken over; one that refuses, gives up, hangs up, moves or vanishes; whole sessions with converted films, subtitles and albums; and fuzzing of announcements, messages and states. In Chromium, a film moves from the browser to it and back, also when converted and with subtitles, and a page from another site plays the file and the HLS as Google's would, and is refused everything else.
- Checked against other software: our messages are byte for byte what pychromecast 14.1.1 writes, and pychromecast finds and controls the pretend Chromecast. That only shows that the two agree with it, not with Google.
- A trace showed that a server on `127.0.0.1`, or with DLNA off, sends nothing to the network.
- **Not tested:** any Chromecast, TV or speaker with Google Cast. The pretend one was built from Google's documents and from open-source senders, so it shares whatever we've misunderstood. Most in doubt: whether the player takes our growing playlists as we expect, and whether its page may fetch from a plain HTTP address on the LAN, which browsers restrict more every year. Google's documents say nothing against it.

**To try a real one:** put a film that browsers play (MP4 with H.264 and AAC), one that they don't (such as an MKV with DTS sound), subtitles and an album in a test library. Start the server on the same network, and wait a few seconds.

1. Is the Chromecast in the list of "Play on…", with the right name? The log says "found a device to play on" for each. If it's missing, start with `-log-level debug`, and check that the firewall lets in answers from UDP port 5353, which come to a port that changes.
2. Play the first film, from the middle. Is there a picture, the right place and a title? Pause, move and change the volume from here, and from a phone or remote control.
3. Do the same with the second film. Does it begin where it should, and not later? Does it play on for longer than 10 minutes? Does moving far ahead work?
4. Turn on subtitles in both. Are they in time?
5. Play the album, close the browser, and see that the next song starts.
6. Start another app on it, and see that the cast ends here and the app stays. Then unplug it during a film.
7. Write what you saw in section 6, and correct its profile. If a film is refused, the log says why the device said so.

Known limits:

- Chromecasts on another network segment (VLAN) aren't found, even with an mDNS repeater, as the answer then comes from the repeater's address.
- IPv4 only, like the rest of discovery.
- Recordings from the Devices page have what a Chromecast fetches, but not what it's told.
- Dolby sound is always converted to AAC. Whether it could be passed on depends on the TV behind the Chromecast, which nothing tells us.
- Styled subtitles lose their styles unless they're drawn onto the picture, and photos can't be cast, as on TVs.

### M12: OpenSubsonic

Lets existing music apps for phones and computers use the library. Asked for by the owner on 2026-12-22. Built before M11, so that its security review and soak test cover it.

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M12.1 | App passwords: generated, named, shown once, revocable | M2.1 | A revoked one fails at once; one never gives access to the web UI or its API |
| M12.2 | `/rest/` on the web listener: XML and JSON envelopes, all login methods, error codes, `formPost` | M12.1 | Golden responses for both formats; every login method and its errors tested |
| M12.3 | Browsing, search and cover art | M12.2, M2.3 | Every ID stays the same through renames and rescans; lists agree with the web UI |
| M12.4 | `stream` and `download`, converting when asked | M12.2, M6.1 | Seeking works in originals and in converted songs (`transcodeOffset`) |
| M12.5 | Playlists, stars, play queue and `scrobble` | M12.3, M8.5 | A change in an app shows in the web UI without a refresh, and the other way round |
| M12.6 | Page for connecting an app | M12.1 | Someone new can connect one using only what the page says |

Notes:

- An app's login can be `t = md5(password + salt)`, so the server has to know the password itself. Users' real passwords are only kept as Argon2id hashes, and that must stay so. Hence app passwords: random, only for `/rest/`, and usable as an API key as well.
- Login details are in the URL. They mustn't reach a log.
- JSON answers are in `subsonic-response`, with `type`, `serverVersion` and `openSubsonic`. The default format is XML. We say version 1.16.1.
- `getOpenSubsonicExtensions` must work without a login. Only list extensions that are built.
- `stream` doesn't count as playing a song. `scrobble` does.
- Sources: the [OpenSubsonic documentation](https://opensubsonic.github.io/docs/) and the [original API](https://www.subsonic.org/pages/api.jsp), read on 2026-12-22. The licence of the documentation isn't stated on those pages, so take facts from it, not text.

**Exit check:** connect an app we didn't write, browse, search, play, seek, make a playlist, and see it in the web UI. *(Built 2026-12-22. All of it works with requests written from the documentation, but **no real app has been tried**, so this check is still open.)*

What's there:

- `ping`, `getLicense`, `getUser`, `tokenInfo`, `getOpenSubsonicExtensions`, `getScanStatus`
- `getMusicFolders`, `getIndexes`, `getMusicDirectory`, `getArtists`, `getArtist`, `getAlbum`, `getSong`, `getGenres`, `getAlbumList`, `getAlbumList2`, `getRandomSongs`, `getSongsByGenre`, `search2`, `search3`
- `stream`, `download`, `getCoverArt`
- The five for playlists, `star`, `unstar`, `getStarred`, `getStarred2`, `scrobble`, `getNowPlaying`, and saving and getting the play queue, also by index
- The extensions `apiKeyAuthentication`, `formPost`, `indexBasedQueue`, and `transcodeOffset` if converting is on

An empty answer, as some apps show an error without one: information about artists and albums, similar and top songs, lyrics, videos, bookmarks, podcasts, radio stations and shares.

- IDs are database keys with a letter in front. `ids.go` in `internal/subsonic` lists them. `getArtists` and `getAlbum` go by tags, and `getIndexes` and `getMusicDirectory` by real folders.
- `path` is made up from the artist, album and title. Apps name their copies after it, and it doesn't give away where files are.
- With no format and no limit, a song is sent as it is. An answer to a wrong login has status 200 and an error code, as the API has it. If too much is being converted, it's 503, so that a player doesn't take it for music.
- Removing an app password, or its user, ends what's being sent at once.

- **Tested by ourselves only:** golden answers in XML and JSON; every way to log in, wrong ones and too many; that logins never reach the log, an error or another request; other websites and other names for the server; films, private playlists and other users staying out of sight; IDs after a rename and a rescan; ranges, converted songs from the middle, and a stream that ends when its password is removed; that `/rest/` isn't on the DLNA listener; and fuzzing of IDs and whole requests. In a browser, on a desktop and a phone's size: connecting, playlists and stars in both directions without a refresh, and removing. By hand with `curl` against the finished program: the same journey, with FLAC files. An upgrade of a database made by M10 keeps its playlists and progress.
- With 50,000 generated songs, every list took 0.11 s or less.
- **Not tested:** any real music app, HTTPS, and a proxy in front.

**To try a real one:** make an app password under Settings → Music apps, and follow that page. Browse by artist, album and folder; search; play a FLAC file and move about in it; do the same with a limit such as 128 kbit/s; make a playlist and give a star, and watch the web interface; save something for offline; and remove the password while it plays. If something fails, `-log-level debug` shows what the app asked for, without its login.

Known limits:

- No ratings, comments, lyrics, bookmarks, shares, podcasts, zip files of albums, videos, or starting a scan. Lists sorted by rating are empty.
- Songs are only converted to MP3 and AAC, and `estimateContentLength` is ignored.
- Only apps count plays. The web player and casts don't.
- Everyone behind one address shares the allowance for wrong logins, so an app with an old password can briefly keep out others there. A proxy makes that everyone.
- A proxy in front may write app passwords to a log of its own, as they're in the address. We can't prevent that.

### M13: FCast

An open alternative to Google Cast, behind the same `Renderer` interface. Asked for by the owner on 2026-12-22. Also built before M11.

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M13.1 | Choose which protocol versions to speak | M10.2 | Choice recorded in section 2 with reasons. *Done: D67* |
| M13.2 | Discovery through mDNS (`_fcast._tcp`), sharing M10's | M10.2 | Receivers appear and disappear in the UI without a refresh. *Done* |
| M13.3 | FCast renderer, with converted films and subtitles | M13.1, M13.2 | Passes the shared renderer tests against a fake receiver. *Done* |
| M13.4 | Try it with the official receiver. **Waiting for the owner's permission to download it** | M13.3 | Play, pause, seek, volume, subtitles and end of film work (*not known*) |

Notes:

- A packet is a length of 32 bits, one byte for its kind, and a body. Up to version 3 that's JSON, and nothing is encrypted. In version 4 both sides say their version in the open, and then the same connection goes on with TLS 1.3 and FlatBuffers.
- Receivers don't ask who is sending, so anyone on the network can control one. That's the protocol's design, and the same as DLNA. Others who are connected are also told the address of what's playing. That's good for one file and a limited time.
- Everything a receiver says is limited: 32,000 bytes for a packet (512 KiB in version 4), 200 packets a second, 15 s of silence, and time limits for connecting (8 s) and for commands (10 s). Only LAN addresses are contacted, and only the one that an announcement came from. The relaxed TLS setting is in one function, `fcast.Dial`, which compares the key instead, and nothing else can use it.
- The answer to a `Ping` comes after the receiver has read all that was sent before. So each command is followed by one, and what's heard before the answer is about how things were.
- The code that lists devices, and keeps impostors out, is now `internal/renderer/nearby`, and serves Chromecasts too.
- Older receivers tell nobody when they're stopped, and only say how far they are while something moves. After 3 s without news from one that should be playing, we connect again, as it says what it has when it's greeted.
- "Another app" means that the receiver has another address than the one we gave it. We never stop what someone else started.
- The protocol has no mute, so it's volume 0, and we remember what it was. The volume goes along with each film, as some receivers go to their loudest without it.
- A converted film is told to start at 1 ms, not 0, which some receivers take for "nowhere in particular" and begin a growing playlist near its end.
- Receivers of version 4 say what they can play, as one list of containers and one of codecs. Which go together is our own knowledge. Older ones get what browsers and Android's player have in common.
- Receivers built on a browser (the older one for computers, webOS and Tizen) need the CORS headers that Chromecasts do, and the others don't mind them.
- The project's code is MIT-licensed, and we took only facts from it. Its trademark policy allows the name to describe what something works with, so that's all we use it for, with its notice in the README and without the logo.
- Tested without a receiver: the shared renderer tests, against a pretend one in versions 3 and 4 that's perfect, slow, or says that it's paused at the end; one that refuses, turns down subtitles, has another key or an older version, hangs up, moves or vanishes; version 2 apart from being taken over, which it can't tell; whole sessions with converted films, subtitles and albums; and fuzzing of packets, FlatBuffers and news. In browsers, a film moves to it and back, a converted one takes its subtitles along, an album plays on with every browser closed, another app takes over, and it's renamed and blocked. By hand, with the real server on `127.0.0.1` and receivers of versions 2, 3 and 4: finding, playing, pausing, moving, volume, mute, subtitles, a converted film, a playlist to its end without any browser, being taken over, vanishing and blocking.
- **Not tried with a real receiver.** The pretend one was built from the documentation and source of the real ones, so it shares whatever we've misunderstood. The messages of version 4 were checked by hand against the field numbers in the receiver's own code, but never read by another program. Most in doubt: whether receivers play our growing playlists from the start and to the end, whether they take subtitles for these, and what a receiver on a Mac or Windows announces.
- Sources: the [FCast documentation](https://docs.fcast.org/) and [repository](https://github.com/futo-org/fcast), read on 2026-12-22 at the tags `desktop-receiver-3.0.4`, `electron-v2.2.4`, `android-v2.1.5`, `android-v42`, `webOS-v2.0.1` and `tizen-v1.0.0`.

**To try a real one:** the owner has to agree to the download first. Use a test library as for the Chromecast in M10, on the same network.

1. Get the receiver for your computer from [fcast.org](https://fcast.org), and check the file against the checksum there if it has one. Start it, and let TCP 46899 and UDP 5353 in through the firewall of the computer that it's on.
2. Start the server with `-log-level debug`. Is the receiver in the list of "Play on…", with the computer's name? The log says "found a device to play on", or "can't reach a device" and why. An error about TLS or its key means that our reading of version 4 is wrong.
3. Play an MP4 with H.264 and AAC, from the middle. Is there a picture, the right place and a title? Pause, move, mute, and change the volume, from here and on the receiver.
4. Do the same with a film that has to be converted. Does it begin where it should, and not later? Does it play on for longer than 10 minutes?
5. Turn on subtitles in both. Do they appear, and in time? If the receiver turns them down, the log says so, and "Draw them onto the picture" should help.
6. Play an album, close the browser, and see that the next song starts, and that the cast ends after the last.
7. Play something on it from another FCast sender, and see that the cast ends here and the other goes on. Then start again, and close the receiver during a film. Does the cast end within half a minute, and does the receiver come back when it's started again?
8. Do it all again with an app that speaks version 3, such as the one for Android TV.
9. Write what you saw in section 6, and correct `internal/renderer/fcast/capabilities.go`, or add a profile.

Known limits:

- A receiver of version 4 doesn't say so when a sender with an older version takes it over, and one of version 2 never does. The cast then goes on here until that ends.
- A blocked receiver that gets both another name and another address is no longer recognised, so it has to be blocked again.
- Receivers on another network segment (VLAN) aren't found, and it's IPv4 only, as for Chromecasts.
- Recordings from the Devices page have what a receiver fetches, but not what it's told.
- Photos can't be cast, though receivers could show them.
- As for all devices, blocking one blocks its address, so two receivers on one computer are blocked together.

**Exit check:** as for M5, with the official FCast receiver in place of the TV. *Passed with the pretend receiver only, on 2026-12-22. Open until step 8 above is done.*

### M14: Prepared copies (built)

Converts films that many devices can't play before anyone wants to watch them, instead of while they play. Asked for by the owner on 2026-12-22. Built after M13 and before M11.

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M14.1 | Decide which films need a copy, and what it should be, in `internal/playback` | M6.1 | Tested against every sample. Films that common devices play get none, and pictures that are fine are copied |
| M14.2 | Keep copies: records, files, a size limit, and room left on the drive | M14.1 | Copies survive a restart and a rename; a crash at any point leaves nothing half-made in use; the limit holds |
| M14.3 | Make them in the background, one at a time | M14.2 | Stops for anyone who's playing something converted, and carries on by itself afterwards and after a restart |
| M14.4 | Send copies to browsers, TVs, Chromecasts and FCast receivers | M14.3, M13.3 | Each gets the original if it can play it, then a copy, then a conversion, with reasons that match; moving about in a copy uses byte ranges |
| M14.5 | Settings and progress in the web UI | M14.3 | An admin can choose for each library, see what's being made and how much room it takes, make one now, and delete them |

Notes:

- Each library has a setting: off; films that had to be converted when someone played them (the default); or every film that common devices can't play. The last is also what prepares uploads and new files without waiting for someone to play them.
- Copies are in `prepared/` in the data directory, with a setting for another place, as they're big: about 4 to 7 GB for two hours in 1080p. When the limit is reached, the copy that was played longest ago goes first. Never fill the drive that the database is on.
- A copy belongs to a file's content, not its name. If the content changes, it goes. If the file is missing, it stays, as a drive may only be unmounted. It isn't in backups, because it can be made again.
- A copy is written under another name, checked with ffprobe, and only then used. Someone who's watching keeps what they started with.
- `playback.Decide` still makes every choice. It's told which copy there is, and does no I/O. A copy has one sound track and no subtitles drawn on it, so another track, subtitles that have to be drawn, or a lower quality still mean converting while playing.
- For a device that plays Dolby Digital 5.1 but not the film, a copy in stereo is worse than what live converting gives (D25). So such devices are left to live converting (D73).
- There's time, so copies use slower and better settings than when someone is waiting (D74).
- Only `internal/transcode` runs ffmpeg for this too, at a low priority and within its limits. Copies count as uses of a file, so `Manager.Using` has to know.
- Songs are left out: converting one while it plays takes hardly any work.

What was found, and how it's built:

- Copies are made in two steps, as an MP4 with its index at the front can't be written to a pipe: first into a `.part` file, and then copied into a `.new` one with the index. So one needs up to twice its size for a while. It's then checked with ffprobe, synced, renamed and put on record, in that order. Whatever a crash leaves behind has one of our names and isn't on record, and goes when the server starts.
- It stands still while something is converted for a person, simply because nobody reads what ffmpeg writes. A conversion that's waiting for its viewer, or has ended, doesn't hold it up.
- FFmpeg runs at the lowest priority. On Linux that has to be set before it starts, as each thread has its own.
- A running copy is stopped if its film is moved to the trash, deleted, or changed. The film can be renamed meanwhile, except on Windows, where the copy starts again.
- `/converted/` still converts even if there's a copy, for TVs that remember the address.
- The settings are `prepared.dir`, `prepared.max_gb` (100, or 0 for none) and `prepared.leave_gb` (10). A server with another `prepared.dir` than before deletes the copies in the old place and makes new ones. `transcode.max_jobs = 0` stops new ones too, but those that are there still play.

Figures for D74, for 6 s of generated pictures in 1080p at 24 frames a second, on 16 threads:

| Picture | Setting | kbit/s | Frames a second | SSIM | VMAF |
|---|---|---|---|---|---|
| Zoom | `veryfast` 21 (live) | 9853 | 149 | 0.9744 | 85.3 |
| | **`medium` 20** | 9809 | 94 | 0.9744 | 86.2 |
| | `medium` 22 | 9381 | 100 | 0.9736 | 85.3 |
| | `slow` 20 | 9761 | 71 | 0.9742 | 86.4 |
| Pan | `veryfast` 21 (live) | 2260 | 164 | 0.9852 | 97.6 |
| | **`medium` 20** | 3141 | 116 | 0.9862 | 98.5 |
| | `medium` 22 | 2239 | 120 | 0.9855 | 97.8 |
| | `slow` 20 | 3239 | 97 | 0.9861 | 98.5 |
| Dark | `veryfast` 21 (live) | 7702 | 168 | 0.9526 | 82.6 |
| | **`medium` 20** | 8920 | 119 | 0.9722 | 88.5 |
| | `medium` 22 | 7880 | 121 | 0.9682 | 87.7 |
| | `slow` 20 | 9416 | 56 | 0.9841 | 91.6 |

Tested:

- Automatically: the decision for every sample; what's recorded, and upgrading a database from before; a crash at each step; films that are damaged, change, go missing or are deleted; the folder on a drive that comes and goes; the limit, and a drive that's full; copies that are deleted while they play; making way for live converting; what each kind of device is sent, and hidden libraries. In browsers, on a computer and a phone: a film that's converted gets a copy and then plays from it, a copy that doesn't play is made up for, the setting, the list and deleting. All pretend devices and generated films.
- By hand, with the real server on `127.0.0.1`: a database from the version before; a copy that gives way to live converting and goes on; `kill -9` and a normal stop halfway; playing the copy by byte ranges as a browser does, and on a pretend TV, Chromecast and FCast receiver, moving about, with no ffmpeg running; deleting it meanwhile, which is refused; a renamed film; the drive with the films and the one with the copies taken away and brought back; replaced content; a folder inside a library; another folder; and deleting a film for good, and then a library.
- **Not tried:** a real TV, Chromecast or FCast receiver, real films, a film of full length, a real drive that's unmounted (the folders were moved away instead), and anything by hand on Windows, where only CI's tests run. The limit was only reached in automatic tests.

Known limits:

- Copies are at most 1080p in normal colours. A device that plays 4K or HDR gets the original, or live converting where that's better.
- With a quota on the drive, we can't tell beforehand that there's no room. Then a copy is tried twice, and given up.
- Two servers mustn't share a folder for copies: each would delete the other's.
- Songs get no copies.

**Exit check:** add a film that few devices play to a library that prepares everything, wait for the copy, and then play it in a browser and on the test TV, moving about in it, with no conversion running. Then unmount the library, bring it back, and see that the copy is still used. *Passed on 2026-12-22 with generated films, in Chromium and on pretend devices, with folders moved away in place of a drive.* The test TV is still to be tried.

### M11: Hardening and release (built, but the 72 hours haven't been run)

Built last, after M12, M13 and M14, although its number is lower.

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M11.1 | Security review and fuzzing of SSDP, SOAP, DIDL-Lite, mDNS, Cast and FCast messages, and range parsing | M4–M10, M12–M14 | Findings fixed or recorded; fuzz targets run in CI |
| M11.2 | Load and soak tests | M6 | 72 h of browsing and casting with flat memory, goroutines and file handles. *The test is built and passes in half an hour. The 72 h are still to be done* |
| M11.3 | Packages: static binary, systemd unit, container image | M0.7 | Each installs on a clean machine; container docs require host networking. *CI installs each package and converts a film with it. It also runs the service on Ubuntu with `ufw` and on Fedora with `firewalld`, updates it and removes it, and tries the container image on both kinds of processor* |
| M11.4 | Backup, restore and upgrade path | M0.4 | A database from each earlier release upgrades in CI |
| M11.5 | User docs: install, firewall, troubleshooting | M11.3 | Someone new can install and reach a TV using only the docs |

**The security review.** Every part was looked at as somebody on the network, a web page in a user's browser, a viewer, a music app, a hostile device, and a hostile film or subtitle file would. What was found and fixed, each with a test:

| Finding | Severity |
|---|---|
| A tag with a year of five digits stopped the scan of a whole library | High |
| Subtitle files could use up all memory. TVs may ask for them, so without a login | High |
| A request held back while its user was deleted, demoted or got a new password went through with the old rights | Medium |
| A user's own change of password, held back, could undo one by an admin. Someone logging in with the old password at the same moment stayed in | Medium |
| One machine could use up every connection or keep the database busy, and so lock out every TV and browser | Medium |
| A link in a library could show a picture from outside it, or have a file there probed. A pipe that took a file's place stopped scanning | Medium |
| Pictures with billions of pixels used up memory, and were tried again each time | Medium |
| Converting could go past its limit on the drive, with a picture that takes no time. Subtitles inside a film could fill it | Medium |
| Moving about in films quickly started any number of ffprobes | Medium |
| One device could take both of the places for converting that devices share | Low |
| Web pages could make the DLNA listener work, without seeing the answers | Low |
| Made-up devices could push real ones out of the lists, and rename them | Low |
| Answers to searches with a forged sender could be used to flood that one | Low |
| Someone with a whole IPv6 network had any number of tries at a login. One app with an old password locked out others at the same address | Low |
| Long searches and lists at `/rest/`, long tags, odd times, and recordings full of numbers took too much time or room | Low |
| On Windows, `%` in the installer's folder could add to a command that runs as an administrator | Low |
| The service had more rights than it needs (D89). `systemd-analyze security` gave it 7.3, and now 2.2, where less is better | Low |
| A folder for copies that everyone may write to wasn't mentioned. Now the log warns | Low |

Found on the way, and not about security: the list under **Play on…** moved when a device came or went. Whoever pressed a device at that moment started the film on another one. That fits two browser tests that failed now and then: in both, another test's device went away just as this one was pressed. Now everything in the list keeps its place while it's open.

What's accepted, and why:

- **DLNA is plain HTTP without a login.** The protocol has neither, and TVs know nothing else. So it has its own listener, for local addresses only, which shows only what was shared.
- **The session cookie isn't marked `Secure` over plain HTTP.** Then no browser would send it, and most homes have no certificate. With one (`web.tls_cert`), it is marked.
- **`castv2.Dial` doesn't check certificates.** Chromecasts make their own, and nothing says which is right. Someone on the network can pretend to be one, and gets the address of the film that's sent there, for as long as that's valid.
- **`fcast.Dial` turns off Go's own check too,** but compares the receiver's key with the one that it announced. That keeps out people who listen, but not someone who announces a receiver.
- **MD5 in `internal/auth/apps.go`.** Subsonic's logins need it: `md5(password + s)`. It isn't how anything is stored, and such passwords are made by us, with 100 random bits, and only open the music.
- **Anyone on the network can make the first account,** if they're quicker than the owner (D90). The README says to make it right after starting the server.
- **Guests can keep the server busy** with films, as anyone on the network can through the DLNA listener. The limits for each address hold for them, and their conversions leave room for users.
- **A film that's already being sent** to a user who's then deleted goes on until their browser asks for more.
- **One viewer can take every place for converting.** An admin sees who it is, and can stop it.
- **Someone who takes many addresses on the network** can still use up the connections. The limits are for each address, and a home's devices can't be told from such made-up ones.
- **An ffmpeg that hangs** can hold the only place for making copies, or for taking subtitles out of films, until its time is up, which can be two hours.
- **Serial numbers** with 8 to 15 characters in an unusual form may survive in a recording. The page says to look through it.
- **An old browser that sends neither `Origin` nor `Sec-Fetch-Site`** can still have a page make the DLNA listener work. `Referer` isn't looked at.
- **The packages open the firewall in the default zone,** which on a laptop counts on public networks too (D80).
- **The packages aren't signed,** and GitHub's own actions are used by version, not by commit. No other actions are used.
- **Between two releases, the container image** doesn't get Alpine's fixes.

FFmpeg remains the largest risk. It runs with fixed formats, protocols, sizes and times, and in the service without rights, but as the same user as the server.

**Fuzzing.** Every parser of something that comes from others has a target. `packaging/test/fuzz.sh` finds them all, so a new one needs nothing else. If CI's job fails, download what it kept, put it in the `testdata/fuzz` folder that it names, and fix the parser. From then on `go test` tries it each time.

**The load test.** `internal/loadtest` builds the server with a build tag that adds measurements, makes a library, and has pretend TVs, browsers and a cast use it, while files change, films are converted and copies are made. After each round all of them stop, and then as much must be left as after the rounds before. It ends with `PASS`, or `FAIL` and the reasons. For the 72 hours, with a few GB free, on a computer that doesn't sleep:

```bash
go run ./internal/loadtest -time 72h -dir /var/tmp/omgmedia-load
```

It needs Linux and ffmpeg, stays on `127.0.0.1`, and can be stopped with Ctrl+C. The folder must be new, and can be deleted afterwards. `samples.csv` in it has the measurements, and `server.log` the log. Put the last lines of what it says here.

Run so far, on 2026-12-22, for 30 minutes (`-time 30m -round 150s -songs 10000`), while the computer was also busy with other tests: 159,407 requests from 40 TVs, 12 browsers and a cast, in 5 rounds. No request went wrong, and it passed.

| | At rest, after rounds 1 to 5 | The most at once |
|---|---|---|
| Goroutines | 41, 41, 41, 41, 41 | 166 |
| Open files | 34, 34, 34, 34, 34 | 118 |
| Memory of the server, in MB | 61, 49, 51, 48, 48 | 119 |
| Heap, in MB | 2, 3, 3, 3, 3 | 4 |
| ffmpeg and ffprobe | none | 5, with 475 MB |
| Caches, in MB | 20, 20, 20, 20, 20 | 36 |

The slowest answer for browsing took 1.1 s, and a TV waited 2.8 s at most for a converted film to start. Browsers only fetched 39 pieces of converted films, as most films had a copy by then, so that part has had little load. No leak was found. The test as it is now, whose own library doesn't grow, then passed for as long with 151,881 requests and much the same figures.

**Upgrades.** `TestUpgrades` fills a database of each earlier version with the SQL in `internal/store/testdata/upgrade`, brings it up to date, and compares every row. A new migration needs a file there too.

Tested:

- Automatically: everything in the tables above; the backup of a running server and its restore, in the service, on Windows and in the container; and all targets for fuzzing, for 20 s each.
- By hand, with the real server on `127.0.0.1`: a backup while it runs, and its restore.
- **Not tried:** the 72 hours; a graphics card with the service's new limits, as CI's computers have none; the container with podman, Docker Desktop, SELinux or a real network; subtitles with hostile styles in libass; any of this on a real device; and the README by someone who has never seen it.

**Exit check:** someone new installs it and reaches a TV using only the docs, and the load test passes after 72 hours. *Neither has been done.*

#### What's left for the owner

1. **Try real devices** (D3): a TV, a Chromecast, an FCast receiver and a music app. Fill in section 6, and add profiles where they're needed (M9.2).
2. **Run the 72 hours,** as described above.
3. **Make the container image public.** It's published, but on 2026-12-22 nobody could fetch it without logging in. [How](container.md#for-the-owner-of-the-repository).
4. **Decide about signing** the packages and the Windows installer, which needs keys and a certificate that only the owner can have.
5. **Judge what SonarCloud reports from now on.** On 2026-12-22 the owner accepted what it reported until then. Each such line says why, after `NOSONAR`, and SQL is left out, as it takes that for Oracle's.
6. **Try posters with a real key** for TMDB, on a real collection: get one as the README says, tick the box for a library, and see how many posters are right (D98).
7. **Decide about TMDB's logo.** Its terms ask for the logo in the credits, less prominent than ours. For now they have only its name, as we didn't want to add someone's logo without the owner's say. It's on [TMDB's page for logos](https://www.themoviedb.org/about/logos-attribution).
8. **Read [TMDB's terms](https://www.themoviedb.org/api-terms-of-use)** before earning anything with OMGMedia. The free key is only for uses that don't. The terms have a longer sentence for the credits than its FAQ, whose sentence is used here.

### M15: Posters and album covers from the internet (built, but never tried with a real key for TMDB)

Asked for by the owner on 2026-12-22, as a box to tick for each library. Built after M11. It's the first part of the server that contacts anything outside the LAN.

| ID | Task | Depends on | Done when |
|---|---|---|---|
| M15.1 | A client that can only reach the services that we mean, in `internal/online` | – | Tests show that it refuses other hosts, private addresses, plain HTTP, too many redirects and answers that are too long, and that no key or title gets into an error |
| M15.2 | Search and match, as pure functions | M15.1 | Tables of cases with near misses pass, and the parsers have fuzz targets |
| M15.3 | Ask in the background, and remember what came of it | M15.2 | It keeps to each service's pace, survives restarts, doesn't ask twice, and asks nothing for a library without the tick |
| M15.4 | Show them in browsers, on devices, in casts and in music apps | M15.3 | Each gets the same picture in the order of D97, and hidden libraries stay hidden |
| M15.5 | The tick box, the key, what's going on, "Not this one", and credits, in the web UI | M15.4 | Browser tests on a computer and a phone pass, without reloading the page |

How it's built:

- After a scan or an edit, the manager lists what has no picture of its own, and links each to a question. Everything with the same names shares one: twelve songs, or the same album in two libraries. A changed title is another question. It only writes what's different, so a big library that hasn't changed costs a few reads.
- One question is asked at a time, and not while something is converted for a person. MusicBrainz is asked at most once every 1.1 s or so, with a random part, and the others are slower than they allow. After a fault, the pause for that service grows from a minute to 3 hours. If the service says when to come back, as MusicBrainz does when it's busy, it grows from ten seconds, and is never shorter than what was said.
- What isn't found is asked again after 90 days, and what fails after an hour, then after longer and longer, up to 30 days. A title that failed doesn't hold up the others.
- A key that TMDB turns down stops the questions about films until there's another. Series and albums go on.
- Pictures go through ffmpeg like those that users choose, and come out as JPEGs. Those that nobody needs any more are deleted, with their thumbnails.
- If a drive is missing, its links and pictures stay, and nothing is asked again.
- The web UI shows tall pictures whole among wide ones. The list of series in a library with online pictures has cards in the shape of a poster.
- The event `online` is for admins' pages, and guests don't get it. They hear `items`, which says that pictures may have changed, and not which.

Tested:

- Automatically, against pretend services with certificates of their own: everything in the table; six months with a fake clock; a restart, a lost folder, an edited title, a missing drive; no request at all without the tick; the key in no log, error, answer or address of another host; who may do what; and guests and devices. In browsers, on a computer and a phone: ticking one library gets pictures for that one only and without a reload, turning one down and looking again, saving, refusing and removing a key, and unticking.
- By hand, with the real server on `127.0.0.1` and the pretend services: the same, with a restart, after which nothing was asked again. And the ordinary program in a network without a way out, where it says that there's no connection to the internet, and doesn't keep a key that it couldn't try.
- Measured once, with 50,000 songs on 5,000 albums in a database: finding out what to ask takes 0.3 s after a scan, writing it down the first time 0.6 s, and choosing the next question 0.03 s.
- With the real services: a few searches for well-known titles at MusicBrainz, the Cover Art Archive and TVmaze, to see that their answers are as documented. Punctuation in a name, which gets a backslash in a search at MusicBrainz, is only known to be right from its documentation: MusicBrainz was too busy to answer any search each time that was tried.
- **Not tried:** TMDB with a real key; a real collection, so nobody knows yet how many are found, and how many are wrong; a big library against the real services; the certificates in the container image and the packages, which CI checks for the first time after the merge; and any TV or music app.

Known limits:

- Titles are compared in English and in the original language only, as TMDB is asked in English. A film with a German file name may not be found.
- Songs that aren't in an album get no cover, and artists have no picture.
- Saving a key asks TMDB whether it's right, even if no library is ticked yet.
- No proxies (D101).
- A film gets no poster if its name has no year and is short (D98).

**Exit check:** tick the box for one of two libraries, and see posters appear for that one only, in the browser and on the test TV. Turn one down, and see that it doesn't come back. Untick it, and see them go. *Passed on 2026-12-22 with pretend services, in Chromium and with a pretend DLNA client.* The real TMDB and a TV are still to be tried.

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
| Devices depart from the standard | Works in VLC, fails on a TV | Test on a real TV as soon as there is one, as M4 to M6 had none; keep captures; profiles as data |
| No target devices named | Profiles built on guesswork | They're marked as untested, and say what they're based on. The default is cautious (D26), and users can write their own |
| Multicast blocked by VLANs, guest Wi-Fi, containers or firewalls | Server is invisible | Startup diagnostics, host networking docs, adding a renderer by address |
| Transcoding overloads the machine | Stuttering for everyone | Job limits, hardware encoding, prefer remuxing |
| File operations lose data | Unrecoverable | Read-only by default, trash, `os.Root`, fault-injection tests |
| Music apps send their login in the address, often without encryption | Someone on the network, or a proxy's log, gets an app password | It only opens music, playlists and stars, can be removed by itself, and the page for apps says so. Our own logs never have it |
| DLNA has no authentication | Anyone on the LAN can browse shared libraries | Per-library visibility, separate listener, LAN filter. Blocking a device helps too, but goes by address (D44) |
| Google changes its player, or what it accepts | Casting to Chromecasts stops working for everyone at once | Only documented messages are used, and the protocol is behind `renderer.Renderer`. A player of our own would need an account with Google |
| A service on the internet closes, changes, or sends something hostile | No new posters or covers. In the worst case, a picture that attacks ffmpeg | Pictures that are there stay. Fuzzed parsers, limits on size, and ffmpeg with fixed formats. It's off unless someone wants it |
| Malicious media exploits ffmpeg | Code execution or file disclosure | Separate process, allowed formats and protocols only, timeouts, systemd sandboxing |

## 8. References

Checked on 2026-12-22:

- [MusicBrainz API](https://musicbrainz.org/doc/MusicBrainz_API) and its [search](https://musicbrainz.org/doc/MusicBrainz_API/Search), [Cover Art Archive API](https://musicbrainz.org/doc/Cover_Art_Archive/API), [TVmaze API](https://www.tvmaze.com/api), [TMDB's documentation](https://developer.themoviedb.org/docs/getting-started), its [FAQ](https://developer.themoviedb.org/docs/faq) and its [terms](https://www.themoviedb.org/api-terms-of-use)
- [ContentDirectory:1 specification](https://openconnectivity.org/wp-content/uploads/2015/11/UPnP-av-ContentDirectory-v1-Service.pdf) (read for M4, along with ConnectionManager:1 and the UPnP Device Architecture 1.0)
- [goupnp av1 package](https://pkg.go.dev/github.com/huin/goupnp/dcps/av1), v1.3.1 (not used; see D11)
- [anacrolix/dms](https://github.com/anacrolix/dms), v1.9.1
- [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), v1.64.0
- [async-upnp-client DLNA constants](https://github.com/StevenLooman/async_upnp_client/blob/development/async_upnp_client/profiles/dlna.py), for flag and seek bits
- [MiniDLNA](https://sourceforge.net/projects/minidlna/) (as copied at [azatoth/minidlna](https://github.com/azatoth/minidlna), commit eff7761) and [Gerbera](https://github.com/gerbera/gerbera) (commit c175b48), for how servers that work with TVs behave. Only facts were taken from them, no code
- Google's [supported media](https://developers.google.com/cast/docs/media) and [media messages](https://developers.google.com/cast/docs/media/messages) for Cast, [openscreen](https://chromium.googlesource.com/openscreen/) for the limit on messages, and [pychromecast](https://github.com/home-assistant-libs/pychromecast) for how a sender that works behaves. Only facts were taken from them, no code
- The [FCast documentation](https://docs.fcast.org/) and [source](https://github.com/futo-org/fcast), for M13. Only facts were taken from them, no code
- The [OpenSubsonic documentation](https://opensubsonic.netlify.app/docs/) and the [Subsonic API](https://www.subsonic.org/pages/api.jsp), for M12
- [CallStranger, CVE-2020-12695](https://github.com/yunuscadirci/CallStranger), for event callback abuse

The full DLNA guidelines are a paid standard and weren't consulted. DLNA-specific values in this project come from open-source implementations and general knowledge, so confirm them against real devices.
