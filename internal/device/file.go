package device

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// file is a profile as it's written. docs/device-profiles.md explains it.
type file struct {
	Name     string `toml:"name"`
	Tested   bool   `toml:"tested"`
	Evidence string `toml:"evidence"`

	Match []struct {
		UserAgent string            `toml:"user_agent"`
		Headers   map[string]string `toml:"headers"`
		Name      string            `toml:"name"`
		Maker     string            `toml:"maker"`
		Model     string            `toml:"model"`
	} `toml:"match"`

	First        string    `toml:"first"`
	AssumedSound *[]string `toml:"assumed_sound"`
	HDR          *[]string `toml:"hdr"`
	Photos       *[]string `toml:"photos"`
	Subtitles    struct {
		Shown    *string   `toml:"shown"`
		Announce *[]string `toml:"announce"`
		TitleDot bool      `toml:"title_dot"`
	} `toml:"subtitles"`
	Plays []struct {
		Container string   `toml:"container"`
		Video     []string `toml:"video"`
		Audio     []string `toml:"audio"`
	} `toml:"plays"`
	Video map[string]struct {
		Width     int     `toml:"width"`
		Height    int     `toml:"height"`
		BitDepth  int     `toml:"bit_depth"`
		FrameRate float64 `toml:"frame_rate"`
		Level     int     `toml:"level"`
	} `toml:"video"`
	Audio map[string]struct {
		Channels int `toml:"channels"`
	} `toml:"audio"`
	MIMETypes map[string]string `toml:"mime_types"`
}

const (
	maxMatch = 200 // characters
	minMatch = 3   // or it would fit nearly everything
	maxList  = 64  // entries in any list
)

var (
	idPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	codecPattern  = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	headerPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	typePattern   = regexp.MustCompile(`^(video|audio|image)/[a-z0-9.+-]{1,64}$`)
)

// parse reads a profile. The error lists all that's wrong with it, one on each
// line.
func parse(id, text string) (*Profile, error) {
	if !idPattern.MatchString(id) {
		return nil, errors.New("the file's name can only have small letters, digits, dots, hyphens and underscores")
	}
	var f file
	meta, err := toml.Decode(text, &f)
	if e, ok := errors.AsType[toml.ParseError](err); ok {
		return nil, fmt.Errorf("line %d: %s", e.Position.Line, e.Message)
	}
	if err != nil {
		return nil, err
	}
	c := &checker{}
	for _, key := range meta.Undecoded() {
		c.wrong("there's no setting called %s", key)
	}
	p := &Profile{
		ID: id, Name: strings.TrimSpace(f.Name), Tested: f.Tested, Evidence: strings.TrimSpace(f.Evidence),
		First: First(f.First), TitleDot: f.Subtitles.TitleDot, types: map[string]string{},
	}
	c.check(p.Name != "" && len(p.Name) <= maxMatch, "it needs a name, of at most %d characters", maxMatch)
	c.check(f.First == "" || slices.Contains([]First{Suitable, Original, Converted}, p.First), "first must be suitable, original or converted, not %q", f.First)

	for i, m := range f.Match {
		where := fmt.Sprintf("match %d", i+1)
		out := match{name: strings.ToLower(m.Name), maker: strings.ToLower(m.Maker), model: strings.ToLower(m.Model), headers: map[string]string{}}
		if m.UserAgent != "" {
			out.headers["User-Agent"] = strings.ToLower(m.UserAgent)
		}
		for name, text := range m.Headers {
			c.check(headerPattern.MatchString(name), "%s: %q can't be a header", where, name)
			out.headers[name] = strings.ToLower(text)
		}
		described := out.name+out.maker+out.model != ""
		c.check(!described || len(out.headers) == 0, "%s: headers are from devices that browse, and name, maker and model are from those we play on, so give each a match of its own", where)
		c.check(described || len(out.headers) > 0, "%s: it asks for nothing", where)
		texts := append(slices.Collect(maps.Values(out.headers)), out.name, out.maker, out.model)
		for _, text := range texts[:len(texts)-3] {
			c.check(text != "", "%s: a header needs some text to look for", where)
		}
		for _, text := range texts {
			c.check(text == "" || (len(text) >= minMatch && len(text) <= maxMatch), "%s: %q must have from %d to %d characters", where, text, minMatch, maxMatch)
		}
		p.matches = append(p.matches, out)
	}
	c.check(len(f.Match) <= maxList, "there can be at most %d matches", maxList)
	c.check(id != DefaultID || len(f.Match) == 0, "the default is for what nothing else fits, so it can't have a match")

	if f.Plays != nil {
		p.says.containers = true
		c.check(len(f.Plays) <= maxList, "there can be at most %d containers", maxList)
		for _, s := range f.Plays {
			c.check(slices.Contains(ContainerNames(), s.Container), "there's no container called %q; use one of %s", s.Container, strings.Join(ContainerNames(), ", "))
			c.check(len(s.Video)+len(s.Audio) > 0, "%s: it needs codecs for video, audio or both", s.Container)
			c.codecs(s.Container+": video", s.Video)
			c.codecs(s.Container+": audio", s.Audio)
			p.plays.Containers = append(p.plays.Containers, playback.ContainerSupport{Name: s.Container, Video: s.Video, Audio: s.Audio})
		}
	}
	if f.Video != nil {
		p.says.video, p.plays.Video = true, map[string]playback.VideoLimits{}
		for codec, l := range f.Video {
			c.codecs("video", []string{codec})
			c.check(l.Width >= 0 && l.Height >= 0 && l.BitDepth >= 0 && l.FrameRate >= 0 && l.Level >= 0, "video.%s: a limit can't be less than nothing", codec)
			c.check((l.Width > 0) == (l.Height > 0), "video.%s: give both the width and the height, or neither", codec)
			p.plays.Video[codec] = playback.VideoLimits(l)
		}
	}
	if f.Audio != nil {
		p.says.audio, p.plays.Audio = true, map[string]playback.AudioLimits{}
		for codec, l := range f.Audio {
			c.codecs("audio", []string{codec})
			c.check(l.Channels >= 0, "audio.%s: a limit can't be less than nothing", codec)
			p.plays.Audio[codec] = playback.AudioLimits(l)
		}
	}
	if f.HDR != nil {
		p.says.hdr, p.plays.HDR = true, *f.HDR
		c.only("hdr", *f.HDR, media.HDR10, media.HLG, media.DolbyVision)
	}
	if f.Photos != nil {
		p.says.photos, p.plays.Photos = true, *f.Photos
		c.only("photos", *f.Photos, "jpeg", "png", "gif", "bmp", "webp", "tiff", playback.Any)
	}
	if f.AssumedSound != nil {
		p.AssumedSound = append([]string{}, *f.AssumedSound...)
		c.codecs("assumed_sound", p.AssumedSound)
	}
	if s := f.Subtitles.Shown; s != nil {
		support, ok := map[string]playback.TextSupport{"yes": playback.TextShown, "no": playback.TextHidden, "unknown": playback.TextMaybe}[*s]
		c.check(ok, "subtitles.shown must be yes, no or unknown, not %q", *s)
		p.says.subtitles, p.plays.Subtitles = true, support
	}
	if f.Subtitles.Announce != nil {
		c.only("subtitles.announce", *f.Subtitles.Announce, string(CaptionResource), string(CaptionSamsung), string(CaptionPV))
		p.Captions = []Caption{}
		for _, form := range *f.Subtitles.Announce {
			p.Captions = append(p.Captions, Caption(form))
		}
	}
	for from, to := range f.MIMETypes {
		c.check(slices.Contains(media.MIMETypes(), from), "mime_types: no file is sent as %q", from)
		c.check(typePattern.MatchString(to), "mime_types: %q isn't a type", to)
		p.types[from] = to
	}
	return p, c.err()
}

// checker collects what's wrong.
type checker struct{ all []string }

func (c *checker) wrong(format string, args ...any) {
	c.all = append(c.all, fmt.Sprintf(format, args...))
}

func (c *checker) check(ok bool, format string, args ...any) {
	if !ok {
		c.wrong(format, args...)
	}
}

func (c *checker) codecs(where string, names []string) {
	c.check(len(names) <= maxList, "%s: there can be at most %d codecs", where, maxList)
	for _, name := range names {
		c.check(name == playback.Any || codecPattern.MatchString(name), "%s: %q can't be a codec", where, name)
	}
}

func (c *checker) only(where string, names []string, allowed ...string) {
	for _, name := range names {
		c.check(slices.Contains(allowed, name), "%s: there's no %q; use any of %s", where, name, strings.Join(allowed, ", "))
	}
}

func (c *checker) err() error {
	if len(c.all) == 0 {
		return nil
	}
	slices.Sort(c.all) // as maps come in any order
	return errors.New(strings.Join(slices.Compact(c.all), "\n"))
}
