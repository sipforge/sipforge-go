package endpoint

const maxReferenceStackDepth = 128

// ReferenceDiagnosticsOptions enables bounded ownership diagnostics.
// A zero entry budget retains misuse detection and counts omitted records.
type ReferenceDiagnosticsOptions struct {
	// MaxEntries bounds the number of concurrent acquisition records.
	MaxEntries int
	// StackDepth bounds the number of stack frames per record, up to 128.
	StackDepth int
	// Report receives the endpoint's close snapshot. It runs synchronously
	// after module teardown and before exit callbacks. It must not call
	// Close on the endpoint producing the report.
	Report func(ReferenceReport)
}

// ReferenceReport contains independently owned reference metadata.
// Omitted counts active records outside the configured reporting budget.
type ReferenceReport struct {
	References []ReferenceInfo
	Omitted    int
}

// ReferenceInfo describes one recorded acquisition without retaining its
// resource or message contents. Stack contains program counters.
type ReferenceInfo struct {
	Kind       string
	Owner      string
	Generation uint64
	ID         uint64
	Stack      []uintptr
}

// publishReferenceReport must be called without holding the endpoint lock.
func (e *Endpoint) publishReferenceReport() {
	if e.references == nil || e.reportReferences == nil {
		return
	}
	snapshot := e.references.Snapshot()
	report := ReferenceReport{Omitted: snapshot.Omitted}
	if len(snapshot.References) > 0 {
		report.References = make([]ReferenceInfo, len(snapshot.References))
		for i, record := range snapshot.References {
			report.References[i] = ReferenceInfo{
				Kind:       record.Kind,
				Owner:      record.Owner,
				Generation: record.Generation,
				ID:         record.ID,
				Stack:      record.Stack,
			}
		}
	}
	e.reportReferences(report)
}
