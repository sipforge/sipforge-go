package routing

import (
	"cmp"
	"net/netip"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// ResponseRoute contains an independent host target and an optional observed
// peer for immediate submission on the receiving transport. The target's
// reference host preserves the Via sent-by host.
type ResponseRoute struct {
	Target        Target
	ImmediatePeer netip.AddrPort
}

// ResponseTarget derives an owned response destination from a request's
// top Via and the receiving transport. Datagram maddr takes precedence over
// received and sent-by. Reliable transports use received or sent-by.
// The original sent-by host stays in ReferenceHost. The caller handles
// immediate submission on a live receive flow. For WebSocket the target is
// informational. Responses require the original live connection.
func ResponseTarget(via *sip.ViaHeader, kind transport.Type) (Target, error) {
	if via == nil {
		return Target{}, ErrInvalidRoute
	}
	switch kind {
	case transport.UDP, transport.UDP6, transport.TCP, transport.TCP6, transport.TLS, transport.TLS6,
		transport.WS, transport.WS6, transport.WSS, transport.WSS6:
	default:
		return Target{}, ErrUnsuitableTransport
	}
	sentBy := string(via.SentByHost())
	if sentBy == "" {
		return Target{}, ErrInvalidRoute
	}
	info := kind.Info()
	host := cmp.Or(string(via.Received()), sentBy)
	if info.Datagram {
		host = cmp.Or(string(via.MAddr()), host)
	}
	port, explicit := via.SentByPort()
	if !explicit {
		port = info.DefaultPort
	}
	return Target{
		Host: host, ReferenceHost: sentBy, Port: port, Transport: info, RequireSecure: info.Secure,
	}, nil
}
