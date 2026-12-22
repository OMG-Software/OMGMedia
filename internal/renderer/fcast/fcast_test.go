package fcast

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/fakefcast"
	"github.com/OMG-Software/OMGMedia/internal/fcast"
	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/nearby"
	"github.com/OMG-Software/OMGMedia/internal/renderer/renderertest"
	"github.com/OMG-Software/OMGMedia/internal/testnet"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	ourAddress = "192.168.1.5"
	tvAddress  = "192.168.1.20"
	instance   = "FCast-Living room"
)

// home is a network with this server and a pretend receiver on it.
type home struct {
	*testing.T
	network  *testnet.Network
	tv       *fakefcast.Receiver
	registry renderer.Registry
	finder   *nearby.Finder
	config   Config
	items    int
}

// run runs a task until the test ends.
func run(t *testing.T, task func(context.Context) error) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- task(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// newHome must be called in a synctest bubble.
func newHome(t *testing.T, version int) *home {
	h := &home{T: t, network: testnet.New(t)}
	h.tv = h.addTV(tvAddress, version)
	h.network.Serve(t, ourAddress+":8200", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u8"):
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MAP:URI=\"start-0.mp4\"\n#EXTINF:4,\n0.m4s\n#EXT-X-ENDLIST\n")
		case strings.HasSuffix(r.URL.Path, ".srt"), strings.HasSuffix(r.URL.Path, ".vtt"):
			fmt.Fprint(w, "text from "+r.URL.Path)
		default:
			fmt.Fprint(w, "lasts "+r.URL.Query().Get("length"))
		}
	}))
	h.config = Config{Log: slog.New(slog.DiscardHandler), Dial: h.network.Dialer(ourAddress)}
	h.finder = NewFinder(h.config, &h.registry)
	run(t, h.finder.Run)
	return h
}

func (h *home) addTV(address string, version int) *fakefcast.Receiver {
	h.Helper()
	tv, err := fakefcast.New(fakefcast.Config{Version: version, HTTP: upnp.NewHTTPClient(h.network.Dialer(address)), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		h.Fatal(err)
	}
	l := h.network.Listen(net.JoinHostPort(address, fmt.Sprint(fcast.Port)))
	run(h.T, func(ctx context.Context) error { return tv.Serve(ctx, l) })
	return tv
}

// says is what a pretend receiver announces.
func says(tv *fakefcast.Receiver, from string) mdns.Instance {
	text := map[string]string{}
	for _, line := range tv.Text() {
		name, value, _ := strings.Cut(line, "=")
		text[strings.ToLower(name)] = value
	}
	return mdns.Instance{Name: instance, Port: fcast.Port, From: netip.MustParseAddr(from), Text: text}
}

func (h *home) announce(i mdns.Instance) {
	h.finder.Heard(i)
	synctest.Wait()
}

func (h *home) names() string {
	synctest.Wait()
	var all []string
	for _, i := range h.registry.List() {
		all = append(all, i.Name)
	}
	return strings.Join(all, ", ")
}

// find announces the device and returns it.
func (h *home) find() *Renderer {
	h.Helper()
	h.announce(says(h.tv, tvAddress))
	time.Sleep(3 * time.Second) // it may be slow
	list := h.registry.List()
	if len(list) != 1 {
		h.Fatal("the device wasn't found")
	}
	r, _ := h.registry.Get(list[0].ID)
	return r.(*Renderer)
}

func (h *home) Item(length time.Duration) renderer.Playable {
	h.items++
	return renderer.Playable{
		ID: fmt.Sprint(h.items), URL: fmt.Sprintf("http://%s:8200/cast/token-%d/media.mp4?length=%s", ourAddress, h.items, length),
		Kind: media.Video, Name: "a.mp4", Size: 6, Duration: length, Title: "Film",
		Info: &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: length, Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264", Width: 640, Height: 360}}},
	}
}

func (h *home) Unplug() { h.network.Unplug(tvAddress, true) }

type contractDevice struct {
	*home
	*fakefcast.Receiver
	r renderer.Renderer
}

func (d contractDevice) Renderer() renderer.Renderer { return d.r }

func TestContract(t *testing.T) {
	for _, version := range []int{3, 4} {
		for name, b := range map[string]fakefcast.Behaviour{
			"perfect":           {},
			"slow":              {Delay: 300 * time.Millisecond, StartDelay: 3 * time.Second},
			"pauses at the end": {PausesAtEnd: true},
		} {
			t.Run(fmt.Sprintf("version %d, %s", version, name), func(t *testing.T) {
				renderertest.Run(t, func(t *testing.T) renderertest.Device {
					h := newHome(t, version)
					h.tv.Behave(b)
					return contractDevice{h, h.tv, h.find()}
				})
			})
		}
	}
}

// TestVersion2 does what the oldest receivers can. They can't say that another
// app has taken over.
func TestVersion2(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t, 2)
		r := h.find()
		w := watch(t, r)
		item := h.Item(time.Hour)
		do(t, r.Load(t.Context(), item), r.Play(t.Context()))
		w.until("it to play", func(s renderer.State) bool { return s.Status == renderer.Playing && s.Duration == time.Hour })
		do(t, r.Seek(t.Context(), 30*time.Minute), r.Pause(t.Context()))
		time.Sleep(5 * time.Minute) // a paused one says nothing, and that's no reason to think that it has stopped
		if s := w.until("a pause", func(renderer.State) bool { return true }); s.Status != renderer.Paused || s.Position != 30*time.Minute {
			t.Errorf("then it's %+v", s)
		}
		h.tv.HangUp()
		time.Sleep(time.Minute)
		if s := w.until("a pause", func(renderer.State) bool { return true }); s.Status != renderer.Paused {
			t.Errorf("after a lost connection it's %+v", s)
		}
		do(t, r.Play(t.Context()), r.SetVolume(t.Context(), 30))
		w.until("it to play", func(s renderer.State) bool { return s.Status == renderer.Playing && s.Volume == 30 })
		h.tv.PressStop()
		w.until("the end", func(s renderer.State) bool { return s.Status == renderer.Stopped })
	})
}

type watching struct {
	*testing.T
	states <-chan renderer.State
}

func watch(t *testing.T, r *Renderer) *watching {
	t.Helper()
	states, err := r.Watch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return &watching{t, states}
}

func (w *watching) until(what string, passes func(renderer.State) bool) renderer.State {
	w.Helper()
	var last renderer.State
	for limit := time.After(20 * time.Second); ; {
		select {
		case s, ok := <-w.states:
			if !ok {
				w.Fatalf("lost the device while waiting for %s", what)
			}
			if last = s; passes(s) {
				return s
			}
		case <-limit:
			w.Fatalf("waited for %s, but the last state was %+v", what, last)
		}
	}
}

func do(t *testing.T, all ...error) {
	t.Helper()
	for _, err := range all {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestDevicesComeAndGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t, 4)
		expect := func(what, want string) {
			t.Helper()
			if got := h.names(); got != want {
				t.Errorf("%s: the list is %q, want %q", what, got, want)
			}
		}
		keyless := says(h.tv, tvAddress)
		keyless.Text = map[string]string{"v": "4", "fp": "AAAA"}
		h.announce(keyless)
		expect("without a proper key", "")
		h.announce(says(h.tv, "192.168.1.66"))
		expect("nothing at that address", "")
		time.Sleep(nearby.AgainAfter)
		h.announce(says(h.tv, tvAddress))
		expect("announced", "Living room")
		info := h.registry.List()[0]
		if info.Kind != renderer.FCast || !strings.HasPrefix(info.ID, "fcast:") || info.Model != "FCast receiver" || info.Addr != netip.MustParseAddr(tvAddress) || info.SoundOnly {
			t.Errorf("info is %+v", info)
		}
		h.announce(mdns.Instance{Name: instance, From: netip.MustParseAddr("192.168.1.66"), Gone: true})
		expect("a goodbye from someone else", "Living room")
		h.announce(mdns.Instance{Name: instance, From: netip.MustParseAddr(tvAddress), Gone: true})
		expect("goodbye", "")
		time.Sleep(nearby.AgainAfter)
		h.announce(says(h.tv, tvAddress))
		expect("back", "Living room")
		time.Sleep(time.Hour)
		expect("an hour later", "Living room")
		h.tv.Behave(fakefcast.Behaviour{WrongKey: true})
		time.Sleep(nearby.UnheardFor + 2*nearby.CheckInterval + 2*nearby.CheckTimeout)
		expect("with another key", "")
	})
}

// TestImpostors checks that nobody takes the place of a receiver that's still
// there, and that one that has started again is found with its new key.
func TestImpostors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t, 4)
		before := h.find()
		current := func() *Renderer {
			time.Sleep(2 * nearby.CheckTimeout)
			r, _ := h.registry.Get(before.Info().ID)
			now, _ := r.(*Renderer)
			return now
		}
		other := h.addTV("192.168.1.66", 4)
		time.Sleep(nearby.AgainAfter)
		h.announce(says(other, "192.168.1.66"))
		if current() != before {
			t.Error("an impostor replaced a device")
		}
		// The same, but without encryption.
		weaker := says(h.tv, tvAddress)
		weaker.Text = map[string]string{"version": "3"}
		h.announce(weaker)
		if current() != before {
			t.Error("a device was talked into an older version")
		}
		h.Unplug()
		h.announce(says(other, "192.168.1.66"))
		if now := current(); now == nil || now == before || now.key() == before.key() {
			t.Error("a device that has started again wasn't found")
		}
	})
}

func TestAbout(t *testing.T) {
	from := netip.MustParseAddr(tvAddress)
	for name, tt := range map[string]struct {
		text        map[string]string
		instance    string
		show, model string
	}{
		"for computers, older": {map[string]string{"version": "3", "appname": "FCast Receiver", "appversion": "2.2.4"}, "Desk", "Desk", "FCast Receiver"},
		"Android's":            {map[string]string{"version": "3", "appname": "2.1.5"}, "FCast-Maker-Model", "Maker-Model", "FCast receiver"},
		"a strange name":       {nil, "FCast-\x1b[31mDesk\n\xff" + strings.Repeat("é", 200), "[31mDesk" + strings.Repeat("é", 92), "FCast receiver"},
		"without a name":       {nil, "FCast-", "Unnamed device", "FCast receiver"},
	} {
		d, ok := about(mdns.Instance{Name: tt.instance, Port: 1, From: from, Text: tt.text})
		if !ok || d.Info.Name != tt.show || d.Info.Model != tt.model || d.Key != "" || d.At != netip.AddrPortFrom(from, 1) {
			t.Errorf("%s: %+v, %t", name, d, ok)
		}
	}
	a, _ := about(mdns.Instance{Name: "a", From: from})
	b, _ := about(mdns.Instance{Name: "b", From: from})
	if a.Info.ID == b.Info.ID {
		t.Error("two devices have the same ID")
	}
}

func TestRefusing(t *testing.T) {
	load := func(ctx context.Context, r *Renderer, item renderer.Playable) error { return r.Load(ctx, item) }
	for name, tt := range map[string]struct {
		version int
		b       fakefcast.Behaviour
		do      func(context.Context, *Renderer, renderer.Playable) error
		want    string // "" if it's not a refusal
	}{
		"can't play, version 4": {4, fakefcast.Behaviour{CantPlay: true}, load, "it can't play this (it can't play this format)"},
		"can't play, version 3": {3, fakefcast.Behaviour{CantPlay: true}, load, "it can't play this (Failed to play)"},
		"no answer, version 4":  {4, fakefcast.Behaviour{Silent: true}, load, ""},
		"no answer, version 3":  {3, fakefcast.Behaviour{Silent: true}, load, ""},
		"another key":           {4, fakefcast.Behaviour{WrongKey: true}, load, ""},
		"an older version":      {4, fakefcast.Behaviour{Older: true}, load, ""},
		"nothing to pause":      {4, fakefcast.Behaviour{}, func(ctx context.Context, r *Renderer, _ renderer.Playable) error { return r.Pause(ctx) }, "it has nothing to play"},
		"nothing to seek in":    {3, fakefcast.Behaviour{}, func(ctx context.Context, r *Renderer, _ renderer.Playable) error { return r.Seek(ctx, 0) }, "it has nothing to play"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHome(t, tt.version)
				r := h.find()
				h.tv.Behave(tt.b)
				start := time.Now()
				err := tt.do(t.Context(), r, h.Item(time.Hour))
				if err == nil || renderer.Refused(err) != (tt.want != "") || (tt.want != "" && err.Error() != "the device refused: "+tt.want) {
					t.Errorf("got %v", err)
				}
				if took := time.Since(start); took > 30*time.Second {
					t.Errorf("it took %s", took)
				}
			})
		})
	}
}

// TestSending checks what a receiver gets, and that no connection is left when
// nobody watches.
func TestSending(t *testing.T) {
	for _, version := range []int{3, 4} {
		synctest.Test(t, func(t *testing.T) {
			h := newHome(t, version)
			r := h.find()
			do(t, r.SetVolume(t.Context(), 40))
			item := h.Item(4 * time.Second)
			const folder = "http://192.168.1.5:8200/cast/x/"
			item.Plan, item.URL, item.Subtitles, item.WebVTT = &playback.Decision{Container: media.HLS}, folder+"index.m3u8", folder+"subtitles.srt", folder+"subtitles.vtt"
			do(t, r.Load(t.Context(), item))
			synctest.Wait()
			s := h.tv.Status()
			if s.URI != item.URL || s.Type != "application/vnd.apple.mpegurl" || s.Start != 0.001 || s.Title != "Film" || s.Volume != 40 || !slices.Equal(s.Fetches, []int{200}) {
				t.Errorf("version %d got %+v", version, s)
			}
			want := ""
			if version == 4 {
				want = "text from /cast/x/subtitles.srt"
			}
			if s.Subtitles != want {
				t.Errorf("version %d shows %q", version, s.Subtitles)
			}
			do(t, r.Stop(t.Context()), r.Stop(t.Context()))
			synctest.Wait()
			if s := h.tv.Status(); s.State != "IDLE" || s.Clients != 0 || s.Calls[len(s.Calls)-1] != "stop" || slices.Index(s.Calls, "stop") != len(s.Calls)-1 {
				t.Errorf("after stopping: %+v", s)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.conn != nil || r.users != 0 {
				t.Errorf("%d still use the connection", r.users)
			}
		})
	}
}

// TestSubtitlesTurnedDown checks that a film plays on without them.
func TestSubtitlesTurnedDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t, 4)
		r := h.find()
		h.tv.Behave(fakefcast.Behaviour{NoSubtitles: true})
		w := watch(t, r)
		item := h.Item(time.Hour)
		item.Subtitles = "http://192.168.1.5:8200/cast/x/subtitles.srt"
		do(t, r.Load(t.Context(), item))
		time.Sleep(time.Minute)
		if s := w.until("news", func(renderer.State) bool { return true }); s.Status != renderer.Playing {
			t.Errorf("then it's %+v", s)
		}
	})
}

// TestMuting checks what we make of it, as there's only the volume.
func TestMuting(t *testing.T) {
	for _, version := range []int{2, 3, 4} {
		t.Run(fmt.Sprint("version ", version), func(t *testing.T) { testMuting(t, version) })
	}
}

func testMuting(t *testing.T, version int) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t, version)
		r := h.find()
		w := watch(t, r)
		do(t, r.Load(t.Context(), h.Item(time.Hour)), r.SetVolume(t.Context(), 60), r.SetMute(t.Context(), true))
		if v := h.tv.Status().Volume; v != 0 {
			t.Errorf("the volume is %d when it's muted", v)
		}
		// The next one stays silent, too.
		do(t, r.Load(t.Context(), h.Item(time.Hour)))
		time.Sleep(time.Minute)
		if s := w.until("news", func(renderer.State) bool { return true }); !s.Muted || s.Volume != 60 || h.tv.Status().Volume != 0 {
			t.Errorf("then it's %+v", s)
		}
		do(t, r.SetMute(t.Context(), false))
		if v := h.tv.Status().Volume; v != 60 {
			t.Errorf("the volume is %d when it's no longer muted", v)
		}
	})
}

func TestLostConnection(t *testing.T) {
	for _, version := range []int{3, 4} {
		synctest.Test(t, func(t *testing.T) {
			h := newHome(t, version)
			r := h.find()
			w := watch(t, r)
			do(t, r.Load(t.Context(), h.Item(time.Hour)))
			// A short break changes nothing.
			h.tv.HangUp()
			time.Sleep(10 * time.Second)
			if s := w.until("news", func(renderer.State) bool { return true }); s.Status != renderer.Playing || s.Foreign || s.Position < 8*time.Second {
				t.Errorf("version %d: after a break it's %+v", version, s)
			}
			// Someone stops it when we can't hear that.
			do(t, r.Pause(t.Context()))
			h.network.Unplug(tvAddress, true)
			h.tv.PressStop()
			time.Sleep(3 * time.Second)
			h.network.Unplug(tvAddress, false)
			w.until("it to have stopped", func(s renderer.State) bool { return s.Status == renderer.Stopped && !s.Foreign })
			// The same, but with something else then.
			do(t, r.Load(t.Context(), h.Item(time.Hour)))
			h.network.Unplug(tvAddress, true)
			h.tv.TakeOver()
			time.Sleep(3 * time.Second)
			h.network.Unplug(tvAddress, false)
			w.until("another app", func(s renderer.State) bool { return s.Foreign })
		})
	}
}

func TestStoppingLeavesOthersAlone(t *testing.T) {
	for _, version := range []int{3, 4} {
		synctest.Test(t, func(t *testing.T) {
			h := newHome(t, version)
			r := h.find()
			w := watch(t, r)
			do(t, r.Load(t.Context(), h.Item(time.Hour)))
			h.tv.TakeOver()
			w.until("another app", func(s renderer.State) bool { return s.Foreign })
			do(t, r.Stop(t.Context()))
			if err := r.Pause(t.Context()); !renderer.Refused(err) {
				t.Errorf("pausing gave %v", err)
			}
			if s := h.tv.Status(); s.State != "PLAYING" || slices.Contains(s.Calls, "stop") || slices.Contains(s.Calls, "pause") {
				t.Errorf("version %d: %+v", version, s)
			}
		})
	}
}

func TestCapabilities(t *testing.T) {
	for version, want := range map[int]playback.TextSupport{3: playback.TextHidden, 4: playback.TextMaybe} {
		synctest.Test(t, func(t *testing.T) {
			h := newHome(t, version)
			r := h.find()
			caps, err := r.Capabilities(t.Context())
			if err != nil || caps.Subtitles != want {
				t.Errorf("version %d: %+v, %v", version, caps, err)
			}
			plays := func(container string) bool {
				return slices.ContainsFunc(caps.Containers, func(c playback.ContainerSupport) bool { return c.Name == container })
			}
			if !plays(media.MP4) || !plays(media.HLS) || !plays("flac") || plays(media.Matroska) != (version == 4) || plays(media.MPEGTS) {
				t.Errorf("version %d plays %+v", version, caps.Containers)
			}
			h.Unplug()
			if _, err := r.Capabilities(t.Context()); err != nil {
				t.Errorf("version %d has forgotten: %v", version, err)
			}
		})
	}
	c := capabilities(&fcast.Media{Containers: []string{"mp4", "wav"}, Video: []string{"h265"}, Audio: []string{"aac", "pcm", "mp3"}, HDR: []string{"hdr10+", "hdr10"}, Subtitles: []string{"ass"}, Beside: true})
	want := playback.Capabilities{
		Containers: []playback.ContainerSupport{
			{Name: media.MP4, Video: []string{"hevc"}, Audio: []string{"aac", "mp3"}}, {Name: "wav", Audio: []string{"pcm_s16le", "pcm_s24le"}},
			{Name: media.MP3, Audio: []string{"mp3"}}, {Name: media.ADTS, Audio: []string{"aac"}},
		},
		Video: map[string]playback.VideoLimits{"h264": {BitDepth: 8}}, HDR: []string{media.HDR10},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

// TestProfile checks that a profile corrects what's expected of a receiver, but
// can't have it do what the protocol can't.
func TestProfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "more.toml"), []byte("name = 'More'\n[subtitles]\nshown = 'yes'\n[[plays]]\ncontainer = 'mkv'\nvideo = ['hevc']\naudio = ['aac']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := device.LoadProfiles(dir, slog.New(slog.DiscardHandler))
	if problems := all.Problems(); len(problems) > 0 {
		t.Fatal(problems)
	}
	r := newRenderer(Config{Profile: func(renderer.Info) *device.Profile { return all.Get("more") }}, nearby.Device{})
	caps, err := r.Capabilities(t.Context())
	if err != nil || len(caps.Containers) != 1 || caps.Containers[0].Name != media.Matroska || caps.Subtitles != playback.TextHidden {
		t.Errorf("got %+v, %v", caps, err)
	}
}

// FuzzNews feeds a renderer whatever a receiver could say, in any order.
func FuzzNews(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13})
	f.Fuzz(func(t *testing.T, all []byte) {
		r := newRenderer(Config{Log: slog.New(slog.DiscardHandler)}, nearby.Device{})
		r.loaded = renderer.Playable{ID: "1", URL: "ours"}
		for i, b := range all {
			at := time.Duration(b) * time.Minute
			switch b % 9 {
			case 0:
				r.hear(fcast.Volume{Level: float64(b) / 255})
			case 1:
				r.hear(fcast.Given{URL: []string{"ours", "", "theirs"}[i%3]})
			case 2:
				r.hear(fcast.Stopped{})
			case 3:
				r.hear(fcast.Finished{URL: "ours"})
			case 4:
				r.hear(fcast.Failed{What: fcast.Subject(i % 3), Reason: "/cast/secret"})
			case 5:
				r.over, r.foreign, r.failed = false, false, ""
			default:
				r.hear(fcast.Playback{State: fcast.State(b % 6), Timed: i%2 == 0, Position: at, Duration: at / 2, Speed: float64(b % 17)})
			}
			s := r.now()
			if s.Position < 0 || (s.Duration > 0 && s.Position > s.Duration) || s.Volume < 0 || s.Volume > 100 || s.Status == "" || strings.Contains(r.failed, "secret") {
				t.Fatalf("after %v: %+v", all[:i+1], s)
			}
		}
	})
}
