package registration

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/sip"
)

const defaultRegistrationRefreshLead = 5 * time.Second

// A refresh plan owns one pending timer and, when selected explicitly, a
// transport reference independent of the last-successful transport report.
// Its mutable state is protected by the owning client's mutex.
type registrationRefresh struct {
	client       *Client
	timer        registrationbridge.Timer
	deadline     time.Time
	expires      time.Time
	contacts     []sip.Header
	requested    Expiry
	options      SendOptions
	ownerCtx     context.Context
	ctx          context.Context
	cancel       context.CancelCauseFunc
	stopOwner    func() bool
	stopEndpoint func() bool
	parked       bool
	running      bool
}

func registrationRefreshDelay(grant, lead time.Duration) time.Duration {
	if lead == 0 {
		lead = defaultRegistrationRefreshLead
	}
	latestFloor := grant - min(time.Second, grant/2)
	return max(grant-lead, min(5*time.Second, latestFloor))
}

func (r *Client) settleRegistrationRefreshLocked(op *registrationOperation, attempt *registrationAttempt, result *Result, receivedSuccess bool) *registrationRefresh {
	if op.draft.mode != Update && !receivedSuccess {
		return r.wakeRegistrationRefreshLocked()
	}
	previous := r.detachRegistrationRefreshLocked()
	r.autoRefresh = op.draft.mode == Update && op.options.AutoRefresh
	if !receivedSuccess {
		return previous
	}
	r.granted = result.Granted
	if !r.autoRefresh || !result.Granted.Present || result.Granted.Seconds == 0 ||
		op.refreshCtx == nil || op.refreshCtx.Err() != nil || r.port.Context().Err() != nil {
		return previous
	}
	if err := r.scheduleRegistrationRefreshLocked(op, attempt, result); err != nil {
		result.Err = err
	}
	return previous
}

func (r *Client) scheduleRegistrationRefreshLocked(op *registrationOperation, attempt *registrationAttempt, result *Result) error {
	grant := time.Duration(result.Granted.Seconds) * time.Second
	plan := &registrationRefresh{
		client: r, ownerCtx: op.ownerCtx, options: op.options, requested: attempt.requestedExpiry,
		deadline: attempt.receivedAt.Add(registrationRefreshDelay(grant, op.options.RefreshLead)),
		expires:  attempt.receivedAt.Add(grant),
		ctx:      op.refreshCtx,
		cancel:   op.cancelRefresh,
	}
	if !time.Now().Before(plan.expires) {
		return nil
	}
	for _, binding := range result.Bindings {
		if binding.Expires.Present && binding.Expires.Seconds > 0 {
			plan.contacts = append(plan.contacts, binding.Request.Clone())
		}
	}
	plan.timer = r.port.NewTimer()
	if !plan.timer.Schedule(max(0, time.Until(plan.deadline)), plan.run) {
		if r.port.Context().Err() != nil {
			return sipforge.ErrEndpointClosed
		}
		return sipforge.ErrEndpointCapacity
	}
	if op.explicitTransport {
		// Transfer the operation's hold to the renewal plan.
		op.options.Transport = nil
	} else {
		plan.options.Transport = nil
	}
	// Transfer the context prepared outside the client lock. Calling methods
	// on the original caller context here could reenter the client.
	op.cancelRefresh = nil
	plan.stopEndpoint = context.AfterFunc(r.port.Context(), func() { plan.cancel(sipforge.ErrEndpointClosed) })
	plan.stopOwner = context.AfterFunc(plan.ctx, plan.cancelPending)
	r.refresh = plan
	return nil
}

// detachRegistrationRefreshLocked stops timer admission. This timer has no
// scheduler-held resource. The caller releases its context and transport
// outside the client lock, where external transport notifications are safe.
func (r *Client) detachRegistrationRefreshLocked() *registrationRefresh {
	plan := r.refresh
	if plan != nil {
		r.refresh = nil
		plan.timer.Cancel()
	}
	return plan
}

func (p *registrationRefresh) cancelPending() {
	r := p.client
	r.mu.Lock()
	var owned *registrationRefresh
	if r.refresh == p {
		owned = r.detachRegistrationRefreshLocked()
	}
	r.mu.Unlock()
	owned.release()
}

func (p *registrationRefresh) release() {
	if p == nil {
		return
	}
	p.stopOwner()
	p.stopEndpoint()
	p.cancel(context.Canceled)
	p.options.Transport.Release()
}

func (p *registrationRefresh) available(now time.Time) bool {
	return now.Before(p.expires) && p.ctx.Err() == nil && p.client.port.Context().Err() == nil
}

// claimRegistrationRefreshLocked runs immediately before the normal lane is
// claimed. Preparation outside that lock may have raced a manual operation,
// reservation, cancellation or destruction.
func (r *Client) claimRegistrationRefreshLocked(p *registrationRefresh) error {
	if r.refresh != p || r.destroyed || !p.running || !p.available(time.Now()) {
		return context.Canceled
	}
	if r.active != nil || r.reservation != nil {
		return ErrBusy
	}
	return nil
}

func (r *Client) wakeRegistrationRefreshLocked() *registrationRefresh {
	plan := r.refresh
	if plan == nil || !plan.parked || r.active != nil || r.reservation != nil {
		return nil
	}
	if !plan.available(time.Now()) {
		return r.detachRegistrationRefreshLocked()
	}
	if !plan.timer.Cancel() {
		// The expiry callback may already be about to check this plan.
		return nil
	}
	plan.parked = false
	if !plan.timer.Schedule(0, plan.run) {
		return r.detachRegistrationRefreshLocked()
	}
	return nil
}

func (p *registrationRefresh) run() {
	r := p.client
	r.mu.Lock()
	if r.refresh != p {
		r.mu.Unlock()
		return
	}
	if !p.available(time.Now()) {
		owned := r.detachRegistrationRefreshLocked()
		r.mu.Unlock()
		owned.release()
		return
	}
	if r.active != nil || r.reservation != nil {
		owned := p.waitForLaneLocked()
		r.mu.Unlock()
		owned.release()
		return
	}
	p.running, p.parked = true, false
	cfg, sequence, options := r.config, r.nextCSeq, p.options
	cfg.contacts, cfg.expires, cfg.removals = p.contacts, p.requested, nil
	var err error
	if options.Transport != nil {
		// Clone the plan's pin for preparation so cancellation or another
		// completed operation can release the original pointer safely.
		options.Transport, err = r.port.RetainTransport(options.Transport)
	}
	r.mu.Unlock()
	if err == nil {
		defer options.Transport.Release()
		err = r.sendScheduledRegistration(p, cfg, sequence, options)
	}
	if err != nil {
		p.finishRejected(err)
	}
}

func (r *Client) sendScheduledRegistration(p *registrationRefresh, cfg registrationConfiguration, sequence uint32, options SendOptions) error {
	out, err := r.prepareRegister(cfg, sequence, Update)
	if err != nil {
		return err
	}
	if _, err := r.sendRegistration(p.ownerCtx, out, options, p); err != nil {
		out.Release()
		return err
	}
	return nil
}

func (p *registrationRefresh) finishRejected(err error) {
	r := p.client
	r.mu.Lock()
	var owned *registrationRefresh
	if r.refresh == p {
		p.running = false
		if errors.Is(err, ErrBusy) && p.available(time.Now()) {
			owned = p.waitForLaneLocked()
		} else {
			owned = r.detachRegistrationRefreshLocked()
		}
	}
	r.mu.Unlock()
	owned.release()
}

// waitForLaneLocked arranges expiry cleanup if a reservation or operation
// stays busy. Settling the lane moves this same plan back to its due deadline.
func (p *registrationRefresh) waitForLaneLocked() *registrationRefresh {
	r := p.client
	delay := time.Duration(0)
	p.parked = r.active != nil || r.reservation != nil
	if p.parked {
		delay = max(0, time.Until(p.expires))
	}
	if !p.timer.Schedule(delay, p.run) {
		return r.detachRegistrationRefreshLocked()
	}
	return nil
}
