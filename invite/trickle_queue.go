package invite

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type trickleMediaSend struct {
	key      sipforge.DialogKey
	fragment TrickleFragment
	body     []byte
	reported bool
}

// QueueTrickle accepts candidate additions and completion for a live dialog
// and its existing local ICE credentials. A zero key selects the current
// dialog. The session owns accepted additions and sends them when the branch
// is ready and the preceding candidate INFO has settled. The context controls
// admission. The INVITE usage reports INFO transaction events through
// OnTransaction. Keep fragment stable until QueueTrickle returns.
func (s *Session) QueueTrickle(ctx context.Context, key sipforge.DialogKey, fragment TrickleFragment) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	if ctx == nil {
		return sipforge.ErrInvalidTransaction
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	done := ctx.Done()
	wire, err := fragment.Marshal()
	if err != nil {
		return err
	}
	owned, err := ParseTrickleFragment(wire)
	if err != nil {
		return err
	}
	r.mu.Lock()
	select {
	case <-done:
		r.mu.Unlock()
		return context.Cause(ctx)
	default:
	}
	err = r.acceptTrickleAdditionsLocked(key, owned)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	r.flushNotifications()
	return nil
}

func (r *sessionRecord) acceptTrickleAdditionsLocked(key sipforge.DialogKey, fragment TrickleFragment) error {
	dialog := r.infoDialogLocked(key)
	if dialog == nil {
		return sipforge.ErrDialogState
	}
	key = dialog.Info().Key
	dialog.Release()
	if r.options.TrickleICE == TrickleICEDisabled {
		return sipforge.ErrDialogState
	}
	local, remote := r.trickleDescriptionsLocked(key)
	if local == nil {
		return sipforge.ErrDialogState
	}
	branch, err := r.trickleMediaBranchLocked(key)
	if err != nil {
		return err
	}
	if err := branch.sync(local, remote); err != nil {
		return err
	}
	additions, changed, err := branch.local.withAdditions(fragment, &branch.remote)
	if err != nil {
		return err
	}
	if changed {
		if _, err := additions.fragment(&branch.remote).Marshal(); err != nil {
			return err
		}
		branch.local = additions
	}
	if changed || branch.hasCurrentRetry() {
		r.scheduleTrickleBranchLocked(key)
	}
	return nil
}

func (d *trickleMediaDirection) withAdditions(fragment TrickleFragment, counterpart *trickleMediaDirection) (trickleMediaDirection, bool, error) {
	next := d.clone()
	named := make(map[string]bool, len(fragment.Media))
	changed, matched := false, false
	for _, media := range fragment.Media {
		named[media.MID] = true
		scope := next.media[media.MID]
		if scope == nil || scope.effective != effectiveTrickleCredentials(fragment.Credentials, media.Credentials) {
			return trickleMediaDirection{}, false, fmt.Errorf("%w: candidate addition does not match local media %q", ErrInvalidTrickleICE, media.MID)
		}
		if !counterpart.allowsMID(media.MID) {
			continue
		}
		matched = true
		for _, raw := range media.Candidates {
			key, err := trickleCandidateKey(raw)
			if err != nil {
				return trickleMediaDirection{}, false, err
			}
			if _, duplicate := scope.keys[key]; duplicate {
				continue
			}
			if scope.closed {
				return trickleMediaDirection{}, false, fmt.Errorf("%w: local candidate gathering ended for %q", ErrInvalidTrickleICE, media.MID)
			}
			scope.add(key, raw)
			changed = true
		}
		if (fragment.EndOfCandidates || media.EndOfCandidates) && !scope.closed {
			scope.closed = true
			changed = true
		}
	}
	if completeTrickleCredentials(fragment.Credentials) {
		for _, mid := range next.order {
			scope := next.media[mid]
			if named[mid] || !counterpart.allowsMID(mid) || scope.effective != fragment.Credentials {
				continue
			}
			matched = true
			if fragment.EndOfCandidates && !scope.closed {
				scope.closed = true
				changed = true
			}
		}
	}
	if !matched {
		return trickleMediaDirection{}, false, fmt.Errorf("%w: no local media for the candidate report", ErrInvalidTrickleICE)
	}
	if !next.withinBudget() {
		return trickleMediaDirection{}, false, sipforge.ErrEndpointCapacity
	}
	return next, changed, nil
}

func (r *sessionRecord) queueTrickleConfirmationLocked(key sipforge.DialogKey) {
	local, remote := r.trickleDescriptionsLocked(key)
	if local == nil {
		return
	}
	branch, err := r.trickleMediaBranchLocked(key)
	if err == nil && branch.sync(local, remote) == nil && len(branch.local.order) != 0 {
		r.scheduleTrickleBranchLocked(key)
	}
}

func (r *sessionRecord) scheduleTrickleBranchLocked(key sipforge.DialogKey) {
	state := &r.trickleMedia
	if branch := state.branches[key]; branch != nil {
		branch.retry = nil
	}
	if !slices.Contains(state.queued, key) {
		state.queued = append(state.queued, key)
	}
	r.startTrickleQueueLocked()
}

// A readiness change can retry a dispatch that failed before native
// admission. Settling that failure alone never kicks its own retry.
func (r *sessionRecord) kickTrickleQueueLocked() {
	state := &r.trickleMedia
	for i := 0; i < len(state.queued); {
		key := state.queued[i]
		branch := state.branches[key]
		if branch == nil || branch.retry == nil || !r.canTrickleLocked(key) {
			i++
			continue
		}
		local, remote := r.trickleDescriptionsLocked(key)
		if err := branch.sync(local, remote); err != nil {
			i++
			continue
		}
		if !branch.hasCurrentRetry() {
			branch.retry = nil
			state.queued = slices.Delete(state.queued, i, i+1)
			continue
		}
		branch.retry = nil
		i++
	}
	r.startTrickleQueueLocked()
}

func (b *trickleMediaBranch) hasCurrentRetry() bool {
	if b.retry == nil {
		return false
	}
	for _, medium := range b.retry.fragment.Media {
		scope := b.local.media[medium.MID]
		if scope != nil && b.remote.allowsMID(medium.MID) &&
			scope.effective == effectiveTrickleCredentials(b.retry.fragment.Credentials, medium.Credentials) {
			return true
		}
	}
	return false
}

func (r *sessionRecord) startTrickleQueueLocked() {
	state := &r.trickleMedia
	if state.pending != nil || state.startQueued || len(state.queued) == 0 || r.state == Disconnected {
		return
	}
	for _, key := range state.queued {
		if branch := state.branches[key]; branch != nil && branch.retry == nil && r.canTrickleLocked(key) {
			state.startQueued = true
			r.emitLocked(func(*Session) { r.driveTrickleQueue() })
			return
		}
	}
}

func (r *sessionRecord) driveTrickleQueue() {
	r.mu.Lock()
	state := &r.trickleMedia
	state.startQueued = false
	send, dialog := r.nextTrickleSendLocked()
	r.mu.Unlock()
	if send == nil {
		return
	}
	defer dialog.Release()
	info, _ := sip.BorrowMethod([]byte("INFO"))
	out, err := dialog.PrepareRequest(info, sipforge.DialogRequestOptions{})
	if err == nil {
		var body []byte
		body, err = send.fragment.Marshal()
		if err == nil {
			err = prepareTrickleInfoBody(out, body)
			if err == nil {
				r.mu.Lock()
				send.body = body
				r.mu.Unlock()
			}
		}
	}
	if err == nil {
		// Once admitted by QueueTrickle the aggregate belongs to this usage.
		// The ordinary INFO path owns timeout and cancellation after admission.
		err = r.sendManagedInfo(context.Background(), out, func(*Session, InfoResult) {
			r.finishTrickleQueue(send)
		})
	}
	if err != nil {
		out.Release()
		r.finishTrickleQueue(send)
	}
}

func (r *sessionRecord) nextTrickleSendLocked() (*trickleMediaSend, *sipforge.Dialog) {
	state := &r.trickleMedia
	if state.pending != nil || r.state == Disconnected {
		return nil, nil
	}
	for i := 0; i < len(state.queued); {
		key := state.queued[i]
		branch := state.branches[key]
		dialog := r.infoDialogLocked(key)
		if branch == nil || dialog == nil {
			dialog.Release()
			state.queued = slices.Delete(state.queued, i, i+1)
			continue
		}
		if branch.retry != nil || !r.canTrickleLocked(key) {
			dialog.Release()
			i++
			continue
		}
		state.queued = slices.Delete(state.queued, i, i+1)
		local, remote := r.trickleDescriptionsLocked(key)
		if local == nil || branch.sync(local, remote) != nil {
			dialog.Release()
			continue
		}
		fragment := branch.local.fragment(&branch.remote)
		if len(fragment.Media) == 0 {
			dialog.Release()
			continue
		}
		send := &trickleMediaSend{key: key, fragment: fragment}
		state.pending = send
		return send, dialog
	}
	return nil, nil
}

func (d *trickleMediaDirection) fragment(counterpart *trickleMediaDirection) TrickleFragment {
	fragment := TrickleFragment{Credentials: d.credentials, Media: make([]TrickleMediaFragment, 0, len(d.order))}
	for _, mid := range d.order {
		if !counterpart.allowsMID(mid) {
			continue
		}
		scope := d.media[mid]
		fragment.Media = append(fragment.Media, TrickleMediaFragment{
			MID: mid, MediaLine: scope.mediaLine, Credentials: scope.explicit,
			Candidates: slices.Clone(scope.candidates), EndOfCandidates: scope.closed,
		})
	}
	return fragment
}

func (d *trickleMediaDirection) recordReport(fragment TrickleFragment) {
	for _, media := range fragment.Media {
		scope := d.media[media.MID]
		if scope != nil && scope.effective == effectiveTrickleCredentials(fragment.Credentials, media.Credentials) &&
			len(scope.reported) <= len(media.Candidates) {
			scope.reported = media.Candidates
			scope.reportedClosed = scope.reportedClosed || media.EndOfCandidates
		}
	}
}

func (r *sessionRecord) noteTrickleInfoTransmitted(key sipforge.DialogKey, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := &r.trickleMedia
	send := state.pending
	if send == nil || send.key != key || send.reported || !bytes.Equal(send.body, body) {
		return
	}
	send.reported = true
	if branch := state.branches[key]; branch != nil {
		branch.local.recordReport(send.fragment)
	}
}

func (r *sessionRecord) managedTrickleInfoCurrentLocked(key sipforge.DialogKey, body []byte) bool {
	state := &r.trickleMedia
	send := state.pending
	branch := state.branches[key]
	if send == nil || send.key != key || branch == nil || !bytes.Equal(send.body, body) || !r.canTrickleLocked(key) {
		return false
	}
	local, remote := r.trickleDescriptionsLocked(key)
	if local == nil || branch.sync(local, remote) != nil || send.fragment.Credentials != branch.local.credentials {
		return false
	}
	for _, medium := range send.fragment.Media {
		scope := branch.local.media[medium.MID]
		if scope == nil || !branch.remote.allowsMID(medium.MID) || scope.explicit != medium.Credentials {
			return false
		}
	}
	return true
}

func (r *sessionRecord) finishTrickleQueue(send *trickleMediaSend) {
	r.mu.Lock()
	r.settleTrickleSendLocked(send)
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) settleTrickleSendLocked(send *trickleMediaSend) {
	state := &r.trickleMedia
	if state.pending != send {
		return
	}
	state.pending = nil
	if branch := state.branches[send.key]; branch != nil && !send.reported && !slices.Contains(state.queued, send.key) {
		send.body = nil
		branch.retry = send
		state.queued = append(state.queued, send.key)
	}
	r.startTrickleQueueLocked()
}
