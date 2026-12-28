package dialog

import (
	"bytes"

	"github.com/sipforge/sipforge-go/sip"
)

// RefreshSet tracks pending dialog target refreshes and the local Contact
// generation. Its zero value is empty. The owner serializes access with
// branch and transaction updates. The zero value of T denotes absence.
type RefreshSet[T comparable] struct {
	pending      map[T]uint32
	localContact uint64
}

// Track records an admitted refresh with its CSeq. A zero item is ignored.
func (s *RefreshSet[T]) Track(item T, cseq uint32) {
	var zero T
	if item == zero {
		return
	}
	if s.pending == nil {
		s.pending = make(map[T]uint32)
	}
	s.pending[item] = cseq
}

// Forget removes a pending refresh.
func (s *RefreshSet[T]) Forget(item T) {
	delete(s.pending, item)
}

// Latest returns an eligible refresh with the highest CSeq, or the zero
// value of T when none qualifies. Equal sequences have unspecified order.
// A nil predicate accepts any refresh. The predicate must leave the set
// unchanged.
func (s *RefreshSet[T]) Latest(eligible func(T) bool) T {
	var best, zero T
	var bestCSeq uint32
	for candidate, cseq := range s.pending {
		if (eligible == nil || eligible(candidate)) && (best == zero || cseq > bestCSeq) {
			best, bestCSeq = candidate, cseq
		}
	}
	return best
}

// LocalContactGeneration returns the generation of the local Contact.
func (s *RefreshSet[T]) LocalContactGeneration() uint64 { return s.localContact }

// AdvanceLocalContact records a committed change from a non-INVITE refresh.
func (s *RefreshSet[T]) AdvanceLocalContact() { s.localContact++ }

// CanRefresh reports whether the branch can refresh in its current state.
func CanRefresh(state State, nonInvite bool) bool {
	return state == Confirmed || (state == Early && nonInvite)
}

// AllowsRefreshTarget reports whether a proposed target meets the branch's
// security requirements. Target syntax checks take place when it is parsed.
func AllowsRefreshTarget(info Info, target *sip.URI) bool {
	return target != nil && (target.Scheme() == "sips" || !info.RequiresSecureTarget())
}

// AllowsRefreshContact reports whether a local Contact preserves applicable
// SIPS requirements. An absent Contact leaves the branch unchanged. The
// caller validates the syntax of any supplied Contact separately.
func AllowsRefreshContact(info Info, local sip.Header, secure bool) bool {
	address, ok := local.Address()
	if !ok {
		return true
	}
	current, _ := info.Contact.Address()
	return address.URI().Scheme() == "sips" ||
		(!secure && current.URI().Scheme() != "sips" && !info.RequiresSecureTarget())
}

// ProjectRefresh applies a validated target and local Contact to a copy of
// the branch snapshot. The bool reports whether a non-INVITE refresh changed
// the Contact value. The projection borrows the input storage.
func ProjectRefresh(info Info, target *sip.URI, local sip.Header, nonInvite bool) (Info, bool) {
	hasContact := local.Type() != sip.HeaderInvalid
	changed := nonInvite && hasContact && !bytes.Equal(local.Value(), info.Contact.Value())
	if target != nil {
		info.Target = target
	}
	if hasContact {
		info.Contact = local
	}
	return info, changed
}

// StrictRequestTarget borrows the target in the last typed Route row of a
// strictly routed request. The caller verifies the route rewrite is intact.
func StrictRequestTarget(message *sip.Message) *sip.URI {
	for index := message.HeaderCount() - 1; index >= 0; index-- {
		row, _ := message.HeaderAt(index)
		if row.Type() == sip.HeaderRoute {
			address, ok := row.Address()
			if ok {
				return address.URI()
			}
			return nil
		}
	}
	return nil
}
