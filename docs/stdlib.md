# Go standard library fit by requirement

**Implementation planning reference.** Each [handoff](../handoff/README.md) requirement has one primary strategy. Numbers refer to the original requirement order in the linked [coverage matrix](coverage.md). Read each row with its scenarios and profile conditions. The counts classify the original inventory. Use the [Go requirements](go-requirements.md) and [automatic progress mapping](coverage.md#automatic-progress) to determine which clauses remain in scope. Counts include the source rows for excluded mechanisms so they can be traced to their replacements.

| Strategy | Requirements | Design consequence |
| --- | ---: | --- |
| Direct | 32 | Use Go language operations or a standard API directly for the identified behavior. No dedicated implementation is proposed. |
| Adapt | 195 | Reuse a standard operation with additional bounds, representation, policy or lifetime handling. |
| Domain | 854 | Implement the missing protocol or lifecycle semantics, reusing shared components and standard primitives underneath. |
| External | 20 | Use or evaluate a specialist component under the applicable profile and dependency review. |
| Application | 24 | Expose the required boundary and test application-controlled behavior without taking over the policy. |

A direct match can still depend on caller-owned storage, configured policies or integration tests. A domain decision identifies what remains after reuse. Keep the public surface small and test through the consuming API wherever possible. If a standalone operation is required, demonstrate that entry point as well. This assessment does not approve any dependency, compatibility setting or exception to [secure defaults](architecture.md#decisions-for-review).

## Local checks and reference APIs

An exploratory run on Go 1.27.2, darwin/arm64, with cgo disabled exercised public APIs in isolation. These observations guide future tests. They do not establish SipForge conformance.

| Operation | Observation | Acceptance check |
| --- | --- | --- |
| [URL decoding](https://pkg.go.dev/net/url#PathUnescape) and [decimal parsing](https://pkg.go.dev/strconv#ParseUint) | PathUnescape rejected `a%QZb` and ParseUint rejected `12x`. | Preserve the first input and consume only the numeric prefix of the second. |
| [Address parsing](https://pkg.go.dev/net/netip#ParseAddrPort) | A bracketed numeric zone and port worked. The parser rejected `:::80`, `:::` and `[::1]` without a port. | Handle those forms only where the endpoint profile requires them. |
| [Base64 decoding](https://pkg.go.dev/encoding/base64#Encoding.Decode) | Decoding valid padded encodings of repeated byte 0xAB at lengths 0 through 2048 changed sentinel bytes past the returned count in some oversized destinations, including some sized to DecodedLen. A slice limited to the exact decoded size preserved every suffix in that sample. | For encoding and decoding use a destination inside a larger array. Verify distinct prefix and suffix patterns around the actual result, including unused destination space. Vary payloads and padding. Validate length and padding before deriving bounds. Handle invalid input without panic or exposing partial output as success. |
| [Certificate names](https://pkg.go.dev/crypto/x509#Certificate.VerifyHostname) | A synthetic DNS SAN of `*.example` matched `one.example`. | Enforce the extra suffix constraint for the explicit matcher. Test valid SAN alternatives alongside rejected patterns. This check alone does not verify a certificate chain. |
| [Header rows](https://pkg.go.dev/net/textproto#Reader.ReadMIMEHeader) and [media parameters](https://pkg.go.dev/mime#ParseMediaType) | A mixed-case repeated field was grouped under one canonical key and lost trailing spaces. A type with conflicting duplicate parameter values was rejected. | Preserve source rows and ordered parameters in the structural representation. Validate wire constraints separately. |
| [Raw MIME parts](https://pkg.go.dev/mime/multipart#Reader.NextRawPart) | The quoted-printable payload `=41` remained encoded. | Verify raw bytes, header order, original boundary spans and borrowing independently. |
| [Raw XML tokens](https://pkg.go.dev/encoding/xml#Decoder.RawToken) | The attribute spelling `&#65;` and leaf spelling `&#x41;` both became `A`. | Test lexical and typed views separately. Keep source offsets for original references. |

Also consult [byte slices](https://pkg.go.dev/bytes), [hash state](https://pkg.go.dev/hash#Hash), [HMAC](https://pkg.go.dev/crypto/hmac), [network I/O and lookup](https://pkg.go.dev/net), [TLS configuration](https://pkg.go.dev/crypto/tls#Config), [time](https://pkg.go.dev/time) and [heaps](https://pkg.go.dev/container/heap). Recheck the selected toolchain when a change starts. Keep ordinary Go lookup separate from the [configured DNS track](roadmap.md#configured-dns).

### Additional Go 1.25 choices

Use [testing/synctest](https://pkg.go.dev/testing/synctest) for deterministic timer and cancellation tests with in-memory events. Keep [real socket tests separate](adr/0002-poll-and-lifetime.md#timer-tests). Use [runtime.Callers](https://pkg.go.dev/runtime#Callers) only in opt-in [reference diagnostics](adr/0001-shared-buffers.md#reference-diagnostics). Defer [unique](https://pkg.go.dev/unique) pending measurements on bounded vocabularies. [Weak references](https://pkg.go.dev/weak) cannot enforce cache expiry or retained-byte budgets.

### Go-only structured logging

[ADR 0003](adr/0003-structured-logging.md) adds a standard-library-only core facade and adapter SPI in change 78. Use `context`, `io`, `time` and typed field values in the core. Evaluate and pin Uber Zap in `logging/zap`, rs/zerolog in `logging/zerolog`, and the same OpenTelemetry Trace API version in both adapter modules. Review direct and transitive Go 1.25 requirements and licenses in each module. This Go-only decision does not change the classification counts above.

The root module must not import either adapter or OpenTelemetry. An external root-only client with `GOWORK=off` must have none of those modules in its module list, package dependencies or compiled binary. Importing one adapter opts into its logger and OTel Trace API only. Test JSON parity, level filtering, writer ownership and failure, neutral trace extraction, asynchronous context capture, disabled allocation behavior and concurrent use in the owning module.

## Capability index

- [text-utilities](#text-utilities)
- [integrity-utilities](#integrity-utilities)
- [runtime-lifecycle](#runtime-lifecycle)
- [timer-scheduling](#timer-scheduling)
- [network-addresses](#network-addresses)
- [network-io](#network-io)
- [secure-sockets](#secure-sockets)
- [dns-messages](#dns-messages)
- [dns-resolution](#dns-resolution)
- [xml-utilities](#xml-utilities)
- [sip-uris](#sip-uris)
- [sip-message-envelope](#sip-message-envelope)
- [sip-header-fields](#sip-header-fields)
- [sip-multipart](#sip-multipart)
- [sip-transports](#sip-transports)
- [sip-routing](#sip-routing)
- [sip-endpoint](#sip-endpoint)
- [sip-authentication](#sip-authentication)
- [sip-non-invite-transactions](#sip-non-invite-transactions)
- [sip-invite-transactions](#sip-invite-transactions)
- [sip-dialogs](#sip-dialogs)
- [sip-registration](#sip-registration)
- [sip-invite-sessions](#sip-invite-sessions)
- [sip-invite-extensions](#sip-invite-extensions)
- [sip-nat-integration](#sip-nat-integration)
- [sip-event-subscriptions](#sip-event-subscriptions)
- [sip-event-publication](#sip-event-publication)
- [sip-presence](#sip-presence)
- [sip-dialog-events](#sip-dialog-events)
- [sip-message-waiting](#sip-message-waiting)
- [sip-message-composition](#sip-message-composition)
- [sip-message-requests](#sip-message-requests)
- [sip-transfer](#sip-transfer)
- [sip-session-recording](#sip-session-recording)

## text-utilities

[Requirement names, source links and change owners](coverage.md#text-utilities)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–4 | Adapt | Use byte spans and hex conversion. Apply the caller's escape set and capacity, keep literal plus signs and preserve the specified malformed escape. A general URL escaper changes the contract. |
| 5 | Direct | Use a slice with explicit bounds. Assignment shares the bytes, including embedded zeros. |
| 6–7 | Adapt | Use `copy` and `bytes.Clone`. Return the copied count without a trailing sentinel. |
| 8 | Adapt | Start with `bytes.Compare` and bounded subslices. Apply ASCII-only folding and prefix rules to the full counted range. |
| 9 | Direct | Use `bytes.Trim`, `TrimLeft` or `TrimRight` with the explicit six-character ASCII cutset. The result shares storage. |
| 10–14 | Adapt | Isolate the decimal prefix and sign before `strconv.ParseInt` or `ParseUint`. Return the value, consumed extent and syntax or range error. Omit unchecked zero-on-error conversion. Use `AppendUint` without a terminator. |
| 15–24 | Domain | Keep a cursor over the borrowed input. Use `bytes.IndexByte` for single delimiters. Byte-set edits, lookahead, quote pairs, folding, line state and error coordinates belong to the scanner. Return errors directly. |

## integrity-utilities

[Requirement names, source links and change owners](coverage.md#integrity-utilities)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–2 | Direct | Use `crypto/md5` and `crypto/sha1` with `hash.Hash.Write` and `Sum` into sufficient caller storage in the specified legacy profiles. |
| 3–6 | Direct | Use `crypto/hmac.New` with the selected hash. Construct a fresh MAC for a changed key. Check full results, incremental input and the long-key boundary. |
| 7–9 | Direct | Use `encoding/base64.StdEncoding` with `AppendEncode`, `AppendDecode`, `EncodedLen` and `DecodedLen` for valid padded input and documented sizing. |
| 10 | Adapt | Pass a zero-length view whose capacity is the writable destination extent to the append APIs. Use the actual returned length. The 05 tests verify both guard regions and the unused suffix, including empty input. |

## runtime-lifecycle

[Requirement names, source links and change owners](coverage.md#runtime-lifecycle)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–6 | Domain | Own services per endpoint. Preserve reverse cleanup and fresh state. Omit host-thread bookkeeping and balanced global startup. |
| 7–10 | Adapt | Wrap causes with `%w` and use `errors.Is` and `errors.As`. Omit status registries, native error packing and terminated status buffers. |
| 11–15 | Domain | Use private `sync` primitives for holds and synchronous last-release cleanup. A garbage collector cannot determine the required callback order or release result. |
| 16–23 | Domain | Associate holds with individual scheduler occurrences. Remove before invoking, release after callback and isolate rearms, cancellation and concurrent expiry delivery. |

## timer-scheduling

[Requirement names, source links and change owners](coverage.md#timer-scheduling)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–2, 4–15 | Domain | Own entry state, pending counts, duplicate rejection, cancellation, rearming and automatic delivery. Use `time.Timer` for wakeups. Omit public processing counts and poll limits. |
| 3 | Adapt | Use `time.Time.Add` at schedule time and expose the deadline as soon as the entry is pending. |
| 16–18 | Adapt | Use `container/heap` and `time.Time` comparisons. Select due entries in deadline order and bound internal batches. Preserve earliest deadline, remaining delay and absence. |

## network-addresses

[Requirement names, source links and change owners](coverage.md#network-addresses)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–4 | Direct | Use `netip.ParseAddr`, `Is4` or `Is6`, `As4` or `As16` and `String` for family-specific numeric values, byte order and round trips. |
| 5–15 | Adapt | Use `netip`, `net.SplitHostPort` and `strconv.ParseUint` for ordinary pieces. Handle omitted ports, wildcard compatibility, brackets, selected families and separate split versus lookup semantics. |
| 16 | Direct | Use `netip.ParseAddrPort` and `Addr.Zone` for bracketed numeric zones. |
| 17–20 | Adapt | Use `Addr.AppendTo`, `AddrPort.AppendTo` and `strconv.AppendUint`. Control brackets, IPv6 parsing policy and exact bounds without a spare byte. |
| 21 | Direct | `AddrPort.Compare` orders by address then port. Keep native and mapped address families distinct. |
| 22–26 | Adapt | Copy `netip` values, track any flow metadata separately, preserve destination scope on address-only edits and honor resolver-dependent mapping. |
| 27 | Direct | Use `net.Resolver.LookupNetIP` with `ip`, `ip4` or `ip6` for family selection. |
| 28–30 | Adapt | Limit and copy values into caller storage, preserve prior results and set host-only ports to zero. |
| 31–32 | Direct | Use `netip.AddrPortFrom`, `Port` and `Addr.IsUnspecified` on valid endpoints. |
| 33 | Direct | Use `netip.ParseAddr` for a matching literal and retain its family. |
| 34 | Adapt | Apply the tested host mapping policy. Do not silently unmap or synthesize a family unsupported by the selected profile. |
| 35–36 | Direct | Request `ip6` or `ip4` through `LookupNetIP` independently of endpoint parsing. |
| 37 | Direct | Use `os.Hostname`. |
| 38 | Adapt | Use `net.Interfaces` and interface addresses or a local route selection query. Honor family, availability and optional output. |

## network-io

[Requirement names, source links and change owners](coverage.md#network-io)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1 | Adapt | Select `udp4` or `tcp4` through `net`. Honor disabled TCP and omit separate unbound handles. |
| 2 | Adapt | Use `net.ListenUDP` or `net.ListenTCP` and `LocalAddr` for ordinary binding. Observe the bound port through the listener or socket. |
| 3 | Direct | Use `Close` and check reuse of the released local endpoint. |
| 4–5 | Adapt | Use `net.UDPConn` datagram operations. Use typed peers without address byte lengths. Test wildcard binds with mapped peers and check truncation per platform. |
| 6 | Adapt | Use `net.TCPListener.AcceptTCP`, `LocalAddr` and `RemoteAddr`. Check independent listener and connection lifetimes. |
| 7 | Direct | Use `net.TCPConn.Read` and `Write` and their byte counts for the stream. |
| 8–9 | Adapt | Use ordinary blocking I/O with cancellation. Exclude native would-block probes and option readback from the public API. |
| 10–20 | Domain | Reuse `net` for transfers and `sync` for exclusion. Track operation identities, automatic delivery, internal concurrency policy and retirement. Use completion injection only in tests. |
| 21–35 | Domain | Run bounded readers and serialize stream writes. Process data before EOF. Preserve suffixes, whole-send progress and close or cancellation callbacks with nonnegative counts and separate errors. |

## secure-sockets

[Requirement names, source links and change owners](coverage.md#secure-sockets)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–4 | Adapt | Use `crypto/tls.Config` and handshake contexts. Own deadlines and validate supported settings and callback policy. Apply the [authenticated defaults](architecture.md#transport-ownership). |
| 5 | Direct | Accept `tls.Certificate` and `x509.CertPool` values before negotiation for the local identity and separate trust roots. |
| 6 | Direct | Bind a registered TCP listener, inspect its bound address, then wrap accepted sockets with `tls.Server`. |
| 7–11 | Adapt | Use `tls.Conn.HandshakeContext` and `ConnectionState`. Map immediate and pending peer-local outcomes, endpoint information and separate verification flags. |
| 12–13, 15 | Adapt | Require chain and identity checks before publication. Keep diagnostic flags, underlying verification errors and bounded status messages available on failure. |
| 14 | Adapt | Use `tls.Config.ServerName` for DNS SNI. Omit the extension for an empty name or IP. Configurations that require native FIPS verification must use compatible SNI and reference identity. |
| 16 | Adapt | Use `x509.Certificate.VerifyHostname` for SAN semantics and enforce the required wildcard suffix length on eligible identities. |
| 17 | Adapt | Use `tls.Config.ClientAuth` to verify any requested client certificate with configured roots. Reject an absent certificate when the policy requires one. |
| 18 | Adapt | Use `tls.Config.VerifyConnection` or the completed backend state to build an independent snapshot before local establishment. Include the local role and attempt identity. Bound the [handshake decision wait](adr/0002-poll-and-lifetime.md#blocking-operations-and-verification) by cancellation and the handshake deadline. Apply a credentialed client's hook before selecting its client certificate. Map earlier verification failures from handshake errors. |
| 19 | Adapt | Attach accepted `tls.Conn` values to independent active socket registrations. Both directions remain usable after listener close. |
| 20–28 | Domain | Use `tls.Conn` with active socket budgets, directional deadlines, counted writes and read continuation. Preserve a plaintext suffix while continuing to read. Separate forced retirement from `CloseWrite` and distinguish raw EOF from a TLS closure alert. |

## dns-messages

[Requirement names, source links and change owners](coverage.md#dns-messages)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–7, 10–15 | Domain | Evaluated the BSD-3-Clause `golang.org/x/net/dns/dnsmessage` v0.50.0 codec. Complete flag preservation, exact record extents, class-sensitive decoding and the SRV target profile call for a separate packet walk. The local codec uses `encoding/binary`, `netip` and counted name decoding without adding a dependency. [Candidate API](https://pkg.go.dev/golang.org/x/net@v0.50.0/dns/dnsmessage) |
| 8–9 | Adapt | Use `bytes.Clone` or copy for borrowed payloads. Deep-copy retained sections selectively and preserve independently owned decoded storage. |
| 16–20 | Domain | Traverse supported CNAME chains, filter and order typed addresses and limit caller results. `netip` can represent each address. |

## dns-resolution

[Requirement names, source links and change owners](coverage.md#dns-resolution)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–8 | Domain | Use `net.UDPConn`, resolver-owned query storage and internal deadlines for configured exchanges. Control packet contents, automatic delivery, association, retries and probing beyond `net.Resolver`. |
| 9–18 | Domain | Maintain TTL and negative cache semantics, manual entries, reset generations and per-subscriber cancellation including requested synchronous notification. No additional cache for ordinary platform lookup. |
| 19–26 | Domain | `LookupSRV` supplies simple ordered targets. Full acceptance needs Additional records, answer status distinctions, family-specific follow-ups, aggregation and inline cached results. |

## xml-utilities

[Requirement names, source links and change owners](coverage.md#xml-utilities)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–9 | Adapt | Use bounded source spans. The Go 1.25.0 `encoding/xml` probe rejected valid Fifth Edition names and normalized lexical fields. Preserve original names, quoted bytes and references from exact-length input. Enforce a single root, borrowing and the specified whitespace rules. |
| 10–12 | Adapt | Use ordered slices and `bytes.Clone` to walk and duplicate detached subtrees with independent fields. |
| 13–17 | Domain | Supply ASCII lookup rules, omitted versus empty values, sibling order and synchronous predicates on the tree. |
| 18–22 | Adapt | Use bounded writes and the optional `xml.Header`. `MarshalTo` writes validated lexical bytes and preserves stored references. Count bytes and omit the terminator. |

## sip-uris

[Requirement names, source links and change owners](coverage.md#sip-uris)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–11, 13–24 | Domain | Parse and compare SIP components by operation context. Use exact slices, `strconv` and explicit TTL presence. Generic `net/url` parsing does not cover SIP parameter scope, header equality, escaping and rendering. |
| 12 | Direct | Compare parsed `netip.Addr` values by binary identity for the unscoped literals in this profile. |
| 25–42 | Domain | Implement TEL scope and number comparison, opaque forms and name-address grammar. Use bounded rendering without a trailing zero. |

## sip-message-envelope

[Requirement names, source links and change owners](coverage.md#sip-message-envelope)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–8 | Domain | Own start-line grammar, case-sensitive methods, version, status and SIP reason lookup. Use counted slices and `strconv` for individual tokens. |
| 9–19 | Domain | Keep ordered, repeatable rows and original spelling. `net/textproto.Reader.ReadMIMEHeader` canonicalizes into a map. Supply recovery, positions, diagnostics and standalone modes. |
| 20–25 | Adapt | Use borrowed slices and copy or `bytes.Clone` for independent method, body and row data. Accept exact slices without lookahead beyond the input. Preserve embedded zeros and distinguish absent bodies. |
| 26 | Domain | Invoke application duplication for custom body values. |
| 27–34 | Domain | Count encoded entity bytes, scan bounded CRLF with bytes and validate length with `strconv`. Split stream and datagram extent rules and handle compact aliases. |
| 35–38 | Domain | Bound the SIP envelope including any workspace. Propagate writer errors, emit actual entity counts and append no sentinel. |

## sip-header-fields

[Requirement names, source links and change owners](coverage.md#sip-header-fields)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–24 | Domain | Implement compact aliases, structural versus wire validation, address lists, Via, Contact and CSeq. Reuse `netip` and decimal conversions within the typed grammar. |
| 25–31 | Adapt | Use slices and `strconv` for lists and numeric fields. Keep empty rows, SIP separators, ranges, retry comments and extension syntax. |
| 32–34 | Domain | Preserve ordered repeated media parameters and custom comparison modes. A `mime.ParseMediaType` map loses order and can reject structural duplicates. |
| 35–39 | Domain | Freeze custom parser aliases per parser and keep compact output local to the writer. Apply the same dispatch and fallback across entry points. |
| 40–42 | Adapt | Use `strconv.AppendUint`, byte joins, slice references and `bytes.Clone` for generic values, shallow and deep copies. |

## sip-multipart

[Requirement names, source links and change owners](coverage.md#sip-multipart)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–4 | Adapt | Evaluate `mime/multipart.Writer.SetBoundary` and `Reader.NextRawPart` for conventional MIME. Enforce legal delimiter positions, complete framing and enclosing-boundary integrity. |
| 5–15 | Domain | Preserve physical and default types, ordered fields, transfer encoding and the shared raw entity including preamble and epilogue. `NextRawPart` can check payloads but cannot supply that entire borrowed representation. |
| 16–20 | Adapt | Reuse `mime/multipart` boundary generation where compatible. Apply construction defaults, supplied media metadata and ordered append rules. |
| 21–23 | Domain | Lookup by SIP media, field or Content-ID with start position and CID-specific escaping. |
| 24–35 | Domain | Bound all output, control per-part metadata, propagate custom writer and copy operations and preserve nested raw entities and empty typed parts. |

## sip-transports

[Requirement names, source links and change owners](coverage.md#sip-transports)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–6 | Domain | Own transport metadata, local loop classification, SIP framing and accepted versus immediate sends. Use `net` for addresses and the common framer for input. |
| 7–10, 12 | Adapt | Bound independent UDP readers by their socket reservations. Use `UDPConn.ReadFromUDPAddrPort` for the observed peer, including mapped addresses. Publish the exact selected SIP extent and preserve the original packet length and receive time. Keep configured publication separate from the actual bind. |
| 13–17 | Adapt | Use `UDPConn` deadlines to retire managed reads and return the open socket through scoped paused access. Retained restart clears caller deadlines, and replacement updates bind and publication after registration succeeds. |
| 18–19 | Adapt | Track graceful withdrawal and distinguish retained transport references from active receives. Close the UDP socket at destruction and wait for claimed state callbacks before endpoint module teardown. |
| 11 | Direct | Send one prepared packet through the network layer with `UDPConn.WriteToUDPAddrPort` on an unconnected socket. |
| 20–25 | Domain | Use the shared scheduler for loop transport delays, reflection, discard and failure injection. A stream pipe lacks these controls. |
| 26–39 | Adapt | Use `net.ListenTCP`, `Dialer.DialContext` and `TCPConn` through bounded active socket registrations. Maintain peer selection, provisional send admission, the ordered writer and idle and retirement events. Frame contiguous spans in bounded reader segments and account for pinned windows independently. |
| 40–49 | Adapt | Use authenticated `crypto/tls` plaintext through the common stream path. Reuse only under the same immutable client policy and peer. Publish detached local verification diagnostics, contain queued failure and retain counted inline results on idle established streams. |

## sip-routing

[Requirement names, source links and change owners](coverage.md#sip-routing)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–14 | Domain | Implement reversible strict and loose routing, hidden routes, transport preferences and SIPS constraints on the parsed message. |
| 15–16 | Adapt | Use `netip` for literals. Apply transport defaults, family selection and SIP port rules. |
| 17–23 | Domain | Use the configured DNS service for transport-specific queries, ordered SRV targets and fallbacks. `net.Resolver` alone cannot reproduce the controlled exchanges. |
| 24 | Adapt | Use `net.Resolver.LookupNetIP` directly for the lookup. Attach family-specific transport and SIP port without SRV discovery. |
| 25–28 | Domain | Coordinate inline results, pending tokens, cache behavior, replacement providers and reset. |
| 29–36 | Domain | Use observed `net` endpoints for Via annotations, immediate response flows, rport and maddr precedence and independently owned route candidates. |

## sip-endpoint

[Requirement names, source links and change owners](coverage.md#sip-endpoint)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–7 | Domain | Use `os.Hostname` and endpoint-owned services. Own automatic I/O and timer delivery, grouping, references and exit registration. Omit finite endpoint polling. |
| 8–22 | Domain | Use slices for stable hook order and bounded lists. Own module lifecycle, manual continuation, retained clones, vetoes and separate advertisement. |
| 23–29 | Domain | Use `crypto/rand` for fresh unpredictable identifiers and standard hash primitives where identity must be repeatable. Supply SIP constructors, role-dependent tags, defaults and copy rules. |
| 30–40 | Domain | Compose routing, transports and the shared codec. Transfer prepared references only on acceptance. Preserve operation-specific candidate selection, continuation and callback timing. |

## sip-authentication

[Requirement names, source links and change owners](coverage.md#sip-authentication)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–5 | Domain | Preserve typed challenge grammar, field order, copies and opaque information values using the SIP field layer. |
| 6–18 | Adapt | Reuse `crypto/md5`, `crypto/sha256`, `crypto/sha512.New512_256`, `encoding/hex` and `crypto/rand` within approved profiles. Select supported algorithms by policy independently of TLS. Supply Digest input construction, realm, qop, nonce and strict-route policy. |
| 19–27 | Domain | Implement resend identity, stale handling, delegation, challenge ordering and server lookup. The account source is external. |
| 28–30 | Adapt | Recompute using the selected hash and compare validated equal-length proof bytes with `crypto/subtle.ConstantTimeCompare`. Keep credential and algorithm errors distinct. |
| 31 | Application | The application decides authorization from verification results. No automatic response. |
| 32–37 | Domain | Own single-use challenge continuations and the named Bearer compatibility fields independently of Digest renewal. |
| 38 | Adapt | Use the approved mobile MILENAGE profile with `crypto/aes`, authenticated token validation and an application sequence policy. Standard Digest and `crypto/hmac` produce the protocol responses under explicit opt-in and native Go policy. |
| 39–40 | Application | Provide a scoped callback, retain credential data and propagate application refusal without a renewed request. |

## sip-non-invite-transactions

[Requirement names, source links and change owners](coverage.md#sip-non-invite-transactions)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–11 | Domain | Use typed map keys and shared lifetime primitives. Own matching, merge detection, protected lookup, termination and retirement. Acquire live handles atomically. |
| 12–29 | Domain | Use automatic one-shot deadlines. Implement state and event ordering, transport-dependent retransmission, suppression, response replay, wire restrictions and ownership. |
| 30–36 | Domain | Compose response construction, candidate failover and attempt reporting. Preserve or replace SIP identifiers according to the retry cause. |

## sip-invite-transactions

[Requirement names, source links and change owners](coverage.md#sip-invite-transactions)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–12 | Domain | Own INVITE-specific client timers, provisional processing, non-success ACK construction and retention. |
| 13–24 | Domain | Keep server replay, ACK matching, confirmation and both Accepted windows independent of successful ACK policy in the dialog. |
| 25–31 | Domain | Derive and associate CANCEL while using its own non-INVITE transaction and preserving both final outcomes. |

## sip-dialogs

[Requirement names, source links and change owners](coverage.md#sip-dialogs)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–15 | Domain | Key branches by SIP identities, sequence requests, maintain route sets and prepare successful ACKs with explicit holds. Preserve caller ownership on rejection. |
| 16–30 | Domain | Own usage dispatch, target refresh, remote capabilities, temporary references and transport binding. |
| 31–38 | Domain | Use standard hash functions for stable branch inputs where suitable. Apply forwarding eligibility, hop budget, Via changes and independent copy rules. |

## sip-registration

[Requirement names, source links and change owners](coverage.md#sip-registration)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–13 | Domain | Use shared URI, transaction and authentication operations. Model prepared REGISTER state, Contact edits and retained caller ownership on busy refusal. |
| 14–24 | Domain | Track retry cause, reservations, final outcome, destruction and special reserved unregister behavior. |
| 25–35 | Domain | Match bindings and optional markers, derive renewal intervals with `time.Duration` and the scheduler, expose transport and Service-Route. |

## sip-invite-sessions

[Requirement names, source links and change owners](coverage.md#sip-invite-sessions)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–22 | Domain | Coordinate transaction and dialog events, confirmation, ACK replay, BYE and CANCEL races, branch selection and retirement. |
| 23–27 | Domain | Expose application redirect decisions. Own candidate deduplication, ordering, resumption and terminal outcomes. |
| 28–38 | Domain | Use full SDP and multipart facilities. Own offer placement, preview isolation, answer commit and signaling for rejected content. |
| 39 | External | Use the handoff's Pion SDP version for full documents in both directions. Verify the actual INVITE and re-INVITE entities. |
| 40–50 | Domain | Coordinate modification overlap, collision retry, active state preservation, cancellation and dialog loss. |

## sip-invite-extensions

[Requirement names, source links and change owners](coverage.md#sip-invite-extensions)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–18 | Domain | Supply reliability negotiation, RSeq ordering, PRACK matching and SDP exchange precedence. |
| 19–32 | Domain | Model UPDATE eligibility, overlap, completion, recovery and target changes independently of INVITE. |
| 33–53 | Domain | Use the shared deadline scheduler for negotiated session expiry, refresher role, retry and cleanup. |
| 54–56 | External | Verify Pion SDP on reliable provisional, PRACK, UPDATE and timer-driven re-INVITE exchanges, including the trickle case. |

## sip-nat-integration

[Requirement names, source links and change owners](coverage.md#sip-nat-integration)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–5 | Domain | Use `netip` values for externally supplied endpoints. Preserve bind, publication, Contact and observed Via separately. |
| 6 | External | Use Pion SDP with externally supplied media values. Treat ICE, STUN and TURN packages as interoperability references. |
| 7–9 | Domain | Apply ICE scope, fallback and restart rules to full SDP supplied by the media boundary. |
| 10–20 | Domain | Negotiate trickle willingness per branch and tie early readiness to reliable or unreliable SIP progress. |
| 21–31 | Domain | Implement INFO carriage and the fragment grammar separately from full SDP. Track candidate generations, ordering, end markers, concurrency and later descriptions. |

## sip-event-subscriptions

[Requirement names, source links and change owners](coverage.md#sip-event-subscriptions)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–10 | Domain | Use the endpoint registry and codec. Own package matching, Event and Accept policy, SUBSCRIBE preparation and transfer of ownership. |
| 11–28 | Domain | Coordinate response and NOTIFY order, Timer N, identity, grant changes, cancellation, fetch and termination. |
| 29–44 | Domain | Implement notifier expiry, acceptance, confirmation, recovery and shared-dialog lifetime via existing transactions and timers. |
| 45–48 | Domain | Keep initial branch deadlines, package-specific multiplicity and GRUU selection distinct from renewal. |

## sip-event-publication

[Requirement names, source links and change owners](coverage.md#sip-event-publication)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–14 | Domain | Prepare PUBLISH through the existing endpoint and transaction APIs. Own operation intent, addressing, expiry, body and Via policy. |
| 15–28 | Domain | Maintain grants and conditional tags, ordered dispatch, transfer on admission including queueing, caller ownership on refusal, cancellation and callback timing. |
| 29–36 | Domain | Schedule renewals and use authentication continuations. Preserve publication-specific interval and failure semantics. |

## sip-presence

[Requirement names, source links and change owners](coverage.md#sip-presence)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–22 | Domain | Use the subscription and multipart layers. Select formats by package policy, expose candidate state and commit only upon acceptance. |
| 23–29 | Adapt | Use `encoding/xml` for namespace-aware semantic checks and time for timestamps. Validate PIDF order and priority precision. Use the lexical tree for raw operations and borrowing. |
| 30–38 | Domain | Supply typed PIDF projections and the separate XPIDF compatibility vocabulary. Preserve ownership across document edits. |
| 39–42, 44–48 | Domain | Implement RPID person, tuple projection and note precedence rules on the shared tree. |
| 43 | Adapt | Use `xml.EscapeText` and decoded character data for typed notes while preserving original references in the raw tree. |
| 49 | Adapt | Use `time.Time.UTC` and `AppendFormat` with `time.RFC3339`. Sample through the configured clock only for automatic timestamps. |
| 50–51 | Domain | Build subscription-independent PIDF using caller IDs. Preserve retained tuple identity on conditional replacement. |

## sip-dialog-events

[Requirement names, source links and change owners](coverage.md#sip-dialog-events)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–5 | Domain | Use event registration and subscription construction with the dialog package identity and expiry. |
| 6–14 | Domain | Project the first dialog from the shared XML tree, preserve the full document and commit only accepted candidates. |
| 15 | Application | The application supplies XML and selects disclosed dialogs. Expose typed body and generic notification operations. |
| 16–17 | Adapt | Use `encoding/xml` and `strconv` for namespace, structure and version fields. Validate dialog-info vocabulary, identity and media type. |
| 18–21 | Application | Document and test notifier baselines, version sequencing and per-subscription application views separately from the library projection. |

## sip-message-waiting

[Requirement names, source links and change owners](coverage.md#sip-message-waiting)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–17 | Domain | Supply message-summary package negotiation, raw delivery, renewal, remembered content and terminal handling over the event framework. |
| 18–21 | Application | The application owns the grammar, counts, mailbox policy and freshness. Test byte-preserving reuse and replacement. Do not add a mailbox parser. |

## sip-message-composition

[Requirement names, source links and change owners](coverage.md#sip-message-composition)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–7, 9–15 | Adapt | Use `encoding/xml`, `strconv` and compatible time parsing for semantic fields. Check XML Schema dateTime separately from RFC 3339. Validate sequence, extensions, presence and bounds. |
| 8 | Direct | Use `xml.EscapeText` for legal character data in the media hint. |
| 16 | Application | Each library operation is synchronous. The messaging application owns inactivity and refresh timers. |

## sip-message-requests

[Requirement names, source links and change owners](coverage.md#sip-message-requests)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–11 | Domain | Use the generic endpoint, dialog and non-INVITE layers. Enforce MESSAGE-specific header, body, response and capability behavior. |
| 12, 14–17 | Application | Expose final status, timing, wire size and headers. The application controls interpretation, expiry, overlap, size policy and stopping composition indications. |
| 13 | Adapt | Use time for Date rendering where needed and the SIP header layer for Date and Expires. Keep the sender's choice of values. |

## sip-transfer

[Requirement names, source links and change owners](coverage.md#sip-transfer)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–10 | Domain | Compose REFER addressing, admission and response policy with the dialog and subscription APIs. |
| 11 | Application | The application authorizes and executes the referenced action. The library must leave the existing call intact. |
| 12–23, 38 | Domain | Supply implicit subscriptions, fork handling, sipfrag, rate control, optional profile boundaries and SUBSCRIBE admission. |
| 24–37 | Domain | Verify Replaces against guarded dialog state. Require application authorization and order replacement actions correctly. |

## sip-session-recording

[Requirement names, source links and change owners](coverage.md#sip-session-recording)

| Requirements | Strategy | Reuse and remaining responsibility |
| --- | --- | --- |
| 1–11 | Domain | Classify recording roles in a separate dialog. Combine INVITE policy, multipart, labels and initial metadata verification. |
| 12 | External | Use Pion SDP for recording offer and answer interoperability. |
| 13–19 | Domain | Distinguish zero media from absent SDP, preserve labels and directions and apply the recording media types and multipart rules. |
| 20–21 | Application | Use XML tools for metadata supplied by the application. Check stable identity and conflicts across sources in application-facing fixtures. |
| 22–29 | Domain | Coordinate recording updates with UPDATE and re-INVITE. Preserve transient metadata, rejection, notification and replay semantics. |
| 30–32 | Application | Provide signaling for application-managed snapshot baselines, requests and separate responses. Receiving a request cannot create the snapshot automatically. |
| 33 | Domain | Apply recording-specific extension and body failures. |
| 34 | Adapt | Use `crypto/tls` and `crypto/x509` through the existing secure transport. The deployment selects mutual authentication and required protection. |
