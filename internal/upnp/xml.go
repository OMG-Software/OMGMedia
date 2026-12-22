package upnp

import (
	"strings"
	"unicode/utf8"
)

const xmlHeader = `<?xml version="1.0" encoding="utf-8"?>` + "\n"

// writer builds XML. encoding/xml isn't used for output because it writes
// quotes as &#34;, which some simple parsers in devices don't know, and there
// are a lot of quotes once DIDL-Lite is inside SOAP.
type writer struct{ strings.Builder }

// open starts an element. attrs are names and values, and one with an empty
// value is left out.
func (w *writer) open(name string, attrs ...string) {
	w.WriteString("<" + name)
	for i := 0; i < len(attrs); i += 2 {
		if attrs[i+1] != "" {
			w.WriteString(" " + attrs[i] + `="` + escape(attrs[i+1], true) + `"`)
		}
	}
	w.WriteString(">")
}

func (w *writer) close(name string) { w.WriteString("</" + name + ">") }

// text writes an element that holds only text.
func (w *writer) text(name, value string, attrs ...string) {
	w.open(name, attrs...)
	w.WriteString(escape(value, false))
	w.close(name)
}

// optional writes an element unless its value is empty.
func (w *writer) optional(name, value string) {
	if value != "" {
		w.text(name, value)
	}
}

// escape makes text safe to put in XML. Characters that XML can't hold at all
// are replaced, as one would make a device refuse the whole list.
func escape(s string, quotes bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"' && quotes:
			b.WriteString("&quot;")
		case r == '\t', r == '\n', r == '\r':
			b.WriteByte(' ')
		case r < 0x20, r == 0xFFFE, r == 0xFFFF:
			b.WriteRune(utf8.RuneError)
		default:
			b.WriteRune(r) // this is RuneError for anything that isn't UTF-8
		}
	}
	return b.String()
}
