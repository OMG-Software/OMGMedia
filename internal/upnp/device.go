// Package upnp describes devices and services to control points, answers their
// SOAP requests, and writes DIDL-Lite. It's also a control point's side of the
// same: reading other devices' descriptions and controlling them.
package upnp

import (
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"time"
)

// Product goes in the SERVER header of everything we send. It gives no real
// versions, which would only help an attacker.
var Product = system() + "/1.0 UPnP/1.0 OMGMedia/1.0"

func system() string {
	if runtime.GOOS == "linux" {
		return "Linux"
	}
	return runtime.GOOS
}

// DescriptionPath is where a device describes itself.
const DescriptionPath = "/device.xml"

// Device is what control points are told about us.
type Device struct {
	Type            string
	UUID            string
	Name            string // shown to people
	Manufacturer    string
	ManufacturerURL string
	Description     string
	Model           string
	ModelURL        string
	DLNA            string // the DLNA device class, such as DMS-1.50
	Icons           []Icon
	Services        []*Service
	Log             *slog.Logger
}

// Icon is a picture of the device.
type Icon struct {
	Path     string
	MIMEType string
	Size     int // width and height
	Data     []byte
}

// Types returns the types of the device and its services, for announcing.
func (d *Device) Types() []string {
	types := []string{d.Type}
	for _, s := range d.Services {
		types = append(types, s.Type)
	}
	return types
}

func (d *Device) description() string {
	var w writer
	w.WriteString(xmlHeader)
	w.open("root", "xmlns", "urn:schemas-upnp-org:device-1-0", "xmlns:dlna", "urn:schemas-dlna-org:device-1-0")
	specVersion(&w)
	w.open("device")
	w.text("deviceType", d.Type)
	w.text("friendlyName", d.Name)
	w.text("manufacturer", d.Manufacturer)
	w.text("manufacturerURL", d.ManufacturerURL)
	w.text("modelDescription", d.Description)
	w.text("modelName", d.Model)
	w.text("modelURL", d.ModelURL)
	w.text("UDN", "uuid:"+d.UUID)
	w.optional("dlna:X_DLNADOC", d.DLNA)
	w.open("iconList")
	for _, i := range d.Icons {
		w.open("icon")
		w.text("mimetype", i.MIMEType)
		w.text("width", strconv.Itoa(i.Size))
		w.text("height", strconv.Itoa(i.Size))
		w.text("depth", "24")
		w.text("url", i.Path)
		w.close("icon")
	}
	w.close("iconList")
	w.open("serviceList")
	for _, s := range d.Services {
		w.open("service")
		w.text("serviceType", s.Type)
		w.text("serviceId", s.ID)
		w.text("SCPDURL", s.descriptionPath())
		w.text("controlURL", s.controlPath())
		// Must be there, but empty if there are no events.
		events := ""
		if s.Events != nil {
			events = s.eventsPath()
		}
		w.text("eventSubURL", events)
		w.close("service")
	}
	w.close("serviceList")
	w.close("device")
	w.close("root")
	return w.String()
}

// Register adds every address in the device's description to mux.
func (d *Device) Register(mux *http.ServeMux) {
	document := func(path, text string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) { sendXML(w, http.StatusOK, text) })
	}
	document(DescriptionPath, d.description())
	for _, i := range d.Icons {
		mux.HandleFunc("GET "+i.Path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", i.MIMEType)
			w.Header().Set("Content-Length", strconv.Itoa(len(i.Data)))
			_, _ = w.Write(i.Data) // if this fails, there's nobody to tell
		})
	}
	for _, s := range d.Services {
		document(s.descriptionPath(), s.description())
		mux.Handle("POST "+s.controlPath(), s.control(d.Log))
		if s.Events != nil {
			mux.Handle("SUBSCRIBE "+s.eventsPath(), s.Events)
			mux.Handle("UNSUBSCRIBE "+s.eventsPath(), s.Events)
		}
	}
}

func sendXML(w http.ResponseWriter, status int, text string) {
	h := w.Header()
	h.Set("Content-Type", `text/xml; charset="utf-8"`)
	h.Set("Date", time.Now().UTC().Format(http.TimeFormat))
	h["EXT"] = []string{""}
	// Without this, long answers would be sent in chunks, which some devices
	// can't read.
	h.Set("Content-Length", strconv.Itoa(len(text)))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text)) // if this fails, there's nobody to tell
}
