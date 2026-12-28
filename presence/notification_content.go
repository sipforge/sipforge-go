package presence

import (
	"bytes"
	"errors"

	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

var errUnusableNotifyContent = errors.New("unusable presence notification content")

func decodePresenceNotification(body *sip.Body) (Snapshot, error) {
	media := body.MediaType()
	if name := notifyPresenceMedia(media); name != "" {
		return decodePresenceEntity(name, body)
	}
	if !bytes.EqualFold(media.Type, []byte("multipart")) {
		return Snapshot{}, errUnusableNotifyContent
	}
	multipart, err := body.Multipart()
	if err != nil {
		return Snapshot{}, err
	}
	var legacy *sip.MultipartPart
	for i := range multipart.PartCount() {
		part := multipart.PartAt(i)
		switch notifyPresenceMedia(part.MediaType()) {
		case PIDFMediaType:
			return decodePresenceEntity(PIDFMediaType, part.Body())
		case XPIDFMediaType:
			if legacy == nil {
				legacy = part
			}
		}
	}
	if legacy != nil {
		return decodePresenceEntity(XPIDFMediaType, legacy.Body())
	}
	return Snapshot{}, errUnusableNotifyContent
}

func notifyPresenceMedia(media sip.MediaType) string {
	if !bytes.EqualFold(media.Type, []byte("application")) {
		return ""
	}
	if bytes.EqualFold(media.Subtype, []byte("pidf+xml")) {
		return PIDFMediaType
	}
	if bytes.EqualFold(media.Subtype, []byte("xpidf+xml")) {
		return XPIDFMediaType
	}
	return ""
}

func decodePresenceEntity(name string, body *sip.Body) (Snapshot, error) {
	if name == PIDFMediaType {
		doc, entries, err := DecodePIDF(body.Bytes())
		return Snapshot{PIDF: doc, Tuples: entries}, err
	}
	doc, entries, err := DecodeXPIDF(body.Bytes())
	return Snapshot{XPIDF: doc, Tuples: entries}, err
}

func rejectPresenceContent() event.NotifyResponse {
	accept, _, _ := sip.ParseHeaderValue([]byte("Accept"), []byte(PIDFMediaType+", "+XPIDFMediaType))
	warning, _ := sip.NewGenericHeader([]byte("Warning"), []byte(`399 sipforge "Unsupported or invalid presence content"`))
	return event.NotifyResponse{StatusCode: 488, Headers: []sip.Header{accept, warning}}
}
