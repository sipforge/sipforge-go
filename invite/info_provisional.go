package invite

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go"
)

type infoProvisionalReplay struct {
	wire     *sipforge.InviteReplay
	interval time.Duration
	answer   bool
}

func (r *sessionRecord) canRepeatInfoProvisionalLocked(key sipforge.DialogKey, attempt *serverSubmission) bool {
	progress := r.infoProgress[key]
	return progress != nil && r.state != Disconnected && !progress.peerRequest &&
		(progress.preview == nil || !progress.preview.answer && attempt.description != nil) &&
		r.options.TrickleICE != TrickleICEDisabled && attempt.trickle.supported &&
		attempt.code >= 180 && attempt.code < 190 && attempt.rseq == 0 &&
		r.server.trickle.request.peer == sipforge.CapabilitySupported &&
		slices.Contains(attempt.trickle.recv.Packages, trickleOption) &&
		hasTrickleDescription(r.pendingRemoteOffer)
}

func (r *sessionRecord) sendInfoProvisional(ctx context.Context, tx *sipforge.Transaction, out *sipforge.SendContext, key sipforge.DialogKey, attempt *serverSubmission) (sipforge.TransportSendResult, bool, error) {
	replay := &infoProvisionalReplay{answer: attempt.description != nil}
	return tx.SendInviteProvisionalWithReplayAndWriteConfirmation(ctx, out,
		func(wire *sipforge.InviteReplay, _ time.Time, timers sipforge.TransactionTimers) {
			r.mu.Lock()
			if r.canRepeatInfoProvisionalLocked(key, attempt) {
				progress := r.infoProgress[key]
				if previous := progress.preview; previous != nil {
					previous.wire.Release()
				}
				replay.wire, replay.interval = wire, timers.T1
				progress.preview = replay
				wire = nil
			}
			r.mu.Unlock()
			wire.Release()
		},
		func(at time.Time) {
			r.mu.Lock()
			r.scheduleInfoReplayLocked(key, replay, time.Until(at.Add(replay.interval)))
			r.mu.Unlock()
		})
}

func (r *sessionRecord) scheduleInfoReplayLocked(key sipforge.DialogKey, replay *infoProvisionalReplay, delay time.Duration) {
	progress := r.infoProgress[key]
	if progress == nil || progress.preview != replay || progress.peerRequest || progress.reliable ||
		r.state == Disconnected || replay.interval <= 0 {
		return
	}
	err := replay.wire.After(max(delay, 0), func() {
		if !r.retain() {
			return
		}
		defer r.release(false)
		r.mu.Lock()
		progress := r.infoProgress[key]
		active := progress != nil && progress.preview == replay && !progress.peerRequest && !progress.reliable
		r.mu.Unlock()
		if !active {
			return
		}
		_ = replay.wire.Repeat(context.Background())
		r.mu.Lock()
		if replay.interval <= math.MaxInt64/2 {
			replay.interval *= 2
			r.scheduleInfoReplayLocked(key, replay, replay.interval)
		}
		r.mu.Unlock()
	})
	if err != nil {
		r.stopInfoPreviewLocked(key)
	}
}

func (r *sessionRecord) stopInfoPreviewLocked(key sipforge.DialogKey) {
	if progress := r.infoProgress[key]; progress != nil && progress.preview != nil {
		progress.preview.wire.Release()
		progress.preview = nil
	}
}
