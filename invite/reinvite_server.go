package invite

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// The session mutex protects the server exchange, including the response
// template and the exact submission accepted for an encoded body check.
type reinviteServerState struct {
	member           *serverInviteMembership
	template         *sipforge.InviteResponseTemplate
	submission       *serverSubmission
	targetBefore     *sip.URI
	replay           *serverSuccessReplay
	refusal          int
	unsupported      string
	retryAfter       bool
	automatic        bool
	autoRetry        func()
	autoTried        bool
	executed         bool
	cancelSuccess    bool
	final            bool
	refreshed        bool
	sawNewer         bool
	awaitFailureACK  bool
	ending           *reinviteServerEnd
	reliable         *serverReliableInvite
	timerRequest     timerFields
	timerResponse    timerFields
	timerRejection   timerFields
	timerRejected    bool
	dialogKey        sipforge.DialogKey
	trickle          trickleServerExchange
	recordingMedia   recordingUpdateMedia
	recording        *recordingUpdate
	recordingReady   bool
	recordingWritten bool
}

type reinviteServerEnd struct {
	cancel     context.CancelFunc
	stop       func() bool
	retry      func()
	retried    bool
	retire     bool
	retiring   bool
	submission *serverSubmission
}

func (r *sessionRecord) claimReinvite(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	tx := in.Transaction()
	if tx == nil {
		return false
	}
	if !r.retain() {
		// A usage snapshot can outlive its final session owner. Retire
		// this request after its receive lane rather than leaving Trying
		// without an owner to send a final.
		retirePeerBYE(tx)
		return true
	}
	info, dialogInfo := tx.Info(), dialog.Info()
	// Dispatch and the pinned owner receive the same borrowed transaction
	// identity. Keep its pointer only as a map key. A Via key can be reused
	// after retirement has unlinked a record but before its owner is called.
	member := &serverInviteMembership{transaction: tx}
	mod := &modification{role: sipforge.TransactionServer, cseq: info.CSeq, tx: tx.Retain()}
	mod.server.member = member
	member.modification = mod
	reliable, rejectedReliability := serverReliability(r.options.Reliability, in.Message())
	trickleRequest, trickleErr := parseTrickleWire(in.Message())
	unsupportedTrickle := r.options.TrickleICE == TrickleICEDisabled && trickleRequest.required
	media := r.inspectRecordingUpdate(in.Message())
	offer := media.offer
	timerRequest, timerErr := requestTimerFieldsForServer(r.options.SessionTimer.Policy, in.Message())
	timerRequired := hasTimerHeaderOption(in.Message(), sip.HeaderRequire)
	mod.server.timerRequest, mod.server.dialogKey = timerRequest, dialogInfo.Key

	r.mu.Lock()
	if r.dialog.Info().Key != dialogInfo.Key {
		r.mu.Unlock()
		mod.tx.Release()
		r.release(false)
		return false
	}
	if timerErr == nil && (r.state == Connecting || r.canContinueReinviteLocked()) {
		r.learnTimerMinimumLocked(dialogInfo.Key, timerRequest.minimum)
	}
	unsupportedTimer := timerRequired && (r.timer.stopped || r.options.SessionTimer.Policy == SessionTimerDisabled)
	for seq, old := range r.serverReinviteReplays {
		if seq < info.CSeq && old.server.refreshed {
			old.server.sawNewer = true
			if r.mod == old {
				// A new request can recover an exchange whose old answer
				// never reached the lost Contact. An old ACK cannot commit it.
				r.mod = nil
			}
		}
	}
	switch {
	case !r.canReinviteLocked():
		mod.server.refusal = 481
		if r.canContinueReinviteLocked() || (r.state == Connecting && !r.end.participationEnded &&
			!r.end.automatic && r.end.pendingPeer == nil) {
			mod.server.refusal = 491
		}
	case r.mod != nil && r.mod.role == sipforge.TransactionClient:
		mod.server.refusal = 491
	case r.mod != nil && r.mod.server.final:
		mod.server.refusal = 491 // An offer in the previous success awaits its answer in ACK.
	case r.mod != nil:
		mod.server.refusal = 500
		mod.server.retryAfter = info.CSeq > r.mod.cseq && !r.mod.server.final
	case r.serverReinviteReplays[info.CSeq] != nil:
		mod.server.refusal = 500
	case rejectedReliability == 420 || unsupportedTrickle || rejectedReliability == 421 && unsupportedTimer || media.refusal == 420:
		mod.server.refusal = 420
		var unsupported []string
		if rejectedReliability == 420 {
			unsupported = append(unsupported, reliabilityOption)
		}
		if unsupportedTimer {
			unsupported = append(unsupported, timerOption)
		}
		if unsupportedTrickle {
			unsupported = append(unsupported, trickleOption)
		}
		if media.refusal == 420 {
			unsupported = append(unsupported, recordingOption)
		}
		mod.server.unsupported = strings.Join(unsupported, ", ")
	case rejectedReliability == 421:
		mod.server.refusal = rejectedReliability
	case media.refusal != 0:
		mod.server.refusal = media.refusal
		mod.server.recordingMedia.fields = media.fields
	case offer != nil && r.outstandingOfferLocked() == updateOfferLocal:
		mod.server.refusal = 491
	case offer != nil && r.outstandingOfferLocked() == updateOfferRemote:
		mod.server.refusal, mod.server.retryAfter = 500, true
	case unsupportedTimer:
		mod.server.refusal, mod.server.unsupported = 420, timerOption
	case timerErr != nil:
		mod.server.refusal, mod.server.timerRejected = 400, true
	case trickleErr != nil:
		mod.server.refusal = 400
	default:
		timer, rejected := r.serverTimerFieldsLocked(mod.server.timerRequest, false)
		if rejected != 0 {
			mod.server.refusal, mod.server.timerRejected = rejected, true
			mod.server.timerRejection = serverTimerFailureFields(rejected, timer)
		} else {
			mod.server.timerResponse = timer
			mod.server.trickle = r.newTrickleServerExchangeLocked(trickleRequest)
			r.cancelReinviteRetryLocked()
			mod.server.targetBefore = dialogInfo.Target
			mod.remoteOffer = offer
			mod.server.recordingMedia = media
			if offer != nil {
				r.cancelUpdateRetryLocked()
			}
			r.mod = mod
			if reliable {
				mod.server.reliable = newServerReliableInvite(info.CSeq, mod)
			}
		}
	}
	if r.serverReinvites == nil {
		r.serverReinvites = make(map[*sipforge.Transaction]*modification)
	}
	// Each member owns the session reference obtained at entry, even
	// when the request was refused before application admission.
	r.serverReinvites[tx] = mod
	accepted := mod.server.refusal == 0
	if !accepted {
		r.armServerReinviteEndLocked(mod)
	}
	r.mu.Unlock()

	if err := r.service.registerServerInvite(member, info, dialogInfo.Key, r); err != nil {
		r.retireReinviteServer(tx, mod)
		retirePeerBYE(tx)
		return true
	}
	if accepted {
		template, err := dialog.CaptureInviteResponse(in)
		r.mu.Lock()
		if r.mod == mod {
			mod.server.template = template
			if err != nil {
				mod.server.refusal = 500
				r.armServerReinviteEndLocked(mod)
			}
		}
		r.mu.Unlock()
	}
	return true
}

func (r *sessionRecord) receiveReinvite(dialog *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	r.mu.Lock()
	mod := r.serverReinvites[tx]
	borrowed := mod != nil && r.retain()
	r.mu.Unlock()
	if !borrowed {
		if event.State == sipforge.TransactionDestroyed {
			key := tx.Info().Key
			r.service.mu.Lock()
			member := r.service.serverINVITEs[key]
			r.service.mu.Unlock()
			if member != nil && member.session == r && member.transaction == tx {
				r.service.retireServerInvite(member)
			}
		}
		return
	}
	defer r.release(false)
	if event.State == sipforge.TransactionDestroyed {
		r.retireReinviteServer(tx, mod)
	}

	switch {
	case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
		r.beginReinviteServer(tx, mod, event.Receive)
	case event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionAccepted:
		// If ACK overlapped capture, the transaction lane now follows it.
		r.observeReinviteACK(dialog, event.Receive)
	case event.Kind == sipforge.TransactionTransmit:
		r.reinviteServerTransmitted(mod, event.StatusCode)
	case event.Kind == sipforge.TransactionTransportFailure:
		r.reinviteServerSendFailed(tx, mod, event)
	case event.State == sipforge.TransactionTerminated:
		r.clearReinviteFailureACK(mod)
		r.settleReinviteServer(mod)
	case event.State == sipforge.TransactionConfirmed:
		r.clearReinviteFailureACK(mod)
	}
	r.reportTransaction(tx, event)
}

func (r *sessionRecord) beginReinviteServer(tx *sipforge.Transaction, mod *modification, in *sipforge.ReceiveContext) {
	r.mu.Lock()
	refusal, retryAfter := mod.server.refusal, mod.server.retryAfter
	if refusal == 0 && mod.server.ending != nil {
		r.mu.Unlock()
		r.driveServerReinviteEnd(mod)
		return
	}
	if refusal == 0 && (r.mod != mod || !r.canContinueReinviteLocked()) {
		refusal = 481
	}
	media := mod.server.recordingMedia
	r.mu.Unlock()
	if refusal != 0 {
		r.refuseReinviteServer(tx, mod, in, refusal, retryAfter)
		return
	}
	recording, reply, status := r.verifyRecordingUpdate(in, media)
	offer := media.offer

	var request sipforge.MessageView
	if status == 0 && (r.options.OnReinvite != nil || offer == nil && r.options.LocalReinviteOffer != nil) {
		request = snapshotSessionResponse(in)
	}
	r.mu.Lock()
	mod.server.recordingMedia = recordingUpdateMedia{}
	if mod.server.ending != nil {
		r.mu.Unlock()
		reply.Release()
		r.driveServerReinviteEnd(mod)
		return
	}
	if r.mod != mod || !r.canContinueReinviteLocked() {
		r.mu.Unlock()
		reply.Release()
		r.refuseReinviteServer(tx, mod, in, 481, false)
		return
	}
	if status != 0 {
		mod.server.refusal = status
		r.mu.Unlock()
		r.refuseReinviteServerWithResponse(tx, mod, in, status, false, reply)
		return
	}
	mod.server.recording = recording
	if offer != nil {
		r.notifyOfferLocked(offer, mod.cseq)
	} else {
		mod.offer = r.localActive
	}
	r.emitLocked(func(session *Session) {
		r.controlReinviteServer(session, mod, request, offer)
	})
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) controlReinviteServer(session *Session, mod *modification, request sipforge.MessageView, offer *sdp.SessionDescription) {
	r.mu.Lock()
	active := r.mod == mod && r.canContinueReinviteLocked()
	r.mu.Unlock()
	if !active {
		return
	}

	event := ReinviteEvent{CSeq: mod.cseq, Request: request}
	if offer != nil {
		event.Offer, _ = cloneDescription(offer)
	} else if choose := r.options.LocalReinviteOffer; choose != nil {
		description, err := choose(session, event)
		if err == nil {
			description, err = cloneDescription(description)
		}
		r.mu.Lock()
		if r.mod != mod || !r.canContinueReinviteLocked() {
			r.mu.Unlock()
			return
		}
		if err == nil {
			err = validateRecordingUpdateOffer(r.options.RecordingRole, r.localActive, description)
		}
		mod.offer = description
		if err != nil {
			mod.offer = nil
			r.notifyExchangeLocked(ExchangeResult{Err: err})
		}
		r.mu.Unlock()
	}

	mode := ReinviteAutomatic
	if control := r.options.OnReinvite; control != nil {
		mode = control(session, event)
	}
	r.mu.Lock()
	if r.mod == mod && !mod.server.final {
		mod.server.automatic = mode == ReinviteAutomatic
	}
	r.mu.Unlock()
	r.maybeAutoReinviteResponse(mod)
}

func (r *sessionRecord) refuseReinviteServer(tx *sipforge.Transaction, mod *modification, in *sipforge.ReceiveContext, code int, retryAfter bool) {
	r.refuseReinviteServerWithResponse(tx, mod, in, code, retryAfter, nil)
}

func (r *sessionRecord) refuseReinviteServerWithResponse(tx *sipforge.Transaction, mod *modification, in *sipforge.ReceiveContext, code int, retryAfter bool, out *sipforge.SendContext) {
	supplied := out != nil
	r.mu.Lock()
	mod.server.refusal = code
	timerRejected, timer := mod.server.timerRejected, mod.server.timerRejection
	unsupported := mod.server.unsupported
	fields := mod.server.recordingMedia.fields
	mod.server.recordingMedia = recordingUpdateMedia{}
	mod.server.recording = nil
	ending := r.armServerReinviteEndLocked(mod)
	expired := ending != nil && ending.retire
	r.mu.Unlock()
	if expired {
		out.Release()
		r.retireEndingReinvite(mod, ending)
		return
	}

	var err error
	if out == nil {
		out, err = r.service.endpoint.NewResponse(in, code, "")
	}
	if err == nil && retryAfter {
		row, _ := sip.NewGenericUintHeader([]byte("Retry-After"), uint64(rand.IntN(11)))
		err = out.Message().AppendHeader(row)
	}
	if err == nil && timerRejected {
		err = r.writeServerTimerResponse(out.Message(), timer, code)
	} else if err == nil && code == 420 && unsupported != "" {
		row, _ := sip.NewGenericHeader([]byte("Unsupported"), []byte(unsupported))
		err = out.Message().AppendHeader(row)
	} else if err == nil && code == 421 && !supplied {
		row, _ := sip.NewGenericHeader([]byte("Require"), []byte(reliabilityOption))
		err = out.Message().AppendHeader(row)
	}
	for _, field := range fields {
		if err != nil {
			break
		}
		var row sip.Header
		row, _, err = sip.ParseHeaderValue([]byte(field.name), []byte(field.value))
		if err == nil {
			err = out.Message().AppendHeader(row)
		}
	}
	if err == nil {
		_, _, err = tx.SendInviteResponse(context.Background(), out)
	}
	if err != nil {
		out.Release()
		if supplied && errors.Is(err, sipforge.ErrInvalidTransaction) {
			// A verifier draft may have a matching dialog and a mismatched
			// Via. The transaction's native identity check stays decisive.
			r.refuseReinviteServer(tx, mod, in, 500, false)
			return
		}
		r.settleReinviteServer(mod)
		_ = tx.RetirePendingInvite()
	}
}

func (r *sessionRecord) reinviteTimerRefusalWireLocked(key sipforge.DialogKey, cseq uint32, branch string) (int, timerFields, bool) {
	for _, mod := range r.serverReinvites {
		if mod.server.timerRejected && mod.server.dialogKey == key && mod.cseq == cseq &&
			mod.tx != nil && mod.tx.Info().Branch == branch {
			return mod.server.refusal, mod.server.timerRejection, true
		}
	}
	return 0, timerFields{}, false
}

func (r *sessionRecord) reinviteUnsupportedWireLocked(key sipforge.DialogKey, cseq uint32, branch string) (string, bool) {
	for _, mod := range r.serverReinvites {
		if mod.server.refusal == 420 && mod.server.unsupported != "" && mod.server.dialogKey == key && mod.cseq == cseq &&
			mod.tx != nil && mod.tx.Info().Branch == branch {
			return mod.server.unsupported, true
		}
	}
	return "", false
}

// PrepareReinviteResponse builds an owned response to the pending inbound
// modification. Keep description stable during the call. A nil description
// with 183 or success uses a staged answer or the applicable local offer.
func (s *Session) PrepareReinviteResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	mod := r.mod
	r.mu.Unlock()
	return r.prepareReinviteResponse(mod, code, reason, description, nil)
}

func (r *sessionRecord) prepareReinviteResponse(mod *modification, code int, reason string, description *sdp.SessionDescription, ending *reinviteServerEnd) (*sipforge.SendContext, error) {
	r.mu.Lock()
	if !r.canSubmitReinviteLocked(mod, ending) ||
		ending == nil && code >= 300 && mod.server.executed && !mod.server.reliable.timeoutFinal(code) {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	template, remoteOffer, preview := mod.server.template, mod.remoteOffer, mod.preview
	timer := r.timerFieldsForServerResponseLocked(mod.server.timerResponse, 0, code)
	trickle := mod.server.trickle
	inv := mod.server.reliable
	skipAnswer := code >= 200 && code < 300 && inv.permitsEmptySuccess()
	if description == nil {
		switch {
		case !skipAnswer && remoteOffer != nil && (code == 183 && inv.permitsProvisionalDefault() || code >= 200 && code < 300):
			description = mod.answer
			if preview != nil {
				description = preview
			}
		case !skipAnswer && remoteOffer == nil && (code >= 200 && code < 300 || inv != nil && code == 183 && inv.permitsProvisionalDefault()):
			description = mod.offer
		}
	}
	if r.conflictingReinviteResponseOfferLocked(mod, code, description) {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	err := validateReliableServerDescription(inv, code, description, remoteOffer, preview)
	if err == nil {
		err = r.validateReinviteRecordingResponseLocked(code, remoteOffer, description)
	}
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}

	var body *sip.Body
	if description != nil {
		var err error
		body, err = NewDescriptionBody(description)
		if err != nil {
			return nil, err
		}
	}
	out, err := template.Prepare(code, reason)
	if err != nil {
		return nil, err
	}
	if err := r.advertiseServerInviteUpdate(out.Message(), inv, code, description); err != nil {
		out.Release()
		return nil, err
	}
	if err := r.writeServerTimerResponse(out.Message(), timer, 0); err != nil {
		out.Release()
		return nil, err
	}
	if _, err := r.prepareTrickleInviteResponse(out.Message(), trickle); err != nil {
		out.Release()
		return nil, err
	}
	if body != nil {
		if err := out.Message().SetBody(body); err != nil {
			out.Release()
			return nil, err
		}
	}
	return out, nil
}

func (r *sessionRecord) canRespondReinviteLocked(mod *modification) bool {
	return r.canSubmitReinviteLocked(mod, nil)
}

func (r *sessionRecord) validateReinviteRecordingResponseLocked(code int, remoteOffer, description *sdp.SessionDescription) error {
	role := r.options.RecordingRole
	if role != RecordingSRS || code <= 100 || code >= 300 || description == nil {
		return nil
	}
	if remoteOffer == nil {
		return validateRecordingUpdateOffer(role, r.localActive, description)
	}
	return validateInitialAnswer(remoteOffer, description, role)
}

func (r *sessionRecord) canSubmitReinviteLocked(mod *modification, ending *reinviteServerEnd) bool {
	if mod == nil || r.mod != mod || mod.role != sipforge.TransactionServer ||
		mod.tx == nil || mod.server.template == nil || mod.server.refusal != 0 ||
		mod.server.final || mod.server.ending != ending {
		return false
	}
	if ending != nil {
		return true
	}
	media := mod.server.recordingMedia
	pendingVerification := media.present || media.offer != nil && r.options.RecordingRole.Peer() == RecordingSRS
	return !pendingVerification && r.canContinueReinviteLocked()
}

func (r *sessionRecord) canStageServerReinviteAnswerLocked(mod *modification) bool {
	return r.canRespondReinviteLocked(mod) && mod.remoteOffer != nil && mod.server.submission == nil
}

// SendReinviteResponse submits a prepared response on the current inbound
// modification. An accepted send consumes out. If submission fails before
// admission, the caller retains out. Transport outcomes are reported on the
// transaction.
func (s *Session) SendReinviteResponse(ctx context.Context, out *sipforge.SendContext) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	r.mu.Lock()
	mod := r.mod
	r.mu.Unlock()
	return r.sendReinviteResponse(ctx, mod, out, nil)
}

func (r *sessionRecord) sendReinviteResponse(ctx context.Context, mod *modification, out *sipforge.SendContext, ending *reinviteServerEnd) error {
	return r.sendReinviteReliableQueuedResponse(ctx, mod, out, ending, nil)
}

func (r *sessionRecord) sendReinviteReliableQueuedResponse(ctx context.Context, mod *modification, out *sipforge.SendContext, ending *reinviteServerEnd, draining *serverReliableDraft) error {
	message := out.Message()
	if ctx == nil || message == nil || message.IsRequest() {
		return sipforge.ErrInvalidTransaction
	}
	done := ctx.Done()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	key, sequence, method := invitationWireIdentity(message, true)
	if mod == nil || method != sip.MethodInvite || sequence != mod.cseq {
		return sipforge.ErrInvalidTransaction
	}
	dialog := out.Dialog()
	if dialog == nil {
		return sipforge.ErrInvalidTransaction
	}
	defer dialog.Release()
	if dialog.Info().Key != key || dialog.Endpoint() != r.service.endpoint {
		return sipforge.ErrInvalidTransaction
	}
	code := message.StatusCode()
	submission := &serverSubmission{code: code, reason: string(message.ReasonPhrase()), recordingRole: r.options.RecordingRole}
	if code < 300 {
		var err error
		submission.description, err = InspectDescription(message)
		if err != nil {
			return err
		}
	}
	r.mu.Lock()
	if !r.canSubmitReinviteLocked(mod, ending) ||
		ending == nil && code >= 300 && mod.server.executed && !mod.server.reliable.timeoutFinal(code) || r.dialog.Info().Key != key {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	if r.conflictingReinviteResponseOfferLocked(mod, code, submission.description) {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	if mod.preview == nil {
		carried, err := r.carryTrickledDescriptionLocked(key, submission.description, mod.remoteOffer == nil)
		if err == nil && carried != submission.description {
			err = setReinviteBody(out, carried)
		}
		if err != nil {
			r.mu.Unlock()
			return err
		}
		submission.description = carried
	}
	timer := r.timerFieldsForServerResponseLocked(mod.server.timerResponse, 0, code)
	if err := r.writeServerTimerResponse(message, timer, 0); err != nil {
		r.mu.Unlock()
		return err
	}
	submission.timer = timer
	trickle := mod.server.trickle
	wire, err := r.prepareTrickleInviteResponse(message, trickle)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	submission.trickle = wire
	inv := mod.server.reliable
	if err := validateReliableServerDescription(inv, code, submission.description, mod.remoteOffer, mod.preview); err != nil {
		r.mu.Unlock()
		return err
	}
	if err := r.validateReinviteRecordingResponseLocked(code, mod.remoteOffer, submission.description); err != nil {
		r.mu.Unlock()
		return err
	}
	if err := r.advertiseServerInviteUpdate(message, inv, code, submission.description); err != nil {
		r.mu.Unlock()
		return err
	}
	if queued, err := r.queueReliableServerLocked(inv, ctx, done, out, submission, ending, draining); queued || err != nil {
		r.mu.Unlock()
		return err
	}
	if mod.server.submission != nil {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	progress, err := r.stageReliableServerLocked(inv, out, submission, mod.remoteOffer)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	tx := mod.tx.Retain()
	recording := mod.server.recording != nil
	mod.server.submission = submission
	if ending != nil {
		ending.submission = submission
	}
	r.mu.Unlock()
	defer tx.Release()

	if progress != nil {
		_, _, err = r.nativeReliableServerResponse(ctx, tx, out, inv, progress)
	} else if code >= 200 && code < 300 {
		capture := func(wire *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
			r.captureReinviteServerReplay(mod, submission, wire, admitted, timers)
		}
		written := r.confirmServerInviteWrite(key, tx.Info().Key, mod.server.timerRequest, submission, false, trickle)
		if recording {
			confirm := written
			written = func(at time.Time) {
				if confirm != nil {
					confirm(at)
				}
				r.reinviteRecordingWritten(mod, submission)
			}
		}
		if written != nil {
			_, _, err = tx.SendInviteResponseWithReplayAndWriteConfirmation(ctx, out, capture, written)
		} else {
			_, _, err = tx.SendInviteResponseWithReplay(ctx, out, capture)
		}
	} else {
		_, _, err = tx.SendInviteResponse(ctx, out)
	}
	if err != nil {
		r.mu.Lock()
		if mod.server.submission == submission {
			mod.server.submission = nil
		}
		r.mu.Unlock()
		r.reliableServerResponseFailed(inv, submission)
		if ending == nil {
			r.driveServerReinviteEnd(mod)
		}
	}
	return err
}

func (r *sessionRecord) reinviteServerTransmitted(mod *modification, code int) {
	r.mu.Lock()
	inv := mod.server.reliable
	if code >= 300 {
		mod.server.awaitFailureACK = true
	}
	submission := mod.server.submission
	if submission != nil && submission.code == code {
		mod.server.submission = nil
		if code > 100 && code < 200 && mod.preview == nil {
			mod.preview = submission.description
			if mod.preview != nil && r.mod == mod && r.canContinueReinviteLocked() {
				r.notifyExchangeLocked(ExchangeResult{Local: mod.preview, Remote: mod.remoteOffer, Preview: true})
			}
		}
	}
	r.mu.Unlock()
	if code >= 200 {
		r.finalizeReliableServerInvite(inv)
	}
	if code >= 300 {
		r.settleReinviteServer(mod)
	} else if code < 200 {
		if !r.driveServerReinviteEnd(mod) && code > 100 {
			r.maybeAutoReinviteResponse(mod)
		}
	}
	if code < 200 {
		r.drainReliableServer(inv)
	}
	r.flushNotifications()
}

func (r *sessionRecord) reinviteServerSendFailed(tx *sipforge.Transaction, mod *modification, event sipforge.TransactionEvent) {
	r.mu.Lock()
	attempted := event.AttemptedStatusCode
	refused := mod.server.refusal != 0 && mod.server.refusal == attempted
	var attempt *serverSubmission
	inv := mod.server.reliable
	if attempted >= 200 && attempted < 300 && mod.server.final && mod.server.recording != nil {
		mod.server.recording = nil
		if r.mod == mod {
			r.mod = nil
		}
	}
	var failedEnd *reinviteServerEnd
	// A failure of automatic Trying leaves a different queued response
	// bound to its encoded body.
	if mod.server.submission != nil && mod.server.submission.code == attempted {
		attempt = mod.server.submission
		if ending := mod.server.ending; ending != nil && ending.submission == mod.server.submission {
			failedEnd = ending
		}
		mod.server.submission = nil
		if attempted == 200 && (mod.server.automatic || mod.server.cancelSuccess) && r.canRespondReinviteLocked(mod) {
			r.notifyExchangeLocked(ExchangeResult{Err: event.Err})
		}
	}
	r.mu.Unlock()
	r.reliableServerResponseFailed(inv, attempt)
	r.retireReliableServerTimeout(inv, attempted)
	if refused {
		r.settleReinviteServer(mod)
		_ = tx.RetirePendingInvite()
	} else if failedEnd != nil {
		r.handleServerReinviteEndError(mod, failedEnd, event.Err)
	} else if !r.driveServerReinviteEnd(mod) && attempted > 100 && attempted < 200 {
		r.maybeAutoReinviteResponse(mod)
	}
	r.flushNotifications()
}

func (r *sessionRecord) settleReinviteServer(mod *modification) {
	r.mu.Lock()
	tx := mod.tx
	inv := mod.server.reliable
	ending := mod.server.ending
	mod.server.ending = nil
	mod.tx, mod.server.submission, mod.server.template = nil, nil, nil
	mod.server.recordingMedia = recordingUpdateMedia{}
	mod.server.cancelRetry()
	if mod.server.replay == nil {
		mod.server.recording = nil
	}
	if r.mod == mod && mod.server.replay == nil {
		r.mod = nil
	}
	r.mu.Unlock()
	tx.Release()
	ending.release()
	r.finalizeReliableServerInvite(inv)
}

func (r *sessionRecord) clearReinviteFailureACK(mod *modification) {
	r.mu.Lock()
	mod.server.awaitFailureACK = false
	r.mu.Unlock()
}

func (r *sessionRecord) hasPendingServerReinviteACKLocked() bool {
	for _, mod := range r.serverReinvites {
		if mod.server.awaitFailureACK {
			return true
		}
	}
	for _, mod := range r.serverReinviteReplays {
		if !mod.server.sawNewer {
			return true
		}
	}
	return false
}

// An admitted BYE ends local participation. Settle the one pending inbound
// request on its own transaction before revoking its usage or media state.
func (r *sessionRecord) endPendingServerReinvite() {
	r.mu.Lock()
	mod := r.mod
	if mod == nil || mod.role != sipforge.TransactionServer || mod.tx == nil ||
		mod.server.final || mod.server.ending != nil {
		r.mu.Unlock()
		return
	}
	r.armServerReinviteEndLocked(mod)
	mod.server.cancelRetry()
	r.mu.Unlock()
	r.driveServerReinviteEnd(mod)
}

// The claimed transaction member owns the session while this deadline is
// active. A refusal can wait behind a deferred Trying or response route.
func (r *sessionRecord) armServerReinviteEndLocked(mod *modification) *reinviteServerEnd {
	if mod.server.ending != nil || mod.tx == nil {
		return mod.server.ending
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	ending := &reinviteServerEnd{cancel: cancel}
	ending.stop = context.AfterFunc(ctx, func() {
		r.retireEndingReinvite(mod, ending)
	})
	mod.server.ending = ending
	return ending
}

func (r *sessionRecord) driveServerReinviteEnd(mod *modification) bool {
	r.mu.Lock()
	ending := mod.server.ending
	if ending == nil {
		r.mu.Unlock()
		return false
	}
	if ending.retire {
		r.mu.Unlock()
		r.retireEndingReinvite(mod, ending)
		return true
	}
	if !r.canSubmitReinviteLocked(mod, ending) || mod.server.submission != nil ||
		ending.retiring || ending.retry != nil {
		r.mu.Unlock()
		return true
	}
	code := 487
	if mod.server.executed && (mod.server.reliable.permitsEmptySuccess() || mod.answer != nil || mod.preview != nil || mod.remoteOffer == nil && mod.offer != nil) {
		code = 200
	}
	r.mu.Unlock()

	out, err := r.prepareReinviteResponse(mod, code, "", nil, ending)
	if err == nil {
		// Once admitted, the response transport owns the write. Stopping
		// the end watchdog on admission must not cancel a queued write.
		err = r.sendReinviteResponse(context.Background(), mod, out, ending)
	}
	if err != nil {
		out.Release()
		r.handleServerReinviteEndError(mod, ending, err)
	}
	return true
}

func (r *sessionRecord) handleServerReinviteEndError(mod *modification, ending *reinviteServerEnd, err error) {
	r.mu.Lock()
	if !r.canSubmitReinviteLocked(mod, ending) || mod.server.submission != nil || ending.retiring {
		r.mu.Unlock()
		return
	}
	if errors.Is(err, sipforge.ErrTransactionState) || errors.Is(err, sipforge.ErrEndpointCapacity) {
		if !ending.retried {
			ending.retried = true
			delay := r.service.endpoint.TransactionTimers().T1
			ending.retry, _ = r.dialog.After(delay, func() {
				r.mu.Lock()
				if mod.server.ending != ending {
					r.mu.Unlock()
					return
				}
				ending.retry = nil
				r.mu.Unlock()
				r.driveServerReinviteEnd(mod)
			})
		}
		// The root lane or a saturated transport can free before the retry.
		// CANCEL and an already admitted final can still settle this exchange.
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.retireEndingReinvite(mod, ending)
}

func (r *sessionRecord) retireEndingReinvite(mod *modification, ending *reinviteServerEnd) {
	r.mu.Lock()
	if mod.server.ending != ending || mod.tx == nil || ending.retiring {
		r.mu.Unlock()
		return
	}
	ending.retire = true
	switch mod.tx.Info().State {
	case sipforge.TransactionNull, sipforge.TransactionTrying, sipforge.TransactionProceeding:
	default:
		r.mu.Unlock()
		return
	}
	ending.retiring = true
	tx := mod.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	if err := tx.RetirePendingInvite(); err != nil {
		r.mu.Lock()
		if mod.server.ending == ending {
			ending.retiring = false
		}
		r.mu.Unlock()
	}
}

func (ending *reinviteServerEnd) release() {
	if ending != nil {
		ending.stop()
		ending.cancel()
		if ending.retry != nil {
			ending.retry()
		}
	}
}

func (r *sessionRecord) retireReinviteServer(tx *sipforge.Transaction, mod *modification) {
	r.service.retireServerInvite(mod.server.member)
	r.mu.Lock()
	owned := r.serverReinvites[tx] == mod
	if owned {
		delete(r.serverReinvites, tx)
	}
	r.mu.Unlock()
	r.settleReinviteServer(mod)
	if owned {
		r.release(false)
	}
}

// MarkReinviteExecuted marks a pending inbound modification as applied.
// Once claimed, a matching CANCEL receives 200 without canceling the INVITE.
// Stage the matching answer before relying on automatic success.
func (s *Session) MarkReinviteExecuted() error {
	r, err := s.session()
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	mod := r.mod
	if !r.canRespondReinviteLocked(mod) || mod.server.submission != nil && mod.server.submission.code >= 300 {
		return sipforge.ErrDialogState
	}
	if err := mod.tx.MarkInviteExecuted(); err != nil {
		return err
	}
	mod.server.executed = true
	return nil
}

func (r *sessionRecord) respondReinviteCancel(in *sipforge.ReceiveContext, mod *modification) {
	_, _, _ = r.service.endpoint.RespondToCancel(context.Background(), in, sipforge.StatefulResponseOptions{
		OnEvent: func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionTransmit && event.StatusCode == 200 {
				r.mu.Lock()
				if r.mod == mod && mod.server.executed {
					mod.server.cancelSuccess = true
				}
				r.mu.Unlock()
				if !r.driveServerReinviteEnd(mod) {
					r.maybeAutoReinviteResponse(mod)
				}
			} else if event.Kind == sipforge.TransactionTransportFailure {
				r.driveServerReinviteEnd(mod)
			}
			r.reportTransaction(tx, event)
		},
	})
}

func (r *sessionRecord) maybeAutoReinviteResponse(mod *modification) {
	r.mu.Lock()
	ready := r.canRespondReinviteLocked(mod) && mod.server.submission == nil && mod.server.autoRetry == nil &&
		(mod.server.automatic || mod.server.cancelSuccess) &&
		(mod.server.reliable.permitsEmptySuccess() || mod.answer != nil || mod.preview != nil ||
			mod.remoteOffer == nil && mod.offer != nil && !r.conflictingReinviteResponseOfferLocked(mod, 200, mod.offer))
	r.mu.Unlock()
	if !ready {
		return
	}
	out, err := r.prepareReinviteResponse(mod, 200, "", nil, nil)
	if err == nil {
		err = r.sendReinviteResponse(context.Background(), mod, out, nil)
	}
	if err != nil {
		out.Release()
		if errors.Is(err, sipforge.ErrTransactionState) && r.scheduleAutoReinviteResponse(mod) {
			return
		}
		r.mu.Lock()
		if r.canRespondReinviteLocked(mod) && mod.server.submission == nil {
			r.notifyExchangeLocked(ExchangeResult{Err: err})
		}
		r.mu.Unlock()
		r.flushNotifications()
	}
}

func (r *sessionRecord) conflictingReinviteResponseOfferLocked(mod *modification, code int, description *sdp.SessionDescription) bool {
	if description == nil || code <= 100 || code >= 300 || mod.remoteOffer != nil ||
		mod.server.reliable != nil && mod.server.reliable.media {
		return false
	}
	incoming, outgoing := r.update.incoming, r.update.outgoing
	return incoming != nil && incoming.offer != nil || outgoing != nil && outgoing.offer != nil
}

func (r *sessionRecord) resumeServerReinviteAfterUpdate() {
	r.mu.Lock()
	mod := r.mod
	resume := mod != nil && mod.role == sipforge.TransactionServer && mod.remoteOffer == nil
	if resume && !mod.server.final && mod.server.submission == nil && r.options.LocalReinviteOffer == nil {
		mod.offer = r.localActive
	}
	r.mu.Unlock()
	if resume {
		r.maybeAutoReinviteResponse(mod)
	}
}

func (r *sessionRecord) scheduleAutoReinviteResponse(mod *modification) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.canRespondReinviteLocked(mod) || mod.server.submission != nil || mod.server.autoTried {
		return false
	}
	mod.server.autoTried = true
	// A different dialog receive callback may have held the shared lane
	// when this application supplied its answer. Retry once off that lane.
	delay := r.service.endpoint.TransactionTimers().T1
	cancel, err := r.dialog.After(delay, func() {
		r.mu.Lock()
		mod.server.autoRetry = nil
		r.mu.Unlock()
		r.maybeAutoReinviteResponse(mod)
	})
	if err != nil {
		return false
	}
	mod.server.autoRetry = cancel
	return true
}

func (server *reinviteServerState) cancelRetry() {
	if server.autoRetry != nil {
		server.autoRetry()
		server.autoRetry = nil
	}
}
