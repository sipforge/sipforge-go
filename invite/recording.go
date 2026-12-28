package invite

import (
	"fmt"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
)

func captureRecordingInvite(role RecordingRole, message sipforge.MessageView, offer *sdp.SessionDescription) (siprec.MetadataSnapshot, error) {
	var zero siprec.MetadataSnapshot
	if role == 0 {
		return zero, nil
	}
	if siprec.InvitationRole(message) != role {
		return zero, siprec.ErrInvalidWire
	}
	if role == RecordingSRC {
		if err := siprec.CheckOfferLabels(offer, false); err != nil {
			return zero, err
		}
	} else if offer != nil {
		return zero, siprec.ErrInvalidDescription
	}
	snapshot, err := siprec.CaptureMetadata(message)
	if err != nil {
		return zero, err
	}
	if snapshot.Present() && role != RecordingSRC {
		return zero, siprec.ErrInvalidWire
	}
	return snapshot, nil
}

func captureRecordingResponse(role RecordingRole, message sipforge.MessageView) (siprec.MetadataSnapshot, error) {
	var zero siprec.MetadataSnapshot
	if role == 0 {
		return zero, nil
	}
	status := message.StatusCode()
	if status > 100 && status < 300 {
		if err := siprec.CheckContact(message, role, status >= 200); err != nil {
			return zero, err
		}
	}
	snapshot, err := siprec.CaptureMetadata(message)
	if err != nil {
		return zero, err
	}
	if snapshot.Present() && (role != RecordingSRC || status < 200 || status >= 300) {
		return zero, siprec.ErrInvalidWire
	}
	return snapshot, nil
}

func checkRecordingResponseDescription(role RecordingRole, status int, offered, preview, supplied *sdp.SessionDescription) error {
	if status <= 100 || status >= 300 || status < 200 && supplied == nil {
		return nil
	}
	switch role {
	case RecordingSRC:
		if status < 200 {
			return siprec.ErrInvalidDescription
		}
		return siprec.CheckOfferLabels(supplied, false)
	case RecordingSRS:
		if status >= 200 && preview != nil && !clientDescriptionsEqual(preview, supplied) {
			return fmt.Errorf("%w: recording response changed its provisional answer", siprec.ErrInvalidDescription)
		}
		return siprec.ValidateSRSAnswer(offered, supplied)
	default:
		return nil
	}
}

func checkRecordingInviteWire(role RecordingRole, message sipforge.MessageView, snapshot siprec.MetadataSnapshot) error {
	if role == 0 {
		return nil
	}
	if siprec.InvitationRole(message) != role {
		return fmt.Errorf("%w: recording role or siprec requirement changed", siprec.ErrInvalidWire)
	}
	return snapshot.Check(message)
}

func checkRecordingResponseWire(role RecordingRole, message sipforge.MessageView, snapshot siprec.MetadataSnapshot) error {
	if role == 0 {
		return nil
	}
	status := message.StatusCode()
	if status > 100 && status < 300 {
		if err := siprec.CheckContact(message, role, status >= 200); err != nil {
			return err
		}
	}
	return snapshot.Check(message)
}

func checkRecordingACKWire(role RecordingRole, message sipforge.MessageView) error {
	if role == 0 {
		return nil
	}
	if err := siprec.CheckContact(message, role, false); err != nil {
		return err
	}
	return (siprec.MetadataSnapshot{}).Check(message)
}
