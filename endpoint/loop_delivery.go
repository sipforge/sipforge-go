package endpoint

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// TransportSendResult describes the local outcome of a submitted message.
type TransportSendResult = transport.SendResult

var errLoopSendFailed = errors.New("simulated loop send failure")
var errTransportContextDone = errors.New("SIP transport submission context ended")

// isTransportContextDone distinguishes the sender's cancellation marker
// from errors returned by application hooks.
func isTransportContextDone(err error) bool {
	return err == errTransportContextDone //nolint:errorlint // Avoid invoking application error hooks.
}

// loopWork tracks transport submissions under Endpoint.mu. Provisional and
// accepted work share the limits for operations and encoding storage.
type loopWork struct {
	deliveries  map[*loopDelivery]struct{}
	udpSends    int
	streamSends int
	bytes       int
}

func (e *Endpoint) transportOperationsFullLocked() bool {
	work := &e.loopWork
	return len(work.deliveries)+work.udpSends+work.streamSends+e.webSocket.receives >= e.limits.TransportOperations
}

type loopClaim struct {
	events   transport.LoopEvent
	cause    error
	complete func(*SendContext, TransportSendResult)
}

type loopDelivery struct {
	endpoint  *Endpoint
	transport *Transport
	hold      lifetime.Ref
	parser    *sip.Parser
	receive   func(*ReceiveContext)
	options   loopOptions
	decided   chan struct{}

	receiveTimer, completeTimer scheduler.Entry
	send                        *SendContext
	wire                        []byte
	charge                      int

	// These fields are protected by endpoint.mu once published.
	lifecycle transport.LoopLifecycle
	ctxDone   <-chan struct{}
	stopWatch chan struct{}
	complete  func(*SendContext, TransportSendResult)
}

// Send encodes and submits out to this explicitly selected transport. Use
// a concrete peer for UDP, the zero destination or the selected peer for
// TCP or TLS, and the zero destination for a loop. Populate a prepared request's
// Via before submitting it. A submission error leaves out with the caller.
// A 401 or 407 response with a CANCEL CSeq is rejected.
// Acceptance transfers out before any receive or completion callback. Network
// transmit hooks borrow out before acceptance.
// An admitted inline operation returns its local result and does not invoke
// done. An accepted TCP send returns pending. TLS may complete inline on an
// established stream with an idle writer and empty queue. A pending result is
// empty and invokes done once if supplied.
// Canceling ctx stops a pending local send. A successful loop send can still
// reflect later. The completion's send handle is borrowed. A stream completion
// must return before waiting for later completion callbacks on the same
// connection. Do not call Endpoint.Close from a send, receive or encoding
// callback. Independent submissions may overlap.
func (t *Transport) Send(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult)) (result TransportSendResult, pending bool, err error) {
	const op = "send on SIP transport"
	if t == nil || t.state == nil {
		return TransportSendResult{}, false, endpointError(op, "", ErrTransportClosed)
	}
	state := t.state
	if out.isDerivedCancel() || out.isDialogSuccessACK() || out.isRegistrationRequest() || isCancelChallenge(out.Message()) {
		state.endpoint.logDiagnosticError(ctx, LogDebug, "transport", "send", "transport send rejected", ErrInvalidTransaction)
		return TransportSendResult{}, false, endpointError(op, "", ErrInvalidTransaction)
	}
	if t.rejectsSecureRoute(out.Message()) || out.isSIPSForwardRequest() && !t.state.info.Secure {
		state.endpoint.logDiagnosticError(ctx, LogDebug, "transport", "send", "transport send rejected", ErrUnsuitableTransport)
		return TransportSendResult{}, false, endpointError(op, "", ErrUnsuitableTransport)
	}
	if err := t.validateWebSocketResponse(out); err != nil {
		return TransportSendResult{}, false, endpointError(op, "", err)
	}
	logger := state.endpoint.logger
	if logger.Enabled(LogDebug) || logger.Enabled(LogWarn) || logger.Enabled(LogError) {
		trace := logger.Capture(ctx)
		callerDone := done
		done = func(sent *SendContext, outcome TransportSendResult) {
			state.logDirectSend(trace, outcome, nil)
			if callerDone != nil {
				callerDone(sent, outcome)
			}
		}
		defer func() {
			if !pending {
				state.logDirectSend(trace, result, err)
			}
		}()
	}
	switch t.state.info.Type {
	case TransportUDP, TransportUDP6:
		result, err := t.sendUDP(ctx, out, destination)
		return result, false, endpointError(op, "", err)
	case TransportTCP, TransportTCP6, TransportTLS, TransportTLS6, TransportWS, TransportWS6, TransportWSS, TransportWSS6:
		result, pending, err := t.sendStream(ctx, out, destination, done)
		return result, pending, endpointError(op, "", err)
	case TransportLoop, TransportLoopDatagram:
		result, pending, err := t.sendLoop(ctx, out, destination, done)
		return result, pending, endpointError(op, "", err)
	default:
		return TransportSendResult{}, false, endpointError(op, "", ErrTransportClosed)
	}
}

func (state *transportState) logDirectSend(trace LogTraceContext, result TransportSendResult, admissionErr error) {
	logger := state.endpoint.logger
	if !logger.Permits(LogError) {
		return
	}
	cause := result.Err
	level, message := LogDebug, "transport send completed"
	if admissionErr != nil {
		cause, message = admissionErr, "transport send rejected"
	} else if cause != nil {
		message = "transport send failed"
		level = LogError
	}
	category := ""
	if cause != nil {
		category = diagnosticErrorCategory(cause)
		switch category {
		case "capacity":
			level = LogWarn
		case "canceled", "timeout", "closed", "invalid_replacement", "unsupported_extension":
			level = LogDebug
		}
	}
	if !logger.Enabled(level) {
		return
	}
	fields := [3]LogField{LogString("transport", state.info.Protocol), LogInt64("bytes", int64(result.Count))}
	n := 2
	if cause != nil {
		fields[n] = LogErrorCategory("error", category)
		n++
	}
	logger.LogCaptured(trace, level, "transport", "send", message, fields[:n]...)
}

func (t *Transport) rejectsSecureRoute(message *sip.Message) bool {
	return !t.state.info.Secure && message != nil && message.RequiresSecureRoute()
}

func isCancelChallenge(message *sip.Message) bool {
	if !cancelChallengeStatus(message.StatusCode()) {
		return false
	}
	_, method, err := transaction.CSeq(message, false)
	return err == nil && method.Kind() == sip.MethodCancel
}

func (t *Transport) sendLoop(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, error) {
	if t == nil || t.state == nil {
		return TransportSendResult{}, false, ErrTransportClosed
	}
	if ctx == nil || !out.live() || !out.ref.Valid() || out.Message() == nil {
		return TransportSendResult{}, false, errors.New("send requires a context and an owned prepared SIP message")
	}
	if destination != (netip.AddrPort{}) {
		return TransportSendResult{}, false, errors.New("local loop send has no network destination")
	}
	if err := t.state.endpoint.validateURIReplacement(out); err != nil {
		return TransportSendResult{}, false, err
	}
	ctxDone := ctx.Done()
	if loopContextDone(ctxDone) {
		return TransportSendResult{}, false, loopContextCause(ctx)
	}

	op := &loopDelivery{
		endpoint: t.state.endpoint, ctxDone: ctxDone, decided: make(chan struct{}),
	}
	if err := op.reserve(t); err != nil {
		return TransportSendResult{}, false, err
	}
	defer op.finish()
	defer func() {
		if !op.lifecycle.Committed() {
			close(op.decided)
			op.cancelTimers(transport.LoopReceive | transport.LoopComplete)
		}
	}()
	if err := op.encode(ctx, out.Message()); err != nil {
		return TransportSendResult{}, false, err
	}
	if err := validateURIReplacementWire(out, op.wire); err != nil {
		return TransportSendResult{}, false, err
	}
	reflect := !op.options.failure && !op.options.discard
	var delayed transport.LoopEvent
	if reflect && op.options.receiveDelay > 0 {
		if !op.schedule(transport.LoopReceive) {
			return TransportSendResult{}, false, ErrEndpointCapacity
		}
		delayed |= transport.LoopReceive
	}
	if op.options.completionDelay > 0 {
		if !op.schedule(transport.LoopComplete) {
			return TransportSendResult{}, false, ErrEndpointCapacity
		}
		delayed |= transport.LoopComplete
	}
	inlineReceive := reflect && delayed&transport.LoopReceive == 0
	pending := delayed&transport.LoopComplete != 0
	stopWatch, err := op.commit(ctx, out, delayed, inlineReceive && pending, done)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	if stopWatch != nil {
		go op.watchCancellation(ctx, ctxDone, stopWatch)
	}
	if !pending {
		defer op.releaseSend()
	}
	if inlineReceive {
		if pending {
			defer op.finishInlineReceive()
		}
		op.reflect()
	}
	if pending {
		return TransportSendResult{}, true, nil
	}
	return TransportSendResult{Count: len(op.wire)}, false, nil
}

func (op *loopDelivery) reserve(t *Transport) error {
	e := op.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return ErrEndpointClosed
	}
	options, hold, err := t.holdLoopLocked()
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if options.failure && options.completionDelay == 0 {
		err = errLoopSendFailed
	} else if e.transportOperationsFullLocked() {
		err = ErrEndpointCapacity
	}
	if err != nil {
		e.mu.Unlock()
		hold.Release()
		return err
	}
	op.options, op.hold = options, hold
	op.transport, op.receive, op.parser = t.state.borrowed, t.state.receive, e.parser
	op.lifecycle = transport.NewLoopLifecycle()
	if e.loopWork.deliveries == nil {
		e.loopWork.deliveries = make(map[*loopDelivery]struct{})
	}
	e.loopWork.deliveries[op] = struct{}{}
	e.mu.Unlock()
	return nil
}

func (op *loopDelivery) encode(ctx context.Context, message *sip.Message) error {
	charge, err := op.endpoint.reserveTransportEncoding(op.ctxDone, message)
	if errors.Is(err, errTransportContextDone) {
		return loopContextCause(ctx)
	}
	if err != nil {
		return err
	}
	op.charge = charge
	op.wire, err = encodeTransportMessage(message, charge)
	return err
}

func (e *Endpoint) reserveTransportEncoding(ctxDone <-chan struct{}, message *sip.Message) (int, error) {
	// Network transmit hooks run before reservation and may edit the CSeq.
	// Loop delivery shares this check but has no mutable transmit hook.
	if isCancelChallenge(message) {
		return 0, ErrInvalidTransaction
	}
	var hasVia bool
	for i := range message.HeaderCount() {
		header, _ := message.HeaderAt(i)
		name := header.WireName()
		if bytes.EqualFold(name, []byte("Via")) || bytes.EqualFold(name, []byte("v")) {
			if len(bytes.Trim(header.Value(), " \t")) == 0 {
				return 0, errors.New("cannot send a SIP message with an empty Via")
			}
			hasVia = true
		}
	}
	if message.IsRequest() && !hasVia {
		return 0, errors.New("cannot send a SIP request without Via")
	}
	capacity, err := message.RequiredCapacity()
	var sizeErr *sip.CapacityError
	unbounded := errors.As(err, &sizeErr) && sizeErr.Kind == sip.CapacitySizeUnavailable
	if err != nil && !unbounded {
		return 0, err
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return 0, ErrEndpointClosed
	}
	if loopContextDone(ctxDone) {
		e.mu.Unlock()
		return 0, errTransportContextDone
	}
	available := e.limits.TransportBytes - e.loopWork.bytes
	if unbounded {
		capacity = available
	}
	if capacity <= 0 || capacity > available {
		e.mu.Unlock()
		return 0, ErrEndpointCapacity
	}
	e.loopWork.bytes += capacity
	e.mu.Unlock()
	return capacity, nil
}

func encodeTransportMessage(message *sip.Message, capacity int) ([]byte, error) {
	allocation := make([]byte, capacity)
	n, err := message.WriteToBuffer(allocation)
	if err != nil {
		return nil, err
	}
	return allocation[:n:n], nil
}

func (op *loopDelivery) schedule(event transport.LoopEvent) bool {
	entry, delay := &op.receiveTimer, op.options.receiveDelay
	if event == transport.LoopComplete {
		entry, delay = &op.completeTimer, op.options.completionDelay
	}
	return op.endpoint.timers.Schedule(entry, delay, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
		<-op.decided
		op.dispatch(event, nil)
	})
}

func (op *loopDelivery) commit(ctx context.Context, out *SendContext, delayed transport.LoopEvent, inlineReceive bool, done func(*SendContext, TransportSendResult)) (<-chan struct{}, error) {
	e := op.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	if loopContextDone(op.ctxDone) {
		e.mu.Unlock()
		return nil, loopContextCause(ctx)
	}
	if !out.live() || !out.ref.Valid() {
		e.mu.Unlock()
		return nil, errors.New("prepared SIP message no longer has a live reference")
	}
	op.send = out.transfer("transport")
	var stopWatch chan struct{}
	if delayed&transport.LoopComplete != 0 {
		op.complete = done
		if op.ctxDone != nil {
			stopWatch = make(chan struct{})
			op.stopWatch = stopWatch
		}
	} else {
		op.ctxDone = nil
	}
	op.lifecycle.Commit(delayed, inlineReceive, stopWatch != nil)
	close(op.decided)
	e.mu.Unlock()
	return stopWatch, nil
}

func loopContextDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func loopContextCause(ctx context.Context) error {
	return cmp.Or(context.Cause(ctx), context.Canceled)
}

func (op *loopDelivery) watchCancellation(ctx context.Context, ctxDone, stop <-chan struct{}) {
	defer op.finish()
	select {
	case <-ctxDone:
		if !loopContextDone(stop) {
			op.dispatch(0, loopContextCause(ctx))
		}
	case <-stop:
	}
}

func (op *loopDelivery) dispatch(event transport.LoopEvent, cause error) {
	if claim := op.claim(event, cause); claim.events != 0 {
		op.run(claim)
	}
}

func (op *loopDelivery) claim(event transport.LoopEvent, cause error) loopClaim {
	e := op.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	var shutdown error
	if e.closing {
		shutdown = ErrEndpointClosed
	}
	event, cause = op.lifecycle.Claim(event, cause, shutdown, loopContextDone(op.ctxDone))
	claim := loopClaim{events: event, cause: cause}
	if event&transport.LoopComplete != 0 {
		claim.complete, op.complete = op.complete, nil
		if op.stopWatch != nil {
			close(op.stopWatch)
			op.stopWatch = nil
		}
		op.ctxDone = nil
	}
	return claim
}

func (op *loopDelivery) run(claim loopClaim) {
	defer op.finish()
	event, cause := claim.events, claim.cause
	if cause != nil {
		op.cancelTimers(event)
	} else if event&transport.LoopReceive != 0 {
		op.reflect()
	}
	if event&transport.LoopComplete != 0 {
		op.notify(claim.complete, cause)
	}
}

func (op *loopDelivery) finishInlineReceive() {
	e := op.endpoint
	e.mu.Lock()
	due := op.lifecycle.FinishInlineReceive()
	e.mu.Unlock()
	if due {
		if claim := op.claim(transport.LoopComplete, nil); claim.events != 0 {
			// Claim before launching so this ready completion stays charged.
			go op.run(claim)
		}
	}
}

func (op *loopDelivery) reflect() {
	var scratch sip.Scratch
	meta := receiveMetadata{datagramSize: len(op.wire), receivedAt: time.Now()}
	op.endpoint.receiveFrame(op.parser, op.wire, &scratch, op.transport, meta, op.charge, op.receive)
}

func (op *loopDelivery) notify(complete func(*SendContext, TransportSendResult), cause error) {
	defer op.releaseSend()
	if complete == nil {
		return
	}
	if cause == nil && op.options.failure {
		cause = errLoopSendFailed
	}
	result := TransportSendResult{Err: cause}
	if cause == nil {
		result.Count = len(op.wire)
	}
	borrowed := &SendContext{shared: op.send.shared, transport: op.transport, encoded: op.wire}
	defer func() { *borrowed = SendContext{} }()
	complete(borrowed, result)
}

func (op *loopDelivery) releaseSend() {
	op.send.Release()
	op.send = nil
}

func (op *loopDelivery) cancelTimers(events transport.LoopEvent) {
	if events&transport.LoopReceive != 0 {
		op.endpoint.timers.Cancel(&op.receiveTimer)
	}
	if events&transport.LoopComplete != 0 {
		op.endpoint.timers.Cancel(&op.completeTimer)
	}
}

func (op *loopDelivery) finish() {
	e := op.endpoint
	e.mu.Lock()
	last := op.lifecycle.Finish()
	e.mu.Unlock()
	if !last {
		return
	}
	op.hold.Release()
	op.wire = nil
	e.mu.Lock()
	e.loopWork.bytes -= op.charge
	delete(e.loopWork.deliveries, op)
	e.changed.Broadcast()
	e.mu.Unlock()
}

func (e *Endpoint) closeLoopWork() {
	e.mu.Lock()
	accepted := make([]*loopDelivery, 0, len(e.loopWork.deliveries))
	for op := range e.loopWork.deliveries {
		if op.lifecycle.Committed() {
			accepted = append(accepted, op)
		}
	}
	e.mu.Unlock()
	for _, op := range accepted {
		op.dispatch(0, nil)
	}
	e.mu.Lock()
	for len(e.loopWork.deliveries) != 0 || e.loopWork.udpSends != 0 || e.loopWork.streamSends != 0 {
		e.changed.Wait()
	}
	e.mu.Unlock()
}
