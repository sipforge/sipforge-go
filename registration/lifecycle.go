package registration

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go"
)

// Reserve marks one prepared REGISTER as the next eligible submission. It
// supersedes the earlier latest CSeq without allocating a new wire sequence
// or taking a send reference.
func (r *Client) Reserve(out *sipforge.SendContext) error {
	const action = "reserve SIP registration request"
	draft, err := r.registrationDraft(out)
	if err != nil {
		return endpointError(action, "", err)
	}
	if err := r.port.Check(); err != nil {
		return endpointError(action, "", err)
	}
	if err := r.validateRegistrationRequest(out.Message()); err != nil {
		return endpointError(action, "", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.destroyed:
		return endpointError(action, "", ErrDestroyed)
	case r.active != nil || r.reservation != nil:
		return endpointError(action, "", ErrBusy)
	}
	r.reservation = draft
	r.hasLatest = false
	return nil
}

// CancelReservation removes the current reservation. The previous result
// remains superseded. No message is sent or released.
func (r *Client) CancelReservation() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.reservation = nil
	stale := r.wakeRegistrationRefreshLocked()
	r.mu.Unlock()
	stale.release()
}

// Info returns a snapshot of the client's local state.
func (r *Client) Info() Info {
	if r == nil {
		return Info{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	info := Info{
		Busy: r.active != nil || r.reservation != nil, Destroyed: r.destroyed,
		HasLatest: r.hasLatest, LatestCSeq: r.latestCSeq,
		Granted: r.granted, AutoRefresh: r.autoRefresh,
	}
	now := time.Now()
	if plan := r.refresh; plan != nil && !plan.running && plan.available(now) {
		info.RefreshScheduled = true
		info.RefreshIn = max(0, plan.deadline.Sub(now))
	}
	return info
}

// IsLatest reports whether cseq still identifies this client's latest
// eligible operation result. Reserving a newer request can supersede it
// before that request allocates a wire sequence.
func (r *Client) IsLatest(cseq uint32) bool {
	info := r.Info()
	return info.HasLatest && info.LatestCSeq == cseq
}

// Destroy closes the client locally. Nonforced destruction returns
// ErrBusy while an operation is pending. Forced destruction
// suppresses future callbacks; an already claimed callback may finish.
// A reserved explicit deregistration remains eligible for one submission.
func (r *Client) Destroy(force bool) error {
	const action = "destroy SIP registration client"
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return nil
	}
	op := r.active
	if op != nil && !force {
		r.mu.Unlock()
		return endpointError(action, "", ErrBusy)
	}
	refresh, bound, last := r.destroyRegistrationLocked()
	var cancel context.CancelCauseFunc
	var deferred *registrationAttempt
	if op != nil {
		cancel = op.cancel
		if op.deferred {
			deferred = op.attempt
		}
	}
	r.mu.Unlock()
	if cancel != nil {
		cancel(context.Canceled)
	}
	refresh.release()
	bound.Release()
	last.Release()
	if deferred != nil {
		op.finishDeferred(deferred, Result{
			CSeq: deferred.cseq, Err: context.Canceled,
			Unregister: op.draft.mode != Update,
		})
	}
	return nil
}

// DestroyIfLatest destroys an idle client whose current result matches
// cseq. A superseded result leaves the client live.
func (r *Client) DestroyIfLatest(cseq uint32) error {
	const action = "conditionally destroy SIP registration client"
	if r == nil {
		return endpointError(action, "", ErrDestroyed)
	}
	r.mu.Lock()
	var err error
	switch {
	case r.destroyed:
		err = ErrDestroyed
	case !r.hasLatest || cseq != r.latestCSeq:
		err = ErrSuperseded
	case r.active != nil || r.reservation != nil:
		err = ErrBusy
	}
	if err != nil {
		r.mu.Unlock()
		return endpointError(action, "", err)
	}
	refresh, bound, last := r.destroyRegistrationLocked()
	r.mu.Unlock()
	refresh.release()
	bound.Release()
	last.Release()
	return nil
}

func (r *Client) destroyRegistrationLocked() (*registrationRefresh, *sipforge.Transport, *sipforge.Transport) {
	r.destroyed = true
	r.hasLatest = false
	r.digest = nil
	r.config.contacts = nil
	r.config.routes = nil
	r.config.extra = nil
	r.config.removals = nil
	r.autoRefresh = false
	r.granted = Expiry{}
	bound, last := r.clearRegistrationTransportsLocked()
	return r.detachRegistrationRefreshLocked(), bound, last
}

func (op *registrationOperation) finish(result Result) {
	op.finishRegistration(nil, result)
}

// An owner-cancellation callback may only finish the exact deferred attempt
// it observed. Resuming the operation can admit a new attempt concurrently.
func (op *registrationOperation) finishDeferred(attempt *registrationAttempt, result Result) {
	if attempt != nil {
		op.finishRegistration(attempt, result)
	}
}

func (op *registrationOperation) finishRegistration(deferred *registrationAttempt, result Result) {
	r := op.client
	r.mu.Lock()
	if r.active != op || op.finished || deferred != nil && (!op.deferred || op.attempt != deferred) {
		r.mu.Unlock()
		return
	}
	attempt := op.detachLocked()
	complete := op.options.OnComplete
	var previousRefresh *registrationRefresh
	var previousTransport *sipforge.Transport
	if r.destroyed || op.suppress {
		complete = nil
	} else {
		receivedSuccess := attempt != nil && attempt.cseq == result.CSeq && result.Response != nil &&
			result.Err == nil && result.Code >= 200 && result.Code < 300
		if receivedSuccess {
			r.confirmRegistrationRemovalsLocked(attempt.removals)
			previousTransport = r.installLastRegistrationTransportLocked(attempt)
		}
		previousRefresh = r.settleRegistrationRefreshLocked(op, attempt, &result, receivedSuccess)
	}
	op.inline = Submission{Inline: true, Code: result.Code, Reason: result.Reason, Err: result.Err}
	r.mu.Unlock()

	previousRefresh.release()
	previousTransport.Release()
	op.release(attempt)
	if complete != nil {
		complete(r, result)
	}
}

// reject unwinds a failed initial admission without reporting an operation
// result. The send reference was never transferred.
func (op *registrationOperation) reject() {
	r := op.client
	r.mu.Lock()
	if r.active != op || op.finished {
		r.mu.Unlock()
		return
	}
	attempt := op.detachLocked()
	stale := r.wakeRegistrationRefreshLocked()
	r.mu.Unlock()
	stale.release()
	op.release(attempt)
}

func (op *registrationOperation) detachLocked() *registrationAttempt {
	attempt := op.attempt
	op.client.active = nil
	op.attempt = nil
	op.finished = true
	op.deferred = false
	return attempt
}

func (op *registrationOperation) release(attempt *registrationAttempt) {
	if op.stopEndpoint != nil {
		op.stopEndpoint()
	}
	if op.cancel != nil {
		op.cancel(context.Canceled)
	}
	if op.cancelRefresh != nil {
		op.cancelRefresh(context.Canceled)
	}
	attempt.release()
	if op.options.Transport != nil {
		op.options.Transport.Release()
	}
}
