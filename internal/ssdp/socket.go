package ssdp

import (
	"fmt"
	"net/netip"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

// multicastTTL is how many routers an announcement may pass. The UPnP
// specification gives the number.
const multicastTTL = 4

// socket sends and receives packets, as lan.Multicast does. Tests replace it.
type socket interface {
	Read(buf []byte) (n int, from netip.AddrPort, index int, err error)
	Write(data []byte, via lan.Network, to netip.AddrPort) error
	Join(lan.Network) error
	Leave(lan.Network)
	Close() error
}

func listen() (socket, error) { return open(group.String()) }

// listenForAnswers returns a socket to search from. Devices answer to the
// address a search came from. Port 1900 wouldn't do for that, as each answer
// goes to only one of the programs that use it.
func listenForAnswers(port uint16) (socket, error) {
	s, err := open(fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil && port != 0 {
		return open("0.0.0.0:0") // another server here may have it
	}
	return s, err
}

func open(address string) (socket, error) {
	s, err := lan.ListenMulticast(address, group, multicastTTL)
	if err != nil {
		return nil, err // and not a nil pointer that isn't a nil socket
	}
	return s, nil
}
