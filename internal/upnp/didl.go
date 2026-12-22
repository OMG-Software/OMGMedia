package upnp

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Object is an entry in a media server's directory.
type Object struct {
	ID, ParentID string
	Title        string
	Class        string // such as object.item.videoItem

	// Container means it holds other objects. Children is how many.
	Container bool
	Children  int

	// The rest are left out if they're empty.
	Artist, AlbumArtist, Album string
	Track                      int
	Date                       string // 2006-01-02, and maybe the time
	Art                        []Art
	Resources                  []Resource // best first, as many devices only try one

	// Captions are files with subtitles, best first. CaptionForms are the ways
	// to mention them, besides those that the device asks for by name.
	Captions     []Caption
	CaptionForms CaptionForms
}

// Caption is a file with subtitles, as SRT.
type Caption struct{ URL string }

// CaptionForms are ways to tell a device about subtitles. There's no standard
// one, and most devices only know their maker's.
type CaptionForms struct {
	Resource bool // a res of their own, which is the nearest to a standard
	Samsung  bool // a sec:CaptionInfoEx element
	PV       bool // pv: attributes on the film's res, as PacketVideo's software has
	// Dot puts one in the title. Some devices look for the file's extension
	// there, and find no subtitles if there's none.
	Dot bool
}

// AnyCaption mentions subtitles in every way that does no harm to devices that
// don't know it.
var AnyCaption = CaptionForms{Resource: true, Samsung: true, PV: true}

// The names of these forms in a Filter.
const (
	samsungCaption = "sec:CaptionInfoEx"
	pvCaptionURI   = "res@pv:subtitleFileUri"
	pvCaptionType  = "res@pv:subtitleFileType"
)

// forms returns how to mention an object's subtitles, if it has any.
func (o Object) forms(f Filter) CaptionForms {
	if len(o.Captions) == 0 {
		return CaptionForms{}
	}
	forms := o.CaptionForms
	forms.Resource = forms.Resource && f.has("res")
	forms.Samsung = forms.Samsung || f.names[samsungCaption]
	forms.PV = f.has("res") && (forms.PV || f.names[pvCaptionURI] || f.names[pvCaptionType])
	return forms
}

// CaptionType is the type of the files that Captions are.
const CaptionType = "text/srt"

const captionInfo = "http-get:*:" + CaptionType + ":*"

// Art is a picture that stands for something.
type Art struct {
	URL     string
	Profile string
}

// Resource is a file that an item can be played from.
type Resource struct {
	URL string
	ProtocolInfo
	Size          int64
	Duration      time.Duration
	BitRate       int64 // bits a second
	SampleRate    int
	Channels      int
	Width, Height int
}

// Filter is the list of properties that a control point wants.
type Filter struct {
	all   bool
	names map[string]bool
}

// ParseFilter reads a Browse or Search action's Filter argument. An empty one
// should mean only what's required, but devices that send it expect
// everything.
func ParseFilter(s string) Filter {
	f := Filter{names: map[string]bool{}}
	for name := range strings.SplitSeq(s, ",") {
		name = strings.TrimSpace(name)
		if name == "*" {
			f.all = true
		}
		// The same attribute can be asked for in different ways.
		name = strings.TrimPrefix(strings.TrimPrefix(name, "container"), "item")
		f.names[name] = true
		if element, _, ok := strings.Cut(name, "@"); ok && element != "" {
			f.names[element] = true // an attribute needs its element
		}
	}
	f.all = f.all || strings.TrimSpace(s) == ""
	return f
}

func (f Filter) has(name string) bool { return f.all || f.names[name] }

// only returns value if name is wanted.
func (f Filter) only(name, value string) string {
	if f.has(name) {
		return value
	}
	return ""
}

// DIDL writes objects as DIDL-Lite, with the properties that f asks for and
// those that are always required.
func DIDL(objects []Object, f Filter) string {
	var w writer
	samsung, pv := "", "" // only there if they're used, as few devices know them
	for _, o := range objects {
		forms := o.forms(f)
		if forms.Samsung {
			samsung = "http://www.sec.co.kr/dlna" // NOSONAR: this is a name, and nothing connects to it
		}
		if forms.PV {
			pv = "http://www.pv.com/pvns/" // NOSONAR: this is a name, and nothing connects to it
		}
	}
	w.open("DIDL-Lite",
		"xmlns", "urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/",
		"xmlns:dc", "http://purl.org/dc/elements/1.1/",
		"xmlns:upnp", "urn:schemas-upnp-org:metadata-1-0/upnp/",
		"xmlns:dlna", "urn:schemas-dlna-org:metadata-1-0/",
		"xmlns:sec", samsung,
		"xmlns:pv", pv)
	for _, o := range objects {
		o.write(&w, f)
	}
	w.close("DIDL-Lite")
	return w.String()
}

func (o Object) write(w *writer, f Filter) {
	element := "item"
	attrs := []string{"id", o.ID, "parentID", o.ParentID, "restricted", "1"}
	if o.Container {
		element = "container"
		attrs = append(attrs, "searchable", f.only("@searchable", "1"), "childCount", f.only("@childCount", strconv.Itoa(o.Children)))
	}
	w.open(element, attrs...)
	forms := o.forms(f)
	title := o.Title
	if forms.Dot && !strings.Contains(title, ".") {
		title += "."
	}
	w.text("dc:title", title) // must come first
	w.optional("dc:creator", f.only("dc:creator", firstOf(o.Artist, o.AlbumArtist)))
	w.optional("dc:date", f.only("dc:date", o.Date))
	if f.has("upnp:artist") {
		w.optional("upnp:artist", o.Artist)
		if o.AlbumArtist != "" && o.AlbumArtist != o.Artist {
			w.text("upnp:artist", o.AlbumArtist, "role", "AlbumArtist")
		}
	}
	w.optional("upnp:album", f.only("upnp:album", o.Album))
	if o.Track > 0 {
		w.optional("upnp:originalTrackNumber", f.only("upnp:originalTrackNumber", strconv.Itoa(o.Track)))
	}
	if f.has("upnp:albumArtURI") {
		for _, a := range o.Art {
			w.text("upnp:albumArtURI", a.URL, "dlna:profileID", a.Profile)
		}
	}
	if o.Class == StorageFolder {
		w.text("upnp:storageUsed", "-1") // required for this class; -1 is unknown
	}
	w.text("upnp:class", o.Class)
	if f.has("res") {
		var extra []string
		if forms.PV {
			extra = []string{"pv:subtitleFileType", "SRT", "pv:subtitleFileUri", o.Captions[0].URL}
		}
		for _, r := range o.Resources {
			r.write(w, f, extra...)
		}
		if forms.Resource {
			for _, c := range o.Captions {
				w.text("res", c.URL, "protocolInfo", captionInfo)
			}
		}
	}
	if forms.Samsung {
		w.text(samsungCaption, o.Captions[0].URL, "sec:type", "srt")
	}
	w.close(element)
}

// StorageFolder is the class of a plain folder.
const StorageFolder = "object.container.storageFolder"

func (r Resource) write(w *writer, f Filter, extra ...string) {
	number := func(name string, n int64) string {
		if n <= 0 {
			return ""
		}
		return f.only("res@"+name, strconv.FormatInt(n, 10))
	}
	duration, resolution := "", ""
	if r.Duration > 0 {
		duration = f.only("res@duration", Duration(r.Duration))
	}
	if r.Width > 0 && r.Height > 0 {
		resolution = f.only("res@resolution", fmt.Sprintf("%dx%d", r.Width, r.Height))
	}
	w.text("res", r.URL, append([]string{
		"protocolInfo", r.String(),
		"size", number("size", r.Size),
		"duration", duration,
		"bitrate", number("bitrate", r.BitRate/8), // in bytes, whatever the name suggests
		"sampleFrequency", number("sampleFrequency", int64(r.SampleRate)),
		"nrAudioChannels", number("nrAudioChannels", int64(r.Channels)),
		"resolution", resolution}, extra...)...)
}

// Duration writes a length of time as H:MM:SS.mmm.
func Duration(d time.Duration) string {
	ms := max(d, 0).Milliseconds()
	return fmt.Sprintf("%d:%02d:%02d.%03d", ms/3600_000, ms/60_000%60, ms/1000%60, ms%1000)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
