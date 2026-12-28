package endpoint

import "github.com/sipforge/sipforge-go/transport"

// TransportType identifies a network family or a local SIP transport profile.
type TransportType = transport.Type

// TransportInfo is an independent transport metadata snapshot.
type TransportInfo = transport.Info

const (
	TransportUnspecified  = transport.Unspecified
	TransportUDP          = transport.UDP
	TransportUDP6         = transport.UDP6
	TransportTCP          = transport.TCP
	TransportTCP6         = transport.TCP6
	TransportTLS          = transport.TLS
	TransportTLS6         = transport.TLS6
	TransportLoop         = transport.Loop
	TransportLoopDatagram = transport.LoopDatagram
	TransportWS           = transport.WS
	TransportWS6          = transport.WS6
	TransportWSS          = transport.WSS
	TransportWSS6         = transport.WSS6
)

// AddressFamily identifies the IP address family of a network transport.
type AddressFamily = transport.AddressFamily

const (
	AddressFamilyAny  = transport.AddressFamilyAny
	AddressFamilyIPv4 = transport.AddressFamilyIPv4
	AddressFamilyIPv6 = transport.AddressFamilyIPv6
)
