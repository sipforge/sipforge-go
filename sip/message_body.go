package sip

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// MediaType describes an entity's media type and its ordered parameters.
// The zero value leaves the media type to an explicit Content-Type header.
type MediaType struct {
	Type, Subtype []byte
	Parameters    []MediaParameter
}

// MediaParameter holds a parameter name and its decoded value.
type MediaParameter struct {
	Name, Value []byte
}

// Body represents counted content, an application writer or a multipart entity.
// The zero value represents empty content without a media type. A body
// obtained from a parsed message may borrow its source and parser scratch.
// Use Clone for independent storage.
type Body struct {
	value    messageBody
	borrowed bool
}

// ApplicationBody supplies the behavior and optional size bound of a body.
// The caller must keep application state stable during each library operation
// and make the hooks safe for any concurrent operations it permits.
type ApplicationBody struct {
	// Write writes into dst and returns the number of octets produced. It
	// must stay within len(dst), report an error if it cannot complete, and
	// release any reference to dst before returning.
	Write func(dst []byte) (int, error)

	// Duplicate makes independent application state and returns its hooks
	// and size bound. A body with a nil hook cannot be cloned.
	Duplicate func() (ApplicationBody, error)

	// MaxBytes bounds the output when HasMaxBytes is true. Zero is a valid
	// bound. With HasMaxBytes false, RequiredCapacity reports an unknown size.
	MaxBytes    int
	HasMaxBytes bool
}

// NewBody makes an independent copy of the media description and the content,
// which may be empty or contain zero octets. It rejects malformed media
// descriptions. An absent media type allows explicit Content-Type metadata.
func NewBody(media MediaType, content []byte) (*Body, error) {
	owned, err := cloneBodyMedia(media)
	if err != nil {
		return nil, err
	}
	return &Body{value: messageBody{media: owned, content: bytes.Clone(content)}}, nil
}

// NewApplicationBody copies the media description and captures the hooks and
// optional size bound. It rejects a nil writer, a negative declared bound and
// malformed media descriptions.
func NewApplicationBody(media MediaType, application ApplicationBody) (*Body, error) {
	if application.Write == nil {
		return nil, errors.New("SIP application body requires a writer")
	}
	if application.HasMaxBytes && application.MaxBytes < 0 {
		return nil, errors.New("negative SIP application body size bound")
	}
	owned, err := cloneBodyMedia(media)
	if err != nil {
		return nil, err
	}
	hooks := messageBodyHooks(application)
	return &Body{value: messageBody{media: owned, application: &hooks}}, nil
}

func cloneBodyMedia(media MediaType) (messageMediaType, error) {
	if len(media.Type) == 0 && len(media.Subtype) == 0 && len(media.Parameters) == 0 {
		return messageMediaType{}, nil
	}
	owned := copyMediaDescription(media)
	if err := validateMessageWireMedia(owned); err != nil {
		return messageMediaType{}, fmt.Errorf("invalid SIP body media type: %w", err)
	}
	return owned, nil
}

func copyMediaDescription(media MediaType) messageMediaType {
	owned := messageMediaType{major: bytes.Clone(media.Type), subtype: bytes.Clone(media.Subtype)}
	if len(media.Parameters) > 0 {
		owned.parameters = make([]messageMediaParameter, len(media.Parameters))
		for i, parameter := range media.Parameters {
			owned.parameters[i] = messageMediaParameter{
				name:  bytes.Clone(parameter.Name),
				value: bytes.Clone(parameter.Value),
			}
		}
	}
	return owned
}

func messageBodyHooks(application ApplicationBody) messageApplicationBody {
	hooks := messageApplicationBody{
		write:       application.Write,
		maxBytes:    application.MaxBytes,
		hasMaxBytes: application.HasMaxBytes,
	}
	if duplicate := application.Duplicate; duplicate != nil {
		hooks.duplicate = func() (messageApplicationBody, error) {
			cloned, err := duplicate()
			if err != nil {
				return messageApplicationBody{}, err
			}
			return messageBodyHooks(cloned), nil
		}
	}
	return hooks
}

// Bytes returns a read-only view of counted body octets. Its capacity equals
// its length. A nil or application body returns nil.
func (b *Body) Bytes() []byte {
	if b == nil {
		return nil
	}
	return slices.Clip(b.value.content)
}

// Multipart returns the multipart view of a body. For received content it
// parses borrowed raw bytes on demand. A body with another media type returns
// nil without error. Keep source storage stable while using a received view.
func (b *Body) Multipart() (*Multipart, error) {
	if b == nil {
		return nil, nil
	}
	if b.value.multipart != nil {
		return b.value.multipart, nil
	}
	if text.CompareFold(b.value.media.major, []byte("multipart")) != 0 {
		return nil, nil
	}
	return parseMultipartValue(b.value.content, b.value.media)
}

// MediaType returns an independent snapshot of the media description. A nil
// body returns the zero media type.
func (b *Body) MediaType() MediaType {
	if b == nil {
		return MediaType{}
	}
	return snapshotMessageMedia(b.value.media)
}

func snapshotMessageMedia(media messageMediaType) MediaType {
	snapshot := MediaType{Type: bytes.Clone(media.major), Subtype: bytes.Clone(media.subtype)}
	if len(media.parameters) > 0 {
		snapshot.Parameters = make([]MediaParameter, len(media.parameters))
		for i, parameter := range media.parameters {
			snapshot.Parameters[i] = MediaParameter{
				Name:  bytes.Clone(parameter.name),
				Value: bytes.Clone(parameter.value),
			}
		}
	}
	return snapshot
}

// Clone makes an independent copy of b. It calls the duplication hook for an
// application body and propagates its failure. A nil body returns nil.
func (b *Body) Clone() (*Body, error) {
	if b == nil {
		return nil, nil
	}
	clone, err := b.value.clone()
	if err != nil {
		return nil, err
	}
	return &Body{value: *clone}, nil
}

// Body returns the message body, or nil if no body is present. For parsed
// content, use the result within the lifetime of the message's borrowed input
// and scratch or call Clone to keep it independently.
func (m *Message) Body() *Body {
	if m == nil {
		return nil
	}
	if m.body != nil {
		return &Body{value: *m.body}
	}
	if len(m.envelope.payload) == 0 {
		return nil
	}
	return &Body{
		value:    messageBody{media: m.envelope.media, content: m.envelope.payload},
		borrowed: true,
	}
}

// BodyReplayable reports whether another encoding can use the current body
// without calling an application writer. It inspects constructed multipart
// parts without serializing them and treats received multipart as counted
// bytes. Keep shared body state stable during the check. A nil message
// returns false.
func (m *Message) BodyReplayable() bool {
	if m == nil {
		return false
	}
	if m.body == nil {
		return true
	}
	if m.body.application != nil {
		return false
	}
	body := m.body.multipart
	if body == nil || body.raw != nil {
		return true
	}
	return multipartBodyReplayable(body, 0, make(map[*Multipart]int))
}

func multipartBodyReplayable(body *Multipart, depth int, verified map[*Multipart]int) bool {
	if depth >= maxMultipartDepth {
		return false
	}
	if body.raw != nil {
		return true
	}
	// A subtree checked at a deeper level had a smaller nesting budget.
	if previous, ok := verified[body]; ok && previous >= depth {
		return true
	}
	for _, part := range body.parts {
		if part == nil || part.body == nil || part.body.value.application != nil {
			return false
		}
		if child := part.body.value.multipart; child != nil && !multipartBodyReplayable(child, depth+1, verified) {
			return false
		}
	}
	verified[body] = depth
	return true
}

// SetBody replaces the body of an editable message. A nil body removes the
// entity. The message acquires independent storage for a borrowed body and
// shares immutable content, application hooks or a constructed multipart for
// an owned body. Keep a shared multipart stable during message operations.
// Explicit header rows remain in place and must describe the new entity when
// the message is written.
func (m *Message) SetBody(body *Body) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	var next *messageBody
	if body != nil {
		if body.borrowed {
			clone, err := body.value.clone()
			if err != nil {
				return err
			}
			next = clone
		} else {
			value := body.value
			next = &value
		}
	}
	m.body = next
	m.envelope.payload = nil
	m.envelope.media = messageMediaType{}
	return nil
}
