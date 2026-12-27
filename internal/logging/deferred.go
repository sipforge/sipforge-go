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

// LogCaptured stages an event without invoking the backend while the batch is
// held. A nil or released batch emits synchronously. An exhausted batch
// discards additional records without affecting the operation it observes.
func (d *Deferred) LogCaptured(logger Logger, trace TraceContext, level Level, component, operation, message string, fields ...Field) {
	if d == nil {
		logger.LogCaptured(trace, level, component, operation, message, fields...)
		return
	}
	if !logger.Permits(level) {
		return
	}
	d.mu.Lock()
	if !d.released {
		if len(d.records) < maxDeferredRecords {
			d.records = append(d.records, deferredRecord{
				logger: logger, trace: trace, level: level, component: component,
				operation: operation, message: message, fields: slices.Clone(fields),
			})
		}
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	logger.LogCaptured(trace, level, component, operation, message, fields...)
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
		record.logger.LogCaptured(record.trace, record.level, record.component, record.operation, record.message, record.fields...)
	}
}
