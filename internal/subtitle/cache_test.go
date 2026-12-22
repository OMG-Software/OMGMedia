package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func newCache(t *testing.T, dir string, limit int64, program string) *Cache {
	t.Helper()
	c, err := OpenCache(dir, limit, program, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	go func() { close(started); _ = c.Run(ctx); close(done) }()
	<-started
	t.Cleanup(func() {
		cancel()
		<-done
		if left, _ := filepath.Glob(filepath.Join(dir, unfinished+"*")); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	})
	return c
}

// patiently gives it time to start running.
func patiently[T any](t *testing.T, do func() (T, error)) (T, error) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; <-time.After(time.Millisecond) {
		v, err := do()
		if !errors.Is(err, ErrStopping) || time.Now().After(deadline) {
			return v, err
		}
	}
}

// packets returns when a stream's packets are, from the start of the film.
func packets(t *testing.T, file, stream string) (at []time.Duration) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-select_streams", stream,
		"-show_entries", "packet=pts_time:format=start_time", "-of", "json", file).Output()
	if err != nil {
		t.Fatal(err)
	}
	var found struct {
		Packets []struct {
			At float64 `json:"pts_time,string"`
		}
		Format struct {
			Start float64 `json:"start_time,string"`
		}
	}
	if err := json.Unmarshal(out, &found); err != nil {
		t.Fatal(err)
	}
	for _, p := range found.Packets {
		at = append(at, time.Duration((p.At-found.Format.Start)*float64(time.Second)))
	}
	return at
}

func TestTracksInFilms(t *testing.T) {
	root := testmedia.Dir(t)
	info, err := probe.Prober{Program: "ffprobe"}.Probe(t.Context(), filepath.Join(root, "subs-text.mkv"), media.Video)
	if err != nil {
		t.Fatal(err)
	}
	f := Film{Root: root, Path: "subs-text.mkv", Info: info}
	dir := t.TempDir()
	c := newCache(t, dir, 1<<20, "ffmpeg")
	tracks := media.Subtitles(info, nil)
	if len(tracks) != 3 || !tracks[1].Forced || !tracks[1].Styled() || !tracks[2].HearingImpaired {
		t.Fatalf("tracks are %+v", tracks)
	}
	for _, track := range tracks {
		cues, err := patiently(t, func() ([]Cue, error) { return c.All(t.Context(), f, track) })
		if err != nil {
			t.Fatal(track.ID, err)
		}
		// Older versions of ffmpeg make the sample start a little later, to fit
		// in what AAC has before its start. So ask when the lines are.
		at := packets(t, filepath.Join(root, "subs-text.mkv"), track.ID[1:])
		if len(cues) != 2 || len(at) != 2 {
			t.Fatalf("%s: %d lines and %d packets", track.ID, len(cues), len(at))
		}
		cues = slices.Clone(cues)
		for i, length := range []time.Duration{700 * time.Millisecond, 800 * time.Millisecond} {
			const near = 11 * time.Millisecond // ASS has hundredths
			if c := cues[i]; (c.Start-at[i]).Abs() > near || (c.End-c.Start-length).Abs() > near {
				t.Errorf("%s: line %d is at %v to %v, not at %v for %v", track.ID, i, c.Start, c.End, at[i], length)
			}
			cues[i].Start, cues[i].End = time.Duration(i)*time.Second, time.Duration(i+1)*time.Second
		}
		if got := list(cues); got != "0-1 FIRST LINE: <i>CAFÉ</i> & \"QUOTES\"\n1-2 SECOND LINE\n" {
			t.Errorf("%s: %s", track.ID, got)
		}
		if _, complete, err := c.Cues(t.Context(), f, track); !complete || err != nil {
			t.Errorf("%s: complete %v, %v", track.ID, complete, err)
		}
	}
	if text, err := c.Drawable(t.Context(), f, tracks[1]); err != nil || !strings.Contains(text, "[V4+ Styles]") {
		t.Errorf("to draw: %v\n%s", err, text)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("read the film more than once: %v", entries)
	}

	pictures, err := probe.Prober{Program: "ffprobe"}.Probe(t.Context(), filepath.Join(root, "subs-pgs.mkv"), media.Video)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.All(t.Context(), Film{root, "subs-pgs.mkv", pictures}, media.Subtitles(pictures, nil)[0]); !errors.Is(err, ErrPictures) {
		t.Errorf("pictures as text: %v", err)
	}
}

func TestFiles(t *testing.T) {
	root := t.TempDir()
	c, err := OpenCache(t.TempDir(), 1<<20, "ffmpeg", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	f := Film{Root: root, Path: "a.mkv", Info: &media.Info{Streams: []media.Stream{{Type: media.VideoStream, FrameRate: 25}}}}
	read := func(name, language string) (string, error) {
		cues, complete, err := c.Cues(t.Context(), f, media.Subtitle{ID: "s1", Codec: "subrip", Path: name, Language: language})
		if err == nil && !complete {
			t.Errorf("%s isn't complete", name)
		}
		return list(cues), err
	}
	for name, content := range map[string]string{
		"a.ru.srt": "1\r\n00:00:01,000 --> 00:00:02,000\r\n\xc3\xe4\xe5 \xf2\xfb \xe1\xfb\xeb?\r\n", "a.sub": "{25}{50}hi\n", "empty.srt": "",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := read("a.ru.srt", "ru"); got != "1-2 ГДЕ ТЫ БЫЛ?\n" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := read("a.sub", ""); got != "1-2 HI\n" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := read("empty.srt", ""); !errors.Is(err, ErrNothing) {
		t.Error(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.srt")
	if err := errors.Join(os.WriteFile(outside, []byte("00:00:01,000 --> 00:00:02,000\nsecret"), 0o600), os.Symlink(outside, filepath.Join(root, "link.srt"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link.srt", "../" + filepath.Base(filepath.Dir(outside)) + "/secret.srt", "none.srt", outside} {
		if _, err := read(name, ""); !errors.Is(err, stream.ErrGone) {
			t.Errorf("%s: %v", name, err)
		}
	}
	large, err := os.Create(filepath.Join(root, "large.srt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(large.Truncate(MaxFile+1), large.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := read("large.srt", ""); !errors.Is(err, ErrNothing) {
		t.Errorf("a very large file: %v", err)
	}
}

// slowly is a program that stands in for ffmpeg, and does what a shell script
// says. $out is the file it should write.
func slowly(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("ffmpeg is a shell script here")
	}
	path := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nfor out; do :; done\nout=${out#file:}\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func film(t *testing.T, root, name string) (Film, media.Subtitle) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
	info := &media.Info{Format: "matroska,webm", Streams: []media.Stream{{Index: 1, Type: media.SubtitleStream, Codec: "subrip"}}}
	return Film{root, name, info}, media.Subtitles(info, nil)[0]
}

func TestTracksAsTheyreFound(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	runs := filepath.Join(t.TempDir(), "runs")
	c := newCache(t, t.TempDir(), 1<<20, slowly(t, fmt.Sprintf(`
echo x >> '%s'
printf '1\n00:00:01,000 --> 00:00:02,000\none\n\n2\n00:00:03,000 --> 00:00:04,000\ntwo\n\n3\n00:0' > "$out"
while [ ! -e '%s' ]; do sleep 0.02; done
printf '0:05,000 --> 00:00:06,000\nthree\n' >> "$out"
`, runs, gate)))
	f, track := film(t, t.TempDir(), "a.mkv")
	type answer struct {
		cues     string
		complete bool
	}
	ask := func() (answer, error) {
		cues, complete, err := c.Cues(t.Context(), f, track)
		return answer{list(cues), complete}, err
	}
	until := func(want answer) {
		t.Helper()
		var got answer
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); <-time.After(5 * time.Millisecond) {
			var err error
			if got, err = patiently(t, ask); err != nil {
				t.Fatal(err)
			}
			if got == want {
				return
			}
		}
		t.Fatalf("got %+v, want %+v", got, want)
	}
	until(answer{"1-2 ONE\n", false})
	waited := make(chan error)
	go func() {
		cues, err := c.All(t.Context(), f, track)
		if err == nil && len(cues) != 3 {
			err = fmt.Errorf("got %d", len(cues))
		}
		waited <- err
	}()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err != nil {
		t.Error(err)
	}
	until(answer{"1-2 ONE\n3-4 TWO\n5-6 THREE\n", true})
	if data, _ := os.ReadFile(runs); string(data) != "x\n" {
		t.Errorf("ffmpeg ran %d times", len(data)/2)
	}
}

func TestDamagedFilmsAndLittleRoom(t *testing.T) {
	const cue = `printf '1\n00:00:01,000 --> 00:00:02,000\none\n' > "$out"` + "\n"
	root := t.TempDir()
	f, track := film(t, root, "a.mkv")

	c := newCache(t, t.TempDir(), 1<<20, slowly(t, cue+"echo damaged >&2; exit 1"))
	if cues, err := patiently(t, func() ([]Cue, error) { return c.All(t.Context(), f, track) }); err != nil || len(cues) != 1 {
		t.Errorf("a film that's damaged further on: %v, %v", cues, err)
	}
	runs := filepath.Join(t.TempDir(), "runs")
	c = newCache(t, t.TempDir(), 1<<20, slowly(t, "echo x >> '"+runs+"'; echo damaged >&2; exit 1"))
	for range 2 {
		if _, err := patiently(t, func() ([]Cue, error) { return c.All(t.Context(), f, track) }); err == nil || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("a damaged film: %v", err)
		}
	}
	if data, _ := os.ReadFile(runs); string(data) != "x\n" {
		t.Errorf("tried %d times in a row", len(data)/2)
	}

	dir := t.TempDir()
	c = newCache(t, dir, 100, slowly(t, cue)) // each takes 38 bytes
	for i := range 4 {
		f, track := film(t, root, fmt.Sprintf("%d.mkv", i))
		if _, err := patiently(t, func() ([]Cue, error) { return c.All(t.Context(), f, track) }); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("%d films are kept, want 2", len(left))
	}

	// Stopping ends whatever is running, and whoever waits for it.
	c, err := OpenCache(t.TempDir(), 100, slowly(t, "sleep 100"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	if _, err := patiently(t, func() (bool, error) { _, _, err := c.Cues(t.Context(), f, track); return true, err }); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	if _, err := c.All(t.Context(), f, track); !errors.Is(err, ErrStopping) {
		t.Errorf("once stopped: %v", err)
	}
}
