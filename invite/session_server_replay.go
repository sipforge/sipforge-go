package invite

import (
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// A server success replay keeps the successful response and its original
// interval profile even after Timer L removes the INVITE transaction.
// The session mutex protects its changing schedule and ownership.
type serverSuccessReplay struct {
	wire       *sipforge.InviteReplay
	ctx        context.Context
	cancel     context.CancelFunc
	deadline   time.Time
	next       time.Time
	interval   time.Duration
	maxBackoff time.Duration
}

func (r *sessionRecord) captureServerReplay(attempt *serverSubmission, wire *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
	r.mu.Lock()
	if r.server.submission != attempt || r.server.replay != nil || !r.initialServerResponseAllowedLocked() {
		r.mu.Unlock()
		wire.Release()
		return
	}
	deadline := admitted.Add(64 * timers.T1)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	r.server.replay = &serverSuccessReplay{
		wire: wire, ctx: ctx, cancel: cancel,
		deadline: deadline, next: admitted.Add(timers.T1),
		interval: timers.T1, maxBackoff: timers.T2,
	}
	r.mu.Unlock()
}

func (r *sessionRecord) scheduleServerReplay(replay *serverSuccessReplay) {
	r.mu.Lock()
	if r.server.replay != replay || !r.waitingForServerACKLocked() {
		r.mu.Unlock()
		return
	}
	at := replay.next
	if replay.deadline.Before(at) {
		at = replay.deadline
	}
	r.mu.Unlock()
	if err := replay.wire.After(max(0, time.Until(at)), func() {
		r.serverReplayDue(replay)
	}); err != nil {
		r.mu.Lock()
		if r.server.replay != replay || !r.waitingForServerACKLocked() {
			r.mu.Unlock()
			return
		}
		if r.server.peerEnded {
			r.server.replay = nil
			r.mu.Unlock()
			replay.release()
			r.finishServerReplay()
			return
		}
		r.setStateLocked(Disconnected, Cause{Err: err}, nil)
		r.mu.Unlock()
		r.finishServerDisconnect()
	}
}

func (r *sessionRecord) serverReplayDue(replay *serverSuccessReplay) {
	r.mu.Lock()
	if r.server.replay != replay || !r.waitingForServerACKLocked() {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if !now.Before(replay.deadline) {
		if r.state == Connecting && r.end.pendingPeer != nil {
			r.mu.Unlock()
			r.applyPendingPeerBYE()
			r.mu.Lock()
			if r.server.replay != replay || !r.waitingForServerACKLocked() {
				r.mu.Unlock()
				return
			}
		}
		r.server.replay = nil
		if r.server.peerEnded {
			r.mu.Unlock()
			replay.release()
			r.finishServerReplay()
			return
		}
		r.server.timingOut = true
		if queued := r.takeQueuedBYELocked(); queued != nil {
			r.mu.Unlock()
			replay.release()
			if err := r.launchQueuedBYE(queued, true); err != nil {
				r.disconnectUnacknowledgedServer(err)
			}
			return
		}
		r.end.automatic = true
		preferred := r.server.transport
		r.server.transport = nil
		r.mu.Unlock()
		replay.release()
		r.endUnacknowledgedServerSuccess(preferred)
		return
	}
	if now.Before(replay.next) {
		r.mu.Unlock()
		r.scheduleServerReplay(replay)
		return
	}
	if replay.interval >= replay.maxBackoff-replay.interval {
		replay.interval = replay.maxBackoff
	} else {
		replay.interval *= 2
	}
	replay.next = replay.next.Add(replay.interval)
	if !replay.next.After(now) {
		replay.next = now.Add(replay.interval)
	}
	r.mu.Unlock()
	_ = replay.wire.Repeat(replay.ctx)
	r.scheduleServerReplay(replay)
}

func (r *sessionRecord) endUnacknowledgedServerSuccess(preferred *sipforge.Transport) {
	dialog := r.currentDialog()
	if dialog == nil {
		preferred.Release()
		r.disconnectUnacknowledgedServer(sipforge.ErrDialogState)
		return
	}
	defer dialog.Release()
	r.sendDialogBYE(dialog, preferred, nil, 408, false, r.disconnectUnacknowledgedServer)
}

func (r *sessionRecord) disconnectUnacknowledgedServer(err error) {
	const code = 408
	cause := Cause{Code: code, Reason: sip.DefaultReasonPhrase(code), Err: sipforge.ErrTransactionTimeout}
	if err != nil && !errors.Is(err, sipforge.ErrTransactionTimeout) {
		cause.Err = errors.Join(cause.Err, err)
	}
	r.disconnectServer(cause)
}

func (replay *serverSuccessReplay) release() {
	if replay != nil {
		replay.cancel()
		replay.wire.Release()
	}
}
