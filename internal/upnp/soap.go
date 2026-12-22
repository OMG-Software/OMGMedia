package upnp

import (
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// maxRequest is many times the size of any real request.
	maxRequest = 64 << 10
	// How long a device gets to send a request, and to take the answer.
	receiveTimeout = 10 * time.Second
	sendTimeout    = time.Minute
)

// Error is a problem that UPnP has a number for.
type Error struct {
	Code        int
	Description string
}

func (e *Error) Error() string { return fmt.Sprintf("UPnP error %d: %s", e.Code, e.Description) }

var (
	ErrInvalidAction = &Error{401, "Invalid Action"}
	ErrInvalidArgs   = &Error{402, "Invalid Args"}
	ErrActionFailed  = &Error{501, "Action Failed"}
)

const (
	envelopeStart = xmlHeader + `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`
	envelopeEnd = `</s:Body></s:Envelope>`
)

// control answers requests for a service's actions.
func (s *Service) control(log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A test's recorder has no deadlines. A real connection does.
		limits := http.NewResponseController(w)
		_ = limits.SetReadDeadline(time.Now().Add(receiveTimeout))
		c, err := parseCall(xml.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest)))
		_ = limits.SetReadDeadline(time.Time{}) // or it would look as if the device had gone
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			log.Debug("a device sent something that isn't SOAP", "service", s.Name, "from", r.RemoteAddr, "error", err)
			http.Error(w, "not a SOAP request", http.StatusBadRequest)
			return
		}
		action, out, err := s.do(r, c)
		// It would stay on the connection, and cut off the next film.
		defer func() { _ = limits.SetWriteDeadline(time.Time{}) }()
		_ = limits.SetWriteDeadline(time.Now().Add(sendTimeout))
		if err != nil {
			if r.Context().Err() != nil {
				return // nobody is waiting for the answer
			}
			fault, ok := errors.AsType[*Error](err)
			if !ok {
				log.Error("a request from a device failed", "action", c.action, "error", err)
				fault = ErrActionFailed
			} else {
				log.Debug("refused a request from a device", "action", c.action, "arguments", c.arguments, "from", r.RemoteAddr, "error", err)
			}
			sendFault(w, fault)
			return
		}
		var b writer
		b.WriteString(envelopeStart)
		b.open("u:"+action.Name+"Response", "xmlns:u", s.Type)
		for i, a := range action.Out {
			b.text(a.Name, out[i])
		}
		b.close("u:" + action.Name + "Response")
		b.WriteString(envelopeEnd)
		sendXML(w, http.StatusOK, b.String())
	}
}

func sendFault(w http.ResponseWriter, e *Error) {
	var b writer
	b.WriteString(envelopeStart)
	b.open("s:Fault")
	b.text("faultcode", "s:Client")
	b.text("faultstring", "UPnPError")
	b.open("detail")
	b.open("UPnPError", "xmlns", "urn:schemas-upnp-org:control-1-0")
	b.text("errorCode", strconv.Itoa(e.Code))
	b.text("errorDescription", e.Description)
	b.close("UPnPError")
	b.close("detail")
	b.close("s:Fault")
	b.WriteString(envelopeEnd)
	sendXML(w, http.StatusInternalServerError, b.String())
}

// do checks a call and carries it out.
func (s *Service) do(r *http.Request, c call) (Action, []string, error) {
	// The header names the action too, and the two have to agree.
	namespace := c.namespace
	if header := strings.Trim(r.Header.Get("SOAPACTION"), `" `); header != "" {
		service, action, _ := strings.Cut(header, "#")
		if action != c.action {
			return Action{}, nil, ErrInvalidAction
		}
		namespace = service
	}
	i := slices.IndexFunc(s.Actions, func(a Action) bool { return a.Name == c.action })
	if i < 0 || namespace != s.Type {
		return Action{}, nil, ErrInvalidAction
	}
	action := s.Actions[i]
	in := make(map[string]string, len(action.In))
	for _, arg := range action.In {
		value, ok := c.arguments[arg.Name]
		if !ok {
			return action, nil, &Error{ErrInvalidArgs.Code, "Invalid Args: no " + arg.Name}
		}
		if value, ok = s.variable(arg.Variable).check(value); !ok {
			return action, nil, &Error{ErrInvalidArgs.Code, "Invalid Args: bad " + arg.Name}
		}
		in[arg.Name] = value
	}
	// Anything extra is ignored, as the specification says to.
	out, err := action.Do(r, in)
	return action, out, err
}

// check returns a value in its usual form, and whether it's of the right type.
func (v Variable) check(value string) (string, bool) {
	switch v.Type {
	case "ui4":
		n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
		return strconv.FormatUint(n, 10), err == nil
	case "i4":
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32)
		return strconv.FormatInt(n, 10), err == nil
	}
	if len(v.Allowed) > 0 {
		value = strings.TrimSpace(value)
		return value, slices.Contains(v.Allowed, value)
	}
	return value, true
}

// call is a request for an action.
type call struct {
	namespace string
	action    string
	arguments map[string]string
}

// parseCall reads a SOAP request, or the answer to one, which could hold
// anything. It ignores elements it doesn't know and which prefixes are used.
func parseCall(d *xml.Decoder) (call, error) {
	c := call{arguments: map[string]string{}}
	const envelope, body, action, argument = 1, 2, 3, 4 // how deep each element is
	depth := 0
	inBody, done := false, false
	var value strings.Builder
	for {
		token, err := d.Token()
		if err != nil {
			return call{}, err
		}
		switch t := token.(type) {
		case xml.Directive:
			// Only a document type is written like this. SOAP forbids them,
			// and they've been used to attack parsers.
			return call{}, errors.New("a document type isn't allowed")
		case xml.StartElement:
			depth++
			switch {
			case depth == envelope && t.Name.Local != "Envelope":
				return call{}, fmt.Errorf("found %s instead of an envelope", t.Name.Local)
			case depth == body:
				inBody = t.Name.Local == "Body"
			case depth == action && inBody && !done:
				c.namespace, c.action = t.Name.Space, t.Name.Local
			case depth == argument && inBody && !done:
				if _, ok := c.arguments[t.Name.Local]; ok {
					return call{}, fmt.Errorf("%s is given twice", t.Name.Local)
				}
				value.Reset()
			}
		case xml.CharData:
			if depth == argument {
				value.Write(t)
			}
		case xml.EndElement:
			switch {
			case depth == argument && inBody && !done:
				c.arguments[t.Name.Local] = value.String()
			case depth == action && inBody:
				done = true // there's only one, whatever else there may be
			}
			depth--
			if depth == 0 && done {
				return c, nil // some devices send rubbish after the end
			}
		}
	}
}
