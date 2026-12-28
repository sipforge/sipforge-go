package endpoint

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
)

type transportEncodeOptions struct {
	maxWire     int
	bodyWritten *atomic.Bool
	validate    func(*sip.Message) error
	capture     func([]byte) error
	admitLocked func() error // Internal admission check under Endpoint.mu.
}

type transportEncoding struct {
	transportEncodeOptions
	endpoint     *Endpoint
	transport    *Transport
	destination  netip.AddrPort
	charge       int
	originalDone <-chan struct{}
}

func (op *transportEncoding) canceled(done <-chan struct{}) bool {
	return loopContextDone(done) || loopContextDone(op.originalDone)
}

func (t *Transport) sendUDP(ctx context.Context, out *SendContext, destination netip.AddrPort) (TransportSendResult, error) {
	return t.sendUDPWithLimit(ctx, out, destination, 0, nil)
}

func (t *Transport) sendUDPWithLimit(ctx context.Context, out *SendContext, destination netip.AddrPort, maxWire int, bodyWritten *atomic.Bool) (TransportSendResult, error) {
	return t.sendEncodedUDP(ctx, out, destination, transportEncodeOptions{maxWire: maxWire, bodyWritten: bodyWritten})
}

func (t *Transport) sendEncodedUDP(ctx context.Context, out *SendContext, destination netip.AddrPort, options transportEncodeOptions) (TransportSendResult, error) {
	if out.isDerivedCancel() && options.admitLocked == nil {
		return TransportSendResult{}, ErrInvalidTransaction
	}
	if ctx == nil || !out.live() || !out.ref.Valid() || out.Message() == nil {
		return TransportSendResult{}, errors.New("send requires a context and an owned prepared SIP message")
	}
	if err := validateUDPDestination(destination, t.state.info.Family); err != nil {
		return TransportSendResult{}, err
	}
	ctxDone := ctx.Done()
	originalDone := signaling.CallerDone(ctx)
	if loopContextDone(ctxDone) || loopContextDone(originalDone) {
		return TransportSendResult{}, signaling.Cause(ctx)
	}
	result, err := t.submitUDP(ctxDone, originalDone, out, destination, options)
	// Access the caller's context only after releasing endpoint reservations.
	if isTransportContextDone(err) {
		return TransportSendResult{}, signaling.Cause(ctx)
	}
	if isTransportContextDone(result.Err) {
		result.Err = signaling.Cause(ctx)
	}
	return result, err
}

func validateUDPDestination(destination netip.AddrPort, family AddressFamily) error {
	addr := destination.Addr().Unmap()
	if !destination.IsValid() || destination.Port() == 0 || addr.IsUnspecified() {
		return errors.New("UDP send requires a concrete peer and port")
	}
	if (family == AddressFamilyIPv4 && !addr.Is4()) || (family == AddressFamilyIPv6 && !addr.Is6()) {
		return errors.New("UDP peer address family does not match the transport")
	}
	return nil
}

func (t *Transport) submitUDP(ctxDone, originalDone <-chan struct{}, out *SendContext, destination netip.AddrPort, options transportEncodeOptions) (TransportSendResult, error) {
	reg, hold, err := t.reserveUDPWork()
	if err != nil {
		return TransportSendResult{}, err
	}
	op := transportEncoding{
		endpoint: t.state.endpoint, transport: t.state.borrowed, destination: destination,
		transportEncodeOptions: options, originalDone: originalDone,
	}
	defer op.finishUDP(hold)
	wire, err := op.prepare(ctxDone, out)
	if err != nil {
		return TransportSendResult{}, err
	}
	writeCtx, stop := udpWriteContext(ctxDone)
	defer stop()
	var taken *SendContext
	defer func() { taken.Release() }()
	result, err := reg.WriteUDPPrepared(writeCtx, wire, destination, func() error {
		e := op.endpoint
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := op.transport.state.checkUDPGenerationLocked(reg); err != nil {
			return err
		}
		if op.canceled(ctxDone) {
			return errTransportContextDone
		}
		if !out.live() || !out.ref.Valid() {
			return errors.New("prepared SIP message no longer has a live reference")
		}
		if op.admitLocked != nil {
			if err := op.admitLocked(); err != nil {
				return err
			}
		}
		taken = out.transfer("transport")
		return nil
	})
	if err != nil {
		op.endpoint.mu.Lock()
		generationErr := op.transport.state.checkUDPGenerationLocked(reg)
		op.endpoint.mu.Unlock()
		if generationErr != nil {
			return TransportSendResult{}, generationErr
		}
		if errors.Is(err, socket.ErrIOCapacity) {
			return TransportSendResult{}, &logging.OwnedError{Primary: ErrEndpointCapacity, Secondary: err}
		}
		return TransportSendResult{}, err
	}
	return TransportSendResult{Count: result.Count, Err: result.Err}, nil
}

func (t *Transport) reserveUDPWork() (*socket.Registration, lifetime.Ref, error) {
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkTransportLocked(); err != nil {
		return nil, lifetime.Ref{}, err
	}
	if !state.datagram.Active() || !state.matchesUDPBindingLocked(t.udpBinding) ||
		(t.udpRegistration != nil && t.udpRegistration != state.datagram.Registration()) {
		return nil, lifetime.Ref{}, ErrTransportUnavailable
	}
	if e.transportOperationsFullLocked() {
		return nil, lifetime.Ref{}, ErrEndpointCapacity
	}
	hold, ok := state.resource.Retain("operation")
	if !ok {
		return nil, lifetime.Ref{}, ErrTransportClosed
	}
	e.loopWork.udpSends++
	return state.datagram.Registration(), hold, nil
}

func (state *transportState) matchesUDPBindingLocked(binding uint64) bool {
	return state.datagram.Matches(binding)
}

func (op *transportEncoding) finishUDP(hold lifetime.Ref) {
	e := op.endpoint
	defer func() {
		e.mu.Lock()
		e.loopWork.udpSends--
		e.loopWork.bytes -= op.charge
		e.changed.Broadcast()
		e.mu.Unlock()
	}()
	hold.Release()
}

func (op *transportEncoding) prepare(ctxDone <-chan struct{}, out *SendContext) ([]byte, error) {
	modules, release, open := op.endpoint.acquireOpenModules()
	defer release()
	if !open {
		return nil, ErrEndpointClosed
	}
	if op.canceled(ctxDone) {
		return nil, errTransportContextDone
	}
	message := out.Message()
	if err := op.transmit(modules, out.shared, message, nil); err != nil {
		return nil, err
	}
	if err := op.endpoint.validateURIReplacement(out); err != nil {
		return nil, err
	}
	if op.transport.rejectsSecureRoute(message) {
		return nil, ErrUnsuitableTransport
	}
	if forward := out.shared.forwardRequest; forward != nil {
		constraint := forwarding.SchemeConstraint{PlainSIP: forward.requireSIP, SecureSIP: forward.requireSIPS}
		if err := constraint.ValidateWire(message, op.transport.state.info.Secure, out.shared.strictRoute.Rewrite(), out.shared.forwardStrictRoute); err != nil {
			return nil, err
		}
	}
	if op.validate != nil {
		if err := op.validate(message); err != nil {
			return nil, err
		}
	}
	if expected := out.shared.forwardResponseIdentity; expected != nil {
		actual, err := forwarding.WireIdentity(message)
		if err != nil || actual != *expected {
			return nil, ErrInvalidTransaction
		}
	}
	charge, err := op.endpoint.reserveTransportEncoding(ctxDone, message)
	if err != nil {
		return nil, err
	}
	op.charge = charge
	if op.bodyWritten != nil && !message.BodyReplayable() {
		// Choose reliable transport before calling a one-shot writer when
		// the endpoint's available workspace cannot guarantee a UDP fit.
		if op.maxWire > 0 && charge > op.maxWire {
			return nil, ErrStatelessDatagramSize
		}
		op.bodyWritten.Store(true)
	}
	wire, err := encodeTransportMessage(message, charge)
	if err != nil {
		return nil, err
	}
	if err := validateURIReplacementWire(out, wire); err != nil {
		return nil, err
	}
	if op.maxWire > 0 && len(wire) > op.maxWire {
		return nil, ErrStatelessDatagramSize
	}
	if op.canceled(ctxDone) {
		return nil, errTransportContextDone
	}
	if err := op.transmit(modules, out.shared, message, wire); err != nil {
		return nil, err
	}
	if op.capture != nil {
		if err := op.capture(wire); err != nil {
			return nil, err
		}
	}
	return wire, nil
}

func (op *transportEncoding) transmit(modules []*moduleRegistration, shared *sendState, message *sip.Message, wire []byte) error {
	var view *sip.Message
	for _, entry := range slices.Backward(modules) {
		var hook func(*SendContext) error
		switch {
		case wire == nil && message.IsRequest():
			hook = entry.module.TransmitRequest
		case wire == nil:
			hook = entry.module.TransmitResponse
		case message.IsRequest():
			hook = entry.module.EncodedRequest
		default:
			hook = entry.module.EncodedResponse
		}
		if hook == nil {
			continue
		}
		if wire != nil && view == nil {
			view = message.ReadOnlyView()
		}
		if err := op.invokeHook(hook, entry.module.Name, shared, view, wire); err != nil {
			return err
		}
	}
	return nil
}

func (op *transportEncoding) invokeHook(hook func(*SendContext) error, module string, shared *sendState, view *sip.Message, wire []byte) error {
	borrowed := &SendContext{
		shared: shared, transport: op.transport, destination: op.destination,
		view: view, encoded: wire,
	}
	defer func() { *borrowed = SendContext{} }()
	return endpointError("transmit SIP message", module, hook(borrowed))
}

// Socket cancellation uses a standard owned context. A caller implementation
// of AfterFunc must not run while the send is counted by Endpoint.Close.
func udpWriteContext(callerDone <-chan struct{}) (context.Context, func()) {
	if callerDone == nil {
		return context.Background(), func() {}
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	released := make(chan struct{})
	go func() {
		defer close(released)
		select {
		case <-callerDone:
			cancel(errTransportContextDone)
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		cancel(nil)
		<-released
	}
}
