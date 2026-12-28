package invite

import (
	"context"
	"fmt"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (r *sessionRecord) captureReinviteServerReplay(mod *modification, submission *serverSubmission, wire *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
	if !r.retain() {
		wire.Release()
		return
	}
	deadline := admitted.Add(64 * timers.T1)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	replay := &serverSuccessReplay{
		wire: wire, ctx: ctx, cancel: cancel,
		deadline: deadline, next: admitted.Add(timers.T1),
		interval: timers.T1, maxBackoff: timers.T2,
	}

	r.mu.Lock()
	if mod.server.submission != submission || r.serverReinviteReplays[mod.cseq] != nil {
		r.mu.Unlock()
		replay.release()
		r.release(false)
		return
	}
	if r.serverReinviteReplays == nil {
		r.serverReinviteReplays = make(map[uint32]*modification)
	}
	r.serverReinviteReplays[mod.cseq] = mod
	mod.server.replay, mod.server.final = replay, true
	target := r.dialog.Info().Target
	mod.server.refreshed = target != nil && !target.Match(mod.server.targetBefore, sip.SIPURIMatchOptions{
		Context: sip.SIPURIContact, Protocol: true,
	})
	tx := mod.tx
	ending := mod.server.ending
	mod.tx, mod.server.template, mod.server.targetBefore = nil, nil, nil
	mod.server.ending = nil
	mod.server.cancelRetry()
	if r.mod == mod {
		if mod.server.reliable != nil && mod.server.reliable.media {
			if mod.server.recording == nil {
				r.mod = nil
			} else {
				mod.server.recordingReady = true
			}
		} else if mod.remoteOffer == nil {
			mod.offer = submission.description
		} else if mod.server.recording == nil {
			if r.canContinueReinviteLocked() {
				r.setActiveDescriptionsLocked(submission.description, mod.remoteOffer)
				r.notifyExchangeLocked(ExchangeResult{Local: r.localActive, Remote: r.remoteActive})
			}
			r.mod = nil
		}
	}
	r.mu.Unlock()
	tx.Release()
	r.scheduleReinviteServerReplay(mod, replay)
	ending.release()
}

// A stream response can publish its transmit event and process an ACK while
// the local write is pending. Commit an offered recording update and report
// accepted metadata only after the actual final write is confirmed.
func (r *sessionRecord) reinviteRecordingWritten(mod *modification, submission *serverSubmission) {
	r.mu.Lock()
	if mod.server.recording == nil || !mod.server.final || !r.canContinueReinviteLocked() ||
		r.dialog.Info().Key != mod.server.dialogKey {
		mod.server.recording = nil
		r.mu.Unlock()
		return
	}
	mod.server.recordingWritten = true
	if r.mod == mod {
		switch {
		case mod.server.recordingReady:
			// A valid PRACK already committed the reliable exchange.
			r.mod = nil
		case mod.remoteOffer != nil:
			r.setActiveDescriptionsLocked(submission.description, mod.remoteOffer)
			r.notifyExchangeLocked(ExchangeResult{Local: r.localActive, Remote: r.remoteActive})
			mod.server.recordingReady = true
			r.mod = nil
		}
	}
	r.queueReinviteRecordingLocked(mod)
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) queueReinviteRecordingLocked(mod *modification) {
	if mod.server.recordingWritten && mod.server.recordingReady && mod.server.recording != nil {
		update := mod.server.recording
		mod.server.recording = nil
		r.queueRecordingUpdateLocked(update)
	}
}

func (r *sessionRecord) scheduleReinviteServerReplay(mod *modification, replay *serverSuccessReplay) {
	r.mu.Lock()
	if mod.server.replay != replay {
		r.mu.Unlock()
		return
	}
	at := replay.next
	if replay.deadline.Before(at) {
		at = replay.deadline
	}
	r.mu.Unlock()
	if err := replay.wire.After(max(0, time.Until(at)), func() {
		r.reinviteServerReplayDue(mod, replay)
	}); err != nil {
		r.expireReinviteServerReplay(mod, replay, timeoutEndCause(err))
	}
}

func (r *sessionRecord) reinviteServerReplayDue(mod *modification, replay *serverSuccessReplay) {
	r.mu.Lock()
	if mod.server.replay != replay {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if !now.Before(replay.deadline) {
		r.mu.Unlock()
		r.expireReinviteServerReplay(mod, replay, timeoutEndCause(nil))
		return
	}
	if now.Before(replay.next) {
		r.mu.Unlock()
		r.scheduleReinviteServerReplay(mod, replay)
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
	r.scheduleReinviteServerReplay(mod, replay)
}

func (r *sessionRecord) expireReinviteServerReplay(mod *modification, replay *serverSuccessReplay, cause Cause) {
	r.mu.Lock()
	if mod.server.replay != replay {
		r.mu.Unlock()
		return
	}
	r.removeReinviteServerReplayLocked(mod)
	mod.server.recording = nil
	if r.mod == mod {
		r.mod = nil
	}
	end := r.canContinueReinviteLocked() && !mod.server.sawNewer
	r.mu.Unlock()

	replay.release()
	defer r.release(false)
	if end {
		r.failReinviteDialog(cause, nil)
	}
}

func (r *sessionRecord) removeReinviteServerReplayLocked(mod *modification) *serverSuccessReplay {
	replay := mod.server.replay
	mod.server.replay = nil
	delete(r.serverReinviteReplays, mod.cseq)
	return replay
}

func (r *sessionRecord) observeReinviteACK(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) {
	key, cseq, method := invitationWireIdentity(in.Message(), true)
	if method != sip.MethodAck || dialog.Info().Key != key {
		return
	}

	r.mu.Lock()
	mod := r.serverReinviteReplays[cseq]
	if mod == nil || !in.ReceivedAt().Before(mod.server.replay.deadline) {
		r.mu.Unlock()
		return
	}
	replay := r.removeReinviteServerReplayLocked(mod)
	var local *sdp.SessionDescription
	if r.mod == mod {
		if !r.canContinueReinviteLocked() {
			r.mod = nil
		} else if mod.remoteOffer == nil && !mod.server.recordingReady &&
			(mod.server.reliable == nil || !mod.server.reliable.media) {
			// Reliable media may finish before the final write callback.
			// Its ACK acknowledges the final without repeating SDP.
			local = mod.offer
		}
	}
	r.mu.Unlock()
	replay.release()
	defer r.release(false)
	if local == nil {
		return
	}

	answer, err := InspectDescription(in.Message())
	if err == nil && answer == nil {
		err = fmt.Errorf("%w: ACK is missing its session answer", ErrInvalidDescription)
	}
	if err == nil {
		err = validateInitialAnswer(local, answer, r.options.RecordingRole.Peer())
	}
	r.mu.Lock()
	if r.mod == mod {
		r.mod = nil
		if r.canContinueReinviteLocked() {
			if err == nil {
				r.setActiveDescriptionsLocked(local, answer)
				mod.server.recordingReady = true
			}
			r.notifyExchangeLocked(ExchangeResult{Local: local, Remote: answer, Err: err})
		}
		if !mod.server.recordingReady {
			mod.server.recording = nil
		}
		r.queueReinviteRecordingLocked(mod)
	}
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) discardServerReinvites() {
	r.mu.Lock()
	var transactions []*sipforge.Transaction
	var endings []*reinviteServerEnd
	members := r.serverReinvites
	for _, mod := range members {
		if mod.tx != nil {
			transactions = append(transactions, mod.tx)
			mod.tx = nil
		}
		mod.server.template, mod.server.submission = nil, nil
		mod.server.recordingMedia, mod.server.recording = recordingUpdateMedia{}, nil
		if mod.server.ending != nil {
			endings = append(endings, mod.server.ending)
			mod.server.ending = nil
		}
		mod.server.cancelRetry()
	}
	r.serverReinvites = nil
	var replays []*serverSuccessReplay
	for _, mod := range r.serverReinviteReplays {
		mod.server.recording = nil
		replays = append(replays, r.removeReinviteServerReplayLocked(mod))
	}
	if r.mod != nil && r.mod.role == sipforge.TransactionServer {
		r.mod = nil
	}
	r.mu.Unlock()

	for _, tx := range transactions {
		tx.Release()
	}
	for _, replay := range replays {
		replay.release()
		r.release(false)
	}
	for _, ending := range endings {
		ending.release()
	}
	for _, mod := range members {
		r.service.retireServerInvite(mod.server.member)
		r.release(false)
	}
}
