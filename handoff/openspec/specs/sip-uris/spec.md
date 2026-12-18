# sip-uris Specification

## Purpose

Define the public operations for parsing, cloning, rendering, and comparing SIP, SIPS, telephone, and opaque URIs and name-address wrappers.

## Requirements

### Requirement: Counted URI parse input

The URI parser SHALL accept a readable counted input with a zero byte at the count and a live allocation context. The terminator SHALL be outside the parsed value. The parse result MAY borrow component bytes from the input. Callers MUST keep the allocation and input storage live and the input bytes stable while using the result.

#### Scenario: Parse a terminated counted value

- **GIVEN** a live allocation context and the bytes `sip:a@example.net` followed by a zero byte
- **WHEN** the caller parses the input with a count of 17 and keeps its storage live and stable
- **THEN** the result SHALL expose user `a` and host `example.net`

### Requirement: Independent URI clones

Cloning a supported URI or name-address SHALL preserve its kind and observable value for the destination allocation lifetime, independently of the original input and source allocation.

#### Scenario: Use a clone after releasing its source

- **GIVEN** a parsed SIPS, telephone, opaque, or name-address value and a separate live destination allocation context
- **WHEN** the caller clones the value, overwrites the original input, and releases the source allocation
- **THEN** the clone SHALL retain the original kind, scheme, component values, and rendering in the same context
- **AND** a name-address clone SHALL retain its display name and enclosed URI

### Requirement: SIP URI components

For ordinary SIP and SIPS addresses within the syntax of RFC 3261 §§19.1.1 and 25.1 and RFC 5954 §4.1, the parser SHALL expose the scheme, optional user and password, host, optional port, URI parameters, and URI headers. The scheme SHALL be recognized without regard to ASCII case and exposed as `sip` or `sips`. The host SHALL retain its spelling, with IPv6 enclosing brackets treated as URI syntax.

#### Scenario: Address with user information and explicit port

- **WHEN** the caller parses `SiPs:Alice:secret@Example.NET:5061`
- **THEN** the scheme SHALL be `sips`, the user `Alice`, the password `secret`, the host `Example.NET`, and the numeric port 5061

#### Scenario: Address with a bracketed IPv6 host

- **WHEN** the caller parses `sip:[2001:DB8::1]:5070`
- **THEN** the host SHALL be `2001:DB8::1` and the numeric port SHALL be 5070
- **AND** rendering in an Other context SHALL enclose the IPv6 host in brackets

#### Scenario: User information with URI punctuation

- **WHEN** the caller parses `sip:a;b?c/d@host.example;transport=tcp?subject=x`
- **THEN** the user SHALL be `a;b?c/d`
- **AND** the transport parameter SHALL be `tcp` and the URI header `subject` SHALL have value `x`

### Requirement: SIP URI percent-encoded components

The parser SHALL decode valid percent escapes once in SIP user information, parameter names and values, and URI header names and values where that syntax permits escapes. Rendering SHALL escape data bytes when the URI component grammar requires escaping. A literal plus in a component that permits it SHALL represent a plus byte.

#### Scenario: Escaped delimiters and literal plus

- **WHEN** the caller parses `sip:al%40ice+tag@example.net;x=%3B?subject=a%26b%3Dc`
- **THEN** the user SHALL be `al@ice+tag`, parameter `x` SHALL have value `;`, and URI header `subject` SHALL have value `a&b=c`
- **AND** rendering in the Other context and reparsing SHALL recover those same component values

#### Scenario: Percent escape is decoded once

- **WHEN** the caller parses `sip:a%2540@example.net`
- **THEN** the user SHALL be `a%40`

#### Scenario: Parse and render a password containing an escaped colon

- **GIVEN** a live, stable input buffer with `sip:a:p%3Ass@example.net`
- **WHEN** the caller parses the URI and renders the result in Other
- **THEN** the parsed password SHALL be `p:ss`
- **AND** the rendered password SHALL encode the colon as a percent escape

### Requirement: Recognized SIP URI parameters

The parser SHALL recognize `transport`, `user`, `method`, `maddr`, `ttl`, and `lr` by ASCII case-insensitive name after valid percent decoding. It SHALL expose `maddr` separately from the URI host and expose a bare `lr` as the presence of the loose-routing flag. It SHALL retain extension parameters in input order and expose a bare extension with an empty value. URI headers following `?` and separated by `&` SHALL be available separately, including empty values.

#### Scenario: Recognized parameters and separate URI header

- **WHEN** the caller parses `sip:555@example.net;transport=udp;user=phone;method=OPTIONS;maddr=224.0.1.75;ttl=255;lr;x=blue?subject=demo`
- **THEN** the URI host SHALL be `example.net`
- **AND** the recognized parameter values SHALL be `udp`, `phone`, `OPTIONS`, `224.0.1.75`, and numeric 255, respectively, with the loose-routing flag present
- **AND** the extension parameter `x` SHALL have value `blue` and the URI header `subject` SHALL have value `demo`

#### Scenario: Decode names and distinguish extension flags from URI headers

- **WHEN** the caller parses `sip:a@example.net;%74RANSPORT=TCP;x;y=b?subject=&priority=urgent`
- **THEN** the recognized transport SHALL be `TCP` and the ordered extension list SHALL contain `x` with an empty value followed by `y` with value `b`
- **AND** the URI header list SHALL contain `subject` with an empty value and `priority` with value `urgent`

### Requirement: SIP URI rendering by operation context

The SIP and SIPS renderer SHALL retain the scheme and host, optional user information, `user` parameter, and extension parameters across its contexts. It SHALL include the following additional components when present, subject to the From or To port setting, which is disabled by default. Route and Record-Route share a rendering context.

#### Scenario: Render the same populated URI in each context

- **GIVEN** a SIP URI with an explicit positive port, `transport`, `maddr`, `ttl`, `lr`, `method`, and URI headers
- **WHEN** the caller renders the URI in each context with From or To port output disabled
- **THEN** the additional components emitted SHALL be as follows

  | Context | Additional emitted components |
  | --- | --- |
  | Request-URI | Port, `transport`, `maddr`, `ttl`, `lr` |
  | From or To | None |
  | Contact | Port, `transport`, `maddr`, `ttl`, URI headers |
  | Route or Record-Route | Port, `transport`, `maddr`, `lr` |
  | Other | Port, `transport`, `maddr`, `ttl`, `lr`, `method`, URI headers |

#### Scenario: Render extension flags and multiple nonempty URI headers

- **GIVEN** a parsed `sip:a@example.net;x;y=b?subject=demo&priority=urgent`
- **WHEN** the caller renders it in Other
- **THEN** the extensions SHALL appear as `;x;y=b` and the URI headers as `?subject=demo&priority=urgent`

### Requirement: Configurable From or To port rendering

When the runtime setting for From or To port output is enabled, the SIP URI renderer SHALL include an explicit positive port in that context. The setting SHALL govern rendering independently of URI comparison.

#### Scenario: Change From or To port output

- **GIVEN** `sip:a@example.net:5070;transport=tcp` and `sip:a@example.net:5080`
- **WHEN** the caller enables From or To port output and renders the first URI in that context
- **THEN** the result SHALL be `sip:a@example.net:5070`
- **AND** the comparison of the two URIs in the From or To context SHALL still match

### Requirement: Standards syntax for empty SIP URI headers

When emitting a URI for SIP protocol use, a URI header with an empty value SHALL include the `=` delimiter required by RFC 3261 §25.1.

#### Scenario: Render a URI header with an empty value

- **GIVEN** a URI header named `subject` with an empty value
- **WHEN** a SIP URI containing that header is emitted as a protocol URI in an occurrence that permits URI headers
- **THEN** the header SHALL appear as `subject=`

### Requirement: Permitted SIP URI components in SIP fields

SIP URI use in a protocol field SHALL follow RFC 3261 §19.1 Table 1 for that field. In particular, registration or redirection Contact permits port, `transport`, `maddr`, `ttl`, and URI headers among the context-dependent components. Dialog Contact permits port, `transport`, `maddr`, and `lr`, as do Route and Record-Route.

#### Scenario: Check permitted Contact components by use

- **WHEN** an explicit `lr` parameter and an explicit URI header are considered separately for registration, redirection, and dialog Contact use
- **THEN** `lr` SHALL be permitted only for dialog Contact among those uses
- **AND** the URI header SHALL be permitted only for registration or redirection Contact among those uses

### Requirement: Protocol use of SIP URI transport and TTL

Under RFC 3261 §19.1.1, a transport selected for a SIPS URI SHALL be reliable. When a SIP URI `ttl` parameter is used, the transport SHALL be UDP and `maddr` SHALL identify a multicast address. These conditions govern protocol use of parsed values.

#### Scenario: Apply TTL and transport restrictions

- **WHEN** an application evaluates a SIP URI with a `ttl` for protocol use
- **THEN** it SHALL use that parameter only with UDP and a multicast `maddr`
- **AND** a SIPS URI SHALL require a reliable transport for protocol use

### Requirement: SIP URI identity comparison

SIP URI comparison SHALL distinguish `sip` from `sips` and compare user and password with case sensitivity. A present nonempty user or password SHALL differ from an absent one. Host names SHALL be compared without regard to ASCII case. A host name and a numeric IP literal SHALL differ.

#### Scenario: Compare address identities

- **GIVEN** `sip:Alice:Secret@Example.NET`
- **WHEN** the caller compares it to `sip:Alice:Secret@example.net`
- **THEN** the pair SHALL match
- **AND** replacing the scheme with `sips`, user with `alice`, or password with `secret` SHALL prevent a match
- **AND** removing the password or removing both user and password SHALL prevent a match

### Requirement: Standards comparison of SIP URI IP literals

When comparing SIP URIs under the protocol equality rules of RFC 3261 §19.1.4 and RFC 5954 §4.2, IP literals SHALL match by binary address value.

#### Scenario: Compare equivalent IPv6 spellings under the protocol rules

- **WHEN** the caller compares `sip:a@[2001:db8::1]` and `sip:a@[2001:0db8:0:0:0:0:0:1]`
- **THEN** the pair SHALL match

### Requirement: SIP URI header comparison

When SIP URI headers participate in comparison, each header SHALL have a counterpart regardless of order. Under RFC 3261 §19.1.4, value comparison SHALL follow the applicable rules of each header field.

#### Scenario: Reorder headers or change a value

- **GIVEN** `sip:a@example.net?subject=demo&priority=urgent`
- **WHEN** the caller compares it with `sip:a@example.net?Priority=urgent&Subject=demo` in the Other context
- **THEN** the pair SHALL match
- **AND** replacing the subject value with `different` SHALL prevent a match

### Requirement: Standard telephone URI usage

Telephone URI use SHALL follow RFC 3966 §§3–5.4. A local number MUST have a `phone-context`. At most one of `ext` and `isub` SHALL be present. Standard parameter order is `ext` or `isub` when present, then `phone-context` when present, then other parameters in lexical order. A recipient SHALL treat a URI with an unknown mandatory `m-` parameter as unusable.

#### Scenario: Local number scoped by a domain

- **WHEN** a caller constructs a standard URI for local number `555-0123` with extension `42` in context `example.net`
- **THEN** `tel:555-0123;ext=42;phone-context=example.net` SHALL be the form with those components in their required order

### Requirement: Name-address syntax for enclosing SIP fields

For a SIP field offering both address forms, a URI containing a literal comma, semicolon, or question mark SHALL appear in angle brackets under RFC 8217 §§3–4. URI parameters SHALL remain inside the brackets and parameters of the enclosing field SHALL follow the closing bracket.

#### Scenario: Distinguish URI and enclosing From parameters

- **WHEN** a From field includes `sip:a@example.net;user=phone` and field parameter `tag=abc`
- **THEN** the URI SHALL appear as `<sip:a@example.net;user=phone>` and `;tag=abc` SHALL follow the closing bracket

### Requirement: Standalone SIP URI parse failures

In the default standalone profile, the parser SHALL return no URI on ordinary syntax failure and SHALL leave the input unchanged. A failure SHALL expose no partial URI and SHALL leave earlier successful results in the same live allocation usable.

#### Scenario: Ignore bytes beyond the counted terminator

- **GIVEN** `sip:a@example.net` followed by a zero byte and unrelated bytes after that terminator
- **WHEN** the caller parses with a count of 17
- **THEN** the URI SHALL parse successfully and its host SHALL be `example.net`

#### Scenario: Reject invalid standalone SIP URI input

- **GIVEN** a previously parsed `sip:a@example.net` still in use
- **WHEN** the caller separately parses `sip:a@`, `sip:example.net:`, `sip:2001:db8::1`, `sip:[2001:db8::1`, or `sip:a@example.net unexpected` using the same live allocation
- **THEN** each attempt SHALL return no URI and leave the input unchanged
- **AND** the previously parsed URI SHALL remain usable

#### Scenario: Parse an empty standalone byte range

- **WHEN** the caller supplies a zero-length URI with a zero byte at the count
- **THEN** the parser SHALL return no URI

### Requirement: SIP URI numeric port and TTL representation

The parser SHALL expose an absent port or explicit `:0` as zero, accept positive decimal ports through 65535, and reject `:65536`. It SHALL expose a present TTL as a decimal integer from 0 to 255 and an absent TTL as minus one. Rendering SHALL omit port zero and absent TTLs, and use decimal notation for positive ports and present TTLs when allowed by context.

#### Scenario: Represent absent numeric components

- **WHEN** the caller parses `sip:a@example.net`
- **THEN** the port SHALL be zero and the TTL SHALL be minus one
- **AND** rendering in Other SHALL emit neither component

#### Scenario: Parse and render port zero

- **WHEN** the caller parses `sip:a@example.net:0` and renders it in Other
- **THEN** the utility port value SHALL be zero and the rendered URI SHALL omit the port

#### Scenario: Parse numeric boundaries

- **WHEN** the caller parses `sip:example.net:65535;ttl=255` and `sip:example.net:1;ttl=0`
- **THEN** the first SHALL expose port 65535 and TTL 255, and the second SHALL expose port 1 and TTL 0
- **AND** parsing `sip:example.net:65536` SHALL return no URI

### Requirement: From or To standalone parsing convention

In the standalone From or To parse profile, the parser SHALL accept an ordinary bare SIP address with no suffix. It SHALL return no URI for the tested bare forms with a trailing transport parameter or subject URI header.

#### Scenario: Parse bare values in the From or To profile

- **WHEN** the caller parses `sip:a@example.net`, `sip:a@example.net;transport=tcp`, and `sip:a@example.net?subject=Hi` with the From or To parsing option
- **THEN** the first SHALL produce a SIP URI and the second and third SHALL return no URI

### Requirement: SIP URI comparison by operation context

The SIP utility comparator SHALL compare URI identity, extension parameters, and URI headers in every context under their respective rules. A difference in the presence or compared value of the `user` parameter or a known field selected by the context SHALL prevent a match based on the utility's field values. The loose-routing flag SHALL NOT distinguish an otherwise matching pair.

#### Scenario: Change one component at a time

- **GIVEN** otherwise identical SIP URIs differing in exactly one of port, `transport`, `maddr`, `ttl`, or `method`
- **WHEN** the caller compares the URIs in each context
- **THEN** only differences in the following fields SHALL prevent a match for the given context

  | Context | Additional compared fields |
  | --- | --- |
  | Request-URI | Port, `transport`, `maddr`, `ttl` |
  | From or To | None |
  | Contact | Port, `transport`, `maddr`, `ttl` |
  | Route or Record-Route | Port, `transport`, `maddr` |
  | Other | Port, `transport`, `maddr`, `ttl`, `method` |

#### Scenario: Compare a loose-routing flag

- **WHEN** the caller compares `sip:a@example.net` with `sip:a@example.net;lr` in each comparison context
- **THEN** the pair SHALL match in each context

#### Scenario: Compare an explicit default port with omission

- **WHEN** the caller compares an otherwise identical pair with port 5060 on one URI and no port on the other
- **THEN** the pair SHALL differ in Request-URI, Contact, Route or Record-Route, and Other, and SHALL match in From or To

#### Scenario: Compare transport and multicast hostname case

- **WHEN** the caller compares a pair differing only as `transport=TCP` and `transport=tcp`, and separately compares a pair differing only as `maddr=Relay.Example` and `maddr=relay.example`
- **THEN** both pairs SHALL match in each comparison context

#### Scenario: Compare URI headers in a context that omits them on rendering

- **WHEN** the caller compares `sip:a@example.net?subject=demo` with `sip:a@example.net` in the Request-URI or From or To context
- **THEN** the pair SHALL differ in both contexts

### Requirement: SIP URI extension parameter comparison

The SIP comparator SHALL match shared extension parameter names without regard to ASCII case or parameter order. A shared parameter with a different value SHALL prevent a match, subject to the case-insensitive comparison for the tested ordinary extension values. A parameter present only on one side SHALL leave the comparison unchanged.

#### Scenario: Reorder shared parameters and add an unshared parameter

- **GIVEN** `sip:a@example.net;x=blue;y=red`
- **WHEN** the caller compares it to `sip:a@example.net;Y=RED;X=BLUE;z=green`
- **THEN** the pair SHALL match
- **AND** changing `X=BLUE` to `X=black` SHALL prevent a match

### Requirement: Bounded plain SIP URI rendering

With ample capacity, rendering a plain SIP or SIPS URI SHALL return its byte length and write a zero byte after its text. Rendering SHALL return a negative value if the declared capacity cannot hold the text and terminating zero. Callers SHALL consume the output only on success.

#### Scenario: Render with ample and insufficient capacity

- **GIVEN** `sip:a@example.net`
- **WHEN** the caller renders it as a Request-URI with capacity 64
- **THEN** rendering SHALL write `sip:a@example.net`, followed by a zero byte, and return 17
- **AND** rendering with capacity 4 or 17 SHALL return a negative value

### Requirement: Independent SIP URI operations in concurrent use

With the SIP subsystem initialized and configuration fixed, registered callers using separate input, URI, allocation, and destination storage SHALL be able to parse, compare and render SIP URIs concurrently.

#### Scenario: Two workers use independent storage

- **GIVEN** two registered workers with separate storage and fixed parser configuration
- **WHEN** both workers repeatedly parse, compare and render ordinary SIP URIs
- **THEN** both workers SHALL obtain the same results as when each runs independently

### Requirement: SIP URI scheme selection

A caller SHALL be able to construct an ordinary URI value as SIP or SIPS and change the selected scheme without changing the address components.

#### Scenario: Change a constructed URI to SIPS

- **GIVEN** a constructed SIP URI with user `a` and host `example.net`
- **WHEN** the caller selects SIPS for that value
- **THEN** the scheme SHALL be `sips` and rendering in Other SHALL produce `sips:a@example.net`

### Requirement: SIP URI assignment

Assignment between SIP and SIPS values SHALL copy the source URI components into the destination allocation while preserving the destination scheme. The resulting components SHALL remain available after the source input and allocation are released.

#### Scenario: Assign SIP components to a SIPS value

- **GIVEN** a source parsed from `sip:a@example.net:5070;x=blue` and a SIPS destination in a separate live allocation
- **WHEN** the caller assigns the source to the destination and releases the source input and allocation
- **THEN** the destination SHALL render as `sips:a@example.net:5070;x=blue` in Other

### Requirement: Telephone URI number representation

The parser SHALL recognize `tel` without regard to ASCII case and expose the scheme as `tel`. It SHALL expose the counted subscriber number with its leading plus, letter case, and visual separators intact. It SHALL accept ordinary RFC 3966 global numbers and local numbers with numeric or domain phone contexts.

#### Scenario: Preserve the global number spelling

- **WHEN** the caller parses `TeL:+1-(212)-555-0123`
- **THEN** the result SHALL expose scheme `tel` and number `+1-(212)-555-0123`

#### Scenario: Parse a locally scoped number

- **WHEN** the caller parses `tel:555-0123;phone-context=Example.NET` and `tel:555-0123;phone-context=+1-212`
- **THEN** the results SHALL expose number `555-0123` and their respective phone context values `Example.NET` and `+1-212`

### Requirement: Telephone URI parameter representation

The parser SHALL recognize `ext`, `isub`, and `phone-context` without regard to ASCII case and expose them separately from ordered extension parameters. It SHALL expose valid escaped parameter values as decoded bytes and bare extension parameters with an empty value.

#### Scenario: Parse an extension and other parameters

- **WHEN** the caller parses `tel:+12125550123;EXT=42;x=a%3Fb;y`
- **THEN** the extension SHALL be `42`
- **AND** the ordered extension parameters SHALL be `x` with value `a?b` and `y` with an empty value

### Requirement: Standalone telephone URI parse failures

In the default standalone profile, the parser SHALL return no URI for an empty subscriber number, an unsupported subscriber character, a parameter with an empty explicit value, or a dangling semicolon.

#### Scenario: Parse malformed telephone URI inputs

- **WHEN** the caller parses `tel:`, `tel:xyz`, `tel:+1212;x=`, and `tel:+1212;` separately
- **THEN** each attempt SHALL return no URI

### Requirement: Telephone URI rendering

In every URI rendering context, the telephone URI utility SHALL emit `tel:` and the retained subscriber number. Present recognized parameters SHALL use lowercase names and precede extension parameters, with `ext` or `isub` before `phone-context` in the valid profile. The utility SHALL retain extension encounter order, omit `=` for bare parameters, and escape values where required by their component syntax. Standards telephone URI construction is subject to RFC 3966 parameter ordering.

#### Scenario: Render the same telephone URI in each context

- **GIVEN** a parsed telephone URI with subscriber `555-0123`, extension `42`, context `example.net`, and ordered extension parameters `z` with value `a?b` and bare `y`
- **WHEN** the caller renders it as a Request-URI, From or To, Contact, Route, or Other
- **THEN** each result SHALL have the form `tel:555-0123;ext=42;phone-context=example.net;z=a%3Fb;y`, with either hex letter case accepted in the escape

### Requirement: Telephone URI number and scope comparison

In any comparison context, telephone URIs SHALL compare the subscriber, extension, and numeric phone context without regard to visual separators (`-`, `.`, `(`, `)`) or ASCII case. A leading plus SHALL be significant. Domain contexts SHALL compare without regard to ASCII case. ISDN subaddresses SHALL compare without regard to ASCII case, with visual separators significant.

#### Scenario: Compare a numeric scope and extension

- **WHEN** the caller compares `tel:555-0123;ext=4-2;phone-context=+1-(212)` with `tel:5550123;ext=42;phone-context=+1212`
- **THEN** the pair SHALL match in each context
- **AND** replacing the second scope with `+1213` SHALL prevent a match

#### Scenario: Compare a domain scope

- **WHEN** the caller compares `tel:5550123;phone-context=EXAMPLE.NET` with `tel:5550123;phone-context=example.net`
- **THEN** the pair SHALL match

#### Scenario: Compare ISDN subaddresses

- **GIVEN** `tel:+1212;isub=AB-12`
- **WHEN** the caller compares it with `tel:+1212;isub=ab-12`
- **THEN** the pair SHALL match
- **AND** removing the hyphen from the second subaddress SHALL prevent a match

### Requirement: Telephone URI parameter set comparison

Telephone URI comparison SHALL require each parameter to have a counterpart. Extension parameters SHALL compare by name and value without regard to parameter order or ASCII case.

#### Scenario: Compare reordered and missing extension parameters

- **GIVEN** `tel:+1212;x=Blue;y=Red`
- **WHEN** the caller compares it with `tel:+1212;Y=red;X=blue`
- **THEN** the pair SHALL match
- **AND** removing `Y=red` from the second URI SHALL prevent a match

### Requirement: Standalone telephone number comparison

The standalone telephone number comparator SHALL treat ASCII case and the visual separators `-`, `.`, `(`, `)` as insignificant for the tested number forms. Callers SHALL receive zero for a match and an ordering sign for the tested unequal numbers.

#### Scenario: Compare standalone subscriber numbers

- **WHEN** the caller compares `+1-(212)` with `+1212` using the standalone number comparator
- **THEN** the result SHALL be zero
- **AND** comparing `+1212` with `+1213` SHALL yield a negative result, with a positive result for the reverse comparison

### Requirement: Opaque URI representation

For an ordinary supported fallback URI, the parser SHALL expose the original scheme spelling and a single counted content value after the first colon. Rendering in any URI context SHALL reproduce the scheme, colon, and content with their stored spelling.

The standalone fallback can retain fragment spelling as opaque content. RFC 3986 §4.3 excludes fragments from its absolute-URI production.

#### Scenario: Preserve punctuation and escapes in opaque content

- **WHEN** the caller parses `HTTPS://Example.NET:443/a%2Fb?q=Hi#part` through the standalone URI parser
- **THEN** the fallback result SHALL expose scheme `HTTPS` and content `//Example.NET:443/a%2Fb?q=Hi#part`
- **AND** the original URI text SHALL be produced in each rendering context

### Requirement: Ordinary opaque URI parse failures

The standalone parser SHALL return no URI for the tested fallback forms with no scheme delimiter, empty content, or raw internal whitespace.

#### Scenario: Reject invalid fallback samples

- **WHEN** the caller parses `opaque`, `x:`, and `x:a b` separately
- **THEN** each attempt SHALL return no URI

### Requirement: Opaque URI comparison

The utility comparator for two fallback opaque values SHALL compare the stored scheme and entire content without regard to ASCII case. A different scheme SHALL yield a scheme mismatch. Differences in escaping or dot segments SHALL remain significant where stored content differs beyond ASCII case. RFC 3986 §6.2 describes component-specific comparison rules for general URI syntax.

#### Scenario: Compare stored opaque content

- **GIVEN** `x:Alice/a%2Eb`
- **WHEN** the caller compares it with `X:alice/A%2eb`
- **THEN** the pair SHALL match
- **AND** `x:Alice/a.b` and `x:Alice/./a%2Eb` SHALL each differ from the original
- **AND** comparing against `y:Alice/a%2Eb` SHALL report a scheme mismatch

### Requirement: Name-address parse option and child lookup

The parser SHALL return one name-address wrapper for an explicitly bracketed URI. Its display name and child SHALL be separately accessible. The force-name-address option SHALL wrap a valid bare URI with an empty display name. Scheme lookup SHALL return the child scheme, and underlying-URI lookup SHALL return the child of a wrapper or the original URI for a bare value.

#### Scenario: Use force-name-address with bare and wrapped values

- **WHEN** the caller parses `tel:+1212` with the force-name-address option and `"Alice" <tel:+1212>` with the same option
- **THEN** the results SHALL each have a single wrapper whose child is the TEL URI `tel:+1212`
- **AND** both schemes SHALL be `tel`, with display names empty and `Alice`, respectively
- **AND** parsing the bare TEL URI with the default option SHALL produce a TEL value whose underlying URI is itself

### Requirement: Name-address display representation

The parser SHALL retain the display bytes of a quoted name without its surrounding quotes, including any quoted-pair spelling. It SHALL trim surrounding spaces and tabs from an unquoted name and retain its interior whitespace. An omitted or empty quoted name SHALL be exposed as empty.

#### Scenario: Preserve quoted-pair and non-ASCII bytes

- **WHEN** the caller parses `"A\"B É" <sip:a@example.net>`
- **THEN** the display bytes SHALL be `A\"B É`

#### Scenario: Trim an unquoted name

- **WHEN** the caller parses `  Alice  Smith  <sip:a@example.net>`
- **THEN** the display bytes SHALL be `Alice  Smith`

### Requirement: Standalone name-address parse failures

In the standalone profile, the parser SHALL return no URI for unbalanced angle brackets, an empty child, an unterminated quoted name, or trailing parameter text after the closing bracket.

#### Scenario: Parse incomplete or suffixed wrappers

- **WHEN** the caller separately parses `<sip:a@example.net`, `sip:a@example.net>`, `<>`, `"Alice <sip:a@example.net>`, and `<sip:a@example.net>;tag=x`
- **THEN** each attempt SHALL return no URI

### Requirement: Bracketed parameters in the From or To parse profile

The standalone From or To parsing option SHALL retain URI parameters in bracketed SIP and TEL child values. A bare parameterized TEL specimen SHALL return no URI. A supported bare opaque specimen SHALL retain semicolon text in its opaque content.

#### Scenario: Apply the standalone option to three URI kinds

- **WHEN** the caller parses `<sip:a@example.net;transport=tcp>`, `<tel:5550123;phone-context=example.net>`, `tel:5550123;phone-context=example.net`, and `x:opaque;tag=blue` with the From or To option
- **THEN** the wrapped SIP child SHALL expose transport `tcp` and the wrapped TEL child SHALL expose context `example.net`
- **AND** the bare TEL parse SHALL return no URI and the bare opaque value SHALL expose content `opaque;tag=blue`

### Requirement: Name-address rendering by operation context

In the Request-URI context, the renderer SHALL emit only the child URI using that context. In each other URI rendering context it SHALL enclose the rendered child in angle brackets. If the display name is nonempty, it SHALL precede the opening bracket, enclosed in double quotes and followed by a space.

#### Scenario: Render a single wrapper in Request-URI and Other

- **GIVEN** `"Office" <tel:+1212>`
- **WHEN** the caller renders it in Request-URI and Other, respectively
- **THEN** the results SHALL be `tel:+1212` and `"Office" <tel:+1212>`, respectively

### Requirement: Name-address utility comparison

The name-address utility comparator SHALL require identical display-name bytes and matching child URI values in the requested comparison context. The same rule SHALL apply in Request-URI comparison. A wrapper and a bare URI SHALL differ.

#### Scenario: Compare wrappers and bare values

- **GIVEN** `"Office" <tel:+1-(212)>`
- **WHEN** the caller compares it with `"Office" <tel:+1212>` in the Request-URI comparison context
- **THEN** the pair SHALL match
- **AND** changing the second display name to `office` SHALL prevent a match
- **AND** comparing `<tel:+1212>` with the bare `tel:+1212` SHALL report a mismatch

### Requirement: Name-address construction and assignment

A newly constructed name-address SHALL have an empty display value and no child. Operations that require a child SHALL require the caller to supply one. Assigning a populated name-address to a destination in a separate live allocation SHALL copy its display bytes and child independently of the source allocation and input.

#### Scenario: Assign a populated wrapper to a new wrapper

- **GIVEN** a new name-address destination with no child and a source parsed from `"Office" <tel:+1212>`
- **WHEN** the caller assigns the source to the destination and releases the source input and allocation
- **THEN** the destination SHALL render as `"Office" <tel:+1212>` in Other

### Requirement: URI utility output bounds

Successful rendering of a telephone URI, opaque URI, or name-address with ample capacity SHALL return the number of serialized bytes and write a terminating zero byte after them. A destination unable to hold both the text and the zero byte SHALL produce a negative result. Callers SHALL consume the output only on success.

#### Scenario: Render an opaque URI with different bounds

- **WHEN** the caller renders `x:opaque` in Other with capacities 64, 8, and 4
- **THEN** the first call SHALL write `x:opaque` followed by a zero byte and return 8
- **AND** the two subsequent calls SHALL each return a negative value
