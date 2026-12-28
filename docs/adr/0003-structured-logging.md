# ADR 0003. Add opt-in structured logging without default observability dependencies

**Approved and implemented.** [Change 78](../../openspec/changes/archive/2026-12-27-add-structured-logging/) follows change 73 and establishes the contract for subsequent changes. See the [architecture](../architecture.md), [roadmap](../roadmap.md) and [Go-only coverage](../coverage.md#go-only-cross-cutting-requirements).

## Context

SipForge needs useful operational diagnostics without making logging part of SIP correctness or imposing output on applications. Events must be structured, consistently leveled and safe for concurrent endpoint activity. Applications using distributed tracing need log correlation with their current OpenTelemetry span, including work completed asynchronously after the submitting call returns.

Logging must remain an explicit application choice. A client that imports only the root module and leaves logging unconfigured must not acquire Uber Zap, rs/zerolog or OpenTelemetry in its module graph, package dependency graph or compiled binary. Direct imports in the core, including imports selected through a runtime enum, cannot satisfy this constraint. Build tags can exclude compiled code but still leave logging modules in the core module graph.

The existing high-throughput and ownership requirements also apply to diagnostics. Logging must not retain received frames or caller contexts, write under shared state locks, create unbounded work or expose credentials and message content.

## Decision

### Internal facade and optional adapter modules

Use an immutable, concurrency-safe `internal/logging.Logger` facade at endpoint and service ownership boundaries. The root package exposes only the narrow configuration and adapter service-provider interface needed to connect an implementation. Backend-specific types do not appear in public SipForge APIs.

Provide two independent nested modules:

| Module | Implementation | Observability dependencies |
| --- | --- | --- |
| `github.com/sipforge/sipforge-go/logging/zap` | Zap JSON adapter | Zap and OpenTelemetry Trace API |
| `github.com/sipforge/sipforge-go/logging/zerolog` | Zerolog JSON adapter | Zerolog and OpenTelemetry Trace API |

The root module imports neither adapter nor OpenTelemetry. Its `go.mod` and `go.sum` contain no Zap, Zerolog or `go.opentelemetry.io/*` requirements. An application explicitly imports the selected adapter and passes its backend to `NewEndpoint`. An application importing both adapters deliberately includes both logger graphs; each endpoint still selects one backend.

Use a `go.work` for local development of the root and nested modules. Verify each module explicitly because root `./...` patterns do not cross module boundaries. Adapter releases must require a compatible root release and use the same selected OpenTelemetry Trace API version. This versioning obligation applies when tagged releases are introduced.

The proposed root API is reviewed in detail in change 78:

```go
type LogLevel int8

const (
    LogDebug LogLevel = -4
    LogInfo  LogLevel = 0
    LogWarn  LogLevel = 4
    LogError LogLevel = 8
)

type LoggingConfig struct {
    Backend LoggingBackend // nil disables logging.
    Level   LogLevel       // Zero selects Info.
    Output  io.Writer
}

type LoggingBackend interface {
    NewLoggingSink(LoggingConfig) (LoggingSink, error)
    TraceContext(context.Context) LogTraceContext
}

type LogTraceContext struct {
    TraceID, SpanID, TraceFlags string
    Valid                       bool
}

type LoggingSink interface {
    Enabled(LogLevel) bool
    Log(LogLevel, string, ...LogField)
}
```

Each adapter module exports a `Backend()` constructor. `LogField` has an explicit kind and typed constructors for strings, booleans, integers, durations and errors. Do not pass arbitrary objects, raw messages or bodies through a general `any` field.

The zero `LoggingConfig` constructs no sink, writer or worker and emits nothing. A non-nil backend requires a non-nil output. An invalid level or backend construction failure aborts endpoint construction before services start and returns a wrapped configuration error. The selected backend and level remain fixed for the endpoint lifetime.

### Records and output ownership

Both adapters emit one JSON object per event with the same logical fields:

- `time`: event time in UTC, formatted as RFC3339Nano;
- `level`: `debug`, `info`, `warn` or `error`;
- `msg`: a stable, low-cardinality description without interpolated dynamic values;
- `component`, `endpoint` and `operation` where applicable;
- typed domain fields and a classified `error` where applicable;
- `trace_id`, `span_id` and `trace_flags` when valid trace context exists.

Use lowercase hexadecimal trace and span IDs and two-digit hexadecimal trace flags. The internal facade validates the neutral trace representation before adding fields. Omit all three fields for absent or invalid context. The sink receives normalized fields without a `context.Context`, so extraction happens exactly once.

Writes are synchronous and serialized by the adapter. The application owns the `io.Writer`, including rotation, buffering and flushing. SipForge does not close the writer, emit to stderr/stdout as a fallback, enable implicit sampling, add automatic stack traces, or expose Fatal/Panic logging operations. Adapter write failures cannot change SIP state, admission, returned errors or callback outcomes and must not recursively generate another log event.

Call logging outside shared locks and state-owner critical sections. Check `Enabled` before formatting errors, addresses, durations or other values for a filtered event. Logging creates no goroutine or unbounded queue. Disabled logging performs no writer calls and allocates no log fields on the ordinary protocol path.

### Severity and event content

| Level | Required use |
| --- | --- |
| Error | A local failure terminates an endpoint, service or operation, an internal invariant fails, or teardown fails. Emit once at the boundary that handles the failure. Do not repeat an ordinary returned error at every layer. |
| Warn | Recovered degradation, resource exhaustion or overload, or a refusal or disconnect that deserves operational attention. Report TLS verification and security failures once per handshake or connection. |
| Info | Low-frequency lifecycle transitions such as endpoint or listener startup and successful close, or configured service activation and deactivation. Do not emit an Info event for every SIP message. |
| Debug | Detailed parse and framing rejection, routing candidates, protocol state transitions, retransmissions, duplicate suppression, timers, connection reuse and terminal protocol outcomes. |

SIP 4xx/5xx responses, CANCEL, BYE, duplicate retransmissions and ordinary timeouts are protocol outcomes rather than automatic Error events. Prefer an event at the layer that adds new diagnostic context over parallel entries in every layer.

Do not log raw SIP frames, Authorization or Proxy-Authorization values, Digest, Bearer or AKA material, passwords, SIP/XML/SDP bodies or URI userinfo. Do not copy arbitrary application callback error text into a record without classification. Use the safe operation, error category and existing typed error information.

Do not add Call-ID, dialog tags, branch values, full URIs or peer identity by default. Use valid trace context and safe internal operation or generation identifiers already owned by the relevant state. Any relaxation of this privacy policy requires a separate maintainer-reviewed design.

High-cardinality trace and internal operation identifiers are valid log fields. They are not metric labels. Existing counters and observers retain bounded label sets and remain independent of logging enablement.

### Trace correlation without a core OpenTelemetry dependency

Each adapter's `TraceContext` method uses [`trace.SpanContextFromContext`](https://pkg.go.dev/go.opentelemetry.io/otel/trace#SpanContextFromContext) and converts a valid span context to the neutral `LogTraceContext` value. Both adapters implement the same conversion rules. SipForge creates no spans, installs no SDK or global tracer provider, generates no trace identifiers and adds no logging or tracing SDK.

For synchronous emission, obtain trace context at the logging call so a current child span is observed. At asynchronous operation admission, capture the neutral value and store it with the operation's diagnostic state. Async completion uses that captured value without retaining the caller's `context.Context`, baggage, trace state or application objects. Incoming wire traffic has trace fields only when an approved application boundary supplies a context; no SIP wire propagation profile is introduced.

### Instrumentation boundaries and future changes

Change 78 instruments endpoint lifecycle, UDP, TCP, TLS and loop transport boundaries, framing and parse admission, routing and location, stateless sends, non-INVITE and INVITE transactions, dialogs and terminal completion. Pass the facade explicitly to internal services, including `internal/socket`. The standalone `sip` codec has no global logger; the endpoint reports codec outcomes at its own boundary. Higher packages use existing endpoint and operation boundaries rather than receiving an exported internal logger.

When a native server response locates a configured DNS hostname synchronously, the resolver uses the neutral trace already captured by the endpoint. Cache and admission diagnostics share the transaction's bounded deferred batch. If a native child action runs synchronously inside a parent transaction, release the batch only after the parent releases its lane. The configured resolver remains the owner of its sink.

Every subsequent protocol change must evaluate its new lifecycle, failure, overload and state-transition boundaries against this ADR. Add proportionate events and trace correlation where caller or operation context exists. Tests must establish required events and privacy rather than treating logging coverage as a task checkbox.

## Alternatives and consequences

A single core module with enum-selected direct Zap and Zerolog imports is simpler but makes both loggers core dependencies and cannot meet default dependency isolation. Build tags reduce compiled code under selected builds but leave module requirements and make configuration and verification more fragile. Separate adapter modules satisfy both runtime selection and dependency isolation at the cost of multi-module development and release coordination.

Direct backend calls throughout the library avoid an adapter SPI but couple protocol code to logger APIs and make parity, tracing and disabled-cost checks harder. The internal facade keeps these concerns at observability boundaries. The public SPI also permits an application-provided backend; such a backend owns equivalent concurrency, filtering and trace contracts.

The standard `log` and `log/slog` packages and Logrus were not selected as the two requested implementations. The approved adapters provide the requested Zap and Zerolog choices behind identical SipForge event semantics.

An asynchronous logging queue could isolate protocol workers from a slow writer, but it introduces queue bounds, drop reporting, flushing and shutdown races. Synchronous caller-owned output is the initial model. A future asynchronous mode requires a separate design for those semantics.

## Acceptance

- Build an external client with zero logging configuration and `GOWORK=off`. Its module list, package dependencies and compiled binary metadata contain no Zap, Zerolog or OpenTelemetry module. Repeat with each adapter alone and verify that only the selected logger, together with the OpenTelemetry Trace API, is added.
- Decode equivalent Zap and Zerolog output and compare time, severity, stable message, component, operation, domain and error fields. Test every threshold and the silent zero configuration.
- Verify exact lowercase trace IDs and flags, invalid-context omission, current child-span selection and neutral context capture for async completion. Core tests use a fake backend without importing OpenTelemetry; adapter tests construct independent OpenTelemetry span contexts without an SDK or collector.
- Exercise invalid configuration, construction rollback, two isolated endpoints, repeated close and no writes after close. Failing, short and concurrent writers do not panic, fall back to process output, recursively log or change protocol outcomes.
- Run real local UDP OPTIONS and TCP/TLS failure flows through public APIs and assert required lifecycle, transport, transaction and trace events. Secret canaries in URI userinfo, authentication fields and bodies never appear in output.
- Benchmark disabled, filtered Debug and enabled Debug paths. Disabled and filtered calls perform no writer operation and add no log-field allocation to the ordinary path.
- Run formatting, ordinary and race tests, vet, build and tidy checks for the root and each adapter module. Complete dependency and license review, strict OpenSpec validation and independent code review before marking change 78 review-ready.

## References

- [Uber Zap license](https://github.com/uber-go/zap/blob/master/LICENSE) — MIT.
- [rs/zerolog license](https://github.com/rs/zerolog/blob/master/LICENSE) — MIT.
- [OpenTelemetry Go Trace API](https://pkg.go.dev/go.opentelemetry.io/otel/trace#SpanContextFromContext).
- [OpenTelemetry Log Data Model](https://opentelemetry.io/docs/specs/otel/logs/data-model/) — severity and trace context fields.
