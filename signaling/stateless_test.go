package signaling_test

import (
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/transport"
)

func TestSendCandidatesPromotesUDPWithinFamily(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		datagram      transport.Type
		stream        transport.Type
	}{
		{name: "IPv4", address: "192.0.2.1:5060", datagram: transport.UDP, stream: transport.TCP},
		{name: "IPv6", address: "[2001:db8::1]:5060", datagram: transport.UDP6, stream: transport.TCP6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := signalingCandidate("peer", tc.address, tc.datagram)
			other := signalingCandidate("alternate", "192.0.2.2:5060", transport.UDP)
			input := []routing.Candidate{first, other}
			promoted := first
			promoted.Transport = tc.stream
			var attempted []routing.Candidate
			released := 0
			completions := 0
			signaling.SendCandidates(input,
				func(c routing.Candidate, _ func(string, func(), transport.SendResult)) (string, func(), transport.SendResult, bool) {
					attempted = append(attempted, c)
					release := func() { released++ }
					if c.Transport == tc.datagram {
						return "datagram", release, transport.SendResult{Err: signaling.ErrDatagramSize}, false
					}
					if released != 1 {
						t.Fatalf("promotion started before rejected datagram release, releases %d", released)
					}
					return "stream", release, transport.SendResult{Count: signaling.DatagramLimit + 1}, false
				},
				func(handle string, release func(), c routing.Candidate, outcome transport.SendResult, more bool) bool {
					completions++
					if handle != "stream" || c != promoted || outcome.Err != nil || outcome.Count != signaling.DatagramLimit+1 || !more {
						t.Fatalf("completion reported %q, %+v, %+v, alternate present %t", handle, c, outcome, more)
					}
					release()
					return false
				},
				func(c routing.Candidate) bool { return c == first },
			)
			if want := []routing.Candidate{first, promoted}; !slices.Equal(attempted, want) ||
				completions != 1 || released != 2 || !slices.Equal(input, []routing.Candidate{first, other}) {
				t.Fatalf("promotion attempted %+v, completions %d, releases %d, input %+v", attempted, completions, released, input)
			}
		})
	}
}

func TestSendCandidatesPendingCompletionControlsFallback(t *testing.T) {
	for _, beforeReturn := range []bool{false, true} {
		name := "after attempt returns"
		if beforeReturn {
			name = "before attempt returns"
		}
		t.Run(name, func(t *testing.T) {
			first := signalingCandidate("first", "192.0.2.1:5060", transport.TCP)
			second := signalingCandidate("second", "192.0.2.2:5060", transport.TCP)
			failure := errors.New("connection failed before send")
			var pending func(string, func(), transport.SendResult)
			var events []string
			signaling.SendCandidates([]routing.Candidate{first, second},
				func(c routing.Candidate, done func(string, func(), transport.SendResult)) (string, func(), transport.SendResult, bool) {
					events = append(events, "attempt "+c.Name)
					if c == first {
						if beforeReturn {
							done(c.Name, func() { events = append(events, "release "+c.Name) }, transport.SendResult{Err: failure})
						} else {
							pending = done
						}
						return "", nil, transport.SendResult{}, true
					}
					return c.Name, func() { events = append(events, "release "+c.Name) }, transport.SendResult{Count: 18}, false
				},
				func(handle string, release func(), c routing.Candidate, result transport.SendResult, more bool) bool {
					events = append(events, "complete "+c.Name)
					if handle != c.Name || release == nil {
						t.Fatalf("completion lost handle or release for %s", c.Name)
					}
					release()
					if c == first {
						if result.Err != failure || !more { //nolint:errorlint // Candidate completion forwards the original result.
							t.Fatalf("first outcome = %+v, has alternate = %t", result, more)
						}
						return true
					}
					if c != second || result.Err != nil || result.Count != 18 || more {
						t.Fatalf("unexpected final result for %s: %+v, has alternate = %t", c.Name, result, more)
					}
					return false
				},
				func(routing.Candidate) bool { return false },
			)
			if !beforeReturn {
				if !slices.Equal(events, []string{"attempt first"}) || pending == nil {
					t.Fatalf("pending attempt advanced before it reported a result: %v", events)
				}
				pending("first", func() { events = append(events, "release first") }, transport.SendResult{Err: failure})
			}
			want := []string{"attempt first", "complete first", "release first", "attempt second", "complete second", "release second"}
			if !slices.Equal(events, want) {
				t.Fatalf("attempt and delivery order = %q, want %q", events, want)
			}
		})
	}
}

func TestSendCandidatesReportsSizeFailureWhenPromotionIsDenied(t *testing.T) {
	candidate := signalingCandidate("peer", "[2001:db8::1]:5060", transport.UDP6)
	var attempts, completions int
	signaling.SendCandidates([]routing.Candidate{candidate},
		func(c routing.Candidate, _ func(int, func(), transport.SendResult)) (int, func(), transport.SendResult, bool) {
			attempts++
			if c != candidate {
				t.Fatalf("promotion attempted despite denial: %+v", c)
			}
			return 1, nil, transport.SendResult{Err: signaling.ErrDatagramSize}, false
		},
		func(handle int, _ func(), c routing.Candidate, result transport.SendResult, more bool) bool {
			completions++
			if c != candidate || handle != 1 || !errors.Is(result.Err, signaling.ErrDatagramSize) ||
				!errors.Is(result.Err, routing.ErrUnsuitableTransport) || more {
				t.Fatalf("denied promotion outcome = %+v for %+v, handle %d, has alternate %t", result, c, handle, more)
			}
			return false
		},
		func(routing.Candidate) bool { return false },
	)
	if attempts != 1 || completions != 1 {
		t.Fatalf("denied promotion produced %d attempts and %d completions", attempts, completions)
	}
}

func TestSelectResponseFiltersAndPreservesFirstFailure(t *testing.T) {
	target := routing.Target{Port: 5070, Transport: transport.UDP.Info()}
	wrongPort := signalingCandidate("port mismatch", "192.0.2.1:5060", transport.UDP)
	wrongProtocol := signalingCandidate("protocol mismatch", "192.0.2.2:5070", transport.TCP)
	failed := signalingCandidate("acquisition failure", "192.0.2.3:5070", transport.UDP)
	selected := signalingCandidate("compatible IPv6", "[2001:db8::1]:5070", transport.UDP6)
	ignored := signalingCandidate("after success", "192.0.2.4:5070", transport.UDP)
	local := errors.New("unable to acquire transport")
	var calls []routing.Candidate
	released := 0
	acquire := func(c routing.Candidate) (string, func(), error) {
		calls = append(calls, c)
		if c == failed {
			return "", nil, local
		}
		if c != selected {
			t.Fatalf("selector acquired an unexpected candidate: %+v", c)
		}
		return c.Name, func() { released++ }, nil
	}
	handle, release, c, err := signaling.SelectResponse([]routing.Candidate{wrongPort, wrongProtocol, failed, selected, ignored}, target, acquire)
	if err != nil || handle != selected.Name || release == nil || c != selected || released != 0 ||
		!slices.Equal(calls, []routing.Candidate{failed, selected}) {
		t.Fatalf("selection = (%q, %+v, %v), calls %+v, released %d", handle, c, err, calls, released)
	}
	release()
	if released != 1 {
		t.Fatalf("selected reference was released %d times", released)
	}

	for _, tc := range []struct {
		name  string
		input []routing.Candidate
		first routing.Candidate
		err   error
	}{
		{name: "first unsuitable", input: []routing.Candidate{wrongPort, failed}, first: wrongPort, err: routing.ErrUnsuitableTransport},
		{name: "first acquisition error", input: []routing.Candidate{failed, wrongProtocol}, first: failed, err: local},
		{name: "no resolved candidates", err: routing.ErrUnsuitableTransport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handle, release, candidate, err := signaling.SelectResponse(tc.input, target, acquire)
			if handle != "" || release != nil || candidate != tc.first || !errors.Is(err, tc.err) {
				t.Fatalf("failed selection = (%q, %+v, %v), want %+v and %v", handle, candidate, err, tc.first, tc.err)
			}
		})
	}
}

func signalingCandidate(name, peer string, kind transport.Type) routing.Candidate {
	return routing.Candidate{Name: name, Address: netip.MustParseAddrPort(peer), Transport: kind}
}
