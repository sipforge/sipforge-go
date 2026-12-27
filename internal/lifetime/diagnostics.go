package lifetime

import (
	"cmp"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// Diagnostics stores metadata only. Ownership states remain
// independent so report saturation cannot disable misuse detection.
type Diagnostics struct {
	mu      sync.Mutex
	limit   int
	depth   int
	nextID  uint64
	records map[uint64]Info
	omitted int
}

// Report is a detached snapshot of tracked acquisitions.
type Report struct {
	References []Info
	Omitted    int
}

// Info contains metadata for one acquisition without retaining its resource.
type Info struct {
	ID         uint64
	Kind       string
	Generation uint64
	Owner      string
	Stack      []uintptr
}

// State detects reuse of one tracked acquisition even when reporting is full.
type State struct {
	consumed atomic.Bool
	id       uint64 // zero when the record was omitted
}

// ID returns the acquisition identifier or zero for an omitted acquisition.
func (s *State) ID() uint64 { return s.id }

// Consumed reports whether the tracked ownership has already been claimed.
func (s *State) Consumed() bool { return s.consumed.Load() }

// Claim consumes the tracked ownership and panics on reuse.
func (s *State) Claim() {
	if !s.consumed.CompareAndSwap(false, true) {
		panic("sipforge: resource reference was already released or transferred")
	}
}

// NewDiagnostics bounds the number of records and stack depth.
func NewDiagnostics(limit, depth int) *Diagnostics {
	return &Diagnostics{limit: max(0, limit), depth: max(0, depth)}
}

// Add tracks an acquisition and captures an optional stack snapshot.
func (d *Diagnostics) Add(kind string, generation uint64, owner string) *State {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.records) >= d.limit || d.nextID == math.MaxUint64 {
		d.omitted++
		return &State{}
	}
	d.nextID++
	record := Info{ID: d.nextID, Kind: kind, Generation: generation, Owner: owner}
	if d.depth > 0 {
		stack := make([]uintptr, d.depth)
		n := runtime.Callers(3, stack) // Start above the acquisition helper.
		record.Stack = stack[:n]
	}
	if d.records == nil {
		d.records = make(map[uint64]Info)
	}
	d.records[record.ID] = record
	return &State{id: record.ID}
}

// Remove removes an acquisition record or decrements the omitted count.
func (d *Diagnostics) Remove(id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id == 0 {
		d.omitted--
		return
	}
	delete(d.records, id)
}

func (d *Diagnostics) updateOwner(id uint64, owner string) {
	if id == 0 {
		return
	}
	d.mu.Lock()
	record := d.records[id]
	record.Owner = owner
	d.records[id] = record
	d.mu.Unlock()
}

// Snapshot copies records and stack storage in acquisition order.
func (d *Diagnostics) Snapshot() Report {
	if d == nil {
		return Report{}
	}
	d.mu.Lock()
	report := Report{Omitted: d.omitted}
	if len(d.records) > 0 {
		report.References = make([]Info, 0, len(d.records))
		for _, record := range d.records {
			record.Stack = slices.Clone(record.Stack)
			report.References = append(report.References, record)
		}
	}
	d.mu.Unlock()
	slices.SortFunc(report.References, func(a, b Info) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return report
}
