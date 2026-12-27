package transport

import (
	"iter"
	"maps"
	"slices"
)

type registeredTransport struct {
	generation uint64
	stream     bool
}

// Registry indexes transport registrations and preserves stream registration
// order. Its zero value is empty and ready to use. The owner serializes
// operations and iteration with admission and resource changes. Do not copy
// a Registry after first use.
type Registry[T comparable] struct {
	entries        map[T]registeredTransport
	streams        []T
	nextGeneration uint64
}

// Register indexes item and returns its registration generation. An item
// already indexed retains its generation and transport classification.
func (r *Registry[T]) Register(item T, stream bool) uint64 {
	if existing, ok := r.entries[item]; ok {
		return existing.generation
	}
	if r.entries == nil {
		r.entries = make(map[T]registeredTransport)
	}
	r.nextGeneration++
	r.entries[item] = registeredTransport{generation: r.nextGeneration, stream: stream}
	if stream {
		r.streams = append(r.streams, item)
	}
	return r.nextGeneration
}

// Delete removes item from the registry. Deleting an absent item has no effect.
func (r *Registry[T]) Delete(item T) {
	entry, ok := r.entries[item]
	if !ok {
		return
	}
	delete(r.entries, item)
	if entry.stream {
		index := slices.Index(r.streams, item)
		r.streams = slices.Delete(r.streams, index, index+1)
	}
}

// Len returns the number of registered items.
func (r *Registry[T]) Len() int { return len(r.entries) }

// All iterates over registered items in unspecified order. The caller must
// finish iterating before changing the registry.
func (r *Registry[T]) All() iter.Seq[T] { return maps.Keys(r.entries) }

// Streams iterates over streams in registration order. The caller must
// finish iterating before changing the registry.
func (r *Registry[T]) Streams() iter.Seq[T] { return slices.Values(r.streams) }

// StreamSnapshot copies the stream index in registration order. A snapshot
// copies item values and does not acquire any resources the items refer to.
func (r *Registry[T]) StreamSnapshot() []T { return slices.Clone(r.streams) }

// Earliest selects the registered item with the lowest generation that
// satisfies eligible. The predicate must leave the registry unchanged.
func (r *Registry[T]) Earliest(eligible func(T) bool) (item T, ok bool) {
	var generation uint64
	for candidate, entry := range r.entries {
		if eligible(candidate) && (!ok || entry.generation < generation) {
			item, generation, ok = candidate, entry.generation, true
		}
	}
	return item, ok
}
