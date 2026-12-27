## Context

The approved [ADR 0003](../../../docs/adr/0003-structured-logging.md) defines endpoint configuration, event boundaries, privacy, trace semantics and independent adapter graphs. Only this change instruments previously approved core behavior.

## Goals / Non-Goals

Provide a standard-library internal facade, matching JSON adapters and proportional diagnostics on core boundaries. Keep the Go 1.25.0 baseline. SIP wire propagation, new spans, tracing SDKs and asynchronous logging workers are outside scope.

## Decisions

1. Preserve the ADR configuration and SPI exactly. Root `LogLevel`, `LogTraceContext`, `LoggingConfig`, `LoggingBackend`, `LoggingSink` and typed field values also drive the internal facade. Each field has a `Key()` and `Kind()`, with accessors `StringValue()`, `BoolValue()`, `Int64Value()`, `Uint64Value()` and `DurationValue()` for the relevant explicit kind. An error field carries a stable, safe category.
2. The internal facade owns level filtering, common attributes, validation of trace values, and the neutral async capture. Endpoint creation validates the backend before enabling workers or modules. Low-frequency startup and closure use Info. Local failure or overload belongs to the layer adding diagnostic context. Build typed fields after filtering and record only stable messages and classified values.
3. On submission of asynchronous work, capture only the neutral trace value. Emit completion with the captured value after releasing shared locks. Synchronous sites use the current context. An endpoint owns its facade, and closure drains activity before the terminal lifecycle record.
4. Adapters serialize synchronous writer operations with private sinks and ignore output errors at the observational boundary. Encode timestamp, level and typed values with explicit settings. Use a structured category for errors and nanoseconds for duration fields. Never mutate process-global logger or trace settings.
5. The local workspace has the root and two independently importable adapter modules. The adapters pin Zap v1.27.0, Zerolog v1.34.0 and OpenTelemetry Trace API v1.15.0. The v1.15.0 upstream module graph contains the Trace API without the metric module introduced in v1.16.0. The external compatibility check also exercises an application that independently selects Trace API v1.40.0. Local adapter modules use the root checkout for development until a compatible released root exists. [Zap module](https://raw.githubusercontent.com/uber-go/zap/v1.27.0/go.mod) · [Zerolog module](https://raw.githubusercontent.com/rs/zerolog/v1.34.0/go.mod) · [OpenTelemetry v1.15.0 module](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/v1.15.0/go.mod) · [OpenTelemetry v1.16.0 module](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/v1.16.0/go.mod)
6. Cover endpoint and transport lifecycle, safe parse/framing failures, selected location outcomes, route preparation, stateless completion, transaction and dialog events. Do not retain wire inputs for observations or add observers whose only purpose is forwarding raw data. Keep existing counters separate.
7. For later OpenSpec changes, trace each new lifecycle, failure, overload and state-transition boundary to its ADR disposition and evidence in the change. Use existing root observations where they already cover the behavior.
8. A native transaction lane holds up to eight neutral diagnostic entries before releasing ownership. Terminal results and elevated failures have priority over intermediate Debug events. Records identify transaction generation and a sequence so consumers can order events even when released lanes write concurrently. A nested lookup or reentrant CANCEL feeds the owning lane and retains its own captured trace. Classify opaque application errors through stable categories using only known wrapper fields and sentinel identities.

## Risks / Trade-offs

Synchronous writer work consumes the submitting operation's time. Resource ownership and closed-state transitions must retain their normal ordering. Capture neutral metadata and run callback and writer work outside the shared state locks. Verify graph isolation separately from package and binary isolation because module requirements can persist without a compiled import.
