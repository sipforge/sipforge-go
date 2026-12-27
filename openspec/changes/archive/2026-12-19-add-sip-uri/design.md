## Context

Roadmap 08 covers handoff `sip-uris` 1–13 and 16–24. The exact-slice, numeric-presence and counted-output Go decisions apply. The approved architecture places URI behavior in the standalone `sip` package. The private parser was developed independently of the public interface while the initial API was under review.

## Goals / Non-Goals

- Parse ordinary SIP and SIPS syntax with a model that supports ownership, context-specific rendering and protocol equality.
- Keep telephone, opaque and name-address forms in their owning changes and SIP header assembly in its own layer.

## Decisions for the internal parser

- Own the implementation in `sip/uri_parse.go`. Use `parseSIPURI(src []byte, fromTo bool) (*sipURI, error)` for the private parser. It reads a stable exact byte range without mutating it. Errors return no value. Store length-capped read-only borrows for unchanged bytes, and decoded storage only for transformed components. Use `internal/text` for one-pass percent decoding and checked decimal prefix conversion. Validate percent grammar before using the permissive byte decoder.
- An internal `sipURI` contains `secure bool`, `user, password uriComponent`, `host uriHost`, `port uint16`, `portPresent bool`, and ordered `parameters, headers []uriPair`. `uriComponent` has `raw, value []byte` so RFC equality or output can distinguish original escaped delimiters from literal bytes. Nil raw data represents an absent component. `uriHost` has `text []byte` without brackets and `ip netip.Addr` with invalid IP for a hostname. `uriPair` has `name, value uriComponent` and `hasValue bool`. A header always has its equals delimiter, even if its value is empty. An extension flag has no value delimiter. The ordered parameter slice contains both known and extension parameters, identified by decoded ASCII-folded name. Add derived `ttl uint8` and `ttlPresent bool` for checked numeric TTL. Keep explicit port presence internally for protocol use, while the utility's numeric port value and rendering treat zero as specified in the handoff.
- Recognize `sip` and `sips` case-insensitively. Locate the raw userinfo `@` before splitting host, parameters and URI headers. The SIP user grammar allows literal semicolon, question mark and slash. Reject component bytes outside the selected RFC 3261 alphabet unless they form a valid escape. Decode one pass and preserve plus signs. A parsed password may be explicitly empty when the colon was present.
- Parse the host and port separately from the counted suffix. IPv6 requires brackets and is validated by `netip` using the RFC 5954 grammar for ordinary unscoped URI literals. Preserve spelling. Apply RFC 5954 §4.1 to IPv4 and IPv6 literals. IPv4 decimal octets with leading zeros or values above 255 are rejected. Compare accepted numeric hosts by address bytes. Parse hostname labels using the RFC 3261 hostname grammar. Reject an empty host, unmatched brackets, unbracketed IPv6 and invalid port or TTL. Ports accept the decimal range 0–65535 and an explicit port requires digits. TTL accepts 0–255 when present. The standalone bare From or To profile rejects a trailing parameter or URI header suffix at the host-port boundary.
- URI grammar is defined by [RFC 3261 §§19.1.1 and 25.1](https://www.rfc-editor.org/rfc/rfc3261.html#section-19.1.1) and [RFC 5954 §4](https://www.rfc-editor.org/rfc/rfc5954.html#section-4). Use [RFC 3986 §2.1](https://www.rfc-editor.org/rfc/rfc3986.html#section-2.1) for percent octet spelling.

## Decisions for private value ownership and rendering

- `(*sipURI).clone() *sipURI` independently copies the host text, components and ordered parameter and header lists. Preserve raw percent spelling for protocol comparison. Assignment can use the same copy path with destination scheme selection once its public value contract is decided.
- Private `uriContext` values are `uriOther`, `uriRequest`, `uriFromTo`, `uriContact` and `uriRoute`. `(*sipURI).writeSIPURI(dst []byte, context uriContext, includeFromToPort bool) (int, error)` renders the utility table in handoff requirement 6. The From or To flag is local to the write. Port zero remains omitted.
- Private `uriProtocolField` values are `uriProtocolRequest`, `uriProtocolFromTo`, `uriProtocolRegistrationContact`, `uriProtocolRedirectionContact`, `uriProtocolDialogContact`, `uriProtocolRoute` and `uriProtocolRecordRoute`. `(*sipURI).writeProtocolSIPURI(dst []byte, field uriProtocolField) (int, error)` applies RFC 3261 Table 1 for the selected field, including the approved Contact distinctions. Reject repeated URI parameter names in protocol rendering and check the grammar of recognized parameters that survive field filtering. Preserve ordered extension parameters. For the field-permitted parameters, reject explicit UDP on SIPS and incompatible TTL combinations detectable from the URI, including numeric unicast or missing `maddr`. Check the selected transport and address separately in `(*sipURI).validateSIPURITransport(transport string, reliable bool, resolvedMaddr netip.Addr) error` when the selected transport and resolved address are known.
- Write only within the supplied destination. Return an error with no usable output when short, and write no sentinel. Preserve valid raw presented data spelling, including percent-encoded reserved characters, to avoid changing which bytes were literal in a rendered protocol URI. Known parameter names render in their canonical ASCII case. URI headers with empty values retain the equals delimiter.

## Decisions for private comparison

- `(*sipURI).matchSIPURI(other *sipURI, context uriContext, equalHeader uriHeaderEquality) bool` compares the approved utility fields. Compare scheme and decoded case-sensitive user information, compare a hostname with ASCII folding and IP literals by binary value, and compare the selected known fields. The From or To rendering port option does not affect matching. The utility ignores `lr`. A shared extension name requires the same folded value set regardless of order. An unshared extension does not prevent a match.
- `(*sipURI).matchProtocolSIPURI(other *sipURI, equalHeader uriHeaderEquality) bool` preserves explicit port presence and the protocol comparison of encoded reserved characters. Validate uniqueness of protocol URI parameters, compare known field presence and values, and compare shared extensions. Ignore an unshared extension, including a bare `lr` present in only one URI.
- Both private comparators match URI headers as unordered one-to-one pairs, with ASCII-insensitive names and a caller-supplied field comparator `type uriHeaderEquality func(name, left, right []byte) bool`. The callback receives decoded counted values and must implement the selected field's message grammar. A nil private callback compares decoded field values exactly. Repeated headers can require reassigning an already matched counterpart because SIP URI equivalence can be nontransitive. The public wrapper provides its default field comparison rule and can supply a caller-defined rule.

## Approved public API

The maintainer approved a separate concrete `sip.SIPURI` with parse options, construction, independent cloning, comparison and bounded writing. Utility and protocol modes have distinct options. The common URI model and additional URI forms are deferred to their owning changes.

```go
type SIPURI struct { /* private fields */ }
type SIPURIScheme string

const (
    SchemeSIP  SIPURIScheme = "sip"
    SchemeSIPS SIPURIScheme = "sips"
)

type SIPURIParseOptions struct { FromOrTo bool }
type SIPURIComponents struct {
    Scheme SIPURIScheme
    User, Password, Host []byte
    Port uint16
    HasPort bool
    Parameters []SIPURIParameter
    Headers []SIPURIHeader
}
type SIPURIParameter struct {
    Name, Value []byte
    HasValue bool
}
type SIPURIHeader struct { Name, Value []byte }

type SIPURIContext uint8      // SIPURIOther (zero), SIPURIRequest, SIPURIFromTo, SIPURIContact, SIPURIRoute
type SIPURIProtocolField uint8 // SIPURIUtility (zero), SIPURIProtocolRequest, SIPURIProtocolFromTo,
                             // SIPURIProtocolRegistrationContact, SIPURIProtocolRedirectionContact,
                             // SIPURIProtocolDialogContact, SIPURIProtocolRoute, SIPURIProtocolRecordRoute

type SIPURIWriteOptions struct {
    Context SIPURIContext
    ProtocolField SIPURIProtocolField
    IncludeFromToPort bool
}
type SIPURIMatchOptions struct {
    Context SIPURIContext
    Protocol bool
    HeaderEqual func(name, left, right []byte) bool
}

func ParseSIPURI(src []byte, options SIPURIParseOptions) (*SIPURI, error)
func NewSIPURI(components SIPURIComponents) (*SIPURI, error)
func (u *SIPURI) Components() SIPURIComponents
func (u *SIPURI) Parameter(name string) (value []byte, present bool)
func (u *SIPURI) TTL() (value uint8, present bool)
func (u *SIPURI) LooseRouting() bool
func (u *SIPURI) Clone() *SIPURI
func (u *SIPURI) SetScheme(scheme SIPURIScheme) error
func (u *SIPURI) AssignFrom(source *SIPURI) error
func (u *SIPURI) Match(other *SIPURI, options SIPURIMatchOptions) bool
func (u *SIPURI) WriteToBuffer(dst []byte, options SIPURIWriteOptions) (int, error)
func (u *SIPURI) ValidateTransport(transport string, reliable bool, resolvedMaddr netip.Addr) error
```

- A parse borrows exact counted input. Constructors and clones own their data. Assignment takes independent ownership of the copied components and preserves the receiver's scheme. Component snapshots own their data. `Parameter` returns the first matching decoded value as a length-capped read-only view. A bare parameter is distinguishable by present=true and nil value. A bare `lr` reports loose routing. The zero value is invalid. Concurrent reads require stable inputs. Mutation requires exclusive access and invalidates borrowed component views.
- A constructor accepts decoded user, password, parameter and header bytes and unbracketed host text. A nil user or password means absence. Preserve zero port explicitly with `HasPort` and reject a nonzero port without its presence bit. Parameter input carries its equals-delimiter status; header values, including empty ones, always have it. Escape constructed bytes under the relevant component grammar before parsing the resulting owned URI. Scope-bearing address text, missing hosts and malformed literals remain invalid for SIP URI construction.
- The write options' nonzero protocol field selects protocol rendering. Utility context and its optional From or To port setting apply with a zero protocol field. The protocol transport check accepts the selected transport's reliability and the actual resolved `maddr` as separate information, which supports the routing layer later.
- Match uses utility context when `Protocol` is false and protocol URI matching otherwise. Match header pairs independent of order with an optional pure field comparison callback. It receives decoded counted values and may be called repeatedly, including for URI-valued headers. The default compares Priority values without ASCII case and other values exactly. A caller selecting a different SIP header rule supplies it explicitly. Decode URI header names and compare them with ASCII folding. The typed header registry in change 13 owns compact alias canonicalization before field value comparison.
