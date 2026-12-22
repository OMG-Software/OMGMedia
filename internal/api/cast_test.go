package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/diagnostics"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/session"
)

// tv plays anything in an MP4 at once, and otherwise does as it's told.
type tv struct {
	name    string
	refuse  bool
	mu      sync.Mutex
	state   renderer.State
	loaded  renderer.Playable
	changed chan struct{}
}

func (d *tv) set(f func(*renderer.State)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refuse {
		return &renderer.RefusedError{Reason: "not now"}
	}
	f(&d.state)
	select {
	case d.changed <- struct{}{}:
	default:
	}
	return nil
}

func (d *tv) Info() renderer.Info {
	return renderer.Info{ID: d.name, Name: d.name, Kind: renderer.DLNA, Addr: netip.MustParseAddr("192.168.1.20")}
}

func (d *tv) Capabilities(context.Context) (playback.Capabilities, error) {
	return playback.Capabilities{Containers: []playback.ContainerSupport{{Name: "mp4", Video: []string{playback.Any}, Audio: []string{playback.Any}}}}, nil
}

func (d *tv) Load(_ context.Context, item renderer.Playable) error {
	return d.set(func(s *renderer.State) {
		*s = renderer.State{ID: item.ID, Status: renderer.Stopped, Volume: 30}
		d.loaded = item
	})
}
func (d *tv) Play(context.Context) error {
	return d.set(func(s *renderer.State) { s.Status = renderer.Playing })
}
func (d *tv) Pause(context.Context) error {
	return d.set(func(s *renderer.State) { s.Status = renderer.Paused })
}
func (d *tv) Stop(context.Context) error {
	return d.set(func(s *renderer.State) { s.Status = renderer.Stopped })
}
func (d *tv) Seek(_ context.Context, to time.Duration) error {
	return d.set(func(s *renderer.State) { s.Position = to })
}
func (d *tv) SetVolume(_ context.Context, percent int) error {
	return d.set(func(s *renderer.State) { s.Volume = percent })
}
func (d *tv) SetMute(_ context.Context, muted bool) error {
	return d.set(func(s *renderer.State) { s.Muted = muted })
}

func (d *tv) Watch(ctx context.Context) (<-chan renderer.State, error) {
	out := make(chan renderer.State)
	go func() {
		defer close(out)
		for {
			d.mu.Lock()
			s := d.state
			d.mu.Unlock()
			select {
			case out <- s:
			case <-ctx.Done():
				return
			}
			select {
			case <-d.changed:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// casting turns on casting, with one TV.
func (f *fixture) casting() *tv {
	d := &tv{name: "Living room", changed: make(chan struct{}, 1)}
	book, err := device.OpenBook(f.Context(), f.server.Store, device.LoadProfiles(filepath.Join(filepath.Dir(f.path), "profiles"), f.server.Log), f.server.Log)
	if err != nil {
		f.Fatal(err)
	}
	f.server.Devices, f.server.Recorder = book, &diagnostics.Recorder{}
	f.server.TurnAway = func(a netip.Addr) { f.turnedAway = append(f.turnedAway, a) }
	f.server.Renderers = &renderer.Registry{}
	f.server.Renderers.Changed = func() {
		f.server.Devices.Found(f.server.Renderers.List())
		f.server.PublishRenderers()
	}
	f.server.Casts = &session.Manager{
		Store: f.server.Store, Renderers: f.server.Renderers, Devices: f.server.Devices, Signer: auth.NewSigner([]byte("key")), Log: f.server.Log,
		Address: func(_ netip.Addr, token string) (string, error) { return "http://secret/" + token + "/", nil },
		Changed: f.server.PublishCasts, Ended: f.server.PublishCastEnded, Progress: f.server.PublishProgress,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.server.Casts.Run(ctx) }()
	f.Cleanup(func() { cancel(); <-done })
	f.server.Renderers.Add(d)
	return d
}

// next waits for an event of some type, and decodes it.
func next(t *testing.T, sub *events.Subscription, kind string, into any) {
	t.Helper()
	limit := time.After(10 * time.Second)
	for {
		select {
		case e := <-sub.C:
			if e.Type != kind {
				continue
			}
			data, err := json.Marshal(e.Data)
			if err == nil {
				err = json.Unmarshal(data, into)
			}
			if err != nil {
				t.Fatal(err)
			}
			return
		case <-limit:
			t.Fatalf("no %s event", kind)
		}
	}
}

// item finds an item by its title.
func (c *client) item(title string) int64 {
	c.Helper()
	var list listJSON
	c.want(200, "GET", "/api/v1/search?q="+title, "", &list)
	if len(list.Items) != 1 {
		c.Fatalf("found %+v", list.Items)
	}
	return list.Items[0].ID
}

func TestCasting(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	id, _ := jo.addSamples("videos", "Film.mp4=h264-aac.mp4", "Other.mkv=h264-ac3.mkv")
	sam := f.viewer(jo)
	sub := f.server.Events.Subscribe(1)
	defer sub.Close()

	// The server may have only just started.
	device := f.casting()
	var start castJSON
	film := fmt.Sprintf(`{"renderer_id":"Living room","item_id":%d,"position":0.5,"queue":{"path":"/libraries/%d/items","index":0}}`, jo.item("Film"), id)
	for range 100 {
		if w := sam.do("POST", "/api/v1/cast/sessions", film); w.Code == 503 {
			continue
		} else if w.Code != 201 {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		} else if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil {
			t.Fatal(err)
		}
		break
	}
	if start.User != "sam" || start.Item.Title != "Film" || start.Renderer.Name != "Living room" || start.Queue == nil || start.ID == "" {
		t.Errorf("started %+v", start)
	}
	var list struct {
		Renderers []rendererJSON
		Available bool
	}
	jo.want(200, "GET", "/api/v1/renderers", "", &list)
	if !list.Available || len(list.Renderers) != 1 || list.Renderers[0].ID != "Living room" {
		t.Errorf("renderers are %+v", list)
	}

	// Someone else sees it and can control it.
	var all struct{ Sessions []castJSON }
	jo.want(200, "GET", "/api/v1/cast/sessions", "", &all)
	if len(all.Sessions) != 1 || all.Sessions[0].ID != start.ID {
		t.Fatalf("sessions are %+v", all)
	}
	session := "/api/v1/cast/sessions/" + start.ID
	commands := session + "/commands"
	jo.want(200, "POST", commands, `{"command":"pause"}`, nil)
	for paused := false; !paused; {
		var casts []castJSON
		next(t, sub, "casts", &casts)
		paused = len(casts) == 1 && casts[0].Status == renderer.Paused
	}
	var now castJSON
	jo.want(200, "POST", commands, `{"command":"volume","volume":45}`, &now)
	if now.Volume == nil || *now.Volume != 45 {
		t.Errorf("volume is %v", now.Volume)
	}
	jo.want(200, "POST", commands, `{"command":"mute","muted":true}`, &now)
	jo.want(200, "POST", commands, `{"command":"play"}`, nil)
	jo.want(200, "POST", commands, `{"command":"seek","position":1}`, &now)
	if !now.Muted || now.Position < 1 {
		t.Errorf("got %+v", now)
	}
	for body, status := range map[string]int{
		`{"command":"dance"}`: 400, `{"command":"seek"}`: 400, `{"command":"seek","position":-1}`: 400, `{"command":"volume","volume":101}`: 400,
		`{"command":"volume"}`: 400, `{"command":"mute"}`: 400, `{"command":"previous"}`: 409,
	} {
		jo.want(status, "POST", commands, body, nil)
	}
	// The one that follows can't be played there.
	if w := jo.do("POST", commands, `{"command":"next"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "MKV files") {
		t.Errorf("next: %d %s", w.Code, w.Body)
	}
	if strings.Contains(jo.do("GET", session, "").Body.String(), "secret") {
		t.Error("the signed address was given away")
	}

	device.mu.Lock()
	device.refuse = true
	device.mu.Unlock()
	if w := jo.do("POST", commands, `{"command":"pause"}`); w.Code != 502 || !strings.Contains(w.Body.String(), "Living room: the device refused: not now") {
		t.Errorf("refused: %d %s", w.Code, w.Body)
	}
	jo.want(200, "POST", commands, `{"command":"stop"}`, &now)
	if now.Status != renderer.Stopped || now.Position < 1 {
		t.Errorf("stopped at %+v", now)
	}
	var ended struct {
		castJSON
		Reason string
	}
	next(t, sub, "cast_ended", &ended)
	if ended.ID != start.ID || ended.Reason != "stopped" {
		t.Errorf("ended with %+v", ended)
	}
	jo.want(404, "GET", session, "", nil)
	jo.want(404, "POST", commands, `{"command":"play"}`, nil)

	for body, status := range map[string]int{
		strings.Replace(film, "Living", "Dining", 1):                                404,
		strings.Replace(film, "0.5", "-1", 1):                                       400,
		strings.Replace(film, "/libraries", "/nonsense", 1):                         400,
		`{"renderer_id":"Living room","item_id":999}`:                               404,
		fmt.Sprintf(`{"renderer_id":"Living room","item_id":%d}`, jo.item("Other")): 409,
		film: 502,
	} {
		jo.want(status, "POST", "/api/v1/cast/sessions", body, nil)
	}

	f.server.Renderers.Remove(device)
	next(t, sub, "renderers", &list)
	for len(list.Renderers) != 0 {
		next(t, sub, "renderers", &list)
	}
}

func TestCastingOff(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	var list renderersJSON
	c.want(200, "GET", "/api/v1/renderers", "", &list)
	if list.Available || list.Renderers == nil {
		t.Errorf("got %+v", list)
	}
	c.want(200, "GET", "/api/v1/cast/sessions", "", nil)
	c.want(409, "POST", "/api/v1/cast/sessions", `{"renderer_id":"x","item_id":1}`, nil)
	c.want(404, "GET", "/api/v1/cast/sessions/x", "", nil)
	c.want(404, "POST", "/api/v1/cast/sessions/x/commands", `{"command":"play"}`, nil)
}
