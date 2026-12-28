package endpoint

import (
	"errors"
	"fmt"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// EnableReplaces advertises Replaces and enables structural admission on this
// endpoint. Call it outside endpoint callbacks. Verification of a valid
// request and authorization of its action belong to the application.
func (e *Endpoint) EnableReplaces() error {
	_, err := e.RegisterModule(Module{
		Name:           "sipforge.transfer.replaces",
		Priority:       -1,
		Start:          advertiseReplaces,
		ReceiveRequest: e.receiveReplaces,
	})
	if err == nil {
		e.logger.LogUntraced(LogInfo, "transfer", "enable", "SIP Replaces enabled")
	}
	return err
}

func advertiseReplaces(e *Endpoint) error {
	index, name := endpointCapabilityIndex(sip.HeaderSupported)
	tag := []byte("replaces")
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrEndpointClosed
	}
	entries, _ := e.capabilities[index].ListValues()
	if hasEndpointCapabilityValue(entries, tag, true) {
		return nil
	}
	capability, err := appendEndpointCapabilityValues(name, entries, [][]byte{tag}, e.limits.CapabilityItems)
	if err != nil {
		return err
	}
	e.capabilities[index] = capability
	return nil
}

func (e *Endpoint) receiveReplaces(in *ReceiveContext) bool {
	_, present, err := replacesRequestField(in.Message(), in.FrameBytes())
	if !present || err == nil {
		return false
	}
	method := in.message.Method().Kind()
	if method == sip.MethodAck {
		return true // ACK never receives a response.
	}
	if tx := in.Transaction(); tx != nil {
		e.sendReplacesRefusal(in, tx)
		return true
	}
	if key, err := transaction.WireKey(in.message); err == nil && e.receiveRegisteredTransaction(in, key, false, 0) {
		return true
	}
	if method == sip.MethodInvite {
		e.rejectReplacesInvite(in)
		return true
	}
	_, _, err = e.RespondStateful(e.statelessContext, in, 400, "", nil, nil, StatefulResponseOptions{
		OnEvent: terminateFailedReplacesRefusal,
		WithTransaction: func(tx *Transaction) {
			retireUnansweredReplaces(tx, e.TransactionTimers().TD)
		},
	})
	if errors.Is(err, ErrTransactionsDisabled) && method != sip.MethodCancel {
		_, _, _ = e.Respond(e.statelessContext, in, 400, "", nil, nil, ResponseSendOptions{}, nil)
	}
	return true
}

func (e *Endpoint) rejectReplacesInvite(in *ReceiveContext) {
	tx, err := e.NewInviteServerTransaction(in, InviteServerOptions{EarlyResponseGuaranteed: true}, terminateFailedReplacesRefusal)
	if errors.Is(err, ErrTransactionsDisabled) {
		_, _, _ = e.Respond(e.statelessContext, in, 400, "", nil, nil, ResponseSendOptions{}, nil)
		return
	}
	if err != nil {
		return
	}
	defer tx.Release()
	if err := tx.FeedRequest(in); err != nil {
		retireUnansweredReplaces(tx, 0)
		return
	}
	e.sendReplacesRefusal(in, tx)
}

func (e *Endpoint) sendReplacesRefusal(in *ReceiveContext, tx *Transaction) {
	out, err := e.NewResponse(in, 400, "")
	if err != nil {
		retireUnansweredReplaces(tx, 0)
		return
	}
	send := tx.SendResponse
	if tx.Info().Method.Kind() == sip.MethodInvite {
		send = tx.SendInviteResponse
	}
	result, pending, err := send(e.statelessContext, out)
	if err != nil {
		out.Release()
	}
	if err != nil || result.Err != nil {
		retireUnansweredReplaces(tx, 0)
	} else if pending {
		retireUnansweredReplaces(tx, e.TransactionTimers().TD)
	}
}

func terminateFailedReplacesRefusal(tx *Transaction, event TransactionEvent) {
	if event.Kind == TransactionTransportFailure {
		retireUnansweredReplaces(tx, 0)
	}
}

func retireUnansweredReplaces(tx *Transaction, delay time.Duration) {
	if err := tx.TerminateUnansweredAfter(delay, 500); errors.Is(err, ErrEndpointCapacity) {
		_ = tx.TerminateUnansweredAfter(0, 500)
	}
}

// ReplacesVerification reports the result of evaluating an incoming Replaces
// field. A nonzero StatusCode is the suggested rejection. A zero status with
// a nil Dialog is an ordinary INVITE. A matched Dialog is an owned handle
// that keeps the record alive even if its protocol state subsequently changes.
// A result with a Dialog must be released or have its ownership transferred.
type ReplacesVerification struct {
	Dialog     *Dialog
	StatusCode int
}

// Release drops this result's owned dialog handle. Serialize Release with all
// access to the result. To transfer ownership, move Dialog to the new owner
// and clear the field before releasing the result.
func (v *ReplacesVerification) Release() {
	if v == nil || v.Dialog == nil {
		return
	}
	dialog := v.Dialog
	v.Dialog = nil
	dialog.Release()
}

// VerifyReplaces checks a borrowed request and, for an eligible Replaces
// identity, acquires an owned handle under the dialog registry lock. Caller
// authorization and any response or change to a dialog are separate operations.
func (e *Endpoint) VerifyReplaces(in *ReceiveContext) (ReplacesVerification, error) {
	const op = "verify SIP Replaces"
	if e == nil || e.done == nil {
		return ReplacesVerification{}, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.endpoint != e || in.message == nil || !in.message.IsRequest() {
		return ReplacesVerification{}, endpointError(op, "", ErrInvalidDialog)
	}
	replaces, present, err := replacesRequestField(in.Message(), in.FrameBytes())
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ReplacesVerification{}, endpointError(op, "", ErrEndpointClosed)
	}
	if err != nil {
		return ReplacesVerification{StatusCode: 400}, nil
	}
	if !present {
		return ReplacesVerification{}, nil
	}
	match := e.dialogs.ReplacesMatch(replaces, retainedReplacementDialog)
	if match == nil {
		return ReplacesVerification{StatusCode: 481}, nil
	}
	if status := dialog.ReplacementStatus(match.Info, match.activity.FromInvite(), match.activity.InviteEnded(), replaces.EarlyOnly); status != 0 {
		return ReplacesVerification{StatusCode: status}, nil
	}
	dialog := match.retain("Replaces verification")
	if dialog == nil {
		return ReplacesVerification{StatusCode: 481}, nil
	}
	return ReplacesVerification{Dialog: dialog}, nil
}

// ReplacesHeader builds an owned Replaces field in the peer's tag orientation
// for this INVITE dialog. An early dialog can be selected only if the peer
// originated its INVITE. Callers must still choose and authorize the target of
// the new INVITE independently.
func (d *Dialog) ReplacesHeader(earlyOnly bool) (sip.Header, error) {
	const op = "prepare SIP Replaces field"
	if d == nil || d.record == nil {
		return sip.Header{}, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return sip.Header{}, endpointError(op, "", ErrEndpointClosed)
	}
	info, activeInvite := r.Info, r.activity.FromInvite() && !r.activity.InviteEnded()
	e.mu.Unlock()
	row, err := dialog.ReplacesHeader(info, activeInvite, earlyOnly)
	return row, endpointError(op, "", err)
}

// A last Release marks the resource retired before cleanup can acquire the
// endpoint lock and delete the index entry.
func retainedReplacementDialog(record *dialogRecord) bool {
	return !record.resource.Retired()
}

func replacesRequestField(message MessageView, frame []byte) (sip.ReplacesValue, bool, error) {
	value, present, err := dialog.ReplacesField(message, frame)
	if err != nil {
		return value, present, fmt.Errorf("%w: %w", ErrInvalidRequestHeader, err)
	}
	return value, present, nil
}
