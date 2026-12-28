package signaling

import (
	"errors"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/transport"
)

// DatagramLimit is the largest stateless request sent over UDP when the path
// MTU is unknown, following RFC 3261 section 18.1.1.
const DatagramLimit = 1300

// ErrDatagramSize indicates that the request exceeds the UDP size limit or
// a one-shot body cannot be bounded within it before encoding.
var ErrDatagramSize = errors.New("SIP request cannot fit within the stateless UDP size limit")

// SendCandidates attempts stateless request delivery in candidate order.
// The attempt returns pending for a completion delivered through its callback.
// A pending completion may run before attempt returns. The caller supplies
// attempt and complete, and keeps candidates stable until completion.
//
// The complete callback receives the attempted candidate and its release
// operation, plus whether an alternate candidate exists. Returning true
// continues with that alternate. An inline ErrDatagramSize can promote the
// UDP candidate to TCP if canPromote is nonnil and allows it. SendCandidates
// releases the UDP attempt before promotion and leaves all other releases
// to complete.
func SendCandidates[T any](
	candidates []routing.Candidate,
	attempt func(routing.Candidate, func(T, func(), transport.SendResult)) (T, func(), transport.SendResult, bool),
	complete func(T, func(), routing.Candidate, transport.SendResult, bool) bool,
	canPromote func(routing.Candidate) bool,
) {
	for len(candidates) != 0 {
		candidate, next := candidates[0], candidates[1:]
		for {
			// A pending completion can run inline. Capture the effective
			// candidate rather than sharing a variable reused on promotion.
			attempted := candidate
			selected, release, result, pending := attempt(attempted, func(selected T, release func(), result transport.SendResult) {
				if complete(selected, release, attempted, result, len(next) != 0) {
					SendCandidates(next, attempt, complete, canPromote)
				}
			})
			if pending {
				return
			}
			// Only the encoding budget's own sentinel authorizes promotion.
			if result.Err == ErrDatagramSize { //nolint:errorlint // A wrapped application error must not trigger promotion.
				udp := attempted.Transport == transport.UDP || attempted.Transport == transport.UDP6
				if udp && canPromote != nil && canPromote(attempted) {
					if release != nil {
						release()
					}
					candidate.Transport = transport.TCP
					if attempted.Transport == transport.UDP6 {
						candidate.Transport = transport.TCP6
					}
					continue
				}
				result.Err = errors.Join(routing.ErrUnsuitableTransport, result.Err)
			}
			if !complete(selected, release, attempted, result, len(next) != 0) {
				return
			}
			break
		}
		candidates = next
	}
}

// SelectResponse chooses the first acquirable response candidate that matches
// the target's port and protocol. A successful acquisition transfers its
// release operation to the caller. A failed acquisition must release its own
// resources. If no candidate succeeds, the result records the first failure
// or ErrUnsuitableTransport when there are no candidates.
func SelectResponse[T any](
	candidates []routing.Candidate,
	target routing.Target,
	acquire func(routing.Candidate) (T, func(), error),
) (T, func(), routing.Candidate, error) {
	var failed routing.Candidate
	var failure error
	for _, candidate := range candidates {
		var err error
		if candidate.Address.Port() == target.Port && candidate.Transport.Info().Protocol == target.Transport.Protocol {
			var selected T
			var release func()
			selected, release, err = acquire(candidate)
			if err == nil {
				return selected, release, candidate, nil
			}
		} else {
			err = routing.ErrUnsuitableTransport
		}
		if failure == nil {
			failed, failure = candidate, err
		}
	}
	if failure == nil {
		failure = routing.ErrUnsuitableTransport
	}
	var zero T
	return zero, nil, failed, failure
}
