package endpoint

import (
	"net/netip"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
)

// ResponseRoute contains an independent host target and an optional observed
// peer for immediate submission on the receiving transport. The target's
// reference host preserves the Via sent-by host.
type ResponseRoute = routing.ResponseRoute

// ResponseRoute reads the received request's first typed Via. The result
// owns its host text. A valid ImmediatePeer means the incoming transport
// allowed immediate submission at the time of this snapshot. Use
// WithResponseTransport during the live receive scope to borrow that transport.
func (in *ReceiveContext) ResponseRoute() (ResponseRoute, error) {
	const op = "calculate SIP response route"
	state, via, err := in.responseRouteInput()
	if err != nil {
		return ResponseRoute{}, endpointError(op, "", err)
	}
	target, err := routing.ResponseTarget(via, state.info.Type)
	if err != nil {
		return ResponseRoute{}, endpointError(op, "", err)
	}
	state.endpoint.mu.Lock()
	peer := in.responsePeerLocked(state, via)
	state.endpoint.mu.Unlock()
	return ResponseRoute{
		Target:        target,
		ImmediatePeer: peer,
	}, nil
}

// WithResponseTransport calls use with the immediate peer and a transport
// borrowed through the live receive scope. Keep the context live throughout
// use. The borrowed transport must not escape the callback. A route without
// an immediate peer returns ErrTransportUnavailable. Submission can fail if
// the transport changes after this call rechecks availability. A response
// submitted from a clone remains bound to the UDP socket that received it.
func (in *ReceiveContext) WithResponseTransport(use func(*Transport, netip.AddrPort) error) error {
	const op = "use SIP response transport"
	if use == nil {
		return endpointError(op, "", ErrInvalidRoute)
	}
	state, via, err := in.responseRouteInput()
	if err != nil {
		return endpointError(op, "", err)
	}
	state.endpoint.mu.Lock()
	peer := in.responsePeerLocked(state, via)
	transport := state.borrowed
	if peer.IsValid() {
		// Ingress holds its socket registration through the callback. A
		// clone can outlive that registration and overlap a socket restart.
		var binding uint64
		if in.ref.Valid() {
			binding = in.meta.udpBinding
		}
		if binding != 0 || !state.registration.Valid() {
			transport = &Transport{state: state, scoped: true, udpBinding: binding}
		}
	}
	state.endpoint.mu.Unlock()
	if !peer.IsValid() {
		return endpointError(op, "", ErrTransportUnavailable)
	}
	if transport.scoped {
		defer func() { *transport = Transport{} }()
	}
	return use(transport, peer)
}

func (in *ReceiveContext) responseRouteInput() (*transportState, *sip.ViaHeader, error) {
	if in == nil || in.endpoint == nil || in.message == nil || !in.message.IsRequest() {
		return nil, nil, ErrInvalidRoute
	}
	if in.transport == nil || in.transport.state == nil || in.transport.state.endpoint != in.endpoint ||
		!responseNetworkTransport(in.transport.state.info.Type) {
		return nil, nil, ErrUnsuitableTransport
	}
	_, header, found := in.message.FindHeaderByType(sip.HeaderVia, 0)
	if !found {
		return nil, nil, ErrInvalidRoute
	}
	via, ok := header.Via()
	if !ok {
		return nil, nil, ErrInvalidRoute
	}
	return in.transport.state, via, nil
}

func (in *ReceiveContext) responsePeerLocked(state *transportState, via *sip.ViaHeader) netip.AddrPort {
	peer := in.meta.peer
	if !validResponsePeer(peer) || state.endpoint.closing || state.retired {
		return netip.AddrPort{}
	}
	// An actual receive callback borrows the transport's receive hold. An
	// owned clone has its own hold. Either can use a still-open withdrawn flow.
	if !state.registration.Valid() && !in.ref.Valid() && in.wire == nil {
		return netip.AddrPort{}
	}
	if state.info.Reliable {
		if stream := state.stream; stream != nil && stream.Phase() == StreamConnected && stream.Ready() && stream.backend != nil {
			return peer
		}
	} else if rport, _ := via.RPort(); len(via.MAddr()) == 0 && rport != sip.ViaRPortAbsent &&
		state.datagram.Active() && state.matchesUDPBindingLocked(in.meta.udpBinding) {
		return peer
	}
	return netip.AddrPort{}
}

func validResponsePeer(peer netip.AddrPort) bool {
	return peer.IsValid() && peer.Port() != 0 && !peer.Addr().Unmap().IsUnspecified()
}

func responseNetworkTransport(kind TransportType) bool {
	switch kind {
	case TransportUDP, TransportUDP6, TransportTCP, TransportTCP6, TransportTLS, TransportTLS6,
		TransportWS, TransportWS6, TransportWSS, TransportWSS6:
		return true
	default:
		return false
	}
}
