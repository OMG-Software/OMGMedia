package lan

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"syscall"
)

// ListenShared opens a socket that only receives what's sent to a group, on a
// port that other programs here use too.
//
// The net package would listen on every address instead. Then packets meant
// for one of those programs could come to us, as each goes to only one.
func ListenShared(group netip.AddrPort, ttl int) (*Multicast, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	err = errors.Join(
		os.NewSyscallError("setsockopt", syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)),
		os.NewSyscallError("bind", syscall.Bind(fd, &syscall.SockaddrInet4{Port: int(group.Port()), Addr: group.Addr().As4()})),
	)
	f := os.NewFile(uintptr(fd), "udp4 "+group.String())
	defer f.Close() // the next line makes a copy
	if err != nil {
		return nil, err
	}
	c, err := net.FilePacketConn(f)
	if err != nil {
		return nil, err
	}
	return newMulticast(c, group, ttl)
}
