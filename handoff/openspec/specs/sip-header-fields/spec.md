# sip-header-fields Specification

## Purpose

Define the typed SIP header fields, their observable parse and write operations, and dispatch to application-supplied field parsers.

## Requirements

### Requirement: Typed header names

The parser SHALL dispatch supported typed fields by ASCII case-insensitive name. Each supported compact name SHALL select the same type and canonical primary name as its long form, per RFC 3261 §§7.3.1 and 7.3.3. The compact names for Via, From, To, Contact, Call-ID, Supported, Content-Type and Content-Length are `v`, `f`, `t`, `m`, `i`, `k`, `c` and `l`, respectively.

#### Scenario: Mixed-case canonical and compact names
- **WHEN** the caller parses `FrOm: <sip:a@example.net>` and `F: <sip:a@example.net>`
- **THEN** both values SHALL be typed as From with primary name `From`

### Requirement: Compact output selection

The default output profile SHALL use canonical names for Via, From, To, Contact, Call-ID, Supported, Content-Type and Content-Length. A stable compact output setting SHALL select their compact names, including when a message writer generates Content-Length. Input name recognition SHALL be independent of that setting.

#### Scenario: Print long and compact forms
- **GIVEN** a Call-ID parsed from `i: Ab@Example.net` and a CSeq parsed from its canonical name
- **WHEN** the caller writes each field with compact output disabled and again with compact output enabled
- **THEN** Call-ID SHALL use `Call-ID` in the first profile and `i` in the second
- **AND** CSeq SHALL use `CSeq` in both profiles

#### Scenario: Select Supported spelling
- **WHEN** the caller writes a Supported field parsed from `k: timer` with compact output disabled and then with compact output enabled
- **THEN** the names SHALL be `Supported` and `k`, respectively

#### Scenario: Select entity field spelling
- **WHEN** the caller writes a standalone Content-Type value of `text/plain` and a standalone Content-Length of zero in both output settings
- **THEN** the names SHALL be `Content-Type` and `Content-Length` with compact output disabled, and `c` and `l` with it enabled
- **AND** the written values SHALL remain the same

#### Scenario: Generated length spelling
- **WHEN** the message writer generates a Content-Length field with compact output enabled
- **THEN** it SHALL use the name `l`

### Requirement: Singleton header wire form

An encoded SIP message SHALL contain at most one row each of From, To, Call-ID, CSeq, Max-Forwards, Expires, Min-Expires, Retry-After and Content-Type, irrespective of name spelling, per RFC 3261 §§7.3.1 and 25.1. Each such row SHALL carry one value. Content-Length multiplicity follows the message envelope contract.

#### Scenario: Canonical and compact singleton spellings
- **WHEN** a caller assesses the wire form of a message containing both `From: <sip:a@example.net>` and `f: <sip:b@example.net>`
- **THEN** the two rows SHALL constitute a repeated singleton field outside the wire form

#### Scenario: Canonical and compact Content-Type
- **WHEN** a caller assesses the wire form of a message containing both Content-Type and its compact spelling `c`
- **THEN** the two rows SHALL constitute a repeated singleton field outside the wire form

### Requirement: Header parameter uniqueness on the wire

Under RFC 3261 §7.3.1, a typed field value on the wire SHALL contain each parameter name at most once, with names compared without regard to ASCII case.

#### Scenario: Repeated media parameter name
- **WHEN** a caller assesses the Content-Type wire value `text/plain;part=One;PART=Two`
- **THEN** the two parameters SHALL constitute a repeated name outside the wire form

### Requirement: Structural retention of repeated singletons

The structural message parser SHALL expose separately supplied, individually valid From, To, Call-ID and CSeq rows in encounter order without a parse diagnostic due solely to repetition.

#### Scenario: Repeated Call-ID in input
- **WHEN** an otherwise structurally valid envelope contains `Call-ID: First` followed by `i: Second`
- **THEN** parsing SHALL expose both typed Call-ID rows in order with values `First` and `Second`

### Requirement: Address and hop list expansion

The parser SHALL expose one typed item per Contact, Route, Record-Route or Via list entry, in encounter order across entries and repeated rows. Commas in quoted display names SHALL be data. The message writer SHALL emit each typed item as a row in sequence.

#### Scenario: Contact rows with a quoted comma
- **WHEN** the caller parses a Contact row containing `"Last, First" <sip:a@example.net>, <sip:b@example.net>` and a later Contact row containing `<sip:c@example.net>`
- **THEN** the parser SHALL expose three Contacts in URI user order `a`, `b`, `c` and expose `Last, First` as the first display name
- **AND** writing the Contacts in the same sequence SHALL produce three Contact rows

#### Scenario: Route and Record-Route order
- **WHEN** a Route row contains `<sip:a.example.net;lr>, <sip:b.example.net;lr>` and a Record-Route row contains `<sip:b.example.net;lr>, <sip:a.example.net;lr>`
- **THEN** each field SHALL expose its own two typed entries in the respective order

#### Scenario: Via order across rows
- **WHEN** one Via row lists UDP hops at `a.example.net` and `b.example.net` and the next Via row lists a TCP hop at `c.example.net`
- **THEN** the parser SHALL expose the three Via entries in host order `a.example.net`, `b.example.net`, `c.example.net`

### Requirement: Header address parameter scope

From, To and ordinary Contact SHALL accept both a bare URI and a name-address. URI parameters inside angle brackets SHALL belong to the URI. Parameters after the closing bracket, or after a bare URI, SHALL belong to the field, per RFC 3261 §§20.10, 20.20, 20.39 and RFC 8217 §3.

#### Scenario: Bare and bracketed address
- **WHEN** the caller parses `sip:a@example.net;x=Y` and `<sip:a@example.net;x=Y>;z=Z` separately as each of From, To and Contact
- **THEN** the bare form SHALL expose `x=Y` as a field parameter
- **AND** the bracketed form SHALL expose `x=Y` as a URI parameter and `z=Z` as a field parameter

### Requirement: From and To tags

From and To SHALL expose the parsed URI, optional display name and optional tag. An explicitly supplied tag SHALL preserve its token spelling.

#### Scenario: Display name and tag
- **WHEN** the caller parses `"A User" <sip:a@example.net>;tag=AbC;x-ext` as From or To
- **THEN** the field SHALL expose display text `A User`, tag `AbC`, and the valueless field parameter `x-ext`

### Requirement: Address serialization

Writing a supported From, To or ordinary Contact SHALL enclose the URI in angle brackets, quote a supplied display name and write field parameters after the closing bracket. URI writing SHALL follow the applicable context in the SIP URI contract.

#### Scenario: Write To parsed from a bare URI
- **WHEN** the caller writes a To field parsed from `sip:a@example.net;tag=AbC`
- **THEN** the field value SHALL contain `<sip:a@example.net>;tag=AbC`

### Requirement: Incomplete header address

The standalone typed parser SHALL reject a From or To name-address with an opening angle bracket and no closing angle bracket.

#### Scenario: Unclosed From URI
- **WHEN** the caller parses a From value of `<sip:a@example.net`
- **THEN** parsing SHALL report failure

### Requirement: Contact wildcard wire form

Under RFC 3261 §§20.10 and 25.1, the complete Contact field value on the wire SHALL be either a solitary asterisk or a nonempty list of ordinary address values. Only ordinary address values carry Contact parameters.

#### Scenario: Wildcard with an ordinary address
- **WHEN** a caller assesses the Contact wire form of `*, <sip:a@example.net>`
- **THEN** the value SHALL fall outside both permitted productions

### Requirement: Typed Contact wildcard

Parsing a solitary Contact asterisk SHALL expose a distinct wildcard value with no URI. Writing that value SHALL emit an asterisk as the field value.

#### Scenario: Round trip a wildcard
- **WHEN** the caller parses and writes `Contact: *`
- **THEN** the parsed value SHALL identify a wildcard with no URI
- **AND** the written Contact value SHALL be `*`

### Requirement: Parsed Contact preference

The parser SHALL expose a valid explicit Contact `q` as a number of thousandths.

#### Scenario: Positive preferences
- **WHEN** the caller parses Contact values with `q=0.005`, `q=0.125` and `q=1.000`
- **THEN** the parsed preferences SHALL be 5, 125 and 1000 thousandths, respectively

### Requirement: Contact preference wire syntax

In RFC 3261 §25.1 wire encoding, an explicitly supplied Contact preference SHALL preserve its numeric value using the decimal grammar, with a value between zero and one and at most three fractional digits. An omitted preference and an explicit zero SHALL remain distinct. This is a wire encoding requirement. The typed parser contract specifies the numeric projection separately.

#### Scenario: Low nonzero preference
- **WHEN** the caller writes a Contact with an explicit preference of 5 thousandths
- **THEN** the written `q` parameter SHALL convey 5 thousandths

#### Scenario: Explicit zero and omission on the wire
- **WHEN** the caller writes one Contact with an explicitly supplied zero preference and another with no supplied preference
- **THEN** the first SHALL carry an explicit decimal zero preference and the second SHALL omit the `q` parameter

### Requirement: Contact expiry interval

An ordinary Contact SHALL expose the optional `expires` parameter as a nonnegative interval in seconds. Explicit zero and omission SHALL be distinguishable.

#### Scenario: Omitted, zero and nonzero expiry
- **WHEN** the caller parses `<sip:a@example.net>`, `<sip:a@example.net>;expires=0`, and `<sip:a@example.net>;expires=60` as separate Contact values
- **THEN** the first SHALL expose absent expiry, the second zero seconds and the third 60 seconds

### Requirement: Route name-address wire form

On the wire, Route and Record-Route SHALL each contain one or more name-addresses under RFC 3261 §§20.30, 20.34 and 25.1. Typed parsing and writing of that form SHALL keep URI parameters inside the brackets and field parameters outside.

#### Scenario: Loose routing parameter and field extension
- **WHEN** the caller parses and writes `<sip:proxy.example.net;lr>;x-ext=Yes` as either Route or Record-Route
- **THEN** the result SHALL expose `lr` as a URI parameter and `x-ext=Yes` as a field parameter
- **AND** writing SHALL keep the URI parameter inside the brackets and the field parameter outside

### Requirement: Via protocol and transport

The supported Via parser SHALL accept `SIP/2.0/<transport>` followed by linear whitespace and a sent-by host. It SHALL recognize `SIP` case-insensitively and expose the case-preserving transport token, which can be an extension transport. The writer SHALL emit the transport token in uppercase.

#### Scenario: Extension transport
- **WHEN** the caller parses and writes `sIp/2.0/X-Sample proxy.example.net`
- **THEN** the typed transport SHALL be `X-Sample`
- **AND** the output SHALL use `SIP/2.0/X-SAMPLE`

#### Scenario: Unsupported protocol or missing host
- **WHEN** the caller submits `OTHER/2.0/UDP proxy.example.net`, `SIP/3.0/UDP proxy.example.net` or `SIP/2.0/UDP` as standalone Via values
- **THEN** each parse SHALL report failure

### Requirement: Via sent-by address

Via SHALL expose a sent-by host and optional decimal port. For an IPv6 sent-by host the typed value SHALL expose the literal without its enclosing brackets and wire output SHALL use brackets, per RFC 3261 §25.1 and RFC 5954 §4.1. An omitted port SHALL be exposed as absent.

#### Scenario: IPv6 sent-by and port boundary
- **WHEN** the caller parses and writes `SIP/2.0/UDP [2001:db8::1]:65535`
- **THEN** the host SHALL be `2001:db8::1` and the port SHALL be 65535
- **AND** the sent-by output SHALL be `[2001:db8::1]:65535`

#### Scenario: Absent and overflowing port
- **WHEN** the caller parses `SIP/2.0/UDP proxy.example.net` and `SIP/2.0/UDP proxy.example.net:65536` separately
- **THEN** the first SHALL expose an absent port
- **AND** the second SHALL report parse failure

### Requirement: Via standard and extension parameters

Via SHALL expose optional `branch`, `ttl`, `maddr`, `received` and extension parameters under RFC 3261 §§20.42 and 25.1. Standard parameter names SHALL be recognized case-insensitively. The branch token SHALL preserve its spelling. On the wire an IPv6 `received` uses a bare literal and an IPv6 `maddr` uses brackets.

#### Scenario: Named and extension parameters
- **WHEN** the caller parses and writes `SIP/2.0/UDP proxy.example.net;BRANCH=z9hG4bK-Ab;maddr=239.1.2.3;ttl=255;received=2001:db8::2;x-ext=Yes`
- **THEN** the parsed parameters SHALL include branch `z9hG4bK-Ab`, multicast address `239.1.2.3`, TTL 255, received address `2001:db8::2` and extension value `Yes`
- **AND** the output SHALL carry the received literal without brackets

#### Scenario: TTL outside the allowed range
- **WHEN** the caller parses an ordinary Via value with `ttl=256`
- **THEN** the standalone parser SHALL report failure

### Requirement: Via response port states

Via SHALL distinguish absent `rport`, bare `rport` and an explicitly numbered positive response port through 65535. Output SHALL omit an absent value, write a bare parameter for the bare form, and write decimal digits for a numbered port. RFC 3581 §5 defines the wire productions.

#### Scenario: Absent, bare and numbered response port
- **WHEN** the caller separately parses and writes `SIP/2.0/UDP proxy.example.net` with no suffix, with `;rport`, and with `;rport=65535`
- **THEN** the parsed states SHALL be absent, bare and numbered 65535, respectively
- **AND** each written value SHALL preserve its respective form

#### Scenario: Overflowing response port
- **WHEN** the caller parses an ordinary Via value with `rport=65536`
- **THEN** the standalone parser SHALL report failure

#### Scenario: Empty response port assignment on the wire
- **WHEN** a caller assesses the wire form of a Via value containing `;rport=` with no following digits
- **THEN** that syntax SHALL fall outside the response-port wire grammar

### Requirement: Call-ID identifier

Call-ID SHALL expose one case-sensitive identifier and preserve its spelling in output. The wire value SHALL be a SIP word optionally followed by `@` and another SIP word as defined in RFC 3261 §§20.8 and 25.1.

#### Scenario: Word and qualified word
- **WHEN** the caller separately parses and writes Call-ID values `AbC` and `AbC@ExAmPlE`
- **THEN** the parsed identifiers and written field values SHALL retain the respective spellings

#### Scenario: Empty identifier
- **WHEN** the caller submits an empty standalone Call-ID value
- **THEN** the parser SHALL report failure

### Requirement: CSeq sequence and method

In the pinned compatibility profile, CSeq SHALL parse numbers from 0 to 2147483647 and expose the decimal sequence value and the method separated by linear whitespace. An extension method SHALL retain token spelling under the SIP envelope contract. RFC 3261 §20.16 defines an unsigned 32-bit wire representation and case-sensitive method. Under §8.1.1.5 a generated request SHALL use a value below 2³¹ and match the request method.

#### Scenario: Lower and upper numeric bounds
- **WHEN** the caller parses and writes `000 OPTIONS` and `2147483647 Team.Sync` as separate CSeq values
- **THEN** the parsed and written numbers SHALL denote zero and 2147483647, respectively
- **AND** the method values SHALL expose the built-in OPTIONS identity and the extension spelling `Team.Sync`, respectively

#### Scenario: Invalid standalone sequence
- **WHEN** the caller parses `-1 OPTIONS`, `2147483648 OPTIONS`, `1`, or `1 OPTIONS extra` as CSeq values
- **THEN** each parse SHALL report failure

### Requirement: Bounded typed field writing

Writing one typed header into caller-supplied capacity SHALL report failure when the destination cannot hold the field. On success it SHALL return the byte count of the written header name and value including their separator and excluding any message row terminator.

#### Scenario: Small and sufficient destinations
- **GIVEN** a Call-ID with value `AbC` and canonical output selected
- **WHEN** the caller writes it first into a one-byte destination and then into a destination with sufficient capacity
- **THEN** the first write SHALL fail
- **AND** the second SHALL report the count of the written field before CRLF

### Requirement: Independent Contact copy

A Contact deep copy into live separate result storage SHALL preserve its nested URI, display name, preference, expiry and extension parameters independently of the source field and source input.

#### Scenario: Release copied Contact source
- **GIVEN** a Contact parsed from `"A User" <sip:a@example.net>;q=0.125;expires=60;x-ext=Yes`
- **WHEN** the caller deep copies it, releases source storage and overwrites the original input
- **THEN** the copy SHALL retain the URI, display name, preference of 125 thousandths, expiry of 60 seconds and extension value `Yes`

### Requirement: Typed capability list rows

Up to the profile's per-row capacity, ordinary Accept, Allow, Require, Supported and Unsupported rows SHALL expose comma-separated entries as ordered strings, preserving spelling and repeats. The writer SHALL join these entries with a comma and space. The default profile supports 32 entries per row. Accept contains media-range strings, Allow contains method spellings, and the other fields contain option tags. Repeated rows SHALL remain distinct in encounter order.

#### Scenario: Media ranges and methods
- **WHEN** the caller parses `Accept: text/*;level=1;q=0.2, application/SDP, */*;q=0.1` and `Allow: INVITE, x-Ping, invite`
- **THEN** the Accept result SHALL expose the three complete media-range strings in the listed order
- **AND** the Allow result SHALL expose the strings `INVITE`, `x-Ping`, and `invite` in that order

#### Scenario: Repeated rows and entries
- **WHEN** the header-list parser receives `Supported: timer, 100rel`, `X-Example: marker`, and `k: path, timer` in order
- **THEN** the two Supported fields SHALL retain their separate positions around the generic field and their values in order

#### Scenario: Baseline row capacity
- **WHEN** the default-profile parser reads a Supported row with the 32 comma-separated tags from `tag00` through `tag31` in order
- **THEN** the result SHALL expose all 32 tags in input order

#### Scenario: Surplus entry in a baseline Supported row
- **WHEN** the default-profile standalone parser reads the same row with `tag32` appended
- **THEN** parsing SHALL succeed and the field SHALL expose `tag00` through `tag31` in their original order

#### Scenario: Write capability tokens
- **WHEN** the caller writes ordinary Require and Unsupported fields each containing the ordered tokens `one`, `two`, and `one`
- **THEN** each field SHALL carry the value `one, two, one`

### Requirement: Capability list wire syntax

Under RFC 3261 §§7.3.1, 20.1, 20.5, 20.32, 20.37, 20.40 and 25.1, the wire grammar SHALL allow empty Accept, Allow and Supported values and require at least one option tag in Require and Unsupported. Combining repeated list rows SHALL preserve entry order. Only top-level commas SHALL separate entries.

#### Scenario: Quoted comma in a media parameter
- **WHEN** an Accept wire value contains `application/example;note="one,two", text/plain`
- **THEN** the wire grammar SHALL identify two media ranges and include `one,two` in the first range's quoted parameter

#### Scenario: Empty required option tags
- **WHEN** an encoded Require or Unsupported field contains no option tag
- **THEN** the value SHALL fall outside that field's wire grammar

### Requirement: Explicit empty capability list

Parsing an explicit empty Accept, Allow or Supported row SHALL expose a present typed header with zero entries.

#### Scenario: Present empty row
- **WHEN** the caller parses `Accept:`, `Allow:`, or `Supported:`
- **THEN** each result SHALL have the corresponding typed field with an empty entry sequence

### Requirement: Forwarding count

Max-Forwards SHALL represent an unsigned decimal hop count. The wire value SHALL be in the inclusive range 0–255 per RFC 3261 §§20.22 and 25.1.

#### Scenario: Zero, upper limit and leading zeroes
- **WHEN** the caller parses and writes Max-Forwards values `0`, `255`, and `0070`
- **THEN** the respective exposed numbers and written decimal values SHALL be 0, 255 and 70

#### Scenario: Invalid standalone hop count
- **WHEN** the caller parses `-1`, `+1`, `1.5`, `70, 71` or an empty value as Max-Forwards
- **THEN** each parse SHALL report failure

### Requirement: Expiration header intervals

Expires and Min-Expires SHALL expose distinct typed fields containing an unsigned decimal interval in seconds in the inclusive range 0–4294967295, per RFC 3261 §§20.19, 20.23 and 25.1. Writing a supported interval SHALL emit decimal digits without leading zeroes.

#### Scenario: Boundary intervals
- **WHEN** the caller parses and writes `000` and `4294967295` as separate values for each field
- **THEN** the respective exposed and written intervals SHALL be zero seconds and 4294967295 seconds

#### Scenario: Invalid standalone interval
- **WHEN** the caller parses `-1` or `60s` as Expires or Min-Expires
- **THEN** each parse SHALL report failure

### Requirement: Retry-After value

The Retry-After parser SHALL expose a decimal delay in whole seconds including zero, optional ordinary parenthesized comment text, and ordered parameters. Field writing SHALL emit the delay, parentheses around a supplied comment and ordered semicolon parameters. RFC 3261 §20.33 describes a positive delay for protocol use, and §25.1 defines the syntax and optional `duration` in seconds.

#### Scenario: Delay with comment and parameters
- **WHEN** the caller parses and writes `00120 (later today);duration=30;flag;note="blue green"`
- **THEN** the delay SHALL be 120 seconds and the comment text SHALL be `later today`
- **AND** the parameters SHALL expose `duration` with text `30`, valueless `flag` and `note` with quoted text `"blue green"`, in that order
- **AND** the written value SHALL preserve the delay, comment and parameter sequence

#### Scenario: Parse zero delay as a field value
- **WHEN** the standalone parser reads the Retry-After value `0`
- **THEN** the typed delay SHALL be zero seconds

#### Scenario: Invalid standalone delay
- **WHEN** the caller supplies `-1`, `1.5` or an empty Retry-After value
- **THEN** each parse SHALL report failure

### Requirement: Typed Content-Length value

The standalone Content-Length parser SHALL expose the declared nonnegative decimal octet count as a typed field. The standalone writer SHALL express the count as decimal digits without leading zeroes, under RFC 3261 §§20.14 and 25.1.

#### Scenario: Read and write declared lengths
- **WHEN** the caller separately parses and writes `Content-Length: 00042` and `L: 0` with canonical output selected
- **THEN** the parsed counts SHALL be 42 and zero, and the fields SHALL be written as `Content-Length: 42` and `Content-Length: 0`

#### Scenario: Invalid standalone lengths
- **WHEN** the caller submits `+1`, `-1`, `1.5`, `abc` or an empty Content-Length value
- **THEN** each parse SHALL report failure

### Requirement: Typed Content-Type value

Content-Type SHALL expose a single media type and subtype with ordered parameters, including repeated parameter names accepted by structural parsing. Ordinary optional separator whitespace SHALL be accepted. Writing a wire-valid value SHALL render one `type/subtype` with semicolon-delimited parameters, whose values are tokens or quoted strings under RFC 3261 §§20.15 and 25.1.

#### Scenario: Media parameter spelling and quoting
- **WHEN** the caller parses and writes `Text / Plain ; Charset = UTF-8 ; note="Blue, Green"`
- **THEN** the result SHALL expose type `Text`, subtype `Plain`, and parameters `Charset=UTF-8` and `note="Blue, Green"` in that order
- **AND** the written media value SHALL be `Text/Plain;Charset=UTF-8;note="Blue, Green"`

#### Scenario: Observe repeated parameters in the structural parse
- **WHEN** the caller parses the standalone value `text/plain;part=One;part=Two`
- **THEN** the parsed result SHALL expose both `part` entries in the supplied order

#### Scenario: Missing media component or multiple media types
- **WHEN** the caller parses `/plain`, `text/`, or `text/plain, application/sdp` as a standalone Content-Type value
- **THEN** each parse SHALL report failure

### Requirement: Media type comparison modes

The media type comparison operation SHALL support comparison of type and subtype alone, of type and subtype with shared parameters, and of type and subtype with all parameters. Type, subtype and parameter names SHALL compare without regard to ASCII case. Parameter order SHALL have no effect when comparing the same distinct parameters. The comparison SHALL distinguish different parameter value spellings in the tested token forms.

#### Scenario: Type and subtype only
- **WHEN** the caller compares `Text/Plain;charset=UTF-8` with `text/plain;charset=US-ASCII` in type/subtype-only mode
- **THEN** they SHALL compare equal

#### Scenario: One parameter omitted
- **WHEN** the caller compares `text/plain;Charset=UTF-8;note=Hello` with `TEXT/PLAIN;charset=UTF-8` in shared-parameter mode and in all-parameter mode
- **THEN** shared-parameter comparison SHALL report equality and all-parameter comparison SHALL report a difference

#### Scenario: Parameter spelling and order
- **WHEN** the caller compares `text/plain;Charset=UTF-8;note=Hello` in all-parameter mode against `text/plain;NOTE=Hello;charset=UTF-8` and against `text/plain;NOTE=Hello;charset=utf-8`
- **THEN** the first comparison SHALL report equality and the second SHALL report a difference

### Requirement: Copying typed list and media fields

Deep copying a typed utility list or Content-Type SHALL preserve its ordered entries or media parameters independently of source storage. A shallow copy SHALL have its own header identity and MAY share string bytes subject to their lifetime.

#### Scenario: Copy independent lists and media type
- **GIVEN** a parsed Supported field with two option tags and a parsed Content-Type with a media parameter
- **WHEN** the caller deep copies both to live separate storage and releases the source fields and input
- **THEN** the copies SHALL retain both tags in order and the full media value including its parameter

#### Scenario: Shallow typed copy
- **WHEN** the caller shallow copies a typed field and uses the copy while the source and its backing bytes are live and stable
- **THEN** the copy SHALL be a distinct header with the same represented field value

### Requirement: Registering a header value parser

During an initialized, quiescent single-endpoint runtime, a caller SHALL be able to register a parser for a valid previously unmatched full header name and an optional previously unmatched compact alias. Standalone value parsing, header-list parsing and complete-message parsing SHALL dispatch to the registered parser by either supplied name, using ASCII case-insensitive matching.

#### Scenario: Match the full name and alias
- **GIVEN** a successful registration for `X-Example-Count` with alias `xc`
- **WHEN** the caller submits matching rows using `x-example-count` and `XC` through the supported parser entry points
- **THEN** both names SHALL dispatch to the registered parser

#### Scenario: Registration without an alias
- **GIVEN** a successful registration for `X-Example-Mode` with no alias
- **WHEN** the caller parses a standalone value under the name `x-example-mode`
- **THEN** the custom parser for that full name SHALL be selected

### Requirement: Registered parser callback contract

The selected callback SHALL receive the field's value cursor after the name and colon and the result allocation context, which may carry receive data. The callback MUST leave the input unchanged and on success MUST consume the applicable row separator or complete at the end of the last value. The parsing entry point SHALL expose the callback's returned header on success.

#### Scenario: Parse a custom value in a standalone list
- **GIVEN** a registered parser for `X-Example-Count` that accepts decimal digits, consumes the applicable separator, and returns a header with the parsed count
- **WHEN** the caller parses the standalone row list `X-Example-Count: 17&X-Following: present`
- **THEN** the registered parser SHALL see the value input at `17` and have access to the result allocation context
- **AND** the list SHALL expose the returned count header followed by the header `X-Following`

### Requirement: Registered parser syntax failure

A registered parser SHALL be able to signal a SIP syntax error for an invalid value or a required separator that is absent. On that signal the standalone value parser SHALL return failure without a generic header. List and complete-message parsing SHALL apply the recoverable header error behavior of the SIP message envelope contract.

#### Scenario: Callback rejects a value
- **GIVEN** a registered parser for `X-Example-Count` that signals a syntax error for a nonnumeric value
- **WHEN** the caller parses `many` as a standalone value for that name
- **THEN** the standalone parser SHALL report failure without exposing a header

#### Scenario: Callback rejects a row in a header list
- **GIVEN** that registration and a list containing `X-Before: present`, `X-Example-Count: many`, and `X-After: present` in order
- **WHEN** the caller parses the list with default recovery and again with stop-on-error
- **THEN** default recovery SHALL retain both valid headers in order
- **AND** stop-on-error SHALL report failure and retain only the valid prefix

#### Scenario: Callback rejects a field of a complete message
- **GIVEN** a complete envelope with valid `X-Before` and `X-After` fields around a field rejected by its registered parser
- **WHEN** the caller parses the message with diagnostics enabled
- **THEN** the message SHALL retain the two valid fields in order
- **AND** the diagnostics SHALL identify the rejected field by its encountered name

### Requirement: Registration lifetime

A successful registration SHALL serve subsequent parsing within the initialized endpoint cycle. After that sole endpoint is destroyed and a new endpoint is initialized, names previously registered only by the caller SHALL receive ordinary generic handling until registered again.

#### Scenario: Fresh endpoint cycle
- **GIVEN** a registered parser for `X-Example-Count` and alias `xc` in a single-endpoint cycle
- **WHEN** the caller destroys the endpoint, initializes a new one and parses both names before registering them again
- **THEN** each name SHALL be handled as a generic string field with its supplied spelling
- **AND** a fresh registration for both names SHALL succeed and serve subsequent parsing in the new cycle

### Requirement: Generic fallback for unregistered names

With no typed parser or custom registration for a name, an ordinary field SHALL expose a generic string value with the supplied name. In the baseline core profile, the generic fallback SHALL apply to ordinary values for Proxy-Require, Accept-Encoding, Accept-Language, Content-Encoding, `e`, Allow-Events and `u`.

#### Scenario: Unknown compact and long names
- **WHEN** the caller parses `e: gzip, identity` and `X-Example: one;flag, two` with no optional or custom parsers registered
- **THEN** the fields SHALL be generic with the names `e` and `X-Example` and respective unsplit values `gzip, identity` and `one;flag, two`

### Requirement: Constructed generic field values

A caller SHALL be able to construct an ordinary generic field with a chosen name and a text value, an unsigned number, or an ordered string list. Each SHALL retain generic field identity and print its value as text, decimal digits, or entries separated by comma and space, respectively.

#### Scenario: Construct and read back a numeric field
- **WHEN** the caller writes a constructed generic `X-Example` field containing the number 17 and parses it with no matching registration
- **THEN** the written row SHALL be `X-Example: 17`
- **AND** the parsed value SHALL be the text `17`

### Requirement: Generic string field ownership

Constructing or initializing a generic string field with a result allocation SHALL capture independent name and value bytes. The allocation-free initializer SHALL borrow those bytes. Callers MUST keep borrowed bytes and header storage live while using a dependent field.

#### Scenario: Mutate source strings after owning construction
- **WHEN** the caller changes the original name and value strings after constructing an owning generic string field
- **THEN** the field SHALL retain the name and value supplied at construction

### Requirement: Generic string field copies

A deep copy of a generic string field SHALL create a distinct field with independent name and value bytes. A shallow copy SHALL create a distinct field dependent on the original name and value bytes.

#### Scenario: Deep copy remains writable
- **WHEN** the caller deep copies a generic string field to live destination storage and releases the source and its input
- **THEN** the copy SHALL remain writable with the original field name and value

#### Scenario: Shallow copy with live storage
- **WHEN** the caller writes a shallow copy while the shared name and value bytes remain live and stable
- **THEN** the copy SHALL write the original field name and value
