package event

import (
	"time"

	"github.com/sipforge/sipforge-go"
)

// SetTimeout replaces the notifier's recovery timeout. A zero delay cancels
// the timeout. The granted interval and its wire deadline stay independent.
func (n *Notifier) SetTimeout(delay time.Duration) error {
	if n == nil || delay < 0 {
		return sipforge.ErrInvalidTransaction
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.dialog == nil || n.retired || n.state == Terminated || n.unsubscribing {
		return sipforge.ErrDialogState
	}
	if delay == 0 {
		n.clearTimeoutLocked()
		return nil
	}
	return n.scheduleTimeoutLocked(time.Now().Add(delay))
}

func (n *Notifier) clearTimeoutLocked() {
	cancelSubscriberTimer(&n.timeout)
	n.timeoutGeneration++
	n.timingOut = false
	n.timeoutDue = false
}

func (n *Notifier) armTimeoutLocked(deadline time.Time) {
	if err := n.scheduleTimeoutLocked(deadline); err != nil {
		n.publishStateLocked(Terminated, "capacity", nil, err)
		n.endNotificationLocked()
	}
}

func (n *Notifier) scheduleTimeoutLocked(deadline time.Time) error {
	timer := new(subscriberTimer)
	cancel, err := n.dialog.After(max(0, time.Until(deadline)), func() {
		n.mu.Lock()
		if n.timeout != timer {
			n.mu.Unlock()
			return
		}
		n.timeout = nil
		generation, live := n.claimTimeoutLocked()
		n.mu.Unlock()
		if live {
			n.runTimeout(generation)
		}
	})
	if err != nil {
		return err
	}
	n.clearTimeoutLocked()
	timer.cancel = cancel
	n.timeout = timer
	return nil
}

func (n *Notifier) claimTimeoutLocked() (uint64, bool) {
	if n.retired || n.dialog == nil || n.timingOut || n.unsubscribing || n.state == Terminated {
		return 0, false
	}
	if n.refresh != nil {
		n.timeoutDue = true
		return 0, false
	}
	n.timeoutDue = false
	n.timingOut = true
	return n.timeoutGeneration, true
}

func (n *Notifier) offerTimeout() {
	n.mu.Lock()
	generation, live := n.claimTimeoutLocked()
	n.mu.Unlock()
	if live {
		n.runTimeout(generation)
	}
}

func (n *Notifier) runTimeout(generation uint64) {
	n.mu.Lock()
	if !n.timingOut || n.timeoutGeneration != generation || n.retired {
		n.mu.Unlock()
		return
	}
	if callback := n.options.OnTimeout; callback != nil {
		if n.pending != nil && notificationPhase(n.pending.value) != Terminated {
			n.pending.cancel()
		}
		n.mu.Unlock()
		callback(n)
		return
	}
	plan, err := n.prepareConfirmationLocked(true)
	if err != nil {
		n.publishStateLocked(Terminated, "timeout", nil, err)
		n.endNotificationLocked()
	} else {
		n.unsubscribing = true
		n.queueConfirmationLocked(plan)
	}
	n.mu.Unlock()
	n.sendQueuedConfirmation()
	n.flushState()
}
