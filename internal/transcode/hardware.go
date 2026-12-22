package transcode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// The encoders that the setting can name.
const (
	Auto     = "auto"
	Software = "software"
	NVENC    = "nvenc"
	QSV      = "qsv"
	VAAPI    = "vaapi"
)

// Encoders lists them.
var Encoders = []string{Auto, Software, NVENC, QSV, VAAPI}

// encoder is a way to use some hardware.
type encoder struct {
	name    string // for people
	codec   string
	setup   []string // before the input
	options []string
	format  string // what the filters have to end with
	// needsRate means that it wants a rate to aim for, and not only a limit.
	needsRate bool
}

// smallest is the size below which hardware isn't used. Many can't do it, and
// there's nothing to gain.
const smallest = 320 * 180

// candidates lists the encoders that could work, best first. Whether they do is
// another matter: ffmpeg knows encoders for hardware that isn't there.
func candidates(setting string) []*encoder {
	var all []*encoder
	want := func(name string) bool { return setting == Auto || setting == name }
	if want(NVENC) {
		all = append(all, &encoder{
			name: "NVENC", codec: "h264_nvenc", format: "yuv420p", needsRate: true,
			options: []string{"-preset", "p4", "-rc", "vbr", "-cq", "23", "-forced-idr", "1"},
		})
	}
	if want(QSV) {
		all = append(all, &encoder{
			name: "Quick Sync", codec: "h264_qsv", format: "nv12", needsRate: true,
			options: []string{"-preset", "faster", "-forced_idr", "1"},
		})
	}
	if want(VAAPI) {
		// One for each graphics card.
		nodes, _ := filepath.Glob("/dev/dri/renderD*")
		for _, node := range nodes {
			all = append(all, &encoder{
				name: "VAAPI (" + filepath.Base(node) + ")", codec: "h264_vaapi", format: "nv12,hwupload", needsRate: true,
				setup: []string{"-init_hw_device", "vaapi=va:" + node, "-filter_hw_device", "va"},
			})
		}
	}
	return all
}

const (
	proofFrames = 60
	proofTime   = 20 * time.Second
)

// prove finds out which encoders work, by using them.
func (m *Manager) prove(ctx context.Context) {
	if err := m.try(ctx, nil); err != nil && ctx.Err() == nil {
		m.Log.Warn("ffmpeg can't convert pictures in software, which needs libx264", "error", err)
	}
	toneMap := m.tryToneMap(ctx)
	if ctx.Err() != nil {
		return
	}
	if toneMap != nil {
		m.Log.Warn("ffmpeg can't convert HDR colours, so such films will look pale", "error", toneMap)
	}
	var good []*encoder
	names := []string{}
	for _, e := range m.candidates() {
		err := m.try(ctx, e)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.Log.Debug("a hardware encoder doesn't work here", "encoder", e.name, "error", err)
			continue
		}
		good = append(good, e)
		names = append(names, e.name)
	}
	m.Log.Info("checked how pictures can be converted", "hardware", names, "hdr", toneMap == nil)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.encoders, m.toneMap, m.proved = good, toneMap == nil, true
}

// try converts a short test film, and checks that the result looks like it.
func (m *Manager) try(ctx context.Context, e *encoder) error {
	ctx, cancel := context.WithTimeout(ctx, proofTime)
	defer cancel()
	const width, height = 640, 360
	film := []string{"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=24", width, height)}
	look := []string{"-vf", "scale=8:4:flags=area,format=rgb24", "-frames:v", fmt.Sprint(proofFrames), "-f", "rawvideo", "pipe:1"}

	args := []string{"-nostdin", "-v", "error"}
	if e != nil {
		args = append(args, e.setup...)
	}
	args = append(append(args, film...), encodeVideo(media.Stream{Width: width, Height: height}, &playback.Track{Width: width, Height: height, BitRate: 2_000_000}, e, false)...)
	made, err := ffmpeg.Run(ctx, 8<<20, m.FFmpeg, append(args, "-frames:v", fmt.Sprint(proofFrames), "-f", "mpegts", "pipe:1")...)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(m.Dir, jobPrefix+"proof-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(made); err != nil {
		return err
	}
	want, err := ffmpeg.Run(ctx, 1<<20, m.FFmpeg, append(append([]string{"-nostdin", "-v", "error"}, film...), look...)...)
	if err != nil {
		return err
	}
	got, err := ffmpeg.RunOn(ctx, file, 1<<20, m.FFmpeg, append(append([]string{"-nostdin", "-v", "error"}, ffmpeg.OpenInput(media.MPEGTS)...), look...)...)
	if err != nil {
		return err
	}
	if !near(got, want) {
		return errors.New("the result looks wrong")
	}
	return nil
}

func (m *Manager) tryToneMap(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, proofTime)
	defer cancel()
	from := media.Stream{Width: 64, Height: 64, HDR: media.HDR10}
	chain := "format=yuv420p10le"
	for _, f := range filters(from, &playback.Track{Width: 32, Height: 32, ToneMap: true}, true) {
		chain += "," + f
	}
	_, err := ffmpeg.Run(ctx, 1<<20, m.FFmpeg, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=gray:size=64x64",
		"-vf", chain+",format=yuv420p", "-frames:v", "1", "-f", "rawvideo", "pipe:1")
	return err
}

// choose picks the encoder for a job, leaving out those that failed it. It
// returns nil for software.
func (m *Manager) choose(plan playback.Decision, failed []*encoder) *encoder {
	if plan.Video == nil || plan.Video.Copy || plan.Video.Width*plan.Video.Height < smallest {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.encoders {
		if !slices.Contains(failed, e) {
			return e
		}
	}
	return nil
}

// distrust stops using an encoder until it has proved itself again.
func (m *Manager) distrust(e *encoder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.encoders = slices.DeleteFunc(slices.Clone(m.encoders), func(other *encoder) bool { return other == e })
	select {
	case m.recheck <- struct{}{}:
	default: // it will be anyway
	}
}

func (m *Manager) canToneMap() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.toneMap
}

// Hardware lists the encoders that work, best first. It isn't known until they
// have been tried.
func (m *Manager) Hardware() (names []string, known bool) {
	if m == nil {
		return nil, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.encoders {
		names = append(names, e.name)
	}
	return names, m.proved || m.MaxJobs == 0
}
