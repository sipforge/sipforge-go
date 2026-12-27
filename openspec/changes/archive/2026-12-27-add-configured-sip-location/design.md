## Context

The endpoint already owns location admission, cancellation, provider replacement and completion. Changes 19 and 20 supply the explicit DNS resolver and service aggregation. The approved SIP profile selects the service from the transport and omits NAPTR. [RFC 3263 §§4–5](https://www.rfc-editor.org/rfc/rfc3263.html#section-4)

## Goals / Non-Goals

Connect configured DNS to normal SIP location, including the location used by SIP send paths. Keep optional service lifetimes, general DNS packet values and SIP addressing policy separate.

## Decisions

1. Add `Config.DNSResolver *dns.Resolver` for explicitly configured DNS. The caller owns the resolver, including close and sharing between endpoints. The endpoint consumes a narrow internal interface for typed address and service lookup. Provider precedence and numeric and successful platform inline completion follow existing location behavior. The root API does not expose DNS packet values.
2. Select the existing transport preference with its secure and IPv6-specific rules. Explicit nonzero port queries A and AAAA, or only AAAA for an IPv6-specific transport. Ordinary address lookup succeeds with any usable requested family. When every requested family reports NXDOMAIN, preserve that DNS status. Return the original host and explicit port with zero priority and weight.
3. For an omitted port, query only the selected `_sip._udp.`, `_sip._tcp.` or `_sips._tcp.` service and disable the generic service fallback. Preserve usable target names, advertised ports, priority, weight and the selected transport's concrete socket family. Keep stable order within the endpoint candidate bound. Ignore unresolved advertised targets when another is usable. If all fail, preserve the DNS outcome without separate original-host fallback.
4. Trigger SIP address fallback only after an initial SRV NXDOMAIN, empty non-referral NOERROR or exhaustion of SRV retries. Preserve the original hostname and transport default port. Keep a sole root target, referral, unusable advertised endpoints and local failures distinct. Use the existing location token and its context to arbitrate outcomes. Cached DNS changes no inline timing contract. Apply the same candidate limits, close and cancellation behavior as other location paths.
5. The configured path uses an owned cancellation context with a neutral endpoint trace snapshot. Reuse endpoint location diagnostics for terminal outcomes and add a classified fallback transition where it adds context. Classify no service, name error, no addresses, truncation and local capacity safely. Leave query and socket diagnostics with the DNS resolver. Log no host, address, packet or raw error text. Keep diagnostic callbacks outside the endpoint and DNS locks. [ADR 0003](../../../docs/adr/0003-structured-logging.md)

## Risks / Trade-offs

The approved fixed service selection can miss an alternate transport or a service reachable only through NAPTR. Applications needing that selection can install their location provider. DNS probes and cached data belong to the supplied resolver, so an endpoint shutdown cancels just its own location requests.
