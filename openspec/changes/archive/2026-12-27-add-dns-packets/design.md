## Context

The configured DNS track needs DNS status flags, section boundaries, resource-record types and TTLs. The default endpoint continues to use its existing platform location path. [RFC 1035 §§3.1, 4.1](https://www.rfc-editor.org/rfc/rfc1035.html#section-4.1) · [RFC 2782](https://www.rfc-editor.org/rfc/rfc2782.html) · [RFC 4343 §§2–4](https://www.rfc-editor.org/rfc/rfc4343.html#section-2)

## Goals / Non-Goals

Build and decode the handoff's counted packet profile. Keep packet results independent of input and caller-controlled output sizing. Configured peers, network transport, retries and cache belong to later changes.

## Decisions

1. Evaluated the BSD-3-Clause `golang.org/x/net/dns/dnsmessage` API and the Go 1.25-compatible v0.50.0 sources. Its typed header exposes selected fields, which would require a parallel wire-prefix read to preserve the complete flags word. Its typed decoder also requires independent framing checks for Internet-class interpretation, exact known RDLENGTH and the uncompressed SRV target profile. Those checks already need the name and record traversal. Use a small standard-library codec for this boundary and retain the current module graph. [Candidate API](https://pkg.go.dev/golang.org/x/net@v0.50.0/dns/dnsmessage) · [Candidate license](https://pkg.go.dev/golang.org/x/net@v0.50.0/dns/dnsmessage?tab=licenses)
2. Use `Type`, `Class`, `Question`, `Record`, `SRVData` and `Packet` as owned values. Read and keep every flag and section in order. Decode the listed Internet record types and preserve all other record payloads as counted bytes. Numeric lengths include the original compressed extent.
3. Check header, section and record extents before allocation or traversal. Standard QUERY admits at most one question. Keep expanded names within the DNS bound and memoize validated suffixes within the 14-bit offset space. A pointer must lead outside its current occurrence. If the target has no validated suffix, decode it within an earlier opaque RDATA extent, which preserves references to names from records such as MX. A short query output buffer fails before writing. [RFC 9619 §4](https://www.rfc-editor.org/rfc/rfc9619.html#section-4)
4. `Packet.Clone` selectively owns all retained records. `ExtractIPv4` and `ExtractAddresses` write a validated ordered prefix into caller storage. Match names by ASCII case folding and preserve original spelling in the returned query name and immediate alias. The traversal permits at most two consecutive CNAME links.
5. ADR 0003 distinguishes this standalone codec from a network operation. Query construction, parsing and extraction return outcomes directly. They own no endpoint, sink, context or worker and produce no diagnostics. The configured resolver will own reply admission, retries, overload and terminal diagnostics.

## Risks / Trade-offs

Keep the representation and validation local to this packet profile. The handoff requires an uncompressed SRV target, which excludes legacy compressed SRV targets that a receiver may accept. Address extraction accepts complete, successful Internet responses and reads only the answer section. [RFC 3597 §4](https://www.rfc-editor.org/rfc/rfc3597.html#section-4)
