package invite

import (
	"fmt"
	"slices"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
)

// SetAnswer stages an independently owned answer to the current remote
// offer. Keep answer stable through the call. Staging an answer may submit
// an automatic ACK, PRACK or response before this call returns.
func (s *Session) SetAnswer(answer *sdp.SessionDescription) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	if answer == nil {
		return fmt.Errorf("%w: missing answer", ErrInvalidDescription)
	}
	staged, err := cloneDescription(answer)
	if err != nil {
		return err
	}
	if handled, err := r.setReliableClientAnswer(staged); handled {
		return err
	}
	if handled, err := r.setReliableServerAnswer(staged); handled {
		return err
	}
	if handled, err := r.setUpdateAnswer(staged); handled {
		return err
	}
	r.mu.Lock()
	if mod := r.mod; mod != nil && mod.remoteOffer != nil {
		err := r.stageReinviteAnswerLocked(mod, staged)
		r.mu.Unlock()
		if err != nil {
			return err
		}
		if mod.role == sipforge.TransactionClient {
			r.maybeAutoReinviteACK(mod)
		} else {
			r.maybeAutoReinviteResponse(mod)
		}
		return nil
	}
	if !r.canStageAnswerLocked() {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	if err := validateInitialAnswer(r.pendingRemoteOffer, staged, r.options.RecordingRole); err != nil {
		r.mu.Unlock()
		return err
	}
	staged, err = r.carryTrickledDescriptionLocked(r.dialog.Info().Key, staged, false)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	r.pendingAnswer = staged
	r.kickTrickleQueueLocked()
	r.mu.Unlock()
	if r.role == sipforge.TransactionClient {
		r.maybeAutoACK()
	}
	return nil
}

func (r *sessionRecord) stageReinviteAnswerLocked(mod *modification, answer *sdp.SessionDescription) error {
	if !r.canContinueReinviteLocked() {
		return sipforge.ErrDialogState
	}
	if mod.role == sipforge.TransactionClient {
		if !r.canStageClientReinviteAnswerLocked(mod) {
			return sipforge.ErrDialogState
		}
	} else if !r.canStageServerReinviteAnswerLocked(mod) {
		return sipforge.ErrDialogState
	}
	if err := validateInitialAnswer(mod.remoteOffer, answer, r.options.RecordingRole); err != nil {
		return err
	}
	answer, err := r.carryTrickledDescriptionLocked(r.dialog.Info().Key, answer, false)
	if err != nil {
		return err
	}
	mod.answer = answer
	return nil
}

// RejectOffer stages a rejecting answer to a late client offer. The session
// sends or delegates the ACK containing that answer and sends BYE after
// successful ACK admission.
func (s *Session) RejectOffer() error {
	r, err := s.session()
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.role != sipforge.TransactionClient || r.state != Connecting || !r.canStageAnswerLocked() {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	r.pendingAnswer = rejectingDescription(r.pendingRemoteOffer)
	r.rejectAnswer = true
	r.mu.Unlock()
	r.maybeAutoACK()
	return nil
}

func (r *sessionRecord) canStageAnswerLocked() bool {
	if r.pendingRemoteOffer == nil || r.state == Disconnected || r.rejectAnswer {
		return false
	}
	attempt := r.client.attempt
	return attempt == nil || (!attempt.ackBusy && attempt.ackDraft == nil)
}

func rejectingDescription(offer *sdp.SessionDescription) *sdp.SessionDescription {
	const zeroAddress = "0.0.0.0"
	sessionID := uint64(time.Now().UnixNano())
	if sessionID == offer.Origin.SessionID {
		sessionID++
	}
	answer := &sdp.SessionDescription{
		Origin: sdp.Origin{
			Username: "-", SessionID: sessionID, SessionVersion: 1,
			NetworkType: "IN", AddressType: "IP4", UnicastAddress: zeroAddress,
		},
		SessionName: "-",
		ConnectionInformation: &sdp.ConnectionInformation{
			NetworkType: "IN", AddressType: "IP4", Address: &sdp.Address{Address: zeroAddress},
		},
		TimeDescriptions: offer.TimeDescriptions,
	}
	for _, medium := range offer.MediaDescriptions {
		answer.MediaDescriptions = append(answer.MediaDescriptions, &sdp.MediaDescription{
			MediaName: sdp.MediaName{
				Media: medium.MediaName.Media, Protos: slices.Clone(medium.MediaName.Protos),
				Formats: slices.Clone(medium.MediaName.Formats),
			},
			Attributes: []sdp.Attribute{{Key: "inactive"}},
		})
	}
	return answer
}

func validateAnswerShape(offer, answer *sdp.SessionDescription) error {
	if !slices.EqualFunc(offer.TimeDescriptions, answer.TimeDescriptions, func(a, b sdp.TimeDescription) bool {
		return a.Timing == b.Timing && slices.EqualFunc(a.RepeatTimes, b.RepeatTimes, func(a, b sdp.RepeatTime) bool {
			return a.Interval == b.Interval && a.Duration == b.Duration && slices.Equal(a.Offsets, b.Offsets)
		})
	}) {
		return fmt.Errorf("%w: answer changes session timing", ErrInvalidDescription)
	}
	if len(offer.MediaDescriptions) != len(answer.MediaDescriptions) {
		return fmt.Errorf("%w: answer changes the number of media descriptions", ErrInvalidDescription)
	}
	for i, medium := range offer.MediaDescriptions {
		offered, answered := medium.MediaName, answer.MediaDescriptions[i].MediaName
		if offered.Media != answered.Media || !slices.Equal(offered.Protos, answered.Protos) {
			return fmt.Errorf("%w: answer changes media type or protocol at position %d", ErrInvalidDescription, i+1)
		}
	}
	return nil
}

func validateInitialAnswer(offer, answer *sdp.SessionDescription, answerer RecordingRole) error {
	if err := validateAnswerShape(offer, answer); err != nil {
		return err
	}
	if answerer == RecordingSRS {
		if err := siprec.ValidateSRSAnswer(offer, answer); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidDescription, err)
		}
	}
	return nil
}

func cloneDescription(description *sdp.SessionDescription) (*sdp.SessionDescription, error) {
	if description == nil {
		return nil, nil
	}
	for _, medium := range description.MediaDescriptions {
		if medium == nil {
			return nil, fmt.Errorf("%w: nil SDP media description", ErrInvalidDescription)
		}
	}
	wire, err := description.Marshal()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot serialize SDP", ErrInvalidDescription)
	}
	return parseFullDescription(wire)
}

func (r *sessionRecord) notifyOfferLocked(description *sdp.SessionDescription, cseq uint32) {
	detail, simple := r.options.OnOfferDetail, r.options.OnOffer
	if detail == nil && simple == nil {
		return
	}
	key := r.dialog.Info().Key
	r.emitLocked(func(session *Session) {
		owned, err := cloneDescription(description)
		if err != nil {
			return
		}
		if detail != nil {
			detail(session, OfferEvent{Description: owned, Dialog: key, CSeq: cseq})
		} else {
			simple(session, owned)
		}
	})
}

func (r *sessionRecord) notifyExchangeLocked(result ExchangeResult) {
	callback := r.options.OnExchange
	if callback == nil {
		return
	}
	r.emitLocked(func(session *Session) {
		local, localErr := cloneDescription(result.Local)
		remote, remoteErr := cloneDescription(result.Remote)
		result.Local, result.Remote = local, remote
		if result.Err == nil {
			if localErr != nil {
				result.Err = localErr
			} else {
				result.Err = remoteErr
			}
		}
		callback(session, result)
	})
}
