package endpoint

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
)

type streamSend struct {
	transportEncoding
	hold         lifetime.Ref
	send         *SendContext
	wire         []byte
	complete     func(*SendContext, TransportSendResult)
	afterRelease func(TransportSendResult)

	caller      context.Context
	callerDone  <-chan struct{}
	writeCtx    context.Context
	cancelWrite context.CancelCauseFunc
	stopWatch   chan struct{}
	watchDone   chan struct{}
}

func (t *Transport) sendStream(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, error) {
	return t.sendStreamWithCompletion(ctx, out, destination, done, nil, nil)
}

func (t *Transport) sendStreamWithCompletion(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult), afterRelease func(TransportSendResult), bodyWritten *atomic.Bool) (TransportSendResult, bool, error) {
	return t.sendEncodedStream(ctx, out, destination, done, afterRelease, transportEncodeOptions{bodyWritten: bodyWritten})
}

func (t *Transport) sendEncodedStream(ctx context.Context, out *SendContext, destination netip.AddrPort, done func(*SendContext, TransportSendResult), afterRelease func(TransportSendResult), options transportEncodeOptions) (TransportSendResult, bool, error) {
	if out.isDerivedCancel() && options.admitLocked == nil {
		return TransportSendResult{}, false, ErrInvalidTransaction
	}
	if ctx == nil || !out.live() || !out.ref.Valid() || out.Message() == nil {
		return TransportSendResult{}, false, errors.New("send requires a context and an owned prepared SIP message")
	}
	if err := t.validateWebSocketResponse(out); err != nil {
		return TransportSendResult{}, false, err
	}
	op := &streamSend{caller: ctx, complete: done, afterRelease: afterRelease}
	op.transportEncodeOptions = options
	return t.startStreamSend(op, out, destination)
}

// startStreamSend submits a prepared message or an already-owned raw extent.
// Raw storage stays charged to the surrounding stateless operation.
func (t *Transport) startStreamSend(op *streamSend, out *SendContext, destination netip.AddrPort) (TransportSendResult, bool, error) {
	state := t.state
	peer := state.stream.Peer()
	if destination != (netip.AddrPort{}) &&
		(destination.Port() != peer.Port() || destination.Addr().Unmap() != peer.Addr().Unmap()) {
		return TransportSendResult{}, false, errors.New("SIP send destination differs from the selected stream peer")
	}
	op.callerDone = op.caller.Done()
	originalDone := signaling.CallerDone(op.caller)
	if loopContextDone(op.callerDone) || loopContextDone(originalDone) {
		return TransportSendResult{}, false, signaling.Cause(op.caller)
	}
	op.transportEncoding = transportEncoding{
		endpoint: state.endpoint, transport: state.borrowed, destination: peer,
		originalDone: originalDone, transportEncodeOptions: op.transportEncodeOptions,
	}
	result, pending, err := t.submitStream(op, out)
	if isTransportContextDone(err) {
		return TransportSendResult{}, false, signaling.Cause(op.caller)
	}
	return result, pending, err
}

func (t *Transport) submitStream(op *streamSend, out *SendContext) (TransportSendResult, bool, error) {
	if err := t.reserveStreamSend(op); err != nil {
		return TransportSendResult{}, false, err
	}
	var accepted bool
	defer func() {
		if !accepted {
			op.release()
		}
	}()
	if out != nil {
		wire, err := op.prepare(op.callerDone, out)
		if err != nil {
			return TransportSendResult{}, false, err
		}
		op.wire = wire
	}
	if t.state.stream.ws != nil {
		size, err := sip.DatagramMessageLength(op.wire, t.state.stream.options.Framing)
		if err != nil {
			return TransportSendResult{}, false, err
		}
		if size != len(op.wire) {
			return TransportSendResult{}, false, errors.New("SIP WebSocket payload differs from its declared extent")
		}
	}
	inline, err := t.commitStreamSend(op, out)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	accepted = true
	if inline {
		defer op.release()
		if op.send != nil {
			defer op.send.Release()
		}
		defer op.stopCancellationWatch()
		return t.state.writeStream(op), false, nil
	}
	return TransportSendResult{}, true, nil
}

func (t *Transport) commitStreamSend(op *streamSend, out *SendContext) (bool, error) {
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkStreamSendLocked(); err != nil {
		return false, err
	}
	if op.canceled(op.callerDone) {
		return false, errTransportContextDone
	}
	if op.admitLocked != nil {
		if err := op.admitLocked(); err != nil {
			return false, err
		}
	}
	if out != nil {
		if !out.live() || !out.ref.Valid() {
			return false, errors.New("prepared SIP message no longer has a live reference")
		}
		op.send = out.transfer("transport")
	}
	// Raw I/O may attach cancellation callbacks to its parent. Give it only
	// a standard context and observe the caller's Done channel separately.
	op.writeCtx = context.Background()
	if op.callerDone != nil {
		op.writeCtx, op.cancelWrite = context.WithCancelCause(op.writeCtx)
		op.stopWatch, op.watchDone = make(chan struct{}), make(chan struct{})
		go op.watchCancellation(state)
	}
	stream := state.stream
	inline := stream.sends.Admit(op, stream.ws == nil && state.info.Secure && stream.Phase() == StreamConnected && stream.Ready())
	state.streamIdleChangedLocked()
	e.changed.Broadcast()
	return inline, nil
}

func (t *Transport) reserveStreamSend(op *streamSend) error {
	state := t.state
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := t.checkStreamSendLocked(); err != nil {
		return err
	}
	if e.transportOperationsFullLocked() {
		return ErrEndpointCapacity
	}
	hold, ok := state.resource.Retain("operation")
	if !ok {
		return ErrTransportClosed
	}
	op.hold = hold
	e.loopWork.streamSends++
	return nil
}

func (t *Transport) checkStreamSendLocked() error {
	if err := t.checkTransportLocked(); err != nil {
		return err
	}
	if stream := t.state.stream; stream.Phase() != StreamConnecting && stream.Phase() != StreamConnected {
		return errors.Join(ErrTransportUnavailable, stream.Err())
	}
	return nil
}

func (op *streamSend) watchCancellation(state *transportState) {
	defer close(op.watchDone)
	select {
	case <-op.stopWatch:
		return
	case <-op.callerDone:
	}
	op.cancelWrite(errTransportContextDone)
	if state.stream.ws != nil {
		// The WebSocket writer settles canceled sends in FIFO order.
		return
	}
	e := op.endpoint
	e.mu.Lock()
	stream := state.stream
	claimed := stream.Phase() != StreamDisconnected && !e.closing && stream.sends.Cancel(op)
	if claimed {
		state.streamIdleChangedLocked()
	}
	e.mu.Unlock()
	if claimed {
		op.settle(TransportSendResult{Err: loopContextCause(op.caller)})
	}
}

func (state *transportState) runStreamSends() {
	for {
		op, cause := state.nextStreamSend()
		if op == nil {
			return
		}
		if cause != nil && state.stream.ws != nil && op.canceled(op.callerDone) {
			cause = signaling.Cause(op.caller)
		}
		result := TransportSendResult{Err: cause}
		if cause == nil {
			result = state.writeStream(op)
		}
		op.stopCancellationWatch()
		op.settle(result)
	}
}

func (state *transportState) nextStreamSend() (*streamSend, error) {
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	stream := state.stream
	for {
		op, cause, wait := stream.sends.Claim(stream.Phase(), stream.Ready(), stream.TerminalReady(), e.closing, stream.Err())
		if !wait {
			return op, cause
		}
		e.changed.Wait()
	}
}

func (state *transportState) writeStream(op *streamSend) TransportSendResult {
	e := state.endpoint
	stream := state.stream
	e.mu.Lock()
	var unavailable error
	switch {
	case e.closing:
		unavailable = ErrEndpointClosed
	case stream.Phase() == StreamDisconnected:
		unavailable = cmp.Or(stream.Err(), ErrTransportUnavailable)
	}
	e.mu.Unlock()
	result := TransportSendResult{Err: unavailable}
	if unavailable == nil {
		result = state.transmitStream(op)
	}
	e.mu.Lock()
	stream.sends.FinishWrite()
	state.streamIdleChangedLocked()
	e.changed.Broadcast()
	for result.Err != nil && (e.closing || stream.Phase() == StreamDisconnected) && !stream.TerminalReady() {
		e.changed.Wait()
	}
	e.mu.Unlock()
	return result
}

func (state *transportState) transmitStream(op *streamSend) TransportSendResult {
	if op.canceled(op.callerDone) {
		return TransportSendResult{Err: signaling.Cause(op.caller)}
	}
	stream := state.stream
	ctx, cancel := context.WithTimeout(op.writeCtx, stream.options.WriteTimeout)
	defer cancel()
	if stream.ws != nil && op.bodyWritten != nil {
		// Once a WebSocket write starts, peer delivery can be uncertain even
		// when no complete SIP payload was confirmed.
		op.bodyWritten.Store(true)
	}
	write := stream.backend.WriteStream(ctx, op.wire)
	result := TransportSendResult{Count: write.Count, Err: write.Err}
	switch {
	case errors.Is(result.Err, errTransportContextDone):
		writeFailure := streamWriteFailure(result.Err)
		result.Err = loopContextCause(op.caller)
		if stream.ws != nil || state.info.Secure && writeFailure != nil {
			// The TLS backend retires on a failed record write even if it
			// could not confirm any plaintext progress.
			result.Err = errors.Join(result.Err, writeFailure)
			state.disconnectStream(result.Err)
		} else if result.Count > 0 && result.Count < len(op.wire) {
			state.disconnectStream(result.Err)
		} else if result.Count > 0 {
			state.streamWriteActivity()
		}
	case errors.Is(result.Err, socket.ErrIOCapacity):
		result.Err = streamIOError(result.Err)
	case result.Err != nil:
		state.disconnectStream(result.Err)
	case result.Count > 0:
		state.streamWriteActivity()
	}
	return result
}

// streamWriteFailure extracts backend failures joined with our cancellation
// marker before that marker is replaced by the caller's cause.
func streamWriteFailure(err error) error {
	if !errors.Is(err, errTransportContextDone) {
		return err
	}
	var failure error
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, reason := range joined.Unwrap() {
			if backend := streamWriteFailure(reason); backend != nil {
				failure = errors.Join(failure, backend)
			}
		}
	}
	return failure
}

func (op *streamSend) stopCancellationWatch() {
	if op.stopWatch != nil {
		close(op.stopWatch)
		<-op.watchDone
		op.cancelWrite(nil)
	}
}

func (op *streamSend) settle(result TransportSendResult) {
	op.notify(result)
	if op.afterRelease != nil {
		op.afterRelease(result)
	}
}

func (op *streamSend) notify(result TransportSendResult) {
	defer op.release()
	if op.send == nil {
		return
	}
	defer op.send.Release()
	if op.complete != nil {
		borrowed := &SendContext{shared: op.send.shared, transport: op.transport, destination: op.destination, encoded: op.wire}
		defer func() { *borrowed = SendContext{} }()
		op.complete(borrowed, result)
	}
}

func (op *streamSend) release() {
	e := op.endpoint
	defer func() {
		e.mu.Lock()
		e.loopWork.streamSends--
		e.loopWork.bytes -= op.charge
		e.changed.Broadcast()
		e.mu.Unlock()
	}()
	op.hold.Release()
}
