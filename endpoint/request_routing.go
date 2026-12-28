package endpoint

import (
	"fmt"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidRoute identifies an invalid request or unusable first Route.
	ErrInvalidRoute = routing.ErrInvalidRoute
	// ErrMissingRouteSet indicates a non-SIP request target without a Route.
	ErrMissingRouteSet = routing.ErrMissingRouteSet
	// ErrUnsuitableTransport indicates that a selected transport cannot serve the next hop.
	ErrUnsuitableTransport = routing.ErrUnsuitableTransport
	// ErrRouteChanged indicates that routing edits invalidated a saved strict rewrite.
	ErrRouteChanged = routing.ErrRouteChanged
)

// RouteTarget holds an independently owned destination before resolution.
type RouteTarget = routing.Target

// RequestRouteOptions controls request route selection and preparation.
type RequestRouteOptions struct {
	// Transport optionally selects a live transport for preparation.
	// Keep the handle valid through the call.
	Transport *Transport
	// DisableAutomaticTLS disables the preference inherited from the
	// request target. A secure requirement still applies.
	DisableAutomaticTLS bool
	// EnableHiddenRoutes honors the local first-Route hide extension.
	EnableHiddenRoutes bool
}

type strictRequestRoute = routing.RequestPreparation

type forwardStrictRoute = forwarding.StrictRoute

// InspectRequestRoute derives the next hop from the current first Route or
// Request-URI without editing the message. It ignores options.Transport.
func (out *SendContext) InspectRequestRoute(options RequestRouteOptions) (RouteTarget, error) {
	return routing.InspectRequest(out.Message(), options.DisableAutomaticTLS)
}

// PrepareRequestRoute validates the next hop and optional transport before
// applying the routing profile. A strict first Route is promoted to the
// request target. Repeating an intact strict preparation uses its saved hop.
// Serialize preparation and edits across all retained send handles.
func (out *SendContext) PrepareRequestRoute(options RequestRouteOptions) (RouteTarget, error) {
	return out.prepareRequestRoute(options, false)
}

func (out *SendContext) prepareRequestRoute(options RequestRouteOptions, unicastOnly bool) (RouteTarget, error) {
	m := out.Message()
	if m == nil || !m.IsRequest() || out.view != nil {
		return RouteTarget{}, fmt.Errorf("%w: preparation requires an editable SIP request", ErrInvalidRoute)
	}

	preparation := &out.shared.strictRoute
	forward := out.shared.forwardRequest
	if preparation.Rewrite() == nil {
		if draft := out.shared.registration; draft != nil &&
			!draft.Registrar.Match(m.RequestURI(), sip.SIPURIMatchOptions{Protocol: true}) {
			return RouteTarget{}, registrationbridge.ErrInvalidRequest
		}
		if forward != nil {
			scheme := m.RequestURI().Scheme()
			if (forward.requireSIP && scheme == "sips") || (forward.requireSIPS && scheme != "sips") {
				return RouteTarget{}, ErrInvalidRoute
			}
		}
	}
	selected, appliedStrict, err := preparation.PrepareWithTransport(m, routing.RequestOptions{
		DisableAutomaticTLS: options.DisableAutomaticTLS,
		EnableHiddenRoutes:  options.EnableHiddenRoutes,
		UnicastOnly:         unicastOnly,
	}, func(target RouteTarget, ttl bool, requested TransportType) (RouteTarget, error) {
		return selectRequestTransport(target, options.Transport, requested, ttl)
	})
	if err != nil {
		return RouteTarget{}, err
	}
	if appliedStrict && forward != nil && forward.requireSIP && m.RequestURI().Scheme() == "sips" {
		// A strict SIPS hop temporarily becomes the wire target. The
		// original SIP resource remains in the Route tail.
		strict, err := forwarding.CaptureStrictRoute(m)
		if err != nil {
			return RouteTarget{}, err
		}
		out.shared.forwardStrictRoute = strict
	}
	return selected, nil
}

// RestoreRequestRoute restores one previously prepared strict Route. It
// returns false if no rewrite exists. A stale rewrite returns ErrRouteChanged
// and is discarded, preserving the caller's current routing edits.
func (out *SendContext) RestoreRequestRoute() (bool, error) {
	if !out.live() || out.shared.strictRoute.Rewrite() == nil {
		return false, nil
	}
	if out.view != nil {
		return false, fmt.Errorf("%w: restoration requires an editable SIP request", ErrInvalidRoute)
	}
	restored, err := out.shared.strictRoute.Restore()
	if out.shared.strictRoute.Rewrite() == nil {
		out.shared.forwardStrictRoute = forwardStrictRoute{}
	}
	return restored, err
}

func selectRequestTransport(hop RouteTarget, transport *Transport, requested TransportType, ttl bool) (RouteTarget, error) {
	if transport == nil {
		return hop, nil
	}
	state := transport.state
	if state == nil {
		return RouteTarget{}, fmt.Errorf("%w: %w", ErrUnsuitableTransport, ErrTransportClosed)
	}
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := transport.checkTransportLocked(); err != nil {
		return RouteTarget{}, fmt.Errorf("%w: %w", ErrUnsuitableTransport, err)
	}
	info := state.info
	switch info.Type {
	case TransportUDP, TransportUDP6:
		if !state.datagram.Active() || !state.matchesUDPBindingLocked(transport.udpBinding) {
			return RouteTarget{}, fmt.Errorf("%w: %w", ErrUnsuitableTransport, ErrTransportUnavailable)
		}
	case TransportTCP, TransportTCP6, TransportTLS, TransportTLS6:
		stream := state.stream
		if stream == nil || (stream.Phase() != StreamConnecting && stream.Phase() != StreamConnected) {
			return RouteTarget{}, fmt.Errorf("%w: stream is unavailable", ErrUnsuitableTransport)
		}
	case TransportWS, TransportWS6, TransportWSS, TransportWSS6:
		if !state.webSocketReadyLocked() {
			return RouteTarget{}, fmt.Errorf("%w: %w", ErrUnsuitableTransport, ErrTransportUnavailable)
		}
	case TransportLoop, TransportLoopDatagram:
	default:
		return RouteTarget{}, fmt.Errorf("%w: invalid transport type", ErrUnsuitableTransport)
	}
	return routing.ValidateSelectedTransport(hop, info.Type, requested, ttl)
}
