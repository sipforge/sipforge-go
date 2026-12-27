## Context

Implement roadmap 06, handoff network-addresses 1–23 and 31–32, under the approved Go requirements for exact counted output and separation of parser and resolver policy. Retain the utility compatibility forms in their stated profiles. SIP URI and wire renderers will enforce their own grammar.

## Goals / Non-Goals

- Keep family, port, address bits, zone and required flow metadata distinct.
- Parse and render counted endpoint values using Go types and preserve direct standard-library operations.
- Scope this change to endpoint values and deterministic hostname conversion through a supplied lookup. The next change owns the built-in lookup and capacity/retention rules.

## Decisions

- Keep production in the root `sipforge` package. Use `netip.ParseAddr`, `Is4`, `Is6`, `As4`, `As16` and `Addr.AppendTo` directly for numeric conversion, family checks, network-order bytes and rendering. `AddrPort.Compare` orders ordinary unscoped values. `netip.AddrPortFrom`, `Port` and `Addr.IsUnspecified` cover port update and wildcard detection. Keep mapped IPv6 distinct from native IPv4. See [RFC 3493 §6.3](https://www.rfc-editor.org/rfc/rfc3493.html#section-6.3), [RFC 4291 §2](https://www.rfc-editor.org/rfc/rfc4291.html#section-2) and [RFC 5952 §§4–6](https://www.rfc-editor.org/rfc/rfc5952.html#section-4).
- `addressFamily` has `familyAny`, `familyIPv4` and `familyIPv6`. `splitAddress(text string, family addressFamily) (host string, selected addressFamily, port uint16, err error)` returns the bounded host text, family and port without consulting a resolver. Numeric IP syntax can identify the family using `netip.ParseAddr` independently of the platform backend. Bracketed hosts must be IPv6 literals and omit outer brackets in the result. A complete unbracketed IPv6 literal has port zero, including if its last group looks decimal. Reject malformed brackets, empty input, ports longer than five digits, signs, whitespace, service names and numeric overflow. An empty host before a colon selects IPv4 wildcard under inferred or explicit IPv4 family. Explicit IPv6 uses the IPv6 wildcard literal. Use `strings.Cut` for the additional omitted-port and bracket cases, and `strconv.ParseUint` for decimal range limits. Hostnames without an explicit family select IPv4 in this utility profile.
- `parseNetworkEndpoint(ctx context.Context, text string, family addressFamily, allowIPv6 bool, lookup func(context.Context, string, addressFamily) (netip.Addr, error)) (networkEndpoint, error)` builds a value from the split result. Literals and wildcards resolve locally. The lookup is used only for hostname input, follows the caller's context and must return an address in the selected family. A nil lookup leaves hostname input unresolved. Use the same error path for an unavailable or mismatched answer. The full parser also accepts `:::80` and `:::` as explicit IPv6 wildcard compatibility forms only in family inference with IPv6 enabled. This exception is limited to the full utility parser. Disabling IPv6 endpoint parsing leaves the split and numeric operations available.
- `networkEndpoint` has `addrPort netip.AddrPort` and `flow uint32`. The ordinary address value contains the zone as `Addr.Zone()` and stores IPv6 flow data as separate metadata. Complete copies use value assignment. `(networkEndpoint).withAddressFrom(source networkEndpoint) (networkEndpoint, bool)` copies only the source address bits if both values are valid and share a family. Preserve the receiver's zone, port and flow and return the receiver intact with false for an incompatible copy.
- `(networkEndpoint).appendText(dst []byte, withPort, bracketIPv6 bool) ([]byte, error)` appends using `Addr.AppendTo` or `AddrPort.AppendTo` and `strconv.AppendUint` where the two flag choices differ from the standard format. An invalid endpoint reports an error without changing the existing prefix. IPv6 brackets and port choices are independent. Retain a zone when rendering a scoped IPv6 value, consistent with RFC 4007 §11. The unscoped bracketed form is the round-trip contract with explicit ports. Append only counted bytes and preserve guard bytes and the unused suffix when storage has sufficient capacity.

## Handoff dispositions

| Source | Accepted Go behavior |
| --- | --- |
| 1–4 | Verify `netip.Addr` parsing, network-order bytes and text round trips directly. |
| 5–16, 20 | Preserve numeric and hostname inference, full versus split syntax, zones, selected families, port bounds and disabled IPv6 profile. Use controlled resolver results in this change. |
| 17–19 | Verify rendering flags, round trips and exact-length storage. Omit the terminated form and its spare byte. |
| 21–23, 31–32 | Use Go value comparison, assignment and address/port operations. Adapt the address-only copy to preserve zone and flow. |

## Risks / Trade-offs

- The IPv6 port-without-brackets formatting option can produce text that the parser reads as a bare IPv6 host. The unambiguous render-and-parse contract uses both flags.
- Storage may grow under the append contract when capacity is insufficient. Verify exact-length reuse and unused bytes with sufficient storage.
