package testmedia

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Sample is one generated file.
type Sample struct {
	Name string
	// Streams lists the expected tracks as "type/codec", in order.
	Streams []string
	// Broken files have no playable tracks; readers must report an error.
	Broken bool

	args   []string                   // ffmpeg arguments; {work} is the directory of source files
	from   string                     // for derive: the sample it is made from
	derive func(source []byte) []byte // makes the file without ffmpeg
	check  func(probe) error          // anything Streams doesn't cover
}

const (
	seconds = "2"
	picture = "testsrc2=size=320x180:rate=24:duration=" + seconds
	tone    = "sine=frequency=440:sample_rate=48000:duration=" + seconds
)

// av returns arguments for a test picture and tone, followed by more.
func av(more ...string) []string {
	return append([]string{"-f", "lavfi", "-i", picture, "-f", "lavfi", "-i", tone}, more...)
}

func audio(more ...string) []string {
	return append([]string{"-f", "lavfi", "-i", tone, "-ac", "2"}, more...)
}

// tagged returns arguments for a music file with tags and a cover.
func tagged(more ...string) []string {
	return append([]string{
		"-f", "lavfi", "-i", tone,
		"-f", "lavfi", "-i", "color=c=teal:size=300x300:duration=1:rate=1",
		"-map", "0:a", "-map", "1:v", "-frames:v", "1", "-ac", "2",
		"-disposition:v", "attached_pic",
		"-metadata", "title=Test Tone & Friends", "-metadata", "artist=Björk Example",
		"-metadata", "album=Samples", "-metadata", "track=1/2", "-metadata", "date=2026",
	}, more...)
}

var h264 = []string{"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p"}

// Samples covers the matrix in section 5 of docs/implementation-plan.md.
var Samples = []Sample{
	// Containers and codecs.
	{
		Name: "h264-aac.mp4", Streams: []string{"video/h264", "audio/aac"},
		args: av(join(h264, "-c:a", "aac", "-ac", "2", "-movflags", "+faststart")...),
	},
	{
		Name: "h264-ac3.mkv", Streams: []string{"video/h264", "audio/ac3"},
		args: av(join(h264, "-c:a", "ac3", "-ac", "6")...),
	},
	{
		Name: "h264-dts.mkv", Streams: []string{"video/h264", "audio/dts"},
		args: av(join(h264, "-c:a", "dca", "-strict", "-2", "-ac", "2")...),
	},
	{
		Name: "hevc-eac3.mkv", Streams: []string{"video/hevc", "audio/eac3"},
		args: av("-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "eac3", "-ac", "6"),
	},
	{
		// The index is at the end, which truncated.mp4 relies on.
		Name: "hevc-hdr10-aac.mp4", Streams: []string{"video/hevc", "audio/aac"},
		args: av("-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le", "-tag:v", "hvc1",
			"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc",
			"-x265-params", "hdr10=1:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:"+
				"master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400",
			"-c:a", "aac", "-ac", "2"),
		check: func(p probe) error {
			v := p.Streams[0]
			if v.PixFmt != "yuv420p10le" || v.ColorTransfer != "smpte2084" || v.ColorPrimaries != "bt2020" {
				return fmt.Errorf("not HDR10: %s, %s, %s", v.PixFmt, v.ColorTransfer, v.ColorPrimaries)
			}
			return nil
		},
	},
	{
		Name: "av1-opus.webm", Streams: []string{"video/av1", "audio/opus"},
		args: av("-c:v", "libsvtav1", "-preset", "10", "-pix_fmt", "yuv420p", "-c:a", "libopus", "-ac", "2"),
	},
	{
		Name: "mpeg2-ac3.ts", Streams: []string{"video/mpeg2video", "audio/ac3"},
		args: av("-c:v", "mpeg2video", "-pix_fmt", "yuv420p", "-c:a", "ac3", "-ac", "2"),
	},
	{
		Name: "mpeg4-mp3.avi", Streams: []string{"video/mpeg4", "audio/mp3"},
		args: av("-c:v", "mpeg4", "-pix_fmt", "yuv420p", "-c:a", "libmp3lame", "-ac", "2"),
	},

	{
		// The second one is higher, so that they can be told apart by ear.
		Name: "sounds.mp4", Streams: []string{"video/h264", "audio/aac", "audio/aac"},
		args: av(join([]string{"-f", "lavfi", "-i", strings.Replace(tone, "440", "880", 1), "-map", "0", "-map", "1", "-map", "2"}, join(h264, "-c:a", "aac", "-ac", "2",
			"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=ger", "-metadata:s:a:1", "handler_name=Deutsch",
			"-disposition:a:0", "default", "-disposition:a:1", "0")...)...),
	},

	// Music and photos.
	{Name: "tone.flac", Streams: []string{"audio/flac", "video/png"}, args: tagged("-c:a", "flac", "-c:v", "png")},
	{Name: "tone.mp3", Streams: []string{"audio/mp3", "video/png"}, args: tagged("-c:a", "libmp3lame", "-c:v", "png")},
	{Name: "tone.m4a", Streams: []string{"audio/aac"}, args: audio("-c:a", "aac")},
	{Name: "tone.opus", Streams: []string{"audio/opus"}, args: audio("-c:a", "libopus")},
	{
		Name: "photo.jpg", Streams: []string{"video/mjpeg"},
		args: []string{"-f", "lavfi", "-i", "testsrc2=size=1600x1200:duration=1:rate=1", "-frames:v", "1", "-update", "1", "-pix_fmt", "yuvj420p"},
	},
	{
		// Must be turned 90 degrees clockwise. Taken 2024-07-14 18:30:05.
		Name: "photo-turned.jpg", Streams: []string{"video/mjpeg"},
		from: "photo.jpg", derive: addEXIF,
	},
	{
		Name: "photo.png", Streams: []string{"video/png"},
		args: []string{"-f", "lavfi", "-i", "testsrc2=size=640x480:duration=1:rate=1", "-frames:v", "1", "-update", "1"},
	},

	// Subtitles.
	{
		Name: "subs-text.mkv", Streams: []string{"video/h264", "audio/aac", "subtitle/subrip", "subtitle/ass", "subtitle/subrip"},
		args: av(join([]string{"-i", "{work}/text.srt", "-i", "{work}/text.srt", "-i", "{work}/text.srt",
			"-map", "0", "-map", "1", "-map", "2", "-map", "3", "-map", "4"}, join(h264, "-c:a", "aac",
			"-c:s:0", "subrip", "-metadata:s:s:0", "language=eng",
			"-c:s:1", "ass", "-metadata:s:s:1", "language=fre", "-disposition:s:1", "forced",
			"-c:s:2", "subrip", "-metadata:s:s:2", "language=eng", "-disposition:s:2", "hearing_impaired")...)...),
		check: func(p probe) error {
			if p.Streams[3].Disposition["forced"] != 1 || p.Streams[4].Disposition["hearing_impaired"] != 1 {
				return errors.New("forced or hearing-impaired flag missing")
			}
			return nil
		},
	},
	{
		Name: "subs-pgs.mkv", Streams: []string{"video/h264", "audio/aac", "subtitle/hdmv_pgs_subtitle"},
		args: av(join([]string{"-i", "{work}/image.sup", "-map", "0", "-map", "1", "-map", "2"},
			join(h264, "-c:a", "aac", "-c:s", "copy")...)...),
	},
	{
		Name: "subs-vobsub.mkv", Streams: []string{"video/h264", "audio/aac", "subtitle/dvd_subtitle"},
		args: av(join([]string{"-fix_sub_duration", "-i", "{work}/image.sup", "-map", "0", "-map", "1", "-map", "2"},
			join(h264, "-c:a", "aac", "-c:s", "dvdsub")...)...),
	},
	{
		Name: "subs-dvb.ts", Streams: []string{"video/h264", "audio/aac", "subtitle/dvb_subtitle"},
		args: av(join([]string{"-fix_sub_duration", "-i", "{work}/image.sup", "-map", "0", "-map", "1", "-map", "2"},
			join(h264, "-c:a", "aac", "-c:s", "dvbsub")...)...),
	},

	// Awkward but valid.
	{
		Name: "rotated.mp4", Streams: []string{"video/h264", "audio/aac"},
		args: []string{"-f", "lavfi", "-i", tone, "-display_rotation", "90", "-i", "{work}/plain.mp4",
			"-map", "1:v", "-map", "0:a", "-c:v", "copy", "-c:a", "aac"},
		check: func(p probe) error {
			for _, side := range p.Streams[0].SideData {
				if math.Abs(side.Rotation) == 90 {
					return nil
				}
			}
			return errors.New("no rotation recorded")
		},
	},
	{
		// Every frame for the first second, then every third.
		Name: "vfr.mp4", Streams: []string{"video/h264", "audio/aac"},
		args: av(join(h264, "-vf", "select='lt(t,1)+not(mod(n,3))'", "-fps_mode", "vfr", "-c:a", "aac")...),
		check: func(p probe) error {
			if p.Streams[0].AvgFrameRate == "24/1" {
				return errors.New("frame rate is constant")
			}
			return nil
		},
	},
	{
		// Interrupted download: tracks are readable, but the data stops short.
		Name: "truncated.mkv", Streams: []string{"video/h264", "audio/dts"},
		from: "h264-dts.mkv", derive: firstHalf,
	},
	{
		// Looks like a video but reads another file. Players must refuse it.
		Name: "disguised-playlist.avi", Streams: []string{"video/mpeg2video", "audio/ac3"},
		from:   "mpeg2-ac3.ts",
		derive: func([]byte) []byte { return []byte("ffconcat version 1.0\nfile mpeg2-ac3.ts\n") },
		check: func(p probe) error {
			if p.Format.Name != "concat" {
				return fmt.Errorf("read as %q, so it no longer tests anything", p.Format.Name)
			}
			return nil
		},
	},

	// Unplayable.
	{Name: "truncated.mp4", Broken: true, from: "hevc-hdr10-aac.mp4", derive: firstHalf},
	{Name: "empty.mp4", Broken: true, derive: func([]byte) []byte { return nil }},
	{Name: "not-media.mkv", Broken: true, derive: func([]byte) []byte { return []byte("This is not a video.\n") }},
}

func firstHalf(b []byte) []byte { return b[:len(b)/2] }

// join returns a new slice, so shared argument lists are never modified.
func join(a []string, b ...string) []string {
	return append(append([]string(nil), a...), b...)
}
