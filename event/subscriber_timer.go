package event

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go"
)

func cancelSubscriberTimer(slot **subscriberTimer) {
	if timer := *slot; timer != nil {
		*slot = nil
		timer.cancel()
	}
}

// A claimed callback can run after cancellation. Check its slot again under
// the subscriber lock before applying the deadline.
func (s *Subscriber) armSubscriberTimerLocked(slot **subscriberTimer, deadline time.Time, run func()) bool {
	cancelSubscriberTimer(slot)
	timer := new(subscriberTimer)
	cancel, err := s.dialog.After(max(0, time.Until(deadline)), func() {
		s.mu.Lock()
		if s.dialog != nil && *slot == timer {
			*slot = nil
			run()
		}
		s.mu.Unlock()
		s.flushSubscriber()
	})
	if err != nil {
		return false
	}
	timer.cancel = cancel
	*slot = timer
	return true
}

func (s *Subscriber) confirmSubscribeWriteLocked(attempt *subscribeAttempt) {
	if !attempt.writtenAt.IsZero() {
		return
	}
	attempt.writtenAt = time.Now()
	deadline := attempt.writtenAt.Add(attempt.timerN)
	if attempt.outOfDialog && attempt.window.IsZero() {
		attempt.window = deadline
		if !s.armSubscriberTimerLocked(&attempt.branchWindow, deadline, func() {
			s.closeBranchWindowLocked(attempt)
			s.endEmptyInitialWindowLocked(attempt)
		}) {
			s.closeBranchWindowLocked(attempt)
		}
	}
	if !attempt.confirmed && !s.armSubscriberTimerLocked(&attempt.confirmation, deadline, func() {
		s.endSubscribeLocked(attempt, s.branches[attempt.key], "timeout", nil, sipforge.ErrTransactionTimeout)
	}) {
		s.endSubscribeLocked(attempt, s.branches[attempt.key], "capacity", nil, sipforge.ErrEndpointCapacity)
	}
}

func (s *Subscriber) endEmptyInitialWindowLocked(attempt *subscribeAttempt) {
	if len(s.branches) == 0 && len(s.notify) == 0 && s.state != Terminated {
		s.endSubscribeLocked(attempt, nil, "timeout", nil, sipforge.ErrTransactionTimeout)
	}
}

func (s *Subscriber) closeBranchWindowLocked(attempt *subscribeAttempt) {
	cancelSubscriberTimer(&attempt.branchWindow)
	attempt.windowClosed = true
	attempt.preferred.Release()
	attempt.preferred = nil
	for key := range s.grants {
		if s.notify[key] == nil {
			delete(s.grants, key)
		}
	}
	s.unregisterIfIdleLocked()
}

func subscriberWait(configured time.Duration) time.Duration {
	if configured == 0 {
		return subscriberDefaultWait
	}
	return configured
}

func (s *Subscriber) armFinalWaitLocked(attempt *subscribeAttempt) {
	if !s.armSubscriberTimerLocked(&attempt.finalWait, time.Now().Add(subscriberWait(s.options.FinalWait)), func() {
		s.endSubscribeLocked(attempt, s.branches[attempt.key], "timeout", nil, sipforge.ErrTransactionTimeout)
	}) {
		s.endSubscribeLocked(attempt, s.branches[attempt.key], "capacity", nil, sipforge.ErrEndpointCapacity)
	}
}

func (s *Subscriber) finishConfirmedAttemptLocked(attempt *subscribeAttempt) {
	cancelSubscriberTimer(&attempt.confirmation)
	if branch := s.branches[attempt.key]; branch != nil && branch.pending == attempt {
		branch.pending = nil
		s.resumeBranchTimersLocked(attempt.key, branch)
	}
	if !attempt.outOfDialog {
		attempt.preferred.Release()
		attempt.preferred = nil
	}
}

func (s *Subscriber) stopAttemptLocked(attempt *subscribeAttempt) {
	if attempt == nil {
		return
	}
	attempt.completed = true
	cancelSubscriberTimer(&attempt.confirmation)
	cancelSubscriberTimer(&attempt.finalWait)
	cancelSubscriberTimer(&attempt.branchWindow)
	if attempt.cancel != nil {
		attempt.cancel()
		attempt.cancel = nil
	}
	attempt.preferred.Release()
	attempt.preferred = nil
}

func (s *Subscriber) releaseBranchLocked(branch *subscriberBranch) {
	s.releaseNotifyIdentityLocked(branch.claim)
	branch.claim = notifyIdentity{}
	s.stopAttemptLocked(branch.pending)
	branch.pending = nil
	cancelSubscriberTimer(&branch.expiry)
	cancelSubscriberTimer(&branch.renewal)
	cancelSubscriberTimer(&branch.rejected)
	branch.preferred.Release()
	branch.preferred = nil
	branch.usage.Release()
	branch.usage = nil
	branch.dialog.Release()
	branch.dialog = nil
}

func (s *Subscriber) terminateBranchLocked(key sipforge.DialogKey, branch *subscriberBranch, reason string, response sipforge.MessageView, err error) {
	if branch.state == Terminated {
		return
	}
	branch.deadline = time.Time{}
	s.publishStateLocked(key, branch, Terminated, Terminated.String(), reason, response, err)
	s.releaseBranchLocked(branch)
	if key == s.primary {
		for _, candidate := range s.order {
			if s.branches[candidate].state != Terminated {
				s.primary = candidate
				break
			}
		}
	}
	s.unregisterIfIdleLocked()
}

func (s *Subscriber) endSubscribeLocked(attempt *subscribeAttempt, branch *subscriberBranch, reason string, response sipforge.MessageView, err error) {
	if attempt.refer && branch != nil && branch.hasLastCSeq {
		// A report that established the usage leaves the failed transaction
		// outcome independent of the action and its reporting.
		attempt.completed = true
		s.finishConfirmedAttemptLocked(attempt)
		return
	}
	attempt.failed = true
	s.stopAttemptLocked(attempt)
	if attempt.outOfDialog {
		s.closeBranchWindowLocked(attempt)
		if s.primary == (sipforge.DialogKey{}) && s.state != Terminated {
			s.publishStateLocked(attempt.key, nil, Terminated, Terminated.String(), reason, response, err)
		}
	}
	if branch != nil {
		s.terminateBranchLocked(attempt.key, branch, reason, response, err)
	}
	s.unregisterIfIdleLocked()
}

func (s *Subscriber) unregisterIfIdleLocked() {
	if len(s.notify) != 0 {
		return
	}
	if p := s.initial; p != nil && p.outOfDialog && !p.windowClosed {
		return
	}
	for _, branch := range s.branches {
		if branch.dialog != nil {
			return
		}
	}
	s.unregisterSubscriberLocked()
}

func (s *Subscriber) applyGrantLocked(key sipforge.DialogKey, branch *subscriberBranch, grant subscribeGrant, notified time.Time) {
	if branch.hasGrant && grant.cseq < branch.grantCSeq {
		return
	}
	branch.grantCSeq = grant.cseq
	branch.grant, branch.hasGrant = grant.interval, true
	if !s.options.KeepRequestedExpires {
		branch.expires = grant.interval
	}
	deadline := grant.expiresAt
	if !notified.IsZero() && notified.Before(deadline) {
		deadline = notified
	}
	branch.renewalOffered = false
	branch.renewalDue = false
	s.setLeaseLocked(key, branch, deadline)
}

func (s *Subscriber) renewalExpiresLocked(branch *subscriberBranch) uint32 {
	if s.options.UseGrantedRenewal {
		return branch.grant
	}
	return branch.expires
}

func (s *Subscriber) setLeaseLocked(key sipforge.DialogKey, branch *subscriberBranch, deadline time.Time) {
	branch.deadline = deadline
	if !s.armSubscriberTimerLocked(&branch.expiry, deadline, func() {
		s.terminateBranchLocked(key, branch, "timeout", nil, sipforge.ErrTransactionTimeout)
	}) {
		s.terminateBranchLocked(key, branch, "capacity", nil, sipforge.ErrEndpointCapacity)
		return
	}
	if branch.renewalOffered || s.renewalExpiresLocked(branch) == 0 {
		return
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return
	}
	lead := subscriberWait(s.options.RefreshLead)
	if lead >= remaining {
		lead = remaining / 2
	}
	if !s.armSubscriberTimerLocked(&branch.renewal, deadline.Add(-lead), func() {
		s.offerRenewalLocked(key, branch)
	}) {
		s.terminateBranchLocked(key, branch, "capacity", nil, sipforge.ErrEndpointCapacity)
	}
}

func (s *Subscriber) waitAfterNotifyRejectionLocked(key sipforge.DialogKey, branch *subscriberBranch) {
	if !s.armSubscriberTimerLocked(&branch.rejected, time.Now().Add(subscriberWait(s.options.RejectedWait)), func() {
		s.offerUnsubscribeLocked(key, branch)
	}) {
		s.terminateBranchLocked(key, branch, "capacity", nil, sipforge.ErrEndpointCapacity)
	}
}

func (s *Subscriber) offerRenewalLocked(key sipforge.DialogKey, branch *subscriberBranch) {
	if branch.dialog == nil || !time.Now().Before(branch.deadline) || branch.unsubscribeDue {
		return
	}
	expires := s.renewalExpiresLocked(branch)
	if s.options.UseGrantedRenewal && expires == 0 {
		return
	}
	branch.renewalDue = branch.pending != nil
	if branch.renewalDue {
		return
	}
	branch.renewalOffered = true
	if callback := s.options.OnRenew; callback != nil {
		event := RenewalEvent{Dialog: key, Expires: expires, Deadline: branch.deadline}
		s.runSubscriberUnlocked(func() { callback(s, event) })
	} else {
		s.automaticSubscribeLocked(key, branch, false)
	}
}

func (s *Subscriber) offerUnsubscribeLocked(key sipforge.DialogKey, branch *subscriberBranch) {
	if branch.dialog == nil {
		return
	}
	branch.unsubscribeDue = branch.pending != nil
	if !branch.unsubscribeDue {
		branch.renewalDue = false
		cancelSubscriberTimer(&branch.renewal)
		s.automaticSubscribeLocked(key, branch, true)
	}
}

func (s *Subscriber) resumeBranchTimersLocked(key sipforge.DialogKey, branch *subscriberBranch) {
	now := time.Now()
	ok := true
	if branch.unsubscribeDue {
		ok = s.armSubscriberTimerLocked(&branch.rejected, now, func() {
			s.offerUnsubscribeLocked(key, branch)
		})
	} else if branch.renewalDue {
		ok = s.armSubscriberTimerLocked(&branch.renewal, now, func() {
			s.offerRenewalLocked(key, branch)
		})
	}
	if !ok {
		s.terminateBranchLocked(key, branch, "capacity", nil, sipforge.ErrEndpointCapacity)
	}
}

func (s *Subscriber) runSubscriberUnlocked(run func()) {
	s.mu.Unlock()
	defer s.mu.Lock()
	run()
}

func (s *Subscriber) automaticSubscribeLocked(key sipforge.DialogKey, branch *subscriberBranch, remove bool) {
	options := branch.options
	options.Transport = branch.preferred.Retain()
	s.runSubscriberUnlocked(func() {
		defer options.Transport.Release()
		draft, err := s.prepareSubscribe(SubscribeOptions{Dialog: key, HasExpires: remove}, !remove)
		if err != nil {
			return
		}
		// An acquired stream is still subject to the selected route's identity.
		if options.TLSClientPolicy != nil {
			target, err := draft.InspectRequestRoute(sipforge.RequestRouteOptions{})
			if err == nil && !options.TLSClientPolicy.MatchesReferenceIdentity(target.ReferenceHost) {
				options.TLSClientPolicy = nil
			}
		}
		if err := s.SendSubscribe(context.Background(), draft, options); err != nil {
			draft.Release()
		}
	})
}
