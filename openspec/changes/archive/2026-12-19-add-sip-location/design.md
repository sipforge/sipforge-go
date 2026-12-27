# Design

## Context

Change 30 returns `RouteTarget` from URI and response routing. Change 31 covers [SIP routing requirements 15, 16, 24, 27 and 28 and the inline part of 25](../../../handoff/openspec/specs/sip-routing/spec.md#L200). The [approved resolution order](../../../docs/architecture.md#name-resolution) places the application override ahead of the platform path. The default profile uses only [platform address lookup](https://pkg.go.dev/net@go1.25.0#Resolver.LookupNetIP). Configured discovery is handled in change 77. [RFC 3263 §4](https://www.rfc-editor.org/rfc/rfc3263.html#section-4) defines SIP server location.

## Goals / Non-Goals

- Supply owned, bounded socket candidates and preserve location completion timing.
- Keep provider installation endpoint-local and treat provider ownership as caller-owned.
- Scope the built-in path to literals and platform addresses. Configured DNS, SRV policy, caches and transmission belong to their roadmap changes.

## Decisions

### Location values and endpoint methods

`LocationCandidate` holds `Name string`, `Address netip.AddrPort`, `Transport TransportType`, and `Priority, Weight uint16`. Use `Transport.Info()` for transport properties. The target's original reference host remains available in the original `RouteTarget` for later TLS identity selection. Retain the supplied literal spelling as a candidate name while choosing the effective IP family for actual sockets.

`LocationProvider` is a function with signature `func(context.Context, RouteTarget, func([]LocationCandidate, error))`. The bound completion closure carries correlation and can be called inline or after return. Providers may receive overlapping invocations and must honor cancellation. The first terminal result wins. A successful provider result has valid concrete socket addresses and supported network transport types. For a secure target, candidates must use secure transports independently of preference. Provider order, status and priority or weight are preserved. Copy the accepted prefix of the provider slice before invoking the caller. A provider can reuse its input slice after its completion call returns.

`Endpoint.SetLocationProvider(LocationProvider) error` installs the provider or restores built-in location when passed nil. It is valid while location is idle and the endpoint remains open. Busy replacement returns `ErrLocationBusy`.

`Endpoint.Locate(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error)) error` returns an admission error for an invalid context, empty host, absent completion, closed endpoint, pre-canceled context or exhausted operation capacity. Use `ErrInvalidLocation` for invalid input or unusable provider metadata. An admitted operation completes exactly once. Built-in lookup and any inline provider completion run before the method returns. Deferred provider completion may run concurrently and callers may retain its result slice. Application callbacks run outside endpoint locks. Call endpoint Close outside a provider or a completion.

### Built-in selection

With an explicit network type, use its protocol and default port. Select TLS when the target requires secure transport or the supplied transport flags are secure. Select TCP for an unspecified type with the reliable flag and UDP for an unspecified type with neither flag. Retain an explicit IPv6 restriction for name lookup, including when a secure requirement changes its protocol. Never select a local loop for built-in network lookup.

Use `netip.ParseAddr` for literals without calling a resolver. Use the existing host lookup adapter for names, choosing the dual address family or IPv6-only. Apply the actual socket family to each candidate, treating IPv4-mapped addresses as IPv4. Default ports are 5061 for TLS and 5060 for UDP/TCP. Keep the requested hostname on platform candidates. Place no SIP DNS state or background work on the default path. Treat a numeric unspecified address as unusable.

### Ownership and cancellation

`EndpointLimits.LocationRequests` bounds admitted operations and defaults to 128. `EndpointLimits.LocationCandidates` defaults to 64 and bounds each owned result. Both are positive after normalization. Cap provider results in their original order and cap built-in address lookup while retaining matching results.

Reserve a location under the endpoint guard, then call the provider or platform resolver outside the guard. The provider receives the caller's context values and deadline. Inline platform work stays on its submitting goroutine and uses the endpoint-owned cancellation signal and a deadline captured before admission. Deferred providers use a context cancellation callback so an ignored provider completion cannot indefinitely hold endpoint state. Claim completion once under the guard, then validate, copy and invoke the caller's callback outside the guard. Keep the operation counted until completion returns. Endpoint closure stops admission, cancels pending contexts and joins caller completions before module teardown. Detach the outer context bridge after retiring the operation from the endpoint. Provider internals and application state remain the caller's responsibility.

## Risks / Trade-offs

- Platform name resolution can block the submitting caller. The caller's deadline controls the operation, and endpoint closure cancels its child context.
- A provider can retain its completion after cancellation. A late call is ignored and cannot consume another operation's slot.
- The default address-only profile cannot select a SIP service advertised solely through SRV or NAPTR. A deployment can use its application provider while configured discovery remains a separate capability.
