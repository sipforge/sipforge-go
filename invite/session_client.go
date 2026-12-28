package invite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// ClientSendOptions configures the initial INVITE and the routing of its
// subsequent dialog ACK and a BYE after refusing a late offer.
// TLSClientPolicy is immutable and may be shared.
type ClientSendOptions struct {
	sipforge.InviteClientOptions
	TLSClientPolicy *sipforge.TLSClientPolicy
}

type clientSessionState struct {
	attempt         *initialClientAttempt
	pendingForkACKs map[sipforge.DialogKey]*forkACKSend
	redirect        *clientRedirect
	intervalRetried bool
}

// The session mutex protects an attempt and its handles. The transaction
// owns one protocol hold until destruction, including the Timer M window.
type initialClientAttempt struct {
	tx             *sipforge.Transaction
	cancellation   *clientCancellation
	transport      *sipforge.Transport
	tls            *sipforge.TLSClientPolicy
	offer          *sdp.SessionDescription
	early          map[sipforge.DialogKey]*sdp.SessionDescription
	previewAt      sipforge.DialogKey
	forks          map[sipforge.DialogKey]*clientForkACK
	selected       sipforge.DialogKey
	success        Cause
	ackErr         error
	refused        bool
	ackReady       bool
	ackDraft       *sipforge.SendContext
	ackBusy        bool
	ackCancel      context.CancelFunc
	ackRepeats     uint64
	ackReplay      *sipforge.InviteReplay
	redirectCancel context.CancelFunc
	timer          timerFields
	timerTemplate  *sip.Message
	timerOptions   ClientSendOptions
	timerPeer      netip.AddrPort
	timerWriteStop context.CancelFunc
	timerRetry     bool
	timerReplaced  bool
	trickle        trickleInviteState
	recording      siprec.MetadataSnapshot
}

// PrepareInvite creates the initial INVITE without changing the session
// state. A non-nil offer is serialized as a complete SDP body. The caller
// owns the send reference and may complete its preparation before sending.
func (s *Session) PrepareInvite(offer *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	allowed := r.role == sipforge.TransactionClient && r.state == Null && r.client.attempt == nil
	timer := r.timerRequestLocked(true)
	r.mu.Unlock()
	if !allowed {
		return nil, sipforge.ErrDialogState
	}
	dialog := r.currentDialog()
	if dialog == nil {
		return nil, sipforge.ErrDialogState
	}
	defer dialog.Release()
	out, err := dialog.PrepareInvite()
	if err != nil {
		return nil, err
	}
	if err := applyInviteReliability(out.Message(), r.options.Reliability); err != nil {
		out.Release()
		return nil, err
	}
	if err := r.advertiseUpdate(out.Message()); err != nil {
		out.Release()
		return nil, err
	}
	if err := r.writeClientTimerFields(out.Message(), timer); err != nil {
		out.Release()
		return nil, err
	}
	r.mu.Lock()
	err = r.prepareTrickleInviteLocked(out.Message())
	r.mu.Unlock()
	if err != nil {
		out.Release()
		return nil, err
	}
	if offer != nil {
		body, err := NewDescriptionBody(offer)
		if err == nil {
			err = out.Message().SetBody(body)
		}
		if err != nil {
			out.Release()
			return nil, err
		}
	}
	return out, nil
}

// SendInvite submits the initial INVITE on the selected transport. An
// accepted send transfers out, including while I/O is pending. Rejection
// preserves the caller's reference. Serialize preparation and submission of
// out. The supplied context applies to the INVITE's initial transport write.
func (s *Session) SendInvite(ctx context.Context, out *sipforge.SendContext, transport *sipforge.Transport, peer netip.AddrPort, options ClientSendOptions) (sipforge.TransportSendResult, bool, error) {
	var zero sipforge.TransportSendResult
	r, err := s.session()
	if err != nil {
		return zero, false, err
	}
	if ctx == nil || out.Message() == nil {
		return zero, false, sipforge.ErrInvalidTransaction
	}
	if transport.Info().Type.IsWebSocket() {
		selectedPeer, err := r.service.endpoint.CheckWebSocketSelection(transport, options.TLSClientPolicy)
		if err != nil {
			return zero, false, err
		}
		if peer != (netip.AddrPort{}) && (peer.Port() != selectedPeer.Port() || peer.Addr().Unmap() != selectedPeer.Addr().Unmap()) {
			return zero, false, sipforge.ErrUnsuitableTransport
		}
	}
	offer, err := InspectDescription(out.Message())
	if err != nil {
		return zero, false, err
	}
	recording, err := captureRecordingInvite(r.options.RecordingRole, out.Message(), offer)
	if err != nil {
		return zero, false, err
	}
	held := transport.Retain()
	if held == nil {
		return zero, false, sipforge.ErrUnsuitableTransport
	}
	if err := r.advertiseUpdate(out.Message()); err != nil {
		held.Release()
		return zero, false, err
	}
	r.mu.Lock()
	timer := r.timerRequestLocked(true)
	trickle, err := r.captureTrickleInviteLocked(out.Message())
	r.mu.Unlock()
	if err != nil {
		held.Release()
		return zero, false, err
	}
	if err := r.writeClientTimerFields(out.Message(), timer); err != nil {
		held.Release()
		return zero, false, err
	}
	var template *sip.Message
	if r.options.OnRedirect != nil || timer.supported {
		template, err = out.CloneLogicalRequest()
		if err != nil {
			held.Release()
			return zero, false, err
		}
	}
	var redirect *clientRedirect
	if r.options.OnRedirect != nil {
		redirect = &clientRedirect{
			template: template, offer: offer, options: options, preferred: held.Retain(), recording: recording,
			targets: newRedirectTargets(template.RequestURI(), r.options.RedirectLimit),
		}
		redirect.targets.rejectSIPS = !redirectContactIsSecure(template)
	}
	attempt := &initialClientAttempt{
		transport: held, offer: offer, tls: options.TLSClientPolicy,
		timer: timer, timerTemplate: template, timerOptions: options, timerPeer: peer,
		trickle: trickleInviteState{sent: trickle}, recording: recording,
	}
	r.mu.Lock()
	if r.role != sipforge.TransactionClient || r.state != Null || r.client.attempt != nil {
		r.mu.Unlock()
		held.Release()
		redirect.release()
		return zero, false, sipforge.ErrDialogState
	}
	r.client.attempt = attempt
	r.client.redirect = redirect
	r.mu.Unlock()
	if !r.holdProtocol() {
		r.releaseClientResources()
		return zero, false, sipforge.ErrEndpointClosed
	}
	dialog := r.currentDialog()
	if dialog == nil {
		r.retireClientAttempt(attempt)
		return zero, false, sipforge.ErrDialogState
	}
	tx, err := dialog.NewInviteTransaction(out, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		r.clientInviteEvent(attempt, tx, event)
	})
	dialog.Release()
	if err != nil {
		r.retireClientAttempt(attempt)
		return zero, false, err
	}
	defer tx.Release()
	r.mu.Lock()
	if r.client.attempt != attempt {
		r.mu.Unlock()
		return zero, false, sipforge.ErrDialogState
	}
	attempt.tx = tx.Retain()
	r.cseq = tx.Info().CSeq
	r.mu.Unlock()
	result, pending, err := tx.SendInvite(ctx, out, transport, peer, options.InviteClientOptions)
	if err != nil {
		r.mu.Lock()
		if r.client.attempt == attempt {
			attempt.refused = true
		}
		r.mu.Unlock()
		_ = tx.Terminate(0)
		r.retireClientAttempt(attempt)
	}
	return result, pending, err
}

func (r *sessionRecord) retireClientAttempt(attempt *initialClientAttempt) {
	if !r.retain() {
		return
	}
	defer r.release(false)
	r.mu.Lock()
	if r.client.attempt != attempt {
		r.mu.Unlock()
		return
	}
	if r.state == Null {
		r.cseq = 0
	}
	for key := range r.infoProgress {
		if key != attempt.selected {
			r.dropInfoProgressLocked(key)
		}
	}
	r.client.attempt = nil
	redirect := r.client.redirect
	r.client.redirect = nil
	// The temporary reference above prevents final destruction under mu.
	r.releaseProtocol()
	r.mu.Unlock()
	attempt.release()
	redirect.release()
}

func (r *sessionRecord) releaseClientResources() {
	r.mu.Lock()
	attempt := r.client.attempt
	r.client.attempt = nil
	redirect := r.client.redirect
	r.client.redirect = nil
	r.mu.Unlock()
	redirect.release()
	if attempt != nil {
		attempt.release()
	}
}

func (attempt *initialClientAttempt) release() {
	attempt.releaseForkACKs()
	if attempt.redirectCancel != nil {
		attempt.redirectCancel()
	}
	if attempt.timerWriteStop != nil {
		attempt.timerWriteStop()
	}
	if attempt.ackCancel != nil {
		attempt.ackCancel()
	}
	if attempt.tx != nil {
		attempt.tx.Release()
	}
	if attempt.transport != nil {
		attempt.transport.Release()
	}
	if attempt.ackDraft != nil {
		attempt.ackDraft.Release()
	}
	if attempt.ackReplay != nil {
		attempt.ackReplay.Release()
	}
}

func (r *sessionRecord) clientInviteEvent(attempt *initialClientAttempt, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	r.mu.Lock()
	active := r.client.attempt == attempt && !attempt.refused
	replaced := attempt.timerReplaced
	r.mu.Unlock()
	if !active {
		if replaced {
			if event.State == sipforge.TransactionDestroyed {
				defer r.release(false)
				defer attempt.release()
			}
			r.reportTransaction(tx, event)
		}
		return
	}
	if event.State == sipforge.TransactionDestroyed {
		defer r.retireClientAttempt(attempt)
		defer r.removeReliableClientInvite(tx.Info().Key)
	}
	if !receivedInviteSuccess(event) && !receivedInviteProgress(event) {
		r.reportTransaction(tx, event)
	}
	switch {
	case event.Kind == sipforge.TransactionTransmit && event.State == sipforge.TransactionCalling:
		r.mu.Lock()
		if r.client.attempt == attempt && (r.state == Null || (attempt.redirectCancel != nil || attempt.timerRetry) && r.state == Early) {
			r.setStateLocked(Calling, Cause{}, nil)
		}
		r.mu.Unlock()
		r.flushNotifications()
	case event.Kind == sipforge.TransactionReceive && event.Receive != nil:
		r.clientInviteResponse(attempt, tx, event)
	case event.State == sipforge.TransactionTerminated:
		r.removeReliableClientInvite(tx.Info().Key)
		if event.Kind == sipforge.TransactionProtocolTimer || event.Kind == sipforge.TransactionTransportFailure {
			cause := Cause{Code: event.StatusCode, Err: event.Err}
			if cause.Code == 0 {
				cause = defaultEndCause(cause, 503)
			}
			if r.redirectFailure(attempt, cause, nil, time.Time{}) {
				return
			}
		}
		r.mu.Lock()
		if r.client.attempt == attempt {
			switch r.state {
			case Calling, Early:
				if attempt.cancellation == nil || attempt.cancellation.terminal == nil {
					cause := Cause{Code: event.StatusCode, Err: event.Err}
					if attempt.selected == (sipforge.DialogKey{}) && cause.Code >= 200 && cause.Code < 300 {
						cause = timeoutEndCause(event.Err)
					}
					r.finishClientInvitationLocked(attempt, cause, nil, errors.Is(event.Err, sipforge.ErrInviteCancelled))
				}
			case Connecting:
				cause := errors.Join(event.Err, attempt.ackErr)
				if cause == nil {
					cause = sipforge.ErrTransactionTimeout
				}
				r.setStateLocked(Disconnected, Cause{Code: 408, Err: cause}, nil)
			}
		}
		r.mu.Unlock()
		r.flushClientTermination()
	}
}

func (r *sessionRecord) clientInviteResponse(attempt *initialClientAttempt, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	status, in := event.StatusCode, event.Receive
	if status >= 100 && status < 200 && event.State == sipforge.TransactionProceeding && !receivedInviteProgress(event) {
		r.sendDeferredClientCancellation(attempt)
	}
	if status >= 200 && status < 300 && event.State == sipforge.TransactionAccepted {
		r.mu.Lock()
		if r.client.attempt == attempt {
			r.clearClientCancelLocked(attempt)
		}
		r.mu.Unlock()
		r.clearRedirect()
	}
	cause := Cause{Code: status, Received: true, Err: event.Err}
	if message, ok := in.Message().(interface{ ReasonPhrase() []byte }); ok {
		cause.Reason = string(message.ReasonPhrase())
	}
	switch {
	case receivedInviteProgress(event):
		branch := sessionResponseBranch(tx, in)
		if branch != nil {
			defer branch.Release()
			info := branch.Info()
			if info.State == sipforge.DialogEarly && info.Key.RemoteTag != "" {
				reliable, err := r.receiveReliableClientProgress(tx.Info(), branch, attempt, nil, cause, in)
				if !reliable {
					err = r.clientProvisional(attempt, branch, info.Key, cause, in)
				}
				event.Err = errors.Join(event.Err, err)
			}
		}
		r.reportTransaction(tx, event)
		r.sendDeferredClientCancellation(attempt)
		r.flushNotifications()
	case receivedInviteSuccess(event):
		branch := sessionResponseBranch(tx, in)
		if branch != nil {
			r.clientSuccess(attempt, tx, branch, cause, event, false)
		} else {
			r.reportTransaction(tx, event)
		}
	case status >= 300 && status < 700 && event.State == sipforge.TransactionCompleted:
		r.removeReliableClientInvite(tx.Info().Key)
		response := snapshotSessionResponse(in)
		if status == 422 && attempt.timer.supported {
			if event.Err == nil {
				handled, err := r.retryInitialTimerInterval(attempt, in.Message())
				if handled {
					return
				}
				cause.Err = err
			}
		} else if r.redirectFailure(attempt, cause, response, in.ReceivedAt()) {
			return
		}
		r.clearRedirect()
		r.mu.Lock()
		if r.client.attempt == attempt {
			r.finishClientInvitationLocked(attempt, cause, response, true)
		}
		r.mu.Unlock()
		r.flushClientTermination()
	}
}

func sessionResponseBranch(tx *sipforge.Transaction, in *sipforge.ReceiveContext) *sipforge.Dialog {
	key, _, _ := invitationWireIdentity(in.Message(), false)
	if key.RemoteTag == "" || in.InviteForkClaimed() {
		return nil
	}
	branch := in.Dialog()
	if branch != nil && branch.Info().Key == key {
		return branch
	}
	branch.Release()
	origin := tx.Dialog()
	if origin == nil {
		return nil
	}
	defer origin.Release()
	branch, _ = origin.Fork(in)
	return branch
}

func (r *sessionRecord) clientProvisional(attempt *initialClientAttempt, branch *sipforge.Dialog, key sipforge.DialogKey, cause Cause, in *sipforge.ReceiveContext) error {
	var preview *sdp.SessionDescription
	if attempt.offer != nil {
		preview, _ = InspectDescription(in.Message())
		if preview != nil {
			role := r.options.RecordingRole
			if validateInitialAnswer(attempt.offer, preview, role.Peer()) != nil ||
				role.Valid() && siprec.CheckContact(in.Message(), role.Peer(), false) != nil {
				preview = nil
			}
		}
	}
	r.mu.Lock()
	if r.client.attempt != attempt || (r.state != Calling && r.state != Early) ||
		attempt.tx != nil && r.updateLostEarlyLocked(key, attempt.tx.Info().CSeq) {
		r.mu.Unlock()
		return nil
	}
	r.learnClientUpdateCapabilities(branch, in.Message())
	trickleErr := r.receiveTrickleInviteLocked(&attempt.trickle, key, in.Message(), false, false, in.ReceivedAt())
	if _, seen := attempt.early[key]; !seen {
		r.noteClientEarlyLocked(attempt, key, cause, snapshotSessionResponse(in))
	}
	previousPreview := attempt.early[key]
	var reliableMedia *reliableClientMedia
	if attempt.tx != nil {
		reliableMedia = r.reliableClientMediaLocked(attempt.tx.Info().Key, key)
	}
	if reliableMedia != nil {
		preview = nil
	}
	if preview != nil && previousPreview == nil {
		attempt.early[key] = preview
		if attempt.previewAt == (sipforge.DialogKey{}) {
			attempt.previewAt = key
			r.notifyExchangeLocked(ExchangeResult{Local: attempt.offer, Remote: preview, Preview: true})
		}
	}
	if cause.Code >= 180 && cause.Code < 190 {
		progress, err := r.reserveInfoProgressLocked(branch)
		trickleErr = errors.Join(trickleErr, err)
		if progress != nil && attempt.offer != nil && reliableMedia == nil {
			progress.local, progress.remote = attempt.offer, attempt.early[key]
			progress.clientReady = true
			r.seedTrickleDescriptionsLocked(key, progress.local, progress.remote)
			if r.canTrickleLocked(key) {
				r.queueTrickleConfirmationLocked(key)
			}
		}
	}
	r.mu.Unlock()
	return trickleErr
}

func (r *sessionRecord) noteClientEarlyLocked(attempt *initialClientAttempt, key sipforge.DialogKey, cause Cause, response sipforge.MessageView) {
	if attempt.early == nil {
		attempt.early = make(map[sipforge.DialogKey]*sdp.SessionDescription)
	}
	if _, seen := attempt.early[key]; seen {
		return
	}
	attempt.early[key] = nil
	if r.state == Calling {
		r.setStateLocked(Early, cause, response)
	} else if callback := r.options.OnState; callback != nil {
		event := StateEvent{Previous: Early, State: Early, Cause: cause, Response: response}
		r.emitLocked(func(session *Session) { callback(session, event) })
	}
}

func (r *sessionRecord) clientSuccess(attempt *initialClientAttempt, tx *sipforge.Transaction, branch *sipforge.Dialog, cause Cause, event sipforge.TransactionEvent, deferred bool) {
	defer branch.Release()
	in := event.Receive
	report := !deferred
	defer func() {
		if report {
			r.reportTransaction(tx, event)
		}
	}()
	info := branch.Info()
	if info.State != sipforge.DialogConfirmed || info.Key.RemoteTag == "" {
		return
	}
	key := reliableClientKey{invite: tx.Info().Key, dialog: info.Key}
	if !deferred {
		disposition := r.deferReliableClientFinal(key, in, func() (func(*sipforge.ReceiveContext), func()) {
			heldTX, heldBranch := tx.Retain(), branch.Retain()
			return func(snapshot *sipforge.ReceiveContext) {
				copy := event
				copy.Receive = snapshot
				r.clientSuccess(attempt, heldTX, heldBranch.Retain(), cause, copy, true)
			}, func() { heldBranch.Release(); heldTX.Release() }
		})
		switch disposition {
		case finalParked:
			return
		case finalForkOverflow:
			r.mu.Lock()
			alreadySelected := r.client.attempt == attempt && attempt.selected == info.Key
			r.mu.Unlock()
			if !alreadySelected {
				r.ackUnwantedFork(attempt, tx, branch, in)
				return
			}
		}
	}
	r.finishReliableClientInvite(key.invite)
	r.mu.Lock()
	if r.client.attempt != attempt {
		r.mu.Unlock()
		return
	}
	if attempt.forks[info.Key] != nil || r.updateLostEarlyLocked(info.Key, tx.Info().CSeq) {
		r.mu.Unlock()
		r.ackUnwantedFork(attempt, tx, branch, in)
		return
	}
	if attempt.selected != (sipforge.DialogKey{}) {
		if attempt.selected != info.Key {
			r.mu.Unlock()
			r.ackUnwantedFork(attempt, tx, branch, in)
			return
		}
		replay := attempt.ackReplay
		if replay == nil && attempt.ackBusy {
			attempt.ackRepeats++
		}
		r.mu.Unlock()
		if replay != nil {
			_ = replay.Repeat(context.Background())
		} else {
			r.maybeAutoACK()
		}
		return
	}
	reliablyNegotiated := r.reliableClientMediaLocked(key.invite, info.Key) != nil
	r.mu.Unlock()
	var description *sdp.SessionDescription
	var mediaErr error
	recording := r.options.RecordingRole
	if !reliablyNegotiated || recording.Valid() {
		description, mediaErr = InspectDescription(in.Message())
		if mediaErr == nil && description == nil {
			mediaErr = fmt.Errorf("%w: missing SDP in initial success", ErrInvalidDescription)
		}
	}
	if recording.Valid() {
		mediaErr = errors.Join(mediaErr, siprec.CheckContact(in.Message(), recording.Peer(), true))
	}
	if err := r.selectDialog(branch); err != nil {
		if errors.Is(err, sipforge.ErrEndpointCapacity) {
			r.ackUnwantedFork(attempt, tx, branch, in)
			r.mu.Lock()
			if r.client.attempt == attempt && (r.state == Calling || r.state == Early) {
				cause.Err = errors.Join(cause.Err, err)
				r.cause = cause
				if callback := r.options.OnState; callback != nil {
					event := StateEvent{Previous: r.state, State: r.state, Cause: cause, Response: snapshotSessionResponse(in)}
					r.emitLocked(func(session *Session) { callback(session, event) })
				}
			}
			r.mu.Unlock()
			r.flushNotifications()
		}
		return
	}
	r.mu.Lock()
	if r.client.attempt != attempt || (r.state != Calling && r.state != Early) {
		r.mu.Unlock()
		return
	}
	if r.updateLostEarlyLocked(info.Key, tx.Info().CSeq) {
		r.mu.Unlock()
		r.ackUnwantedFork(attempt, tx, branch, in)
		return
	}
	attempt.selected, attempt.success = info.Key, cause
	r.learnClientUpdateCapabilities(branch, in.Message())
	event.Err = errors.Join(event.Err,
		r.clientTimerSuccessLocked(info.Key, attempt.timer, in.Message(), in.ReceivedAt(), true),
		r.receiveTrickleInviteLocked(&attempt.trickle, info.Key, in.Message(), false, true, in.ReceivedAt()))
	r.setStateLocked(Connecting, cause, snapshotSessionResponse(in))
	reliable := r.reliableClientMediaLocked(key.invite, info.Key)
	if reliable != nil && !recording.Valid() {
		mediaErr = nil
		if !reliable.published {
			r.setActiveDescriptionsLocked(reliable.local, reliable.remote)
			reliable.published = true
		}
		r.notifyReliableClientMediaLocked(reliable)
	} else if attempt.offer != nil {
		if mediaErr == nil {
			if recording.Valid() {
				// Require a usable final body without replacing the branch's
				// first usable answer from a provisional response.
				mediaErr = validateInitialAnswer(attempt.offer, description, recording.Peer())
			}
			if reliable != nil {
				description = reliable.remote
			} else if preview := attempt.early[info.Key]; preview != nil {
				description = preview
			}
			if !recording.Valid() {
				mediaErr = validateAnswerShape(attempt.offer, description)
			}
		}
		if mediaErr == nil {
			r.setActiveDescriptionsLocked(attempt.offer, description)
			if attempt.previewAt != info.Key {
				r.notifyExchangeLocked(ExchangeResult{Local: attempt.offer, Remote: description})
			}
		}
	} else if recording.Valid() && reliable != nil {
		mediaErr = errors.Join(mediaErr, fmt.Errorf("%w: late recording offer must arrive in the initial success", ErrInvalidDescription))
	} else if mediaErr == nil {
		r.pendingRemoteOffer = description
		r.notifyOfferLocked(description, r.cseq)
	}
	if mediaErr != nil {
		if recording.Valid() {
			attempt.success.Err = errors.Join(attempt.success.Err, mediaErr)
			r.rejectAnswer = true
			if attempt.offer == nil && reliable == nil && description != nil {
				r.pendingAnswer = rejectingDescription(description)
			}
			r.setActiveDescriptionsLocked(nil, nil)
		}
		r.notifyExchangeLocked(ExchangeResult{Local: attempt.offer, Err: mediaErr})
	}
	r.emitLocked(func(s *Session) {
		r.mu.Lock()
		ready := r.client.attempt == attempt && r.state == Connecting && !attempt.ackBusy
		if ready {
			attempt.ackReady = true
		}
		delegate := r.options.OnACK
		r.mu.Unlock()
		if !ready {
			return
		}
		if delegate != nil {
			delegate(s)
		} else {
			r.maybeAutoACK()
		}
	})
	r.mu.Unlock()
	if report {
		report = false
		r.reportTransaction(tx, event)
	}
	r.flushNotifications()
}

func (r *sessionRecord) learnClientUpdateCapabilities(branch *sipforge.Dialog, message sipforge.MessageView) {
	if r.service.updateEnabled.Load() {
		_ = branch.UpdateRemoteCapabilities(message, false)
	}
}

func clientDescriptionsEqual(left, right *sdp.SessionDescription) bool {
	if left == nil || right == nil {
		return left == right
	}
	a, errA := left.Marshal()
	b, errB := right.Marshal()
	return errA == nil && errB == nil && bytes.Equal(a, b)
}
