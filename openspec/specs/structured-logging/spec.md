# structured-logging Specification

## Purpose
Provide optional endpoint diagnostics through structured, privacy-preserving events and independently imported logging adapters.

## Requirements

### Requirement: Configure logging per endpoint

The endpoint SHALL default to silent logging with no sink, writer or worker. An enabled backend SHALL use the configured minimum level and a caller-owned writer. An invalid enabled configuration or a failed sink construction SHALL reject endpoint creation before services start.

#### Scenario: Enable logging on only one endpoint

- **WHEN** an application configures logging for one endpoint and uses zero logging configuration for another
- **THEN** only the configured endpoint SHALL write records
- **AND** closing the endpoint SHALL leave ownership of the writer with the caller

### Requirement: Isolate the optional adapter dependencies

The root module SHALL have no Zap, Zerolog or OpenTelemetry dependency in its module graph, compiled packages or binary. Zap and Zerolog SHALL be separate Go modules. Each SHALL depend on its selected logger and the common OpenTelemetry Trace API and SHALL preserve the root Go baseline.

#### Scenario: Build each external client with the workspace disabled

- **WHEN** an external client imports only the root module or one selected adapter with GOWORK off
- **THEN** its dependency graphs and binary SHALL contain observability dependencies only for the selected adapter, if any

### Requirement: Produce consistent structured records

Both adapters SHALL serialize synchronous writes to the configured output and emit equivalent JSON records with UTC RFC3339Nano time, lowercase level, stable message and typed fields. Debug, Info, Warn and Error SHALL follow the minimum level. A writer failure SHALL leave protocol outcomes unchanged and SHALL cause no fallback or recursive output.

#### Scenario: Observe the same event with either adapter

- **WHEN** adapters at the same minimum level receive the same typed event
- **THEN** both SHALL emit the same logical fields and suppress events below their thresholds

### Requirement: Correlate trace context without retaining the caller

An enabled synchronous event SHALL extract the current span when the event is written. Deferred work SHALL keep only a validated neutral trace value captured at admission. Valid correlation SHALL include lowercase trace ID, span ID and two-digit trace flags. Absent or invalid correlation SHALL omit all three fields.

#### Scenario: Finish an admitted send after the caller returns

- **WHEN** a caller submits a send with a valid child span and the transport completes later
- **THEN** its completion record SHALL use that captured trace value

### Requirement: Instrument core signaling and transport boundaries

Core diagnostics SHALL cover endpoint lifecycle, UDP, TCP, TLS and loop transports, framing and parsing, routing and location, stateless sends, non-INVITE and INVITE transactions, dialogs and terminal completion. Use a single owning boundary for each failure or state transition. Ordinary SIP outcomes SHALL follow the protocol severity rules in ADR 0003.

#### Scenario: Diagnose local signaling

- **WHEN** an endpoint exchanges an OPTIONS request or a local stream negotiation fails
- **THEN** available records SHALL identify their owning boundary, operation and safe result

### Requirement: Protect sensitive signaling inputs

Records SHALL exclude credentials, raw SIP frames, bodies, URI user information, peer identifiers and unclassified application error strings. Diagnostic state SHALL keep no borrowed receive frame or context. Default event fields SHALL omit SIP Call-ID, dialog tags and branch values.

#### Scenario: Receive a message containing independent secret canaries

- **WHEN** a request contains canaries in authorization, URI user information and the body
- **THEN** every emitted record SHALL exclude those canaries

#### Scenario: Log a local rejection with an opaque application error

- **WHEN** a caller-provided error participates in a recorded failure
- **THEN** diagnostic classification SHALL use a safe category without invoking the error's formatting or matching methods

### Requirement: Bound logging work and lifecycle

Logging SHALL create no goroutine or unbounded queue and SHALL call writers and backends outside shared locks. Native writers SHALL also run after the transaction lane or stream readiness gate is released. Disabled or filtered events SHALL perform no writer operation or log-field allocation on the ordinary path. Shutdown SHALL quiesce logging, and repeated close SHALL preserve the same observable lifecycle.

#### Scenario: Filter a detailed event before constructing fields

- **WHEN** logging is disabled or the level filters a Debug event
- **THEN** its ordinary processing SHALL avoid building event fields or calling the writer

#### Scenario: Block an individual diagnostic writer

- **WHEN** a writer blocks on a routed transaction or a connected stream diagnostic
- **THEN** native transaction retirement and ready-stream work SHALL remain available through their normal paths

### Requirement: Defer configured DNS diagnostics from native SIP lanes

A native SIP transaction using configured DNS SHALL keep synchronous DNS diagnostic output and trace extraction outside its transaction lane. An immediately run dependent transaction SHALL also defer output through release of its still-active outer lane. The implementation SHALL preserve inline query and send semantics and use only bounded neutral diagnostic state for delayed records.

#### Scenario: Block a cached Via maddr DNS diagnostic

- **WHEN** a server transaction responds through a Via maddr hostname and the configured DNS sink blocks while logging the cached reply
- **THEN** the transaction lane SHALL remain available for independent termination
- **AND** the diagnostic SHALL retain its safe admission correlation

#### Scenario: An accepted CANCEL triggers a cached INVITE final

- **WHEN** a CANCEL transaction synchronously starts the INVITE's 487 response and the configured DNS writer blocks
- **THEN** the outer CANCEL transaction SHALL remain available for independent termination
- **AND** the responses SHALL preserve their normal admission order and destinations

### Requirement: Gate Debug preparation at the owning boundary

The owner SHALL check the configured level before preparing Debug-only snapshots or computing diagnostic values. Direct emission SHALL check backend eligibility before constructing fields. Deferred events SHALL check backend eligibility and build fields only after releasing shared locks and protocol ownership. Mixed-severity decisions SHALL preserve eligible higher-severity events and their trace context.

#### Scenario: Suppress Debug at admission

- **WHEN** logging is disabled or the minimum level exceeds Debug
- **THEN** the owner SHALL skip Debug-only snapshots, formatting and field construction

#### Scenario: Defer a sink decision

- **WHEN** a transaction permits Debug and the sink filters it
- **THEN** the backend SHALL be consulted outside the lane and no event fields SHALL be built for the rejected record

### Requirement: Identify core diagnostic decisions

Core diagnostics SHALL identify transport refusals and failures, stateless send decisions, transaction state changes, actionable timer expirations, retransmission, duplicate suppression and dialog creation and state changes. Each decision SHALL have one owning boundary and follow ADR 0003 severity and privacy rules.

#### Scenario: Handle repeated traffic

- **WHEN** Debug is enabled and a server transaction absorbs a repeated request or postpones its replay
- **THEN** the diagnostic SHALL identify that decision without exposing request identifiers

#### Scenario: Act on a transaction timer

- **WHEN** Debug is enabled and expiration causes a retry, timeout or retirement
- **THEN** the transaction diagnostic SHALL distinguish the timer action from ordinary message processing
