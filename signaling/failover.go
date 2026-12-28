package signaling

import (
	"net/netip"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/transaction"
)

// AlternateUDPPeers returns the distinct datagram peers after first in
// resolver order. Native IPv4 and IPv4-mapped IPv6 designate the same peer.
func AlternateUDPPeers(first routing.Candidate, rest []routing.Candidate) []routing.Candidate {
	key := func(address netip.AddrPort) netip.AddrPort {
		return netip.AddrPortFrom(address.Addr().Unmap(), address.Port())
	}
	seen := map[netip.AddrPort]struct{}{key(first.Address): {}}
	result := make([]routing.Candidate, 0, len(rest))
	for _, candidate := range rest {
		if !candidate.Transport.Info().Datagram {
			continue
		}
		peer := key(candidate.Address)
		if _, exists := seen[peer]; exists {
			continue
		}
		seen[peer] = struct{}{}
		result = append(result, candidate)
	}
	return result
}

// CanFailover reports whether a transaction outcome permits trying another
// peer, subject to transport eligibility and request replayability.
func CanFailover(kind transaction.EventKind, status int, previous transaction.State) bool {
	switch kind {
	case transaction.Receive:
		return status == 503
	case transaction.TransportFailure:
		return true
	case transaction.ProtocolTimer:
		return status == 408 && previous == transaction.Calling
	default:
		return false
	}
}

// AlternateOutcome describes whether a candidate could assume ownership of
// the outgoing request.
type AlternateOutcome uint8

const (
	AlternateSkip    AlternateOutcome = iota // The candidate could not be acquired.
	AlternateStop                            // Local admission or preparation failed.
	AlternateStarted                         // The alternate took ownership.
)

// AdvanceAlternates consumes candidates in order while open permits another
// attempt. Each call to try receives the remaining slice after the current
// candidate. A started attempt returns the zero value of T when no lane
// handoff is needed. A nonzero value represents a held launch, and the bool
// from try indicates whether its transport failure allows further replay.
// Only the latest held launch is returned. Superseded launches are discarded
// synchronously. A nonzero return belongs to the caller, which must arrange
// settlement after its current lane releases. The caller serializes access
// to remaining and its candidates.
func AdvanceAlternates[T comparable](
	remaining *[]routing.Candidate,
	open func() bool,
	try func(routing.Candidate, []routing.Candidate) (AlternateOutcome, T, bool),
	discard func(T),
) (pending T, advanced bool) {
	var zero, held T
	defer func() {
		if held != zero {
			discard(held)
		}
	}()
	for len(*remaining) != 0 && open() {
		candidate := (*remaining)[0]
		*remaining = (*remaining)[1:]
		outcome, launch, replayable := try(candidate, *remaining)
		switch outcome {
		case AlternateSkip:
			continue
		case AlternateStop:
			// A locally rejected candidate does not qualify as a failed
			// delivery. Keep the latest attempt that reached Calling.
		case AlternateStarted:
			previous := held
			held = launch
			if previous != zero {
				discard(previous)
			}
			if held == zero {
				return zero, true
			}
			if replayable {
				continue
			}
		}
		break
	}
	pending, held = held, zero
	return pending, pending != zero
}
