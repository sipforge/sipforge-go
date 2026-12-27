## Context

Implement roadmap 07, handoff network-addresses 24–30 and 33–38. Keep the approved Go split between endpoint syntax and platform resolution. The IPv4-mapping conditions are resolver profiles, so verify availability and refusal through controlled answers rather than constructing a mapped result in the common lookup path.

## Goals / Non-Goals

- Preserve typed family selection, cancellation, copied results, mapped identity where known, and endpoint ports.
- Use only local interface inspection and deterministic fixtures in tests. Configured DNS and SIP routing have separate changes.

## Decisions

- `type hostLookup func(context.Context, string, string) ([]netip.Addr, error)` is the internal lookup seam for network selector and host. `lookupHost(ctx context.Context, host string, family addressFamily, dst []networkEndpoint, lookup hostLookup) (int, error)` requires a positive writable length and supports selectors `ip`, `ip4`, `ip6`. Reject an invalid family, empty host, cancelled context, resolver failure or a missing matching result without mutating destination. Copy at most `len(dst)` valid results in provider order, with port zero, and preserve the unused suffix. Use a matching parsed numeric literal directly. Forward a cross-family numeric query to the selected backend and accept only an actual result in the target family. Check context again after backend return before copying.
- A nil lookup selects the package's platform adapter using `net.DefaultResolver.LookupNetIP`. On Go 1.25.0 and 1.27.5, numeric IPv4 lookup via `LookupNetIP("ip4", "127.0.0.1")` yields a mapped representation because the resolver converts a 16-byte `net.IP` to `netip.Addr`. Apply its IPv4 representation normalization explicitly at that boundary for hostname results from `ip` or `ip4`. The `net` backend treats addresses with `IP.To4() != nil` as IPv4. Preserve explicitly typed mapped literals, cross-family numeric responses, and the typed addresses returned by injected resolvers. No backend answer is synthesized when a requested family is unavailable. See [Go resolver documentation](https://pkg.go.dev/net#Resolver.LookupNetIP), [RFC 3493 §6.1](https://www.rfc-editor.org/rfc/rfc3493.html#section-6.1) and [RFC 4291 §2.5.5.2](https://www.rfc-editor.org/rfc/rfc4291.html#section-2.5.5.2).
- `lookupEndpointHost(ctx context.Context, host string, family addressFamily) (netip.Addr, error)` adapts the built-in lookup to the full parser's single-address callback using bounded storage.
- `convertNetworkEndpoint(ctx context.Context, source networkEndpoint, target addressFamily, lookup hostLookup) (networkEndpoint, error)` requires an explicit target family and valid source. A same-family conversion copies the entire value without lookup. A different-family conversion asks the backend for the numeric source address in the selected family, preserves the original port and returns an invalid endpoint on error. Use the resulting address and its zone. Flow information from the source family is meaningful only on a same-family conversion.
- Use `os.Hostname` directly for the current host name. Use `loopbackInterface(family addressFamily, destination netip.Addr) (source netip.Addr, peer netip.Addr, err error)` for a matching-family numeric loopback destination. Inspect interfaces with `net.Interfaces`, restrict to up loopback interfaces and accept a matching loopback address from their `Addrs` collections. Report absence if unavailable. Return destination as a Go value so the caller can discard it independently. Do not query DNS or send packets. The endpoint IPv6 parsing policy does not alter lookup capabilities.

## Handoff dispositions

| Source | Accepted Go behavior |
| --- | --- |
| 24–26 | Preserve the complete same-family value and the port on cross-family success. Verify resolver-returned mappings and unavailable families separately. |
| 27–30, 33–36 | Use explicit family selection, positive destination length and copied results with port zero. Caller context controls platform lookup. IPv4 selection supplies the legacy lookup behavior and independent numeric IPv6 resolution remains available. |
| 37 | Verify direct `os.Hostname` usage. |
| 38 | Return matching loopback interface and destination values. Replace the optional destination pointer with an ignorable result. |

## Risks / Trade-offs

- Platform lookups allocate and return a backend-sized candidate slice. Limit what SipForge copies to caller storage. The configured DNS track owns wire-level size limits, caches and retry policy.
- Some environments lack an up loopback address in a particular family. Test available local interfaces and check the absence path when unavailable.
