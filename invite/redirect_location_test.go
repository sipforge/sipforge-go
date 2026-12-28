package invite_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestSessionRedirectSettlesDeferredLocationBeforeNextTarget(t *testing.T) {
	for _, closeDuringLookup := range []bool{false, true} {
		name := "continue with one location slot and two dialogs"
		if closeDuringLookup {
			name = "endpoint shutdown suppresses remaining candidates"
		}
		t.Run(name, func(t *testing.T) {
			endpoint, err := sipforge.NewEndpoint(sipforge.Config{
				EnableTransactions: true,
				Limits:             sipforge.EndpointLimits{LocationRequests: 1, Dialogs: 2},
				TransactionTimers:  sipforge.TransactionTimers{T1: 150 * time.Millisecond, TD: 2 * time.Second},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = endpoint.Close() })
			service, err := invite.NewService(endpoint)
			if err != nil {
				t.Fatal(err)
			}
			transport, peer := sessionUDP(t, endpoint)
			nextPeer := redirectRawPeer(t)
			type lookupResult func([]sipforge.LocationCandidate, error)
			firstLookup := make(chan lookupResult, 1)
			if err := endpoint.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
				switch target.Host {
				case "unresolved.test":
					firstLookup <- done
				case "available.test":
					done([]sipforge.LocationCandidate{{Address: sessionPeerAddress(nextPeer), Transport: sipforge.TransportUDP}}, nil)
				default:
					done(nil, errors.New("unexpected redirect lookup"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			firstTarget, nextTarget := "sip:b@unresolved.test", "sip:c@available.test"
			states := make(chan invite.StateEvent, 16)
			observations := make(chan redirectObservation, 4)
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
					observation := redirectObserved(s, event)
					observations <- observation
					if observation.target == firstTarget {
						return invite.RedirectDefer
					}
					return invite.RedirectFollow
				},
			})
			initial := sessionSendInvite(t, session, nil, transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			wire := redirectResponse(initial, "redirected", redirectContact(firstTarget, ";q=1"), redirectContact(nextTarget, ";q=0.5"))
			sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
			redirectReadACK(t, peer, initial, "redirected")
			redirectDecision(t, observations, initial, firstTarget)
			// The repeated failure is processed after the first callback
			// returns and its decision becomes eligible for resumption.
			sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
			redirectReadACK(t, peer, initial, "redirected")
			if err := session.ResumeRedirect(invite.RedirectFollow); err != nil {
				t.Fatal(err)
			}
			complete := sessionEvent(t, firstLookup)
			if closeDuringLookup {
				if err := endpoint.Close(); err != nil {
					t.Fatal(err)
				}
				event := redirectState(t, states, invite.Disconnected)
				if event.Cause.Received || !errors.Is(event.Cause.Err, sipforge.ErrEndpointClosed) {
					t.Fatalf("shutdown cause = %+v, want local endpoint closure", event.Cause)
				}
				complete(nil, errors.New("late result"))
				sessionNoEvent(t, observations)
				sessionUDPQuiet(t, nextPeer, 45*time.Millisecond)
				return
			}
			complete(nil, errors.New("location unavailable"))
			redirectDecision(t, observations, initial, nextTarget)
			attempt := redirectReadInvite(t, nextPeer, initial, initial, nextTarget, sessionHeader(initial, "To"))
			sessionUDPWrite(t, nextPeer, transport.LocalAddr(), sessionResponse(attempt, 486, "Busy Here", "busy", "", ""))
			redirectReadACK(t, nextPeer, attempt, "busy")
			redirectAssertTerminal(t, states, session, 486, true)
		})
	}
}
