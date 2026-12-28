package registration

import (
	"context"
	"strconv"
	"sync/atomic"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

const defaultRegistrationRetries = 8

// Challenge is a single-use decision for one deferred REGISTER
// challenge. Copied values share the decision and readiness channel. The
// zero value is unavailable.
type Challenge struct {
	pending *atomic.Pointer[registrationChallenge]
	ready   <-chan struct{}
}

type registrationChallenge struct {
	token   *sipforge.DigestContinuation
	op      *registrationOperation
	attempt *registrationAttempt
	result  Result
	stop    func() bool
}

// Ready returns a channel that closes once the handler returns and the
// continuation is armed, declined, or fails to arm. Wait on this channel
// outside the challenge handler. Resume and Abandon report
// sipforge.ErrDigestContinuationUnavailable for unarmed decisions. A nil receiver or
// zero value returns a nil channel.
func (c *Challenge) Ready() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.ready
}

// Resume consumes the decision and tries to submit a renewed REGISTER. Keep
// the retained request and cloned response live through the call. A failed
// renewal completes the registration operation with the challenge status.
func (c *Challenge) Resume(out *sipforge.SendContext, response sipforge.MessageView) error {
	state := c.claim()
	if state == nil {
		return sipforge.ErrDigestContinuationUnavailable
	}
	if err := state.token.Resume(out, response); err != nil {
		state.result.Err = err
		state.op.finish(state.result)
		return err
	}
	return nil
}

// Abandon consumes the deferred decision and completes the operation with
// cancellation and its received challenge status.
func (c *Challenge) Abandon() error {
	state := c.claim()
	if state == nil {
		return sipforge.ErrDigestContinuationUnavailable
	}
	err := state.token.Abandon()
	state.result.Err = err
	if err == nil {
		state.result.Err = context.Canceled
	}
	state.op.finishDeferred(state.attempt, state.result)
	return err
}

func (c *Challenge) claim() *registrationChallenge {
	select {
	case <-c.Ready():
	default:
		return nil
	}
	state := c.pending.Swap(nil)
	if state != nil {
		state.stop()
	}
	return state
}

func (op *registrationOperation) registrationRetryLimit() int {
	if op.options.MaxRetries > 0 {
		return op.options.MaxRetries
	}
	return defaultRegistrationRetries
}

func (op *registrationOperation) registrationRetryRequest(attempt *registrationAttempt) *sipforge.SendContext {
	r := op.client
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != op || r.destroyed || op.attempt != attempt ||
		op.retries >= op.registrationRetryLimit() || context.Cause(op.ctx) != nil {
		return nil
	}
	return attempt.request.Retain()
}

func (op *registrationOperation) submitRegistrationRetry(attempt *registrationAttempt, out *sipforge.SendContext, minimum uint32) error {
	r := op.client
	r.mu.Lock()
	switch {
	case r.destroyed:
		r.mu.Unlock()
		return ErrDestroyed
	case r.active != op || op.attempt != attempt || op.retries >= op.registrationRetryLimit():
		r.mu.Unlock()
		return ErrInvalidRequest
	}
	op.retries++
	op.minimumExpiry = max(op.minimumExpiry, minimum)
	r.mu.Unlock()
	return op.submit(out)
}

func (op *registrationOperation) retryRegistrationDigest(attempt *registrationAttempt, request *sipforge.SendContext, result Result) (bool, error) {
	if op.digest == nil {
		return false, auth.ErrDigestUnavailableCredentials
	}

	var pending *atomic.Pointer[registrationChallenge]
	var token *sipforge.DigestContinuation
	var ready chan struct{}
	var handler sipforge.DigestChallengeHandler
	if callback := op.options.OnChallenge; callback != nil {
		handler = func(_ *auth.DigestClient, digestToken *sipforge.DigestContinuation, out *sipforge.SendContext, response sipforge.MessageView) bool {
			op.client.mu.Lock()
			active := op.client.active == op && !op.client.destroyed && !op.suppress
			op.client.mu.Unlock()
			if !active {
				return false
			}
			// The application can copy or overwrite its wrapper.
			decision := new(atomic.Pointer[registrationChallenge])
			notify := make(chan struct{})
			if !callback(op.client, &Challenge{pending: decision, ready: notify}, out, response) {
				close(notify)
				return false
			}
			pending, token, ready = decision, digestToken, notify
			return true
		}
	}
	prepared, err := request.HandleDigestChallenge(op.ctx, op.digest, result.Response, sipforge.DigestContinuationOptions{
		Handler: handler,
		Submit: func(out *sipforge.SendContext) error {
			return op.submitRegistrationRetry(attempt, out, 0)
		},
	})
	if ready != nil {
		defer close(ready)
	}
	if err != nil {
		return false, err
	}
	if pending != nil {
		// The callback already had access to the borrowed receive message.
		// The decision keeps only its independently owned result metadata.
		result.Response = nil
		state := &registrationChallenge{token: token, op: op, attempt: attempt, result: result}
		if err := op.deferRegistrationChallenge(pending, state); err != nil {
			_ = token.Abandon()
			return false, err
		}
		return true, nil
	}
	next, err := transaction.NextRetryCSeq(prepared.Message())
	if err == nil {
		index, _, _ := prepared.Message().FindHeaderByName([]byte("CSeq"), nil, 0)
		err = prepared.Message().ReplaceHeader(index, next)
	}
	if err == nil {
		err = op.submitRegistrationRetry(attempt, prepared, 0)
	}
	if err != nil {
		prepared.Release()
		return false, err
	}
	return true, nil
}

func (op *registrationOperation) deferRegistrationChallenge(pending *atomic.Pointer[registrationChallenge], state *registrationChallenge) error {
	r := op.client
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != op || r.destroyed || op.attempt != state.attempt {
		return ErrDestroyed
	}
	if err := context.Cause(op.ctx); err != nil {
		return err
	}
	op.deferred = true
	state.stop = context.AfterFunc(op.ctx, func() {
		// Wait for the decision to be published if cancellation races with
		// arming. Finishing runs outside the client lock.
		r.mu.Lock()
		canceled := pending.Swap(nil)
		r.mu.Unlock()
		if canceled != nil {
			_ = canceled.token.Abandon()
			canceled.result.Err = context.Cause(op.ctx)
			op.finishDeferred(canceled.attempt, canceled.result)
		}
	})
	pending.Store(state)
	return nil
}

func (op *registrationOperation) retryRegistrationInterval(attempt *registrationAttempt, request *sipforge.SendContext, response *sip.Message) (bool, error) {
	minimum, err := registrationInterval(response, "Min-Expires", sip.HeaderMinExpires)
	if err != nil || !minimum.Present || minimum.Seconds == 0 {
		return false, nil
	}

	message := request.Message()
	correct, err := registrationIntervalsBelowMinimum(message, minimum.Seconds, false)
	if err != nil || !correct {
		return false, err
	}
	next, err := transaction.NextRetryCSeq(message)
	if err != nil {
		return false, err
	}
	if _, err := request.RestoreRequestRoute(); err != nil {
		return false, err
	}
	if err := applyRegistrationCorrection(message, minimum.Seconds); err != nil {
		return false, err
	}
	if err := clearRegistrationDigestProofs(message); err != nil {
		return false, err
	}
	index, _, _ := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	if err := message.ReplaceHeader(index, next); err != nil {
		return false, err
	}

	renewed := request.Retain()
	if err := op.submitRegistrationRetry(attempt, renewed, minimum.Seconds); err != nil {
		renewed.Release()
		return false, err
	}
	return true, nil
}

// After interval correction, the wire guard requires an effective duration
// for each binding so a transmit hook cannot remove the established minimum.
func registrationIntervalsBelowMinimum(message *sip.Message, minimum uint32, requireExplicit bool) (bool, error) {
	expiry, err := registrationInterval(message, "Expires", sip.HeaderExpires)
	if err != nil {
		return false, err
	}
	contacts, err := registrationMessageContacts(message)
	if err != nil {
		return false, err
	}
	for _, header := range contacts {
		address, ok := header.Address()
		if !ok || address.Wildcard() {
			continue
		}
		effective := expiry
		if seconds, present := address.Expires(); present {
			effective = Expiry{Seconds: seconds, Present: true}
		}
		if !effective.Present {
			if requireExplicit {
				return true, nil
			}
			continue
		}
		if effective.Seconds > 0 && effective.Seconds < minimum {
			return true, nil
		}
	}
	return false, nil
}

func applyRegistrationCorrection(message *sip.Message, minimum uint32) error {
	var contacts []sip.Header
	for start := 0; ; {
		index, row, present := message.FindHeaderByName([]byte("Contact"), []byte("m"), start)
		if !present {
			break
		}
		start = index + 1
		var err error
		contacts, err = appendRegistrationContacts(contacts[:0], row)
		if err != nil {
			return err
		}
		corrected, changed, err := correctRegistrationContactRow(row, contacts, minimum)
		if err != nil {
			return err
		}
		if changed {
			if err := message.ReplaceHeader(index, corrected); err != nil {
				return err
			}
		}
	}

	expires, err := registrationInterval(message, "Expires", sip.HeaderExpires)
	if err != nil || (expires.Present && (expires.Seconds == 0 || expires.Seconds >= minimum)) {
		return err
	}
	var text [10]byte
	corrected, err := requestfields.Parse([]byte("Expires"), strconv.AppendUint(text[:0], uint64(minimum), 10))
	if err != nil {
		return err
	}
	if i, _, present := message.FindHeaderByName([]byte("Expires"), nil, 0); present {
		return message.ReplaceHeader(i, corrected)
	}
	return message.AppendHeader(corrected)
}

// correctRegistrationContactRow edits logical values together so a grouped
// field keeps its position and its Contact order on the next attempt.
func correctRegistrationContactRow(row sip.Header, contacts []sip.Header, minimum uint32) (sip.Header, bool, error) {
	changed := false
	for i, header := range contacts {
		address, ok := header.Address()
		if !ok || address.Wildcard() {
			continue
		}
		seconds, present := address.Expires()
		if !present || seconds == 0 || seconds >= minimum {
			continue
		}
		corrected, err := replaceRegistrationContactExpiry(header, minimum)
		if err != nil {
			return sip.Header{}, false, err
		}
		contacts[i] = corrected
		changed = true
	}
	if !changed {
		return row, false, nil
	}
	if len(contacts) == 1 {
		return contacts[0], true, nil
	}
	values := make([][]byte, len(contacts))
	for i, contact := range contacts {
		values[i] = contact.Value()
	}
	corrected, err := sip.NewGenericListHeader(row.WireName(), values)
	return corrected, true, err
}

// A corrected REGISTER is a new transaction. A previous qop proof carries a
// spent nonce count. Keep other authorization schemes and let the existing
// challenge path prepare a fresh Digest proof if the registrar asks for it.
func clearRegistrationDigestProofs(message *sip.Message) error {
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		header, _ := message.HeaderAt(i)
		if auth.IsDigestAuthorization(header) {
			if _, _, err := message.RemoveHeaderByType(header.Type(), i); err != nil {
				return err
			}
		}
	}
	return nil
}
