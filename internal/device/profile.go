// Package device knows how devices differ, and which of them we've met.
//
// Whatever is special about a device is data: a profile, which is a small file.
// Some are part of the program, and users can add others. No code anywhere may
// ask what make a device is.
package device

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// DefaultID is the ID of the profile for devices that no other fits.
const DefaultID = "default"

// Profile says how to treat a kind of device. It must not be changed.
type Profile struct {
	ID   string // the name of its file, without the extension
	Name string
	// Own means that a user added it, or put it in place of one of ours.
	Own bool
	// Tested means that someone has tried it with the device itself. Evidence
	// says where it comes from.
	Tested   bool
	Evidence string

	// First is which address to give first for something that can be had both
	// as it is and converted, as many devices only try one.
	First First
	// Captions are the ways to mention files with subtitles.
	Captions []Caption
	// TitleDot puts a dot in the title of a film with subtitles, as some
	// devices look for the file's extension there, and find none without it.
	TitleDot bool
	// AssumedSound lists the codecs to expect in films if a renderer says which
	// files it plays, but not what may be in them.
	AssumedSound []string

	plays   playback.Capabilities
	says    said // which of those the profile gives itself
	types   map[string]string
	matches []match
}

// said tells what a profile says from what it takes from the default.
type said struct{ containers, video, audio, hdr, photos, subtitles bool }

// First is a choice between an original and what we make of it.
type First string

const (
	Suitable  First = "suitable" // the original, unless the device can't play it
	Original  First = "original"
	Converted First = "converted"
)

// Caption is a way to mention a file with subtitles. There's no standard one.
type Caption string

const (
	CaptionResource Caption = "resource" // as another file of the same item
	CaptionSamsung  Caption = "samsung"  // Samsung's own element
	CaptionPV       Caption = "pv"       // attributes that PacketVideo's software has
)

// Capabilities returns what a device can play that says nothing about it, as is
// usual for one that browses.
func (p *Profile) Capabilities() playback.Capabilities { return p.plays }

// Correct returns what a renderer can play, given what it says itself. The
// profile only counts for what it's explicit about.
func (p *Profile) Correct(c playback.Capabilities) playback.Capabilities {
	if p.ID == DefaultID {
		return c // which is for those that say nothing
	}
	if p.says.containers {
		c.Containers = p.plays.Containers
	}
	if p.says.video {
		c.Video = p.plays.Video
	}
	if p.says.audio {
		c.Audio = p.plays.Audio
	}
	if p.says.hdr {
		c.HDR = p.plays.HDR
	}
	if p.says.photos {
		c.Photos = p.plays.Photos
	}
	if p.says.subtitles {
		c.Subtitles = p.plays.Subtitles
	}
	return c
}

// MIMEType returns what to call a type of file. Some devices only play a file
// if it goes by another name than the usual one.
func (p *Profile) MIMEType(usual string) string {
	if t, ok := p.types[usual]; ok {
		return t
	}
	return usual
}

// Description is what a renderer says about itself.
type Description struct{ Name, Maker, Model string }

// match is one way to recognise a device. All that it asks for has to be there.
type match struct {
	headers map[string]string // by name, in lower case, as is the text
	name    string            // the rest is about a Description
	maker   string
	model   string
}

// weight is how much of a device a match has to know. The most specific match
// counts, as the software for computers of a maker of TVs isn't a TV.
func (m match) weight() int {
	n := len(m.name) + len(m.maker) + len(m.model)
	for _, text := range m.headers {
		n += len(text)
	}
	return n
}

func (m match) fitsHeaders(h http.Header) bool {
	for name, text := range m.headers {
		if !slices.ContainsFunc(h.Values(name), func(v string) bool { return contains(v, text) }) {
			return false
		}
	}
	return len(m.headers) > 0
}

func (m match) fitsDescription(d Description) bool {
	return len(m.headers) == 0 && contains(d.Name, m.name) && contains(d.Maker, m.maker) && contains(d.Model, m.model)
}

// contains reports whether a text has another in it, which is in lower case.
func contains(text, lower string) bool { return strings.Contains(strings.ToLower(text), lower) }

// ContainerNames are those that a profile can use.
func ContainerNames() []string {
	return []string{
		media.ADTS, "aiff", "ape", "asf", "avi", "flac", "flv", media.HLS, media.MP3, media.MP4, "mpeg", media.MPEGTS, media.Matroska, media.Ogg, "wav", media.WebM, "wv", playback.Any,
	}
}

// inherit fills in what a profile leaves out.
func (p *Profile) inherit(from *Profile) {
	if !p.says.containers {
		p.plays.Containers = from.plays.Containers
	}
	if !p.says.video {
		p.plays.Video = from.plays.Video
	}
	if !p.says.audio {
		p.plays.Audio = from.plays.Audio
	}
	if !p.says.hdr {
		p.plays.HDR = from.plays.HDR
	}
	if !p.says.photos {
		p.plays.Photos = from.plays.Photos
	}
	if !p.says.subtitles {
		p.plays.Subtitles = from.plays.Subtitles
	}
	if p.First == "" {
		p.First = from.First
	}
	if p.Captions == nil {
		p.Captions = from.Captions
	}
	if p.AssumedSound == nil {
		p.AssumedSound = from.AssumedSound
	}
	types := maps.Clone(from.types)
	if types == nil {
		types = map[string]string{}
	}
	maps.Copy(types, p.types)
	p.types = types
}
