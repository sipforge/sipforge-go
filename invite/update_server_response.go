package invite

import (
	"context"
	"errors"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// PrepareUpdateResponse builds an owned final response to the pending inbound
// UPDATE. A nil description in a success uses the staged compatible answer.
// A bodyless UPDATE has a bodyless success. The success Contact is editable.
func (s *Session) PrepareUpdateResponse(code int, reason string, description *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	update := r.update.incoming
	r.mu.Unlock()
	return r.prepareServerUpdate(update, code, reason, description, false)
}

func (r *sessionRecord) prepareServerUpdate(update *serverUpdate, code int, reason string, description *sdp.SessionDescription, forced bool) (*sipforge.SendContext, error) {
	r.mu.Lock()
	if update == nil || update.request == nil || update.tx == nil || !r.canRespondToUpdateLocked(update) && !forced {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	offer := update.offer
	if description == nil && code >= 200 && code < 300 {
		description = update.answer
	}
	timer, rejected := r.updateTimerResponseLocked(update, code, forced)
	out, err := r.service.endpoint.NewResponse(update.request, code, reason)
	var contact sip.Header
	if code >= 200 && code < 300 {
		dialog := update.tx.Dialog()
		contact = dialog.Info().Contact
		dialog.Release()
	}
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}

	if err := validateUpdateAnswer(code, offer, description, r.options.RecordingRole); err != nil {
		out.Release()
		return nil, err
	}
	if code >= 200 && code < 300 {
		err = out.Message().AppendHeader(contact)
	}
	if err == nil {
		err = r.writeServerTimerResponse(out.Message(), timer, rejected)
	}
	if err == nil && code == 488 {
		err = addUpdateWarning(out.Message())
	}
	if err == nil && description != nil {
		var body *sip.Body
		body, err = NewDescriptionBody(description)
		if err == nil {
			err = out.Message().SetBody(body)
		}
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

// SendUpdateResponse submits a prepared final through the matching ordinary
// server transaction. An accepted send consumes out. A submission error
// before acceptance leaves out owned by the caller.
func (s *Session) SendUpdateResponse(ctx context.Context, out *sipforge.SendContext) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	r.mu.Lock()
	update := r.update.incoming
	r.mu.Unlock()
	return r.submitServerUpdate(ctx, update, out, false)
}

func (r *sessionRecord) submitServerUpdate(ctx context.Context, update *serverUpdate, out *sipforge.SendContext, automatic bool) error {
	message := out.Message()
	if ctx == nil || message == nil || message.IsRequest() || update == nil {
		return sipforge.ErrInvalidTransaction
	}
	_, row, found := message.FindHeaderByType(sip.HeaderCSeq, 0)
	_, method, valid := row.CSeq()
	if !found || !valid || !isUpdate(method) {
		return sipforge.ErrInvalidTransaction
	}
	key, sequence, _ := invitationWireIdentity(message, true)
	if key != update.key || sequence != update.cseq {
		return sipforge.ErrInvalidTransaction
	}
	code := message.StatusCode()
	metadataSuccess := update.metadataOnly && code >= 200 && code < 300
	if metadataSuccess {
		if err := validateMetadataOnlyUpdateSuccess(message); err != nil {
			return err
		}
		if err := checkRecordingUpdateResponseWire(r.options.RecordingRole, message); err != nil {
			return err
		}
	}
	var description *sdp.SessionDescription
	if code >= 200 && code < 300 {
		var err error
		description, err = InspectDescription(message)
		if err != nil {
			return err
		}
	}
	if err := validateUpdateAnswer(code, update.offer, description, r.options.RecordingRole); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	attempt := &serverUpdateSubmission{code: code, description: description, cancel: cancel, automatic: automatic}
	r.mu.Lock()
	known := r.update.serverTransactions[update.borrow] == update && update.tx != nil && update.ready && update.submission == nil
	forced := automatic && (update.refusal != 0 || update.forceCode == code)
	if !known || (!forced && !r.canRespondToUpdateLocked(update)) {
		r.mu.Unlock()
		cancel()
		return sipforge.ErrDialogState
	}
	carried, err := r.carryTrickledDescriptionLocked(key, description, false)
	if err == nil && carried != description {
		err = setReinviteBody(out, carried)
	}
	if err != nil {
		r.mu.Unlock()
		cancel()
		return err
	}
	attempt.description = carried
	timer, rejected := r.updateTimerResponseLocked(update, code, forced)
	if err := r.writeServerTimerResponse(message, timer, rejected); err != nil {
		r.mu.Unlock()
		cancel()
		return err
	}
	attempt.timer = timer
	attempt.timerUnsupported = rejected == 420
	if metadataSuccess {
		err := ctx.Err()
		if err == nil {
			err = update.tx.ValidateResponseDraft(out)
		}
		if err != nil {
			r.mu.Unlock()
			cancel()
			return err
		}
	}
	var notify *recordingUpdate
	var request *sipforge.ReceiveContext
	if metadataSuccess && update.recording != nil {
		request, err = update.request.Clone()
		if err != nil {
			r.mu.Unlock()
			cancel()
			return err
		}
		notify, update.recording = update.recording, nil
	}
	tx := update.tx.Retain()
	update.submission = attempt
	r.mu.Unlock()
	defer tx.Release()

	if notify != nil {
		r.notifyRecordingUpdate(notify, request)
		request.Release()
		r.mu.Lock()
		active := update.submission == attempt && r.canRespondToUpdateLocked(update)
		if !active && update.submission == attempt {
			update.submission = nil
		}
		r.mu.Unlock()
		if !active {
			cancel()
			r.sendForcedServerUpdate(update)
			return sipforge.ErrDialogState
		}
	}
	responseOptions := sipforge.ServerResponseOptions{}
	if metadataSuccess {
		responseOptions.ValidateResponse = validateMetadataOnlyUpdateSuccess
	}
	_, _, err = tx.SendResponseWithOptions(ctx, out, responseOptions)
	if err != nil {
		r.mu.Lock()
		if update.submission == attempt {
			update.submission = nil
		}
		r.mu.Unlock()
		cancel()
		if !forced {
			r.sendForcedServerUpdate(update)
		}
	}
	return err
}

func validateMetadataOnlyUpdateSuccess(message sipforge.MessageView) error {
	body, ok := message.(interface{ Body() *sip.Body })
	if message.StatusCode() != 200 || !ok || body.Body() != nil {
		return sipforge.ErrInvalidTransaction
	}
	return nil
}

func (r *sessionRecord) updateTimerResponseLocked(update *serverUpdate, code int, forced bool) (timerFields, int) {
	if forced {
		if update.timerRejected && code == update.refusal {
			return update.timerRejection, code
		}
		return timerFields{}, 0
	}
	return r.timerFieldsForServerResponseLocked(update.timerResponse, 0, code), 0
}

func (r *sessionRecord) canRespondToUpdateLocked(update *serverUpdate) bool {
	return update != nil && r.update.incoming == update && update.key == r.dialog.Info().Key && update.ready && update.forceCode == 0 &&
		r.acceptIncomingUpdateLocked(r.dialog)
}

func (r *sessionRecord) serverUpdateSubmissionLocked(key sipforge.DialogKey, cseq uint32, branch string) *serverUpdateSubmission {
	for _, update := range r.update.serverTransactions {
		if update.key == key && update.cseq == cseq && update.branch == branch && update.submission != nil {
			return update.submission
		}
	}
	return nil
}

func (r *sessionRecord) setUpdateAnswer(staged *sdp.SessionDescription) (bool, error) {
	r.mu.Lock()
	update := r.update.incoming
	if update == nil || update.offer == nil {
		r.mu.Unlock()
		return false, nil
	}
	if !r.canRespondToUpdateLocked(update) || update.submission != nil {
		r.mu.Unlock()
		return true, sipforge.ErrDialogState
	}
	if err := validateInitialAnswer(update.offer, staged, r.options.RecordingRole); err != nil {
		r.mu.Unlock()
		return true, err
	}
	update.answer = staged
	r.mu.Unlock()
	r.maybeAnswerServerUpdate(update)
	return true, nil
}

func (r *sessionRecord) maybeAnswerServerUpdate(update *serverUpdate) {
	r.mu.Lock()
	ready := r.canRespondToUpdateLocked(update) && update.automatic && update.submission == nil && update.retry == nil &&
		(update.offer == nil || update.answer != nil)
	r.mu.Unlock()
	if !ready {
		return
	}
	out, err := r.prepareServerUpdate(update, 200, "", nil, false)
	if err == nil {
		err = r.submitServerUpdate(context.Background(), update, out, true)
	}
	if err != nil {
		out.Release()
		r.retryAutomaticServerUpdate(update, err)
	}
}

func (r *sessionRecord) retryAutomaticServerUpdate(update *serverUpdate, err error) {
	retryable := errors.Is(err, sipforge.ErrTransactionState) || errors.Is(err, sipforge.ErrEndpointCapacity)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.canRespondToUpdateLocked(update) || update.submission != nil || update.retried || !retryable {
		return
	}
	update.retried = true
	delay := r.service.endpoint.TransactionTimers().T1
	update.retry, _ = r.dialog.After(delay, func() {
		r.mu.Lock()
		update.retry = nil
		r.mu.Unlock()
		r.maybeAnswerServerUpdate(update)
	})
}
