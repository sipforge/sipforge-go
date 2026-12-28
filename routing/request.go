// Package routing calculates SIP destinations and route plans from protocol
// data and transport metadata.
package routing

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

var (
	// ErrRouteChanged identifies edits that invalidate prepared routing fields.
	ErrRouteChanged = errors.New("SIP request routing values have changed")
	// ErrInvalidRoute identifies an invalid request or unusable first Route.
	ErrInvalidRoute = errors.New("invalid SIP request route")
	// ErrMissingRouteSet indicates a non-SIP request target without a Route.
	ErrMissingRouteSet = errors.New("SIP request target requires a route set")
	// ErrUnsuitableTransport indicates that a selected transport cannot serve the next hop.
	ErrUnsuitableTransport = errors.New("selected transport is unsuitable for SIP route")
)

// Target holds an independently owned destination before resolution.
// Host is the destination. ReferenceHost is the original URI host or Via
// sent-by host. A zero Port leaves the port unspecified. RequireSecure applies
// independently of the transport preference.
type Target struct {
	Host          string
	ReferenceHost string
	Port          uint16
	Transport     transport.Info
	RequireSecure bool
}

type requestRouteSelection struct {
	hop                Target
	uri                *sip.SIPURI
	hasRoute           bool
	requestedTransport transport.Type
}

// DestinationForURI derives an owned next hop from a bare SIP or SIPS URI.
// A nonempty maddr replaces the destination host. The original host remains
// available for authentication. This function performs no name lookup.
func DestinationForURI(uri *sip.URI) (Target, error) {
	target, _, err := DestinationForURIWithTransport(uri)
	return target, err
}

// DestinationForURIWithTransport also reports the known transport explicitly
// named by the URI, independently of any secure preference. An omitted or
// unknown transport reports Unspecified. The URI spelling transport=wss is
// invalid. Use a SIPS URI with transport=ws to select secure WebSocket.
func DestinationForURIWithTransport(uri *sip.URI) (Target, transport.Type, error) {
	sipURI, ok := uri.AsSIPURI()
	if !ok {
		return Target{}, transport.Unspecified, fmt.Errorf("%w: destination requires a bare SIP or SIPS URI", ErrInvalidRoute)
	}
	return destinationForSIPURI(sipURI)
}

func destinationForSIPURI(uri *sip.SIPURI) (Target, transport.Type, error) {
	protocol, _ := uri.Parameter("transport")
	requested := transport.LookupType(string(protocol))
	if requested == transport.WSS {
		return Target{}, transport.Unspecified, fmt.Errorf("%w: use transport=ws with a SIPS URI to select WSS", ErrInvalidRoute)
	}
	components := uri.Components()
	host := string(components.Host)
	target := Target{
		Host: host, ReferenceHost: host, Port: components.Port,
		RequireSecure: components.Scheme == sip.SchemeSIPS,
	}
	if maddr, _ := uri.Parameter("maddr"); len(maddr) != 0 {
		address, err := routeMaddr(maddr)
		if err != nil {
			return Target{}, transport.Unspecified, err
		}
		target.Host = address
	}
	kind := requested
	if target.RequireSecure {
		kind = secureTransport(kind)
	}
	target.Transport = routeTransport(kind, target.Host)
	return target, requested, nil
}

func routeMaddr(value []byte) (string, error) {
	host := string(value)
	if unbracketed, bracketed := strings.CutPrefix(host, "["); bracketed {
		literal, complete := strings.CutSuffix(unbracketed, "]")
		ip, err := netip.ParseAddr(literal)
		if !complete || err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", fmt.Errorf("%w: malformed IPv6 maddr", ErrInvalidRoute)
		}
		return literal, nil
	}
	if strings.ContainsRune(host, ':') {
		return "", fmt.Errorf("%w: maddr requires a host without a port or a bracketed IPv6 literal", ErrInvalidRoute)
	}
	if _, err := sip.NewSIPURI(sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: value}); err != nil {
		return "", fmt.Errorf("%w: invalid maddr: %w", ErrInvalidRoute, err)
	}
	return host, nil
}

func routeTransport(kind transport.Type, host string) transport.Info {
	if ip, err := netip.ParseAddr(host); err == nil {
		kind = transportForAddress(kind, ip)
	}
	return kind.Info()
}

func transportForAddress(kind transport.Type, addr netip.Addr) transport.Type {
	if addr.Is6() {
		switch kind {
		case transport.UDP:
			return transport.UDP6
		case transport.TCP:
			return transport.TCP6
		case transport.TLS:
			return transport.TLS6
		case transport.WS:
			return transport.WS6
		case transport.WSS:
			return transport.WSS6
		}
	}
	return kind
}

// InspectRequest derives the next hop from the current first Route or
// Request-URI. It leaves the request unchanged.
func InspectRequest(message *sip.Message, disableAutomaticTLS bool) (Target, error) {
	selection, err := requestRouteHop(message)
	if err != nil {
		return Target{}, err
	}
	return PreferTLS(selection.hop, disableAutomaticTLS), nil
}

// RequestOptions selects the routing profile for PlanRequest.
type RequestOptions struct {
	// DisableAutomaticTLS disables automatic TLS selection for secure routes.
	DisableAutomaticTLS bool
	// EnableHiddenRoutes honors the local first-Route hide extension.
	EnableHiddenRoutes bool
	// UnicastOnly rejects routes with a multicast TTL parameter.
	UnicastOnly bool
}

// RequestPlan describes the next hop and any required first Route edit.
// It owns the target text. Apply an edit only while the SIP request still
// has the routing fields that were inspected.
type RequestPlan struct {
	// Target includes the configured automatic TLS preference.
	Target Target
	// Hop records the same destination before automatic TLS selection, for
	// reuse while the caller owns an intact strict Route rewrite.
	Hop Target
	// HideFirst omits the first Route under the local hide profile.
	HideFirst bool
	// RewriteStrict promotes the next hop to the Request-URI.
	RewriteStrict bool
	// TTL indicates a validated multicast TTL parameter.
	TTL bool
}

// PlanRequest determines the route and any edit required to send message.
// It validates the multicast TTL profile and accounts for the routing fields
// after a planned edit. The message remains unchanged.
func PlanRequest(message *sip.Message, options RequestOptions) (RequestPlan, error) {
	plan, _, err := planRequest(message, options)
	return plan, err
}

func planRequest(message *sip.Message, options RequestOptions) (RequestPlan, transport.Type, error) {
	selection, err := requestRouteHop(message)
	if err != nil {
		return RequestPlan{}, transport.Unspecified, err
	}
	hop, uri := selection.hop, selection.uri
	_, hide := uri.Parameter("hide")
	hide = selection.hasRoute && options.EnableHiddenRoutes && hide
	strict := selection.hasRoute && !hide && !uri.LooseRouting()
	if hide || strict {
		hop.RequireSecure = hop.RequireSecure || message.RequiresSecureRouteAfterFirstRouteOmitted(strict)
	}
	_, ttl := uri.TTL()
	if ttl {
		if options.UnicastOnly {
			return RequestPlan{}, transport.Unspecified, fmt.Errorf("%w: stateless requests require a unicast route", ErrUnsuitableTransport)
		}
		if err := validateRequestRouteTTL(hop, uri); err != nil {
			return RequestPlan{}, transport.Unspecified, err
		}
	}
	return RequestPlan{
		Target: PreferTLS(hop, options.DisableAutomaticTLS), Hop: hop,
		HideFirst: hide, RewriteStrict: strict, TTL: ttl,
	}, selection.requestedTransport, nil
}

func requestRouteHop(m *sip.Message) (requestRouteSelection, error) {
	if m == nil || !m.IsRequest() {
		return requestRouteSelection{}, fmt.Errorf("%w: expected a prepared SIP request", ErrInvalidRoute)
	}
	first, hasRoute, err := m.FirstRoute()
	if err != nil {
		return requestRouteSelection{}, fmt.Errorf("%w: %w", ErrInvalidRoute, err)
	}

	var selected *sip.URI
	if hasRoute {
		address, ok := first.Address()
		if !ok {
			return requestRouteSelection{}, fmt.Errorf("%w: first Route has no URI", ErrInvalidRoute)
		}
		selected = address.URI()
	} else {
		selected = m.RequestURI()
	}
	uri, ok := selected.AsSIPURI()
	if !ok {
		if hasRoute {
			return requestRouteSelection{}, fmt.Errorf("%w: first Route requires a SIP or SIPS URI", ErrInvalidRoute)
		}
		return requestRouteSelection{}, ErrMissingRouteSet
	}
	hop, requested, err := destinationForSIPURI(uri)
	if err != nil {
		return requestRouteSelection{}, err
	}
	hop.RequireSecure = hop.RequireSecure || m.RequiresSecureRoute()
	return requestRouteSelection{hop: hop, uri: uri, hasRoute: hasRoute, requestedTransport: requested}, nil
}

// PreferTLS selects TLS, or WSS for a WebSocket hop, when the hop requires
// security and automatic preference is enabled. The secure requirement remains
// in the returned target in either case.
func PreferTLS(hop Target, disableAutomaticTLS bool) Target {
	if hop.RequireSecure && !disableAutomaticTLS {
		hop.Transport = routeTransport(secureTransport(hop.Transport.Type), hop.Host)
	}
	return hop
}

func secureTransport(kind transport.Type) transport.Type {
	if kind.IsWebSocket() {
		return transport.WSS
	}
	return transport.TLS
}

func validateRequestRouteTTL(hop Target, uri *sip.SIPURI) error {
	protocol, specified := uri.Parameter("transport")
	if hop.RequireSecure || (specified && transport.LookupType(string(protocol)) != transport.UDP) {
		return fmt.Errorf("%w: route TTL requires UDP", ErrUnsuitableTransport)
	}
	if maddr, _ := uri.Parameter("maddr"); len(maddr) == 0 {
		return fmt.Errorf("%w: route TTL requires a multicast maddr", ErrInvalidRoute)
	}
	if addr, err := netip.ParseAddr(hop.Host); err == nil && !addr.Unmap().IsMulticast() {
		return fmt.Errorf("%w: route TTL requires a multicast maddr", ErrInvalidRoute)
	}
	return nil
}

// ValidateTransport applies metadata from a selected transport to the hop.
// It checks transport security, multicast TTL, protocol and IP family.
// The caller owns transport availability and lifetime.
func ValidateTransport(hop Target, kind transport.Type, ttl bool) (Target, error) {
	switch kind {
	case transport.UDP, transport.UDP6, transport.TCP, transport.TCP6,
		transport.TLS, transport.TLS6, transport.WS, transport.WS6,
		transport.WSS, transport.WSS6, transport.Loop, transport.LoopDatagram:
	default:
		return Target{}, fmt.Errorf("%w: invalid transport type", ErrUnsuitableTransport)
	}

	info := kind.Info()
	addr, addrErr := netip.ParseAddr(hop.Host)
	if hop.RequireSecure && !info.Secure {
		return Target{}, fmt.Errorf("%w: route requires a secure transport", ErrUnsuitableTransport)
	}
	if ttl && info.Protocol != "UDP" {
		return Target{}, fmt.Errorf("%w: route TTL requires UDP", ErrUnsuitableTransport)
	}
	if hop.Transport.Type != transport.Unspecified && hop.Transport.Protocol != info.Protocol {
		return Target{}, fmt.Errorf("%w: selected protocol differs from the URI preference", ErrUnsuitableTransport)
	}
	if addrErr == nil && info.Family != transport.AddressFamilyAny && !info.Family.Matches(addr.Unmap()) {
		return Target{}, fmt.Errorf("%w: selected address family differs from the destination", ErrUnsuitableTransport)
	}
	hop.Transport = info
	return hop, nil
}

// ValidateSelectedTransport applies a selected connection to a next hop.
// requested is the explicit URI transport reported by [DestinationForURIWithTransport]
// or [RequestPreparation.PrepareWithTransport]. For WebSocket, the explicit
// connection supplies the network peer independently of the SIP URI's address
// family. The caller still owns connection availability, peer and lifetime.
func ValidateSelectedTransport(hop Target, kind, requested transport.Type, ttl bool) (Target, error) {
	if !kind.IsWebSocket() {
		return ValidateTransport(hop, kind, ttl)
	}
	info := kind.Info()
	if (hop.RequiresSecureTransport() || requested.Info().Secure) && !info.Secure {
		return Target{}, fmt.Errorf("%w: route requires a secure transport", ErrUnsuitableTransport)
	}
	if ttl {
		return Target{}, fmt.Errorf("%w: route TTL requires UDP", ErrUnsuitableTransport)
	}
	if requested != transport.Unspecified && !requested.IsWebSocket() {
		return Target{}, fmt.Errorf("%w: selected WebSocket differs from the URI transport", ErrUnsuitableTransport)
	}
	hop.Transport = info
	return hop, nil
}
