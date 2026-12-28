package invite

import (
	"bytes"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// RecordingUpdateOptions configures the native recording dialog's metadata
// verification and notifications. It applies only with a recording role.
// Callbacks borrow the session. They run outside shared locks and must
// return promptly without waiting for endpoint shutdown.
type RecordingUpdateOptions struct {
	Metadata      RecordingMetadataPolicy
	RequireLabels bool
	// Verify can reject recognized XML before SDP negotiation runs. Return
	// nil, nil to allow it. A rejection may transfer an owned final response
	// for the given request. Returning an error without a usable response
	// selects 500.
	Verify func(*Session, RecordingMetadataEvent) (*sipforge.SendContext, error)
	// OnAccepted receives metadata once. For a bodyless UPDATE it runs before
	// the 200 is submitted. Otherwise it runs after successful media and SIP
	// settlement, with active SDP available on the session.
	OnAccepted func(*Session, RecordingMetadataEvent)
}

// RecordingMetadataEvent contains transient, read-only XML. Copy the XML to
// retain it. Request borrows the receive context for verification and accepted
// metadata-only UPDATE. Offer is an independent copy during verification.
type RecordingMetadataEvent struct {
	Method  sip.Method
	CSeq    uint32
	XML     []byte
	Request *sipforge.ReceiveContext
	Offer   *sdp.SessionDescription
}

// A recordingUpdate belongs to one admitted native server exchange. The
// session owns its bytes only until settlement or delivery.
type recordingUpdate struct {
	event RecordingMetadataEvent
}

type recordingUpdateMedia struct {
	offer   *sdp.SessionDescription
	xml     []byte
	present bool
	refusal int
	fields  []verificationField
}

func (r *sessionRecord) inspectRecordingUpdate(message sipforge.MessageView) recordingUpdateMedia {
	profile := r.options.RecordingUpdates.Metadata
	if !r.options.RecordingRole.Valid() || profile == RecordingMetadataDisabled {
		if siprec.RequiresSIPREC(message) {
			return recordingUpdateMedia{refusal: 420, fields: []verificationField{{name: "Unsupported", value: recordingOption}}}
		}
		offer, err := inspectInvitation(message, nil)
		if err != nil {
			return recordingUpdateMedia{refusal: 488}
		}
		return recordingUpdateMedia{offer: offer}
	}
	if err := siprec.CheckContact(message, r.options.RecordingRole.Peer(), isUpdate(message.Method())); err != nil {
		return recordingUpdateMedia{refusal: 400}
	}
	scan, offer, err := selectInvitationContent(message, nil, profile)
	if scan.unsupported != 0 {
		return recordingUpdateMedia{refusal: 415, fields: scan.unsupported.acceptFields(nil, profile)}
	}
	if err != nil {
		return recordingUpdateMedia{refusal: 488}
	}
	return recordingUpdateMedia{offer: offer, xml: bytes.Clone(scan.recordingXML), present: scan.recordingPresent}
}

// verifyRecordingUpdate runs outside the endpoint and session mutexes, in the
// native server transaction's one initial receive path.
func (r *sessionRecord) verifyRecordingUpdate(in *sipforge.ReceiveContext, media recordingUpdateMedia) (*recordingUpdate, *sipforge.SendContext, int) {
	options := r.options.RecordingUpdates
	if r.options.RecordingRole.Peer() == RecordingSRS && media.offer != nil {
		r.mu.Lock()
		previous := r.remoteActive
		r.mu.Unlock()
		if err := validateRecordingUpdateOffer(RecordingSRS, previous, media.offer); err != nil {
			return nil, nil, 488
		}
	}
	if !media.present {
		return nil, nil, 0
	}
	offer := media.offer
	if offer != nil && options.RequireLabels {
		if err := siprec.CheckOfferLabels(offer, true); err != nil {
			return nil, nil, 400
		}
	}
	message := in.Message()
	_, sequence, _ := invitationWireIdentity(message, true)
	method, err := sip.NewMethod(message.Method().Token())
	if err != nil {
		return nil, nil, 400
	}
	event := RecordingMetadataEvent{Method: method, CSeq: sequence, XML: media.xml}
	var reply *sipforge.SendContext
	if options.Verify != nil {
		verifyEvent := event
		verifyEvent.XML = bytes.Clone(media.xml)
		verifyEvent.Request = in
		if offer != nil {
			verifyEvent.Offer, err = cloneDescription(offer)
			if err != nil {
				return nil, nil, 500
			}
		}
		session := &Session{record: r}
		reply, err = options.Verify(session, verifyEvent)
		session.released.Store(true)
		if err != nil || reply != nil {
			if reply != nil && validRecordingRejection(message, reply.Message()) {
				return nil, reply, reply.Message().StatusCode()
			}
			reply.Release()
			return nil, nil, 500
		}
	}
	if options.OnAccepted == nil {
		return &recordingUpdate{}, nil, 0
	}
	return &recordingUpdate{event: event}, nil, 0
}

func validRecordingRejection(request, response sipforge.MessageView) bool {
	if response == nil || response.IsRequest() || response.StatusCode() < 300 || response.StatusCode() > 699 {
		return false
	}
	requestKey, requestCSeq, _ := invitationWireIdentity(request, true)
	responseKey, responseCSeq, _ := invitationWireIdentity(response, true)
	if responseKey != requestKey || responseCSeq != requestCSeq {
		return false
	}
	for i := range response.HeaderCount() {
		row, _ := response.HeaderAt(i)
		if row.Type() == sip.HeaderCSeq {
			_, method, ok := row.CSeq()
			return ok && method.Equal(request.Method())
		}
	}
	return false
}

func (r *sessionRecord) notifyRecordingUpdate(update *recordingUpdate, request *sipforge.ReceiveContext) {
	callback := r.options.RecordingUpdates.OnAccepted
	if update == nil || callback == nil {
		return
	}
	session := &Session{record: r}
	event := update.event
	event.Request = request
	callback(session, event)
	session.released.Store(true)
}

func (r *sessionRecord) queueRecordingUpdateLocked(update *recordingUpdate) {
	callback := r.options.RecordingUpdates.OnAccepted
	if update == nil || callback == nil {
		return
	}
	r.emitLocked(func(session *Session) {
		callback(session, update.event)
	})
}
