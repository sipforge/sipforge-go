// Package transport provides transport metadata, socket preparation, TLS
// policy and stream framing for SIP signaling.
package transport

import (
	"github.com/sipforge/sipforge-go/internal/network"
	"github.com/sipforge/sipforge-go/internal/text"
)

// AddressFamily identifies the IP address family of a network transport.
type AddressFamily = network.AddressFamily

const (
	AddressFamilyAny  = network.AddressFamilyAny  // No specific IP family.
	AddressFamilyIPv4 = network.AddressFamilyIPv4 // IPv4 addresses.
	AddressFamilyIPv6 = network.AddressFamilyIPv6 // IPv6 addresses.
)

// Type identifies a network family or a local SIP transport profile.
type Type uint8

const (
	Unspecified  Type = iota // No selected transport type.
	UDP                      // UDP over IPv4.
	UDP6                     // UDP over IPv6.
	TCP                      // TCP over IPv4.
	TCP6                     // TCP over IPv6.
	TLS                      // TLS over IPv4.
	TLS6                     // TLS over IPv6.
	Loop                     // Local stream loop.
	LoopDatagram             // Local datagram loop.
	WS                       // WebSocket over IPv4.
	WS6                      // WebSocket over IPv6.
	WSS                      // WebSocket over TLS and IPv4.
	WSS6                     // WebSocket over TLS and IPv6.
)

// Info is an independent metadata snapshot. Local transports have
// AddressFamilyAny and a zero default port.
type Info struct {
	Type        Type
	Protocol    string
	Family      AddressFamily
	Datagram    bool
	Reliable    bool
	Secure      bool
	DefaultPort uint16
}

// Info reports the transport type's metadata. An unknown type returns the
// zero value, as does Unspecified.
func (t Type) Info() Info {
	info := Info{Type: t, Family: AddressFamilyIPv4, DefaultPort: 5060}
	switch t {
	case UDP, UDP6:
		info.Protocol = "UDP"
		info.Datagram = true
	case TCP, TCP6:
		info.Protocol = "TCP"
		info.Reliable = true
	case TLS, TLS6:
		info.Protocol = "TLS"
		info.Reliable = true
		info.Secure = true
		info.DefaultPort = 5061
	case WS, WS6:
		info.Protocol = "WS"
		info.Reliable = true
		info.DefaultPort = 80
	case WSS, WSS6:
		info.Protocol = "WSS"
		info.Reliable = true
		info.Secure = true
		info.DefaultPort = 443
	case Loop:
		return Info{Type: t, Protocol: "LOOP", Reliable: true}
	case LoopDatagram:
		return Info{Type: t, Protocol: "LOOP-DGRAM", Datagram: true}
	default:
		return Info{}
	}
	switch t {
	case UDP6, TCP6, TLS6, WS6, WSS6:
		info.Family = AddressFamilyIPv6
	}
	return info
}

// IsWebSocket reports whether t identifies a WS or WSS transport.
func (t Type) IsWebSocket() bool {
	switch t {
	case WS, WS6, WSS, WSS6:
		return true
	default:
		return false
	}
}

// LookupType matches UDP, TCP, TLS, WS and WSS using ASCII case folding and
// returns the IPv4 type for the matching protocol. Unknown names return
// Unspecified.
func LookupType(protocol string) Type {
	switch {
	case text.CompareFold([]byte(protocol), []byte("UDP")) == 0:
		return UDP
	case text.CompareFold([]byte(protocol), []byte("TCP")) == 0:
		return TCP
	case text.CompareFold([]byte(protocol), []byte("TLS")) == 0:
		return TLS
	case text.CompareFold([]byte(protocol), []byte("WS")) == 0:
		return WS
	case text.CompareFold([]byte(protocol), []byte("WSS")) == 0:
		return WSS
	default:
		return Unspecified
	}
}
