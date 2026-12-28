package dialog

import (
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// Branch holds the current snapshot and storage charge of one registered
// dialog. Keep access under the owner's lock and do not copy it after
// admission. Change the key and retained header or URI storage with
// Registry.Replace so lookup and storage accounting stay consistent.
type Branch struct {
	Info     Info
	bytes    int
	extra    int
	admitted bool
}

// Registry indexes dialog branches and tracks charges for their retained
// storage. The zero value is empty and ready to use. The owner serializes
// access and supplies the same value and Branch throughout a registration.
// The zero value of R denotes absence. Do not copy a Registry after use.
type Registry[R comparable] struct {
	byKey      map[Key]R
	terminated map[R]Key
	records    int
	bytes      int
	generation uint64
}

// Find returns the live branch for the exact key, or the zero value of R.
func (r *Registry[R]) Find(key Key) R {
	return r.byKey[key]
}

// Len returns the number of registered branches, including branches with
// incomplete keys and retired branches whose owners still hold them.
func (r *Registry[R]) Len() int {
	return r.records
}

// Bytes returns the charge for retained branches and separate reservations.
func (r *Registry[R]) Bytes() int {
	return r.bytes
}

// Charge adjusts the charge for storage reserved independently of an
// admitted branch. The owner checks available capacity and reverses the
// charge when it releases that reservation.
func (r *Registry[R]) Charge(delta int) {
	r.bytes += delta
}

// Admit adopts info and accounts for additional branch storage in extra.
// A successful call returns a generation and indexes a complete key. A
// failure leaves the registry and branch unchanged.
func (r *Registry[R]) Admit(value R, branch *Branch, info Info, extra, maxRecords, maxBytes int) (uint64, error) {
	var zero R
	switch {
	case branch == nil || branch.admitted || value == zero:
		return 0, ErrInvalid
	case r.records >= maxRecords:
		return 0, ErrCapacity
	case r.byKey[info.Key] != zero:
		return 0, ErrInvalid
	}
	if err := info.ValidateIdentity(); err != nil {
		return 0, err
	}
	size, err := countBytes(info, extra, maxBytes-r.bytes)
	if err != nil {
		return 0, err
	}
	*branch = Branch{Info: info, bytes: size, extra: extra, admitted: true}
	r.records++
	r.bytes += size
	r.generation++
	r.index(info.Key, value)
	return r.generation, nil
}

// Replace adopts a new owned snapshot for an admitted branch. It can
// complete an incomplete key. A capacity or identity error leaves the
// prior snapshot, charge and index intact.
func (r *Registry[R]) Replace(value R, branch *Branch, info Info, maxBytes int) error {
	if branch == nil || !branch.admitted || branch.Info.State == Terminated {
		return ErrState
	}
	if err := info.ValidateIdentity(); err != nil {
		return err
	}
	oldKey, key := branch.Info.Key, info.Key
	if info.Role != branch.Info.Role || key.CallID != oldKey.CallID || key.LocalTag != oldKey.LocalTag ||
		(oldKey.RemoteTag != "" && key.RemoteTag != oldKey.RemoteTag) {
		return ErrInvalid
	}
	if existing, ok := r.byKey[key]; ok && existing != value {
		return ErrInvalid
	}
	size, err := countBytes(info, branch.extra, maxBytes-(r.bytes-branch.bytes))
	if err != nil {
		return err
	}
	if key != oldKey {
		r.unindex(oldKey, value)
		r.index(key, value)
	}
	r.bytes += size - branch.bytes
	branch.Info, branch.bytes = info, size
	return nil
}

func (r *Registry[R]) index(key Key, value R) {
	if !key.Complete() {
		return
	}
	if r.byKey == nil {
		r.byKey = make(map[Key]R)
	}
	r.byKey[key] = value
}

func (r *Registry[R]) unindex(key Key, value R) {
	if r.byKey[key] == value {
		delete(r.byKey, key)
	}
}

// Terminate removes a branch from ordinary lookup and marks its snapshot.
// With retainForReplacement it preserves a complete key for Replaces checks
// until Release. The branch remains charged until its owner releases it.
func (r *Registry[R]) Terminate(value R, branch *Branch, retainForReplacement bool) {
	if branch == nil || !branch.admitted {
		return
	}
	key := branch.Info.Key
	r.unindex(key, value)
	branch.Info.State = Terminated
	if retainForReplacement && key.Complete() {
		if r.terminated == nil {
			r.terminated = make(map[R]Key)
		}
		r.terminated[value] = key
	}
}

// Release removes the branch from all lookup indexes and drops its charges.
// The owner calls Release after its last reference is retired.
func (r *Registry[R]) Release(value R, branch *Branch) {
	if branch == nil || !branch.admitted {
		return
	}
	r.unindex(branch.Info.Key, value)
	delete(r.terminated, value)
	r.records--
	r.bytes -= branch.bytes
	*branch = Branch{}
}

// ChangeExtra adjusts a branch's charge for storage outside its snapshot.
// A capacity failure leaves the old charge in place.
func (r *Registry[R]) ChangeExtra(branch *Branch, delta, maxBytes int) error {
	if branch == nil || !branch.admitted {
		return ErrState
	}
	if delta < -branch.extra || delta > maxBytes-r.bytes {
		return ErrCapacity
	}
	branch.extra += delta
	branch.bytes += delta
	r.bytes += delta
	return nil
}

// ReplacesMatch returns the uniquely matching live or retired branch. The
// Call-ID is case-sensitive and the To and From tags compare by ASCII fold.
// If retained is supplied, it checks under the owner's lock that a matching
// branch remains retained. The zero value of R indicates absence or ambiguity.
func (r *Registry[R]) ReplacesMatch(replaces sip.ReplacesValue, retained func(R) bool) R {
	callID := string(replaces.CallID)
	var match, zero R
	consider := func(key Key, value R) bool {
		if key.CallID != callID || text.CompareFold([]byte(key.LocalTag), replaces.ToTag) != 0 ||
			text.CompareFold([]byte(key.RemoteTag), replaces.FromTag) != 0 {
			return true
		}
		if retained != nil && !retained(value) {
			return true
		}
		if match != zero {
			return false
		}
		match = value
		return true
	}
	for key, value := range r.byKey {
		if !consider(key, value) {
			return zero
		}
	}
	for value, key := range r.terminated {
		if !consider(key, value) {
			return zero
		}
	}
	return match
}

// ApplyInviteServerResponse advances an initial server branch for an accepted
// response. Failed establishment retires the ordinary index. A repeated
// response that leaves the phase unchanged returns false.
func (r *Registry[R]) ApplyInviteServerResponse(value R, branch *Branch, status int, retainForReplacement bool) bool {
	previous := branch.Info.State
	switch {
	case status == 100:
	case status < 200 && previous == Initial:
		branch.Info.State = Early
	case status >= 200 && status < 300 && previous != Terminated:
		branch.Info.State = Confirmed
	case status >= 300 && previous != Confirmed:
		r.Terminate(value, branch, retainForReplacement)
	}
	return branch.Info.State != previous
}
