package sip

import (
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// NewMultipartPart constructs an empty part that can be prepared for attachment.
func NewMultipartPart() *MultipartPart { return &MultipartPart{} }

// Body returns a view of the attached body or nil before preparation.
func (p *MultipartPart) Body() *Body {
	if p == nil || p.body == nil {
		return nil
	}
	view := *p.body
	return &view
}

// SetBody replaces a prepared part's body. A borrowed body is copied before
// being attached. A part already attached to a multipart requires a body.
func (p *MultipartPart) SetBody(body *Body) error {
	if !p.editable() || body == nil && p.owner != nil {
		return errors.New("cannot set the MIME part body")
	}
	if err := p.owner.checkAttachment(body); err != nil {
		return err
	}
	if body == nil {
		p.body = nil
		return nil
	}
	if body.borrowed {
		owned, err := body.Clone()
		if err != nil {
			return err
		}
		p.body = owned
		return nil
	}
	owned := *body
	p.body = &owned
	return nil
}

func (p *MultipartPart) editable() bool {
	return p != nil && (p.owner == nil || p.owner.raw == nil)
}

// MediaType returns an independent snapshot of the effective part media.
// HeaderAt can distinguish a physically received Content-Type from a default.
func (p *MultipartPart) MediaType() MediaType {
	if p == nil {
		return MediaType{}
	}
	return snapshotMessageMedia(p.effectiveMedia())
}

func (p *MultipartPart) effectiveMedia() messageMediaType {
	if p.body != nil && len(p.body.value.media.major) != 0 {
		return p.body.value.media
	}
	for _, field := range p.headers {
		if text.CompareFold(field.name, []byte("Content-Type")) == 0 {
			if media, err := parseMultipartMediaType(field.value); err == nil {
				return media
			}
		}
	}
	if p.digestDefault() {
		return messageMediaType{major: []byte("message"), subtype: []byte("rfc822")}
	}
	return messageMediaType{major: []byte("text"), subtype: []byte("plain")}
}

func (p *MultipartPart) digestDefault() bool {
	if p.owner == nil {
		return p.detachedDigest
	}
	return text.CompareFold(p.owner.media.subtype, []byte("digest")) == 0
}

// HeaderCount returns the number of physical part fields.
func (p *MultipartPart) HeaderCount() int {
	if p == nil {
		return 0
	}
	return len(p.headers)
}

// HeaderAt returns a zero-based header without MIME default fields.
func (p *MultipartPart) HeaderAt(index int) (Header, bool) {
	if index < 0 || index >= p.HeaderCount() {
		return Header{}, false
	}
	return p.headers[index], true
}

// AppendHeader appends independently owned MIME name and value bytes.
// The header's original name is retained.
func (p *MultipartPart) AppendHeader(header Header) error {
	name, value := header.WireName(), header.Value()
	if !p.editable() || !validMultipartFieldName(name) || !validMultipartFieldValue(name, value) {
		return errors.New("invalid or read-only MIME part header")
	}
	p.headers = append(p.headers, Header{
		name: cloneURIBytes(name), value: cloneURIBytes(value), kind: messageHeaderGeneric,
	})
	return nil
}

// Clone detaches the part and its body, allowing it to be appended elsewhere.
func (p *MultipartPart) Clone() (*MultipartPart, error) { return p.cloneAtDepth(0, nil) }

func (p *MultipartPart) cloneAtDepth(depth int, memo multipartCloneMemo) (*MultipartPart, error) {
	if p == nil {
		return nil, nil
	}
	out := &MultipartPart{headers: slices.Clone(p.headers), detachedDigest: p.digestDefault()}
	for i, header := range out.headers {
		out.headers[i] = header.Clone()
	}
	if p.body != nil {
		body, err := p.body.value.cloneAtDepth(depth, memo)
		if err != nil {
			return nil, err
		}
		out.body = &Body{value: *body}
	}
	return out, nil
}
