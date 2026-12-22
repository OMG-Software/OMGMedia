//go:build !linux

package lan

import (
	"errors"
	"net/netip"
)

// ListenShared isn't available here. The Linux version explains why.
func ListenShared(netip.AddrPort, int) (*Multicast, error) { return nil, errors.ErrUnsupported }
