package dialog

import (
	"slices"

	"github.com/sipforge/sipforge-go/sip"
)

// UsageOptions supplies the receive and transaction callbacks of a
// dialog usage. D is the dialog handle, R the received scope, T the
// transaction handle, and E its event. Receive runs in ascending Priority
// order until a callback handles the request. OnTransaction receives server
// transaction events independently of receive handling. Callbacks borrow their
// arguments.
//
// Receive and unfiltered OnTransaction callbacks for one dialog are
// serialized. During either, do not recursively dispatch or perform
// synchronous transaction state transitions on the same dialog. Filtered
// OnTransaction runs afterward, outside the dialog's receive lane. It remains
// ordered per transaction and can overlap other transactions and receives.
// The filtered callbacks selected for a request remain with its transaction
// through settlement, including after the registration is released.
// A Receive callback sees a newly registered ordinary transaction in Null.
// Send a response from its Trying notification or afterward, once the
// transaction has captured its route.
type UsageOptions[D, R, T, E any] struct {
	Priority int
	// Method limits Receive and OnTransaction to the specified request or
	// transaction method. The zero value allows all methods.
	Method sip.MethodKind
	// Methods limits Receive and OnTransaction to any listed method kind.
	// Use it with a zero Method. Registration copies the list.
	Methods []sip.MethodKind
	// MethodToken limits Receive and OnTransaction to an exact extension
	// method token. Use it with zero Method and an empty Methods list.
	// Registration owns the token.
	MethodToken sip.Method
	// ConfirmedOnly enables a method-filtered usage after dialog success.
	ConfirmedOnly bool
	Receive       func(D, R) bool
	OnTransaction func(D, T, E)
	// ObserveACK receives a successful dialog ACK, even after its INVITE
	// transaction has retired. It borrows both arguments, runs outside the
	// ordinary usage lane, and may run concurrently for different ACKs.
	// An observer alone does not request transactions for ordinary requests.
	ObserveACK func(D, R)
	// ObserveRequest sees a new in-dialog request whose CSeq advances the
	// remote sequence. The callback borrows both arguments and runs outside
	// the dialog receive lock. It does not claim the request or require a
	// transaction. Method filters apply to Receive and OnTransaction only.
	ObserveRequest func(D, R)
}

// Usage is one prepared registration. Its method filters and callbacks are
// immutable after preparation.
type Usage[D, R, T, E any] struct {
	options UsageOptions[D, R, T, E]
}

// PrepareUsage validates usage options and owns their method filters.
func PrepareUsage[D, R, T, E any](options UsageOptions[D, R, T, E]) (*Usage[D, R, T, E], error) {
	entry := &Usage[D, R, T, E]{options: options}
	if (options.ConfirmedOnly && !entry.filtered()) ||
		(len(options.Methods) != 0 && (options.Method != sip.MethodInvalid || slices.Contains(options.Methods, sip.MethodInvalid))) ||
		(options.MethodToken.Kind() != sip.MethodInvalid && (options.MethodToken.Kind() != sip.MethodExtension ||
			options.Method != sip.MethodInvalid || len(options.Methods) != 0)) ||
		(options.Receive == nil && options.OnTransaction == nil && options.ObserveACK == nil && options.ObserveRequest == nil) {
		return nil, ErrInvalid
	}
	entry.options.Methods = slices.Clone(options.Methods)
	if options.MethodToken.Kind() != sip.MethodInvalid {
		var err error
		entry.options.MethodToken, err = sip.NewMethod(options.MethodToken.Token())
		if err != nil {
			return nil, ErrInvalid
		}
	}
	return entry, nil
}

func (u *Usage[D, R, T, E]) matches(method sip.Method) bool {
	opts := &u.options
	if opts.MethodToken.Kind() != sip.MethodInvalid {
		return opts.MethodToken.Equal(method)
	}
	if len(opts.Methods) != 0 {
		return slices.Contains(opts.Methods, method.Kind())
	}
	return opts.Method == sip.MethodInvalid || opts.Method == method.Kind()
}

func (u *Usage[D, R, T, E]) filtered() bool {
	opts := &u.options
	return opts.Method != sip.MethodInvalid || len(opts.Methods) != 0 || opts.MethodToken.Kind() != sip.MethodInvalid
}

func (u *Usage[D, R, T, E]) matchesState(state State) bool {
	return !u.options.ConfirmedOnly || state == Confirmed
}

func (u *Usage[D, R, T, E]) managesReinvite() bool {
	opts := &u.options
	return opts.ConfirmedOnly && opts.MethodToken.Kind() == sip.MethodInvalid &&
		(opts.Method == sip.MethodInvite || slices.Contains(opts.Methods, sip.MethodInvite)) && opts.Receive != nil && opts.OnTransaction != nil
}

// UsageSet owns a dialog's active registrations in callback priority order.
// Its zero value is empty. The owner serializes all access and delivers
// detached snapshots outside the registration lock.
type UsageSet[D, R, T, E any] struct {
	entries []*Usage[D, R, T, E]
}

// Len returns the number of registered usages.
func (s *UsageSet[D, R, T, E]) Len() int { return len(s.entries) }

// Add inserts a prepared registration. Equal priorities preserve order of addition.
func (s *UsageSet[D, R, T, E]) Add(entry *Usage[D, R, T, E]) {
	at := slices.IndexFunc(s.entries, func(registered *Usage[D, R, T, E]) bool {
		return registered.options.Priority > entry.options.Priority
	})
	if at < 0 {
		at = len(s.entries)
	}
	s.entries = slices.Insert(s.entries, at, entry)
}

// Remove withdraws the given registration from future snapshots.
func (s *UsageSet[D, R, T, E]) Remove(entry *Usage[D, R, T, E]) {
	if at := slices.Index(s.entries, entry); at >= 0 {
		s.entries = slices.Delete(s.entries, at, at+1)
	}
}

// Clear withdraws all registrations from future snapshots.
func (s *UsageSet[D, R, T, E]) Clear() { s.entries = nil }

// Handles reports whether a usage requires a transaction for the given
// method in the current dialog state.
func (s *UsageSet[D, R, T, E]) Handles(method sip.Method, state State) bool {
	return slices.ContainsFunc(s.entries, func(u *Usage[D, R, T, E]) bool {
		return u.matches(method) && u.matchesState(state) && (u.options.Receive != nil || u.options.OnTransaction != nil)
	})
}

// ManagesReinvite reports whether a confirmed dialog has a usage registered
// for both request and transaction events on an INVITE.
func (s *UsageSet[D, R, T, E]) ManagesReinvite() bool {
	return slices.ContainsFunc(s.entries, (*Usage[D, R, T, E]).managesReinvite)
}

// UsageSnapshot contains an ordered group of callbacks. Its registrations
// remain available after removal from their source UsageSet. The caller
// serializes dispatch according to the callback kind's contract.
type UsageSnapshot[D, R, T, E any] struct {
	entries []*Usage[D, R, T, E]
}

// Snapshot copies the current registration order.
func (s *UsageSet[D, R, T, E]) Snapshot() UsageSnapshot[D, R, T, E] {
	return UsageSnapshot[D, R, T, E]{entries: slices.Clone(s.entries)}
}

// InState snapshots the registrations eligible in the given dialog state.
func (s *UsageSet[D, R, T, E]) InState(state State) UsageSnapshot[D, R, T, E] {
	snapshot := s.Snapshot()
	snapshot.entries = slices.DeleteFunc(snapshot.entries, func(u *Usage[D, R, T, E]) bool {
		return !u.matchesState(state)
	})
	return snapshot
}

// RequestObservers snapshots eligible request observers. Method filters
// apply to request handlers and transaction callbacks only.
func (s *UsageSet[D, R, T, E]) RequestObservers(state State) UsageSnapshot[D, R, T, E] {
	var snapshot UsageSnapshot[D, R, T, E]
	for _, entry := range s.entries {
		if entry.options.ObserveRequest != nil && entry.matchesState(state) {
			snapshot.entries = append(snapshot.entries, entry)
		}
	}
	return snapshot
}

// FilteredTransactions keeps the matching method-filtered transaction
// observers. It consumes the snapshot. Its receiver's earlier copies must
// no longer be used.
func (s UsageSnapshot[D, R, T, E]) FilteredTransactions(method sip.Method) UsageSnapshot[D, R, T, E] {
	s.entries = slices.DeleteFunc(s.entries, func(u *Usage[D, R, T, E]) bool {
		return !u.filtered() || !u.matches(method) || u.options.OnTransaction == nil
	})
	return s
}

// Receive invokes the selected handlers in priority order, stopping at the
// first callback to handle the request. Each callback gets a separate
// dialog borrow. The release function also runs when a handler panics.
func (s UsageSnapshot[D, R, T, E]) Receive(method sip.Method, in R, borrow func() D, release func(D)) bool {
	for _, u := range s.entries {
		if u.options.Receive == nil || !u.matches(method) {
			continue
		}
		if func() bool {
			dialog := borrow()
			defer release(dialog)
			return u.options.Receive(dialog, in)
		}() {
			return true
		}
	}
	return false
}

// NotifyTransactions invokes transaction callbacks of the chosen filtering
// class. The owner preselects the method matches for a filtered snapshot.
func (s UsageSnapshot[D, R, T, E]) NotifyTransactions(tx T, event E, filtered bool, borrow func() D, release func(D)) {
	for _, u := range s.entries {
		if u.options.OnTransaction == nil || u.filtered() != filtered {
			continue
		}
		func() {
			dialog := borrow()
			defer release(dialog)
			u.options.OnTransaction(dialog, tx, event)
		}()
	}
}

// ObserveACK invokes the successful ACK observers in priority order. Each
// observer gets a separate dialog borrow.
func (s UsageSnapshot[D, R, T, E]) ObserveACK(in R, borrow func() D, release func(D)) {
	for _, u := range s.entries {
		if u.options.ObserveACK == nil {
			continue
		}
		func() {
			dialog := borrow()
			defer release(dialog)
			u.options.ObserveACK(dialog, in)
		}()
	}
}

// ObserveRequest invokes request observers in priority order. Releases
// follow normal callback return, preserving the request observer contract.
func (s UsageSnapshot[D, R, T, E]) ObserveRequest(in R, borrow func() D, release func(D)) {
	for _, u := range s.entries {
		if u.options.ObserveRequest != nil {
			dialog := borrow()
			u.options.ObserveRequest(dialog, in)
			release(dialog)
		}
	}
}
