package endpoint

import (
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
)

// CapabilitySupport describes a peer's advertised support for a complete value.
type CapabilitySupport = dialog.CapabilitySupport

const (
	CapabilityUnknown     = dialog.CapabilityUnknown
	CapabilitySupported   = dialog.CapabilitySupported
	CapabilityUnsupported = dialog.CapabilityUnsupported
)

// RemoteCapability looks up a complete value under ASCII case folding.
// It supports Accept, Allow and Supported. A missing field, unsupported kind
// or invalid dialog handle returns CapabilityUnknown.
func (d *Dialog) RemoteCapability(kind sip.HeaderType, value []byte) CapabilitySupport {
	_, name := endpointCapabilityIndex(kind)
	if d == nil || d.record == nil || name == "" {
		return CapabilityUnknown
	}
	r := d.record
	r.endpoint.mu.Lock()
	caps := r.remoteCaps
	r.endpoint.mu.Unlock()
	return caps.Support(kind, value)
}

// SetRemoteCapability replaces one typed remote Accept, Allow or Supported
// field. The dialog owns the new field on success. A rejected update leaves
// the previous value in place.
func (d *Dialog) SetRemoteCapability(header sip.Header) error {
	const op = "set remote SIP dialog capability"
	if d == nil || d.record == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	update, err := dialog.PrepareCapability(header, d.record.endpoint.limits.DialogBytes)
	if err != nil {
		return endpointError(op, "", dialogAdmissionError(err))
	}
	return endpointError(op, "", d.record.setRemoteCapabilities(update))
}

// ClearRemoteCapability removes one remote Accept, Allow or Supported field.
// Subsequent queries for that field report CapabilityUnknown.
func (d *Dialog) ClearRemoteCapability(kind sip.HeaderType) error {
	const op = "clear remote SIP dialog capability"
	if d == nil || d.record == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	update, err := dialog.RemoveCapability(kind)
	if err != nil {
		return endpointError(op, "", err)
	}
	return endpointError(op, "", d.record.setRemoteCapabilities(update))
}

// UpdateRemoteCapabilities replaces each remote Accept, Allow and Supported
// field present in message with its received rows. Strict updates also clear
// absent fields. Keep message storage live during the call. A rejected update
// leaves the existing set intact.
func (d *Dialog) UpdateRemoteCapabilities(message MessageView, strict bool) error {
	const op = "update remote SIP dialog capabilities"
	if d == nil || d.record == nil || message == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	update, err := dialog.PrepareCapabilities(message, d.record.endpoint.limits.DialogBytes, strict)
	if err != nil {
		return endpointError(op, "", dialogAdmissionError(err))
	}
	return endpointError(op, "", d.record.setRemoteCapabilities(update))
}

func dialogCapabilityRows(message MessageView, limit int) (dialog.Capabilities, int, error) {
	caps, size, err := dialog.ReadCapabilities(message, limit)
	return caps, size, dialogAdmissionError(err)
}

func (r *dialogRecord) setRemoteCapabilities(update dialog.CapabilityUpdate) error {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkDialogSettingsLocked(); err != nil {
		return err
	}
	caps, delta := r.remoteCaps.Apply(update)
	if err := r.changeDialogExtraLocked(delta); err != nil {
		return err
	}
	r.remoteCaps = caps
	return nil
}

func (r *dialogRecord) checkDialogSettingsLocked() error {
	switch {
	case r.endpoint.closing:
		return ErrEndpointClosed
	case r.Info.State == DialogTerminated:
		return ErrDialogState
	default:
		return nil
	}
}

// changeDialogExtraLocked adjusts the retained data charge before publishing a
// replacement. The old storage remains accounted until the check succeeds.
func (r *dialogRecord) changeDialogExtraLocked(delta int) error {
	e := r.endpoint
	return dialogAdmissionError(e.dialogs.ChangeExtra(&r.Branch, delta, e.limits.DialogBytes))
}

// SetUDPTransport selects a live UDP socket on the dialog's endpoint for
// subsequent submissions whose transport is omitted. The dialog retains the
// transport until replacement, clearing or final release of the dialog.
// A nil transport clears the selection. The configured Contact is preserved.
func (d *Dialog) SetUDPTransport(transport *Transport) error {
	const op = "set SIP dialog UDP transport"
	if d == nil || d.record == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	old, err := d.record.replaceDialogUDPTransport(transport)
	if old != nil {
		old.Release()
	}
	return endpointError(op, "", err)
}

func (r *dialogRecord) replaceDialogUDPTransport(transport *Transport) (*Transport, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkDialogSettingsLocked(); err != nil {
		return nil, err
	}
	var held *Transport
	if transport != nil {
		if transport.state == nil || transport.state.endpoint != e || !transport.state.info.Datagram ||
			!responseNetworkTransport(transport.state.info.Type) {
			return nil, ErrUnsuitableTransport
		}
		if err := checkDialogTransportLocked(transport); err != nil {
			return nil, err
		}
		held = transport.state.retainTransportLocked()
		if held == nil {
			return nil, ErrTransportClosed
		}
		// Pin the socket identity across a retained restart. A replacement
		// socket requires another explicit selection.
		held.udpBinding = transport.state.datagram.Generation()
	}
	old := r.boundUDP
	r.boundUDP = held
	return old, nil
}

// SetViaSentBy sets an owned Via sent-by address for submissions that select
// transport. The transport must be a live network transport on the dialog's
// endpoint. Pass nil and a zero address to clear the override.
func (d *Dialog) SetViaSentBy(transport *Transport, address PublishedAddress) error {
	const op = "set SIP dialog Via sent-by"
	if d == nil || d.record == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	return endpointError(op, "", d.record.setViaSentBy(transport, address))
}

func (r *dialogRecord) setViaSentBy(transport *Transport, address PublishedAddress) error {
	e := r.endpoint
	if len(address.Host) > e.limits.DialogBytes {
		return ErrEndpointCapacity
	}
	if transport != nil && (address.Port == 0 || !validUDPPublishedHost(address.Host)) {
		return fmt.Errorf("%w: invalid Via sent-by address", ErrUnsuitableTransport)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkDialogSettingsLocked(); err != nil {
		return err
	}
	var state *transportState
	if transport == nil {
		if address != (PublishedAddress{}) {
			return ErrUnsuitableTransport
		}
	} else {
		state = transport.state
		if state == nil || state.endpoint != e || !responseNetworkTransport(state.info.Type) {
			return ErrUnsuitableTransport
		}
		if err := checkDialogTransportLocked(transport); err != nil {
			return err
		}
	}
	if err := r.changeDialogExtraLocked(len(address.Host) - len(r.viaSentBy.Host)); err != nil {
		return err
	}
	address.Host = strings.Clone(address.Host)
	r.viaTransport, r.viaSentBy = state, address
	return nil
}

// acquireDialogSendRoute snapshots the selected transport and matching Via
// override under the endpoint lock. The caller releases the returned hold.
func (r *dialogRecord) acquireDialogSendRoute(transport *Transport) (*Transport, PublishedAddress, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkDialogSettingsLocked(); err != nil {
		return nil, PublishedAddress{}, err
	}
	if transport == nil {
		transport = r.boundUDP
	}
	if transport == nil || transport.state == nil || transport.state.endpoint != e ||
		!responseNetworkTransport(transport.state.info.Type) {
		return nil, PublishedAddress{}, ErrUnsuitableTransport
	}
	if err := checkDialogTransportLocked(transport); err != nil {
		return nil, PublishedAddress{}, err
	}
	held, err := e.holdStatelessTransportLocked(transport)
	if err != nil {
		return nil, PublishedAddress{}, err
	}
	state := transport.state
	if state.info.Datagram {
		held.udpBinding, held.udpRegistration = state.datagram.Generation(), state.datagram.Registration()
	}
	if state == r.viaTransport {
		return held, r.viaSentBy, nil
	}
	return held, PublishedAddress{}, nil
}

func checkDialogTransportLocked(transport *Transport) error {
	if err := transport.checkTransportLocked(); err != nil {
		return err
	}
	state := transport.state
	if state.info.Datagram && (!state.datagram.Active() ||
		!state.matchesUDPBindingLocked(transport.udpBinding) ||
		(transport.udpRegistration != nil && state.datagram.Registration() != transport.udpRegistration)) {
		return ErrTransportUnavailable
	}
	if state.info.Reliable && (state.stream == nil ||
		(state.stream.Phase() != StreamConnected && state.stream.Phase() != StreamConnecting)) {
		return ErrTransportUnavailable
	}
	return nil
}
