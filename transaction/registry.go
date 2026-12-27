package transaction

import (
	"iter"
	"maps"
	"slices"
)

// MergeKey identifies matching server requests received on different paths.
// The zero key omits the transaction from the merged-request index.
type MergeKey struct {
	CallID  string
	FromTag string
	Method  string
	CSeq    uint32
}

// Registry indexes active transactions by wire identity and, where applicable,
// groups them by merged-request identity. The zero value is empty and ready
// to use. The owner serializes all access, including iteration, and handles
// admission limits and reference ownership. Do not copy a Registry after use.
type Registry[R comparable] struct {
	byKey      map[Key]R
	merged     map[MergeKey][]R
	bytes      int
	generation uint64
}

// Find returns the indexed value, or the zero value of R for an absent key.
func (r *Registry[R]) Find(key Key) R {
	return r.byKey[key]
}

// Related borrows the entries with the merged-request identity in insertion
// order. Read the slice under the owner's lock before changing the registry.
func (r *Registry[R]) Related(key MergeKey) []R {
	return r.merged[key]
}

// Entries returns an iterator over all indexed values in unspecified order.
// Keep iteration serialized with other access. The current entry can be
// removed during the iteration.
func (r *Registry[R]) Entries() iter.Seq[R] {
	return maps.Values(r.byKey)
}

// Len returns the number of indexed transactions.
func (r *Registry[R]) Len() int {
	return len(r.byKey)
}

// Bytes returns the charge for identities and additional live storage.
func (r *Registry[R]) Bytes() int {
	return r.bytes
}

// Charge adds a signed charge for storage outside the identity entries. The
// owner checks its limits before adding storage and reverses the charge when
// releasing that storage.
func (r *Registry[R]) Charge(delta int) {
	r.bytes += delta
}

// Insert publishes a transaction and returns its generation. The owner must
// check that key is absent and can admit the transaction before calling Insert.
func (r *Registry[R]) Insert(key Key, merge MergeKey, value R, bytes int) uint64 {
	if r.byKey == nil {
		r.byKey = make(map[Key]R)
	}
	r.byKey[key] = value
	r.bytes += bytes
	if merge != (MergeKey{}) {
		if r.merged == nil {
			r.merged = make(map[MergeKey][]R)
		}
		r.merged[merge] = append(r.merged[merge], value)
	}
	r.generation++
	return r.generation
}

// Remove retires the entry if key still identifies value. Supply the original
// merge key and byte charge from Insert. A stale or absent entry leaves the
// indexes and charges unchanged.
func (r *Registry[R]) Remove(key Key, merge MergeKey, value R, bytes int) bool {
	indexed, ok := r.byKey[key]
	if !ok || indexed != value {
		return false
	}
	delete(r.byKey, key)
	r.bytes -= bytes
	if entries := r.merged[merge]; len(entries) != 0 {
		if index := slices.Index(entries, value); index >= 0 {
			entries = slices.Delete(entries, index, index+1)
		}
		if len(entries) == 0 {
			delete(r.merged, merge)
		} else {
			r.merged[merge] = entries
		}
	}
	return true
}
