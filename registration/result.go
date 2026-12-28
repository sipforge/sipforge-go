package registration

import (
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func (op *registrationOperation) handleAttempt(attempt *registrationAttempt, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
	in := event.Receive
	if in != nil && event.StatusCode < 200 {
		return
	}
	var bindings []registrationSentBinding
	if in != nil && event.StatusCode >= 200 && event.StatusCode < 300 {
		receivedAt := time.Now()
		r := op.client
		r.mu.Lock()
		attempt.receivedAt = receivedAt
		bindings = attempt.bindings
		r.mu.Unlock()
	}
	result := registrationAttemptResult(attempt, op.draft, event, bindings)
	op.observeResult(attempt, result, in != nil ||
		(event.Kind == sipforge.TransactionTransportFailure && event.Previous == sipforge.TransactionNull))

	if in != nil && (result.Code == 401 || result.Code == 407 || result.Code == 423) {
		if request := op.registrationRetryRequest(attempt); request != nil {
			defer request.Release()
			var advanced bool
			var err error
			if result.Code == 423 {
				advanced, err = op.retryRegistrationInterval(attempt, request, receivedMessage(in))
			} else {
				advanced, err = op.retryRegistrationDigest(attempt, request, result)
			}
			if advanced {
				return
			}
			result.Err = err
		}
	}
	op.finish(result)
}

func registrationAttemptResult(attempt *registrationAttempt, draft *registrationDraft, event sipforge.TransactionEvent, bindings []registrationSentBinding) Result {
	result := Result{
		Code: event.StatusCode, Err: event.Err, CSeq: attempt.cseq,
		Unregister: draft.mode != Update,
	}
	if in := event.Receive; in != nil {
		result.Response = in.Message()
		message := receivedMessage(in)
		result.Reason = string(message.ReasonPhrase())
		_, topVia, _ := message.FindHeaderByType(sip.HeaderVia, 0)
		if via, ok := topVia.Via(); ok {
			if received := via.Received(); len(received) != 0 {
				result.ViaReceived, _ = netip.ParseAddr(string(received))
			}
			if state, port := via.RPort(); state == sip.ViaRPortNumbered {
				result.ViaRPort = port
			}
		}
		for i := range result.Response.HeaderCount() {
			header, _ := result.Response.HeaderAt(i)
			if header.Type() == sip.HeaderContact {
				result.Contacts = append(result.Contacts, header.Clone())
			}
		}
		result.Expires, _ = registrationInterval(message, "Expires", sip.HeaderExpires)
		if result.Err == nil && result.Code >= 200 && result.Code < 300 {
			matchRegistrationGrants(&result, bindings, draft.marker)
		}
		return result
	}
	if errors.Is(event.Err, sipforge.ErrTransactionTimeout) && event.StatusCode == 408 {
		result.Err = nil
	} else if event.Err != nil {
		result.Code = 503
		result.Reason = event.Err.Error()
	}
	return result
}

func receivedMessage(in *sipforge.ReceiveContext) *sip.Message {
	message, _ := in.Message().(*sip.Message)
	return message.ReadOnlyView()
}

func (op *registrationOperation) observeResult(attempt *registrationAttempt, result Result, observed bool) {
	r := op.client
	r.mu.Lock()
	cb := op.options.OnTransaction
	notify := observed && cb != nil && !result.Unregister &&
		r.active == op && op.attempt == attempt && !r.destroyed && !op.suppress
	r.mu.Unlock()
	if notify {
		// The terminal result owns its own lists even when the observer
		// edits the rows it receives.
		result.Contacts = slices.Clone(result.Contacts)
		for i := range result.Contacts {
			result.Contacts[i] = result.Contacts[i].Clone()
		}
		result.Bindings = slices.Clone(result.Bindings)
		for i := range result.Bindings {
			binding := &result.Bindings[i]
			binding.Request = binding.Request.Clone()
			binding.Response = binding.Response.Clone()
		}
		cb(r, result)
	}
}

// registrationInterval treats malformed or repeated singleton headers as
// invalid even when the SIP parser kept the rows for diagnostics.
func registrationInterval(message *sip.Message, name string, kind sip.HeaderType) (Expiry, error) {
	if _, _, present := message.FindHeaderByName([]byte(name), nil, 0); !present {
		return Expiry{}, nil
	}
	header, err := transaction.Singleton(message, name, "", kind)
	if err != nil {
		return Expiry{}, err
	}
	n, ok := header.NumericValue()
	if !ok {
		return Expiry{}, ErrInvalidRequest
	}
	return Expiry{Seconds: uint32(n), Present: true}, nil
}
