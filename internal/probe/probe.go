// Package probe reads what a media file contains, using ffprobe.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
)

const (
	timeout   = time.Minute // generous, for discs that have to spin up
	maxOutput = 8 << 20
)

// UnreadableError reports that the file itself is the problem, so probing it
// again won't help until it changes.
type UnreadableError struct{ Err error }

func (e *UnreadableError) Error() string { return "unreadable: " + e.Err.Error() }
func (e *UnreadableError) Unwrap() error { return e.Err }

// Prober runs ffprobe.
type Prober struct {
	Program string // path to ffprobe
}

// Probe reads the file at path, which must be absolute. The error is an
// *UnreadableError if the file isn't usable media of that kind.
func (p Prober) Probe(ctx context.Context, path string, kind media.Kind) (*media.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append([]string{"-v", "error", "-show_format", "-show_streams", "-of", "json"}, ffmpeg.Input(path)...)
	out, err := ffmpeg.Run(ctx, maxOutput, p.Program, args...)
	if err != nil {
		if _, ok := errors.AsType[*ffmpeg.ExitError](err); ok {
			return nil, &UnreadableError{err}
		}
		return nil, err
	}
	info, err := parse(out)
	if err != nil {
		return nil, &UnreadableError{err}
	}

	switch kind {
	case media.Video:
		if !info.Has(media.VideoStream) {
			return nil, &UnreadableError{errors.New("no video")}
		}
		info.Taken = creationTime(info.Tags)
	case media.Audio:
		if !info.Has(media.AudioStream) {
			return nil, &UnreadableError{errors.New("no audio")}
		}
	case media.Photo:
		if len(info.Streams) == 0 || info.Streams[0].Width == 0 {
			return nil, &UnreadableError{errors.New("no picture")}
		}
		info.Duration, info.BitRate = 0, 0
		// Photos without EXIF data are normal, so problems aren't errors.
		info.Orientation, info.Taken = readEXIF(path)
	}
	// It's kept as JSON, and one file must not stop all the others.
	if _, err := json.Marshal(info); err != nil {
		return nil, &UnreadableError{err}
	}
	return info, nil
}

// output is the part of ffprobe's JSON we use. It writes most numbers as
// strings.
type output struct {
	Format struct {
		Name     string            `json:"format_name"`
		Duration string            `json:"duration"`
		BitRate  string            `json:"bit_rate"`
		Tags     map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		Index       int               `json:"index"`
		Type        string            `json:"codec_type"`
		Codec       string            `json:"codec_name"`
		Profile     string            `json:"profile"`
		Level       int               `json:"level"`
		BitRate     string            `json:"bit_rate"`
		Width       int               `json:"width"`
		Height      int               `json:"height"`
		PixFmt      string            `json:"pix_fmt"`
		RawBits     string            `json:"bits_per_raw_sample"`
		Transfer    string            `json:"color_transfer"`
		FrameRate   string            `json:"avg_frame_rate"`
		Channels    int               `json:"channels"`
		SampleRate  string            `json:"sample_rate"`
		Disposition map[string]int    `json:"disposition"`
		Tags        map[string]string `json:"tags"`
		SideData    []struct {
			Type     string  `json:"side_data_type"`
			Rotation float64 `json:"rotation"`
		} `json:"side_data_list"`
	} `json:"streams"`
}

// title returns the name of a track. MP4 files have it in one of two other
// places, and most only have the name of a program in the second.
func title(tags map[string]string) string {
	for _, s := range []string{tags["title"], tags["name"]} {
		if s != "" {
			return s
		}
	}
	s := strings.Trim(tags["handler_name"], "\x00 ")
	lower := strings.ToLower(s)
	for _, program := range []string{"handler", "hdlr", "core media", "mainconcept", "gpac", "l-smash", "iso media", "google", "bento4", "alias", "track"} {
		if strings.Contains(lower, program) {
			return ""
		}
	}
	return s
}

func parse(data []byte) (*media.Info, error) {
	var out output
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("ffprobe output: %w", err)
	}
	info := &media.Info{
		Format:   out.Format.Name,
		Duration: duration(out.Format.Duration),
		BitRate:  integer(out.Format.BitRate),
		Tags:     lowerKeys(out.Format.Tags),
	}
	for _, s := range out.Streams {
		tags := lowerKeys(s.Tags)
		st := media.Stream{
			Index: s.Index, Type: media.StreamType(s.Type), Codec: s.Codec,
			Profile: s.Profile, Level: max(s.Level, 0), BitRate: integer(s.BitRate),
			Language: language(tags["language"]), Title: title(tags),
			Default:         s.Disposition["default"] == 1,
			Forced:          s.Disposition["forced"] == 1,
			HearingImpaired: s.Disposition["hearing_impaired"] == 1,
		}
		switch st.Type {
		case media.VideoStream:
			st.Cover = s.Disposition["attached_pic"] == 1
			st.Width, st.Height, st.PixelFormat = s.Width, s.Height, s.PixFmt
			st.BitDepth = bitDepth(s.RawBits, s.PixFmt)
			st.FrameRate = ratio(s.FrameRate)
			switch s.Transfer {
			case "smpte2084":
				st.HDR = media.HDR10
			case "arib-std-b67":
				st.HDR = media.HLG
			}
			for _, side := range s.SideData {
				switch side.Type {
				case "Display Matrix":
					st.Rotation = clockwise(side.Rotation)
				case "DOVI configuration record":
					st.HDR = media.DolbyVision
				}
			}
		case media.AudioStream:
			st.Channels, st.SampleRate = s.Channels, int(integer(s.SampleRate))
			// Ogg keeps a file's tags on its audio stream.
			for k, v := range tags {
				if _, ok := info.Tags[k]; !ok && k != "language" {
					info.Tags[k] = v
				}
			}
		case media.SubtitleStream:
		default:
			continue // data and attachments, such as fonts
		}
		info.Streams = append(info.Streams, st)
	}
	return info, nil
}

func lowerKeys(tags map[string]string) map[string]string {
	lower := make(map[string]string, len(tags))
	// Sorted, so that "Title" and "TITLE" in one file give the same result
	// every time.
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		if v := cut(strings.TrimSpace(tags[k])); v != "" {
			lower[strings.ToLower(k)] = v
		}
	}
	return lower
}

// maxTag is how much is kept of a tag, in bytes. Some files have megabytes in
// one, and each list would have that in it.
const maxTag = 2000

func cut(s string) string {
	if len(s) <= maxTag {
		return s
	}
	return strings.ToValidUTF8(s[:maxTag], "") // it may end in the middle of a letter
}

func integer(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func duration(s string) time.Duration {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f > 0) || f > math.MaxInt64/float64(time.Second) {
		return 0
	}
	return time.Duration(f * float64(time.Second)).Round(time.Millisecond)
}

func ratio(s string) float64 {
	n, d, _ := strings.Cut(s, "/")
	num, den := integer(n), integer(d)
	if den == 0 {
		return 0
	}
	return math.Round(float64(num)/float64(den)*1000) / 1000
}

func language(s string) string {
	if s == "und" {
		return ""
	}
	return s
}

func bitDepth(raw, pixFmt string) int {
	if n := integer(raw); n > 0 {
		return int(n)
	}
	name := strings.TrimSuffix(strings.TrimSuffix(pixFmt, "le"), "be")
	for _, depth := range []int{10, 12, 14, 16} {
		if strings.HasSuffix(name, strconv.Itoa(depth)) && name != "nv16" {
			return depth
		}
	}
	if pixFmt == "" {
		return 0
	}
	return 8
}

// clockwise converts ffprobe's anticlockwise angle to 0, 90, 180 or 270.
func clockwise(anticlockwise float64) int {
	turns := int(math.Round(-anticlockwise/90)) % 4
	return (turns + 4) % 4 * 90
}

// creationTime returns the time a camera recorded in a video, which is in
// UTC, as local wall-clock time.
func creationTime(tags map[string]string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, tags["creation_time"])
	if err != nil || t.Year() < 1990 { // cameras with no clock set write 1904 or 1970
		return time.Time{}
	}
	if t = WallClock(t.Local()); t.Year() > 9999 { // which it can become with another time zone
		return time.Time{}
	}
	return t
}

// WallClock drops t's location, keeping what the clock on the wall showed.
func WallClock(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}
