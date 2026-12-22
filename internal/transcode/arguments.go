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
		if track := plan.Drawn(); track == nil || track.Text() { // or else it's named in the filters
			args = append(args, "-map", "0:"+strconv.Itoa(v.Index))
		}
		if v.Copy {
			args = append(args, "-c:v", "copy")
			if v.Codec == "hevc" && (plan.Container == media.HLS || plan.Container == media.MP4) {
				args = append(args, "-tag:v", "hvc1") // the only kind that Apple plays
			}
		} else {
			args = append(args, encodeVideo(source(info, v.Index), v, e, toneMap, plan.Drawn(), start)...)
		}
	}
	if a := plan.Audio; a != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(a.Index))
		if a.Copy {
			args = append(args, "-c:a", "copy")
			if a.Codec == "aac" && (plan.Container == media.HLS || plan.Container == media.MP4) {
				// In MPEG-TS, every piece of sound describes itself, which MP4 can't
				// have. ffmpeg sees to that by itself, but not for these fragments.
				args = append(args, "-bsf:a", "aac_adtstoasc")
			}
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

// encodeVideo converts a picture, and draws a track of subtitles onto it, if
// there is one. start is the place in the film where it begins.
func encodeVideo(from media.Stream, v *playback.Track, e *encoder, toneMap bool, track *media.Subtitle, start time.Duration) []string {
	codec, format := []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "21"}, "yuv420p"
	if e != nil {
		codec, format = append([]string{"-c:v", e.codec}, e.options...), e.format
	}
	chain := filters(from, v, toneMap)
	var args []string
	switch {
	case track == nil:
		args = []string{"-vf", strings.Join(append(chain, "format="+format), ",")}
	case track.Text():
		chain = append(chain, drawText(start)...)
		args = []string{"-vf", strings.Join(append(chain, "format="+format), ",")}
	default:
		args = []string{"-filter_complex", drawPictures(from, v, track.Index, chain) + ",format=" + format + "[out]", "-map", "[out]"}
	}
	args = append(args, codec...)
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

// drawText draws the subtitles in ffmpeg.OtherFile. Their times are those of
// the whole film, and those of the pictures count from start.
func drawText(start time.Duration) []string {
	draw := "ass=filename=" + ffmpeg.OtherFile
	if start <= 0 {
		return []string{draw}
	}
	// Rounded, or taking it off again could give another time than before.
	shift := "round(" + seconds(start) + "/TB)"
	return []string{"setpts=PTS+" + shift, draw, "setpts=PTS-" + shift}
}

// drawPictures puts a track of pictures on top of the film.
func drawPictures(from media.Stream, v *playback.Track, track int, chain []string) string {
	// They're made for a screen of some size. If that's the size of the film's
	// own picture, it's stretched along with it. Otherwise it keeps its shape,
	// as when black bars were cut off the film but not off the subtitles.
	same := fmt.Sprintf("eq(iw,%d)*eq(ih,%d)", from.Width, from.Height)
	return fmt.Sprintf("[0:%d]%s[film];[0:%d]scale=w='if(%s,%d,min(%d,iw*%d/ih))':h='if(%s,%d,min(%d,ih*%d/iw))'[text];"+
		"[film][text]overlay=x=(W-w)/2:y=H-h:eof_action=pass",
		v.Index, strings.Join(chain, ","), track, same, v.Width, v.Width, v.Height, same, v.Height, v.Height, v.Width)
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
