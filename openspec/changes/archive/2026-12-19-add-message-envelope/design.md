# Design

## Context

The approved [standalone message architecture](../../../docs/architecture.md#standalone-package-sip) and [ownership decision](../../../docs/adr/0001-shared-buffers.md) apply to the envelope. The input is the selected message extent. Parsing uses exactly its bytes through the body. Framing validates and selects that extent in change 11. Changes 12 and 13 supply typed routing and entity fields. Consult [RFC 3261 sections 7 and 25.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-7) and the approved [Go adaptations](../../../docs/go-requirements.md#buffers-and-scanners).

## Private design

- Scan physical CRLF lines once in order, validate the start line and advance by the complete logical header extent including its continuations. Borrow names and ordinary values from immutable input. For folded rows use one space per continuation across adjacent separator whitespace and store the transformed value in scratch. Store the normalized header index independently from the body. Treat malformed generic row syntax as recoverable. An absent CRLF envelope separator is fatal. Diagnostic coordinates are one-based and a diagnostic never needs to hold a full invalid row.
- Store a method as a validated token with the six distinct RFC 3261 identities. Borrow parsed tokens and reasons. Retain the supplied reason after horizontal separator whitespace and use the standard SIP status map for default lookup. Reason validation rejects embedded line endings and invalid control bytes, and retains legitimate UTF-8. Standalone status parsing accepts the counted end or one terminal CRLF.
- Use a private `messageStartLine` with `method []byte`, `status int`, `reason []byte`, and inline SIP target storage plus alternate URI storage. `parseMessageStartLine(src []byte, dst *messageStartLine) error` accepts one line without CRLF. `parseMessageStatusLine(src []byte) (int, []byte, error)` parses the status line text. `targetURI() uriValue` exposes the private value for writing or snapshotting. `validMessageToken(src []byte) bool` shares the token grammar with header values and method construction. `defaultMessageReason(status int) string` implements the SIP lookup. Use private errors to distinguish status value failures from syntax.
- Validate bare targets using the existing URI grammar, including the absolute-URI syntax for opaque targets. Factor the existing SIP parser's return-by-value core so the message can store a basic SIP target inline while the existing URI API still returns a pointer. This avoids a separate allocation on the common scratch path and reuses the established grammar. Deep-copy request target state on message construction and clone. The public request target accessor returns an independent snapshot because `sip.URI` can be edited directly.
- Store generic rows as compact metadata with a primary name, value and kind. Preserve the source name as the primary name for generic rows. Match either requested name using the ASCII comparison in `internal/text`. Classify Content-Type/c and Content-Length/l as known entity row kinds for envelope behavior. Full typed entity codecs and custom name registration remain with 13. Store parsed Content-Type media spans, including the order of its parameters. A parsed empty body remains absent even when explicit metadata is present.
- Keep `Message` and row/normalization storage in caller scratch for its parse path. A separate scratch owns separate message metadata. Clear reused references and document invalidation on every parse attempt. The cheap ordinary path appends row metadata into warmed scratch and retains exact capped spans. Use `bytes.Clone` for changed headers and independent body fields without copying the rest of the input.
- Write using shared checked capacity arithmetic and counted buffer operations. Include body metadata, maximum decimal width for the length field and any application writer workspace in the bound. The encoder writes a built-in body once. An application writer gets a bounded slice and at most one call. Reserve space for its length digits, validate the returned count against the slice and declared bound, and compact the reserved gap according to the final count. If explicit Content-Length is supplied the reported count must equal it. Compare explicit and provided media before emitting a nonempty entity. Recognize long and compact metadata names as the same field and emit a single occurrence of each. Preserve explicit metadata spelling for consistent values. An unknown bound fails `RequiredCapacity` with a distinct error but allows the same one-call write path into existing storage.
- Private serialization takes a `*messageStartLine`, ordered `[]messageHeader` and `messageWireBody` with its media, counted content or writer and optional maximum. `requiredMessageCapacity` and `writeMessageEnvelope` share metadata assessment. Built-in bodies use the known count directly. The generated length field for application output uses bounded temporary workspace and compaction. Only the returned prefix is the encoded message. The temporary area must stay within the caller's destination.
- The structural media parser retains repeated parameters in order. The protocol writer checks name uniqueness under RFC 3261 section 7.3.1 for both explicit Content-Type and generated media. It also checks for missing media when an explicit positive Content-Length already establishes a nonempty application body.
- The main risk is aliasing on scratch reuse and edits. Acceptance tests assert source and sibling stability, stable guards and independent clones. Body hooks can be stateful. The codec never probes or retries them. No dependency or migration is required.

## Public API

The existing architecture specifies `Parse`, `(*Parser).Parse`, `(*Message).Clone`, `RequiredCapacity` and `WriteToBuffer`. The following accessors, constructors, editing methods and standalone operations use the maintainer's delegated API discretion within the approved scope.

```go
type Message struct { /* private fields */ }
type Scratch struct { /* private fields */ }
type Parser struct { /* private fields */ }
type ParserOptions struct { Diagnostic func(*ParseError) }
type ParseError struct {
    Kind ParseErrorKind
    Section ParseSection
    Line, Column int
    Header string
    Cause error
}
type ParseErrorKind uint8 // syntax, invalid value
type ParseSection uint8   // request line, status line, header, envelope
type CapacityError struct { Kind CapacityErrorKind }
type CapacityErrorKind uint8 // size unavailable, overflow

func NewParser(options ParserOptions) *Parser
func NewRequest(method Method, target *URI) (*Message, error)
func NewResponse(status int, reason []byte) (*Message, error)
func ParseStatusLine(src []byte) (status int, reason []byte, err error)
func DefaultReasonPhrase(status int) string

type Method struct { /* private fields */ }
type MethodKind uint8 // invalid, INVITE, ACK, OPTIONS, BYE, CANCEL, REGISTER, extension
func NewMethod(token []byte) (Method, error)
func BorrowMethod(token []byte) (Method, error)
func (m Method) Kind() MethodKind
func (m Method) Token() []byte
func (m Method) Equal(other Method) bool
func (m Method) Clone() Method

func (m *Message) IsRequest() bool
func (m *Message) Method() Method
func (m *Message) RequestURI() *URI
func (m *Message) StatusCode() int
func (m *Message) ReasonPhrase() []byte

type Header struct { /* private fields */ }
type HeaderType uint8 // invalid, generic, Content-Type, Content-Length
func NewGenericHeader(name, value []byte) (Header, error)
func BorrowGenericHeader(name, value []byte) (Header, error)
func NewGenericUintHeader(name []byte, value uint64) (Header, error)
func NewGenericListHeader(name []byte, values [][]byte) (Header, error)
func ParseHeaderValue(name, src []byte) (header Header, consumed int, err error)
func (h Header) Name() []byte
func (h Header) Value() []byte
func (h Header) Type() HeaderType
func (h Header) Clone() Header

func (m *Message) HeaderCount() int
func (m *Message) HeaderAt(index int) (Header, bool)
func (m *Message) FindHeaderByType(kind HeaderType, start int) (int, Header, bool)
func (m *Message) FindHeaderByName(name, alternate []byte, start int) (int, Header, bool)
func (m *Message) AppendHeader(header Header) error
func (m *Message) ReplaceHeader(index int, header Header) error
func (m *Message) RemoveHeaderByType(kind HeaderType, start int) (Header, bool, error)

type MediaType struct {
    Type, Subtype []byte
    Parameters []MediaParameter
}
type MediaParameter struct { Name, Value []byte }
type Body struct { /* private fields */ }
type ApplicationBody struct {
    Write func(dst []byte) (int, error)
    Duplicate func() (ApplicationBody, error)
    MaxBytes int
    HasMaxBytes bool
}

func NewBody(media MediaType, content []byte) (*Body, error)
func NewApplicationBody(media MediaType, application ApplicationBody) (*Body, error)
func (b *Body) Bytes() []byte
func (b *Body) MediaType() MediaType
func (b *Body) Clone() (*Body, error)
func (m *Message) Body() *Body
func (m *Message) SetBody(body *Body) error
```

- Standalone constructors capture caller data. `BorrowMethod`, `BorrowGenericHeader` and the read accessors provide counted, read-only views. Value assignment supplies the shallow generic header copy. `Clone` is the deep copy. `RequestURI` and `Body.MediaType` provide independent snapshots. Headers and built-in bodies have private state. A message edit captures the new header by value and bytes. `SetBody` accepts an immutable body. The caller keeps application state stable during operations and provides concurrency-safe hooks for concurrent readers.
- An empty `reason` passed to `NewResponse` represents an explicitly empty reason. Callers may separately use `DefaultReasonPhrase`. Header search uses zero as the start of the row list, a zero-based inclusive position otherwise, and a nil alternate if it is absent. `RemoveHeaderByType` reports the row and whether it matched.
- A zero-value parser uses default settings. A new parser copies its configuration. The optional diagnostic callback is synchronous per parse, runs in encounter order and must be safe for concurrent calls sharing a parser. A scratch is exclusive to a parse and its result. Line and column zero indicate unavailable coordinates. No diagnostic is emitted when no callback is supplied; fatal failure still returns an error.
- A body callback receives a counted writable slice and returns its successful byte count. `Duplicate` returns independent application state and hooks. A missing duplication callback causes clone failure. The write error for an unknown capacity, overflow and `io.ErrShortBuffer` remain distinguishable. Use typed capacity errors for the distinctions absent from the standard library.
