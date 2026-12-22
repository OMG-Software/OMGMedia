package upnp

import (
	"net/http"
	"strconv"
)

// Service is something a device offers. Its description, and the checks on
// what's sent to it, both come from its actions and variables.
type Service struct {
	Name string // used in its addresses
	Type string
	ID   string

	Actions   []Action
	Variables []Variable
	// Events handles subscriptions. It's nil if no variable sends events.
	Events http.Handler
}

// Action is something a control point can ask for.
type Action struct {
	Name    string
	In, Out []Argument
	// Do carries it out. in has a checked value for each of In, and the
	// result must have one for each of Out. An error should be an *Error if
	// it's anything but our fault.
	Do func(r *http.Request, in map[string]string) ([]string, error)
}

// Argument is a value passed to or from an action.
type Argument struct {
	Name     string
	Variable string // which has its type
}

// Variable describes a service's state, or only the type of some arguments.
type Variable struct {
	Name    string
	Type    string // string, i4, ui4, uri, int or bin.base64
	Allowed []string
	Maximum int  // of a number; 0 if there's no limit
	Events  bool // subscribers are told when it changes
}

func (s *Service) descriptionPath() string { return "/" + s.Name + "/description.xml" }
func (s *Service) controlPath() string     { return "/" + s.Name + "/control" }
func (s *Service) eventsPath() string      { return "/" + s.Name + "/events" }

func (s *Service) variable(name string) Variable {
	for _, v := range s.Variables {
		if v.Name == name {
			return v
		}
	}
	return Variable{}
}

// description returns the document that lists a service's actions, known as
// its SCPD.
func (s *Service) description() string {
	var w writer
	w.WriteString(xmlHeader)
	w.open("scpd", "xmlns", "urn:schemas-upnp-org:service-1-0")
	specVersion(&w)
	w.open("actionList")
	for _, a := range s.Actions {
		w.open("action")
		w.text("name", a.Name)
		w.open("argumentList")
		for _, list := range []struct {
			direction string
			arguments []Argument
		}{{"in", a.In}, {"out", a.Out}} {
			for _, arg := range list.arguments {
				w.open("argument")
				w.text("name", arg.Name)
				w.text("direction", list.direction)
				w.text("relatedStateVariable", arg.Variable)
				w.close("argument")
			}
		}
		w.close("argumentList")
		w.close("action")
	}
	w.close("actionList")
	w.open("serviceStateTable")
	for _, v := range s.Variables {
		sends := "no"
		if v.Events {
			sends = "yes"
		}
		w.open("stateVariable", "sendEvents", sends)
		w.text("name", v.Name)
		w.text("dataType", v.Type)
		if len(v.Allowed) > 0 {
			w.open("allowedValueList")
			for _, a := range v.Allowed {
				w.text("allowedValue", a)
			}
			w.close("allowedValueList")
		}
		if v.Maximum > 0 {
			w.open("allowedValueRange")
			w.text("minimum", "0")
			w.text("maximum", strconv.Itoa(v.Maximum))
			w.close("allowedValueRange")
		}
		w.close("stateVariable")
	}
	w.close("serviceStateTable")
	w.close("scpd")
	return w.String()
}

func specVersion(w *writer) {
	w.open("specVersion")
	w.text("major", "1")
	w.text("minor", "0")
	w.close("specVersion")
}
