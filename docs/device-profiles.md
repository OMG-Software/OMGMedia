# Device profiles

A profile says how to treat a kind of device: what it can play, and what's unusual about it. A device that no profile fits gets a cautious default. The ones that come with OMGMedia are in [internal/device/profiles](../internal/device/profiles), and each says what it's based on. **Most haven't been tested with the device**, and the Devices page says which.

## Add or change one

1. Make a file with a name that ends in `.toml` in the folder that the Devices page shows, which is `profiles` in the server's data directory. The rest of the name is the profile's ID, in small letters, such as `lg.toml`.
2. Choose "Read the files again" on that page. There's no need to restart the server.
3. If something's wrong with the file, the page says what. That file isn't used until it's put right, and nothing else is affected.

A file with the ID of a built-in profile takes its place. If several fit a device, your own come before the built-in ones, and then the one whose match has the most letters. An admin can also choose one for a device by hand.

Whatever a profile leaves out is taken from `default`. You can replace that too.

### FCast receivers

The newest say themselves what they can play, and that stands unless a profile is explicit about it. Older ones don't, so they're sent what both browsers and Android play: H.264 or VP9 with 8 bits, and common sound. If yours can do more, make a profile that matches its `name`, or the `model`, which is what the app calls itself. None is included, as no real one has been tried. A profile can't have subtitles sent to an older receiver, as the protocol had no way to.

### Chromecasts

They don't say what they can play, so their profiles come from [Google's list](https://developers.google.com/cast/docs/media). No real one has been tried. Several models only call themselves "Chromecast", and are treated like the oldest, which gets H.264 at up to 1080p. If yours can do more, such as a Chromecast with Google TV (4K), choose its profile by hand.

## Example

```toml
name = "Living room TV"
tested = true
evidence = "Tried on 2026-12-22 with firmware 1.2.3."

# Any one of these is enough. Within one, everything has to fit. Upper and lower
# case don't matter, and it's enough if the text is somewhere in the value.
[[match]]
user_agent = "ExampleTV/"            # when it looks at the libraries

[[match]]
headers = { "X-AV-Client-Info" = "Example" }

[[match]]
maker = "Example Corporation"        # when something is played on it from here
model = "TV-1000"

[[plays]]
container = "mkv"
video = ["h264", "hevc"]
audio = ["aac", "ac3", "eac3"]

[[plays]]
container = "mp4"
video = ["h264", "hevc"]
audio = ["aac", "ac3"]

[video.hevc]
width = 3840
height = 2160
bit_depth = 10

[subtitles]
shown = "yes"
```

## Settings

| Setting | Meaning |
|---|---|
| `name` | What the Devices page calls it. The only one that's required |
| `tested` | `true` only if someone has tried it on the device |
| `evidence` | What it's based on |
| `[[match]]` | `user_agent` and `headers` are for devices that ask us for something. `name`, `maker` and `model` are for renderers, from their description, and can't be in the same match as the others. Each text needs at least 3 characters |
| `[[plays]]` | A `container` with the `video` and `audio` codecs that the device plays in it, as ffmpeg names them. `"*"` stands for any. A Chromecast gets converted films in the container `hls`. If there's one of these, the default's aren't used |
| `[video.<codec>]` | Limits: `width` and `height`, `bit_depth`, `frame_rate`, and `level` as ffprobe gives it, so 42 is level 4.2 of H.264 |
| `[audio.<codec>]` | Limit: `channels` |
| `hdr` | Any of `hdr10`, `hlg` and `dolby-vision` |
| `photos` | Any of `jpeg`, `png`, `gif`, `bmp`, `webp` and `tiff`, or `*` |
| `first` | Which version a browsing device is offered first, as many try no other: `suitable` (the original if it should play, or else the converted one), `original` or `converted` |
| `assumed_sound` | Sound formats that a renderer is trusted to play in a film if it doesn't mention them |
| `subtitles.shown` | Whether it shows subtitles sent as text beside a film: `yes`, `no` or `unknown` |
| `subtitles.announce` | How they're mentioned when browsing: any of `resource` (as another file of the film, which most use), `samsung` and `pv` (PacketVideo) |
| `subtitles.title_dot` | `true` if it only shows subtitles when there's a dot in the film's title |
| `[mime_types]` | Other names for types, such as `"video/x-matroska" = "video/x-mkv"` |

## When something doesn't work

1. Open Settings, then Devices, and choose **Record** for the device.
2. Do on the device what goes wrong. If it's about "Play on…", do that.
3. Stop the recording and download it. It's a ZIP file with every request and answer as text.
4. **Look through it before you share it.** Titles, names, addresses, serial numbers and secrets are replaced, but a program can't recognise everything. The maker and model, how folders are arranged, and the size and length of files stay.

Films, songs and pictures themselves are never recorded. A recording ends after 15 minutes, 500 requests or 4 MB, and is only kept in memory.

## Add a tested profile to OMGMedia

1. Make a profile from what the recording shows, try it on the device, and set `tested` and `evidence`.
2. Put it in `internal/device/profiles/<id>.toml`.
3. Unpack the recording into `internal/mediaserver/testdata/devices/<id>/`. `TestRecordedDevices` then sends the same requests again, and checks that the device gets this profile and that nothing it could do before now fails. Answers of renderers belong in `internal/renderer/dlna/testdata/`.
4. Write down what you saw in section 6 of the [plan](implementation-plan.md). Leave empty what you didn't try.
