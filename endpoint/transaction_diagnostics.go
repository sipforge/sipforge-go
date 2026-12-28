package endpoint

import (
	"context"
	"slices"
)

// A transaction lane keeps a bounded diagnostic snapshot until it relinquishes
// protocol ownership. Backend calls and log fields belong to the released lane.
type transactionDiagnostics struct {
	trace            LogTraceContext
	events           []transactionDiagnostic
	finalSeen        bool
	sequence         uint64
	locationCapacity bool
}

type transactionDiagnostic struct {
	trace      LogTraceContext
	generation uint64
	sequence   uint64
	status     int
	level      LogLevel
	component  string
	operation  string
	message    string
	category   string
	state      string
	transport  string
	method     string
	candidates int
	role       TransactionRole
	timer      bool
	terminal   bool
}

func (e *Endpoint) captureTransactionTrace(ctx context.Context) LogTraceContext {
	if e.logger.Permits(LogError) {
		return e.logger.Capture(ctx)
	}
	return LogTraceContext{}
}

func (r *transactionRecord) transactionDiagnostics() *transactionDiagnostics {
	if r.diagnostics == nil {
		r.diagnostics = new(transactionDiagnostics)
	}
	return r.diagnostics
}

func (r *transactionRecord) setDiagnosticTrace(trace LogTraceContext) {
	if trace.Valid || r.diagnostics != nil {
		r.transactionDiagnostics().trace = trace
	}
}

func (r *transactionRecord) recordTransactionFailure(event TransactionEvent) {
	logger := r.endpoint.logger
	if !logger.Permits(LogError) {
		return
	}
	level, operation, message := LogError, "complete", "SIP transaction failed"
	if event.State != TransactionTerminated && event.AttemptedStatusCode < 200 {
		level, operation, message = LogDebug, "write", "SIP transaction write failed"
	}
	category := diagnosticErrorCategory(event.Err)
	switch category {
	case "canceled", "closed":
		level, message = LogDebug, "SIP transaction interrupted"
	case "capacity":
		level, message = r.diagnosticCapacityLevel(), "SIP transaction capacity exhausted"
	}
	if !logger.Permits(level) {
		return
	}
	status := event.StatusCode
	if event.AttemptedStatusCode != 0 {
		status = event.AttemptedStatusCode
	}
	r.recordDiagnostic(transactionDiagnostic{
		generation: r.resource.Generation(), role: r.Identity.Key.Role(), status: status,
		level: level, category: category, component: "transaction", operation: operation, message: message,
		terminal: event.State == TransactionTerminated || event.State == TransactionCompleted || event.State == TransactionAccepted,
	})
}

func (r *transactionRecord) recordTransactionDiagnostic(event TransactionEvent) {
	if event.Kind == TransactionTransportFailure {
		r.recordTransactionFailure(event)
		return
	}
	logger := r.endpoint.logger
	level, category := LogDebug, ""
	if event.State == TransactionTerminated && event.Err != nil && logger.Permits(LogWarn) &&
		diagnosticErrorCategory(event.Err) == "capacity" {
		level, category = r.diagnosticCapacityLevel(), "capacity"
	}
	if !logger.Permits(level) {
		return
	}
	entry := transactionDiagnostic{
		generation: r.resource.Generation(), role: r.Identity.Key.Role(), status: event.StatusCode,
		level: level, category: category, component: "transaction", operation: "complete",
		terminal: event.State == TransactionTerminated || event.State == TransactionCompleted || event.State == TransactionAccepted,
	}
	if event.State == TransactionTerminated {
		switch {
		case category == "capacity":
			entry.message = "SIP transaction capacity exhausted"
		case event.Kind == TransactionTimerTermination:
			entry.operation, entry.message, entry.timer = "timer", "SIP transaction termination timer expired", true
		case event.Err == ErrTransactionTimeout: //nolint:errorlint // Only the transaction's timeout sentinel sets this category.
			entry.message, entry.category, entry.timer = "SIP transaction ended", "timeout", true
		case event.Err == ErrInviteCancelled: //nolint:errorlint // Only the owned cancellation deadline sets this category.
			entry.operation, entry.message = "timer", "SIP transaction cancellation timer expired"
			entry.category, entry.timer = "canceled", true
		case event.Previous == TransactionNull || event.Previous == TransactionCompleted ||
			event.Previous == TransactionAccepted || event.Previous == TransactionConfirmed:
			return
		default:
			entry.message = "SIP transaction ended"
		}
	} else if event.StatusCode >= 200 && (event.State == TransactionCompleted || event.State == TransactionAccepted) {
		if r.transactionDiagnostics().finalSeen {
			return
		}
		r.diagnostics.finalSeen = true
		entry.message = "SIP transaction completed"
		if event.State == TransactionAccepted {
			entry.state = "accepted"
		} else {
			entry.state = "completed"
		}
	} else if event.Previous != event.State {
		entry.operation, entry.message = "transition", "SIP transaction advanced"
		switch event.State {
		case TransactionTrying:
			entry.state = "trying"
		case TransactionProceeding:
			entry.state = "proceeding"
		case TransactionCalling:
			entry.state = "calling"
		case TransactionConfirmed:
			entry.state = "confirmed"
		default:
			return
		}
	} else {
		return
	}
	r.recordDiagnostic(entry)
}

// A dialog may be created from a transaction callback. Use the same
// release boundary as synchronous child operations in that case.
func (e *Endpoint) logDialogCreation(d *Dialog, owner *transactionRecord, role TransactionRole, state string) {
	if owner == nil {
		if e.logger.Enabled(LogDebug) {
			e.logger.LogUntraced(LogDebug, "dialog", "create", "SIP dialog created",
				LogUint64("generation", d.record.resource.Generation()), LogString("role", diagnosticTransactionRole(role)), LogString("state", state))
		}
		return
	}
	if !e.logger.Permits(LogDebug) {
		return
	}
	owner.emitAfterActiveLane([]transactionDiagnostic{{
		generation: d.record.resource.Generation(), role: role, state: state,
		level: LogDebug, component: "dialog", operation: "create", message: "SIP dialog created",
	}})
}

// recordDialogTransitionLocked snapshots a branch transition in its owning
// transaction lane. A reference release alone has no SIP state transition.
func (r *transactionRecord) recordDialogTransitionLocked(dialog *dialogRecord, status int) {
	if !r.endpoint.logger.Permits(LogDebug) {
		return
	}
	entry := transactionDiagnostic{
		generation: dialog.resource.Generation(), role: dialog.Info.Role, status: status,
		level: LogDebug, component: "dialog",
	}
	// A callback can create the dialog and queue a response in this
	// same lane. Move its creation ahead of the first state change.
	if children := r.childDiagnostics; children != nil {
		for i, pending := range children.events {
			if pending.component == "dialog" && pending.operation == "create" && pending.generation == entry.generation {
				r.recordDiagnostic(pending)
				children.events = slices.Delete(children.events, i, i+1)
				break
			}
		}
	}
	switch dialog.Info.State {
	case DialogEarly:
		entry.operation, entry.message, entry.state = "early", "SIP dialog became early", "early"
	case DialogConfirmed:
		entry.operation, entry.message, entry.state = "establish", "SIP dialog established", "confirmed"
	case DialogTerminated:
		entry.operation, entry.message, entry.state = "terminate", "SIP dialog terminated", "terminated"
	default:
		return
	}
	r.recordDiagnostic(entry)
}

func (r *transactionRecord) recordTransactionAction(operation, message string, timer bool) {
	if !r.endpoint.logger.Permits(LogDebug) {
		return
	}
	r.recordDiagnostic(transactionDiagnostic{
		generation: r.resource.Generation(), role: r.Identity.Key.Role(), status: r.Phase.Status,
		level: LogDebug, component: "transaction", operation: operation, message: message, timer: timer,
	})
}

func (r *transactionRecord) recordLocationDiagnostic(trace LogTraceContext, candidates int, err error) {
	level, category, message := LogDebug, "", "SIP location completed"
	if err != nil && r.endpoint.logger.Permits(LogWarn) {
		message, category = "SIP location failed", diagnosticErrorCategory(err)
		if category == "capacity" {
			level = LogWarn
			r.transactionDiagnostics().locationCapacity = true
		}
	}
	if !r.endpoint.logger.Permits(level) {
		return
	}
	r.recordDiagnosticWithTrace(transactionDiagnostic{
		generation: r.resource.Generation(), role: r.Identity.Key.Role(), trace: trace,
		level: level, component: "routing", operation: "locate", message: message,
		candidates: candidates, category: category,
	})
}

func (r *transactionRecord) recordTransportSelection(trace LogTraceContext, transport TransportType) {
	if !r.endpoint.logger.Permits(LogDebug) {
		return
	}
	r.recordDiagnosticWithTrace(transactionDiagnostic{
		generation: r.resource.Generation(), role: r.Identity.Key.Role(), trace: trace,
		level: LogDebug, component: "routing", operation: "select", message: "SIP transport selected",
		transport: transport.Info().Protocol,
	})
}

func (r *transactionRecord) diagnosticCapacityLevel() LogLevel {
	if r.diagnostics != nil && r.diagnostics.locationCapacity {
		return LogDebug
	}
	return LogWarn
}

func (r *transactionRecord) recordDiagnostic(entry transactionDiagnostic) {
	if r.diagnostics != nil {
		entry.trace = r.diagnostics.trace
	}
	r.recordDiagnosticWithTrace(entry)
}

func (r *transactionRecord) recordDiagnosticWithTrace(entry transactionDiagnostic) {
	if !r.endpoint.logger.Permits(entry.level) {
		return
	}
	d := r.transactionDiagnostics()
	if entry.component == "transaction" {
		entry.method = diagnosticTransactionMethod(r.Identity.Key.Method())
	}
	d.sequence++
	entry.sequence = d.sequence
	d.appendDiagnostic(entry)
}

func (d *transactionDiagnostics) appendDiagnostic(entry transactionDiagnostic) {
	// A lane can drain several writes in one turn. Keep a bounded snapshot
	// and retain terminal transaction outcomes and higher-severity events
	// ahead of background Debug observations.
	const limit = 8
	if len(d.events) == limit {
		replace, priority := -1, entry.priority()
		for i, pending := range d.events {
			if p := pending.priority(); p < priority {
				replace, priority = i, p
			}
		}
		if replace >= 0 {
			copy(d.events[replace:], d.events[replace+1:])
			d.events[limit-1] = entry
		}
		return
	}
	if d.events == nil {
		d.events = make([]transactionDiagnostic, 0, limit)
	}
	d.events = append(d.events, entry)
}

func (entry transactionDiagnostic) priority() int {
	switch {
	case entry.level >= LogError:
		return 3
	case entry.level >= LogWarn:
		return 2
	case entry.terminal:
		return 1
	default:
		return 0
	}
}

func (r *transactionRecord) takeDiagnostics() []transactionDiagnostic {
	children := r.childDiagnostics
	r.childDiagnostics = nil
	if r.diagnostics == nil {
		if children != nil {
			return children.events
		}
		return nil
	}
	if children != nil {
		for _, event := range children.events {
			if event.component == "dialog" && event.operation == "create" && !event.trace.Valid {
				event.trace = r.diagnostics.trace
			}
			r.diagnostics.appendDiagnostic(event)
		}
	}
	events := r.diagnostics.events
	r.diagnostics.events = nil
	r.diagnostics.locationCapacity = false
	return events
}

func (r *transactionRecord) emitAfterActiveLane(events []transactionDiagnostic) {
	if len(events) == 0 {
		return
	}
	e := r.endpoint
	e.mu.Lock()
	if r.Lane.Active() {
		if r.childDiagnostics == nil {
			r.childDiagnostics = new(transactionDiagnostics)
		}
		for _, event := range events {
			r.childDiagnostics.appendDiagnostic(event)
		}
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	e.emitTransactionDiagnostics(events)
}

func (r *transactionRecord) markDiagnosticFailover() {
	if r.diagnostics == nil {
		return
	}
	for i := len(r.diagnostics.events) - 1; i >= 0; i-- {
		event := &r.diagnostics.events[i]
		if event.generation == r.resource.Generation() && event.message == "SIP transaction failed" {
			event.level, event.operation, event.message = LogWarn, "retry", "SIP transaction failed over"
			return
		}
	}
}

func (e *Endpoint) emitTransactionDiagnostics(events []transactionDiagnostic) {
	for _, event := range events {
		if !e.logger.Enabled(event.level) {
			continue
		}
		var buffer [7]LogField
		fields := append(buffer[:0], LogUint64("generation", event.generation), LogString("role", diagnosticTransactionRole(event.role)))
		if event.component == "transaction" {
			fields = append(fields, LogString("method", event.method), LogUint64("sequence", event.sequence))
		}
		if event.component == "routing" && event.operation == "locate" {
			fields = append(fields, LogInt64("candidates", int64(event.candidates)))
		}
		if event.transport != "" {
			fields = append(fields, LogString("transport", event.transport))
		}
		if event.status >= 100 && event.status <= 699 {
			fields = append(fields, LogInt64("status_code", int64(event.status)))
		}
		if event.state != "" {
			fields = append(fields, LogString("state", event.state))
		}
		if event.timer {
			fields = append(fields, LogString("trigger", "timer"))
		}
		if event.category != "" {
			fields = append(fields, LogErrorCategory("error", event.category))
		}
		e.logger.LogCaptured(event.trace, event.level, event.component, event.operation, event.message, fields...)
	}
}

func diagnosticTransactionRole(role TransactionRole) string {
	if role == TransactionServer {
		return "server"
	}
	return "client"
}

func diagnosticTransactionMethod(method string) string {
	switch method {
	case "INVITE", "ACK", "OPTIONS", "BYE", "CANCEL", "REGISTER", "SUBSCRIBE", "NOTIFY", "REFER",
		"PUBLISH", "MESSAGE", "INFO", "PRACK", "UPDATE":
		return method
	default:
		return "extension"
	}
}

func (e *Endpoint) logTransactionAdmission(err error) {
	if e.logger.Permits(LogWarn) && err != nil && diagnosticErrorCategory(err) == "capacity" {
		e.logUntracedDiagnosticError(LogWarn, "transaction", "admit", "SIP transaction capacity exhausted", err)
	}
}

func (r *transactionRecord) recordTransactionAdmission(err error) {
	if r.endpoint.logger.Permits(LogWarn) && err != nil && diagnosticErrorCategory(err) == "capacity" {
		r.recordDiagnostic(transactionDiagnostic{
			generation: r.resource.Generation(), role: r.Identity.Key.Role(), level: LogWarn,
			component: "transaction", operation: "admit", message: "SIP transaction capacity exhausted", category: "capacity",
		})
	}
}
