package sip

import (
	"bytes"
	"errors"
	"fmt"
)

// Message represents one SIP request or response with ordered headers and an
// optional body. Treat returned byte slices as read-only. Do not copy a
// Message by value. Call Clone for an independent message. The zero value
// describes no message.
//
// Concurrent reads require stable source storage and concurrency-safe body
// hooks. Edits require exclusive access, including during cloning and encoding.
type Message struct {
	envelope messageEnvelope
	body     *messageBody
	readOnly bool

	routeRewrite *requestRouteState
	routeSecure  bool
}

// Parser parses a selected SIP frame. Its zero value uses the default parser
// configuration. Concurrent calls require separate scratch, stable inputs and
// concurrency-safe callbacks.
type Parser struct {
	diagnostic func(*ParseError)
	registry   HeaderRegistry
}

// ParserOptions configures a parser and its synchronous diagnostics.
type ParserOptions struct {
	// Diagnostic reports failures in wire order. It must support concurrent
	// calls if the parser is shared and must not reuse the active parse's scratch.
	Diagnostic func(*ParseError)
	// HeaderRegistry provides optional custom field parsers.
	HeaderRegistry *HeaderRegistry
}

// NewParser copies options into a parser with stable configuration.
func NewParser(options ParserOptions) *Parser {
	p := &Parser{diagnostic: options.Diagnostic}
	if options.HeaderRegistry != nil {
		p.registry = *options.HeaderRegistry
	}
	return p
}

func (p *Parser) headerRegistry() *HeaderRegistry {
	if p == nil || len(p.registry.entries) == 0 {
		return nil
	}
	return &p.registry
}

// Scratch holds reusable parsing metadata. Its zero value is ready to use.
// Each parse invalidates its previous result and borrowed views. Do not copy
// Scratch by value or reuse it while the result is in use.
type Scratch struct {
	message Message
	folded  []byte
}

// Parse reads exactly one selected SIP frame using the default parser. The
// message borrows src and manages its own parsing metadata. Keep src stable
// while using the message or its borrowed views. A malformed start line returns
// no message. Recoverable generic header errors leave the remaining rows intact.
func Parse(src []byte) (*Message, error) {
	var parser Parser
	return parser.Parse(src, nil)
}

// Parse reads one selected frame. If scratch is supplied, the result borrows
// both src and scratch. Finish using the result or clone it before reusing
// either. Passing nil scratch gives the result independent parsing metadata.
func (p *Parser) Parse(src []byte, scratch *Scratch) (*Message, error) {
	if scratch == nil {
		scratch = new(Scratch)
	}
	var report func(messageParseFailure)
	if p != nil && p.diagnostic != nil {
		report = func(f messageParseFailure) { p.diagnostic(f.public()) }
	}
	message := &scratch.message
	message.body = nil
	message.readOnly = false
	message.routeRewrite = nil
	message.routeSecure = false
	if failure := message.envelope.parseWithRegistry(src, &scratch.folded, p.headerRegistry(), report); failure != nil {
		if report != nil {
			report(*failure)
		}
		return nil, failure.public()
	}
	return message, nil
}

// ParseReadOnly parses a selected frame with the same borrowing rules as
// Parse and marks the result read-only. Edit an independent Clone instead.
// Reusing scratch for Parse invalidates this result and any borrowed views.
func (p *Parser) ParseReadOnly(src []byte, scratch *Scratch) (*Message, error) {
	message, err := p.Parse(src, scratch)
	if err != nil {
		return nil, err
	}
	message.readOnly = true
	return message, nil
}

// IsRequest reports whether the start line describes a request.
func (m *Message) IsRequest() bool {
	return m != nil && m.envelope.start.method != nil
}

// StatusCode returns the response status or zero for a request or nil message.
func (m *Message) StatusCode() int {
	if m == nil {
		return 0
	}
	return m.envelope.start.status
}

// ReadOnlyView borrows the current message and rejects edits through its
// message methods. Keep m, source storage and application state stable while
// using the view. Treat any nested values and slices as read-only and use
// Clone to make an independent editable copy. A nil or already read-only
// message is returned as-is.
func (m *Message) ReadOnlyView() *Message {
	if m == nil || m.readOnly {
		return m
	}
	view := *m
	view.readOnly = true
	return &view
}

// Clone makes an independent copy of the message, including any body and
// current edits. The copy survives reuse of the original input and scratch.
// An application body must supply a successful duplication hook.
func (m *Message) Clone() (*Message, error) {
	if !m.valid() {
		return nil, errors.New("cannot clone an invalid SIP message")
	}
	body, err := m.body.clone()
	if err != nil {
		return nil, err
	}
	return &Message{envelope: m.envelope.clone(), body: body, routeSecure: m.routeSecure}, nil
}

// RequiredCapacity returns a sufficient destination length for WriteToBuffer,
// including any temporary workspace. The bound applies until the message or a
// body size bound changes. This method never calls the body writer.
// A CapacityError distinguishes a missing bound from an overflow.
func (m *Message) RequiredCapacity() (int, error) {
	return m.requiredCapacity(nil)
}

// RequiredCapacityWithOptions sizes serialization for the selected header
// profile without calling an application writer.
func (m *Message) RequiredCapacityWithOptions(options HeaderWriteOptions) (int, error) {
	return m.requiredCapacity(&options)
}

func (m *Message) requiredCapacity(options *HeaderWriteOptions) (int, error) {
	if !m.valid() {
		return 0, errors.New("cannot size an invalid SIP message")
	}
	n, err := requiredMessageCapacityWithOptions(&m.envelope.start, m.envelope.rows, m.wireBody(), options)
	return n, publicMessageCapacityError(err)
}

// WriteToBuffer encodes the current message into dst. Keep dst separate from
// any source storage referenced by the message. On success, use only dst[:n].
// The count includes all body bytes. On error, discard any partial output.
// Insufficient destination space returns io.ErrShortBuffer.
// Accurate explicit Content-Type and Content-Length retain their received or
// supplied spelling. Use WriteToBufferWithOptions to select a naming profile.
// The message and any application body state must be stable during the call.
func (m *Message) WriteToBuffer(dst []byte) (int, error) {
	return m.writeToBuffer(dst, nil)
}

// WriteToBufferWithOptions writes a message under the selected header profile.
// The count, bounds and storage rules are those of WriteToBuffer.
func (m *Message) WriteToBufferWithOptions(dst []byte, options HeaderWriteOptions) (int, error) {
	return m.writeToBuffer(dst, &options)
}

func (m *Message) writeToBuffer(dst []byte, options *HeaderWriteOptions) (int, error) {
	if !m.valid() {
		return 0, errors.New("cannot write an invalid SIP message")
	}
	n, err := writeMessageEnvelopeWithOptions(dst, &m.envelope.start, m.envelope.rows, m.wireBody(), options)
	return n, publicMessageCapacityError(err)
}

func (m *Message) wireBody() messageWireBody {
	if m.body == nil {
		return messageWireBody{media: m.envelope.media, content: m.envelope.payload}
	}
	body := messageWireBody{media: m.body.media, content: m.body.content, multipart: m.body.multipart}
	if app := m.body.application; app != nil {
		body.write = app.write
		body.maxBytes = app.maxBytes
		body.hasMaxBytes = app.hasMaxBytes
	}
	return body
}

func (m *Message) valid() bool {
	return m.IsRequest() || m.StatusCode() != 0
}

func (m *Message) checkEditable() error {
	if !m.valid() {
		return errors.New("cannot edit an invalid SIP message")
	}
	if m.readOnly {
		return errors.New("cannot edit a read-only SIP message")
	}
	return nil
}

type messageBody struct {
	media       messageMediaType
	content     []byte
	application *messageApplicationBody
	multipart   *Multipart
}

type messageApplicationBody struct {
	write       func([]byte) (int, error)
	duplicate   func() (messageApplicationBody, error)
	maxBytes    int
	hasMaxBytes bool
}

func (b *messageBody) clone() (*messageBody, error) {
	return b.cloneAtDepth(0, nil)
}

func (b *messageBody) cloneAtDepth(depth int, memo multipartCloneMemo) (*messageBody, error) {
	if b == nil {
		return nil, nil
	}
	if b.multipart != nil {
		cloned, err := b.multipart.cloneAtDepth(depth, memo)
		if err != nil {
			return nil, err
		}
		return &messageBody{media: cloned.media, content: cloned.raw, multipart: cloned}, nil
	}
	clone := &messageBody{media: b.media.clone(), content: bytes.Clone(b.content)}
	if b.application == nil {
		return clone, nil
	}
	if b.application.duplicate == nil {
		return nil, errors.New("SIP application body has no duplication hook")
	}
	application, err := b.application.duplicate()
	if err != nil {
		return nil, fmt.Errorf("duplicate SIP application body: %w", err)
	}
	if application.write == nil || (application.hasMaxBytes && application.maxBytes < 0) {
		return nil, errors.New("SIP application body duplication returned an invalid writer")
	}
	clone.application = &application
	return clone, nil
}
