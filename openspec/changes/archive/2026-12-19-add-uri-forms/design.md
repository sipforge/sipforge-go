## Context

Roadmap 09 covers handoff `sip-uris` 2 (non-SIP URI forms), 14 and 25–42. Change 08 accepted SIP/SIPS parsing, ownership and protocol/utility modes. The enclosing SIP header grammar in requirement 15 remains in change 12. Counted storage replaces the source terminator and allocation provider.

## Telephone values

- Private `telephoneURI` contains `number []byte`, `extension, isub, context uriComponent` and `parameters []uriPair` for ordered extensions. `parseTelephoneURI(body []byte) (*telephoneURI, error)` takes the span after `tel:`. It uses exact slices, retains the original number spelling and caps component borrows. Apply RFC 3966 §3 for global/local numbers, numeric and domain context, recognized values and parameter names. Require one context for a local number, reject repeated names and simultaneous `ext` and `isub`. Keep unknown mandatory extensions inspectable from the utility parser, and reject them for standard use.
- `(*telephoneURI).clone() *telephoneURI` owns its subscriber, raw/decoded component storage and parameter list. `(*telephoneURI).match(other *telephoneURI) bool` compares the number, extension and numeric context ignoring visual separators and ASCII case, including a significant leading plus. Domain contexts use ASCII host case folding. ISDN subaddresses preserve separator identity. Require matching extension parameter names and values across the whole set regardless of order. `compareTelephoneNumber(left, right []byte) int` uses that normalization and returns the ordering sign.
- `(*telephoneURI).write(dst []byte, protocol bool) (int, error)` emits lowercase `tel:`, the retained number, `ext` or `isub`, then `phone-context` if present. Utility writing retains extension order. Protocol writing validates standard use and sorts other parameters lexically by ASCII-folded name on independent metadata. Preserve counted output and bare flags. Escape bytes under RFC 3966 component rules, including reserved plus, question mark, equals and semicolon in generic values. Numeric `phone-context` retains its leading plus delimiter. Use the existing counted URI writer, with zero and a short-buffer error on insufficient storage.
- `constructTelephoneURI(number, extension, isub, context []byte, extensions []uriPair) (*telephoneURI, error)` constructs an independent standard value from decoded components. The optional recognized spans are absent when empty. Extension pairs supply decoded name/value and delimiter presence. Check separate lexical fields before building, reject reserved recognized names within the extension list and reject unknown mandatory names. Escape values and sort extensions without changing caller order.
- The TEL requirements distinguish ordered utility output from standard emission and reject unknown mandatory parameters for use, consistent with [RFC 3966 §§3–5.4](https://www.rfc-editor.org/rfc/rfc3966.html#section-3).

## Fallback and wrapped values

- An internal `uriValue` stores exactly one of SIP/SIPS, telephone, opaque or name-address. A `nameAddressValue` stores the counted raw display bytes and a child `*uriValue`. `parseURIValue(src []byte, fromTo, forceNameAddress bool) (*uriValue, error)` uses the existing SIP parser or the TEL parser when the corresponding scheme is recognized. Syntax errors in known schemes do not fall back to opaque. Otherwise validate the URI scheme token and retain original scheme and all nonempty content after the first colon. Preserve raw escapes, punctuation and utility fragment spelling. Reject raw whitespace and control bytes.
- Parse one explicit angle-bracketed wrapper. Treat only angle brackets outside quoted display text as wrapper syntax. For quoted names retain raw interior spelling including quoted pairs and require valid UTF-8 for non-ASCII text. For unquoted names trim surrounding spaces and tabs and keep the original interior. The child span is a bare URI with ordinary URI parameter parsing even in the outer From or To profile. Reject nested or unmatched wrappers, incomplete quoted names, empty child spans and text after closing other than horizontal whitespace. In the bare From or To profile reject TEL parameter suffixes and keep semicolons in opaque content. Force-wrap only a bare valid value.
- `scheme() string` returns the child scheme for a wrapper. `underlying() *uriValue` returns the immediate child or the original bare value. An empty wrapper's child and underlying value are nil. `clone() *uriValue` deep-copies all supported kinds including the wrapper display and child. `newNameAddressValue() *uriValue` creates an empty wrapper. `setNameAddress(display []byte, child *uriValue) error` validates the raw inside of a quoted display name and deep-copies a valid bare child. `assignNameAddress(source *uriValue) error` independently copies a populated wrapper into a name-address receiver.
- `write(dst []byte, options SIPURIWriteOptions) (int, error)` delegates SIP/SIPS to the approved writer and TEL to its utility or protocol writer. Opaque utility output is the stored spelling. Protocol output checks generic authority, path, query and escape syntax and rejects raw fragments, outside the absolute-URI production in [RFC 3986 §4.3](https://www.rfc-editor.org/rfc/rfc3986.html#section-4.3). Write only the child for Request-URI. In other contexts enclose the child in brackets and put the raw display in double quotes with one space when nonempty. If display was parsed unquoted, its allowed token and horizontal spacing bytes can be quoted directly. Header callers apply [RFC 8217](https://www.rfc-editor.org/rfc/rfc8217.html) when deciding if a bare URI requires brackets.
- `match(other *uriValue, options SIPURIMatchOptions) bool` compares only equal kinds. Keep the approved SIP comparison. TEL uses its component equality across contexts. Opaque utility compares scheme and all content with ASCII folding, with raw spelling significant apart from case. For protocol opaque values compare the case-insensitive scheme and exact content because the library does not supply a scheme-specific equality rule. Wrappers compare display bytes exactly and then compare their child in the same context. A bare and wrapped value differ.

## Approved public API

The maintainer approved a separate concrete `sip.URI` result for `ParseURI`. `sip.SIPURI` retains its existing public API. The common type reuses the approved write and comparison context options.

```go
type URI struct { /* private fields */ }
type URIKind uint8 // URIInvalid, URISIP, URITelephone, URIOpaque, URINameAddress
type URIParseOptions struct { FromOrTo, ForceNameAddress bool }

type TelephoneURIComponents struct {
    Number, Extension, ISDNSubaddress, PhoneContext []byte
    Parameters []URIParameter
}
type URIParameter struct {
    Name, Value []byte
    HasValue bool
}

func ParseURI(src []byte, options URIParseOptions) (*URI, error)
func NewTelephoneURI(components TelephoneURIComponents) (*URI, error)
func NewNameAddress() *URI
func CompareTelephoneNumbers(left, right []byte) int

func (u *URI) Kind() URIKind
func (u *URI) Scheme() string
func (u *URI) Underlying() *URI
func (u *URI) AsSIPURI() (*SIPURI, bool)
func (u *URI) TelephoneComponents() (TelephoneURIComponents, bool)
func (u *URI) OpaqueContent() ([]byte, bool)
func (u *URI) DisplayName() ([]byte, bool)
func (u *URI) SetNameAddress(display []byte, child *URI) error
func (u *URI) AssignFrom(source *URI) error
func (u *URI) Clone() *URI
func (u *URI) Match(other *URI, options SIPURIMatchOptions) bool
func (u *URI) WriteToBuffer(dst []byte, options SIPURIWriteOptions) (int, error)
```

- Kinds identify SIP/SIPS, TEL, opaque, or a name-address wrapper. The null kind is invalid. The wrapper's `Underlying` returns the identical child; bare `Underlying` returns the identical receiver. An empty wrapper's child and scheme are absent. `AsSIPURI` accesses a bare SIP/SIPS value without copying.
- Parse results borrow the original counted storage. Telephone component snapshots own their data. Display and opaque accessors return length-capped read-only views. Cloning and name-address assignment own independent data. Mutations require exclusive access.
- `NewTelephoneURI` constructs from decoded components and validates RFC 3966 standard use. The constructor uses standard parameter order. Utility output of parsed URI values continues to preserve their extension order. An empty recognized component is absent when constructing.
- `NewNameAddress` constructs an empty wrapper. `SetNameAddress` takes the raw inside of a quoted display name, validates it and independently copies the display and a valid bare child. Nested wrappers are invalid. `AssignFrom` copies a populated wrapper into a name-address receiver.
- Protocol write options select standard TEL rendering and exclude opaque fragments. For name-address, a Request-URI context writes only the child. Utility matches retain display spelling, TEL component rules and opaque ASCII-folded content. Protocol opaque comparison uses exact content because the library has no scheme-specific comparison rule.
