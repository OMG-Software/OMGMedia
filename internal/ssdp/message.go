package ssdp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// group is where everything about discovery is sent.
var group = netip.MustParseAddrPort("239.255.255.250:1900")

const (
	// maxAge is how long devices may remember an announcement for. The UPnP
	// specification asks for at least this.
	maxAge = 30 * time.Minute

	// maxMessage is more than any sensible message needs.
	maxMessage = 2048
	// maxWait limits how long a search can ask us to wait before answering.
	maxWait = 5 * time.Second
)

// target is one thing we can be found as.
type target struct{ kind, usn string }

// targets lists what a device must announce: that it is one, which one it is,
// and its type and services.
func targets(uuid string, types []string) []target {
	id := "uuid:" + uuid
	all := []target{{"upnp:rootdevice", id + "::upnp:rootdevice"}, {id, id}}
	for _, t := range types {
		all = append(all, target{t, id + "::" + t})
	}
	return all
}

func message(first string, headers ...string) []byte {
	var b bytes.Buffer
	b.WriteString(first + "\r\n")
	for i := 0; i < len(headers); i += 2 {
		b.WriteString(headers[i] + ": " + headers[i+1] + "\r\n")
	}
	b.WriteString("\r\n")
	return b.Bytes()
}

func cacheControl() string { return fmt.Sprintf("max-age=%d", int(maxAge.Seconds())) }

func alive(t target, location, product string) []byte {
	return message("NOTIFY * HTTP/1.1", "HOST", group.String(), "CACHE-CONTROL", cacheControl(), "LOCATION", location,
		"NT", t.kind, "NTS", "ssdp:alive", "SERVER", product, "USN", t.usn)
}

func byebye(t target) []byte {
	return message("NOTIFY * HTTP/1.1", "HOST", group.String(), "NT", t.kind, "NTS", "ssdp:byebye", "USN", t.usn)
}

func found(t target, location, product string, now time.Time) []byte {
	return message("HTTP/1.1 200 OK", "CACHE-CONTROL", cacheControl(), "DATE", now.UTC().Format(http.TimeFormat), "EXT", "",
		"LOCATION", location, "SERVER", product, "ST", t.kind, "USN", t.usn)
}

// search is a request for devices to make themselves known.
type search struct {
	target string
	wait   time.Duration // answer at a random moment before this
}

var errNotSearch = errors.New("not a search")

// parseSearch reads a packet from the network, which could hold anything.
func parseSearch(data []byte) (search, error) {
	if !bytes.HasPrefix(data, []byte("M-SEARCH ")) || len(data) >= maxMessage {
		return search{}, errNotSearch
	}
	// Some devices leave off the blank line at the end.
	r, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(append(bytes.Clone(data), "\r\n\r\n"...))))
	if err != nil {
		return search{}, err
	}
	if r.RequestURI != "*" || strings.Trim(r.Header.Get("Man"), `"`) != "ssdp:discover" {
		return search{}, errNotSearch
	}
	// The specification says to ignore a search without this.
	seconds, err := strconv.Atoi(strings.TrimSpace(r.Header.Get("Mx")))
	if err != nil || seconds < 0 {
		return search{}, fmt.Errorf("bad MX %q", r.Header.Get("Mx"))
	}
	return search{r.Header.Get("St"), time.Duration(min(seconds, int(maxWait.Seconds()))) * time.Second}, nil
}
