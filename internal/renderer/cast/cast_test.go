package cast

import (
	"context"
	"encoding/json"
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
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/castv2"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/fakecast"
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
	tvID       = "00112233445566778899aabbccddeeff"
	instance   = "Chromecast-" + tvID
)

// home is a network with this server and a pretend Chromecast on it.
type home struct {
	*testing.T
	network  *testnet.Network
	tv       *fakecast.Device
	registry renderer.Registry
	finder   *nearby.Finder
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
func newHome(t *testing.T) *home {
	h := &home{T: t, network: testnet.New(t)}
	log := slog.New(slog.DiscardHandler)
	h.tv = h.addTV(tvAddress + ":8009")
	h.network.Serve(t, ourAddress+":8200", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u8"):
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MAP:URI=\"start-0.mp4\"\n#EXTINF:4,\n0.m4s\n")
		case strings.HasSuffix(r.URL.Path, ".vtt"):
			fmt.Fprint(w, "WEBVTT\n")
		default:
			fmt.Fprint(w, "a film")
		}
	}))
	h.finder = NewFinder(Config{Log: log, Dial: h.network.Dialer(ourAddress)}, &h.registry)
	run(t, h.finder.Run)
	return h
}

func (h *home) addTV(address string) *fakecast.Device {
	at := netip.MustParseAddrPort(address)
	tv := fakecast.New(fakecast.Config{HTTP: upnp.NewHTTPClient(h.network.Dialer(at.Addr().String())), Log: slog.New(slog.DiscardHandler)})
	l := h.network.Listen(address)
	run(h.T, func(ctx context.Context) error { return tv.Serve(ctx, l) })
	return tv
}

// about is what the pretend device says about itself.
func about(from string) mdns.Instance {
	return mdns.Instance{Name: instance, Port: 8009, From: netip.MustParseAddr(from), Text: map[string]string{"id": tvID, "fn": "Living room", "md": "Chromecast", "ca": "4101"}}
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
	h.announce(about(tvAddress))
	time.Sleep(3 * time.Second) // it may be slow
	r, ok := h.registry.Get("cast:" + tvID)
	if !ok {
		h.Fatal("the device wasn't found")
	}
	return r.(*Renderer)
}

func (h *home) Item(length time.Duration) renderer.Playable {
	h.items++
	return renderer.Playable{
		ID: fmt.Sprint(h.items), URL: fmt.Sprintf("http://%s:8200/cast/token-%d/media.mp4", ourAddress, h.items),
		Kind: media.Video, Name: "a.mp4", Size: 6, Duration: length, Title: "Film",
		Info: &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: length, Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264", Width: 640, Height: 360}}},
	}
}

func (h *home) Unplug() { h.network.Unplug(tvAddress, true) }

type contractDevice struct {
	*home
	*fakecast.Device
	r renderer.Renderer
}

func (d contractDevice) Renderer() renderer.Renderer { return d.r }

// sharedPlayer is a device where the other app is the same one.
type sharedPlayer struct{ contractDevice }

func (d sharedPlayer) TakeOver() { d.Device.TakeOverPlayer() }

func TestContract(t *testing.T) {
	for name, b := range map[string]fakecast.Behaviour{
		"perfect":             {},
		"slow":                {Delay: 300 * time.Millisecond, StartDelay: 3 * time.Second, LaunchDelay: 2 * time.Second},
		"says little":         {Taciturn: true},
		"calls things others": {Other: true},
	} {
		t.Run(name, func(t *testing.T) {
			renderertest.Run(t, func(t *testing.T) renderertest.Device {
				h := newHome(t)
				h.tv.Behave(b)
				return contractDevice{h, h.tv, h.find()}
			})
		})
	}
	t.Run("another app that's the same", func(t *testing.T) {
		renderertest.Run(t, func(t *testing.T) renderertest.Device {
			h := newHome(t)
			return sharedPlayer{contractDevice{h, h.tv, h.find()}}
		})
	})
}

func TestDevicesComeAndGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		expect := func(what, want string) {
			t.Helper()
			if got := h.names(); got != want {
				t.Errorf("%s: the list is %q, want %q", what, got, want)
			}
		}
		goodbye := func(from string) {
			h.announce(mdns.Instance{Name: instance, From: netip.MustParseAddr(from), Gone: true})
		}
		nameless := about(tvAddress)
		nameless.Text = map[string]string{"fn": "Living room"}
		h.announce(nameless)
		expect("without an ID", "")
		h.announce(about("192.168.1.66"))
		expect("nothing at that address", "")
		time.Sleep(nearby.AgainAfter)
		h.announce(about(tvAddress))
		expect("announced", "Living room")
		first, _ := h.registry.Get("cast:" + tvID)
		if got, want := first.Info(), (renderer.Info{ID: "cast:" + tvID, Name: "Living room", Model: "Chromecast", Kind: renderer.Cast, Addr: netip.MustParseAddr(tvAddress)}); got != want {
			t.Errorf("info is %+v, want %+v", got, want)
		}
		renamed := about(tvAddress)
		renamed.Text["fn"] = "Kitchen"
		time.Sleep(nearby.AgainAfter)
		h.announce(renamed)
		expect("renamed", "Kitchen")
		renamed.Text["fn"] = ""
		time.Sleep(nearby.AgainAfter)
		h.announce(renamed)
		expect("without a name", "Unnamed device")
		time.Sleep(nearby.AgainAfter)
		h.announce(about(tvAddress))

		goodbye("192.168.1.66")
		expect("a goodbye from someone else", "Living room")
		goodbye(tvAddress)
		expect("goodbye", "")
		h.announce(about(tvAddress))
		expect("back at once", "Living room")

		// It never says so itself again, but it's still there.
		time.Sleep(time.Hour)
		expect("an hour later", "Living room")
		h.Unplug()
		time.Sleep(nearby.UnheardFor + 2*nearby.CheckInterval + 2*nearby.CheckTimeout)
		expect("unplugged", "")
		h.network.Unplug(tvAddress, false)
		h.announce(about(tvAddress))
		expect("plugged in", "Living room")
	})
}

func TestDeviceMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		before := h.find()
		// Another machine says that it's the same device. As the real one is
		// still there, nothing changes.
		h.addTV("192.168.1.66:8009")
		time.Sleep(nearby.AgainAfter)
		h.announce(about("192.168.1.66"))
		if now, _ := h.registry.Get(before.Info().ID); now != before {
			t.Error("an impostor replaced a device")
		}
		// The device gets a new address.
		h.Unplug()
		time.Sleep(nearby.AgainAfter)
		h.announce(about("192.168.1.66"))
		time.Sleep(nearby.CheckTimeout)
		synctest.Wait()
		if now, ok := h.registry.Get(before.Info().ID); !ok || now.Info().Addr != netip.MustParseAddr("192.168.1.66") {
			t.Error("a device that has moved wasn't found")
		}
	})
}

func TestTooManyDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		var connected atomic.Int32
		l := h.network.Listen("192.168.1.66:8009")
		run(t, func(ctx context.Context) error {
			stop := context.AfterFunc(ctx, func() { l.Close() })
			defer stop()
			var all []net.Conn
			for {
				c, err := l.Accept()
				if err != nil {
					for _, c := range all {
						c.Close()
					}
					return nil
				}
				connected.Add(1)
				all = append(all, c) // and it says nothing
			}
		})
		for n := range 1000 {
			i := about("192.168.1.66")
			i.Text["id"] = fmt.Sprintf("%032d", n)
			h.finder.Heard(i)
		}
		synctest.Wait()
		if n := connected.Load(); n != nearby.MaxChecks {
			t.Errorf("connected to %d at once", n)
		}
		time.Sleep(nearby.ForgetAfter + 2*nearby.CheckInterval) // and then they're forgotten
		h.announce(about(tvAddress))
		if got := h.names(); got != "Living room" {
			t.Errorf("then found %q", got)
		}
	})
}

// Made-up devices must not keep a real one out until they're forgotten.
func TestMadeUpDevicesMakeWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		for n := range 150 {
			i := about(fmt.Sprintf("192.168.1.%d", 100+n%20)) // there's nothing there
			i.Text["id"] = fmt.Sprintf("%032d", n)
			h.announce(i)
		}
		time.Sleep(time.Minute)
		h.announce(about(tvAddress))
		if got := h.names(); got != "Living room" {
			t.Errorf("found %q", got)
		}
	})
}

// Anyone can say that a device has another name, so that must not be news to
// everyone as often as they like.
func TestManyNames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		h.announce(about(tvAddress))
		time.Sleep(time.Minute)
		changes := 0
		h.registry.Changed = func() { changes++ }
		for n := range 1000 {
			i := about(tvAddress)
			i.Text["fn"] = fmt.Sprint("Name ", n)
			h.announce(i)
		}
		if changes > 1 {
			t.Errorf("there was news %d times", changes)
		}
		time.Sleep(nearby.AgainAfter)
		h.announce(about(tvAddress))
		if got := h.names(); got != "Living room" {
			t.Errorf("then it's called %q", got)
		}
	})
}

// TestRequests compares what the device is asked with golden texts. Their form
// is from Google's documents.
func TestRequests(t *testing.T) {
	const base = "http://192.168.1.5:8200/cast/token-1/"
	film := renderer.Playable{
		ID: "1", URL: base + "media.mp4", Kind: media.Video, Name: "Films/a.MP4", Duration: 90 * time.Second, Title: `Tom & "Jerry" <1940> 🎬`, Artist: "nobody",
	}
	converted := film
	converted.URL, converted.Name = base+"index.m3u8", "a.mkv"
	converted.Plan, converted.Start = &playback.Decision{Container: media.HLS}, 30*time.Second
	converted.Subtitles, converted.WebVTT, converted.Language, converted.Picture = base+"subtitles.srt", base+"subtitles.vtt", "en", base+"art.jpg"
	unnamed := film
	unnamed.WebVTT, unnamed.Duration = base+"subtitles.vtt", 0
	song := renderer.Playable{
		ID: "2", URL: base + "media.flac", Kind: media.Audio, Name: "a.flac", Duration: 3 * time.Minute, Title: "Song", Artist: "Singer", AlbumArtist: "Band", Album: "Album", Track: 3, Picture: base + "art.jpg",
	}
	for name, tt := range map[string]struct {
		item renderer.Playable
		want string
	}{
		"film": {film, `{"type":"LOAD","sessionId":"s","autoplay":true,"currentTime":0,"media":{
			"contentId":"http://192.168.1.5:8200/cast/token-1/media.mp4","contentType":"video/mp4","streamType":"BUFFERED","duration":90,
			"metadata":{"metadataType":1,"title":"Tom & \"Jerry\" <1940> 🎬"}}}`},
		"converted film": {converted, `{"type":"LOAD","sessionId":"s","autoplay":true,"currentTime":0,"activeTrackIds":[1],"media":{
			"contentId":"http://192.168.1.5:8200/cast/token-1/index.m3u8","contentType":"application/x-mpegurl","streamType":"BUFFERED","duration":60,
			"hlsSegmentFormat":"fmp4","hlsVideoSegmentFormat":"fmp4",
			"tracks":[{"trackId":1,"type":"TEXT","subtype":"SUBTITLES","trackContentId":"http://192.168.1.5:8200/cast/token-1/subtitles.vtt","trackContentType":"text/vtt","language":"en","name":"en"}],
			"metadata":{"metadataType":1,"title":"Tom & \"Jerry\" <1940> 🎬","images":[{"url":"http://192.168.1.5:8200/cast/token-1/art.jpg"}]}}}`},
		"unknown language and length": {unnamed, `{"type":"LOAD","sessionId":"s","autoplay":true,"currentTime":0,"activeTrackIds":[1],"media":{
			"contentId":"http://192.168.1.5:8200/cast/token-1/media.mp4","contentType":"video/mp4","streamType":"BUFFERED",
			"tracks":[{"trackId":1,"type":"TEXT","subtype":"SUBTITLES","trackContentId":"http://192.168.1.5:8200/cast/token-1/subtitles.vtt","trackContentType":"text/vtt","language":"und","name":"und"}],
			"metadata":{"metadataType":1,"title":"Tom & \"Jerry\" <1940> 🎬"}}}`},
		"song": {song, `{"type":"LOAD","sessionId":"s","autoplay":true,"currentTime":0,"media":{
			"contentId":"http://192.168.1.5:8200/cast/token-1/media.flac","contentType":"audio/flac","streamType":"BUFFERED","duration":180,
			"metadata":{"metadataType":3,"title":"Song","artist":"Singer","albumArtist":"Band","albumName":"Album","trackNumber":3,"images":[{"url":"http://192.168.1.5:8200/cast/token-1/art.jpg"}]}}}`},
	} {
		data, err := json.Marshal(load(tt.item, "s", device.Unknown()))
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
			t.Fatal(err)
		}
		if _ = json.Unmarshal(data, &got); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%s\nwant\n%s", name, data, tt.want)
		}
	}

	song.Title = strings.Repeat("é", 100_000)
	if data, _ := json.Marshal(load(song, "s", device.Unknown())); len(data) > castv2.MaxMessage/2 {
		t.Errorf("a long title makes a message of %d bytes", len(data))
	}
}

func TestSending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		r := h.find()
		item := h.Item(time.Hour)
		item.Plan, item.URL, item.WebVTT = &playback.Decision{Container: media.HLS}, "http://192.168.1.5:8200/cast/x/index.m3u8", "http://192.168.1.5:8200/cast/x/subtitles.vtt"
		if err := r.Load(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		if s := h.tv.Status(); s.URI != item.URL || s.Subtitles != "WEBVTT\n" || !slices.Equal(s.Fetches, []int{200}) {
			t.Errorf("a converted film: %+v", s)
		}
		if err := r.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s := h.tv.Status(); s.App == player || !slices.Equal(s.Calls, []string{"LAUNCH", "LOAD", "STOP"}) {
			t.Errorf("after stopping: %+v", s)
		}
		// Without anyone watching, no connection is left.
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.conn != nil || r.users != 0 {
			t.Errorf("%d still use the connection", r.users)
		}
	})
}

func TestRefusing(t *testing.T) {
	for name, tt := range map[string]struct {
		b    fakecast.Behaviour
		do   func(context.Context, *Renderer, renderer.Playable) error
		want string // "" if it's not a refusal
	}{
		"launch":         {fakecast.Behaviour{Refuse: map[string]string{"LAUNCH": "LAUNCH_ERROR"}}, tryLoad, "it can't start its player (NOT_ALLOWED)"},
		"load":           {fakecast.Behaviour{CantPlay: true}, tryLoad, "it can't play this (error 104)"},
		"pause":          {fakecast.Behaviour{Refuse: map[string]string{"PAUSE": "INVALID_PLAYER_STATE"}}, tryPause, "it can't do that just now (NOT_ALLOWED)"},
		"fixed volume":   {fakecast.Behaviour{FixedVolume: true}, tryVolume, "its volume can't be changed"},
		"never launches": {fakecast.Behaviour{LaunchDelay: time.Hour}, tryLoad, ""},
		"no answer":      {fakecast.Behaviour{Silent: true}, tryLoad, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHome(t)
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

func tryLoad(ctx context.Context, r *Renderer, item renderer.Playable) error {
	return r.Load(ctx, item)
}

func tryPause(ctx context.Context, r *Renderer, item renderer.Playable) error {
	if err := r.Load(ctx, item); err != nil {
		return nil
	}
	return r.Pause(ctx)
}

func tryVolume(ctx context.Context, r *Renderer, _ renderer.Playable) error {
	return r.SetVolume(ctx, 50)
}

// TestLostConnection checks that a short break changes nothing.
func TestLostConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		r := h.find()
		states, err := r.Watch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		item := h.Item(time.Hour)
		if err := r.Load(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		check := func(what string, position time.Duration) {
			t.Helper()
			<-states
			s := <-states
			if s.ID != item.ID || s.Status != renderer.Playing || s.Foreign || (s.Position-position).Abs() > 3*time.Second {
				t.Errorf("%s: %+v", what, s)
			}
		}
		check("before", 20*time.Second)
		h.tv.HangUp()
		time.Sleep(5 * time.Second)
		check("after a break", 26*time.Second)
		h.Unplug()
		time.Sleep(10 * time.Second)
		h.network.Unplug(tvAddress, false)
		time.Sleep(10 * time.Second)
		check("after Wi-Fi came back", 48*time.Second)
		if err := r.Pause(t.Context()); err != nil {
			t.Error(err)
		}
	})
}

// TestStoppingLeavesOthersAlone checks that we only ever end what's ours.
func TestStoppingLeavesOthersAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		r := h.find()
		for name, take := range map[string]func(){"another app": h.tv.TakeOver, "the same app": h.tv.TakeOverPlayer} {
			if err := r.Load(t.Context(), h.Item(time.Hour)); err != nil {
				t.Fatal(err)
			}
			take()
			before := h.tv.Status()
			if err := r.Stop(t.Context()); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if after := h.tv.Status(); after.App != before.App || after.URI != before.URI || len(after.Calls) != len(before.Calls) {
				t.Errorf("%s: %+v became %+v", name, before, after)
			}
		}
	})
}

func TestCapabilities(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "more.toml"), []byte("name = 'More'\n[[plays]]\ncontainer = 'mkv'\nvideo = ['hevc']\naudio = ['aac']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := device.LoadProfiles(dir, slog.New(slog.DiscardHandler))
	profile := device.DefaultID
	c := Config{Profile: func(renderer.Info) *device.Profile { return all.Get(profile) }}
	film := func(container, video, audio string, height int) playback.Media {
		return playback.Media{Kind: media.Video, Container: container, Info: &media.Info{Streams: []media.Stream{
			{Type: media.VideoStream, Codec: video, Width: height * 16 / 9, Height: height, FrameRate: 25, Level: 40}, {Index: 1, Type: media.AudioStream, Codec: audio, Channels: 2, SampleRate: 48_000},
		}}}
	}
	song := func(container, codec string) playback.Media {
		return playback.Media{Kind: media.Audio, Container: container, Info: &media.Info{Streams: []media.Stream{{Type: media.AudioStream, Codec: codec, Channels: 2, SampleRate: 44_100}}}}
	}
	for _, tt := range []struct {
		what    string
		profile string
		sound   bool
		m       playback.Media
		want    playback.Method
	}{
		{"a common film", "", false, film(media.MP4, "h264", "aac", 1080), playback.Direct},
		{"a common film on a speaker", "", true, film(media.MP4, "h264", "aac", 1080), playback.None},
		{"a Matroska film", "", false, film(media.Matroska, "h264", "aac", 1080), playback.Remux},
		{"a film with DTS", "", false, film(media.MP4, "h264", "dts", 1080), playback.Transcode},
		{"a film with AC-3", "", false, film(media.MP4, "h264", "ac3", 1080), playback.Transcode},
		{"HEVC", "", false, film(media.MP4, "hevc", "aac", 1080), playback.Transcode},
		{"4K", "", false, film(media.MP4, "h264", "aac", 2160), playback.Transcode},
		{"HEVC with a profile", "more", false, film(media.Matroska, "hevc", "aac", 1080), playback.Direct},
		{"HEVC with a profile, on a speaker", "more", true, film(media.Matroska, "hevc", "aac", 1080), playback.None},
		{"a song", "", true, song("flac", "flac"), playback.Direct},
		{"a song that has to be converted", "", true, song("ape", "ape"), playback.Transcode},
	} {
		if profile = tt.profile; profile == "" {
			profile = device.DefaultID
		}
		caps, err := newRenderer(c, renderer.Info{SoundOnly: tt.sound}, netip.AddrPort{}).Capabilities(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := playback.Decide(tt.m, caps, playback.Preferences{Outputs: []string{media.HLS}})
		if got.Method != tt.want {
			t.Errorf("%s: %s, because %q", tt.what, got.Method, got.Reasons)
		}
	}
}

func TestSoundOnly(t *testing.T) {
	for ca, want := range map[string]bool{
		"4101": false, // a Chromecast: screen and sound
		"5":    false,
		"2052": true, // a speaker
		"4":    true,
		"2084": true,  // a group of speakers
		"":     false, // it doesn't say, so let people try
		"x":    false,
	} {
		i := about(tvAddress)
		i.Text["ca"] = ca
		if d, ok := describe(i); !ok || d.Info.SoundOnly != want {
			t.Errorf("%q: %+v", ca, d.Info)
		}
	}
}

// FuzzStatus feeds the renderer whatever a device could say.
func FuzzStatus(f *testing.F) {
	for _, s := range []string{
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":1,"playerState":"PLAYING","currentTime":1e300,"playbackRate":-1,"media":{"contentId":"x","duration":-5}}]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":"1","currentTime":null,"extendedStatus":{"playerState":"LOADING"},"playerState":"IDLE"}]}`,
		`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"CC1AD845","sessionId":"s","transportId":"t"}],"volume":{"level":7,"muted":true}}}`,
		`{"type":"LOAD_FAILED","reason":"http://a/b","detailedErrorCode":1e99}`, `[]`, `{`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		r := newRenderer(Config{}, renderer.Info{}, netip.AddrPort{})
		r.loaded.ID, r.in, r.app = "1", "s", application{AppID: player, SessionID: "s", TransportID: "t"}
		for _, kind := range []string{"MEDIA_STATUS", "RECEIVER_STATUS", "CLOSE"} {
			for _, namespace := range []string{castv2.Media, castv2.Receiver, castv2.Connection} {
				e := castv2.Event{Source: "t", Namespace: namespace, Type: kind, Data: []byte(text)}
				r.heard(e)
				if s := r.state(); s.Position < 0 || s.Duration < 0 || s.Volume < -1 || s.Volume > 100 {
					t.Fatalf("%q leads to %+v", text, s)
				}
			}
		}
		for kind := range refusals {
			if err := refused(castv2.Event{Type: kind, Data: []byte(text)}); err == nil || strings.Contains(err.Error(), "/") {
				t.Fatalf("%q gives %v", text, err)
			}
		}
	})
}

// TestOurProfile checks that the profile for the oldest devices says the same as
// what's assumed of those that have none.
func TestOurProfile(t *testing.T) {
	p := device.LoadProfiles("", slog.New(slog.DiscardHandler)).Get("chromecast")
	if got := p.Correct(everyDevice); !reflect.DeepEqual(got, everyDevice) {
		t.Errorf("the profile gives %+v\nand without it: %+v", got, everyDevice)
	}
}
