package fakecast

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const (
	service = "_googlecast._tcp.local."
	port    = 5353
)

var group = netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 251}), port)

// Announcer answers those who look for Chromecasts, as part of the device
// does. It only works on Linux.
type Announcer struct {
	ID, Name, Model string
	Screen          bool
	Port            uint16
	Network         lan.Network
	Log             *slog.Logger
}

// Run answers until ctx is cancelled, and then says goodbye.
func (a *Announcer) Run(ctx context.Context) error {
	s, err := lan.ListenShared(group, 255)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Join(a.Network); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		a.send(s, group, Answer(a.instance(), a.Port, a.text(), a.Network.Addr.Addr(), 0, 0))
		s.Close()
	})
	defer stop()
	a.send(s, group, Answer(a.instance(), a.Port, a.text(), a.Network.Addr.Addr(), 0, 120))
	buf := make([]byte, 9000)
	for {
		n, from, index, err := s.Read(buf)
		if ctx.Err() != nil && err != nil {
			return nil // only now, as closing the socket sooner would stop the goodbye
		}
		if err != nil {
			return err
		}
		if index != a.Network.Index {
			continue
		}
		id, alone, ok := asked(buf[:n])
		if !ok {
			continue
		}
		to := group
		if alone || from.Port() != port {
			to = from // RFC 6762, sections 5.4 and 6.7
		}
		a.send(s, to, Answer(a.instance(), a.Port, a.text(), a.Network.Addr.Addr(), id, 120))
	}
}

func (a *Announcer) send(s *lan.Multicast, to netip.AddrPort, data []byte) {
	if err := s.Write(data, a.Network, to); err != nil {
		a.Log.Warn("can't announce the device", "error", err)
	}
}

func (a *Announcer) instance() string { return "Pretend-" + a.ID }

func (a *Announcer) text() []string {
	can := "4100"
	if a.Screen {
		can = "4101"
	}
	return []string{"id=" + a.ID, "ve=05", "md=" + a.Model, "fn=" + a.Name, "ca=" + can, "st=0", "rs="}
}

// asked reports whether someone looks for Chromecasts, and wants an answer to
// themselves.
func asked(data []byte) (id uint16, alone, ok bool) {
	var p dnsmessage.Parser
	head, err := p.Start(data)
	if err != nil || head.Response {
		return 0, false, false
	}
	all, err := p.AllQuestions()
	if err != nil {
		return 0, false, false
	}
	for _, q := range all {
		if q.Type == dnsmessage.TypePTR && strings.EqualFold(q.Name.String(), service) {
			return head.ID, q.Class&(1<<15) != 0, true
		}
	}
	return 0, false, false
}

// Answer is what a device says about itself. A ttl of 0 is a goodbye.
func Answer(instance string, port uint16, text []string, at netip.Addr, id uint16, ttl uint32) []byte {
	name := dnsmessage.MustNewName
	full, host := name(instance+"."+service), name(strings.ReplaceAll(instance, ".", "-")+".local.")
	head := func(n dnsmessage.Name) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: n, Class: dnsmessage.ClassINET, TTL: ttl}
	}
	own := func(n dnsmessage.Name) dnsmessage.ResourceHeader {
		h := head(n)
		h.Class |= 1 << 15 // nobody else has one
		return h
	}
	m := dnsmessage.Message{
		Header:  dnsmessage.Header{ID: id, Response: true, Authoritative: true},
		Answers: []dnsmessage.Resource{{Header: head(name(service)), Body: &dnsmessage.PTRResource{PTR: full}}},
		Additionals: []dnsmessage.Resource{
			{Header: own(full), Body: &dnsmessage.TXTResource{TXT: text}},
			{Header: own(full), Body: &dnsmessage.SRVResource{Port: port, Target: host}},
			{Header: own(host), Body: &dnsmessage.AResource{A: at.As4()}},
		},
	}
	data, err := m.Pack()
	if err != nil {
		panic(err) // it's all made for tests
	}
	return data
}

// Loopback returns the network that only this computer is on.
func Loopback() (lan.Network, error) {
	all, err := lan.Announceable(nil, netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		return lan.Network{}, err
	}
	if len(all) == 0 {
		return lan.Network{}, errors.New("there's no loopback interface")
	}
	return all[0], nil
}
