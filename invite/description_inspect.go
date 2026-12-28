package invite

import (
	"bytes"
	"fmt"
	"mime"
	"slices"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// Keep nested inspection within the SIP multipart codec's depth bound.
const descriptionMultipartDepth = 32

// InspectDescription reads the session SDP from a plain or multipart/mixed
// message. A message without session SDP returns nil, nil. Malformed or
// ambiguous session content returns ErrInvalidDescription through errors.Is.
// The returned description is independent of the message. Keep the message
// and its borrowed data live and stable during the call. Inspection does not
// invoke application body writers.
func InspectDescription(message sipforge.MessageView) (*sdp.SessionDescription, error) {
	if message == nil {
		return nil, nil
	}
	withBody, ok := message.(interface{ Body() *sip.Body })
	if !ok {
		copy, err := message.Clone()
		if err != nil {
			return nil, fmt.Errorf("%w: read message body: %w", ErrInvalidDescription, err)
		}
		message, withBody = copy, copy
	}

	body := withBody.Body()
	media, err := descriptionEntityMedia(message, body.MediaType(), true)
	if err != nil {
		return nil, err
	}
	var candidate descriptionCandidate
	if err := candidate.scan(body, media, message, 0); err != nil {
		return nil, err
	}
	if !candidate.found {
		return nil, nil
	}
	if len(candidate.payload) == 0 {
		return nil, fmt.Errorf("%w: empty application/sdp entity", ErrInvalidDescription)
	}
	return parseFullDescription(candidate.payload)
}

type descriptionHeaders interface {
	HeaderCount() int
	HeaderAt(index int) (sip.Header, bool)
}

type descriptionCandidate struct {
	payload     []byte
	found       bool
	sessionFree map[*sip.Multipart]int
}

func (candidate *descriptionCandidate) scan(body *sip.Body, media sip.MediaType, headers descriptionHeaders, depth int) error {
	switch {
	case descriptionMediaIs(media, "application", "sdp"):
		session, err := descriptionHasSessionDisposition(headers)
		if err != nil || !session {
			return err
		}
		if candidate.found {
			return fmt.Errorf("%w: multiple session SDP entities", ErrInvalidDescription)
		}
		candidate.payload, candidate.found = body.Bytes(), true
	case descriptionMediaIs(media, "multipart", "mixed"):
		if depth >= descriptionMultipartDepth {
			return fmt.Errorf("%w: multipart/mixed nesting exceeds the limit", ErrInvalidDescription)
		}
		mixed, err := body.Multipart()
		if err == nil && mixed == nil {
			// A constructed body can defer its media type to the explicit
			// Content-Type field of its containing message or part.
			mixed, err = sip.ParseMultipart(body.Bytes(), media)
		}
		if err != nil {
			return fmt.Errorf("%w: inspect multipart/mixed: %w", ErrInvalidDescription, err)
		}
		if validatedDepth, ok := candidate.sessionFree[mixed]; ok && validatedDepth >= depth {
			return nil
		}
		hadCandidate := candidate.found
		constructed := mixed.Raw() == nil
		for i := range mixed.PartCount() {
			part := mixed.PartAt(i)
			partBody := part.Body()
			var partMedia sip.MediaType
			if constructed {
				partMedia, err = descriptionEntityMedia(part, partBody.MediaType(), false)
				if err != nil {
					return err
				}
			} else {
				partMedia = part.MediaType()
			}
			if err := candidate.scan(partBody, partMedia, part, depth+1); err != nil {
				return err
			}
		}
		// Constructed parts can share a container. Cache only successful
		// scans that found no SDP, since another occurrence of a session
		// entity makes selection ambiguous. Scanning at a greater depth
		// verifies a tighter nesting bound.
		if candidate.found == hadCandidate && constructed {
			if candidate.sessionFree == nil {
				candidate.sessionFree = make(map[*sip.Multipart]int)
			}
			candidate.sessionFree[mixed] = depth
		}
	}
	return nil
}

func descriptionMediaIs(media sip.MediaType, mainType, subType string) bool {
	return bytes.EqualFold(media.Type, []byte(mainType)) && bytes.EqualFold(media.Subtype, []byte(subType))
}

func descriptionHasSessionDisposition(headers descriptionHeaders) (bool, error) {
	session, found := true, false
	for i := range headers.HeaderCount() {
		header, _ := headers.HeaderAt(i)
		if !bytes.EqualFold(header.WireName(), []byte("Content-Disposition")) {
			continue
		}
		if found {
			return false, fmt.Errorf("%w: repeated Content-Disposition", ErrInvalidDescription)
		}
		disposition, _, _ := bytes.Cut(header.Value(), []byte(";"))
		disposition = bytes.Trim(disposition, " \t")
		// The disposition and method grammars share the SIP token syntax.
		// Disposition parameters are independent of session selection.
		if _, err := sip.BorrowMethod(disposition); err != nil {
			return false, fmt.Errorf("%w: invalid Content-Disposition token", ErrInvalidDescription)
		}
		session, found = bytes.EqualFold(disposition, []byte("session")), true
	}
	return session, nil
}

func descriptionEntityMedia(headers descriptionHeaders, bodyMedia sip.MediaType, sipMessage bool) (sip.MediaType, error) {
	var explicit sip.MediaType
	found := false
	for i := range headers.HeaderCount() {
		header, _ := headers.HeaderAt(i)
		name := header.WireName()
		if !bytes.EqualFold(name, []byte("Content-Type")) && (!sipMessage || !bytes.EqualFold(name, []byte("c"))) {
			continue
		}
		if found {
			return sip.MediaType{}, fmt.Errorf("%w: repeated Content-Type", ErrInvalidDescription)
		}
		found = true
		var err error
		explicit, err = descriptionContentType(header, sipMessage)
		if err != nil {
			return sip.MediaType{}, err
		}
	}
	if len(bodyMedia.Type) == 0 {
		return explicit, nil
	}
	if found && !equalDescriptionMedia(bodyMedia, explicit) {
		return sip.MediaType{}, fmt.Errorf("%w: body media does not match Content-Type", ErrInvalidDescription)
	}
	return bodyMedia, nil
}

func descriptionContentType(header sip.Header, sipMessage bool) (sip.MediaType, error) {
	if sipMessage {
		if media, ok := header.ContentType(); ok {
			return media, nil
		}
		value, consumed, err := sip.ParseHeaderValue(header.WireName(), header.Value())
		if err != nil {
			return sip.MediaType{}, fmt.Errorf("%w: Content-Type: %w", ErrInvalidDescription, err)
		}
		if media, ok := value.ContentType(); ok && consumed == len(header.Value()) {
			return media, nil
		}
	} else {
		mediaType, params, err := mime.ParseMediaType(string(header.Value()))
		if err != nil {
			return sip.MediaType{}, fmt.Errorf("%w: MIME Content-Type: %w", ErrInvalidDescription, err)
		}
		mainType, subType, found := strings.Cut(mediaType, "/")
		if found && mainType != "" && subType != "" {
			media := sip.MediaType{Type: []byte(mainType), Subtype: []byte(subType)}
			for name, value := range params {
				media.Parameters = append(media.Parameters, sip.MediaParameter{Name: []byte(name), Value: []byte(value)})
			}
			return media, nil
		}
	}
	return sip.MediaType{}, fmt.Errorf("%w: invalid Content-Type", ErrInvalidDescription)
}

func equalDescriptionMedia(a, b sip.MediaType) bool {
	if !bytes.EqualFold(a.Type, b.Type) || !bytes.EqualFold(a.Subtype, b.Subtype) ||
		len(a.Parameters) != len(b.Parameters) {
		return false
	}
	if slices.EqualFunc(a.Parameters, b.Parameters, func(a, b sip.MediaParameter) bool {
		return bytes.EqualFold(a.Name, b.Name) && bytes.Equal(a.Value, b.Value)
	}) {
		return true
	}
	values := make(map[string][]byte, len(a.Parameters))
	for _, parameter := range a.Parameters {
		values[strings.ToLower(string(parameter.Name))] = parameter.Value
	}
	for _, parameter := range b.Parameters {
		name := strings.ToLower(string(parameter.Name))
		value, found := values[name]
		if !found || !bytes.Equal(value, parameter.Value) {
			return false
		}
		delete(values, name)
	}
	return true
}
