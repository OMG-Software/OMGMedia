// Package renderertest checks that a kind of renderer does what sessions
// expect of it. Every implementation of renderer.Renderer must pass.
package renderertest

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

// Device is a pretend device, seen from both sides: through the renderer being
// tested, and as someone in front of it with its own remote control.
type Device interface {
	Renderer() renderer.Renderer
	// Item returns something that it can play, of a given length and with a
	// new ID.
	Item(length time.Duration) renderer.Playable

	PressPlay()
	PressPause()
	PressStop()
	// TakeOver has another app play something on it.
	TakeOver()
	// Unplug takes it off the network.
	Unplug()
}

// Run runs every test, each in a synctest bubble with a device of its own.
func Run(t *testing.T, device func(t *testing.T) Device) {
	for _, tt := range []struct {
		name string
		do   func(*watching)
	}{
		{"playing", testPlaying},
		{"sound", testSound},
		{"the device's own remote control", testRemote},
		{"the end", testEnd},
		{"one after another", testNext},
		{"another app", testTakeOver},
		{"slow receiver", testSlowReceiver},
		{"unplugged", testUnplugged},
		{"nothing loaded", testNothingLoaded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := device(t)
				ctx, cancel := context.WithCancel(t.Context())
				states, err := d.Renderer().Watch(ctx)
				if err != nil {
					t.Fatal(err)
				}
				w := &watching{T: t, Device: d, r: d.Renderer(), states: states}
				tt.do(w)
				cancel()
				w.closes(10 * time.Second)
			})
		})
	}
}

// soon is how long a change may take to show, even on a slow device.
const soon = 5 * time.Second

type watching struct {
	*testing.T
	Device
	r      renderer.Renderer
	states <-chan renderer.State
	last   renderer.State
}

// until waits for a state that passes.
func (w *watching) until(what string, within time.Duration, passes func(renderer.State) bool) renderer.State {
	w.Helper()
	limit := time.After(within)
	for {
		select {
		case s, ok := <-w.states:
			if !ok {
				w.Fatalf("lost the device while waiting for %s", what)
			}
			if w.last = s; passes(s) {
				return s
			}
		case <-limit:
			w.Fatalf("waited %s for %s, but the last state was %+v", within, what, w.last)
		}
	}
}

func (w *watching) status(want renderer.Status, within time.Duration) renderer.State {
	w.Helper()
	return w.until(string(want), within, func(s renderer.State) bool { return s.Status == want })
}

// closes waits for the channel to close.
func (w *watching) closes(within time.Duration) {
	w.Helper()
	limit := time.After(within)
	for {
		select {
		case _, ok := <-w.states:
			if !ok {
				return
			}
		case <-limit:
			w.Fatalf("still watching after %s", within)
		}
	}
}

func (w *watching) ok(what string, err error) {
	w.Helper()
	if err != nil {
		w.Fatalf("%s: %v", what, err)
	}
}

func (w *watching) start(item renderer.Playable) renderer.State {
	w.Helper()
	w.ok("load", w.r.Load(w.Context(), item))
	w.ok("play", w.r.Play(w.Context()))
	return w.until("it to play", 10*time.Second, func(s renderer.State) bool { return s.ID == item.ID && s.Status == renderer.Playing })
}

func near(got, want time.Duration) bool { return (got - want).Abs() <= 2*time.Second }

func testPlaying(w *watching) {
	if i := w.r.Info(); i.ID == "" || i.Name == "" || i.Kind == "" || !i.Addr.IsValid() {
		w.Errorf("info is %+v", i)
	}
	if caps, err := w.r.Capabilities(w.Context()); err != nil || len(caps.Containers) == 0 {
		w.Errorf("capabilities are %+v, %v", caps, err)
	}
	s := w.start(w.Item(time.Hour))
	if s.Duration != time.Hour || s.Foreign || !near(s.Position, 0) {
		w.Errorf("started with %+v", s)
	}
	time.Sleep(30 * time.Second)
	if s = w.until("the position to move", soon, func(s renderer.State) bool { return s.Position > 20*time.Second }); !near(s.Position, 30*time.Second) {
		w.Errorf("after 30 s it's at %s", s.Position)
	}
	w.ok("seek", w.r.Seek(w.Context(), 40*time.Minute))
	w.until("the new position", soon, func(s renderer.State) bool { return near(s.Position, 40*time.Minute) })
	w.ok("pause", w.r.Pause(w.Context()))
	w.status(renderer.Paused, soon)
	time.Sleep(time.Minute)
	if s = w.until("another state", soon, func(renderer.State) bool { return true }); !near(s.Position, 40*time.Minute) {
		w.Errorf("it's at %s after a pause", s.Position)
	}
	w.ok("resume", w.r.Play(w.Context()))
	if s = w.status(renderer.Playing, soon); !near(s.Position, 40*time.Minute) {
		w.Errorf("resumed at %s", s.Position)
	}
	w.ok("stop", w.r.Stop(w.Context()))
	w.status(renderer.Stopped, soon)
}

func testSound(w *watching) {
	w.start(w.Item(time.Hour))
	for _, percent := range []int{35, 100, 0, 60} {
		w.ok("volume", w.r.SetVolume(w.Context(), percent))
		w.until("the volume", soon, func(s renderer.State) bool { return s.Volume == percent })
	}
	w.ok("mute", w.r.SetMute(w.Context(), true))
	w.until("silence", soon, func(s renderer.State) bool { return s.Muted && s.Volume == 60 })
	w.ok("unmute", w.r.SetMute(w.Context(), false))
	w.until("sound", soon, func(s renderer.State) bool { return !s.Muted && s.Volume == 60 })
}

func testRemote(w *watching) {
	w.start(w.Item(time.Hour))
	time.Sleep(10 * time.Second)
	w.PressPause()
	if s := w.status(renderer.Paused, soon); !near(s.Position, 10*time.Second) {
		w.Errorf("paused at %s", s.Position)
	}
	w.PressPlay()
	w.status(renderer.Playing, soon)
	w.PressStop()
	if s := w.status(renderer.Stopped, soon); s.Foreign {
		w.Error("stopping looks like another app")
	}
}

func testEnd(w *watching) {
	item := w.Item(time.Minute)
	w.start(item)
	if s := w.status(renderer.Stopped, time.Minute+soon); s.ID != item.ID || s.Foreign {
		w.Errorf("ended with %+v", s)
	}
}

func testNext(w *watching) {
	w.start(w.Item(time.Hour))
	second := w.Item(time.Minute)
	w.start(second) // without stopping the first
	time.Sleep(10 * time.Second)
	if s := w.until("another state", soon, func(renderer.State) bool { return true }); s.ID != second.ID || !near(s.Position, 10*time.Second) || s.Foreign {
		w.Errorf("the second is at %+v", s)
	}
	w.status(renderer.Stopped, time.Minute)
	third := w.Item(time.Hour)
	w.start(third) // after the second has ended
}

func testTakeOver(w *watching) {
	w.start(w.Item(time.Hour))
	w.until("a second look", 5*time.Second, func(renderer.State) bool { return true })
	w.TakeOver()
	w.until("the other app", soon, func(s renderer.State) bool { return s.Foreign })
}

func testSlowReceiver(w *watching) {
	w.start(w.Item(time.Hour))
	time.Sleep(10 * time.Minute)
	synctest.Wait()
	if s := <-w.states; !near(s.Position, 10*time.Minute) {
		w.Errorf("got an old state: %+v", s)
	}
}

func testUnplugged(w *watching) {
	w.start(w.Item(time.Hour))
	w.Unplug()
	before := time.Now()
	if err := w.r.Pause(w.Context()); err == nil || renderer.Refused(err) {
		w.Errorf("pausing gave %v", err)
	}
	if took := time.Since(before); took > 30*time.Second {
		w.Errorf("pausing took %s", took)
	}
	w.closes(time.Minute)
	ctx, cancel := context.WithCancel(w.Context())
	cancel()
	if err := w.r.Load(ctx, w.Item(time.Hour)); !errors.Is(err, context.Canceled) {
		w.Errorf("loading after giving up gave %v", err)
	}
}

func testNothingLoaded(w *watching) {
	if s := w.until("the first state", 10*time.Second, func(renderer.State) bool { return true }); s.ID != "" || s.Foreign {
		w.Errorf("started with %+v", s)
	}
	if err := w.r.Play(w.Context()); !renderer.Refused(err) {
		w.Errorf("playing nothing gave %v", err)
	}
}
