package lifetime

import (
	"math"
	"slices"
	"sync"
)

// Resource is initially live with no references. Call Init to set
// diagnostics metadata before the first acquisition. Its methods may be
// used concurrently after publication. Do not copy it after first use.
type Resource struct {
	diagnostics *Diagnostics
	kind        string
	generation  uint64

	guard sync.Mutex
	mu    sync.Mutex
	refs  int

	retired       bool
	nextCleanupID uint64
	cleanups      []resourceCleanup
}

type resourceCleanup struct {
	id uint64
	fn func()
}

// Init sets immutable diagnostics metadata on a private, unused resource.
func (r *Resource) Init(d *Diagnostics, kind string, generation uint64) {
	r.diagnostics = d
	r.kind = kind
	r.generation = generation
}

// Generation returns the identifier supplied at initialization.
func (r *Resource) Generation() uint64 { return r.generation }

// Retired reports whether the last release has retired this resource.
// Cleanup callbacks may still be running.
func (r *Resource) Retired() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.retired
}

// RefCount reports the number of active references at the time of the call.
// It is intended for lifetime assertions in tests.
func (r *Resource) RefCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refs
}

// Retain creates a release obligation for an active resource.
func (r *Resource) Retain(owner string) (Ref, bool) {
	r.mu.Lock()
	if r.retired {
		r.mu.Unlock()
		return Ref{}, false
	}
	r.refs++
	r.mu.Unlock()

	ref := Ref{resource: r}
	if d := r.diagnostics; d != nil {
		ref.state = d.Add(r.kind, r.generation, owner)
	}
	return ref, true
}

// Acquire retains the resource and serializes access with other guarded
// acquisitions until Release.
func (r *Resource) Acquire(owner string) (Ref, bool) {
	ref, ok := r.Retain(owner)
	if !ok {
		return Ref{}, false
	}
	// Pin the resource before waiting for a competing guarded operation.
	r.guard.Lock()
	ref.guarded = true
	return ref, true
}

// AddCleanup registers a non-nil callback to run after final release.
// Callbacks run in reverse registration order outside the resource locks.
func (r *Resource) AddCleanup(fn func()) (uint64, bool) {
	if fn == nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired || r.nextCleanupID == math.MaxUint64 {
		return 0, false
	}
	r.nextCleanupID++
	id := r.nextCleanupID
	r.cleanups = append(r.cleanups, resourceCleanup{id: id, fn: fn})
	return id, true
}

// RemoveCleanup unregisters a callback if final release has yet to claim it.
func (r *Resource) RemoveCleanup(id uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, entry := range r.cleanups {
		if entry.id == id {
			r.cleanups = slices.Delete(r.cleanups, i, i+1)
			return true
		}
	}
	return false
}

func (r *Resource) dropReference() bool {
	r.mu.Lock()
	r.refs--
	if r.refs != 0 {
		r.mu.Unlock()
		return false
	}
	r.retired = true
	cleanups := r.cleanups
	r.cleanups = nil
	r.mu.Unlock()

	for _, entry := range slices.Backward(cleanups) {
		entry.fn()
	}
	return true
}

// Ref represents one release obligation. Copying it neither retains
// the resource nor grants a second release. Its owner finishes all guarded
// work before releasing it.
type Ref struct {
	resource *Resource
	state    *State
	guarded  bool
}

// Valid reports whether this value contains a resource reference. A tracked
// reference still contains its resource after consumption.
func (ref Ref) Valid() bool { return ref.resource != nil }

// IsTracked reports whether misuse detection is enabled for this reference.
func (ref Ref) IsTracked() bool { return ref.state != nil }

// Consumed reports whether a tracked reference was released or transferred.
func (ref Ref) Consumed() bool { return ref.state != nil && ref.state.Consumed() }

// Release consumes the reference. It returns true only when this call
// synchronously finalizes the resource.
func (ref Ref) Release() bool {
	r := ref.resource
	if state := ref.state; state != nil {
		state.Claim()
		r.diagnostics.Remove(state.id)
	}
	if ref.guarded {
		r.guard.Unlock()
	}
	return r.dropReference()
}

// Transfer consumes the submitted ordinary reference. The recipient owns
// its same release obligation. Guarded operations stay with their acquirer.
func (ref Ref) Transfer(owner string) Ref {
	if ref.guarded {
		panic("sipforge: cannot transfer a guarded resource reference")
	}
	if state := ref.state; state != nil {
		state.Claim()
		ref.resource.diagnostics.updateOwner(state.id, owner)
		ref.state = &State{id: state.id}
	}
	return ref
}
