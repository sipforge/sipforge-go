## Why

Applications need opt-in operational diagnostics with consistent severity, privacy and trace correlation. The Go architecture requires that a client using the root module alone acquire no logging or tracing dependencies.

## What Changes

- Add endpoint-local configuration, a typed adapter SPI and an internal logging facade.
- Provide independent Zap and Zerolog modules that extract OpenTelemetry trace context and emit equivalent structured JSON.
- Instrument the core endpoint, transport, codec admission, routing, send, transaction and dialog boundaries.
- Verify dependency isolation, synchronous writer behavior, trace correlation, wire privacy and the cost of disabled or filtered events.

## Capabilities

### New Capabilities

- `structured-logging` defines optional endpoint logging, adapter isolation, diagnostic events and safe correlation.

### Modified Capabilities

None.

## Impact

Adds `Config.Logging`, `internal/logging` and two opt-in nested Go modules. Existing protocol contracts and the root dependency graph are preserved. [ADR 0003](../../../docs/adr/0003-structured-logging.md) and its Go-only traceability row define the acceptance scope.
