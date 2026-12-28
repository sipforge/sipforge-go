package invite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// ServerOptions configures the initial server dialog and its session callbacks.
type ServerOptions struct {
	SessionOptions
	Dialog sipforge.ServerDialogOptions
	// Languages applies the same content language preference as VerifyOptions.
	// Keep the slice stable throughout NewServer.
	Languages []string
	// RecordingMetadata applies the same opt-in policy as VerifyOptions.
	RecordingMetadata RecordingMetadataPolicy
}

// The session mutex protects the initial server exchange and its ownership.
type serverSessionState struct {
	tx             *sipforge.Transaction
	usage          *sipforge.DialogUsage
	template       *sipforge.InviteResponseTemplate
	transport      *sipforge.Transport
	submission     *serverSubmission
	preview        *sdp.SessionDescription
	localOffer     *sdp.SessionDescription
	replay         *serverSuccessReplay
	timingOut      bool
	acking         bool
	peerEnded      bool // Peer BYE disconnected the session while replay still awaits ACK.
	offerNotified  bool
	cancelResponse bool
	reliable       *serverReliableInvite
	timerRequest   timerFields
	timerResponse  timerFields
	timerRejected  int
	trickle        trickleServerExchange
}

type serverSubmission struct {
	code          int
	reason        string
	description   *sdp.SessionDescription
	refusal       *Cause
	rseq          uint32
	timer         timerFields
	trickle       trickleWire
	recordingRole RecordingRole
	recording     siprec.MetadataSnapshot
}

// NewServer associates a session with an incoming initial INVITE. Keep in live
// through this call. The caller owns the returned session, which starts in Null.
// This call can notify the application of the remote offer. The application
// prepares and submits the first response explicitly.
func (s *Service) NewServer(in *sipforge.ReceiveContext, options ServerOptions) (*Session, error) {
	if s == nil || in == nil || in.Message() == nil || in.Message().Method().Kind() != sip.MethodInvite {
		return nil, sipforge.ErrInvalidTransaction
	}
	if options.TrickleICE > TrickleICERequired {
		return nil, ErrInvalidTrickleICE
	}
	trickleRequest, err := parseTrickleWire(in.Message())
	if err != nil {
		return nil, err
	}
	if options.TrickleICE == TrickleICEDisabled && trickleRequest.required {
		return nil, fmt.Errorf("%w: unsupported required SIP option %s", ErrInvalidTrickleICE, trickleOption)
	}
	timerOptions, err := s.validateSessionTimer(options.SessionTimer)
	if err != nil {
		return nil, err
	}
	options.SessionTimer = timerOptions
	if code := verifyServerTimerPolicy(timerOptions.Policy, in.Message()); code != 0 {
		return nil, serverTimerRejectionError(code)
	}
	timerRequest, err := requestTimerFieldsForServer(timerOptions.Policy, in.Message())
	if err != nil {
		return nil, err
	}
	reliable, reject := serverReliability(options.Reliability, in.Message())
	if reject != 0 {
		return nil, fmt.Errorf("%w: INVITE reliability policy requires response %d", sipforge.ErrInvalidTransaction, reject)
	}
	recording, err := options.RecordingMetadata.forInvitation(in.Message())
	if err != nil {
		return nil, err
	}
	offer, err := inspectProfileInvitation(in.Message(), options.Languages, recording)
	if err != nil {
		return nil, err
	}
	if role := options.RecordingRole; role != 0 {
		if !role.Valid() || siprec.InvitationRole(in.Message()) != role.Peer() {
			return nil, siprec.ErrInvalidWire
		}
		if (offer != nil) != (role == RecordingSRS) {
			return nil, fmt.Errorf("%w: initial recording INVITE has unexpected session SDP", ErrInvalidDescription)
		}
	}

	var associated atomic.Pointer[sessionRecord]
	member := new(serverInviteMembership)
	tx, err := s.endpoint.NewInviteServerTransaction(in, sipforge.InviteServerOptions{EarlyResponseGuaranteed: true},
		func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.State == sipforge.TransactionDestroyed {
				s.retireServerInvite(member)
			}
			if r := associated.Load(); r != nil {
				r.onServerTransaction(tx, event)
			}
		})
	if err != nil {
		return nil, err
	}
	defer tx.Release()
	var ready bool
	defer func() {
		if !ready {
			_ = tx.Terminate(0)
		}
	}()

	dialog, err := s.endpoint.NewServerDialog(in, tx, options.Dialog)
	if err != nil {
		return nil, err
	}
	defer dialog.Release()
	template, err := dialog.CaptureInviteResponse(in)
	if err != nil {
		return nil, err
	}
	r, session, err := s.newSession(dialog, sipforge.TransactionServer, options.SessionOptions)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ready {
			r.releaseServerResources()
			r.releaseEstablishedEnd()
			r.releaseProtocol()
			session.Release()
		}
	}()
	identity := tx.Info()
	if !r.holdProtocol() {
		return nil, sipforge.ErrEndpointClosed
	}
	r.mu.Lock()
	if r.state == Disconnected {
		r.mu.Unlock()
		return nil, sipforge.ErrEndpointClosed
	}
	if err := r.reserveDialogEndLocked(dialog); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if _, err := r.reserveInfoProgressLocked(dialog); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	usage, err := dialog.AddUsage(sipforge.DialogUsageOptions{
		ObserveACK: func(_ *sipforge.Dialog, in *sipforge.ReceiveContext) {
			_, sequence, method := invitationWireIdentity(in.Message(), true)
			if method == sip.MethodAck && sequence == identity.CSeq && r.retain() {
				defer r.release(false)
				r.confirmServerSuccess(in)
			}
		},
	})
	if err != nil {
		r.mu.Unlock()
		return nil, err
	}
	r.cseq = identity.CSeq
	r.pendingRemoteOffer = offer
	r.seedTrickleDescriptionsLocked(dialog.Info().Key, nil, offer)
	r.server.tx = tx.Retain()
	r.server.usage = usage
	r.server.transport = in.Transport().Retain()
	r.server.template = template
	r.server.timerRequest = timerRequest
	r.server.timerResponse, r.server.timerRejected = r.serverTimerFieldsLocked(timerRequest, true)
	r.server.trickle = r.newTrickleServerExchangeLocked(trickleRequest)
	r.noteTrickleServerProgressLocked(dialog.Info().Key, r.server.trickle, trickleWire{})
	if reliable {
		r.server.reliable = newServerReliableInvite(identity.CSeq, nil)
	}
	r.mu.Unlock()
	if err := s.registerServerInvite(member, identity, dialog.Info().Key, r); err != nil {
		return nil, err
	}
	associated.Store(r)

	if err := tx.FeedRequest(in); err != nil {
		r.disconnectServer(Cause{Err: err})
		return nil, err
	}
	r.notifyInitialServerOffer()
	ready = true
	return session, nil
}

// PrepareResponse prepares an owned response to this session's initial server
// INVITE. Preparation leaves session state unchanged. A nil description in
// Session Progress (183) or a success uses the pending answer, or repeats
// the previously sent preview.
// For an offerless INVITE, supply the local offer with the successful response.
// Keep description stable for the call and release the returned send if unused.
// If the request proposes an unacceptable timer interval, the method returns
// an owned unsent 422 response together with ErrInvalidSessionTimer.
func (s *Session) PrepareResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	if r.role != sipforge.TransactionServer {
		return nil, sipforge.ErrDialogState
	}
	r.mu.Lock()
	template := r.server.template
	if template == nil || !r.initialServerResponseAllowedLocked() {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	rejected := r.server.timerRejected
	timer := r.timerFieldsForServerResponseLocked(r.server.timerResponse, rejected, code)
	trickle := r.server.trickle
	if rejected != 0 {
		r.mu.Unlock()
		out, err := template.Prepare(rejected, "")
		if err != nil {
			return nil, err
		}
		if err := r.writeServerTimerResponse(out.Message(), timer, rejected); err != nil {
			out.Release()
			return nil, err
		}
		if _, err := r.prepareTrickleInviteResponse(out.Message(), trickle); err != nil {
			out.Release()
			return nil, err
		}
		return out, serverTimerRejectionError(rejected)
	}
	inv := r.server.reliable
	skipAnswer := code >= 200 && code < 300 && inv.permitsEmptySuccess()
	if description == nil && !skipAnswer && (code == 183 && inv.permitsProvisionalDefault() || code >= 200 && code < 300) {
		description = r.pendingAnswer
		if r.server.preview != nil {
			description = r.server.preview
		}
	}
	err = validateReliableServerDescription(inv, code, description, r.pendingRemoteOffer, r.server.preview)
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

// SendResponse submits an initial response through the associated server
// transaction. Acceptance transfers out. An admission error before acceptance
// leaves out owned by the caller. A queued send publishes session progress on
// its transaction transmit event.
func (s *Session) SendResponse(ctx context.Context, out *sipforge.SendContext) (sipforge.TransportSendResult, bool, error) {
	r, err := s.session()
	if err != nil {
		return sipforge.TransportSendResult{}, false, err
	}
	return r.sendInitialServerResponse(ctx, out, nil)
}

func (r *sessionRecord) sendInitialServerResponse(ctx context.Context, out *sipforge.SendContext, refusal *Cause) (sipforge.TransportSendResult, bool, error) {
	return r.sendInitialReliableQueuedResponse(ctx, out, refusal, nil)
}

func (r *sessionRecord) sendInitialReliableQueuedResponse(ctx context.Context, out *sipforge.SendContext, refusal *Cause, draining *serverReliableDraft) (sipforge.TransportSendResult, bool, error) {
	var zero sipforge.TransportSendResult
	if r.role != sipforge.TransactionServer {
		return zero, false, sipforge.ErrDialogState
	}
	message := out.Message()
	if ctx == nil || message == nil || message.IsRequest() {
		return zero, false, sipforge.ErrInvalidTransaction
	}
	done := ctx.Done()
	if err := context.Cause(ctx); err != nil {
		return zero, false, err
	}
	code := message.StatusCode()
	var description *sdp.SessionDescription
	if code < 300 {
		var err error
		description, err = InspectDescription(message)
		if err != nil {
			return zero, false, err
		}
	}
	recording, err := captureRecordingResponse(r.options.RecordingRole, message)
	if err != nil {
		return zero, false, err
	}
	attempt := &serverSubmission{
		code: code, reason: string(message.ReasonPhrase()), description: description, refusal: refusal,
		recordingRole: r.options.RecordingRole, recording: recording,
	}
	r.mu.Lock()
	if !r.initialServerResponseAllowedLocked() || r.server.tx == nil {
		r.mu.Unlock()
		return zero, false, sipforge.ErrDialogState
	}
	inv := r.server.reliable
	rejected := r.server.timerRejected
	timer := r.timerFieldsForServerResponseLocked(r.server.timerResponse, rejected, code)
	if rejected != 0 && code != rejected {
		r.mu.Unlock()
		return zero, false, serverTimerRejectionError(rejected)
	}
	if err := r.writeServerTimerResponse(message, timer, rejected); err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	attempt.timer = timer
	trickle := r.server.trickle
	wire, err := r.prepareTrickleInviteResponse(message, trickle)
	if err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	attempt.trickle = wire
	if r.server.preview == nil {
		carried, err := r.carryTrickledDescriptionLocked(r.dialog.Info().Key, description, r.pendingRemoteOffer == nil)
		if err == nil && carried != description {
			err = setReinviteBody(out, carried)
		}
		if err != nil {
			r.mu.Unlock()
			return zero, false, err
		}
		description, attempt.description = carried, carried
	}
	if err := validateReliableServerDescription(inv, code, description, r.pendingRemoteOffer, r.server.preview); err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	if err := checkRecordingResponseDescription(r.options.RecordingRole, code, r.pendingRemoteOffer, r.server.preview, description); err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	if err := r.advertiseServerInviteUpdate(message, inv, code, description); err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	if queued, err := r.queueReliableServerLocked(inv, ctx, done, out, attempt, nil, draining); queued || err != nil {
		r.mu.Unlock()
		return zero, queued, err
	}
	if r.server.submission != nil {
		r.mu.Unlock()
		return zero, false, sipforge.ErrDialogState
	}
	progress, err := r.stageReliableServerLocked(inv, out, attempt, r.pendingRemoteOffer)
	if err != nil {
		r.mu.Unlock()
		return zero, false, err
	}
	tx := r.server.tx.Retain()
	timerRequest, timerDialog := r.server.timerRequest, r.dialog.Info().Key
	repeatForInfo := r.canRepeatInfoProvisionalLocked(timerDialog, attempt)
	r.server.submission = attempt
	r.mu.Unlock()
	defer tx.Release()

	var result sipforge.TransportSendResult
	var pending bool
	if progress != nil {
		result, pending, err = r.nativeReliableServerResponse(ctx, tx, out, inv, progress)
	} else if repeatForInfo {
		result, pending, err = r.sendInfoProvisional(ctx, tx, out, timerDialog, attempt)
	} else if code >= 200 && code < 300 {
		capture := func(replay *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
			r.captureServerReplay(attempt, replay, admitted, timers)
		}
		if written := r.confirmServerInviteWrite(timerDialog, tx.Info().Key, timerRequest, attempt, true, trickle); written != nil {
			result, pending, err = tx.SendInviteResponseWithReplayAndWriteConfirmation(ctx, out, capture, written)
		} else {
			result, pending, err = tx.SendInviteResponseWithReplay(ctx, out, capture)
		}
	} else {
		result, pending, err = tx.SendInviteResponse(ctx, out)
	}
	if err != nil {
		r.mu.Lock()
		if r.server.submission == attempt {
			r.server.submission = nil
		}
		r.mu.Unlock()
		r.reliableServerResponseFailed(inv, attempt)
	}
	return result, pending, err
}

func (r *sessionRecord) confirmServerInviteWrite(key sipforge.DialogKey, txKey sipforge.TransactionKey, timerRequest timerFields, attempt *serverSubmission, initial bool, trickle trickleServerExchange) func(time.Time) {
	confirmTrickle := r.confirmServerTrickleWrite(key, trickle)
	if initial && r.options.TrickleICE != TrickleICEDisabled {
		confirmNegotiation := confirmTrickle
		confirmTrickle = func(at time.Time) {
			r.mu.Lock()
			r.stopInfoPreviewLocked(key)
			r.mu.Unlock()
			if confirmNegotiation != nil {
				confirmNegotiation(at)
			}
		}
	}
	if r.options.SessionTimer.Policy == SessionTimerDisabled {
		return confirmTrickle
	}
	confirmTimer := r.confirmServerTimerWrite(key, txKey, timerRequest, attempt.timer, attempt.code, initial)
	if confirmTrickle == nil {
		return confirmTimer
	}
	return func(at time.Time) {
		confirmTrickle(at)
		confirmTimer(at)
	}
}

func (r *sessionRecord) initialServerResponseAllowedLocked() bool {
	return r.state == Null || r.state == Incoming || r.state == Early
}

func (r *sessionRecord) advertiseServerInviteUpdate(message *sip.Message, inv *serverReliableInvite, code int, description *sdp.SessionDescription) error {
	if code >= 200 && code < 300 || code > 100 && code < 200 && inv != nil && description != nil {
		return r.advertiseUpdate(message)
	}
	return nil
}

func validateServerDescription(code int, description, remoteOffer, preview *sdp.SessionDescription) error {
	switch {
	case code == 100 && description != nil:
		return fmt.Errorf("%w: Trying cannot carry a session description", ErrInvalidDescription)
	case code > 100 && code < 200 && remoteOffer == nil && description != nil:
		return fmt.Errorf("%w: ordinary provisional response cannot initiate an offer", ErrInvalidDescription)
	case code >= 200 && code < 300 && description == nil:
		return fmt.Errorf("%w: success requires a session description", ErrInvalidDescription)
	case code > 100 && code < 300 && description != nil && preview != nil:
		first, _ := preview.Marshal()
		proposed, _ := description.Marshal()
		if !bytes.Equal(first, proposed) {
			return fmt.Errorf("%w: response changes the previewed answer", ErrInvalidDescription)
		}
	}
	if code < 300 && remoteOffer != nil && description != nil {
		return validateAnswerShape(remoteOffer, description)
	}
	return nil
}

func (r *sessionRecord) onServerTransaction(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	if !r.retain() {
		return
	}
	defer r.release(false)
	switch event.Kind {
	case sipforge.TransactionReceive:
		switch event.Receive.Message().Method().Kind() {
		case sip.MethodInvite:
			if event.Previous == sipforge.TransactionNull {
				r.notifyInitialServerOffer()
			}
		case sip.MethodAck:
			if event.State == sipforge.TransactionAccepted {
				r.confirmServerSuccess(event.Receive)
			}
		}
	case sipforge.TransactionTransmit:
		r.serverResponseTransmitted(event.StatusCode)
	case sipforge.TransactionTransportFailure:
		r.mu.Lock()
		attempt, inv := r.server.submission, r.server.reliable
		if attempt != nil && (event.AttemptedStatusCode == 0 || attempt.code == event.AttemptedStatusCode) {
			r.server.submission = nil
		} else {
			attempt = nil
		}
		r.server.cancelResponse = false
		failedSuccess := r.state == Connecting && !r.server.timingOut && !r.server.acking
		if failedSuccess {
			r.setStateLocked(Disconnected, Cause{Err: event.Err}, nil)
		}
		r.mu.Unlock()
		r.reliableServerResponseFailed(inv, attempt)
		if event.AttemptedStatusCode > 0 {
			r.retireReliableServerTimeout(inv, event.AttemptedStatusCode)
		}
		if event.AttemptedStatusCode == 480 {
			r.failUpdateServerRefusal(event.Err)
		}
		if failedSuccess {
			r.finishServerDisconnect()
		}
	case sipforge.TransactionEndpointShutdown:
		r.disconnectServer(Cause{Err: sipforge.ErrEndpointClosed})
	case sipforge.TransactionLocalTermination, sipforge.TransactionTimerTermination:
		r.mu.Lock()
		pending := r.initialServerResponseAllowedLocked()
		if pending {
			r.setStateLocked(Disconnected, Cause{Code: event.StatusCode, Err: event.Err}, nil)
		}
		r.mu.Unlock()
		if pending {
			r.finishServerDisconnect()
		}
	case sipforge.TransactionProtocolTimer:
		r.mu.Lock()
		failed := event.Err != nil && r.state == Connecting && !r.server.timingOut && !r.server.acking
		if failed {
			r.setStateLocked(Disconnected, Cause{Err: event.Err}, nil)
		}
		r.mu.Unlock()
		if failed {
			r.finishServerDisconnect()
		}
	}
	r.reportTransaction(tx, event)
}

func (r *sessionRecord) notifyInitialServerOffer() {
	r.mu.Lock()
	if !r.server.offerNotified && r.pendingRemoteOffer != nil && r.state == Null {
		r.server.offerNotified = true
		r.notifyOfferLocked(r.pendingRemoteOffer, r.cseq)
	}
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) serverResponseTransmitted(code int) {
	r.mu.Lock()
	if !r.initialServerResponseAllowedLocked() {
		r.mu.Unlock()
		return
	}
	attempt := r.server.submission
	inv := r.server.reliable
	automaticCancel := code == 487 && r.server.cancelResponse
	r.server.cancelResponse = false
	matched := !automaticCancel && attempt != nil && code == attempt.code
	if matched {
		r.server.submission = nil
	} else {
		attempt = &serverSubmission{code: code, reason: sip.DefaultReasonPhrase(code)}
	}
	var replay *serverSuccessReplay
	var failedFinal bool
	switch {
	case code < 200:
		if r.state == Null {
			r.setStateLocked(Incoming, Cause{}, nil)
		}
		if code > 100 {
			r.setStateLocked(Early, Cause{}, nil)
			if matched && code >= 180 && code < 190 {
				key := r.dialog.Info().Key
				r.noteTrickleServerProgressLocked(key, r.server.trickle, attempt.trickle)
				if progress := r.infoProgress[key]; progress != nil {
					if attempt.rseq != 0 {
						progress.reliable = true
						r.stopInfoPreviewLocked(key)
					}
					if attempt.description != nil {
						progress.local = attempt.description
					}
					progress.remote = r.pendingRemoteOffer
					r.seedTrickleDescriptionsLocked(key, progress.local, progress.remote)
					r.kickTrickleQueueLocked()
				}
			}
			if attempt.description != nil && r.server.preview == nil {
				r.server.preview = attempt.description
			}
		}
	case code < 300:
		if err := r.activateDialogEndLocked(r.server.transport, nil); err != nil {
			r.setStateLocked(Disconnected, Cause{Err: err}, nil)
			r.mu.Unlock()
			r.finishServerDisconnect()
			return
		}
		r.server.template = nil
		r.setStateLocked(Connecting, Cause{}, nil)
		replay = r.server.replay
		if inv != nil && inv.media {
			r.pendingRemoteOffer, r.pendingAnswer = nil, nil
		} else if r.pendingRemoteOffer != nil {
			r.setActiveDescriptionsLocked(attempt.description, r.pendingRemoteOffer)
			r.pendingRemoteOffer, r.pendingAnswer = nil, nil
			r.notifyExchangeLocked(ExchangeResult{Local: r.localActive, Remote: r.remoteActive})
		} else {
			r.server.localOffer = attempt.description
		}
		r.server.preview = nil
	default:
		r.pendingRemoteOffer, r.pendingAnswer = nil, nil
		r.commitServerEndLocked(attempt)
		if loss := r.takeUpdateServerLossLocked(code); loss != nil {
			r.end.localCause = loss.cause
			r.setStateLocked(Disconnected, loss.cause, loss.response)
		} else {
			r.setStateLocked(Disconnected, Cause{Code: code, Reason: attempt.reason}, nil)
		}
		failedFinal = true
	}
	r.mu.Unlock()
	if code >= 200 {
		r.finalizeReliableServerInvite(inv)
	} else {
		r.drainReliableServer(inv)
	}
	if replay != nil {
		r.scheduleServerReplay(replay)
	}
	if failedFinal {
		r.finishServerDisconnect()
	} else {
		r.flushNotifications()
		if code >= 200 {
			r.applyPendingPeerBYE()
		}
	}
}

func (r *sessionRecord) confirmServerSuccess(in *sipforge.ReceiveContext) {
	r.mu.Lock()
	if r.state == Connecting && r.end.pendingPeer != nil {
		r.mu.Unlock()
		r.applyPendingPeerBYE()
		r.mu.Lock()
	}
	if !r.waitingForServerACKLocked() || r.server.timingOut || r.server.acking ||
		r.server.replay != nil && !in.ReceivedAt().Before(r.server.replay.deadline) {
		r.mu.Unlock()
		return
	}
	r.server.acking = true
	local, replay := r.server.localOffer, r.server.replay
	peerEnded := r.server.peerEnded
	r.server.replay = nil
	r.mu.Unlock()
	replay.release()
	if peerEnded {
		r.finishServerReplay()
		return
	}

	var answer *sdp.SessionDescription
	var err error
	recording := r.options.RecordingRole
	if local != nil {
		answer, err = InspectDescription(in.Message())
		if err == nil && answer == nil {
			err = fmt.Errorf("%w: ACK is missing its session answer", ErrInvalidDescription)
		}
		if err == nil {
			err = validateInitialAnswer(local, answer, recording.Peer())
		}
	}
	if recording.Valid() {
		err = errors.Join(err, siprec.CheckContact(in.Message(), recording.Peer(), false))
	}

	r.mu.Lock()
	if r.state != Connecting || r.server.timingOut {
		r.mu.Unlock()
		r.finishServerReplay()
		return
	}
	var cause Cause
	var loss *reinviteDialogLoss
	queued := r.takeQueuedBYELocked()
	if recording.Valid() && err != nil {
		cause = Cause{Code: 488, Reason: sip.DefaultReasonPhrase(488), Err: err}
		r.end.automatic, r.end.localCause, r.end.status = true, cause, cause.Code
		loss = &reinviteDialogLoss{cause: cause}
		if queued != nil {
			queued.loss, loss = loss, nil
		}
	}
	r.setStateLocked(Confirmed, cause, nil)
	if local != nil || cause.Err != nil {
		if err == nil {
			r.setActiveDescriptionsLocked(local, answer)
		}
		r.notifyExchangeLocked(ExchangeResult{Local: local, Remote: answer, Err: err})
	}
	if queued != nil {
		r.emitLocked(func(*Session) {
			_ = r.launchQueuedBYE(queued, false)
		})
	}
	r.mu.Unlock()
	r.releaseServerResources()
	r.flushNotifications()
	r.releaseProtocol()
	if loss != nil {
		r.sendReinviteLossBYE(*loss)
	}
}

func (r *sessionRecord) waitingForServerACKLocked() bool {
	return r.state == Connecting || r.state == Disconnected && r.server.peerEnded && r.server.replay != nil
}

func (r *sessionRecord) finishServerReplay() {
	r.releaseServerResources()
	r.releaseProtocol()
}

func (r *sessionRecord) disconnectServer(cause Cause) {
	r.mu.Lock()
	if r.state == Disconnected {
		r.mu.Unlock()
		return
	}
	r.setStateLocked(Disconnected, cause, nil)
	r.mu.Unlock()
	r.finishServerDisconnect()
}

func (r *sessionRecord) finishServerDisconnect() {
	r.releaseServerResources()
	r.flushNotifications()
	r.releaseProtocol()
	r.releaseEstablishedEnd()
}

func (r *sessionRecord) releaseServerResources() {
	r.mu.Lock()
	tx, transport, replay, usage := r.server.tx, r.server.transport, r.server.replay, r.server.usage
	inv := r.server.reliable
	r.server = serverSessionState{}
	r.pendingRemoteOffer, r.pendingAnswer = nil, nil
	r.mu.Unlock()
	tx.Release()
	transport.Release()
	replay.release()
	usage.Release()
	r.finalizeReliableServerInvite(inv)
}
