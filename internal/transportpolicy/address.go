package transportpolicy

import (
	"errors"
	"net/netip"
)

// ErrClosed indicates that the transport handle no longer permits work.
var ErrClosed = errors.New("SIP transport is closed")

// PublishedAddress is the SIP transport host and numeric port advertised to
// peers. It is independent of the bound socket address.
type PublishedAddress struct {
	Host string
	Port uint16
}

// WithBoundDefaults fills in an unspecified publication host or port from
// the socket's actual bound address.
func (published PublishedAddress) WithBoundDefaults(local netip.AddrPort) PublishedAddress {
	if published.Host == "" {
		published.Host = local.Addr().String()
	}
	if published.Port == 0 {
		published.Port = local.Port()
	}
	return published
}
