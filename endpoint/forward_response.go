package endpoint

import (
	"context"
	"crypto/sha256"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// forwardResponseMatch is immutable after a forwarded request's admission.
// It retains the upstream registration identity without keeping its transaction live.
type forwardResponseMatch struct {
	upstreamGeneration uint64
	upstreamIdentity   [sha256.Size]byte
	downstreamIdentity [sha256.Size]byte
}

// PrepareForwardResponse copies a received response into an owned, editable
// send context and removes exactly its first Via value. The next Via is an
// independent read-only snapshot of the upstream hop. A nil Via selects
// local handling. The caller owns the send reference and this call submits
// no traffic. Keep in live through the call.
func (e *Endpoint) PrepareForwardResponse(in *ReceiveContext) (*SendContext, *sip.ViaHeader, error) {
	const op = "prepare forwarded SIP response"
	out, next, err := e.prepareForwardResponse(in)
	return out, next, endpointError(op, "", err)
}

func (e *Endpoint) prepareForwardResponse(in *ReceiveContext) (*SendContext, *sip.ViaHeader, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, nil, err
	}
	if in == nil || in.endpoint != e {
		return nil, nil, ErrInvalidTransaction
	}
	message, next, err := forwarding.PrepareResponse(in.message)
	if err != nil {
		return nil, nil, err
	}
	return newSendContext(e, message), next, nil
}

// SendForwardResponse submits a stateful proxy response through its original
// upstream server transaction. Call during a matched downstream response
// callback and keep upstream live through submission. A downstream 100 or
// a response with no remaining Via returns a zero result without sending.
// Other unbound, mismatched and retired responses return a local error.
// Pending delivery is reported through the upstream transaction's owner.
func (e *Endpoint) SendForwardResponse(ctx context.Context, in *ReceiveContext, upstream *Transaction) (TransportSendResult, bool, error) {
	const op = "send forwarded SIP response"
	if ctx == nil {
		return TransportSendResult{}, false, endpointError(op, "", ErrInvalidTransaction)
	}
	out, next, err := e.prepareForwardResponse(in)
	if err != nil {
		return TransportSendResult{}, false, endpointError(op, "", err)
	}
	defer func() {
		if out.live() {
			out.Release()
		}
	}()
	if next == nil || in.message.StatusCode() == 100 {
		return TransportSendResult{}, false, nil
	}
	if err := e.bindForwardResponse(in, upstream, out, next); err != nil {
		return TransportSendResult{}, false, endpointError(op, "", err)
	}
	if upstream.record.IsInviteServer() {
		return upstream.SendInviteResponse(ctx, out)
	}
	return upstream.SendResponse(ctx, out)
}

func (e *Endpoint) bindForwardResponse(in *ReceiveContext, upstream *Transaction, out *SendContext, via *sip.ViaHeader) error {
	if in.transaction == nil || in.transaction.record == nil || upstream == nil || upstream.record == nil {
		return ErrInvalidTransaction
	}
	down, up := in.transaction.record, upstream.record
	if down.endpoint != e || up.endpoint != e || down.Identity.Key.Role() != TransactionClient ||
		up.Identity.Key.Role() != TransactionServer {
		return ErrInvalidTransaction
	}
	protocol := transport.LookupType(string(via.Transport()))
	e.mu.Lock()
	match := down.forwardResponse
	live := !e.closing && down.Lane.Active() && down.registration.Valid() &&
		up.registration.Valid() && e.transactions.Find(up.Identity.Key) == up &&
		match.upstreamGeneration == up.resource.Generation()
	sameProtocol := up.server.ready && protocol != TransportUnspecified && up.server.viaProtocol == protocol
	flow := captureWebSocketResponseFlow(up.server.flow)
	e.mu.Unlock()
	if !live || !sameProtocol || match.upstreamGeneration == 0 {
		return ErrInvalidTransaction
	}
	if downstream, err := forwarding.WireIdentity(in.message); err != nil || downstream != match.downstreamIdentity {
		return ErrInvalidTransaction
	}
	next, err := forwarding.WireIdentity(out.Message())
	if err != nil || next != match.upstreamIdentity {
		return ErrInvalidTransaction
	}
	out.shared.forwardResponseIdentity = &next
	out.shared.webSocketResponse = flow
	return nil
}

func (r *transactionRecord) forwardingSendGuards(out *SendContext, guards transactionSendGuards) (transactionSendGuards, error) {
	forward := out.shared.forwardRequest
	if forward == nil {
		return guards, nil
	}
	if forward.endpoint != r.endpoint || r.Identity.Key.Role() != TransactionClient {
		return guards, ErrInvalidTransaction
	}
	if forward.upstreamGeneration == 0 {
		return guards, nil
	}

	var match forwardResponseMatch
	checkWire := guards.wire
	originalAdmission := guards.admitLocked
	guards.wire = func(wire []byte) error {
		if checkWire != nil {
			if err := checkWire(wire); err != nil {
				return err
			}
		}
		identity, err := forwarding.CaptureResponse(wire, r.Identity.Branch, forward.upstreamIdentity)
		if err != nil {
			return err
		}
		match = forwardResponseMatch{
			upstreamGeneration: forward.upstreamGeneration,
			upstreamIdentity:   forward.upstreamIdentity,
			downstreamIdentity: identity,
		}
		return nil
	}
	guards.admitLocked = func() error {
		if !out.live() || match.upstreamGeneration == 0 {
			return ErrInvalidTransaction
		}
		if originalAdmission != nil {
			if err := originalAdmission(); err != nil {
				return err
			}
		}
		r.forwardResponse = match
		return nil
	}
	return guards, nil
}

// The receive and send paths run serially in the transaction's event lane.
func (r *transactionRecord) acceptsForwardResponse(message *sip.Message) bool {
	match := r.forwardResponse
	if match.upstreamGeneration == 0 {
		return true
	}
	identity, err := forwarding.WireIdentity(message)
	return err == nil && identity == match.downstreamIdentity
}
