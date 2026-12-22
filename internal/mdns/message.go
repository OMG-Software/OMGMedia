package mdns

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// topBit of a class asks for an answer by unicast in a question. In an
	// answer it means that older ones can be forgotten.
	topBit = 1 << 15

	// Anyone on the network can send anything.
	maxRecords = 256 // in one message
	maxText    = 64  // entries for one service
)

// Instance is a service that a device offers.
type Instance struct {
	Name string // different for each device, and not meant for people
	Port uint16
	Text map[string]string // what it says about itself, by name in lower case
	From netip.Addr        // who said so
	Gone bool              // it's saying goodbye, and only Name and From are set
}

var errNotAnswer = errors.New("not an answer")

// query asks who offers a service. If unicast is set, it asks for the answers
// to be sent only to us.
func query(service string, unicast bool) ([]byte, error) {
	name, err := dnsmessage.NewName(service + ".local.")
	if err != nil {
		return nil, err
	}
	class := dnsmessage.ClassINET
	if unicast {
		class |= topBit
	}
	m := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypePTR, Class: class}}}
	return m.Pack()
}

// parse reads what an answer says about one service. Instances that it only
// says part of are left out: devices put it all in one message.
func parse(data []byte, service string) ([]Instance, error) {
	var p dnsmessage.Parser
	head, err := p.Start(data)
	if err != nil {
		return nil, err
	}
	if !head.Response || head.RCode != dnsmessage.RCodeSuccess {
		return nil, errNotAnswer
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, err
	}
	type details struct {
		port uint16
		text map[string]string
	}
	suffix := "." + strings.ToLower(service) + ".local."
	var names []string // in order, as they are
	gone, known := map[string]bool{}, map[string]*details{}
	about := func(name string) *details {
		name = strings.ToLower(name)
		if known[name] == nil {
			known[name] = &details{}
		}
		return known[name]
	}
	records := 0
	for _, section := range []struct {
		next func() (dnsmessage.ResourceHeader, error)
		skip func() error
	}{{p.AnswerHeader, p.SkipAnswer}, {p.AuthorityHeader, p.SkipAuthority}, {p.AdditionalHeader, p.SkipAdditional}} {
		for {
			h, err := section.next()
			if errors.Is(err, dnsmessage.ErrSectionDone) {
				break
			}
			if err != nil {
				return nil, err
			}
			if records++; records > maxRecords {
				return nil, errors.New("too many records")
			}
			owner := h.Name.String()
			switch {
			case h.Class&^topBit != dnsmessage.ClassINET:
				err = section.skip()
			case h.Type == dnsmessage.TypePTR && strings.EqualFold("."+owner, suffix):
				var r dnsmessage.PTRResource
				if r, err = p.PTRResource(); err == nil {
					name := r.PTR.String()
					names = append(names, name)
					gone[name] = h.TTL == 0
				}
			case h.Type == dnsmessage.TypeSRV:
				var r dnsmessage.SRVResource
				if r, err = p.SRVResource(); err == nil {
					about(owner).port = r.Port
				}
			case h.Type == dnsmessage.TypeTXT:
				var r dnsmessage.TXTResource
				if r, err = p.TXTResource(); err == nil {
					about(owner).text = entries(r.TXT)
				}
			default:
				err = section.skip()
			}
			if err != nil {
				return nil, err
			}
		}
	}
	var found []Instance
	for _, name := range names {
		instance, ok := cutSuffixFold(name, suffix)
		if !ok || instance == "" {
			continue
		}
		if gone[name] {
			found = append(found, Instance{Name: instance, Gone: true})
		} else if d := about(name); d.port != 0 && d.text != nil {
			found = append(found, Instance{Name: instance, Port: d.port, Text: d.text})
		}
	}
	return found, nil
}

func cutSuffixFold(s, lower string) (string, bool) {
	at := len(s) - len(lower)
	if at < 0 || !strings.EqualFold(s[at:], lower) {
		return "", false
	}
	return s[:at], true
}

// entries reads the text that goes with a service: "name=value" each time. The
// first of a name counts.
func entries(all []string) map[string]string {
	found := map[string]string{}
	for _, entry := range all[:min(len(all), maxText)] {
		name, value, _ := strings.Cut(entry, "=")
		name = strings.ToLower(name)
		if _, again := found[name]; name == "" || again {
			continue
		}
		found[name] = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == unicode.ReplacementChar {
				return -1
			}
			return r
		}, strings.ToValidUTF8(value, "")))
	}
	return found
}
