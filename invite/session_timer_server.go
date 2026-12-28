package invite

import (
	"fmt"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func requestTimerFieldsForServer(policy SessionTimerPolicy, message sipforge.MessageView) (timerFields, error) {
	if policy == SessionTimerDisabled {
		return timerFields{
			supported: hasTimerHeaderOption(message, sip.HeaderSupported),
			required:  hasTimerHeaderOption(message, sip.HeaderRequire),
		}, nil
	}
	return parseTimerFields(message)
}

func verifyServerTimerPolicy(policy SessionTimerPolicy, message sipforge.MessageView) int {
	if policy == SessionTimerRequired && !hasTimerHeaderOption(message, sip.HeaderSupported) {
		return 421
	}
	if policy == SessionTimerDisabled && hasTimerHeaderOption(message, sip.HeaderRequire) {
		return 420
	}
	return 0
}

// A response uses the timer plan chosen when the request was accepted.
// Stop prevents local rearming and affects later requests while an admitted
// exchange can still return the response it already owed.
func (r *sessionRecord) timerFieldsForServerResponseLocked(response timerFields, rejected, code int) timerFields {
	if rejected != 0 {
		return serverTimerFailureFields(rejected, response)
	}
	switch {
	case code >= 200 && code < 300:
		return response
	case code == 422:
		return timerFields{minimum: max(r.options.SessionTimer.Minimum, r.timer.minimum, defaultTimerMinimum)}
	default:
		return timerFields{}
	}
}

func serverTimerFailureFields(code int, fields timerFields) timerFields {
	switch code {
	case 421:
		return timerFields{required: true}
	case 422:
		return timerFields{minimum: fields.minimum}
	default:
		return timerFields{}
	}
}

func (r *sessionRecord) writeServerTimerResponse(message *sip.Message, fields timerFields, rejected int) error {
	if !r.service.timerEnabled.Load() && rejected == 0 {
		return nil
	}
	if err := writeTimerFields(message, fields); err != nil {
		return err
	}
	if rejected == 420 {
		return setReliableToken(message, sip.HeaderUnsupported, "Unsupported", timerOption, true)
	}
	return nil
}

func serverTimerRejectionError(code int) error {
	return fmt.Errorf("%w: negotiation requires SIP %d %s", ErrInvalidSessionTimer, code, sip.DefaultReasonPhrase(code))
}

// INVITE stream admission publishes ordinary dialog state before the write
// settles. Timer epochs use the exact successful write and its immutable
// negotiation even if ACK has already released other response resources.
func (r *sessionRecord) confirmServerTimerWrite(dialogKey sipforge.DialogKey, txKey sipforge.TransactionKey, request, response timerFields, code int, initial bool) func(time.Time) {
	return func(at time.Time) {
		if !r.retain() {
			return
		}
		defer r.release(false)
		defer r.flushNotifications()
		r.mu.Lock()
		err := r.serverTimerSuccessLocked(dialogKey, request, response, at, initial)
		r.mu.Unlock()
		if err == nil {
			return
		}
		tx := r.service.endpoint.FindTransaction(txKey)
		if tx != nil {
			defer tx.Release()
			state := tx.Info().State
			r.reportTransaction(tx, sipforge.TransactionEvent{
				Kind: sipforge.TransactionProtocolTimer, Previous: state, State: state,
				StatusCode: code, TransmittedAt: at, Err: err,
			})
		}
	}
}
