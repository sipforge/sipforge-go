package invite

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type sessionTimerState struct {
	key            sipforge.DialogKey
	interval       time.Duration
	minimum        time.Duration
	initialMinimum time.Duration
	lastSuccess    time.Time
	expiresAt      time.Time
	deadline       time.Time
	generation     uint64
	cancel         func()
	refreshErr     error
	local          bool
	stopped        bool
}

type sessionTimerRefresh struct {
	key        sipforge.DialogKey
	generation uint64
	retried    bool
}

func (r *sessionRecord) sessionTimerNow() time.Time {
	if now := r.service.timerNow; now != nil {
		return now()
	}
	return time.Now()
}

func (r *sessionRecord) commitSessionTimerLocked(key sipforge.DialogKey, interval time.Duration, local bool, at time.Time) error {
	timer := &r.timer
	if timer.stopped || r.state == Disconnected || key != r.dialog.Info().Key {
		return nil
	}
	if at.IsZero() {
		at = r.sessionTimerNow()
	}
	if !timer.lastSuccess.IsZero() && !at.After(timer.lastSuccess) {
		return nil
	}
	if timer.interval != 0 && !at.Before(timer.expiresAt) {
		err := errors.Join(sipforge.ErrTransactionTimeout, timer.refreshErr)
		r.stopSessionTimersLocked()
		r.emitLocked(func(*Session) { r.expireSessionTimer(key, err) })
		return err
	}
	r.cancelSessionTimerLocked()
	timer.key, timer.interval, timer.lastSuccess, timer.local = key, interval, at, local
	if interval == 0 {
		return nil
	}
	timer.expiresAt = at.Add(interval)
	if local {
		timer.deadline = timer.expiresAt
		refresh := &sessionTimerRefresh{key: key, generation: timer.generation}
		return r.armSessionTimerLocked(at.Add(interval/2), refresh)
	}
	timer.deadline = timer.expiresAt.Add(-min(32*time.Second, interval/3))
	return r.armSessionTimerLocked(timer.deadline, nil)
}

func (r *sessionRecord) cancelSessionTimerLocked() {
	timer := &r.timer
	timer.generation++
	if timer.cancel != nil {
		timer.cancel()
		timer.cancel = nil
	}
	timer.expiresAt, timer.deadline = time.Time{}, time.Time{}
	timer.refreshErr = nil
	update, reinvite := r.detachSessionTimerLookupsLocked()
	if update != nil || reinvite != nil {
		r.emitLocked(func(*Session) { cancelSessionTimerLookups(update, reinvite) })
	}
}

func (r *sessionRecord) detachSessionTimerLookupsLocked() (update, reinvite context.CancelFunc) {
	if u := r.update.outgoing; u != nil && u.refresh != nil && !u.dispatching && u.tx == (sipforge.TransactionKey{}) {
		r.update.outgoing = nil
		update = u.cancel
	}
	if m := r.mod; m != nil && m.role == sipforge.TransactionClient && m.client.refresh != nil && m.tx == nil && m.client.flow == nil {
		r.mod = nil
		reinvite = m.client.sendCancel
	}
	return update, reinvite
}

func cancelSessionTimerLookups(update, reinvite context.CancelFunc) {
	if update != nil {
		update()
	}
	if reinvite != nil {
		reinvite()
	}
}

func (r *sessionRecord) stopSessionTimersLocked() {
	r.cancelSessionTimerLocked()
	r.timer.stopped = true
	r.timer.interval = 0
}

func (r *sessionRecord) resetSessionTimerBranchLocked() {
	r.cancelSessionTimerLocked()
	timer := &r.timer
	timer.key, timer.lastSuccess = sipforge.DialogKey{}, time.Time{}
	timer.interval, timer.minimum, timer.local = 0, 0, false
}

func (r *sessionRecord) armSessionTimerLocked(due time.Time, refresh *sessionTimerRefresh) error {
	timer := &r.timer
	if timer.cancel != nil {
		timer.cancel()
		timer.cancel = nil
	}
	key, generation := timer.key, timer.generation
	delay := max(time.Duration(0), due.Sub(r.sessionTimerNow()))
	after := r.service.timerAfter
	if after == nil {
		after = (*sipforge.Dialog).After
	}
	cancel, err := after(r.dialog, delay, func() {
		if r.retain() {
			defer r.release(false)
			r.sessionTimerFired(key, generation, refresh)
		}
	})
	if err != nil {
		r.stopSessionTimersLocked()
		r.emitLocked(func(*Session) { r.expireSessionTimer(key, err) })
		return err
	}
	timer.cancel = cancel
	return nil
}

func (r *sessionRecord) sessionTimerFired(key sipforge.DialogKey, generation uint64, refresh *sessionTimerRefresh) {
	r.mu.Lock()
	if !r.activeSessionTimerLocked(key, generation) {
		r.mu.Unlock()
		return
	}
	if refresh == nil || !r.sessionTimerNow().Before(r.timer.deadline) {
		update, reinvite := r.detachSessionTimerLookupsLocked()
		err := errors.Join(sipforge.ErrTransactionTimeout, r.timer.refreshErr)
		r.stopSessionTimersLocked()
		r.mu.Unlock()
		cancelSessionTimerLookups(update, reinvite)
		r.expireSessionTimer(key, err)
		return
	}
	err := r.armSessionTimerLocked(r.timer.deadline, nil)
	r.mu.Unlock()
	if err != nil {
		r.flushNotifications()
		return
	}
	r.sendScheduledTimerRefresh(refresh)
}

func (r *sessionRecord) activeSessionTimerLocked(key sipforge.DialogKey, generation uint64) bool {
	timer := &r.timer
	return !timer.stopped && timer.generation == generation && timer.interval != 0 &&
		timer.key == key && key == r.dialog.Info().Key && r.state != Disconnected &&
		!r.end.participationEnded && !r.end.automatic && r.end.pendingPeer == nil
}

func (r *sessionRecord) timerRefreshActiveLocked(refresh *sessionTimerRefresh) bool {
	return refresh == nil || (r.timer.local && r.activeSessionTimerLocked(refresh.key, refresh.generation) &&
		r.sessionTimerNow().Before(r.timer.deadline))
}

func (r *sessionRecord) expireSessionTimer(key sipforge.DialogKey, err error) {
	r.failUpdateDialog(key, Cause{Code: 408, Reason: sip.DefaultReasonPhrase(408), Err: err}, nil)
}

func (r *sessionRecord) sendScheduledTimerRefresh(refresh *sessionTimerRefresh) {
	r.mu.Lock()
	if !r.timerRefreshActiveLocked(refresh) {
		r.mu.Unlock()
		return
	}
	update := refresh.retried || r.dialog.RemoteCapability(sip.HeaderAllow, []byte("UPDATE")) == sipforge.CapabilitySupported
	local := r.localActive
	r.mu.Unlock()

	ctx := context.Background() // The selected transaction owns its transport deadline.
	session := &Session{record: r}
	var out *sipforge.SendContext
	var err error
	switch {
	case update:
		out, err = session.PrepareUpdate(nil)
		if err == nil {
			err = r.sendTimerUpdate(ctx, out, refresh)
		}
	case local != nil:
		out, err = session.PrepareReinvite(local)
		if err == nil {
			err = r.sendTimerReinvite(ctx, out, refresh)
		}
	default:
		err = sipforge.ErrDialogState
	}
	if err == nil {
		return
	}
	out.Release()
	r.mu.Lock()
	r.recordTimerRefreshErrorLocked(refresh, err)
	r.mu.Unlock()
	if errors.Is(err, sipforge.ErrDialogState) || errors.Is(err, sipforge.ErrTransactionState) ||
		errors.Is(err, sipforge.ErrEndpointCapacity) {
		r.rescheduleTimerRefresh(refresh)
	}
}

func (r *sessionRecord) recordTimerRefreshErrorLocked(refresh *sessionTimerRefresh, err error) {
	if refresh != nil && r.activeSessionTimerLocked(refresh.key, refresh.generation) {
		r.timer.refreshErr = err
	}
}

func (r *sessionRecord) rescheduleTimerRefresh(refresh *sessionTimerRefresh) {
	r.mu.Lock()
	if r.timerRefreshActiveLocked(refresh) {
		delay := max(time.Second, r.service.endpoint.TransactionTimers().T1)
		if due := r.sessionTimerNow().Add(delay); due.Before(r.timer.deadline) {
			_ = r.armSessionTimerLocked(due, refresh)
		}
	}
	r.mu.Unlock()
	r.flushNotifications()
}
