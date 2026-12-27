// Package network provides IP address handling and host lookup for SIP services.
package network

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
)

// AddressFamily identifies the IP address family of a network transport.
type AddressFamily uint8

const (
	AddressFamilyAny  AddressFamily = iota // No specific IP family.
	AddressFamilyIPv4                      // IPv4 addresses.
	AddressFamilyIPv6                      // IPv6 addresses.
)

// Matches reports whether addr has this specific family. AddressFamilyAny
// does not identify a concrete family. Callers handling mapped IPv4 can pass
// addr.Unmap() when they want the effective socket family.
func (family AddressFamily) Matches(addr netip.Addr) bool {
	return (family == AddressFamilyIPv4 && addr.Is4()) || (family == AddressFamilyIPv6 && addr.Is6())
}

type addressFamily = AddressFamily

const (
	familyAny  = AddressFamilyAny
	familyIPv4 = AddressFamilyIPv4
	familyIPv6 = AddressFamilyIPv6
)

// networkEndpoint keeps the port and scoped address as a Go value. IPv6 flow
// metadata belongs to the endpoint and does not change the address bits.
type networkEndpoint struct {
	addrPort netip.AddrPort
	flow     uint32
}

// withAddressFrom replaces only the address bits. The destination keeps its
// port, and for IPv6 also its scope and flow values.
func (ep networkEndpoint) withAddressFrom(source networkEndpoint) (networkEndpoint, bool) {
	addr, other := ep.addrPort.Addr(), source.addrPort.Addr()
	if !addr.IsValid() || !other.IsValid() || addr.Is4() != other.Is4() {
		return ep, false
	}
	if addr.Is6() {
		other = other.WithZone(addr.Zone())
	}
	ep.addrPort = netip.AddrPortFrom(other, ep.addrPort.Port())
	return ep, true
}

// appendText appends counted address text, optionally followed by a port.
// bracketIPv6 applies independently of withPort and encloses the zone too.
func (ep networkEndpoint) appendText(dst []byte, withPort, bracketIPv6 bool) ([]byte, error) {
	if !ep.addrPort.IsValid() {
		return dst, errors.New("cannot render an invalid network endpoint")
	}
	addr := ep.addrPort.Addr()
	if withPort && (addr.Is4() || bracketIPv6) {
		return ep.addrPort.AppendTo(dst), nil
	}
	if addr.Is6() && bracketIPv6 {
		dst = append(dst, '[')
		dst = addr.AppendTo(dst)
		return append(dst, ']'), nil
	}
	dst = addr.AppendTo(dst)
	if withPort {
		dst = append(dst, ':')
		dst = strconv.AppendUint(dst, uint64(ep.addrPort.Port()), 10)
	}
	return dst, nil
}

// splitAddress returns the host spelling, selected family and numeric port
// without consulting a resolver.
func splitAddress(text string, family addressFamily) (host string, selected addressFamily, port uint16, err error) {
	parts, err := splitNetworkAddress(text, family, false)
	return parts.host, parts.family, parts.port, err
}

// parseNetworkEndpoint resolves a hostname only through lookup, with the
// caller's context and the selected family. Literals and wildcards are local.
func parseNetworkEndpoint(ctx context.Context, text string, family addressFamily, allowIPv6 bool, lookup func(context.Context, string, addressFamily) (netip.Addr, error)) (networkEndpoint, error) {
	parts, err := splitNetworkAddress(text, family, allowIPv6 && family == familyAny)
	if err != nil {
		return networkEndpoint{}, err
	}
	if parts.family == familyIPv6 && !allowIPv6 {
		return networkEndpoint{}, errors.New("IPv6 endpoint parsing is disabled")
	}
	addr := parts.addr
	if !addr.IsValid() && lookup != nil {
		addr, err = lookup(ctx, parts.host, parts.family)
		if err != nil {
			return networkEndpoint{}, fmt.Errorf("resolve endpoint host: %w", err)
		}
	}
	if !parts.family.Matches(addr) {
		return networkEndpoint{}, errors.New("endpoint host has no address in the selected family")
	}
	return networkEndpoint{addrPort: netip.AddrPortFrom(addr, parts.port)}, nil
}

type addressParts struct {
	host   string
	addr   netip.Addr // invalid for hostnames
	family addressFamily
	port   uint16
}

func splitNetworkAddress(text string, family addressFamily, legacyWildcard bool) (addressParts, error) {
	if family > familyIPv6 {
		return addressParts{}, errors.New("invalid endpoint address family")
	}
	if text == "" || strings.IndexFunc(text, unicode.IsSpace) >= 0 || strings.IndexByte(text, 0) >= 0 {
		return addressParts{}, errors.New("invalid endpoint text")
	}
	if inside, ok := strings.CutPrefix(text, "["); ok {
		host, suffix, closed := strings.Cut(inside, "]")
		port, hasPort := strings.CutPrefix(suffix, ":")
		if !closed || strings.ContainsAny(host, "[]") || (suffix != "" && !hasPort) {
			return addressParts{}, errors.New("invalid bracketed endpoint")
		}
		return splitIPv6Address(host, port, family)
	}
	if strings.ContainsAny(text, "[]") {
		return addressParts{}, errors.New("invalid endpoint brackets")
	}
	if port, ok := strings.CutPrefix(text, ":::"); ok && legacyWildcard {
		return splitIPv6Address("::", port, family)
	}

	host, portText, _ := strings.Cut(text, ":")
	if strings.Contains(portText, ":") {
		// An unbracketed IPv6 literal is the complete host.
		return splitIPv6Address(text, "", family)
	}
	if family == familyAny {
		family = familyIPv4
	}
	var addr netip.Addr
	if host == "" {
		if family != familyIPv4 {
			return addressParts{}, errors.New("IPv6 wildcard requires an IPv6 literal")
		}
		addr = netip.IPv4Unspecified()
	} else {
		addr, _ = netip.ParseAddr(host)
		if addr.IsValid() && !family.Matches(addr) {
			return addressParts{}, errors.New("endpoint literal does not match the selected family")
		}
	}
	port, err := parseEndpointPort(portText)
	if err != nil {
		return addressParts{}, err
	}
	return addressParts{host: host, addr: addr, family: family, port: port}, nil
}

func splitIPv6Address(host, portText string, family addressFamily) (addressParts, error) {
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is6() || family == familyIPv4 {
		return addressParts{}, errors.New("invalid IPv6 literal for the selected family")
	}
	port, err := parseEndpointPort(portText)
	if err != nil {
		return addressParts{}, err
	}
	return addressParts{host: host, addr: addr, family: familyIPv6, port: port}, nil
}

func parseEndpointPort(text string) (uint16, error) {
	if text == "" {
		return 0, nil
	}
	if len(text) > 5 {
		return 0, errors.New("endpoint port exceeds five decimal digits")
	}
	port, err := strconv.ParseUint(text, 10, 16)
	if err != nil {
		return 0, errors.New("endpoint port must be an unsigned decimal number through 65535")
	}
	return uint16(port), nil
}
