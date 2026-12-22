package upnp

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const (
	// maxAnswer is many times the size of any real answer from a device.
	maxAnswer = 256 << 10
	// answerTimeout is for one request, unless its context ends sooner. Some
	// TVs only answer once they've opened the film they were sent.
	answerTimeout  = 30 * time.Second
	connectTimeout = 5 * time.Second
	// maxNested is how many levels of devices inside devices to look through.
	maxNested = 4
	maxName   = 100 // characters
)

// NewHTTPClient returns a client for talking to other devices, which can't be
// trusted. It only connects to addresses on the local network, uses no proxy
// and follows no redirects, so a device can't use it to reach anything else.
// dial replaces the real network in tests, and may be nil.
func NewHTTPClient(dial func(ctx context.Context, network, address string) (net.Conn, error)) *http.Client {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return &http.Client{
		Timeout:       answerTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				// Only an IP address will do. A name could lead anywhere.
				a, err := netip.ParseAddrPort(address)
				if err != nil || !lan.IsLocal(a.Addr()) {
					return nil, errors.New("not an address on the local network")
				}
				// Connecting carries on after a request is given up, so it
				// needs a limit of its own.
				ctx, cancel := context.WithTimeout(ctx, connectTimeout)
				defer cancel()
				return dial(ctx, network, address)
			},
			// Many devices handle a connection that's kept open badly.
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 16 << 10,
		},
	}
}

// Client controls other devices.
type Client struct{ HTTP *http.Client }

// do sends a request and returns what came back.
func (c *Client) do(r *http.Request) (status int, body []byte, err error) {
	r.Header.Set("User-Agent", Product)
	resp, err := c.HTTP.Do(r)
	if err != nil {
		// The full address may hold something private.
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err == nil && len(body) > maxAnswer {
		err = errors.New("the answer is too long")
	}
	return resp.StatusCode, body, err
}

func (c *Client) get(ctx context.Context, from *url.URL) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, from.String(), nil)
	if err != nil {
		return nil, err
	}
	status, body, err := c.do(r)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("status %d", status)
	}
	return body, err
}

// Description is what another device says about itself. All of it is
// untrusted, but its services' addresses are sure to be on the device.
type Description struct {
	Name, Manufacturer, Model string
	Services                  []RemoteService
}

// RemoteService is something another device offers.
type RemoteService struct {
	Type        string
	Description *url.URL // nil if there isn't one
	Control     *url.URL
	Events      *url.URL // nil if it sends none
}

// Service finds a service by its type, whatever the version. It's nil if the
// device doesn't have it.
func (d *Description) Service(kind string) *RemoteService {
	name, _, _ := cutLast(kind, ":")
	for i, s := range d.Services {
		if found, _, ok := cutLast(s.Type, ":"); ok && found == name {
			return &d.Services[i]
		}
	}
	return nil
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// Describe reads the description of the device with a UUID, which may be
// inside another. from is the device's own address. Everything has to be on
// that, or it could have us send requests to other machines.
func (c *Client) Describe(ctx context.Context, location, id string, from netip.Addr) (Description, error) {
	at := onDevice(nil, location, from)
	if at == nil {
		return Description{}, errors.New("the description isn't on the device itself")
	}
	body, err := c.get(ctx, at)
	if err != nil {
		return Description{}, err
	}
	return parseDescription(body, at, from, id)
}

// parseDescription reads the part of a description that's about the device with
// an ID.
func parseDescription(body []byte, at *url.URL, from netip.Addr, id string) (Description, error) {
	var root struct {
		XMLName xml.Name     `xml:"root"`
		Base    string       `xml:"URLBase"`
		Device  remoteDevice `xml:"device"`
	}
	if err := lenient(body).Decode(&root); err != nil {
		return Description{}, fmt.Errorf("read the description: %w", err)
	}
	d := root.Device.find(id, maxNested)
	if d == nil {
		return Description{}, errors.New("the description is of another device")
	}
	if base := onDevice(at, root.Base, from); root.Base != "" && base != nil {
		at = base
	}
	out := Description{Name: tidy(d.Name), Manufacturer: tidy(d.Manufacturer), Model: tidy(d.Model)}
	for _, s := range d.Services {
		service := RemoteService{Type: strings.TrimSpace(s.Type), Control: onDevice(at, s.Control, from)}
		if service.Control == nil {
			continue
		}
		if s.Description != "" {
			service.Description = onDevice(at, s.Description, from)
		}
		if s.Events != "" {
			service.Events = onDevice(at, s.Events, from)
		}
		out.Services = append(out.Services, service)
	}
	return out, nil
}

type remoteDevice struct {
	UDN          string `xml:"UDN"`
	Name         string `xml:"friendlyName"`
	Manufacturer string `xml:"manufacturer"`
	Model        string `xml:"modelName"`
	Services     []struct {
		Type        string `xml:"serviceType"`
		Description string `xml:"SCPDURL"`
		Control     string `xml:"controlURL"`
		Events      string `xml:"eventSubURL"`
	} `xml:"serviceList>service"`
	Devices []remoteDevice `xml:"deviceList>device"`
}

func (d *remoteDevice) find(id string, levels int) *remoteDevice {
	if strings.TrimPrefix(strings.TrimSpace(d.UDN), "uuid:") == id {
		return d
	}
	for i := range d.Devices {
		if levels > 0 {
			if found := d.Devices[i].find(id, levels-1); found != nil {
				return found
			}
		}
	}
	return nil
}

// onDevice reads an address, which may be relative to base. It returns nil
// unless it's on the device.
func onDevice(base *url.URL, text string, device netip.Addr) *url.URL {
	u, err := url.Parse(strings.TrimSpace(text))
	if err != nil {
		return nil
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	a, err := netip.ParseAddr(u.Hostname())
	if err != nil || u.Scheme != "http" || u.User != nil || u.Port() == "0" || a.Unmap() != device.Unmap() {
		return nil
	}
	u.Fragment = ""
	return u
}

// tidy makes text from a device fit to show.
func tidy(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		// Format characters include ones that reverse the text around them.
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	return strings.TrimSpace(string(r[:min(len(r), maxName)]))
}

// lenient returns a decoder that overlooks common mistakes in devices' XML,
// such as an & that isn't escaped.
func lenient(data []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // nearly always UTF-8 all the same
	return d
}

// Call asks a device to do something. args are names and values, in the order
// that the service's description gives. An *Error is the device refusing; any
// other error means that there was no proper answer.
func (c *Client) Call(ctx context.Context, s *RemoteService, action string, args ...string) (map[string]string, error) {
	var b writer
	b.WriteString(envelopeStart)
	b.open("u:"+action, "xmlns:u", s.Type)
	for i := 0; i < len(args); i += 2 {
		b.text(args[i], args[i+1])
	}
	b.close("u:" + action)
	b.WriteString(envelopeEnd)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Control.String(), strings.NewReader(b.String()))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	r.Header["SOAPACTION"] = []string{`"` + s.Type + "#" + action + `"`} // Set would change its case
	status, body, err := c.do(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", action, err)
	}
	answer, err := parseCall(lenient(body))
	switch {
	case err != nil && status != http.StatusOK:
		return nil, fmt.Errorf("%s: status %d", action, status)
	case err != nil:
		return nil, fmt.Errorf("%s: read the answer: %w", action, err)
	case answer.action == "Fault":
		return nil, fmt.Errorf("%s: %w", action, parseFault(body))
	case status != http.StatusOK || answer.action != action+"Response":
		return nil, fmt.Errorf("%s: status %d with %s", action, status, tidy(answer.action))
	}
	return answer.arguments, nil
}

func parseFault(body []byte) *Error {
	var fault struct {
		Code        string `xml:"Body>Fault>detail>UPnPError>errorCode"`
		Description string `xml:"Body>Fault>detail>UPnPError>errorDescription"`
	}
	// Whatever can't be read, it's still a refusal.
	_ = lenient(body).Decode(&fault)
	code, err := strconv.Atoi(strings.TrimSpace(fault.Code))
	if err != nil {
		return &Error{ErrActionFailed.Code, "no reason given"}
	}
	return &Error{code, tidy(fault.Description)}
}

// Maximum returns the highest value a service's variable can have, or 0 if it
// doesn't say.
func (c *Client) Maximum(ctx context.Context, s *RemoteService, variable string) (int, error) {
	if s.Description == nil {
		return 0, nil
	}
	body, err := c.get(ctx, s.Description)
	if err != nil {
		return 0, err
	}
	return parseMaximum(body, variable)
}

func parseMaximum(body []byte, variable string) (int, error) {
	var scpd struct {
		Variables []struct {
			Name    string `xml:"name"`
			Maximum string `xml:"allowedValueRange>maximum"`
		} `xml:"serviceStateTable>stateVariable"`
	}
	if err := lenient(body).Decode(&scpd); err != nil {
		return 0, fmt.Errorf("read the description of a service: %w", err)
	}
	for _, v := range scpd.Variables {
		if strings.TrimSpace(v.Name) == variable {
			n, _ := strconv.Atoi(strings.TrimSpace(v.Maximum)) // 0 if it isn't a number
			return n, nil
		}
	}
	return 0, nil
}
