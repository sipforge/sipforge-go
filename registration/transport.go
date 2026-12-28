package registration

import (
	"context"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/transport"
)

// SetUDPTransport selects a live UDP socket on the client's endpoint for
// future registrations without an explicit per-send transport. A nil
// transport clears the selection. The client owns its hold until replacement,
// clearing or destruction. A retained restart keeps the socket selection.
// Keep the supplied transport live until this method returns.
func (r *Client) SetUDPTransport(transport *sipforge.Transport) error {
	const op = "set SIP registration UDP transport"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	if transport != nil && !transport.Info().Datagram {
		return endpointError(op, "", sipforge.ErrUnsuitableTransport)
	}
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return endpointError(op, "", ErrDestroyed)
	}
	held, err := r.port.HoldTransport(transport, true)
	if err != nil {
		r.mu.Unlock()
		return endpointError(op, "", err)
	}
	previous := r.boundUDP
	r.boundUDP = held
	r.mu.Unlock()
	previous.Release()
	return nil
}

// SetViaSentBy copies the host and port to use when a later REGISTER selects
// the associated network transport. On UDP the override is tied to the
// socket identity. Pass nil and a zero address to clear it. Keep the supplied
// transport live until this method returns.
func (r *Client) SetViaSentBy(selected *sipforge.Transport, address sipforge.PublishedAddress) error {
	const op = "set SIP registration Via sent-by"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	if len(address.Host) > r.port.TransportBytes() {
		return endpointError(op, "", sipforge.ErrEndpointCapacity)
	}
	if selected == nil && address != (sipforge.PublishedAddress{}) {
		return endpointError(op, "", sipforge.ErrUnsuitableTransport)
	}
	if selected != nil && (address.Port == 0 || !transport.ValidPublishedHost(address.Host)) {
		return endpointError(op, "", fmt.Errorf("%w: invalid Via sent-by address", sipforge.ErrUnsuitableTransport))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.destroyed {
		return endpointError(op, "", ErrDestroyed)
	}
	var flow sipforge.RegistrationFlow
	if selected != nil {
		var err error
		flow, err = r.port.Flow(selected)
		if err != nil {
			return endpointError(op, "", err)
		}
	}
	address.Host = strings.Clone(address.Host)
	r.viaFlow, r.viaSentBy = flow, address
	return nil
}

// LastTransport reports value metadata for the selected transport of the
// latest successful REGISTER. The report stays valid until it is replaced,
// released or destroyed. The snapshot grants no transport ownership.
func (r *Client) LastTransport() (TransportSnapshot, bool) {
	if r == nil {
		return TransportSnapshot{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastTransportSnapshot, r.lastTransport != nil
}

// ReleaseLastTransport clears the report and drops its hold on the
// transport. It is safe to call again. Transport selection and renewal
// keep their own holds.
func (r *Client) ReleaseLastTransport() {
	if r == nil {
		return
	}
	r.mu.Lock()
	held := r.lastTransport
	r.lastTransport, r.lastTransportSnapshot = nil, TransportSnapshot{}
	r.mu.Unlock()
	held.Release()
}

func (r *Client) acquireRegistrationTransport(explicit *sipforge.Transport) (*sipforge.Transport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if explicit == nil {
		explicit = r.boundUDP
	}
	return r.port.HoldTransport(explicit, false)
}

func (op *registrationOperation) selectRegistrationVia(attempt *registrationAttempt, transport *sipforge.Transport) (sipforge.PublishedAddress, error) {
	r := op.client
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != op || op.attempt != attempt || r.destroyed && !op.suppress {
		return sipforge.PublishedAddress{}, context.Canceled
	}
	held, flow, info, err := r.port.CaptureTransport(transport)
	if err != nil {
		return sipforge.PublishedAddress{}, err
	}
	if info.Info.Type.IsWebSocket() && op.options.Transport == nil {
		pinned, err := r.port.HoldTransport(held, false)
		if err != nil {
			held.Release()
			return sipforge.PublishedAddress{}, err
		}
		// Keep authentication continuation and scheduled refresh on the
		// same WebSocket. A lost connection requires explicit recovery.
		op.options.Transport = pinned
		op.pinnedTransport = true
	}
	attempt.transport = held
	attempt.transportSnapshot = TransportSnapshot(info)
	if r.viaFlow == flow {
		return r.viaSentBy, nil
	}
	return info.Published, nil
}

// installLastRegistrationTransportLocked moves the acknowledged attempt's
// transport into the report. Release the replaced hold outside r.mu.
func (r *Client) installLastRegistrationTransportLocked(attempt *registrationAttempt) *sipforge.Transport {
	if attempt == nil || attempt.transport == nil {
		return nil
	}
	snapshot := attempt.transportSnapshot
	if snapshot.Info.Reliable && !snapshot.Local.IsValid() {
		// A stream may have been connecting when Via was prepared.
		snapshot.Local = attempt.transport.LocalAddr()
	}
	old := r.lastTransport
	r.lastTransport, r.lastTransportSnapshot = attempt.transport, snapshot
	attempt.transport = nil
	return old
}

// clearRegistrationTransportsLocked detaches client-owned holds for release
// after unlocking. An active attempt and a refresh own separate holds.
func (r *Client) clearRegistrationTransportsLocked() (bound, last *sipforge.Transport) {
	bound, last = r.boundUDP, r.lastTransport
	r.boundUDP, r.lastTransport = nil, nil
	r.lastTransportSnapshot = TransportSnapshot{}
	r.viaFlow, r.viaSentBy = sipforge.RegistrationFlow{}, sipforge.PublishedAddress{}
	return bound, last
}
