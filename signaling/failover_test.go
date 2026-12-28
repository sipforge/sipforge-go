package signaling_test

import (
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

func TestAlternateUDPPeersPreservesResolverOrderAndDeduplicates(t *testing.T) {
	first := signalingCandidate("initial", "192.0.2.1:5060", transport.UDP)
	wrongTransport := signalingCandidate("stream", "192.0.2.2:5060", transport.TCP)
	mappedInitial := signalingCandidate("duplicate initial", "[::ffff:192.0.2.1]:5060", transport.UDP6)
	second := signalingCandidate("first alternate", "192.0.2.2:5060", transport.UDP)
	mappedSecond := signalingCandidate("duplicate alternate", "[::ffff:192.0.2.2]:5060", transport.UDP6)
	otherPort := signalingCandidate("distinct port", "192.0.2.2:5070", transport.UDP)
	ipv6 := signalingCandidate("IPv6 alternate", "[2001:db8::1]:5060", transport.UDP6)
	rest := []routing.Candidate{wrongTransport, mappedInitial, second, mappedSecond, otherPort, ipv6}
	want := []routing.Candidate{second, otherPort, ipv6}
	got := signaling.AlternateUDPPeers(first, rest)
	if !slices.Equal(got, want) {
		t.Fatalf("alternates = %+v, want %+v", got, want)
	}
	got[0] = first
	if rest[2] != second {
		t.Fatal("returned alternate list aliases the resolver slice")
	}
}

func TestCanFailoverRequiresEligibleTerminalEvent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kind     transaction.EventKind
		status   int
		previous transaction.State
		want     bool
	}{
		{name: "received 503", kind: transaction.Receive, status: 503, previous: transaction.Proceeding, want: true},
		{name: "transport failed", kind: transaction.TransportFailure, previous: transaction.Calling, want: true},
		{name: "timer F before provisional", kind: transaction.ProtocolTimer, status: 408, previous: transaction.Calling, want: true},
		{name: "timer F after provisional", kind: transaction.ProtocolTimer, status: 408, previous: transaction.Proceeding},
		{name: "peer replied 408", kind: transaction.Receive, status: 408, previous: transaction.Calling},
		{name: "other final response", kind: transaction.Receive, status: 500, previous: transaction.Calling},
		{name: "shutdown", kind: transaction.EndpointShutdown, status: 503, previous: transaction.Calling},
		{name: "local termination", kind: transaction.LocalTermination, status: 408, previous: transaction.Calling},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := signaling.CanFailover(tc.kind, tc.status, tc.previous); got != tc.want {
				t.Fatalf("failover eligibility = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestAdvanceAlternatesKeepsLatestLaunchAfterLocalRejection(t *testing.T) {
	initial := failoverCandidates()
	remaining := slices.Clone(initial)
	var events []string
	launch, advanced := signaling.AdvanceAlternates(&remaining, func() bool { return true },
		func(c routing.Candidate, suffix []routing.Candidate) (signaling.AlternateOutcome, string, bool) {
			events = append(events, "try "+c.Name)
			i := slices.Index(initial, c)
			if i < 0 || !slices.Equal(suffix, initial[i+1:]) {
				t.Fatalf("attempt %s received wrong remaining candidates: %+v", c.Name, suffix)
			}
			switch c.Name {
			case "one":
				return signaling.AlternateSkip, "", false
			case "two", "three":
				return signaling.AlternateStarted, c.Name, true
			case "four":
				return signaling.AlternateStop, "", false
			default:
				t.Fatalf("local rejection did not stop attempts before %s", c.Name)
				return signaling.AlternateStop, "", false
			}
		},
		func(launch string) { events = append(events, "discard "+launch) },
	)
	want := []string{"try one", "try two", "try three", "discard two", "try four"}
	if !advanced || launch != "three" || !slices.Equal(events, want) || !slices.Equal(remaining, initial[4:]) {
		t.Fatalf("advance = (%q, %t), events %q, remaining %+v", launch, advanced, events, remaining)
	}
}

func TestAdvanceAlternatesTransfersAsyncAdmissionAndHonorsClosing(t *testing.T) {
	for _, tc := range []struct {
		name             string
		closesOnFirst    bool
		replayFirst      bool
		wantLaunch       string
		wantAttemptCount int
		wantDiscardCount int
	}{
		{name: "async alternate takes ownership", replayFirst: true, wantAttemptCount: 2, wantDiscardCount: 1},
		{name: "close keeps admitted launch", closesOnFirst: true, replayFirst: true, wantLaunch: "one", wantAttemptCount: 1},
		{name: "nonreplayable failure settles", wantLaunch: "one", wantAttemptCount: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := failoverCandidates()
			remaining := slices.Clone(initial)
			open := true
			var tried, discarded []string
			launch, advanced := signaling.AdvanceAlternates(&remaining, func() bool { return open },
				func(c routing.Candidate, _ []routing.Candidate) (signaling.AlternateOutcome, string, bool) {
					tried = append(tried, c.Name)
					if c == initial[0] {
						if tc.closesOnFirst {
							open = false
						}
						return signaling.AlternateStarted, c.Name, tc.replayFirst
					}
					if c != initial[1] {
						t.Fatalf("unexpected attempt after terminal outcome: %+v", c)
					}
					return signaling.AlternateStarted, "", false
				},
				func(launch string) { discarded = append(discarded, launch) },
			)
			if !advanced || launch != tc.wantLaunch || len(tried) != tc.wantAttemptCount ||
				len(discarded) != tc.wantDiscardCount || !slices.Equal(remaining, initial[tc.wantAttemptCount:]) {
				t.Fatalf("advance = (%q, %t), tried %q, discarded %q, remain %+v", launch, advanced, tried, discarded, remaining)
			}
			if len(discarded) == 1 && discarded[0] != "one" {
				t.Fatalf("discarded the wrong held launch: %q", discarded)
			}
		})
	}
}

func failoverCandidates() []routing.Candidate {
	return []routing.Candidate{
		signalingCandidate("one", "192.0.2.1:5060", transport.UDP),
		signalingCandidate("two", "192.0.2.2:5060", transport.UDP),
		signalingCandidate("three", "192.0.2.3:5060", transport.UDP),
		signalingCandidate("four", "192.0.2.4:5060", transport.UDP),
		signalingCandidate("five", "192.0.2.5:5060", transport.UDP),
	}
}
