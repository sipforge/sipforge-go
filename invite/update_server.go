package invite

import (
	"context"
	"fmt"
	"math/rand/v2"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// One exact ordinary server transaction and its application response. The
// update state is protected by the session mutex.
type serverUpdate struct {
	key            sipforge.DialogKey
	cseq           uint32
	branch         string
	tx             *sipforge.Transaction
	borrow         *sipforge.Transaction
	request        *sipforge.ReceiveContext
	offer, answer  *sdp.SessionDescription
	submission     *serverUpdateSubmission
	deadline       context.CancelFunc
	stopDeadline   func() bool
	refusal        int
	retryAfter     bool
	ready          bool
	automatic      bool
	forceCode      int
	retried        bool
	retry          func()
	forceRetried   bool
	forceRetry     func()
	timerRequest   timerFields
	timerResponse  timerFields
	timerRejection timerFields
	timerRejected  bool
	refusalFields  []verificationField
	recordingMedia recordingUpdateMedia
	recording      *recordingUpdate
	metadataOnly   bool
}

type serverUpdateSubmission struct {
	code             int
	description      *sdp.SessionDescription
	cancel           context.CancelFunc
	automatic        bool
	timer            timerFields
	timerUnsupported bool
}

func (r *sessionRecord) claimUpdate(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	tx := in.Transaction()
	if tx == nil {
		return false
	}
	if !r.retain() {
		retireUpdate(tx)
		return true
	}

	key := dialog.Info().Key
	r.mu.Lock()
	if r.dialog.Info().Key != key {
		r.mu.Unlock()
		r.release(false)
		return false
	}
	overlap := r.hasPendingServerUpdateLocked(key)
	r.mu.Unlock()

	var media recordingUpdateMedia
	timerRequest, timerErr := requestTimerFieldsForServer(r.options.SessionTimer.Policy, in.Message())
	contactOK := true
	if !overlap {
		contactOK = hasUpdateContact(in.Message())
		if contactOK {
			media = r.inspectRecordingUpdate(in.Message())
		}
	}
	identity := tx.Info()
	offer := media.offer
	update := &serverUpdate{key: key, cseq: identity.CSeq, branch: identity.Branch, tx: tx.Retain(), borrow: tx, offer: offer}
	update.timerRequest = timerRequest
	r.mu.Lock()
	if timerErr == nil && r.acceptIncomingUpdateLocked(dialog) {
		r.learnTimerMinimumLocked(key, timerRequest.minimum)
	}
	switch {
	case overlap || r.hasPendingServerUpdateLocked(key):
		update.refusal, update.retryAfter = 500, true
	case !r.acceptIncomingUpdateLocked(dialog):
		update.refusal = 481
	case !contactOK:
		update.refusal = 400
	case media.refusal != 0:
		update.refusal, update.refusalFields = media.refusal, media.fields
	case offer != nil:
		update.refusal, update.retryAfter = r.classifyUpdateOfferLocked(dialog, key)
	}
	if update.refusal == 0 {
		if timerErr != nil {
			update.refusal, update.timerRejected = 400, true
		} else {
			timer, rejected := r.serverTimerFieldsLocked(timerRequest, false)
			if rejected != 0 {
				update.refusal, update.timerRejected = rejected, true
				update.timerRejection = serverTimerFailureFields(rejected, timer)
			} else {
				update.timerResponse = timer
			}
		}
	}
	if update.refusal == 0 && offer != nil && validateUpdateOfferVersion(r.remoteActive, offer) != nil {
		update.refusal = 488
	}
	if update.refusal == 0 {
		r.update.incoming = update
		update.recordingMedia = media
		update.metadataOnly = media.present && offer == nil
		if update.offer != nil {
			r.cancelUpdateRetryLocked()
			r.cancelReinviteRetryLocked()
		}
	}
	if r.update.serverTransactions == nil {
		r.update.serverTransactions = make(map[*sipforge.Transaction]*serverUpdate)
	}
	r.update.serverTransactions[tx] = update
	r.startServerUpdateDeadlineLocked(update)
	r.mu.Unlock()

	if update.refusal == 0 {
		request, err := in.Clone()
		r.mu.Lock()
		if r.update.serverTransactions[tx] == update {
			update.request = request
			if err != nil {
				update.refusal = 503
			}
			request = nil
		}
		r.mu.Unlock()
		request.Release()
	}
	return true
}

func (r *sessionRecord) hasPendingServerUpdateLocked(key sipforge.DialogKey) bool {
	for _, update := range r.update.serverTransactions {
		if update.key == key && update.deadline != nil {
			return true
		}
	}
	return false
}

func hasUpdateContact(message sipforge.MessageView) bool {
	found := false
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() != sip.HeaderContact {
			continue
		}
		address, ok := row.Address()
		if found || !ok || address.Wildcard() || address.URI().Underlying().Kind() != sip.URISIP {
			return false
		}
		found = true
	}
	return found
}

func (r *sessionRecord) acceptIncomingUpdateLocked(dialog *sipforge.Dialog) bool {
	info := dialog.Info()
	return info.Key == r.dialog.Info().Key &&
		(info.State == sipforge.DialogEarly || info.State == sipforge.DialogConfirmed) &&
		r.state != Disconnected && !r.end.participationEnded && !r.end.automatic && r.end.pendingPeer == nil &&
		(info.State != sipforge.DialogEarly || (!r.updateLostEarlyLocked(info.Key, r.cseq) &&
			(r.role != sipforge.TransactionClient || r.client.attempt != nil)))
}

func (r *sessionRecord) classifyUpdateOfferLocked(dialog *sipforge.Dialog, key sipforge.DialogKey) (int, bool) {
	switch r.outstandingOfferLocked() {
	case updateOfferLocal:
		return 491, false
	case updateOfferRemote:
		return 500, true
	}
	if dialog.Info().State == sipforge.DialogEarly {
		proof, recorded := r.update.earlyPRACK[key]
		if !recorded || proof != r.cseq {
			return 491, false
		}
	}
	return 0, false
}

func (r *sessionRecord) receiveUpdate(dialog *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	r.mu.Lock()
	update := r.update.serverTransactions[tx]
	held := update != nil && r.retain()
	r.mu.Unlock()
	if !held {
		if event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull ||
			event.Kind == sipforge.TransactionTransportFailure {
			retireUpdate(tx)
		}
		return
	}
	defer r.release(false)

	switch {
	case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
		r.beginServerUpdate(dialog, update, event.Receive)
	case event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200:
		if err := r.settleServerUpdate(update, event.StatusCode, event.TransmittedAt, true); err != nil {
			event.Err = err
		}
	case event.Kind == sipforge.TransactionTransportFailure:
		r.failServerUpdateResponse(update, event)
	case event.State == sipforge.TransactionTerminated:
		// Only a transmitted success can produce a timer negotiation error.
		_ = r.settleServerUpdate(update, 0, event.TransmittedAt, false)
	case event.State == sipforge.TransactionDestroyed:
		r.retireServerUpdate(update)
	}
	r.reportTransaction(tx, event)
}

func (r *sessionRecord) beginServerUpdate(dialog *sipforge.Dialog, update *serverUpdate, in *sipforge.ReceiveContext) {
	var reply *sipforge.SendContext
	defer func() {
		if reply.Message() != nil {
			reply.Release()
		}
	}()
	r.mu.Lock()
	if r.update.serverTransactions[update.borrow] != update || update.tx == nil {
		r.mu.Unlock()
		return
	}
	media := update.recordingMedia
	update.recordingMedia = recordingUpdateMedia{}
	verifyRecording := media.present || media.offer != nil && r.options.RecordingRole.Valid()
	if update.refusal == 0 && update.forceCode == 0 && verifyRecording && r.acceptIncomingUpdateLocked(dialog) {
		r.mu.Unlock()
		accepted, prepared, status := r.verifyRecordingUpdate(in, media)
		reply = prepared
		r.mu.Lock()
		if r.update.serverTransactions[update.borrow] != update || update.tx == nil {
			r.mu.Unlock()
			return
		}
		if update.forceCode == 0 && r.acceptIncomingUpdateLocked(dialog) {
			update.recording, update.refusal = accepted, status
		}
	}
	update.ready = true
	refusal, retryAfter := update.refusal, update.retryAfter
	if refusal == 0 && update.forceCode != 0 {
		r.mu.Unlock()
		r.sendForcedServerUpdate(update)
		return
	}
	if refusal == 0 && !r.acceptIncomingUpdateLocked(dialog) {
		refusal = 481
	}
	if refusal != 0 {
		update.refusal = refusal
		r.mu.Unlock()
		if reply != nil && reply.Message().StatusCode() == refusal {
			if err := r.submitServerUpdate(context.Background(), update, reply, true); err == nil {
				return
			}
			r.mu.Lock()
			update.refusal = 500
			r.mu.Unlock()
			refusal = 500
		}
		r.sendServerUpdateRefusal(update, in, refusal, retryAfter)
		return
	}
	if update.offer != nil {
		r.notifyOfferLocked(update.offer, update.cseq)
	}
	var request sipforge.MessageView
	if r.options.OnUpdate != nil {
		request = snapshotSessionResponse(in)
	}
	r.emitLocked(func(session *Session) { r.controlServerUpdate(session, update, request) })
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) controlServerUpdate(session *Session, update *serverUpdate, request sipforge.MessageView) {
	r.mu.Lock()
	active := r.canRespondToUpdateLocked(update)
	r.mu.Unlock()
	if !active {
		return
	}
	event := UpdateEvent{CSeq: update.cseq, Dialog: update.key, Request: request}
	if update.offer != nil {
		event.Offer, _ = cloneDescription(update.offer)
	}
	mode := UpdateAutomatic
	if control := r.options.OnUpdate; control != nil {
		mode = control(session, event)
	}
	r.mu.Lock()
	if r.update.incoming == update {
		update.automatic = mode == UpdateAutomatic
	}
	r.mu.Unlock()
	r.maybeAnswerServerUpdate(update)
}

func (r *sessionRecord) sendServerUpdateRefusal(update *serverUpdate, in *sipforge.ReceiveContext, code int, retryAfter bool) {
	out, err := r.service.endpoint.NewResponse(in, code, "")
	for _, field := range update.refusalFields {
		if err != nil {
			break
		}
		var row sip.Header
		row, _, err = sip.ParseHeaderValue([]byte(field.name), []byte(field.value))
		if err == nil {
			err = out.Message().AppendHeader(row)
		}
	}
	if err == nil && retryAfter {
		row, _ := sip.NewGenericUintHeader([]byte("Retry-After"), uint64(rand.IntN(11)))
		err = out.Message().AppendHeader(row)
	}
	if err == nil && code == 488 {
		err = addUpdateWarning(out.Message())
	}
	if err == nil {
		err = r.submitServerUpdate(context.Background(), update, out, true)
	}
	if err != nil {
		out.Release()
		r.retirePendingServerUpdate(update)
	}
}

func addUpdateWarning(message *sip.Message) error {
	if _, _, ok := message.FindHeaderByName([]byte("Warning"), nil, 0); ok {
		return nil
	}
	row, _, err := sip.ParseHeaderValue([]byte("Warning"), []byte(`305 sipforge "Incompatible media format"`))
	if err != nil {
		return err
	}
	return message.AppendHeader(row)
}

func retireUpdate(tx *sipforge.Transaction) {
	if state := tx.Info().State; state == sipforge.TransactionNull || state == sipforge.TransactionTrying || state == sipforge.TransactionProceeding {
		retirePeerBYE(tx)
	}
}

func validateUpdateAnswer(code int, offer, answer *sdp.SessionDescription, role RecordingRole) error {
	switch {
	case code < 200 || code >= 700:
		return sipforge.ErrInvalidTransaction
	case code >= 300 || offer == nil:
		if answer != nil {
			return fmt.Errorf("%w: UPDATE response has no pending answer", ErrInvalidDescription)
		}
	case answer == nil:
		return fmt.Errorf("%w: UPDATE success requires an answer", ErrInvalidDescription)
	default:
		return validateInitialAnswer(offer, answer, role)
	}
	return nil
}
