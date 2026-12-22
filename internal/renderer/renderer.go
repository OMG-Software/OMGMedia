// Package renderer is about devices that play what we tell them to, such as
// TVs and speakers. It hides how each kind of device is controlled.
package renderer

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// Renderer is a device that can be told to play things. Its methods may be
// called from any goroutine.
//
// An error is a *RefusedError if the device said no. Any other means that it
// couldn't be asked.
type Renderer interface {
	Info() Info
	// Capabilities says what the device can play, as far as it tells.
	Capabilities(ctx context.Context) (playback.Capabilities, error)
	// Load gives the device something to play, in place of whatever it has.
	// Play then starts it, though some devices don't wait for that.
	Load(ctx context.Context, item Playable) error
	// Play starts or resumes. That it returns only means that the device has
	// accepted this: the state is Playing once there's a picture or sound.
	Play(ctx context.Context) error
	Pause(ctx context.Context) error
	Stop(ctx context.Context) error
	// Seek may be refused, or ignored without a word, unless the state is
	// Playing.
	Seek(ctx context.Context, to time.Duration) error
	SetVolume(ctx context.Context, percent int) error
	SetMute(ctx context.Context, muted bool) error
	// Watch reports the state at once, soon after any change, and every
	// second or so anyway. If the receiver is slow it only gets the latest.
	// The channel is closed when ctx is cancelled, or if the device can't be
	// reached for a while.
	Watch(ctx context.Context) (<-chan State, error)
}

// Info says which device it is.
type Info struct {
	ID    string // always the same for the same device
	Name  string // chosen by its owner
	Maker string // may be empty
	Model string // with its maker, and may be empty
	Kind  Kind
	Addr  netip.Addr // where it is, to work out which of our addresses it can reach
	// SoundOnly means that it says it has no screen, like a speaker.
	SoundOnly bool
}

// Kind is how a device is controlled.
type Kind string

const (
	DLNA  Kind = "dlna"  // a MediaRenderer, such as most TVs
	Cast  Kind = "cast"  // a Chromecast, or something with one built in
	FCast Kind = "fcast" // a receiver of the FCast protocol
)

// Playable is an item in the form that a device can be given.
type Playable struct {
	// ID is different each time something is loaded, and State repeats it.
	ID  string
	URL string // which the device can reach

	Kind     media.Kind
	Name     string // of the file, for its type
	Size     int64
	Info     *media.Info
	Duration time.Duration
	// Plan is what we make of the file, and Start the place in it where that
	// begins. Without a plan, it's the file as it is.
	Plan  *playback.Decision
	Start time.Duration
	// Prepared means that it's a copy that was made of the file beforehand.
	// Name, Size and Info are those of the copy.
	Prepared bool

	// Subtitles is the URL of a file with the text to show, as SRT, or "". Its
	// times count from Start. WebVTT is the URL of the same in that form, for
	// devices like browsers. Language is a BCP 47 tag, or "" if it isn't known.
	Subtitles, WebVTT string
	Language          string

	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Track       int
	Picture     string // the URL of a JPEG, or ""
}

// Status is what a device is doing.
type Status string

const (
	Loading Status = "loading" // getting ready, or waiting for more data
	Playing Status = "playing"
	Paused  Status = "paused"
	Stopped Status = "stopped" // or it has nothing to play
)

// State is how a device is at one moment.
type State struct {
	// ID is that of the Playable that was loaded when the device was asked,
	// or "" if there wasn't one.
	ID       string
	Status   Status
	Position time.Duration
	Duration time.Duration // 0 if the device doesn't know
	Volume   int           // percent, or -1 if it can't be changed
	Muted    bool
	// Foreign means that another app has given the device something else.
	Foreign bool
}

// RefusedError means that the device answered, but won't do it.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "the device refused: " + e.Reason }

// Refused reports whether an error is the device saying no.
func Refused(err error) bool {
	_, ok := errors.AsType[*RefusedError](err)
	return ok
}

// Registry lists the devices that are there now. The zero value is ready to
// use.
type Registry struct {
	// Changed is called after each change to the list. It may be nil.
	Changed func()

	mu  sync.Mutex
	all map[string]Renderer
}

// Add lists a device, in place of any with the same ID.
func (r *Registry) Add(d Renderer) {
	r.mu.Lock()
	if r.all == nil {
		r.all = map[string]Renderer{}
	}
	r.all[d.Info().ID] = d
	r.mu.Unlock()
	r.changed()
}

// Remove takes a device off the list, unless another has replaced it.
func (r *Registry) Remove(d Renderer) {
	id := d.Info().ID
	r.mu.Lock()
	same := r.all[id] == d
	if same {
		delete(r.all, id)
	}
	r.mu.Unlock()
	if same {
		r.changed()
	}
}

func (r *Registry) changed() {
	if r.Changed != nil {
		r.Changed()
	}
}

// Get finds a device by its ID.
func (r *Registry) Get(id string) (Renderer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.all[id]
	return d, ok
}

// List returns every device, by name.
func (r *Registry) List() []Info {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := make([]Info, 0, len(r.all))
	for _, d := range r.all {
		list = append(list, d.Info())
	}
	slices.SortFunc(list, func(a, b Info) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return list
}
