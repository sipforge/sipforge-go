package invite

import (
	"context"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

type recordingUpdateSend struct {
	metadata siprec.MetadataSnapshot
	body     *sip.Body
	fields   []sip.Header
	trace    sipforge.LogTraceContext
}

func (r *sessionRecord) captureRecordingUpdateSend(ctx context.Context, message *sip.Message, offer *sdp.SessionDescription, retry bool) (recordingUpdateSend, error) {
	var send recordingUpdateSend
	role := r.options.RecordingRole
	if role == 0 {
		return send, nil
	}
	if err := siprec.CheckContact(message, role, true); err != nil {
		return send, err
	}
	var err error
	send.metadata, err = siprec.CaptureMetadata(message)
	if err != nil {
		return send, err
	}
	if retry {
		send.trace = r.service.endpoint.SnapshotLogTrace(ctx)
	}
	if role == RecordingSRC && offer != nil {
		if err := siprec.CheckOfferLabels(offer, false); err != nil {
			return send, err
		}
	}
	if !send.metadata.Present() {
		return send, nil
	}
	if role == RecordingSRS && (offer != nil || !isUpdate(message.Method())) {
		return send, siprec.ErrInvalidWire
	}
	if retry {
		send.body, err = message.Body().Clone()
		if err != nil {
			return send, err
		}
		for _, field := range [][2]string{{"Content-Type", "c"}, {"Content-Disposition", ""}, {"Content-Encoding", "e"}, {"Content-Language", ""}} {
			if _, row, found := message.FindHeaderByName([]byte(field[0]), []byte(field[1]), 0); found {
				send.fields = append(send.fields, row.Clone())
			}
		}
	}
	return send, nil
}

func (send recordingUpdateSend) retryContext() context.Context {
	return logging.WithCapturedTrace(context.Background(), send.trace)
}

func (send recordingUpdateSend) restore(message *sip.Message) error {
	if send.body == nil {
		return nil
	}
	if err := message.SetBody(send.body); err != nil {
		return err
	}
	for _, field := range send.fields {
		if err := message.AppendHeader(field); err != nil {
			return err
		}
	}
	return nil
}

func checkRecordingUpdateRequestWire(role RecordingRole, message sipforge.MessageView, send recordingUpdateSend) error {
	if role == 0 {
		return nil
	}
	if err := siprec.CheckContact(message, role, true); err != nil {
		return err
	}
	return send.metadata.Check(message)
}

func checkRecordingUpdateResponseWire(role RecordingRole, message sipforge.MessageView) error {
	if role == 0 {
		return nil
	}
	status := message.StatusCode()
	if status > 100 && status < 300 {
		if err := siprec.CheckContact(message, role, status >= 200); err != nil {
			return err
		}
	}
	return (siprec.MetadataSnapshot{}).Check(message)
}

func validateRecordingUpdateOffer(role RecordingRole, old, offer *sdp.SessionDescription) error {
	if role != RecordingSRS || offer == nil {
		return nil
	}
	return siprec.CheckOfferPositions(role, old, offer)
}
