package logging

import (
	"context"
	"slices"
	"sync"
)

const maxDeferredRecords = 128

// Deferred holds a bounded diagnostic batch while protocol ownership forbids
// synchronous backend calls. Its zero value accepts records. Once released,
// subsequent records emit directly without buffering.
type Deferred struct {
	mu       sync.Mutex
	records  []deferredRecord
	released bool
}

type deferredRecord struct {
	logger                        Logger
	trace                         TraceContext
	level                         Level
	component, operation, message string
	fields                        []Field
	buildFields                   func([]Field) []Field
}

type deferredKey struct{}

// WithDeferred carries a diagnostic batch through owned operation contexts.
func WithDeferred(ctx context.Context, batch *Deferred) context.Context {
	if batch == nil {
		return ctx
	}
	return context.WithValue(ctx, deferredKey{}, batch)
}

// DeferredFrom returns the internal diagnostic batch attached to ctx.
func DeferredFrom(ctx context.Context) *Deferred {
	if ctx == nil {
		return nil
	}
	batch, _ := ctx.Value(deferredKey{}).(*Deferred)
	return batch
}

// Enabled reports whether an event is eligible for recording. A held batch
// checks only the configured level, without consulting the backend. A nil
// or released batch checks the sink as well.
func (d *Deferred) Enabled(logger Logger, level Level) bool {
	if !logger.Permits(level) {
		return false
	}
	if d != nil {
		d.mu.Lock()
		held := !d.released
		d.mu.Unlock()
		if held {
			return true
		}
	}
	return logger.Enabled(level)
}

// LogCaptured stages an event without invoking the backend while the batch is
// held. A nil or released batch emits synchronously. An exhausted batch
// discards additional records without affecting the operation it observes.
func (d *Deferred) LogCaptured(logger Logger, trace TraceContext, level Level, component, operation, message string, fields ...Field) {
	d.log(deferredRecord{
		logger: logger, trace: trace, level: level, component: component,
		operation: operation, message: message, fields: fields,
	})
}

// LogCapturedLazy delays appending fields until the sink admits the event.
// Check Enabled first, and capture only independent diagnostic values in
// buildFields. It must not retain protocol resources or caller contexts.
func (d *Deferred) LogCapturedLazy(logger Logger, trace TraceContext, level Level, component, operation, message string, buildFields func([]Field) []Field) {
	d.log(deferredRecord{
		logger: logger, trace: trace, level: level, component: component,
		operation: operation, message: message, buildFields: buildFields,
	})
}

func (d *Deferred) log(record deferredRecord) {
	if !record.logger.Permits(record.level) {
		return
	}
	if d == nil {
		record.emit()
		return
	}
	d.mu.Lock()
	if !d.released {
		if len(d.records) < maxDeferredRecords {
			record.fields = slices.Clone(record.fields)
			d.records = append(d.records, record)
		}
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	record.emit()
}

func (r deferredRecord) emit() {
	r.logger.logCaptured(r.trace, r.level, r.component, r.operation, r.message, r.fields, r.buildFields)
}

// Release makes the batch available to the backend without holding its lock.
// The protocol owner calls Release after relinquishing its own lane.
func (d *Deferred) Release() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.released = true
	records := d.records
	d.records = nil
	d.mu.Unlock()
	for _, record := range records {
		record.emit()
	}
}
