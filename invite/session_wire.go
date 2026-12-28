package invite

import (
	"fmt"
	"maps"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// These hooks check the exact encoded body after application transmit hooks.
// Transaction and dialog owners enforce the remaining routing and identity
// invariants. Frozen replays bypass the hooks and keep their original body.
func (s *Service) guardInviteRequest(out *sipforge.SendContext) error {
	message := out.Message()
	if isInfoMethod(message.Method()) {
		return s.guardInfoRequestWire(out)
	}
	if reliableMethod(message.Method()) {
		return s.guardPRACKRequest(out)
	}
	if isUpdate(message.Method()) {
		return s.guardUpdateRequest(out)
	}
	method := message.Method().Kind()
	if err := s.checkTrickleAdvertisement(out, method); err != nil {
		return err
	}
	if method != sip.MethodInvite && method != sip.MethodAck {
		return s.guardOtherTimerRequest(out)
	}
	key, cseq, _ := invitationWireIdentity(message, false)
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)

	r.mu.Lock()
	if key.RemoteTag != "" {
		if expected, matched := r.clientReinviteWireLocked(key, cseq, method); matched {
			timer := r.mod.client.timer
			trickle := r.mod.client.trickle.sent
			recording := r.mod.client.recording
			if method == sip.MethodInvite && !r.timerRefreshActiveLocked(r.mod.client.refresh) {
				r.mu.Unlock()
				return sipforge.ErrDialogState
			}
			r.mu.Unlock()
			wire, err := checkInvitationWireDescription(out.EncodedBytes(), expected)
			if err == nil && method == sip.MethodInvite {
				err = s.checkInviteRequestCapabilities(wire, r.options.Reliability, timer, trickle)
				if err == nil {
					err = checkRecordingUpdateRequestWire(r.options.RecordingRole, wire, recording)
				}
			}
			if err == nil && method == sip.MethodAck {
				err = checkRecordingACKWire(r.options.RecordingRole, wire)
			}
			return err
		}
	}
	attempt := r.client.attempt
	if r.role != sipforge.TransactionClient || r.cseq != cseq {
		r.mu.Unlock()
		return nil
	}
	var expected *sdp.SessionDescription
	var originalRedirect *clientRedirect
	var template *sip.Message
	var timer timerFields
	var trickle trickleWire
	switch {
	case method == sip.MethodInvite && attempt != nil && key.RemoteTag == "" &&
		(r.state == Null || attempt.redirectCancel != nil || attempt.timerRetry):
		if attempt.timerRetry && r.timer.stopped {
			r.mu.Unlock()
			return sipforge.ErrDialogState
		}
		expected = attempt.offer
		timer = attempt.timer
		trickle = attempt.trickle.sent
		template = attempt.timerTemplate
		if attempt.redirectCancel == nil {
			originalRedirect = r.client.redirect
			if template == nil && originalRedirect != nil {
				template = originalRedirect.template
			}
		}
	case method == sip.MethodAck && attempt != nil && attempt.ackBusy && attempt.selected == key:
		expected = r.pendingAnswer
	case method == sip.MethodAck && r.client.pendingForkACKs[key] != nil:
		expected = r.client.pendingForkACKs[key].answer
	default:
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	wireMessage, err := checkInvitationWireDescription(out.EncodedBytes(), expected)
	if err == nil && method == sip.MethodInvite {
		err = s.checkInviteRequestCapabilities(wireMessage, r.options.Reliability, timer, trickle)
		if err == nil {
			err = checkRecordingInviteWire(r.options.RecordingRole, wireMessage, attempt.recording)
		}
	}
	if err == nil && method == sip.MethodAck {
		err = checkRecordingACKWire(r.options.RecordingRole, wireMessage)
	}
	if err != nil || template == nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client.attempt != attempt || (originalRedirect != nil && r.client.redirect != originalRedirect) {
		return sipforge.ErrDialogState
	}
	// Retain the logical route and body. A mutable hook may supply the
	// parties and local Contact that actually go out on the original wire.
	for _, field := range [...]sip.HeaderType{sip.HeaderFrom, sip.HeaderTo, sip.HeaderContact} {
		index, _, present := template.FindHeaderByType(field, 0)
		_, row, encoded := wireMessage.FindHeaderByType(field, 0)
		if !present || !encoded {
			return sipforge.ErrInvalidTransaction
		}
		if err := template.ReplaceHeader(index, row); err != nil {
			return err
		}
	}
	if originalRedirect != nil {
		originalRedirect.targets.rejectSIPS = !redirectContactIsSecure(template)
	}
	return nil
}

func (s *Service) checkInviteRequestCapabilities(message *sip.Message, policy ReliabilityPolicy, timer timerFields, trickle trickleWire) error {
	if err := checkInviteReliabilityPolicy(message, policy); err != nil {
		return err
	}
	if s.updateEnabled.Load() && !hasReliableToken(message, sip.HeaderAllow, "UPDATE") {
		return fmt.Errorf("%w: encoded INVITE omitted Allow UPDATE", sipforge.ErrInvalidTransaction)
	}
	if s.timerEnabled.Load() {
		if err := checkTimerWireFields(message, timer); err != nil {
			return err
		}
	}
	return s.checkTrickleWire(message, trickle)
}

func checkTimerWireFields(message *sip.Message, expected timerFields) error {
	actual, err := parseTimerFields(message)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("%w: encoded message changed session timer fields", ErrInvalidSessionTimer)
	}
	return nil
}

func (s *Service) guardInviteResponse(out *sipforge.SendContext) error {
	message := out.Message()
	key, cseq, method := invitationWireIdentity(message, true)
	if err := s.checkTrickleAdvertisement(out, method); err != nil {
		return err
	}
	if method != sip.MethodInvite {
		if method == sip.MethodExtension {
			_, header, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
			_, extension, _ := header.CSeq()
			if isInfoMethod(extension) {
				return s.guardInfoResponseWire(out)
			}
			if reliableMethod(extension) {
				return s.guardPRACKResponse(out, key, cseq)
			}
			if isUpdate(extension) {
				return s.guardUpdateResponse(out, key, cseq)
			}
		}
		return nil
	}
	dialog := out.Dialog()
	managed := dialog != nil
	if key.LocalTag == "" && managed {
		key.LocalTag = dialog.Info().Key.LocalTag
	}
	dialog.Release()
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	if !managed {
		unsupported, matched := r.reinviteUnsupportedWireLocked(key, cseq, invitationViaBranch(message))
		if matched {
			r.mu.Unlock()
			parsed, err := sip.Parse(out.EncodedBytes())
			if err != nil {
				return err
			}
			return checkReinviteUnsupportedWire(parsed, unsupported)
		}
	}
	if s.timerEnabled.Load() && !managed {
		code, timer, matched := r.reinviteTimerRefusalWireLocked(key, cseq, invitationViaBranch(message))
		if matched {
			r.mu.Unlock()
			parsed, err := sip.Parse(out.EncodedBytes())
			if err != nil {
				return err
			}
			if parsed.StatusCode() != code || code == 420 && !hasTimerHeaderOption(parsed, sip.HeaderUnsupported) {
				return fmt.Errorf("%w: encoded re-INVITE changed timer rejection", ErrInvalidSessionTimer)
			}
			return checkTimerWireFields(parsed, timer)
		}
	}
	if mod := r.mod; managed && mod != nil && mod.role == sipforge.TransactionServer && mod.cseq == cseq &&
		key == r.dialog.Info().Key && mod.server.submission != nil {
		attempt := mod.server.submission
		r.mu.Unlock()
		return s.checkInvitationWireResponse(out, attempt, "re-INVITE")
	}
	matches := r.role == sipforge.TransactionServer && r.cseq == cseq &&
		r.dialog.Info().Key.RemoteTag == key.RemoteTag
	if matches && message.StatusCode() == 487 && !managed {
		// The transaction's CANCEL path builds its own 487 and validates its
		// status. A concurrently staged application response can't own it.
		r.server.cancelResponse = true
		r.mu.Unlock()
		return nil
	}
	attempt := r.server.submission
	r.mu.Unlock()
	if !matches || attempt == nil {
		return nil
	}
	return s.checkInvitationWireResponse(out, attempt, "initial INVITE")
}

func checkReinviteUnsupportedWire(message *sip.Message, unsupported string) error {
	expected := make(map[string]bool)
	for token := range strings.SplitSeq(unsupported, ",") {
		expected[strings.ToLower(strings.TrimSpace(token))] = true
	}
	actual := make(map[string]bool)
	for i := range message.HeaderCount() {
		header, _ := message.HeaderAt(i)
		if isTrickleOptionField(header.WireName(), sip.HeaderUnsupported) {
			for token := range strings.SplitSeq(string(header.Value()), ",") {
				actual[strings.ToLower(strings.TrimSpace(token))] = true
			}
		}
	}
	if message.StatusCode() != 420 || !maps.Equal(actual, expected) {
		return fmt.Errorf("%w: encoded re-INVITE refusal changed status or Unsupported options", sipforge.ErrInvalidTransaction)
	}
	return nil
}

func (s *Service) guardPRACKResponse(out *sipforge.SendContext, key sipforge.DialogKey, cseq uint32) error {
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	expected, matched := r.reliablePRACKAnswerWireLocked(key, cseq)
	r.mu.Unlock()
	if !matched {
		return nil
	}
	message, err := checkInvitationWireDescription(out.EncodedBytes(), expected)
	if err != nil {
		return err
	}
	if message.StatusCode() != 200 {
		return fmt.Errorf("%w: encoded PRACK response changed status", sipforge.ErrInvalidTransaction)
	}
	return nil
}

func (s *Service) checkInvitationWireResponse(out *sipforge.SendContext, attempt *serverSubmission, exchange string) error {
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
	if message.StatusCode() != attempt.code {
		return fmt.Errorf("%w: encoded %s response changed status", sipforge.ErrInvalidTransaction, exchange)
	}
	if err := checkRecordingResponseWire(attempt.recordingRole, message, attempt.recording); err != nil {
		return err
	}
	rseq, reliable, err := parseReliableProvisional(message)
	if err != nil {
		return err
	}
	if reliable != (attempt.rseq != 0) || rseq != attempt.rseq {
		return fmt.Errorf("%w: encoded %s response changed reliable progress", sipforge.ErrInvalidTransaction, exchange)
	}
	if !reliable {
		_, _, rseqPresent := message.FindHeaderByName([]byte("RSeq"), nil, 0)
		if rseqPresent || hasReliableToken(message, sip.HeaderRequire, reliabilityOption) {
			return fmt.Errorf("%w: encoded %s response has unexpected reliable progress", sipforge.ErrInvalidTransaction, exchange)
		}
	}
	success := attempt.code >= 200 && attempt.code < 300
	if s.updateEnabled.Load() && (success || reliable && attempt.description != nil) &&
		!hasReliableToken(message, sip.HeaderAllow, "UPDATE") {
		return fmt.Errorf("%w: encoded %s response omitted Allow UPDATE", sipforge.ErrInvalidTransaction, exchange)
	}
	if s.timerEnabled.Load() {
		if err := checkTimerWireFields(message, attempt.timer); err != nil {
			return err
		}
	}
	return s.checkTrickleWire(message, attempt.trickle)
}

func (s *Service) guardPRACKRequest(out *sipforge.SendContext) error {
	key, _, _ := invitationWireIdentity(out.Message(), false)
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	rseq, cseq, expected, matched := r.reliableClientWireLocked(key)
	timer := r.timerRequestLocked(false).supported
	r.mu.Unlock()
	if !matched {
		return nil
	}
	message, err := checkInvitationWireDescription(out.EncodedBytes(), expected)
	if err != nil {
		return err
	}
	actualRSeq, actualCSeq, method, err := parseRAck(message)
	if err != nil {
		return err
	}
	_, _, hasContact := message.FindHeaderByType(sip.HeaderContact, 0)
	if actualRSeq != rseq || actualCSeq != cseq || method.Kind() != sip.MethodInvite || hasContact {
		return fmt.Errorf("%w: encoded PRACK changed correlation or Contact", sipforge.ErrInvalidTransaction)
	}
	if timer {
		return checkTimerWireFields(message, timerFields{supported: true})
	}
	return nil
}

func (s *Service) guardOtherTimerRequest(out *sipforge.SendContext) error {
	if !s.timerEnabled.Load() {
		return nil
	}
	key, _, _ := invitationWireIdentity(out.Message(), false)
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	supported := r.timerRequestLocked(false).supported
	r.mu.Unlock()
	if !supported {
		return nil
	}
	message, err := sip.Parse(out.EncodedBytes())
	if err != nil {
		return err
	}
	return checkTimerWireFields(message, timerFields{supported: true})
}

func invitationViaBranch(message *sip.Message) string {
	_, row, _ := message.FindHeaderByType(sip.HeaderVia, 0)
	via, _ := row.Via()
	branch, _ := via.Branch()
	return string(branch)
}

func checkInviteReliabilityPolicy(message *sip.Message, policy ReliabilityPolicy) error {
	supported := hasReliableToken(message, sip.HeaderSupported, reliabilityOption)
	required := hasReliableToken(message, sip.HeaderRequire, reliabilityOption)
	allowed := hasReliableToken(message, sip.HeaderAllow, "PRACK")
	if supported != (policy != ReliabilityDisabled) || required != (policy == ReliabilityRequired) || allowed != supported {
		return fmt.Errorf("%w: encoded INVITE changed reliable progress policy", sipforge.ErrInvalidTransaction)
	}
	return nil
}

func (s *Service) sessionForWire(key sessionKey) *sessionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	r := s.sessions[key]
	if r != nil {
		r.refs++
	}
	return r
}

func invitationWireIdentity(message sipforge.MessageView, localTo bool) (sipforge.DialogKey, uint32, sip.MethodKind) {
	var key sipforge.DialogKey
	var cseq uint32
	var method sip.MethodKind
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		switch row.Type() {
		case sip.HeaderCallID:
			id, _ := row.CallID()
			key.CallID = string(id)
		case sip.HeaderFrom, sip.HeaderTo:
			address, _ := row.Address()
			tag, _ := address.Tag()
			if (row.Type() == sip.HeaderTo) == localTo {
				key.LocalTag = string(tag)
			} else {
				key.RemoteTag = string(tag)
			}
		case sip.HeaderCSeq:
			n, m, _ := row.CSeq()
			cseq, method = n, m.Kind()
		}
	}
	return key, cseq, method
}

func checkInvitationWireDescription(wire []byte, expected *sdp.SessionDescription) (*sip.Message, error) {
	message, err := sip.Parse(wire)
	if err != nil {
		return nil, err
	}
	actual, err := InspectDescription(message)
	if err != nil {
		return nil, err
	}
	if !clientDescriptionsEqual(actual, expected) {
		return nil, fmt.Errorf("%w: encoded INVITE exchange changed session SDP", ErrInvalidDescription)
	}
	return message, nil
}
