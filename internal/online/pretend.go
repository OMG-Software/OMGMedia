//go:build pretendonline

package online

import (
	"context"
	"crypto/x509"
	"net"
	"os"
)

// Only the browser tests build the server with this. It then takes a program on
// this machine, internal/fakeonline, for the services on the internet, and never
// contacts those. It does nothing else until it's told where that is.
func pretendIfBuiltTo(m *Manager) {
	address, file := os.Getenv("OMGMEDIA_PRETEND_ONLINE"), os.Getenv("OMGMEDIA_PRETEND_ONLINE_CA")
	roots := x509.NewCertPool()
	if data, err := os.ReadFile(file); err == nil {
		roots.AppendCertsFromPEM(data)
	}
	m.ask.client = newClient(pretend{roots: roots, dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		at, err := net.ResolveTCPAddr("tcp", address)
		if err != nil || at.IP == nil || !at.IP.IsLoopback() {
			return nil, errAddress
		}
		return (&net.Dialer{Timeout: dialTime}).DialContext(ctx, "tcp", address)
	}})
	m.pace = pace{gap: 0.05}
}
