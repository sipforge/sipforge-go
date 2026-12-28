package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/network"
	"github.com/sipforge/sipforge-go/signaling"
)

// ErrStatelessDatagramSize indicates that the request exceeds the UDP size
// limit or a one-shot body cannot be bounded within it before encoding.
var ErrStatelessDatagramSize = signaling.ErrDatagramSize

// StatelessOptions configures a structured stateless submission.
type StatelessOptions struct {
	// Transport selects an existing endpoint transport. Keep the handle
	// valid through admission.
	Transport *Transport
	// TLSClientPolicy supplies the immutable policy for a newly acquired
	// TLS flow. Automatic acquisition with a nil policy uses the route
	// reference identity and system roots. For an explicitly selected
	// outgoing TLS flow, check its configured identity when choosing it.
	// A supplied policy must match that flow's immutable client policy.
	TLSClientPolicy *TLSClientPolicy
	// EnableHiddenRoutes enables the local first-Route omission profile.
	EnableHiddenRoutes bool
	// DisableRPort suppresses the bare rport on a generated UDP Via.
	DisableRPort bool
}

// StatelessResult describes one local delivery attempt. Candidate is empty
// when no socket candidate was reached. CanContinue applies to a failed
// request attempt that can advance to an alternate candidate.
type StatelessResult struct {
	TransportSendResult
	Candidate   LocationCandidate
	CanContinue bool
}

// StatelessCompletion borrows the submitted message for one delivery result.
// Return true to continue a request when CanContinue is set. Call Endpoint.Close
// outside the callback. Independent submissions may complete concurrently.
type StatelessCompletion func(*SendContext, StatelessResult) bool

type statelessOperation struct {
	endpoint                 *Endpoint
	trace                    LogTraceContext
	ctx                      context.Context
	cancel                   context.CancelCauseFunc
	selected                 *Transport
	out                      *SendContext
	rawBytes                 int
	delivery                 signaling.Delivery
	bodyWritten              atomic.Bool
	routeDiagnosticsDeferred bool
	locationDiagnostics      *logging.Deferred
}

func (op *statelessOperation) canceled() bool {
	return loopContextDone(op.ctx.Done()) || loopContextDone(signaling.CallerDone(op.ctx))
}

func (op *statelessOperation) cancellationCause() error {
	if !op.canceled() {
		return nil
	}
	return signaling.Cause(op.ctx)
}

func (e *Endpoint) beginStateless(ctx context.Context, selected *Transport, rawBytes int) (*statelessOperation, error) {
	if e == nil || e.done == nil {
		return nil, ErrEndpointClosed
	}
	if ctx == nil {
		return nil, errors.New("stateless send requires a context")
	}
	callerDone := ctx.Done()
	if loopContextDone(callerDone) {
		return nil, network.Cancellation(ctx)
	}
	deadline, hasDeadline := ctx.Deadline()
	child, cancel := context.WithCancelCause(e.statelessContext)
	owned := signaling.NewContext(child, ctx, callerDone, deadline, hasDeadline)
	op, err := e.reserveStateless(owned, cancel, selected, rawBytes)
	if err != nil {
		cancel(nil)
		if e.logger.Permits(LogWarn) && diagnosticErrorCategory(err) == "capacity" {
			e.logDiagnosticError(ctx, LogWarn, "stateless", "submit", "stateless send capacity exhausted", err)
		}
		return nil, err
	}
	if e.logger.Enabled(LogDebug) || e.logger.Enabled(LogWarn) || e.logger.Enabled(LogError) {
		op.trace = e.logger.Capture(ctx)
	}
	signaling.WatchCaller(child, cancel, ctx, callerDone)
	return op, nil
}

func (e *Endpoint) reserveStateless(ctx context.Context, cancel context.CancelCauseFunc, selected *Transport, rawBytes int) (*statelessOperation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if e.statelessOperations >= e.limits.StatelessOperations || rawBytes > e.limits.TransportBytes-e.loopWork.bytes {
		return nil, ErrEndpointCapacity
	}
	var held *Transport
	if selected != nil {
		var err error
		held, err = e.holdStatelessTransportLocked(selected)
		if err != nil {
			return nil, err
		}
	}
	e.statelessOperations++
	e.loopWork.bytes += rawBytes
	return &statelessOperation{endpoint: e, ctx: ctx, cancel: cancel, selected: held, rawBytes: rawBytes}, nil
}

func (op *statelessOperation) accept(out *SendContext) {
	op.out = out.transfer("stateless")
}

func (op *statelessOperation) release() {
	op.cancel(nil)
	op.out.Release()
	op.selected.Release()
	e := op.endpoint
	e.mu.Lock()
	e.statelessOperations--
	e.loopWork.bytes -= op.rawBytes
	e.changed.Broadcast()
	e.mu.Unlock()
}

func (op *statelessOperation) finish(result TransportSendResult) {
	defer op.release()
	op.delivery.Finish(result)
	logger := op.endpoint.logger
	if result.Err == nil {
		if logger.Enabled(LogDebug) {
			logger.LogCaptured(op.trace, LogDebug, "stateless", "complete", "stateless send completed", LogInt64("bytes", int64(result.Count)))
		}
		return
	}
	if logger.Enabled(LogError) || logger.Enabled(LogWarn) || logger.Enabled(LogDebug) {
		category := diagnosticErrorCategory(result.Err)
		level := LogError
		switch category {
		case "canceled", "closed", "timeout", "invalid_replacement", "unsupported_extension":
			level = LogDebug
		case "capacity":
			level = LogWarn
		}
		if logger.Enabled(level) {
			logger.LogCaptured(op.trace, level, "stateless", "complete", "stateless send failed",
				LogErrorCategory("error", category), LogInt64("bytes", int64(result.Count)))
		}
	}
}

func (op *statelessOperation) outcome() (TransportSendResult, bool, error) {
	result, pending := op.delivery.Outcome()
	return result, pending, nil
}

func (e *Endpoint) waitStatelessOperations() {
	e.mu.Lock()
	for e.statelessOperations != 0 {
		e.changed.Wait()
	}
	e.mu.Unlock()
}

func (op *statelessOperation) locate(target RouteTarget, complete func([]LocationCandidate, error)) {
	settle := func(candidates []LocationCandidate, err error) {
		if cause := op.cancellationCause(); cause != nil {
			complete(nil, cause)
			return
		}
		complete(candidates, err)
	}
	if cause := op.cancellationCause(); cause != nil {
		complete(nil, cause)
		return
	}
	if err := op.endpoint.locate(op.ctx, target, settle, false, &op.trace, !op.routeDiagnosticsDeferred, op.locationDiagnostics); err != nil {
		settle(nil, err)
	}
}

// holdStatelessTransport keeps the physical UDP binding when the caller
// supplies a response-scope handle.
func (e *Endpoint) holdStatelessTransport(t *Transport) (*Transport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.holdStatelessTransportLocked(t)
}

func (e *Endpoint) holdStatelessTransportLocked(t *Transport) (*Transport, error) {
	if t == nil || t.state == nil || t.state.endpoint != e {
		return nil, ErrUnsuitableTransport
	}
	if err := t.checkTransportLocked(); err != nil {
		return nil, err
	}
	if !responseNetworkTransport(t.state.info.Type) {
		return nil, ErrUnsuitableTransport
	}
	held := t.state.retainTransportLocked()
	if held == nil {
		return nil, ErrTransportClosed
	}
	held.udpBinding = t.udpBinding
	return held, nil
}

func (op *statelessOperation) acquire(candidate LocationCandidate, referenceHost string, policy *TLSClientPolicy) (*Transport, func(), error) {
	if cause := op.cancellationCause(); cause != nil {
		return nil, nil, cause
	}
	e := op.endpoint
	var t *Transport
	var err error
	if op.selected != nil {
		if op.selected.Info().Type != candidate.Transport {
			return nil, nil, ErrUnsuitableTransport
		}
		if candidate.Transport.Info().Secure {
			t, err = e.acquireTLS(candidate.Address, TLSAcquireOptions{Selected: op.selected, Policy: policy}, !op.routeDiagnosticsDeferred)
			err = endpointError("acquire TLS transport", "", err)
		} else {
			t, err = e.holdStatelessTransport(op.selected)
		}
	} else {
		switch candidate.Transport {
		case TransportUDP, TransportUDP6:
			return e.acquireStatelessUDP(candidate.Transport)
		case TransportTCP, TransportTCP6:
			t, err = e.acquireTCP(candidate.Address, TCPAcquireOptions{}, !op.routeDiagnosticsDeferred, startTCPConnector)
			err = endpointError("acquire TCP transport", "", err)
		case TransportTLS, TransportTLS6:
			if policy == nil {
				if referenceHost == "" {
					referenceHost = candidate.Address.Addr().Unmap().WithZone("").String()
				}
				policy, err = NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: referenceHost})
				if err != nil {
					return nil, nil, err
				}
			}
			t, err = e.acquireTLS(candidate.Address, TLSAcquireOptions{Policy: policy}, !op.routeDiagnosticsDeferred)
			err = endpointError("acquire TLS transport", "", err)
		default:
			err = ErrUnsuitableTransport
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if t.Info().Type != candidate.Transport {
		t.Release()
		return nil, nil, ErrUnsuitableTransport
	}
	if t.state.stream != nil && t.state.stream.Peer() != candidate.Address {
		peer := t.state.stream.Peer()
		if peer.Port() != candidate.Address.Port() || peer.Addr().Unmap() != candidate.Address.Addr().Unmap() {
			t.Release()
			return nil, nil, ErrUnsuitableTransport
		}
	}
	if t.state.info.Datagram {
		e.mu.Lock()
		active := t.state.datagram.Active() &&
			t.state.matchesUDPBindingLocked(t.udpBinding)
		t.udpRegistration = t.state.datagram.Registration()
		e.mu.Unlock()
		if !active {
			t.Release()
			return nil, nil, ErrTransportUnavailable
		}
	}
	return t, t.Release, nil
}

func (op *statelessOperation) attempt(t *Transport, peer netip.AddrPort, maxUDPBytes int, done func(TransportSendResult)) (TransportSendResult, bool, error) {
	return op.attemptEncoded(t, peer, transportEncodeOptions{maxWire: maxUDPBytes}, done)
}

func (op *statelessOperation) attemptEncoded(t *Transport, peer netip.AddrPort, options transportEncodeOptions, done func(TransportSendResult)) (TransportSendResult, bool, error) {
	if t == nil || t.state == nil {
		return TransportSendResult{}, false, ErrTransportClosed
	}
	out := op.out.Retain()
	if out == nil {
		return TransportSendResult{}, false, errors.New("stateless submit requires an accepted message")
	}
	defer func() {
		if out.live() {
			out.Release()
		}
	}()
	if t.rejectsSecureRoute(out.Message()) {
		return TransportSendResult{}, false, ErrUnsuitableTransport
	}
	op.logSendAttempt(t.state.info.Protocol)
	options.bodyWritten = &op.bodyWritten
	switch t.Info().Type {
	case TransportUDP, TransportUDP6:
		result, err := t.sendEncodedUDP(op.ctx, out, peer, options)
		return result, false, err
	case TransportTCP, TransportTCP6, TransportTLS, TransportTLS6:
		return t.sendEncodedStream(op.ctx, out, peer, nil, done, options)
	default:
		return TransportSendResult{}, false, fmt.Errorf("%w: unsupported stateless transport", ErrUnsuitableTransport)
	}
}

func (op *statelessOperation) logSendAttempt(protocol string) {
	if !op.routeDiagnosticsDeferred && op.endpoint.logger.Enabled(LogDebug) {
		op.endpoint.logger.LogCaptured(op.trace, LogDebug, "stateless", "send", "stateless send attempted",
			LogString("transport", protocol))
	}
}

func (op *statelessOperation) notify(complete StatelessCompletion, t *Transport, candidate LocationCandidate, result TransportSendResult, canContinue bool) bool {
	if complete == nil {
		return false
	}
	view := &SendContext{shared: op.out.shared, transport: t, destination: candidate.Address}
	defer func() { *view = SendContext{} }()
	return complete(view, StatelessResult{TransportSendResult: result, Candidate: candidate, CanContinue: canContinue})
}
