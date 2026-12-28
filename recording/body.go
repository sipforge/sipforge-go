package recording

import (
	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	// MetadataMediaType identifies a recording metadata or snapshot request entity.
	MetadataMediaType = "application/" + siprec.MetadataSubtype
	// MetadataDisposition is the disposition for a recording metadata entity.
	MetadataDisposition = siprec.MetadataDisposition
)

// SetBody replaces an editable message's recording entity and its Content-Type,
// Content-Length and Content-Disposition fields. A nil description omits SDP.
// Nil metadata omits the metadata entity, while an empty non-nil slice supplies
// a zero-length entity. Keep both inputs stable until the call returns. The new
// body owns its bytes. The message's other MIME fields remain caller-managed.
func SetBody(message *sip.Message, description *sdp.SessionDescription, metadata []byte) error {
	var body *sip.Body
	var disposition sip.Header
	if metadata != nil {
		var err error
		body, err = sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte(siprec.MetadataSubtype)}, metadata)
		if err != nil {
			return err
		}
		disposition, err = sip.NewGenericHeader([]byte("Content-Disposition"), []byte(MetadataDisposition))
		if err != nil {
			return err
		}
	}
	if description != nil {
		var err error
		if body == nil {
			body, err = invite.NewDescriptionBody(description)
		} else {
			body, err = mixedRecordingBody(description, body, disposition)
			disposition = sip.Header{}
		}
		if err != nil {
			return err
		}
	}
	if err := message.SetBody(body); err != nil {
		return err
	}
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		header, _ := message.HeaderAt(i)
		name := header.WireName()
		if !equalMIMEName(name, "Content-Type") && !equalMIMEName(name, "c") && !equalMIMEName(name, "Content-Length") &&
			!equalMIMEName(name, "l") && !equalMIMEName(name, "Content-Disposition") {
			continue
		}
		if _, _, err := message.RemoveHeaderByType(header.Type(), i); err != nil {
			return err
		}
	}
	if disposition.Type() != sip.HeaderInvalid {
		return message.AppendHeader(disposition)
	}
	return nil
}

func mixedRecordingBody(description *sdp.SessionDescription, metadata *sip.Body, disposition sip.Header) (*sip.Body, error) {
	mixed, err := invite.NewMixedDescriptionBody(description, nil)
	if err != nil {
		return nil, err
	}
	part := sip.NewMultipartPart()
	if err := part.SetBody(metadata); err != nil {
		return nil, err
	}
	if err := part.AppendHeader(disposition); err != nil {
		return nil, err
	}
	if err := mixed.AppendPart(part); err != nil {
		return nil, err
	}
	return mixed.Body(), nil
}

// FindMetadata returns the counted payload of a single recognized recording
// entity, if present. It matches media types regardless of disposition and
// recognizes the legacy subtype only if allowLegacy is true. It does not
// interpret XML, decode transfer encodings or invoke application writers.
// A recognized zero-length entity still reports present. Malformed multipart
// content and multiple recognized entities return errors.
//
// Treat payload as read-only and use it within the lifetime of message and
// its borrowed backing data. Keep message and its parts stable during use.
func FindMetadata(message sipforge.MessageView, allowLegacy bool) (payload []byte, present bool, err error) {
	return siprec.FindMetadata(message, allowLegacy)
}

func equalMIMEName(value []byte, expected string) bool {
	return text.CompareFold(value, []byte(expected)) == 0
}
