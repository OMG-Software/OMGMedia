// Package playback decides how a device should be sent an item. It does no
// I/O, and nothing else may make these decisions.
package playback

import (
	"fmt"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Media is what's to be played.
type Media struct {
	Kind      media.Kind
	Container string // see media.Container
	Info      *media.Info
	// Copy is the copy that was prepared of it, or nil if there's none that can
	// be used.
	Copy *Copy
}

// Any stands for every container, codec or picture format. It's for devices
// that don't say which they can play, where all we can do is try.
const Any = "*"

// Capabilities say what a device can play. The JSON form is what browsers
// send.
type Capabilities struct {
	// Containers lists each container with the codecs that work inside it.
	Containers []ContainerSupport `json:"containers"`
	// Video and Audio limit codecs. One that isn't listed has no limits.
	Video map[string]VideoLimits `json:"video,omitempty"`
	Audio map[string]AudioLimits `json:"audio,omitempty"`
	// HDR lists the formats that can be shown: hdr10, hlg or dolby-vision.
	HDR []string `json:"hdr,omitempty"`
	// Photos lists picture formats, such as jpeg.
	Photos []string `json:"photos,omitempty"`
	// Subtitles says whether text can be shown over a film, from a file that's
	// sent beside it.
	Subtitles TextSupport `json:"subtitles,omitempty"`
}

// TextSupport is whether a device shows subtitles that are text.
type TextSupport string

const (
	TextHidden TextSupport = ""      // it doesn't
	TextShown  TextSupport = "shown" // it does
	TextMaybe  TextSupport = "maybe" // it doesn't say
)

// ContainerSupport is one container and its codecs, by ffmpeg's names.
type ContainerSupport struct {
	Name  string   `json:"name"`
	Video []string `json:"video,omitempty"`
	Audio []string `json:"audio,omitempty"`
}

// VideoLimits are a codec's limits. Zero means none.
type VideoLimits struct {
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	BitDepth  int     `json:"bit_depth,omitempty"`
	FrameRate float64 `json:"frame_rate,omitempty"`
	Level     int     `json:"level,omitempty"` // as ffprobe reports it, e.g. 41 for H.264 level 4.1
}

// AudioLimits are a codec's limits. Zero means none.
type AudioLimits struct {
	Channels int `json:"channels,omitempty"`
}

// Browser is what any current browser can play. It's used when a browser
// doesn't say what it supports.
var Browser = Capabilities{
	Containers: []ContainerSupport{
		{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac", "mp3"}},
		{Name: media.WebM, Video: []string{"vp8", "vp9"}, Audio: []string{"opus", "vorbis"}},
		{Name: "mp3", Audio: []string{"mp3"}},
		{Name: "flac", Audio: []string{"flac"}},
		{Name: "aac", Audio: []string{"aac"}},
		{Name: "wav", Audio: []string{"pcm_s16le"}},
		{Name: media.HLS, Video: []string{"h264"}, Audio: []string{"aac"}},
	},
	Video:  map[string]VideoLimits{"h264": {BitDepth: 8}, "vp9": {BitDepth: 8}},
	Photos: []string{"jpeg", "png", "gif", "webp", "bmp"},

	Subtitles: TextShown,
}

// Preferences say what else matters, besides what the device can play.
type Preferences struct {
	// Outputs are the containers that something can be converted to for this
	// device, best first. With none, nothing is converted.
	Outputs []string
	// Quality is the most that someone wants.
	Quality Quality
	// Failed means that the device couldn't play the original, whatever it
	// says about itself. It's sent something that nearly any device can play.
	Failed bool
	// CopyFailed means that it couldn't play the prepared copy either.
	CopyFailed bool
	// Subtitle is the track that someone wants to see, or nil.
	Subtitle *media.Subtitle
	// Draw means that they want it drawn onto the picture, whatever the device
	// says that it can show.
	Draw bool
	// CantDraw means that text can't be drawn here. Pictures always can.
	CantDraw bool
	// Sound is the sound track that someone wants to hear, or nil for the one
	// that plays by itself.
	Sound *media.Stream

	// What a music app asked for. It plays the original if none of this is
	// set, as an app that can't play something asks for something else.

	// Format is the container that it wants, or "" for any.
	Format string
	// SoundBitRate is the most that it wants, in bits a second, or 0.
	SoundBitRate int64
	// InMiddle means that it wants a stream that doesn't start at the start.
	InMiddle bool
}

// Spoken returns the language of the sound that someone wants, as in the file.
func (p Preferences) Spoken() string {
	if p.Sound == nil {
		return ""
	}
	return p.Sound.Language
}

// Quality limits the picture, and how much has to be sent. The zero value
// doesn't.
type Quality struct {
	Name    string
	Height  int   // of a picture that's wider than it's high
	BitRate int64 // bits a second
}

// Qualities are the limits to choose from.
var Qualities = []Quality{
	{"1080p", 1080, 10_000_000}, {"720p", 720, 5_000_000}, {"480p", 480, 2_000_000}, {"360p", 360, 800_000},
}

// QualityNamed finds a quality. An empty name means no limit.
func QualityNamed(name string) (Quality, bool) {
	if name == "" {
		return Quality{}, true
	}
	i := slices.IndexFunc(Qualities, func(q Quality) bool { return q.Name == name })
	if i < 0 {
		return Quality{}, false
	}
	return Qualities[i], true
}

// Method is how an item is sent.
type Method string

const (
	// Direct sends the file as it is.
	Direct Method = "direct"
	// Prepared sends the copy that was made of it beforehand, as it is.
	Prepared Method = "prepared"
	// Remux puts the same picture and sound in another container.
	Remux Method = "remux"
	// Transcode converts the picture, the sound or both.
	Transcode Method = "transcode"
	// None means it can't be played on this device.
	None Method = "none"
)

// Decision says how to send an item.
type Decision struct {
	Method Method
	// Reasons explain, to a person, why the file can't be sent as it is.
	Reasons []string

	// Container is that of what's sent, unless that's the original.
	Container string
	// Video and Audio are for Remux and Transcode. They're nil if there's no
	// such track.
	Video, Audio *Track

	// Subtitle says what to do with the subtitles that someone wants, and is
	// nil if they want none.
	Subtitle *Subtitle

	// Sound is the track that's heard, or nil if there's no sound. If it isn't
	// the one that someone wants, SoundReason explains why, to a person.
	Sound       *media.Stream
	SoundReason string
}

// Subtitle is what to do with a track of subtitles.
type Subtitle struct {
	Track media.Subtitle
	How   SubtitleMethod
	// Reason explains, to a person, why it isn't shown in the way that they
	// want, or not as Text.
	Reason string
	// Unsure means that it's sent as text to a device that doesn't say whether
	// it shows that. Someone has to look.
	Unsure bool
}

// SubtitleMethod is how subtitles get to be seen.
type SubtitleMethod string

const (
	// Text sends them beside the film, for the device to show.
	Text SubtitleMethod = "text"
	// Draw makes them part of the picture, which has to be converted for that.
	Draw SubtitleMethod = "draw"
	// Hidden means that they can't be seen on this device.
	Hidden SubtitleMethod = "hidden"
)

// Drawn returns the track to draw onto the picture, or nil.
func (d Decision) Drawn() *media.Subtitle {
	if d.Subtitle == nil || d.Subtitle.How != Draw {
		return nil
	}
	return &d.Subtitle.Track
}

// Beside returns the track to send beside the film, or nil.
func (d Decision) Beside() *media.Subtitle {
	if d.Subtitle == nil || d.Subtitle.How != Text {
		return nil
	}
	return &d.Subtitle.Track
}

// Track is what to do with one track.
type Track struct {
	Index int // ffmpeg's number for it
	// Copy leaves it as it is. Then the rest doesn't matter.
	Copy    bool
	Codec   string // of the result, either way
	BitRate int64  // the most, in bits a second

	// Video. The size is that of the result, the right way up.
	Width, Height int
	FrameRate     float64 // 0 to leave it alone
	ToneMap       bool    // from HDR to normal

	// Audio.
	Channels   int
	SampleRate int // 0 to leave it alone
}

// holds lists what we can put in each container that we make. It's shorter
// than what each can hold in theory.
var holds = map[string]ContainerSupport{
	// Apple's rules for HLS in fragmented MP4, and what browsers add to them.
	media.HLS:      {Video: []string{"h264", "hevc", "av1", "vp9"}, Audio: []string{"aac", "ac3", "eac3", "mp3", "flac", "opus"}},
	media.MPEGTS:   {Video: []string{"h264", "hevc", "mpeg2video"}, Audio: []string{"aac", "ac3", "eac3", "mp3", "mp2", "dts"}},
	media.Matroska: {Video: []string{"h264", "hevc", "av1", "vp8", "vp9", "mpeg2video", "mpeg4"}, Audio: []string{"aac", "ac3", "eac3", "mp3", "mp2", "dts", "truehd", "flac", "opus", "vorbis"}},
	media.MP4:      {Video: []string{"h264", "hevc", "av1", "mpeg4"}, Audio: []string{"aac", "ac3", "eac3", "mp3"}},
	media.MP3:      {Audio: []string{"mp3"}},
	media.ADTS:     {Audio: []string{"aac"}},
}

// safest are the codecs for a device that failed to play the original, and
// safestVideo is as much as nearly every one can play of them.
var (
	safest      = []string{"h264", "aac", "mp3", "ac3"}
	safestVideo = Capabilities{Video: map[string]VideoLimits{"h264": {Width: 1920, Height: 1080, BitDepth: 8, Level: 42}}}
)

// Decide picks how a device with these capabilities should be sent m. It
// prefers the original, then a copy that was prepared, then a new container,
// then converting only the sound, and only then converting the picture. A track
// that the device can play is never converted, except to draw subtitles that it
// can't show.
func Decide(m Media, caps Capabilities, prefs Preferences) Decision {
	if m.Kind == media.Audio && (prefs.Format != "" || prefs.SoundBitRate > 0 || prefs.InMiddle) {
		return asked(m, caps, prefs)
	}
	d := withSubtitles(m, caps, prefs)
	own, ok := m.Info.Main(media.AudioStream)
	if !ok {
		return d
	}
	d.Sound = &own
	if prefs.Sound == nil || prefs.Sound.Index == own.Index {
		return d
	}
	if d.Method == None {
		// Then the film with its own sound is better than nothing.
		prefs.Sound = nil
		if other := withSubtitles(m, caps, prefs); other.Method != None {
			d = other
			d.Sound, d.SoundReason = &own, "the film can't be converted, which is needed for another sound track"
			return d
		}
	}
	d.Sound = prefs.Sound
	return d
}

// asked is Decide for a song that an app wants in a certain way.
func asked(m Media, caps Capabilities, prefs Preferences) Decision {
	d := decide(m, caps, prefs, "")
	a, ok := m.Info.Main(media.AudioStream)
	if ok {
		d.Sound = &a
	}
	same := d.Audio != nil && d.Audio.Copy && d.Container == m.Container && !prefs.InMiddle // which is no use
	if d.Method == None || same {
		// What it can play is better than nothing, though not what it wants.
		prefs.Format, prefs.SoundBitRate, prefs.InMiddle = "", 0, false
		if plain := decide(m, caps, prefs, ""); plain.Method == Direct {
			plain.Sound = d.Sound
			return plain
		}
	}
	return d
}

// wishes returns the reasons that an app has for not wanting the original.
func wishes(m Media, prefs Preferences) []string {
	if m.Kind != media.Audio {
		return nil
	}
	var reasons []string
	if prefs.Format != "" && prefs.Format != m.Container {
		reasons = append(reasons, fmt.Sprintf("the app asked for %s", strings.ToUpper(prefs.Format)))
	}
	if a, ok := m.Info.Main(media.AudioStream); ok && tooMuch(a, m.Info, prefs) {
		reasons = append(reasons, fmt.Sprintf("the app asked for at most %d kbit/s", prefs.SoundBitRate/1000))
	}
	if prefs.InMiddle {
		reasons = append(reasons, "the app asked for a part of it")
	}
	return reasons
}

// tooMuch reports whether the sound has a higher bit rate than an app wants.
func tooMuch(a media.Stream, info *media.Info, prefs Preferences) bool {
	rate := a.BitRate
	if rate == 0 {
		rate = info.BitRate // which has the pictures in it too
	}
	return prefs.SoundBitRate > 0 && rate > prefs.SoundBitRate*21/20
}

// withSubtitles is Decide, but for what it says about the sound.
func withSubtitles(m Media, caps Capabilities, prefs Preferences) Decision {
	s := subtitles(m, caps, prefs)
	if s == nil || s.How != Draw {
		d := decide(m, caps, prefs, "")
		d.Subtitle = s
		return d
	}
	d := decide(m, caps, prefs, s.Reason)
	if d.Method == None {
		// Then the film is better than nothing.
		d = decide(m, caps, prefs, "")
		if s.How, s.Reason = Hidden, "the film can't be converted, which is needed to show these"; s.Track.Text() && caps.Subtitles != TextHidden {
			s.How, s.Unsure = Text, caps.Subtitles == TextMaybe
		}
	}
	d.Subtitle = s
	return d
}

// heard returns the sound track to play.
func heard(m Media, prefs Preferences) (media.Stream, bool) {
	if prefs.Sound != nil {
		return *prefs.Sound, true
	}
	return m.Info.Main(media.AudioStream)
}

// subtitles decides how to show the subtitles that someone wants, as if any
// film could be converted.
func subtitles(m Media, caps Capabilities, prefs Preferences) *Subtitle {
	if prefs.Subtitle == nil || m.Kind != media.Video || !m.Info.Has(media.VideoStream) {
		return nil
	}
	s := &Subtitle{Track: *prefs.Subtitle, How: Draw}
	switch {
	case s.Track.Pictures():
		s.Reason = "the subtitles are pictures, which have to be drawn onto the film"
	case !s.Track.Text():
		s.How, s.Reason = Hidden, "this kind of subtitles can't be read"
	case prefs.CantDraw:
		const reason = "this server can't draw text onto a film"
		if s.How, s.Unsure = Text, caps.Subtitles == TextMaybe; caps.Subtitles == TextHidden {
			s.How, s.Reason = Hidden, reason
		} else if prefs.Draw {
			s.Reason = reason
		}
	case prefs.Draw:
		s.Reason = "you chose to have the subtitles drawn onto the film"
	case caps.Subtitles == TextHidden:
		s.Reason = "the device doesn't show subtitles, so they have to be drawn onto the film"
	default:
		s.How, s.Unsure = Text, caps.Subtitles == TextMaybe
	}
	return s
}

// decide is Decide for a film without subtitles, or if drawing isn't empty, for
// one that they have to be drawn onto for that reason.
func decide(m Media, caps Capabilities, prefs Preferences, drawing string) Decision {
	reasons := direct(m, caps, prefs)
	if own, ok := m.Info.Main(media.AudioStream); ok && m.Kind != media.Photo && prefs.Sound != nil && prefs.Sound.Index != own.Index {
		// Devices play the film's own track, and few can be told to play
		// another.
		reasons = append(reasons, "you chose another sound track")
	}
	if drawing != "" {
		reasons = append(reasons, drawing)
	}
	if video, ok := m.Info.Main(media.VideoStream); ok && m.Kind == media.Video && exceeds(video, m.Info, prefs.Quality) {
		reasons = append(reasons, "you chose at most "+prefs.Quality.Name)
	}
	reasons = append(reasons, wishes(m, prefs)...)
	if len(reasons) == 0 && !prefs.Failed {
		return Decision{Method: Direct}
	}
	if prefs.Failed {
		reasons = append([]string{"the original didn't play"}, reasons...)
	}
	if m.Kind == media.Photo {
		return Decision{Method: None, Reasons: reasons}
	}
	live := live(m, caps, prefs, drawing != "")
	if drawing == "" && m.Copy.suits(m, caps, prefs, live) {
		return Decision{Method: Prepared, Container: m.Copy.Container, Reasons: reasons}
	}
	if m.Copy != nil && prefs.CopyFailed {
		reasons = append(reasons, "the prepared copy didn't play")
	}
	live.Reasons = append(reasons, live.Reasons...)
	return live
}

// live decides how to convert m while it plays. The reasons are only those that
// direct doesn't know of. draw means that the picture can't stay as it is.
func live(m Media, caps Capabilities, prefs Preferences, draw bool) Decision {
	if len(prefs.Outputs) == 0 {
		return Decision{Method: None}
	}
	var best Decision
	least := -1
	for _, output := range prefs.Outputs {
		if d, cost := convert(m, caps, prefs, output, draw); cost >= 0 && (least < 0 || cost < least) {
			best, least = d, cost
		}
	}
	if least < 0 {
		return Decision{Method: None, Reasons: []string{"it can't be converted to anything that would play"}}
	}
	return best
}

// convert works out how to put m in a container. The cost is how much it
// loses, or -1 if it can't be done. The reasons are only those that direct
// doesn't know of. draw means that the picture can't stay as it is.
func convert(m Media, caps Capabilities, prefs Preferences, output string, draw bool) (Decision, int) {
	if m.Kind == media.Audio && output != media.HLS && len(holds[output].Video) > 0 {
		return Decision{}, -1 // a speaker wouldn't know what to do with it
	}
	d := Decision{Method: Remux, Container: output}
	cost := 0
	if v, ok := m.Info.Main(media.VideoStream); ok && m.Kind == media.Video {
		var reason string
		if d.Video, reason = picture(v, m, caps, prefs, output, draw); d.Video == nil {
			return Decision{}, -1
		}
		if !d.Video.Copy {
			d.Method = Transcode
			cost += 100
		}
		if reason != "" {
			d.Reasons = append(d.Reasons, reason)
		}
	}
	if a, ok := heard(m, prefs); ok {
		var reason string
		if d.Audio, reason = sound(a, m, caps, prefs, output); d.Audio == nil {
			return Decision{}, -1
		}
		if !d.Audio.Copy {
			d.Method = Transcode
			cost += 10
			if d.Audio.Channels < a.Channels {
				cost++
			}
		}
		if reason != "" {
			d.Reasons = append(d.Reasons, reason)
		}
	}
	if d.Video == nil && d.Audio == nil {
		return Decision{}, -1
	}
	return d, cost
}

// plays reports whether a codec works in a container.
func (c Capabilities) plays(container string, t media.StreamType, codec string) bool {
	for _, s := range c.Containers {
		list := s.Video
		if t == media.AudioStream {
			list = s.Audio
		}
		if (container == Any || s.Name == container || s.Name == Any) && allows(list, codec) {
			return true
		}
	}
	return false
}

// opens reports whether a device plays anything from a container.
func (c Capabilities) opens(container string) bool {
	return slices.ContainsFunc(c.Containers, func(s ContainerSupport) bool { return s.Name == container || s.Name == Any })
}

// original reports whether a track can go in a container as it is, as far as
// its codec is concerned. If not, and that isn't because of the codec itself,
// it says why.
func original(s media.Stream, container string, caps Capabilities, prefs Preferences, output string) (bool, string) {
	if prefs.Failed && !slices.Contains(safest, s.Codec) {
		return false, ""
	}
	kind, list := "video", holds[output].Video
	if s.Type == media.AudioStream {
		kind, list = "sound", holds[output].Audio
	}
	if slices.Contains(list, s.Codec) && caps.plays(output, s.Type, s.Codec) {
		return true, ""
	}
	if !caps.plays(Any, s.Type, s.Codec) || (caps.opens(container) && !caps.plays(container, s.Type, s.Codec)) {
		return false, "" // which has been said
	}
	return false, fmt.Sprintf("%s %s only plays from its own kind of file", codecName(s.Codec), kind)
}

const (
	// No picture is converted to more than this. H.264 beyond it is too much
	// for many devices to play, and for many servers to make.
	mostLong, mostShort = 1920, 1080
	mostFrames          = 60
)

// picture decides what to do with the video. It returns nil if it can't be
// played in that container.
func picture(v media.Stream, m Media, caps Capabilities, prefs Preferences, output string, draw bool) (*Track, string) {
	ok, reason := original(v, m.Container, caps, prefs, output)
	switch {
	case !ok:
	case draw:
		ok = false
	case len(videoReasons(v, caps)) > 0 || exceeds(v, m.Info, prefs.Quality) || (prefs.Failed && len(videoReasons(v, safestVideo)) > 0):
		ok = false
	case v.Rotation != 0:
		// Most of what we make has no place to say which way up it goes.
		ok, reason = false, "the picture has to be turned the right way up"
	}
	if ok {
		return &Track{Index: v.Index, Copy: true, Codec: v.Codec, Width: v.Width, Height: v.Height, BitRate: v.BitRate}, ""
	}
	if !caps.plays(output, media.VideoStream, "h264") || !slices.Contains(holds[output].Video, "h264") || v.Width <= 0 || v.Height <= 0 {
		return nil, ""
	}

	t := &Track{Index: v.Index, Codec: "h264", Width: v.Width, Height: v.Height, ToneMap: v.HDR != ""}
	if v.Rotation%180 != 0 {
		t.Width, t.Height = v.Height, v.Width
	}
	limits := caps.Video["h264"]
	long, short := mostLong, mostShort
	if limits.Width > 0 && limits.Height > 0 {
		long, short = min(long, max(limits.Width, limits.Height)), min(short, min(limits.Width, limits.Height))
	}
	if h := prefs.Quality.Height; h > 0 {
		short = min(short, h)
		long = min(long, (h*16+8)/9)
	}
	scale := min(1, float64(long)/float64(max(t.Width, t.Height)), float64(short)/float64(min(t.Width, t.Height)))
	even := func(n int) int { return max(2, int(float64(n)*scale/2+0.5)*2) } // as H.264 needs
	t.Width, t.Height = even(t.Width), even(t.Height)

	fastest := float64(mostFrames)
	if limits.FrameRate > 0 {
		fastest = min(fastest, limits.FrameRate)
	}
	if limits.Level > 0 && limits.Level < 42 {
		fastest = min(fastest, 30)
	}
	if v.FrameRate > fastest {
		t.FrameRate = v.FrameRate
		for t.FrameRate > fastest {
			t.FrameRate /= 2 // leaving out every other frame looks smoother than anything else
		}
	}

	// Enough for each size to look good.
	t.BitRate = 10_000_000
	for _, q := range Qualities {
		if min(t.Width, t.Height) <= q.Height {
			t.BitRate = q.BitRate
		}
	}
	if q := prefs.Quality.BitRate; q > 0 {
		t.BitRate = min(t.BitRate, q)
	}
	return t, reason
}

// exceeds reports whether the video is more than someone wants.
func exceeds(v media.Stream, info *media.Info, q Quality) bool {
	if q.Height == 0 {
		return false
	}
	// Some films are a few lines higher than their name says.
	return min(v.Width, v.Height) > q.Height+16 || max(v.BitRate, info.BitRate) > q.BitRate*5/4
}

// sound decides what to do with the audio. It returns nil if it can't be
// played in that container.
func sound(a media.Stream, m Media, caps Capabilities, prefs Preferences, output string) (*Track, string) {
	fits := func(codec string, channels int) bool {
		limit := caps.Audio[codec].Channels
		return limit == 0 || channels <= limit
	}
	ok, reason := original(a, m.Container, caps, prefs, output)
	if ok && fits(a.Codec, a.Channels) && !(prefs.Failed && a.Channels > 2) && !(m.Kind == media.Audio && tooMuch(a, m.Info, prefs)) {
		return &Track{Index: a.Index, Copy: true, Codec: a.Codec, Channels: a.Channels, BitRate: a.BitRate}, ""
	}
	stereo := 2
	if a.Channels == 1 {
		stereo = 1
	}
	for _, choice := range []struct {
		codec    string
		channels int
		bitRate  int64
	}{{"ac3", 6, 640_000}, {"aac", stereo, 192_000}, {"mp3", stereo, 256_000}, {"ac3", stereo, 256_000}} {
		if choice.channels == 6 && (a.Channels < 6 || prefs.Failed) {
			continue
		}
		if !slices.Contains(holds[output].Audio, choice.codec) || !caps.plays(output, media.AudioStream, choice.codec) || !fits(choice.codec, choice.channels) {
			continue
		}
		t := &Track{Index: a.Index, Codec: choice.codec, Channels: choice.channels, BitRate: choice.bitRate}
		if m.Kind == media.Audio {
			t.BitRate = max(t.BitRate, 256_000) // music deserves it
			if most := prefs.SoundBitRate; most > 0 {
				t.BitRate = min(max(most, 32_000), 320_000) // as far as MP3 goes
			}
		}
		if a.SampleRate > 48_000 || (choice.codec == "ac3" && !slices.Contains([]int{32_000, 44_100, 48_000}, a.SampleRate)) {
			t.SampleRate = 48_000
		}
		return t, reason
	}
	return nil, ""
}

// direct returns the reasons that m can't be played as it is.
func direct(m Media, caps Capabilities, prefs Preferences) []string {
	if m.Kind == media.Photo {
		if !allows(caps.Photos, m.Container) {
			return []string{fmt.Sprintf("%s pictures aren't supported", strings.ToUpper(m.Container))}
		}
		return nil
	}

	var reasons []string
	container := m.Container
	if !caps.opens(container) {
		reasons = append(reasons, fmt.Sprintf("%s files aren't supported", strings.ToUpper(container)))
		// Report codec problems too, whatever the container, as they matter
		// more: changing the container is cheap.
		container = Any
	}
	// unsupported says that a codec can't be played, if that's so.
	unsupported := func(s media.Stream, what string) string {
		if caps.plays(container, s.Type, s.Codec) {
			return ""
		}
		where := ""
		if caps.plays(Any, s.Type, s.Codec) {
			where = fmt.Sprintf(" in %s files", strings.ToUpper(container))
		}
		return fmt.Sprintf("%s %s isn't supported%s", codecName(s.Codec), what, where)
	}

	if m.Kind == media.Video {
		if v, ok := m.Info.Main(media.VideoStream); ok {
			if why := unsupported(v, "video"); why != "" {
				reasons = append(reasons, why)
			} else {
				reasons = append(reasons, videoReasons(v, caps)...)
			}
		}
	}
	if a, ok := heard(m, prefs); ok {
		if why := unsupported(a, "sound"); why != "" {
			reasons = append(reasons, why)
		} else if limit := caps.Audio[a.Codec].Channels; limit > 0 && a.Channels > limit {
			reasons = append(reasons, fmt.Sprintf("%d sound channels are too many (at most %d)", a.Channels, limit))
		}
	}
	return reasons
}

func allows(list []string, name string) bool {
	return slices.Contains(list, name) || slices.Contains(list, Any)
}

func videoReasons(v media.Stream, caps Capabilities) []string {
	var reasons []string
	over := func(limit float64, value float64) bool { return limit > 0 && value > limit }
	l := caps.Video[v.Codec]
	// A decoder that manages 1920×1080 also manages 1080×1920.
	long, short := max(v.Width, v.Height), min(v.Width, v.Height)
	if over(float64(max(l.Width, l.Height)), float64(long)) || over(float64(min(l.Width, l.Height)), float64(short)) {
		reasons = append(reasons, fmt.Sprintf("the picture is too large (%d×%d, at most %d×%d)", v.Width, v.Height, l.Width, l.Height))
	}
	if over(float64(l.BitDepth), float64(v.BitDepth)) {
		reasons = append(reasons, fmt.Sprintf("%d-bit %s video isn't supported", v.BitDepth, codecName(v.Codec)))
	}
	if over(l.FrameRate, v.FrameRate) {
		reasons = append(reasons, fmt.Sprintf("%g frames a second is too fast (at most %g)", v.FrameRate, l.FrameRate))
	}
	if over(float64(l.Level), float64(v.Level)) {
		reasons = append(reasons, fmt.Sprintf("%s level %d is too high (at most %d)", codecName(v.Codec), v.Level, l.Level))
	}
	if v.HDR != "" && !slices.Contains(caps.HDR, v.HDR) {
		reasons = append(reasons, "HDR isn't supported")
	}
	return reasons
}

func codecName(codec string) string {
	switch codec {
	case "":
		return "Unknown"
	case "h264":
		return "H.264"
	case "ac3":
		return "Dolby Digital"
	case "eac3":
		return "Dolby Digital Plus"
	case "mpeg2video":
		return "MPEG-2"
	case "opus", "vorbis":
		return strings.ToUpper(codec[:1]) + codec[1:]
	}
	return strings.ToUpper(codec)
}
