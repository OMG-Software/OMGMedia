package mediaserver

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// fields are the properties that can be searched and sorted by, apart from
// upnp:class.
var fields = map[string]store.Field{
	"dc:title": store.ByTitle, "dc:creator": store.ByArtist, "upnp:artist": store.ByArtist, "upnp:album": store.ByAlbum,
	"dc:date": store.ByDate, "upnp:originalTrackNumber": store.ByTrack,
}

const (
	classProperty = "upnp:class"
	refProperty   = "@refID"
)

var (
	sortable   = []string{"dc:title", "dc:creator", "dc:date", classProperty, "upnp:artist", "upnp:album", "upnp:originalTrackNumber"}
	searchable = append(slices.Clone(sortable), refProperty)
	// unsearchable are properties that objects have but that can't be
	// searched. A search for any other property is allowed, as the answer is
	// known: nothing has it.
	unsearchable = []string{"@id", "@parentID", "@restricted", "@childCount", "@searchable", "res", "upnp:albumArtURI", "upnp:storageUsed"}
)

// parseSort reads a list such as "+upnp:album,-dc:date".
func parseSort(s string) ([]store.Order, error) {
	var all []store.Order
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	for term := range strings.SplitSeq(s, ",") {
		term = strings.TrimSpace(term)
		name := strings.TrimPrefix(term, "+") // some devices leave it out
		name, desc := strings.CutPrefix(name, "-")
		by, ok := fields[name]
		if name == classProperty {
			by, ok = store.ByKind, true
		}
		if !ok || len(all) >= len(sortable) {
			return nil, errBadSort
		}
		all = append(all, store.Order{By: by, Desc: desc})
	}
	return all, nil
}

func (s *Server) search(r *http.Request, in map[string]string) ([]string, error) {
	sort, err := parseSort(in["SortCriteria"])
	if err != nil {
		return nil, err
	}
	where, err := parseCriteria(in["SearchCriteria"])
	if err != nil {
		return nil, err
	}
	urls := s.urlsFor(r)
	return s.answer(r, in, func(ctx context.Context, p store.Page) (listing, error) {
		q := store.Query{Where: where, Sort: sort, Page: p}
		if id := in["ContainerID"]; id != rootID {
			if id == playlistsID {
				// The playlists aren't searched, and what's in them is found in
				// its library.
				return listing{}, nil
			}
			parsed, ok := parseID(id)
			switch {
			case parsed.what == 'p' && ok:
				q.List = parsed.key
			case !ok || parsed.what == 'i':
				return listing{}, errNoContainer
			case parsed.what == 'c':
				q.Within = parsed.key
			default:
				lib, err := s.Library.Library(ctx, parsed.key)
				if err != nil {
					return listing{}, found(err, errNoContainer)
				}
				if parsed.view != "" && !slices.ContainsFunc(views[lib.Kind], func(v view) bool { return v.name == parsed.view }) {
					return listing{}, errNoContainer
				}
				// A view leads to all or most of its library, so it stands
				// for all of it.
				q.LibraryID, q.ItemsOnly = lib.ID, parsed.view == everything
			}
		}
		l, err := s.list(ctx, q, func(home string) string { return home }, urls)
		return l, found(err, errNoContainer)
	})
}

const (
	maxCriteria = 2048 // bytes
	maxTerms    = 20   // each can mean looking at everything there is
	maxNesting  = 20
)

// parseCriteria reads a UPnP search, such as
//
//	upnp:class derivedfrom "object.item.audioItem" and dc:title contains "love"
//
// It comes from the network, so it could be anything.
func parseCriteria(s string) (store.Condition, error) {
	if len(s) > maxCriteria {
		return nil, errBadCriteria
	}
	if strings.TrimSpace(s) == "*" || strings.TrimSpace(s) == "" { // it shouldn't be empty, but the meaning is clear
		return store.Always(true), nil
	}
	p := criteria{rest: s}
	p.next()
	c := p.either(0)
	if p.bad || p.token != "" || p.value {
		return nil, errBadCriteria
	}
	return c, nil
}

// criteria is a parser. token is the next word, or empty at the end.
type criteria struct {
	rest  string
	token string
	value bool // token was in quotes, which have been removed
	terms int
	bad   bool // once set, nothing else matters
}

const spaces = " \t\n\v\f\r"

func (p *criteria) next() {
	p.rest = strings.TrimLeft(p.rest, spaces)
	p.token, p.value = "", false
	if p.rest == "" {
		return
	}
	switch p.rest[0] {
	case '(', ')':
		p.token, p.rest = p.rest[:1], p.rest[1:]
	case '=', '<', '>', '!':
		n := 1
		if strings.HasPrefix(p.rest[1:], "=") {
			n = 2
		}
		p.token, p.rest = p.rest[:n], p.rest[n:]
	case '"':
		var b strings.Builder
		for i := 1; i < len(p.rest); i++ {
			switch c := p.rest[i]; {
			case c == '"':
				p.token, p.value, p.rest = b.String(), true, p.rest[i+1:]
				return
			case c == '\\' && i+1 < len(p.rest):
				i++
				b.WriteByte(p.rest[i])
			default:
				b.WriteByte(c)
			}
		}
		p.bad, p.rest = true, "" // no closing quote
	default:
		n := strings.IndexAny(p.rest, spaces+`()=<>!"`)
		if n < 0 {
			n = len(p.rest)
		}
		p.token, p.rest = p.rest[:n], p.rest[n:]
	}
}

// word reports whether the next token is this word, and passes it if so.
func (p *criteria) word(w string) bool {
	if p.value || !strings.EqualFold(p.token, w) {
		return false
	}
	p.next()
	return true
}

func (p *criteria) either(depth int) store.Condition {
	some := store.Any{p.both(depth)}
	for !p.bad && p.word("or") {
		some = append(some, p.both(depth))
	}
	return some
}

func (p *criteria) both(depth int) store.Condition {
	all := store.All{p.one(depth)}
	for !p.bad && p.word("and") {
		all = append(all, p.one(depth))
	}
	return all
}

func (p *criteria) one(depth int) store.Condition {
	if p.terms++; p.terms > maxTerms || depth > maxNesting {
		p.bad = true
	}
	if p.bad {
		return store.Always(false)
	}
	if p.word("(") {
		c := p.either(depth + 1)
		if !p.word(")") {
			p.bad = true
		}
		return c
	}
	property, isValue := p.token, p.value
	p.next()
	op := strings.ToLower(p.token)
	if isValue || p.value || property == "" {
		p.bad = true
		return store.Always(false)
	}
	p.next()
	value, quoted := p.token, p.value
	if op == "exists" {
		if value = strings.ToLower(value); value != "true" && value != "false" {
			p.bad = true
		}
	} else if !quoted {
		p.bad = true
	}
	c, ok := test(property, op, value)
	if !ok {
		p.bad = true
	}
	p.next()
	return c
}

var ops = map[string]store.Op{
	"=": store.Equal, "!=": store.NotEqual, "<": store.Less, "<=": store.LessOrEqual, ">": store.Greater, ">=": store.GreaterOrEqual,
	"contains": store.Contains, "doesnotcontain": store.DoesNotContain,
}

// test makes the condition for one comparison.
func test(property, op, value string) (store.Condition, bool) {
	if property == classProperty {
		return testClass(op, value)
	}
	compare, known := ops[op]
	switch {
	case op == "exists" && value == "true":
		compare = store.Present
	case op == "exists":
		compare = store.Missing
	case op == "derivedfrom":
		return store.Always(false), true // only a class can be
	case !known:
		return nil, false
	}
	if field, ok := fields[property]; ok {
		return store.Compare{Field: field, Op: compare, Value: value}, true
	}
	element, _, _ := strings.Cut(property, "@")
	if slices.Contains(unsearchable, property) || (element != "" && slices.Contains(unsearchable, element)) {
		return nil, false
	}
	return store.Always(compare == store.Missing), true
}

// testClass finds the kinds whose class passes a test.
func testClass(op, value string) (store.Condition, bool) {
	value = strings.ToLower(value)
	var passes func(class string) bool
	switch op {
	case "=":
		passes = func(c string) bool { return c == value }
	case "!=":
		passes = func(c string) bool { return c != value }
	case "contains":
		passes = func(c string) bool { return strings.Contains(c, value) }
	case "doesnotcontain":
		passes = func(c string) bool { return !strings.Contains(c, value) }
	case "derivedfrom":
		value = strings.TrimSuffix(value, ".")
		passes = func(c string) bool { return c == value || strings.HasPrefix(c, value+".") }
	case "exists":
		return store.Always(value == "true"), true
	default:
		return nil, false
	}
	var kinds store.KindIn
	for kind, class := range classes {
		if passes(strings.ToLower(class)) {
			kinds = append(kinds, kind)
		}
	}
	return kinds, true
}
