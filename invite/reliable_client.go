package invite

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	reliableClientBranchLimit = 64
	reliableClientGapLimit    = 16
	reliableClientByteLimit   = 128 << 10
)

type reliableClientKey struct {
	invite sipforge.TransactionKey
	dialog sipforge.DialogKey
}

// The session mutex protects progress, including the application offer lane.
type reliableClientState struct {
	branches           map[reliableClientKey]*reliableClientBranch
	sending            map[sipforge.DialogKey]*reliableClientBranch
	waiting            *reliableClientBranch
	offers             []*reliableClientBranch
	gapCount, gapBytes int
	finalBytes         int
	finals             map[sipforge.TransactionKey]*reliableClientFinalQueue
}

type reliableClientBranch struct {
	key       reliableClientKey
	cseq      uint32
	initial   *initialClientAttempt
	mod       *modification
	dialog    *sipforge.Dialog
	preferred *sipforge.Transport
	tls       *sipforge.TLSClientPolicy
	next      uint32
	first     uint32
	refreshed uint32
	gaps      map[uint32]*reliableClientResponse
	current   *reliableClientResponse
	retry     *reliableClientResponse
	media     *reliableClientMedia
	final     bool
}

type reliableClientResponse struct {
	rseq          uint32
	cause         Cause
	wire          sipforge.MessageView
	at            time.Time
	size          int
	answer        *sdp.SessionDescription
	media         *reliableClientMedia
	offer         *sdp.SessionDescription
	ready         bool
	dispatching   bool
	admitted      bool
	stream        bool
	peerSeen      bool
	written       bool
	succeeded     bool
	updateMarked  bool
	writeErr      error
	cancel        context.CancelFunc
	deferredFinal *reliableClientFinalQueue
}

type reliableClientMedia struct {
	local, remote *sdp.SessionDescription
	published     bool
	notified      bool
}

func (r *sessionRecord) receiveReliableClientProgress(tx sipforge.TransactionInfo, dialog *sipforge.Dialog, initial *initialClientAttempt, mod *modification, cause Cause, in *sipforge.ReceiveContext) (bool, error) {
	rseq, reliable, err := parseReliableProvisional(in.Message())
	if !reliable && err == nil {
		return false, nil
	}
	if err != nil || r.options.Reliability == ReliabilityDisabled || dialog == nil {
		return true, nil
	}
	key, cseq, method := invitationWireIdentity(in.Message(), false)
	if key.RemoteTag == "" || dialog.Info().Key != key || cseq != tx.CSeq || method != sip.MethodInvite {
		return true, nil
	}
	r.mu.Lock()
	if initial != nil && (r.client.attempt != initial || (r.state != Calling && r.state != Early) || r.updateLostEarlyLocked(key, cseq)) ||
		mod != nil && (r.mod != mod || !r.canContinueReinviteLocked()) {
		r.mu.Unlock()
		return true, nil
	}
	state := &r.reliableClient
	branchKey := reliableClientKey{invite: tx.Key, dialog: key}
	branch := state.branches[branchKey]
	if branch == nil {
		if rseq == 0 || rseq > math.MaxInt32 || len(state.branches) >= reliableClientBranchLimit {
			r.mu.Unlock()
			return true, nil
		}
		branch = &reliableClientBranch{key: branchKey, cseq: cseq, initial: initial, mod: mod, next: rseq, first: rseq, dialog: dialog.Retain()}
		if initial != nil {
			branch.preferred, branch.tls = initial.transport.Retain(), initial.tls
		} else {
			branch.preferred, branch.tls = mod.client.flow.Retain(), mod.client.tls
		}
		if state.branches == nil {
			state.branches = make(map[reliableClientKey]*reliableClientBranch)
		}
		state.branches[branchKey] = branch
	}
	if branch.final || branch.next == 0 || rseq < branch.next ||
		(branch.current != nil && branch.current.rseq == rseq) || branch.gaps[rseq] != nil {
		r.mu.Unlock()
		return true, nil
	}
	size := len(in.FrameBytes())
	if branch.current != nil || rseq != branch.next {
		if state.gapCount >= reliableClientGapLimit || size > reliableClientByteLimit-state.gapBytes {
			r.mu.Unlock()
			return true, nil
		}
		if wire := snapshotSessionResponse(in); wire != nil {
			if branch.gaps == nil {
				branch.gaps = make(map[uint32]*reliableClientResponse)
			}
			branch.gaps[rseq] = &reliableClientResponse{rseq: rseq, cause: cause, wire: wire, at: in.ReceivedAt(), size: size}
			state.gapCount++
			state.gapBytes += size
		}
		r.mu.Unlock()
		return true, nil
	}
	wire := snapshotSessionResponse(in)
	if wire == nil {
		r.mu.Unlock()
		return true, nil
	}
	branch.current = &reliableClientResponse{rseq: rseq, cause: cause, wire: wire, at: in.ReceivedAt()}
	trickleErr := r.processReliableProgressLocked(branch)
	r.mu.Unlock()
	return true, trickleErr
}

func (r *sessionRecord) processReliableProgressLocked(branch *reliableClientBranch) error {
	progress := branch.current
	wire := progress.wire
	progress.wire = nil
	var offer, preview *sdp.SessionDescription
	var tx *sipforge.Transaction
	var trickle *trickleInviteState
	recording := r.options.RecordingRole
	if branch.initial != nil {
		tx, trickle = branch.initial.tx, &branch.initial.trickle
	} else {
		tx, trickle = branch.mod.tx, &branch.mod.client.trickle
	}
	var trickleErr error
	if tx != nil && progress.rseq > branch.refreshed {
		// Contact evidence follows accepted RSeq order. Retrying a failed
		// local PRACK never reapplies an older response's Contact.
		_ = branch.dialog.ApplyReliableInviteResponse(tx, wire)
		r.learnClientUpdateCapabilities(branch.dialog, wire)
		trickleErr = r.receiveTrickleInviteLocked(trickle, branch.key.dialog, wire, true, false, progress.at)
		branch.refreshed = progress.rseq
	}
	if attempt := branch.initial; attempt != nil {
		r.noteClientEarlyLocked(attempt, branch.key.dialog, progress.cause, wire)
		offer, preview = attempt.offer, attempt.early[branch.key.dialog]
		if info, err := r.reserveInfoProgressLocked(branch.dialog); err != nil {
			trickleErr = errors.Join(trickleErr, err)
		} else if info != nil && branch.media == nil {
			info.local, info.remote = offer, preview
		}
	} else {
		offer, preview = branch.mod.offer, branch.mod.preview
	}
	if branch.media == nil {
		description, err := InspectDescription(wire)
		switch {
		case err != nil:
			r.notifyExchangeLocked(ExchangeResult{Local: offer, Err: err})
		case description != nil && offer != nil:
			err = validateInitialAnswer(offer, description, recording.Peer())
			if err == nil && recording.Valid() {
				err = siprec.CheckContact(wire, recording.Peer(), false)
			}
			if err == nil && preview != nil && !clientDescriptionsEqual(preview, description) {
				err = fmt.Errorf("%w: reliable answer differs from provisional preview", ErrInvalidDescription)
			}
			if err == nil {
				progress.media = &reliableClientMedia{local: offer, remote: description}
			} else {
				r.notifyExchangeLocked(ExchangeResult{Local: offer, Err: err})
			}
		case description != nil && progress.rseq == branch.first && branch.initial != nil && recording.Valid():
			// An unexpected early offer still needs an answer in PRACK.
			// Reject every stream without handing it to the application.
			progress.offer = description
			progress.answer = rejectingDescription(description)
			progress.media = &reliableClientMedia{local: progress.answer, remote: description}
		case description != nil && progress.rseq == branch.first:
			progress.offer = description
			if recording.Valid() {
				err := siprec.CheckContact(wire, recording.Peer(), false)
				if err == nil {
					err = validateRecordingUpdateOffer(recording.Peer(), r.remoteActive, description)
				}
				if err != nil {
					// Answer the received offer in PRACK without adopting
					// a recording stream the peer could not introduce.
					progress.answer = rejectingDescription(description)
					branch.mod.client.mediaErr = err
					break
				}
			}
			if retry := branch.retry; retry != nil && retry.rseq == progress.rseq && retry.answer != nil && clientDescriptionsEqual(retry.offer, description) {
				progress.answer = retry.answer
				progress.media = &reliableClientMedia{local: retry.answer, remote: description}
				break
			}
			r.reliableClient.offers = append(r.reliableClient.offers, branch)
			r.exposeReliableClientOfferLocked()
			return trickleErr
		}
	}
	progress.ready = true
	r.queueReliableClientPRACKLocked(branch)
	return trickleErr
}

func (r *sessionRecord) exposeReliableClientOfferLocked() {
	state := &r.reliableClient
	if state.waiting != nil {
		return
	}
	detailed, basic := r.options.OnOfferDetail, r.options.OnOffer
	for len(state.offers) > 0 {
		branch := state.offers[0]
		state.offers[0] = nil
		state.offers = state.offers[1:]
		if state.branches[branch.key] != branch || branch.final || branch.current == nil {
			continue
		}
		progress := branch.current
		state.waiting = branch
		if detailed == nil && basic == nil {
			return
		}
		r.emitLocked(func(session *Session) {
			r.mu.Lock()
			active := r.reliableClient.waiting == branch && branch.current == progress && !branch.final
			r.mu.Unlock()
			if !active {
				return
			}
			owned, err := cloneDescription(progress.offer)
			if err != nil {
				return
			}
			if detailed != nil {
				detailed(session, OfferEvent{Description: owned, Dialog: branch.key.dialog, CSeq: branch.cseq})
			} else {
				basic(session, owned)
			}
		})
		return
	}
}

func (r *sessionRecord) setReliableClientAnswer(staged *sdp.SessionDescription) (bool, error) {
	r.mu.Lock()
	branch := r.reliableClient.waiting
	if branch == nil {
		r.mu.Unlock()
		return false, nil
	}
	progress := branch.current
	if progress == nil || progress.offer == nil || progress.answer != nil || branch.final || r.state == Disconnected {
		r.mu.Unlock()
		return true, sipforge.ErrDialogState
	}
	if err := validateInitialAnswer(progress.offer, staged, r.options.RecordingRole); err != nil {
		r.mu.Unlock()
		return true, err
	}
	staged, err := r.carryTrickledDescriptionLocked(branch.key.dialog, staged, false)
	if err != nil {
		r.mu.Unlock()
		return true, err
	}
	progress.answer = staged
	progress.media = &reliableClientMedia{local: staged, remote: progress.offer}
	progress.ready = true
	r.queueReliableClientPRACKLocked(branch)
	r.mu.Unlock()
	r.flushNotifications()
	return true, nil
}

func (r *sessionRecord) reliableClientMediaLocked(invite sipforge.TransactionKey, key sipforge.DialogKey) *reliableClientMedia {
	if branch := r.reliableClient.branches[reliableClientKey{invite: invite, dialog: key}]; branch != nil {
		return branch.media
	}
	return nil
}

func (r *sessionRecord) publishReliableClientMediaLocked(branch *reliableClientBranch, media *reliableClientMedia) {
	if r.state == Disconnected || branch.mod != nil && (r.mod != branch.mod || !r.canContinueReinviteLocked()) {
		return
	}
	if attempt := branch.initial; attempt != nil {
		if r.options.RecordingRole.Valid() || r.updateLostEarlyLocked(branch.key.dialog, branch.cseq) ||
			(attempt.selected != (sipforge.DialogKey{}) && attempt.selected != branch.key.dialog) {
			return
		}
	}
	if !media.published && r.dialog.Info().Key == branch.key.dialog {
		r.setActiveDescriptionsLocked(media.local, media.remote)
		media.published = true
	}
	r.notifyReliableClientMediaLocked(media)
}

func (r *sessionRecord) notifyReliableClientMediaLocked(media *reliableClientMedia) {
	if !media.notified {
		media.notified = true
		r.notifyExchangeLocked(ExchangeResult{Local: media.local, Remote: media.remote})
	}
}
