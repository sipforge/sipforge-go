// Package frame tracks SIP frame ownership and shared storage quotas.
package frame

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
)

// ErrCapacity indicates that a hold would exceed the count or backing bytes limit.
var ErrCapacity = errors.New("SIP endpoint capacity exhausted")

// Quota limits retained frame holds and the capacity of their backing storage.
// A quota and its frames can outlive the receiving endpoint.
type Quota struct {
	mu         sync.Mutex
	maxHolds   int
	maxBytes   int
	holds      int
	bytes      int
	generation uint64
	references *lifetime.Diagnostics
}

// NewQuota creates an empty quota with the supplied limits and optional
// ownership diagnostics.
func NewQuota(holds, bytes int, references *lifetime.Diagnostics) *Quota {
	return &Quota{maxHolds: holds, maxBytes: bytes, references: references}
}

// NewStorage represents one backing allocation. The quota accounts for its
// capacity while one or more retained windows reference it.
func (q *Quota) NewStorage(capacity int) *Storage {
	return &Storage{quota: q, capacity: capacity}
}

// Usage reports retained backing bytes and holds at the time of the call.
func (q *Quota) Usage() (bytes, holds int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.bytes, q.holds
}

// Storage represents one allocation that can supply several independently
// parsed frame windows.
type Storage struct {
	quota    *Quota
	capacity int

	// Protected by quota.mu.
	generation uint64
	holds      int
}

// Capacity returns the size of the represented backing allocation.
func (storage *Storage) Capacity() int { return storage.capacity }

// Borrow associates a parsed read-only message and its counted wire bytes
// with this storage. The receiver must end the borrow after dispatch.
func (storage *Storage) Borrow(message *sip.Message, wire []byte) *Backing {
	return &Backing{storage: storage, message: message, wire: wire[:len(wire):len(wire)]}
}

// Backing represents one frame window in a shared storage allocation.
type Backing struct {
	storage *Storage
	message *sip.Message
	wire    []byte

	// Protected by storage.quota.mu.
	holds    int
	detached bool
}

// Ref owns one hold on the original immutable frame. It keeps the
// parsed message and backing storage live without holding the transport.
// Use it by pointer and synchronize handoff across goroutines. Release must
// not race reads through this handle or its borrowed views.
type Ref struct {
	backing   atomic.Pointer[Backing]
	reference *lifetime.State
}

// Message borrows the same read-only representation received by the hook.
// The view expires when this reference is released. Finish all reads first.
func (f *Ref) Message() *sip.Message {
	if f != nil {
		if backing := f.backing.Load(); backing != nil {
			return backing.message
		}
	}
	return nil
}

// FrameBytes borrows the counted SIP extent as read-only bytes until Release.
// Its capacity equals its length and excludes datagram surplus and following
// stream data.
func (f *Ref) FrameBytes() []byte {
	if f != nil {
		if backing := f.backing.Load(); backing != nil {
			return backing.wire
		}
	}
	return nil
}

// Release drops this frame hold, including after endpoint shutdown. Call it
// once after all readers finish. With reference diagnostics enabled, a second
// release panics before changing the quota.
func (f *Ref) Release() {
	if f == nil {
		return
	}
	if f.reference != nil {
		f.reference.Claim()
	}
	backing := f.backing.Swap(nil)
	if backing == nil {
		return
	}
	storage := backing.storage
	q := storage.quota
	if f.reference != nil {
		q.references.Remove(f.reference.ID())
	}
	q.mu.Lock()
	backing.holds--
	storage.holds--
	q.holds--
	if storage.holds == 0 {
		q.bytes -= storage.capacity
	}
	q.mu.Unlock()
}

// Retain acquires one hold before the borrow ends. It pins the whole storage
// allocation and charges its capacity only on the first outstanding hold.
// A failed retention leaves the borrow readable.
func (backing *Backing) Retain() (*Ref, error) {
	storage := backing.storage
	q := storage.quota
	q.mu.Lock()
	if backing.detached {
		q.mu.Unlock()
		return nil, errors.New("receive frame borrow has ended")
	}
	if q.holds >= q.maxHolds || (storage.holds == 0 && storage.capacity > q.maxBytes-q.bytes) {
		q.mu.Unlock()
		return nil, ErrCapacity
	}
	if storage.holds == 0 {
		q.bytes += storage.capacity
	}
	if storage.generation == 0 && q.references != nil {
		q.generation++
		storage.generation = q.generation
	}
	generation := storage.generation
	backing.holds++
	storage.holds++
	q.holds++
	q.mu.Unlock()

	ref := new(Ref)
	if q.references != nil {
		ref.reference = q.references.Add("frame", generation, "frame hold")
	}
	ref.backing.Store(backing)
	return ref, nil
}

// EndBorrow prevents further retention. It returns true if this frame window
// has no outstanding holds. Use Storage.Pinned to check other windows.
func (backing *Backing) EndBorrow() bool {
	q := backing.storage.quota
	q.mu.Lock()
	defer q.mu.Unlock()
	backing.detached = true
	return backing.holds == 0
}

// Pinned reports whether any retained frame window references this storage.
func (storage *Storage) Pinned() bool {
	if storage == nil {
		return false
	}
	q := storage.quota
	q.mu.Lock()
	defer q.mu.Unlock()
	return storage.holds != 0
}
