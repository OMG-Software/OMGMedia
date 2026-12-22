package api

import (
	"bytes"
	"context"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/diagnostics"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const maxLabel = 60 // characters

type deviceJSON struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`      // what to call it
	SaysName string     `json:"says_name"` // what it calls itself, or ""
	Label    string     `json:"label"`     // what an admin calls it, or ""
	Maker    string     `json:"maker,omitempty"`
	Model    string     `json:"model,omitempty"`
	Address  string     `json:"address"`
	Agent    string     `json:"agent,omitempty"` // its User-Agent
	Renderer bool       `json:"renderer"`        // it can be told to play things
	Here     bool       `json:"here"`            // and it's there now
	Seen     *time.Time `json:"seen"`            // when it was last here, or null
	// Profile is the ID of the one that an admin chose, or "" to find one.
	// Using is the one that it gets.
	Profile string `json:"profile"`
	Using   string `json:"using"`

	Blocked       bool   `json:"blocked"`
	Quality       string `json:"quality"` // the most to send, or "" for no limit
	DrawSubtitles bool   `json:"draw_subtitles"`
}

func toDevice(d device.Known) deviceJSON {
	out := deviceJSON{
		ID: d.ID, Name: d.Title, SaysName: d.Name, Label: d.Label, Maker: d.Maker, Model: d.Model, Address: d.Address, Agent: d.Agent,
		Renderer: d.Renderer, Here: d.Here, Profile: d.Profile, Using: d.Using.ID,
		Blocked: d.Blocked, Quality: d.Quality, DrawSubtitles: d.DrawSubtitles,
	}
	if !d.Seen.IsZero() {
		seen := d.Seen.UTC().Truncate(time.Second)
		out.Seen = &seen
	}
	return out
}

type recordingJSON struct {
	Device    string    `json:"device"` // its ID
	Started   time.Time `json:"started"`
	Ends      time.Time `json:"ends"` // at the latest, while it's running
	Running   bool      `json:"running"`
	Full      bool      `json:"full"` // which ended it
	Exchanges int       `json:"exchanges"`
}

func (s *Server) recording() *recordingJSON {
	state, ok := s.Recorder.State()
	if !ok {
		return nil
	}
	return &recordingJSON{state.Device, state.Started.UTC(), state.Ends.UTC(), !state.Stopped, state.Full, state.Exchanges}
}

// devices lists the devices that have been here.
func (s *Server) devices(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	out := struct {
		// Available is false if everything for DLNA is turned off.
		Available bool           `json:"available"`
		Devices   []deviceJSON   `json:"devices"`
		Recording *recordingJSON `json:"recording"` // or null
	}{Devices: []deviceJSON{}}
	if s.Devices != nil {
		out.Available, out.Devices, out.Recording = true, convert(s.Devices.List(), toDevice), s.recording()
	}
	return send(w, http.StatusOK, out)
}

// updateDevice changes what's chosen for a device. It counts from its next
// request, and at once for what's playing on it.
func (s *Server) updateDevice(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Label         *string `json:"label"`
		Profile       *string `json:"profile"`
		Blocked       *bool   `json:"blocked"`
		Quality       *string `json:"quality"`
		DrawSubtitles *bool   `json:"draw_subtitles"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if s.Devices == nil {
		return device.ErrUnknown
	}
	if in.Label != nil {
		label := strings.TrimSpace(*in.Label)
		if utf8.RuneCountInString(label) > maxLabel || strings.ContainsFunc(label, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return invalid("A name can have at most %d characters, on one line.", maxLabel)
		}
		in.Label = &label
	}
	if in.Profile != nil && *in.Profile != "" && s.Devices.Profiles.Get(*in.Profile) == nil {
		return invalid("There's no such profile.")
	}
	if in.Quality != nil {
		if _, ok := playback.QualityNamed(*in.Quality); !ok {
			return invalid("There's no such quality.")
		}
	}
	known, err := s.Devices.Change(r.Context(), r.PathValue("id"), func(d *store.Device) {
		set(&d.Label, in.Label)
		set(&d.Profile, in.Profile)
		set(&d.Blocked, in.Blocked)
		set(&d.Quality, in.Quality)
		set(&d.DrawSubtitles, in.DrawSubtitles)
	})
	if err != nil {
		return err
	}
	// Someone who is told that this worked shouldn't see the device go on, so
	// it isn't left for when whoever asked has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	if known.Blocked {
		if a, err := netip.ParseAddr(known.Address); err == nil {
			s.TurnAway(a)
		}
	}
	if err := s.Casts.Refresh(ctx, known.Device); err != nil {
		s.Log.Warn("something playing on a device can't be changed", "device", known.Title, "error", err)
	}
	s.PublishRenderers()
	s.PublishCasts() // for the name
	return send(w, http.StatusOK, toDevice(known))
}

func set[T any](to, from *T) {
	if from != nil {
		*to = *from
	}
}

func (s *Server) forgetDevice(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if s.Devices == nil {
		return device.ErrUnknown
	}
	if err := s.Devices.Forget(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	if s.Renderers != nil { // if it's there now, it's a new one
		s.Devices.Found(s.Renderers.List())
	}
	s.PublishRenderers()
	return done(w)
}

type profileJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Own      bool   `json:"own"`    // from the data directory
	Tested   bool   `json:"tested"` // with the device itself
	Evidence string `json:"evidence,omitempty"`
}

type problemJSON struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

func (s *Server) sendProfiles(w http.ResponseWriter) error {
	out := struct {
		Profiles []profileJSON `json:"profiles"`
		Problems []problemJSON `json:"problems"` // files that can't be used
		Folder   string        `json:"folder"`   // where to put more
	}{[]profileJSON{}, []problemJSON{}, ""}
	if s.Devices != nil {
		out.Profiles = convert(s.Devices.Profiles.List(), func(p *device.Profile) profileJSON {
			return profileJSON{p.ID, p.Name, p.Own, p.Tested, p.Evidence}
		})
		out.Folder = s.Devices.Profiles.Folder()
		out.Problems = convert(s.Devices.Profiles.Problems(), func(p device.Problem) problemJSON { return problemJSON(p) })
	}
	return send(w, http.StatusOK, out)
}

func (s *Server) profiles(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	return s.sendProfiles(w)
}

// reloadProfiles reads the user's own profiles again.
func (s *Server) reloadProfiles(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	if s.Devices != nil {
		s.Devices.Profiles.Reload()
	}
	return s.sendProfiles(w)
}

// startRecording records a device from now on. There's one recording at a
// time, and it takes the place of an older one.
func (s *Server) startRecording(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	if s.Devices == nil {
		return device.ErrUnknown
	}
	d, err := s.Devices.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	address, err := netip.ParseAddr(d.Address)
	if err != nil {
		return &requestError{http.StatusConflict, "no_address", "That device hasn't been here since its address was last known."}
	}
	s.Recorder.Start(d.ID, address)
	s.Log.Info("recording a device", "device", d.Title, "by", who.User.Name)
	return send(w, http.StatusCreated, s.recording())
}

func (s *Server) stopRecording(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	if s.Recorder == nil {
		return diagnostics.ErrNone
	}
	if s.Recorder.Stop(); s.recording() == nil {
		return diagnostics.ErrNone
	}
	return send(w, http.StatusOK, s.recording())
}

func (s *Server) discardRecording(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	if s.Recorder != nil {
		s.Recorder.Discard()
	}
	return done(w)
}

// bundle sends what has been recorded, without what's private.
func (s *Server) bundle(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if s.Recorder == nil {
		return diagnostics.ErrNone
	}
	private := diagnostics.Private{Names: s.Names}
	for _, d := range s.Devices.List() {
		private.Names = append(private.Names, d.Name, d.Label)
	}
	users, err := s.Store.Users(r.Context())
	if err != nil {
		return err
	}
	for _, u := range users {
		private.Names = append(private.Names, u.Name)
	}
	libraries, err := s.Store.Libraries(r.Context())
	if err != nil {
		return err
	}
	for _, l := range libraries {
		private.Names = append(private.Names, l.Name)
	}
	var out bytes.Buffer // so that a problem can still be told
	if err := s.Recorder.Bundle(&out, private); err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="omgmedia-device.zip"`)
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(out.Bytes()) // if this fails, there's nobody to tell
	return nil
}
