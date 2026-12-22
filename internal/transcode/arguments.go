package transcode

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// arguments returns what to tell ffmpeg, to convert a film from start on. When
// it carries on from another process, offset is how much that one made.
func arguments(info *media.Info, plan playback.Decision, start, offset time.Duration, e *encoder, toneMap bool) []string {
	var args []string
	if e != nil {
		args = append(args, e.setup...)
	}
	copied := plan.Video != nil && plan.Video.Copy
	if copied && start > 0 {
		// Times are rounded, and it would leave out a whole picture that seems
		// to come a moment too early.
		start -= time.Millisecond
	}
	if start > 0 {
		args = append(args, "-ss", seconds(start))
	}
	args = append(args, "-fflags", "+genpts") // AVI files have hardly any times
	args = append(args, ffmpeg.OpenInput(info.Format)...)

	if v := plan.Video; v != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(v.Index))
		if v.Copy {
			args = append(args, "-c:v", "copy")
			if v.Codec == "hevc" && (plan.Container == media.HLS || plan.Container == media.MP4) {
				args = append(args, "-tag:v", "hvc1") // the only kind that Apple plays
			}
		} else {
			args = append(args, encodeVideo(source(info, v.Index), v, e, toneMap)...)
		}
	}
	if a := plan.Audio; a != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(a.Index))
		if a.Copy {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, encodeAudio(a)...)
		}
	}
	if start > 0 {
		// Otherwise what's copied would start sooner than what isn't.
		args = append(args, "-copypriorss", "0")
	}
	// Nothing else from the file goes to a device: no names, chapters or
	// pictures.
	args = append(args, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1")

	if offset > 0 {
		args = append(args, "-output_ts_offset", seconds(offset))
	}
	const fragments = "+frag_keyframe+empty_moov+default_base_moof+delay_moov"
	switch plan.Container {
	case media.HLS:
		// No edit lists, as players differ in what they make of them. So the
		// times themselves have to be right: they start at 0, and sound and
		// picture keep their distance.
		args = append(args, "-use_editlist", "0", "-avoid_negative_ts", "make_non_negative",
			"-movflags", fragments+"+frag_discont", "-frag_duration", "1000000", "-f", "mp4")
	case media.MP4:
		args = append(args, "-movflags", fragments, "-frag_duration", "1000000", "-f", "mp4")
	case media.MP3:
		args = append(args, "-write_xing", "0", "-id3v2_version", "0", "-f", "mp3") // it can't go back to fill them in
	case media.ADTS:
		args = append(args, "-f", "adts")
	case media.Matroska:
		args = append(args, "-f", "matroska")
	default:
		args = append(args, "-f", "mpegts")
	}
	return append(args, "pipe:1")
}

func source(info *media.Info, index int) media.Stream {
	for _, s := range info.Streams {
		if s.Index == index {
			return s
		}
	}
	return media.Stream{}
}

// keyframes makes a whole picture every two seconds, so that segments can be
// short.
var keyframes = []string{"-force_key_frames", "expr:if(isnan(prev_forced_t),1,gte(t,prev_forced_t+2))"}

func encodeVideo(from media.Stream, v *playback.Track, e *encoder, toneMap bool) []string {
	codec, format := []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "21"}, "yuv420p"
	if e != nil {
		codec, format = append([]string{"-c:v", e.codec}, e.options...), e.format
	}
	args := append([]string{"-vf", strings.Join(append(filters(from, v, toneMap), "format="+format), ",")}, codec...)
	rate := strconv.FormatInt(v.BitRate, 10)
	if e != nil && e.needsRate {
		args = append(args, "-b:v", rate)
	}
	args = append(args, "-maxrate", rate, "-bufsize", strconv.FormatInt(2*v.BitRate, 10), "-profile:v", "high")
	return append(args, keyframes...)
}

// filters turns the picture into what's wanted. ffmpeg has turned it the right
// way up before this.
func filters(from media.Stream, v *playback.Track, toneMap bool) []string {
	list := []string{"bwdif=mode=send_frame:deint=interlaced"} // leaves other films alone
	if v.FrameRate > 0 {
		list = append(list, fmt.Sprintf("fps=%.6g", v.FrameRate))
	}
	width, height := from.Width, from.Height
	if from.Rotation%180 != 0 {
		width, height = height, width
	}
	resize := v.Width != width || v.Height != height
	if v.ToneMap && toneMap {
		// The colours may not be labelled in the file, so say what they are.
		transfer := "smpte2084"
		if from.HDR == media.HLG {
			transfer = "arib-std-b67"
		}
		first := "zscale="
		if resize { // first, as the rest takes long
			first += fmt.Sprintf("w=%d:h=%d:", v.Width, v.Height)
		}
		return append(list,
			first+"tin="+transfer+":pin=bt2020:min=bt2020nc:rin=tv:p=bt2020:m=bt2020nc:t=linear:npl=100", "format=gbrpf32le", "zscale=p=bt709",
			"tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
	}
	if resize {
		list = append(list, fmt.Sprintf("scale=%d:%d", v.Width, v.Height))
	}
	return list
}

func encodeAudio(a *playback.Track) []string {
	codec := a.Codec
	if codec == "mp3" {
		codec = "libmp3lame"
	}
	// Fill gaps, or everything after one would come too early.
	args := []string{"-af", "aresample=async=1", "-c:a", codec, "-b:a", strconv.FormatInt(a.BitRate, 10), "-ac", strconv.Itoa(a.Channels)}
	if a.SampleRate > 0 {
		args = append(args, "-ar", strconv.Itoa(a.SampleRate))
	}
	return args
}

// near reports whether two pictures look alike, given the same few points of
// each.
func near(a, b []byte) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	sum := 0.0
	for i := range a {
		sum += math.Abs(float64(a[i]) - float64(b[i]))
	}
	return sum/float64(len(a)) < 12
}
