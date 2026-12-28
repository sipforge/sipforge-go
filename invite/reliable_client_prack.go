package invite

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"slices"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (r *sessionRecord) queueReliableClientPRACKLocked(branch *reliableClientBranch) {
	state := &r.reliableClient
	progress := branch.current
	if branch.final || progress == nil || !progress.ready || state.sending[branch.key.dialog] != nil {
		return
	}
	if state.sending == nil {
		state.sending = make(map[sipforge.DialogKey]*reliableClientBranch)
	}
	state.sending[branch.key.dialog] = branch
	r.emitLocked(func(*Session) { r.sendReliableClientPRACK(branch, progress) })
}

func (r *sessionRecord) releaseReliableClientSendLocked(branch *reliableClientBranch) {
	state := &r.reliableClient
	key := branch.key.dialog
	if state.sending[key] != branch {
		return
	}
	delete(state.sending, key)
	for _, next := range state.branches {
		if next != branch && next.key.dialog == key {
			r.queueReliableClientPRACKLocked(next)
		}
	}
}

func (r *sessionRecord) sendReliableClientPRACK(branch *reliableClientBranch, progress *reliableClientResponse) {
	if !r.retain() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	r.mu.Lock()
	if r.reliableClient.branches[branch.key] != branch || branch.current != progress || branch.final || progress.cancel != nil {
		r.releaseReliableClientSendLocked(branch)
		r.mu.Unlock()
		cancel()
		r.release(false)
		return
	}
	progress.cancel = cancel
	dialog, preferred, tls := branch.dialog.Retain(), branch.preferred.Retain(), branch.tls
	answer := progress.answer
	r.mu.Unlock()

	method, _ := sip.BorrowMethod([]byte("PRACK"))
	out, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err == nil {
		err = setPRACKRAck(out.Message(), progress.rseq, branch.cseq)
	}
	if err == nil && answer != nil {
		err = setReinviteBody(out, answer)
	}
	clean := func() {
		dialog.Release()
		preferred.Release()
	}
	failed := func(err error) {
		out.Release()
		cancel()
		r.finishReliableClientPRACK(branch, progress, err)
		r.release(false)
	}
	if err == nil {
		err = r.locateModificationRequest(ctx, out, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
			defer clean()
			if err != nil {
				failed(err)
				return
			}
			r.mu.Lock()
			active := r.reliableClient.branches[branch.key] == branch && branch.current == progress
			if active {
				progress.dispatching = true
				progress.stream = !transport.Info().Datagram
			}
			r.mu.Unlock()
			if !active {
				failed(sipforge.ErrDialogState)
				return
			}
			send := sipforge.DialogSendOptions{Transport: transport, Peer: peer}
			if branch.initial != nil && branch.initial.offer == nil && progress.media != nil {
				send.OnWritten = func() { r.confirmReliableTricklePRACK(branch, progress) }
			}
			tx, err := dialog.SendRequest(ctx, out, send,
				func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					r.observeReliableClientPRACK(branch, progress, event)
					switch event.State {
					case sipforge.TransactionCompleted, sipforge.TransactionTerminated:
						cancel()
					case sipforge.TransactionDestroyed:
						defer r.release(false)
					}
					r.reportTransaction(tx, event)
				})
			if err != nil {
				failed(err)
				return
			}
			tx.Release()
			r.finishReliableClientPRACK(branch, progress, nil)
		})
	}
	if err != nil {
		clean()
		failed(err)
	}
}

func (r *sessionRecord) reliableClientWireLocked(key sipforge.DialogKey) (rseq, cseq uint32, expected *sdp.SessionDescription, matched bool) {
	if branch := r.reliableClient.sending[key]; branch != nil {
		if progress := branch.current; progress != nil && progress.dispatching && !progress.admitted {
			return progress.rseq, branch.cseq, progress.answer, true
		}
	}
	return 0, 0, nil, false
}

func (r *sessionRecord) observeReliableClientPRACK(branch *reliableClientBranch, progress *reliableClientResponse, event sipforge.TransactionEvent) {
	r.mu.Lock()
	if r.reliableClient.branches[branch.key] != branch {
		r.mu.Unlock()
		return
	}
	if event.Kind == sipforge.TransactionTransportFailure && event.State == sipforge.TransactionTerminated {
		if !progress.admitted {
			progress.writeErr = event.Err
		} else if progress.stream && !progress.peerSeen && !branch.final && branch.current == nil && branch.next == progress.rseq+1 {
			// With reliable transports, this is a failed first write. Retry
			// the same sequence if no subsequent progress proved delivery.
			branch.next = progress.rseq
			branch.retry = &reliableClientResponse{rseq: progress.rseq, offer: progress.offer, answer: progress.answer}
			if branch.media == progress.media {
				branch.media = nil
			}
		}
	}
	if event.Kind == sipforge.TransactionReceive && event.Err == nil && event.StatusCode >= 100 && event.StatusCode < 300 {
		progress.peerSeen = true
		if event.State == sipforge.TransactionCompleted && event.StatusCode >= 200 {
			progress.succeeded = true
			if branch.current == progress && !progress.admitted && progress.media != nil {
				// The matched final proves the PRACK was sent even when the
				// submission call has not yet finished publishing admission.
				branch.media = progress.media
				if r.reliableClient.waiting == branch {
					r.reliableClient.waiting = nil
				}
			}
		}
		if progress.media != nil && branch.media == progress.media {
			r.publishReliableClientMediaLocked(branch, progress.media)
		}
	}
	r.markReliableClientUpdateLocked(branch, progress)
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) markReliableClientUpdateLocked(branch *reliableClientBranch, progress *reliableClientResponse) {
	if branch.initial == nil || !progress.succeeded || progress.updateMarked ||
		progress.media == nil || branch.media != progress.media {
		return
	}
	progress.updateMarked = true
	r.markUpdatePRACKLocked(branch.key.dialog, branch.cseq)
}

func (r *sessionRecord) finishReliableClientPRACK(branch *reliableClientBranch, progress *reliableClientResponse, err error) {
	r.mu.Lock()
	state := &r.reliableClient
	r.releaseReliableClientSendLocked(branch)
	if state.branches[branch.key] != branch || branch.current != progress {
		r.mu.Unlock()
		r.flushNotifications()
		return
	}
	if err == nil && !progress.peerSeen {
		err = progress.writeErr
	}
	if err == nil {
		progress.admitted = true
		r.markReliableTrickleLocked(branch, progress)
		branch.retry = nil
		if progress.media != nil {
			branch.media = progress.media
			if !progress.stream || progress.peerSeen {
				r.publishReliableClientMediaLocked(branch, branch.media)
			}
		}
	}
	final := progress.deferredFinal
	progress.deferredFinal = nil
	branch.current = nil
	if state.waiting == branch {
		state.waiting = nil
	}
	r.exposeReliableClientOfferLocked()
	if err != nil {
		if !branch.final {
			branch.retry = &reliableClientResponse{rseq: progress.rseq, offer: progress.offer, answer: progress.answer}
			r.notifyExchangeLocked(ExchangeResult{Err: fmt.Errorf("send PRACK: %w", err)})
		}
	} else if progress.rseq != math.MaxUint32 {
		branch.next = progress.rseq + 1
		if next := branch.gaps[branch.next]; next != nil && !branch.final && final == nil {
			delete(branch.gaps, branch.next)
			state.gapCount--
			state.gapBytes -= next.size
			branch.current = next
			// The receive event has already been delivered for this buffered
			// response. Trickle validation state is retained by the branch.
			_ = r.processReliableProgressLocked(branch)
		}
	} else {
		branch.next = 0
	}
	r.markReliableClientUpdateLocked(branch, progress)
	r.mu.Unlock()
	if final != nil {
		r.drainReliableClientFinals(branch.key.invite, final)
	}
	r.flushNotifications()
}

func (r *sessionRecord) confirmReliableTricklePRACK(branch *reliableClientBranch, progress *reliableClientResponse) {
	r.mu.Lock()
	progress.written = true
	ready := r.markReliableTrickleLocked(branch, progress)
	r.mu.Unlock()
	if ready {
		r.flushNotifications()
	}
}

func (r *sessionRecord) markReliableTrickleLocked(branch *reliableClientBranch, progress *reliableClientResponse) bool {
	if branch.initial == nil || !progress.admitted || r.reliableClient.branches[branch.key] != branch {
		return false
	}
	info := r.infoProgress[branch.key.dialog]
	if info == nil || branch.initial.offer == nil && (progress.media == nil || !progress.written) {
		return false
	}
	if progress.media != nil {
		info.local, info.remote = progress.media.local, progress.media.remote
	}
	info.clientReady = true
	r.seedTrickleDescriptionsLocked(branch.key.dialog, info.local, info.remote)
	r.kickTrickleQueueLocked()
	return true
}

// A reliable SDP answer in PRACK can reach the peer while the local
// SendRequest call is still publishing admission. The INVITE final can then
// race that callback. Keep one owned final snapshot through this handoff.
type finalDisposition uint8

const (
	finalProceed finalDisposition = iota
	finalParked
	finalForkOverflow
)

type reliableClientFinalQueue struct {
	entries []*reliableClientFinal
	active  *reliableClientFinal
}

type reliableClientFinal struct {
	r       *sessionRecord
	key     sipforge.DialogKey
	in      *sipforge.ReceiveContext
	run     func(*sipforge.ReceiveContext)
	release func()
	bytes   int
	repeats uint64
}

func (f *reliableClientFinal) close() {
	if f != nil {
		f.in.Release()
		f.release()
		f.r.mu.Lock()
		f.r.reliableClient.finalBytes -= f.bytes
		f.r.mu.Unlock()
	}
}

func (f *reliableClientFinal) deliver(queue *reliableClientFinalQueue) {
	defer f.close()
	f.run(f.in)
	for {
		f.r.mu.Lock()
		repeats := f.repeats
		f.repeats = 0
		if repeats == 0 {
			queue.active = nil
		}
		f.r.mu.Unlock()
		if repeats == 0 {
			return
		}
		for range repeats {
			f.run(f.in)
		}
	}
}

func (r *sessionRecord) deferReliableClientFinal(key reliableClientKey, in *sipforge.ReceiveContext, own func() (func(*sipforge.ReceiveContext), func())) finalDisposition {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := &r.reliableClient
	queue := state.finals[key.invite]
	var progress *reliableClientResponse
	if queue == nil {
		branch := state.branches[key]
		if branch == nil || branch.current == nil {
			return finalProceed
		}
		progress = branch.current
		if !progress.dispatching || progress.admitted || progress.media == nil {
			return finalProceed
		}
	} else {
		if pending := queue.active; pending != nil && pending.key == key.dialog {
			if pending.repeats != math.MaxUint64 {
				pending.repeats++
			}
			return finalParked
		}
		for _, final := range queue.entries {
			if final.key == key.dialog {
				if final.repeats != math.MaxUint64 {
					final.repeats++
				}
				return finalParked
			}
		}
	}
	bytes := len(in.FrameBytes())
	if bytes > reliableClientByteLimit-state.finalBytes || (queue != nil && len(queue.entries) >= reliableClientBranchLimit) {
		if queue != nil {
			return finalForkOverflow
		}
		return finalProceed
	}
	copy, err := in.Clone()
	if err != nil {
		if queue != nil {
			return finalForkOverflow
		}
		return finalProceed
	}
	if queue == nil {
		queue = &reliableClientFinalQueue{}
		if state.finals == nil {
			state.finals = make(map[sipforge.TransactionKey]*reliableClientFinalQueue)
		}
		state.finals[key.invite] = queue
		progress.deferredFinal = queue
	}
	run, release := own()
	state.finalBytes += bytes
	queue.entries = append(queue.entries, &reliableClientFinal{r: r, key: key.dialog, in: copy, run: run, release: release, bytes: bytes})
	return finalParked
}

// Drain in arrival order while the INVITE remains barred from processing a
// later fork's final ahead of an earlier retained one.
func (r *sessionRecord) drainReliableClientFinals(invite sipforge.TransactionKey, queue *reliableClientFinalQueue) {
	for {
		r.mu.Lock()
		if r.reliableClient.finals[invite] != queue {
			r.mu.Unlock()
			return
		}
		if len(queue.entries) == 0 {
			delete(r.reliableClient.finals, invite)
			r.mu.Unlock()
			return
		}
		final := queue.entries[0]
		queue.active = final
		queue.entries[0] = nil
		queue.entries = queue.entries[1:]
		r.mu.Unlock()
		final.deliver(queue)
	}
}

func (r *sessionRecord) finishReliableClientInvite(invite sipforge.TransactionKey) {
	r.mu.Lock()
	state := &r.reliableClient
	var stopped []*reliableClientBranch
	for key, branch := range state.branches {
		if key.invite != invite || branch.final {
			continue
		}
		branch.final = true
		state.clearGaps(branch)
		if progress := branch.current; progress != nil && progress.cancel == nil {
			branch.current = nil
			stopped = append(stopped, branch)
			if state.waiting == branch {
				state.waiting = nil
			}
		}
	}
	for _, branch := range stopped {
		r.releaseReliableClientSendLocked(branch)
	}
	r.exposeReliableClientOfferLocked()
	r.mu.Unlock()
}

func (state *reliableClientState) clearGaps(branch *reliableClientBranch) {
	for _, response := range branch.gaps {
		state.gapCount--
		state.gapBytes -= response.size
	}
	branch.gaps = nil
}

func (r *sessionRecord) removeReliableClientInvite(invite sipforge.TransactionKey) {
	r.removeReliableClientBranches(func(key reliableClientKey) bool { return key.invite == invite })
}

func (r *sessionRecord) discardReliableClientProgress() {
	r.removeReliableClientBranches(func(reliableClientKey) bool { return true })
}

func (r *sessionRecord) removeReliableClientBranches(remove func(reliableClientKey) bool) {
	r.mu.Lock()
	state := &r.reliableClient
	var removed []*reliableClientBranch
	var finals []*reliableClientFinal
	for invite, pending := range state.finals {
		if remove(reliableClientKey{invite: invite}) {
			delete(state.finals, invite)
			finals = append(finals, pending.entries...)
			pending.entries = nil
		}
	}
	for key, branch := range state.branches {
		if !remove(key) {
			continue
		}
		delete(state.branches, key)
		state.clearGaps(branch)
		if state.waiting == branch {
			state.waiting = nil
		}
		removed = append(removed, branch)
	}
	state.offers = slices.DeleteFunc(state.offers, func(branch *reliableClientBranch) bool { return remove(branch.key) })
	for _, branch := range removed {
		if branch.current == nil || branch.current.cancel == nil {
			r.releaseReliableClientSendLocked(branch)
		}
	}
	r.exposeReliableClientOfferLocked()
	r.mu.Unlock()
	for _, final := range finals {
		final.close()
	}
	for _, branch := range removed {
		if progress := branch.current; progress != nil && progress.cancel != nil && !progress.admitted {
			progress.cancel()
		}
		branch.preferred.Release()
		branch.dialog.Release()
	}
}
