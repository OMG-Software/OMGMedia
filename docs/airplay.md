# Can OMGMedia play on AirPlay devices?

**No-go, for video and for sound.** Researched on 2026-12-22 for task M10.3 of the [plan](implementation-plan.md), by reading. Nothing was sent to a device, and no code was written.

In short:

- Apple publishes no specification for senders. What's known comes from taking Apple's traffic and software apart.
- The simple way to play a film from an address stopped working on Apple TVs with tvOS 26, and some TVs of other makers never had it. What replaces it is known to a handful of people, and no release of the most complete open-source sender has it yet.
- We have no AirPlay device, so we couldn't tell whether anything we wrote works, or notice when an update breaks it.
- Many people with such a TV can use DLNA or Google Cast on it instead, which OMGMedia has.

## What a server would have to do

| | Video | Sound, AirPlay 1 | Sound, AirPlay 2 |
|---|---|---|---|
| How it works | The device is given an address and fetches the film itself, much like DLNA and Google Cast | The sender sends the sound as it plays, in real time: RTSP for control, and three UDP channels for sound, resending and clocks [1] | The same idea, with encrypted channels, and with sound that's sent ahead (buffered) as well as live [1][2] |
| Fits `renderer.Renderer`? | Yes | No. The server would become a player: decode, encode to ALAC, and keep time to the millisecond for as long as a song lasts | No, and also the clock protocol PTP to keep speakers together. The best-known receiver needs ports 319 and 320 to itself for that [2] |
| Pairing | Needed. Apple TVs have insisted on it since tvOS 10.2 [3] | Depends on the speaker | Needed. All of it is based on HomeKit's [1] |
| Formats | MP4 and HLS [4]. HLS is what we make already | ALAC | ALAC and AAC [2] |

### Video

- The old way is a `POST /play` with an address, and then requests to move, pause and ask for the position [4]. It was described for Apple TV software 5.0 and iOS 5.1 [5].
- On tvOS 26 and 27, the Apple TV answers that it accepted, and then doesn't play. This is reported for pyatv, which is the most complete open-source sender. A repair that uses Apple's newer commands works for several people, but had been waiting to be merged since April 2026 [6][7].
- An LG TV answers 404 to `/play`, as it only has the newer kind ("video v2"). Someone recorded what macOS does instead: it opens an encrypted remote control channel, puts the address in the TV's queue, and hears back over another channel. That repair was open too [8][9]. It has been tried on one model.
- So we'd have to build at least the newer way, on an unfinished description, and probably both.

### Sound

Only the older kind is well described. It would work with many speakers, but a real-time sender is another kind of program than ours, which hands out addresses and lets the device do the rest. OwnTone does this well, for people who want it [10].

### Pairing and encryption

- The person types a code that the TV shows, once for each server. This takes a new screen in the web interface, and long-lived keys in the database that let whoever has them play on the TV.
- It takes SRP, Ed25519, X25519, HKDF and ChaCha20-Poly1305. Go's standard library and `golang.org/x/crypto` have all but SRP. Then there are binary property lists, and Apple's own message formats for the remote control. No CGo is needed.
- Many Apple TVs and HomePods are set to accept only people in the owner's home. A server isn't one, so the owner would have to change that to anyone on the same network [10][11], which makes the device less protected. We don't like to ask that.

### FairPlay

FairPlay is Apple's copy protection. Some devices ask for it before they accept sound or a mirrored screen [1]. Open-source programs that have it use code that was taken out of Apple's. We wouldn't put that in a public project without a lawyer's advice. The descriptions of playing from an address don't mention it.

## Who has documented what

| Source | What it is | Licence |
|---|---|---|
| Apple's MFi Program | The only official documents. They're for makers of accessories that receive sound, and confidential [12] | Under contract, so no use to a GPLv3 project |
| HomeKit Accessory Protocol, non-commercial version | Official, for the pairing that AirPlay borrows. Reading it means accepting Apple's licence, so we didn't. Apple's own code for it is archived [13] | Apple's; the code is Apache-2.0 |
| Unofficial AirPlay Specification [5] | The old video, photo, sound and mirroring protocols, from reverse engineering. Says itself that it's incomplete | None stated |
| pyatv [1][3] | Python. Its notes on AirPlay 2 are the best there are, and mark much as still to be written | MIT |
| pair_ap [14] | C. Pairing only, with an explanation | MIT |
| OwnTone [10], Shairport Sync [2] | C. Sends sound; receives sound. The second says that no official specification has been published | GPL-2.0; several |
| doubletake [15] | Go. Mirrors a screen, with CGo and GStreamer for video, and has its own FairPlay code | LGPL-3.0 |
| gongo/go-airplay, AirplayMirroringGo | Go. The old protocol only, and last changed in 2021 and 2022 | MIT |

No maintained library in pure Go plays a film from an address. MIT and LGPL-3.0 are compatible with this project's GPLv3. Code under GPL-2.0 only isn't.

## What people can do instead

- **DLNA or Google Cast** on the same TV, if it has them.
- **On an Apple device**, mirror the screen, or play in the browser and choose the TV there. The second would probably need work here: a TV fetches the film without the browser's login. Signed addresses, as M10.2 has for Chromecasts, would be the way. Nobody has tried it with OMGMedia. It would be much less work than a sender, as Apple's own software does the pairing.

## When to look again

All of these:

1. Someone has an Apple TV and one other AirPlay TV to test with, and will do so after updates.
2. pyatv has released a way to play addresses on current devices, so that there's a description that more than a few people have checked.
3. Users ask for it who can't use DLNA or Google Cast.

Then try video only, behind `renderer.Renderer`, with the HLS and subtitles that Chromecasts get. Discovery is there already, as `internal/mdns` can look for `_airplay._tcp`.

## Sources

Read on 2026-12-22, apart from the parts marked as general knowledge.

1. [pyatv: Protocols](https://pyatv.dev/documentation/protocols/)
2. [Shairport Sync: AirPlay 2](https://github.com/mikebrady/shairport-sync/blob/master/AIRPLAY2.md)
3. [pyatv: Supported features](https://pyatv.dev/documentation/supported_features/)
4. [Unofficial AirPlay Specification: video requests](https://openairplay.github.io/airplay-spec/video/http_requests.html)
5. [Unofficial AirPlay Specification](https://openairplay.github.io/airplay-spec/)
6. [pyatv issue 2906](https://github.com/postlund/pyatv/issues/2906), with reports for tvOS 26.6 and 27.0
7. [pyatv pull request 2846](https://github.com/postlund/pyatv/pull/2846), open
8. [pyatv issue 2393](https://github.com/postlund/pyatv/issues/2393), on LG TVs
9. [pyatv pull request 2941](https://github.com/postlund/pyatv/pull/2941), open
10. [OwnTone: AirPlay devices](https://github.com/owntone/owntone-server/blob/master/docs/audio-outputs/airplay.md)
11. [Apple TV User Guide: settings for AirPlay](https://support.apple.com/guide/tv/atvb0342111f/tvos), seen in search results only
12. [MFi Program: questions and answers](https://mfi.apple.com/faqs)
13. [HomeKit ADK](https://github.com/apple/HomeKitADK), and [a report on the non-commercial specification](https://www.cnx-software.com/2017/06/09/apple-opens-homekit-accessory-protocol-specification-to-non-commercial-projects)
14. [pair_ap](https://github.com/ejurgensen/pair_ap)
15. [doubletake](https://github.com/omarroth/doubletake)

From general knowledge, and not checked: that many TVs with AirPlay also have DLNA or Google Cast, that a TV doesn't get the browser's login, the list of algorithms apart from ChaCha20-Poly1305 and HKDF, that Apple TVs are often limited to the owner's home, and where FairPlay code in open-source programs comes from.
