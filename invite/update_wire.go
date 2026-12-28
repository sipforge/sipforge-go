package invite

import (
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (s *Service) guardUpdateRequest(out *sipforge.SendContext) error {
	key, _, _ := invitationWireIdentity(out.Message(), false)
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	u := r.clientUpdateSubmittingLocked(key)
	if u == nil {
		r.mu.Unlock()
		return nil
	}
	active := r.timerRefreshActiveLocked(u.refresh)
	expected, timer, recording := u.offer, u.timer, u.recording
	r.mu.Unlock()
	if !active {
		return sipforge.ErrDialogState
	}
	message, err := checkInvitationWireDescription(out.EncodedBytes(), expected)
	if err == nil {
		err = checkRecordingUpdateRequestWire(r.options.RecordingRole, message, recording)
	}
	if err == nil && s.timerEnabled.Load() {
		err = checkTimerWireFields(message, timer)
	}
	return err
}

func (s *Service) guardUpdateResponse(out *sipforge.SendContext, key sipforge.DialogKey, cseq uint32) error {
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	_, row, _ := out.Message().FindHeaderByType(sip.HeaderVia, 0)
	via, valid := row.Via()
	if !valid {
		return nil
	}
	branch, _ := via.Branch()
	r.mu.Lock()
	attempt := r.serverUpdateSubmissionLocked(key, cseq, string(branch))
	r.mu.Unlock()
	if attempt == nil {
		return nil
	}
	var message *sip.Message
	var err error
	if attempt.code < 300 {
		message, err = checkInvitationWireDescription(out.EncodedBytes(), attempt.description)
	} else {
		message, err = sip.Parse(out.EncodedBytes())
	}
	if err != nil {
		return err
	}
	if err := checkUpdateResponseStatus(message, attempt.code); err != nil {
		return err
	}
	if err := checkRecordingUpdateResponseWire(r.options.RecordingRole, message); err != nil {
		return err
	}
	if attempt.timerUnsupported && !hasTimerHeaderOption(message, sip.HeaderUnsupported) {
		return fmt.Errorf("%w: encoded UPDATE omitted Unsupported timer", ErrInvalidSessionTimer)
	}
	if s.timerEnabled.Load() {
		return checkTimerWireFields(message, attempt.timer)
	}
	return nil
}

func checkUpdateResponseStatus(message *sip.Message, code int) error {
	if message.StatusCode() != code {
		return fmt.Errorf("%w: encoded UPDATE response changed status", sipforge.ErrInvalidTransaction)
	}
	return nil
}
