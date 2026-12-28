package invite

import (
	"context"
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type sessionEndKind uint8

const (
	endCancel sessionEndKind = iota + 1
	endRefuse
	endBye
)

// End is one prepared local session end. Its message is editable. Do not copy
// an End and serialize its operations with edits to the message. An accepted
// Send consumes the End. Release any End that stays unused.
type End struct {
	record  *sessionRecord
	out     *sipforge.SendContext
	cause   Cause
	kind    sessionEndKind
	sending bool
}

// PrepareEnd requests a local end. For a pending outgoing INVITE with no
// provisional response, it returns nil, nil and defers the matching CANCEL.
// In other eligible states the caller owns the returned, unsent End. A zero
// code selects the default local status for the current phase.
func (s *Session) PrepareEnd(cause Cause) (*End, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	cause.Received = false
	r.mu.Lock()
	role, state := r.role, r.state
	unavailable := r.end.automatic || r.end.participationEnded || r.end.bye != nil || r.end.pendingPeer != nil
	r.mu.Unlock()
	if unavailable {
		return nil, sipforge.ErrDialogState
	}
	var out *sipforge.SendContext
	var kind sessionEndKind
	switch {
	case role == sipforge.TransactionClient && (state == Calling || state == Early):
		kind = endCancel
		cause = defaultEndCause(cause, 487)
		out, err = r.prepareClientCancellation(cause)
	case role == sipforge.TransactionServer && (state == Null || state == Incoming || state == Early):
		kind = endRefuse
		cause = defaultEndCause(cause, 486)
		if cause.Code < 300 || cause.Code > 699 {
			return nil, fmt.Errorf("%w: invitation refusal requires a non-success status", sipforge.ErrInvalidTransaction)
		}
		out, err = s.PrepareResponse(cause.Code, cause.Reason, nil)
	case state == Confirmed || role == sipforge.TransactionServer && state == Connecting:
		kind = endBye
		cause = defaultEndCause(cause, 200)
		dialog := r.currentDialog()
		if dialog == nil {
			return nil, sipforge.ErrDialogState
		}
		defer dialog.Release()
		method, _ := sip.BorrowMethod([]byte("BYE"))
		out, err = dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
		if err == nil {
			err = setInitialBYEReason(out, cause.Code)
		}
	default:
		return nil, sipforge.ErrDialogState
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	if out == nil {
		return nil, nil
	}
	if !r.retain() {
		out.Release()
		return nil, sipforge.ErrDialogState
	}
	return &End{record: r, out: out, cause: cause, kind: kind}, nil
}

func defaultEndCause(cause Cause, code int) Cause {
	if cause.Code == 0 {
		cause.Code = code
	}
	if cause.Reason == "" {
		cause.Reason = sip.DefaultReasonPhrase(cause.Code)
	}
	return cause
}

// Message borrows the editable CANCEL, final response or BYE. It returns nil
// once Send begins or the End is released.
func (end *End) Message() *sip.Message {
	if end == nil || end.sending {
		return nil
	}
	return end.out.Message()
}

// Send submits the prepared end. A nil error transfers ownership, including
// a callee's BYE waiting for ACK. An immediate error preserves the End.
// The context applies to availability, route selection and the initial write.
func (end *End) Send(ctx context.Context) error {
	message := end.Message()
	if message == nil || ctx == nil {
		return sipforge.ErrDialogState
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	r := end.record
	var err error
	end.sending = true
	defer func() { end.sending = false }()
	switch end.kind {
	case endCancel:
		if !message.IsRequest() || message.Method().Kind() != sip.MethodCancel {
			return sipforge.ErrInvalidTransaction
		}
		err = r.submitClientCancellation(ctx, end.out, end.cause)
	case endRefuse:
		if message.IsRequest() || message.StatusCode() != end.cause.Code {
			return sipforge.ErrInvalidTransaction
		}
		err = r.submitServerRefusal(ctx, end.out, end.cause)
	case endBye:
		if !message.IsRequest() || message.Method().Kind() != sip.MethodBye {
			return sipforge.ErrInvalidTransaction
		}
		err = r.submitSessionBYE(ctx, end.out, end.cause)
	}
	if err == nil {
		end.out = nil
		end.record = nil
		r.release(false)
	}
	return err
}

// Release drops an unused End. It is safe on nil and previously released Ends.
func (end *End) Release() {
	if end == nil || end.sending || end.record == nil {
		return
	}
	end.out.Release()
	end.record.release(false)
	end.out, end.record = nil, nil
}
