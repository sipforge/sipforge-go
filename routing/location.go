package routing

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/sipforge/sipforge-go/transport"
)

// ErrInvalidLocation identifies invalid SIP location input or unusable results.
var ErrInvalidLocation = errors.New("invalid SIP location")

// Candidate describes one concrete SIP destination. Transport identifies its
// socket family and protocol. Priority and Weight apply to DNS service results.
type Candidate struct {
	Name             string
	Address          netip.AddrPort
	Transport        transport.Type
	Priority, Weight uint16
}

// Provider locates a SIP target. Call complete inline or later and keep any
// result slice stable until it returns. Calls on independent operations can
// overlap. The provider owns its work and honors context cancellation.
type Provider func(context.Context, Target, func([]Candidate, error))

// ResolvePlatform locates target without issuing SIP service queries. Literal
// addresses bypass lookup. For other targets, a nil lookup selects the platform
// resolver. Results own their storage and preserve the order of usable answers
// up to limit. A supplied lookup must honor context cancellation.
func ResolvePlatform(ctx context.Context, target Target, limit int, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]Candidate, error) {
	if ctx == nil || target.Host == "" || limit <= 0 {
		return nil, ErrInvalidLocation
	}
	if err := locationCancellation(ctx); err != nil {
		return nil, err
	}
	kind, ipv6Only, err := locationTransport(target)
	if err != nil {
		return nil, err
	}
	port := target.Port
	if port == 0 {
		port = kind.Info().DefaultPort
	}
	if literal, err := netip.ParseAddr(target.Host); err == nil {
		addr := literal.Unmap()
		if !IsConcreteAddress(addr) {
			return nil, fmt.Errorf("%w: a numeric SIP destination must be concrete", ErrInvalidLocation)
		}
		return []Candidate{locationCandidate(target.Host, kind, addr, port)}, nil
	}

	network := "ip"
	if ipv6Only {
		network = "ip6"
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	addresses, err := lookup(ctx, network, target.Host)
	if canceled := locationCancellation(ctx); canceled != nil {
		return nil, canceled
	}
	if err != nil {
		return nil, err
	}
	candidates := make([]Candidate, 0, min(limit, len(addresses)))
	for _, answer := range addresses {
		if canceled := locationCancellation(ctx); canceled != nil {
			return nil, canceled
		}
		addr := answer.Unmap()
		if !IsConcreteAddress(addr) || (ipv6Only && !addr.Is6()) {
			continue
		}
		candidates = append(candidates, locationCandidate(target.Host, kind, addr, port))
		if len(candidates) == limit {
			break
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: host lookup returned no usable SIP destination", ErrInvalidLocation)
	}
	return candidates, nil
}

// RequiresSecureTransport reports whether the target requires secure transport,
// including requirements implied by its transport metadata.
func (target Target) RequiresSecureTransport() bool {
	return target.RequireSecure || target.Transport.Secure || target.Transport.Type.Info().Secure
}

// IsConcreteAddress reports whether addr is valid and has a specified address.
// The check treats mapped IPv4 addresses according to the embedded IPv4 value.
func IsConcreteAddress(addr netip.Addr) bool {
	return addr.IsValid() && !addr.Unmap().WithZone("").IsUnspecified()
}

// Select the protocol independently of the address family. Only an explicit
// IPv6 type restricts hostname lookup. Literals carry their own socket family.
func locationTransport(target Target) (transport.Type, bool, error) {
	var kind transport.Type
	switch target.Transport.Type {
	case transport.Unspecified:
		kind = transport.UDP
		if target.Transport.Reliable {
			kind = transport.TCP
		}
	case transport.UDP, transport.UDP6:
		kind = transport.UDP
	case transport.TCP, transport.TCP6:
		kind = transport.TCP
	case transport.TLS, transport.TLS6:
		kind = transport.TLS
	default:
		return transport.Unspecified, false, fmt.Errorf("%w: unsupported transport type %d", ErrInvalidLocation, target.Transport.Type)
	}
	if target.RequiresSecureTransport() {
		kind = transport.TLS
	}
	return kind, target.Transport.Type.Info().Family == transport.AddressFamilyIPv6, nil
}

func locationCandidate(name string, kind transport.Type, addr netip.Addr, port uint16) Candidate {
	if addr.Is6() {
		switch kind {
		case transport.UDP:
			kind = transport.UDP6
		case transport.TCP:
			kind = transport.TCP6
		case transport.TLS:
			kind = transport.TLS6
		}
	}
	return Candidate{Name: name, Address: netip.AddrPortFrom(addr, port), Transport: kind}
}

// Keep an application cancellation cause available without invoking methods
// on it while the sending owner may still hold pending work.
func locationCancellation(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	cause := context.Cause(ctx)
	if cause == nil || ((err == context.Canceled || err == context.DeadlineExceeded) && cause == err) { //nolint:errorlint // Deduplicate only the standard context errors.
		return err
	}
	return errors.Join(err, cause)
}
