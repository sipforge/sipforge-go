package endpoint

import (
	"context"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// StatefulResponseOptions controls callbacks for a composite server response.
type StatefulResponseOptions struct {
	// OnEvent observes ordinary server transaction events. The composite
	// final already owns response submission when Trying is reported.
	OnEvent TransactionHandler
	// WithTransaction borrows the same transaction after response admission.
	// Call Retain inside the callback to keep an independently owned handle.
	WithTransaction func(*Transaction)
	// ValidateResponse optionally checks the final response after transmit
	// hooks and before encoding. The callback borrows a read-only view.
	ValidateResponse func(MessageView) error
}

// RespondStateful constructs an ordinary non-INVITE final response, registers
// its server transaction and submits it using the received request's route.
// Keep in live through the call. The response owns the copied extra headers and
// body. The endpoint owns the transaction through its protocol timers.
// Immediate UDP acceptance delivers the Trying and Completed events inline
// when delivery succeeds. An admitted write can fail inline through the
// returned result. Deferred delivery reports its outcome to OnEvent.
// A locally generated 202 for REFER returns ErrInvalidTransaction.
func (e *Endpoint) RespondStateful(ctx context.Context, in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body, options StatefulResponseOptions) (TransportSendResult, bool, error) {
	const op = "respond with SIP transaction"
	result, pending, err := e.respondStateful(ctx, in, code, reason, extra, body, options)
	return result, pending, endpointError(op, "", err)
}

func (e *Endpoint) respondStateful(ctx context.Context, in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body, options StatefulResponseOptions) (TransportSendResult, bool, error) {
	if ctx == nil || in == nil || in.endpoint != e || in.message == nil || code < 200 || code > 699 || code == 408 {
		return TransportSendResult{}, false, ErrInvalidTransaction
	}
	if obsoleteReferResponse(string(in.message.Method().Token()), code) {
		return TransportSendResult{}, false, ErrInvalidTransaction
	}
	if in.transaction != nil {
		return TransportSendResult{}, false, ErrTransactionState
	}
	caller, err := e.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	identity, err := transaction.ServerIdentity(in.message, false)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	for _, header := range extra {
		switch strings.ToLower(string(header.WireName())) {
		case "from", "f", "to", "t", "call-id", "i", "cseq", "via", "v", "record-route":
			return TransportSendResult{}, false, fmt.Errorf("%w: extra response header %q conflicts with the request", ErrInvalidTransaction, header.WireName())
		}
	}
	out, err := e.prepareCompositeResponse(in, code, reason, extra, body)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	defer func() {
		if out.live() {
			out.Release()
		}
	}()

	// Reserve the final and claim the original receive before a lookup or
	// matching packet can use the new record.
	e.mu.Lock()
	tx, err := e.registerTransactionLocked(identity, nil, nil)
	if err != nil {
		e.mu.Unlock()
		e.logTransactionAdmission(err)
		return TransportSendResult{}, false, err
	}
	r := tx.record
	r.attachReceivedDialogLocked(in)
	r.server.compositeReserved = true
	event, hold := r.claimReceiveLocked(in)
	e.mu.Unlock()
	defer tx.Release()

	result, pending, err := r.sendCompositeFinal(caller, out, event, hold, options, serverResponseGuard{})
	if err == nil && options.WithTransaction != nil {
		options.WithTransaction(r.borrowed)
	}
	return result, pending, err
}

func (r *transactionRecord) sendCompositeFinal(caller transactionSendContext, out *SendContext, event TransactionEvent, hold lifetime.Ref, options StatefulResponseOptions, guard serverResponseGuard) (TransportSendResult, bool, error) {
	defer r.releaseEventLane(hold)
	handedOff := false
	defer func() {
		if !handedOff {
			guard.settleAdmission(false)
			r.retireInLane(TransactionLocalTermination, 0, nil)
		}
	}()
	if r.isDialogSubscriptionRefresh() {
		r.captureDialogServerRefresh(event.Receive)
	}
	if !r.captureServerRoute(event.Receive) {
		return TransportSendResult{}, false, ErrEndpointCapacity
	}
	if err := r.validateServerResponse(out.Message()); err != nil {
		return TransportSendResult{}, false, err
	}
	e := r.endpoint
	owned, cancel := caller.start(e.statelessContext)
	response := serverResponse{serverResponseGuard: guard, ctx: owned, cancel: cancel, done: owned.Done(), out: out,
		validate: options.ValidateResponse, trace: caller.trace}
	defer func() {
		if !handedOff {
			response.stop()
			if response.out != out && response.out.live() {
				response.out.Release()
			}
		}
	}()
	if response.canceled() {
		return TransportSendResult{}, false, signaling.Cause(response.ctx)
	}
	e.mu.Lock()
	if err := r.checkServerResponseLocked(true); err != nil {
		e.mu.Unlock()
		return TransportSendResult{}, false, err
	}
	if r.Identity.Method.Kind() == sip.MethodBye {
		r.dialog.acceptInviteBYEResponseLocked(out.Message())
	}
	response.out = out.transfer("transaction response")
	r.server.compositeReserved = false
	r.server.active, r.server.activeCancel = true, response.cancel
	r.owner = options.OnEvent
	e.mu.Unlock()

	r.notifyCompositeRequest(event)
	result, pending, err := r.startServerResponse(response, true)
	handedOff = err == nil
	return result, pending, err
}

func (r *transactionRecord) notifyCompositeRequest(event TransactionEvent) {
	if r.owner == nil {
		return
	}
	in := event.Receive
	in.transaction = r.borrowed
	defer func() { in.transaction = nil }()
	r.owner(r.borrowed, event)
}
