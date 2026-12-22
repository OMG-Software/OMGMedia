package mediaserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// guestJobs is how many conversions a device that isn't playing for a user may
// have at once. Some look at the next film before they've left the last.
const guestJobs = 2

// alternative decides what to offer a device that browses, besides the
// original. first is set if that's what to try first.
func alternative(p *device.Profile, kind media.Kind, name string, info *media.Info, outputs []string) (plan playback.Decision, first, ok bool) {
	if kind == media.Photo || len(outputs) == 0 {
		return playback.Decision{}, false, false
	}
	m := playback.Media{Kind: kind, Container: media.Container(name, info), Info: info}
	prefs := playback.Preferences{Outputs: outputs}
	plan = playback.Decide(m, p.Capabilities(), prefs)
	suits := plan.Method == playback.Direct
	if suits {
		if kind == media.Audio {
			return playback.Decision{}, false, false // it's as plain as can be
		}
		// It's only for a device that can't play the original after all.
		plan = playback.Decide(m, p.Capabilities(), playback.Preferences{Outputs: outputs, Failed: true})
	}
	first = p.First == device.Converted || (p.First == device.Suitable && !suits)
	return plan, first, plan.Method == playback.Remux || plan.Method == playback.Transcode
}

// remembered is for an address of something converted that isn't what a device
// would be offered now. It can be from before its profile changed, as devices
// remember what they found. The address says which container it expects.
func remembered(kind media.Kind, name string, info *media.Info, outputs []string, extension string) (playback.Decision, bool) {
	outputs = slices.DeleteFunc(slices.Clone(outputs), func(o string) bool { return media.Extension(o) != extension })
	if kind == media.Photo || len(outputs) == 0 {
		return playback.Decision{}, false
	}
	m := playback.Media{Kind: kind, Container: media.Container(name, info), Info: info}
	plan := playback.Decide(m, device.Unknown().Capabilities(), playback.Preferences{Outputs: outputs, Failed: true})
	return plan, plan.Method == playback.Remux || plan.Method == playback.Transcode
}

// converted sends an item in another format, to a device that found it by
// browsing.
func (s *Server) converted(w http.ResponseWriter, r *http.Request) {
	id, ok := fileID(r.PathValue("name"))
	if !ok || id.what != 'i' {
		http.NotFound(w, r)
		return
	}
	i, err := s.Library.Item(r.Context(), id.key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	lib, f, info, err := s.Library.ItemFile(r.Context(), id.key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	who, outputs, extension := visitor(r), s.Convert.Outputs(false), path.Ext(r.PathValue("name"))
	plan, _, ok := alternative(who.Profile, i.Kind, f.Path, info, outputs)
	if !ok || extension != media.Extension(plan.Container) {
		if plan, ok = remembered(i.Kind, f.Path, info, outputs, extension); !ok {
			http.NotFound(w, r)
			return
		}
	}
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	address := from.Addr().Unmap().WithZone("").String()
	s.play(w, r, transcode.Request{
		Owner:  transcode.Owner{ID: "guest:" + address, Name: who.Name, Jobs: guestJobs, Guest: true},
		Source: transcode.Source{ItemID: i.ID, Title: i.Title, Root: lib.Root, Path: f.Path, Info: info},
		Plan:   plan,
	}, i.Duration, who.Profile.MIMEType)
}

// play converts something and sends it as it's made. A device can ask to start
// at another time, counted from where q starts. length is that of the whole
// film. named returns what the device calls a type of file.
func (s *Server) play(w http.ResponseWriter, r *http.Request, q transcode.Request, length time.Duration, named func(string) string) {
	status := http.StatusOK
	start := q.Start
	if asked := r.Header.Get("TimeSeekRange.dlna.org"); asked != "" {
		from, ok := upnp.ParseTimeSeek(asked)
		if !ok {
			http.Error(w, "TimeSeekRange.dlna.org makes no sense", http.StatusBadRequest)
			return
		}
		if length > 0 && q.Start+from >= length {
			http.Error(w, "that's after the end", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		status = http.StatusPartialContent
		q.Start += from
	} else if asked := r.Header.Get("Range"); asked != "" && !strings.HasPrefix(asked, "bytes=0-") {
		// Nobody knows which part of the film that would be. A range from the
		// start gets everything, as if it hadn't been asked for.
		http.Error(w, "use TimeSeekRange.dlna.org to seek", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if r.Header.Get("PlaySpeed.dlna.org") != "" {
		http.Error(w, "it only plays at normal speed", http.StatusNotAcceptable)
		return
	}
	info := upnp.Converted(q.Plan)
	if !agree(w, r, info) {
		return
	}
	h := w.Header()
	began := func(at time.Duration) {
		if status == http.StatusPartialContent {
			h["TimeSeekRange.dlna.org"] = []string{upnp.TimeSeek(max(0, at-start))}
		}
	}
	began(q.Start)
	h.Set("Content-Type", named(info.MIMEType))
	h.Set("Accept-Ranges", "none")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(status) // and nothing is converted
		return
	}

	job, err := s.Convert.Open(r.Context(), q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	began(job.Start) // which is a little earlier if the picture isn't converted
	in, err := job.Read(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer in.Close()
	// A device that's paused doesn't read, so that writing to it waits. If the
	// job ends, that has to end too.
	control := http.NewResponseController(w)
	stop := context.AfterFunc(job.Context(), func() { _ = control.SetWriteDeadline(time.Now()) })
	defer func() {
		if !stop() {
			_ = control.SetWriteDeadline(time.Time{}) // or it would cut off what's sent next
		}
	}()
	w.WriteHeader(status)
	_ = control.Flush()
	if _, err := io.CopyBuffer(struct{ io.Writer }{w}, in, make([]byte, 64<<10)); err != nil {
		if r.Context().Err() == nil {
			s.Log.Info("stopped sending a converted item to a device", "item", q.Source.ItemID, "error", err)
		}
		panic(http.ErrAbortHandler) // or it would seem to be complete
	}
}

// busy answers if something can't be converted now. It returns false if err is
// about something else.
func busy(w http.ResponseWriter, err error) bool {
	_, failed := errors.AsType[*transcode.FailedError](err)
	switch {
	case errors.Is(err, transcode.ErrBusy), errors.Is(err, transcode.ErrStopped), errors.Is(err, transcode.ErrStopping),
		// It was there a moment ago, but the device has asked for others since.
		// A device may remember that something wasn't found, so don't say that.
		errors.Is(err, transcode.ErrNotFound):
		w.Header().Set("Retry-After", "60")
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, transcode.ErrOff), errors.Is(err, stream.ErrGone):
		http.Error(w, "not found", http.StatusNotFound)
	case failed:
		http.Error(w, "it can't be converted", http.StatusInternalServerError)
	default:
		return false
	}
	return true
}
