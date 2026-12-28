package endpoint

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/routing"
)

type locationTestOutcome struct {
	candidates []LocationCandidate
	err        error
}

type locationTestCall struct {
	ctx      context.Context
	target   RouteTarget
	complete func([]LocationCandidate, error)
}

func locationTestCandidate(name, address string, transport TransportType) LocationCandidate {
	return LocationCandidate{Name: name, Address: netip.MustParseAddrPort(address), Transport: transport}
}

func locationTestRecord(results chan<- locationTestOutcome) func([]LocationCandidate, error) {
	return func(candidates []LocationCandidate, err error) {
		results <- locationTestOutcome{candidates, err}
	}
}

func locationTestInline(t *testing.T, e *Endpoint, ctx context.Context, target RouteTarget) locationTestOutcome {
	t.Helper()
	results := make(chan locationTestOutcome, 2)
	if err := e.Locate(ctx, target, locationTestRecord(results)); err != nil {
		t.Fatalf("admit location for %+v: %v", target, err)
	}
	select {
	case got := <-results:
		endpointQuiet(t, results)
		return got
	default:
		t.Fatal("inline completion did not run before Locate returned")
		return locationTestOutcome{}
	}
}

func locationTestDeferred(t *testing.T, e *Endpoint, limit int) <-chan locationTestCall {
	t.Helper()
	calls := make(chan locationTestCall, limit)
	if err := e.SetLocationProvider(func(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error)) {
		calls <- locationTestCall{ctx, target, complete}
	}); err != nil {
		t.Fatal(err)
	}
	return calls
}

func TestLocationLiteralDefaultsAndFamily(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tc := range []struct {
		name      string
		target    RouteTarget
		address   string
		transport TransportType
	}{
		{name: "neutral", target: RouteTarget{Host: "192.0.2.1"}, address: "192.0.2.1:5060", transport: TransportUDP},
		{name: "reliable", target: RouteTarget{Host: "192.0.2.1", Transport: TransportInfo{Reliable: true}}, address: "192.0.2.1:5060", transport: TransportTCP},
		{name: "secure-flag", target: RouteTarget{Host: "192.0.2.1", Transport: TransportInfo{Secure: true}}, address: "192.0.2.1:5061", transport: TransportTLS},
		{name: "must-use-TLS", target: RouteTarget{Host: "192.0.2.1", Transport: TransportUDP.Info(), RequireSecure: true}, address: "192.0.2.1:5061", transport: TransportTLS},
		{name: "IPv6-explicit-port", target: RouteTarget{Host: "2001:0db8::2", Port: 5071, Transport: TransportTCP.Info()}, address: "[2001:db8::2]:5071", transport: TransportTCP6},
		{name: "mapped-IPv4", target: RouteTarget{Host: "::ffff:192.0.2.1", Transport: TransportTCP6.Info()}, address: "192.0.2.1:5060", transport: TransportTCP},
		{name: "IPv6-TLS", target: RouteTarget{Host: "2001:db8::2", Transport: TransportTLS.Info()}, address: "[2001:db8::2]:5061", transport: TransportTLS6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []LocationCandidate{locationTestCandidate(tc.target.Host, tc.address, tc.transport)}
			got := locationTestInline(t, e, t.Context(), tc.target)
			if got.err != nil || !slices.Equal(got.candidates, want) {
				t.Fatalf("public literal result = %+v, %v; want %+v", got.candidates, got.err, want)
			}
			internal, err := routing.ResolvePlatform(t.Context(), tc.target, 4, forbidLocationHostLookup(t))
			if err != nil || !slices.Equal(internal, want) {
				t.Fatalf("literal path = %+v, %v; want %+v", internal, err, want)
			}
		})
	}
	for _, host := range []string{"0.0.0.0", "::", "::%test-scope", "::ffff:0.0.0.0"} {
		t.Run(host, func(t *testing.T) {
			results, err := routing.ResolvePlatform(t.Context(), RouteTarget{Host: host, Transport: TransportTCP.Info()}, 4, forbidLocationHostLookup(t))
			if err == nil || len(results) != 0 {
				t.Fatalf("unspecified destination = %+v, %v", results, err)
			}
		})
	}
}

func TestLocationPlatformLocalhostWithIPv6(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), endpointTestWait)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip6", "localhost")
	if err != nil || !slices.Contains(addresses, netip.IPv6Loopback()) {
		t.Skipf("platform resolver has no IPv6 loopback for localhost: %v, %v", addresses, err)
	}
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	target := RouteTarget{Host: "localhost", Port: 5071, Transport: TransportTCP6.Info()}
	got := locationTestInline(t, e, ctx, target)
	want := locationTestCandidate("localhost", "[::1]:5071", TransportTCP6)
	if got.err != nil || !slices.Contains(got.candidates, want) {
		t.Fatalf("platform localhost result = %+v, %v; missing %+v", got.candidates, got.err, want)
	}
	for _, candidate := range got.candidates {
		if candidate.Name != target.Host || candidate.Address.Port() != target.Port || !candidate.Address.Addr().Is6() ||
			candidate.Address.Addr().Is4In6() || candidate.Transport != TransportTCP6 || candidate.Priority != 0 || candidate.Weight != 0 {
			t.Errorf("unexpected IPv6 platform result %+v", candidate)
		}
	}
}

func TestLocationBuiltInAddressOrderingAndCapacity(t *testing.T) {
	const host = "lookup.example.test"
	addresses := []netip.Addr{
		{}, netip.IPv6Unspecified(), netip.MustParseAddr("::ffff:192.0.2.9"),
		netip.MustParseAddr("2001:db8::2"), netip.MustParseAddr("192.0.2.11"),
		netip.MustParseAddr("2001:db8::5"),
	}
	for _, tc := range []struct {
		name, family string
		transport    TransportType
		secure       bool
		limit        int
		want         []LocationCandidate
	}{
		{name: "mixed-in-resolver-order", family: "ip", transport: TransportTCP, limit: 2, want: []LocationCandidate{
			locationTestCandidate(host, "192.0.2.9:5072", TransportTCP),
			locationTestCandidate(host, "[2001:db8::2]:5072", TransportTCP6),
		}},
		{name: "IPv6-secure-override", family: "ip6", transport: TransportUDP6, secure: true, limit: 2, want: []LocationCandidate{
			locationTestCandidate(host, "[2001:db8::2]:5072", TransportTLS6),
			locationTestCandidate(host, "[2001:db8::5]:5072", TransportTLS6),
		}},
		{name: "IPv6-capacity-after-filtering", family: "ip6", transport: TransportTCP6, limit: 1, want: []LocationCandidate{
			locationTestCandidate(host, "[2001:db8::2]:5072", TransportTCP6),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			got, err := routing.ResolvePlatform(t.Context(), RouteTarget{
				Host: host, ReferenceHost: "identity.example.test", Port: 5072, Transport: tc.transport.Info(), RequireSecure: tc.secure,
			}, tc.limit, func(ctx context.Context, family, name string) ([]netip.Addr, error) {
				calls++
				if ctx.Err() != nil || family != tc.family || name != host {
					t.Errorf("address lookup = %q, %q, %v; want %q, %q", family, name, ctx.Err(), tc.family, host)
				}
				return addresses, nil
			})
			if calls != 1 || err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("bounded candidate result after %d lookups = %+v, %v; want %+v", calls, got, err, tc.want)
			}
		})
	}
	t.Run("lookup-failure", func(t *testing.T) {
		cause := errors.New("test host lookup failed")
		target := RouteTarget{Host: host, Transport: TransportTCP.Info()}
		got, err := routing.ResolvePlatform(t.Context(), target, 2, func(context.Context, string, string) ([]netip.Addr, error) {
			return nil, cause
		})
		if len(got) != 0 || !errors.Is(err, cause) {
			t.Fatalf("lookup failure = %+v, %v; want %v", got, err, cause)
		}
	})
}

func TestLocationInlineProviderAndIdleReset(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	literal := RouteTarget{Host: "192.0.2.1", ReferenceHost: "identity.example.test", Port: 5070, Transport: TransportTCP.Info()}
	name := RouteTarget{Host: "provider-only.example.test", Port: 5070, Transport: TransportTCP.Info()}
	partial := RouteTarget{Host: "provider-status.example.test", Port: 5070, Transport: TransportTCP.Info()}
	providerCandidate := locationTestCandidate("chosen.example.test", "192.0.2.1:5081", TransportTCP)
	providerCandidate.Priority, providerCandidate.Weight = 4, 8
	providerErr := errors.New("provider found no service")
	providerInputs := make(chan RouteTarget, 3)
	if err := e.SetLocationProvider(func(ctx context.Context, target RouteTarget, complete func([]LocationCandidate, error)) {
		providerInputs <- target
		if ctx.Err() != nil {
			t.Errorf("admitted provider context = %v", ctx.Err())
		}
		if target == literal {
			complete([]LocationCandidate{providerCandidate}, nil)
			complete(nil, errors.New("duplicate inline completion"))
			return
		}
		if target == partial {
			complete([]LocationCandidate{providerCandidate}, providerErr)
			return
		}
		complete(nil, providerErr)
	}); err != nil {
		t.Fatal(err)
	}
	got := locationTestInline(t, e, t.Context(), literal)
	if target := endpointAwait(t, providerInputs); target != literal || got.err != nil ||
		!slices.Equal(got.candidates, []LocationCandidate{providerCandidate}) {
		t.Fatalf("literal provider got %+v and completed %+v, %v", target, got.candidates, got.err)
	}
	got = locationTestInline(t, e, t.Context(), name)
	if target := endpointAwait(t, providerInputs); target != name || len(got.candidates) != 0 || !errors.Is(got.err, providerErr) {
		t.Fatalf("name provider got %+v and completed %+v, %v", target, got.candidates, got.err)
	}
	got = locationTestInline(t, e, t.Context(), partial)
	if target := endpointAwait(t, providerInputs); target != partial || !slices.Equal(got.candidates, []LocationCandidate{providerCandidate}) || !errors.Is(got.err, providerErr) {
		t.Fatalf("provider result with error for %+v = %+v, %v", target, got.candidates, got.err)
	}
	if err := e.SetLocationProvider(nil); err != nil {
		t.Fatalf("idle provider reset = %v", err)
	}
	got = locationTestInline(t, e, t.Context(), literal)
	want := []LocationCandidate{locationTestCandidate(literal.Host, "192.0.2.1:5070", TransportTCP)}
	if got.err != nil || !slices.Equal(got.candidates, want) {
		t.Fatalf("literal after provider reset = %+v, %v; want %+v", got.candidates, got.err, want)
	}
	endpointQuiet(t, providerInputs)
}

func TestLocationDeferredOrderOwnershipAndCorrelation(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 2, LocationCandidates: 2}})
	t.Cleanup(func() { _ = e.Close() })
	calls := locationTestDeferred(t, e, 2)
	type outcome struct {
		token string
		locationTestOutcome
	}
	results := make(chan outcome, 4)
	targets := []RouteTarget{{Host: "first.example.test"}, {Host: "second.example.test"}}
	for _, target := range targets {
		if err := e.Locate(t.Context(), target, func(candidates []LocationCandidate, err error) {
			results <- outcome{target.Host, locationTestOutcome{candidates, err}}
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, second := endpointAwait(t, calls), endpointAwait(t, calls)
	if first.target != targets[0] || second.target != targets[1] {
		t.Fatalf("provider inputs = %+v and %+v; want %+v", first.target, second.target, targets)
	}
	endpointQuiet(t, results)
	if err := e.SetLocationProvider(nil); !errors.Is(err, ErrLocationBusy) {
		t.Fatalf("provider reset with active requests = %v", err)
	}

	values := []LocationCandidate{
		locationTestCandidate("first-answer.example.test", "192.0.2.9:5072", TransportUDP),
		locationTestCandidate("second-answer.example.test", "[2001:db8::2]:5073", TransportTLS6),
		locationTestCandidate("above-limit.example.test", "192.0.2.11:5074", TransportTCP),
	}
	values[0].Priority, values[0].Weight = 8, 3
	values[1].Priority, values[1].Weight = 2, 9
	want := slices.Clone(values[:2])
	second.complete(values, nil)
	clear(values)
	second.complete(nil, errors.New("duplicate deferred result"))
	got := endpointAwait(t, results)
	if got.token != second.target.Host || got.err != nil || !slices.Equal(got.candidates, want) {
		t.Fatalf("owned second outcome = %+v; want token %q and candidates %+v", got, second.target.Host, want)
	}
	endpointQuiet(t, results)

	cause := errors.New("first provider request failed")
	first.complete(nil, cause)
	got = endpointAwait(t, results)
	if got.token != first.target.Host || len(got.candidates) != 0 || !errors.Is(got.err, cause) {
		t.Fatalf("first outcome = %+v; want token %q and error %v", got, first.target.Host, cause)
	}
	endpointQuiet(t, results)
	if err := e.SetLocationProvider(nil); err != nil {
		t.Fatalf("provider reset after both completions = %v", err)
	}
}

func TestLocationConcurrentProviderTerminalClaims(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 1}})
	t.Cleanup(func() { _ = e.Close() })
	calls := locationTestDeferred(t, e, 1)
	results := make(chan locationTestOutcome, 10)
	if err := e.Locate(t.Context(), RouteTarget{Host: "overlap.example.test"}, locationTestRecord(results)); err != nil {
		t.Fatal(err)
	}
	req := endpointAwait(t, calls)
	start := make(chan struct{})
	var attempts sync.WaitGroup
	const count = 8
	for i := range count {
		attempts.Go(func() {
			<-start
			value := locationTestCandidate("attempt-"+strconv.Itoa(i), "192.0.2.1:5060", TransportUDP)
			value.Priority = uint16(i)
			req.complete([]LocationCandidate{value}, nil)
		})
	}
	joined := make(chan struct{})
	go func() {
		attempts.Wait()
		close(joined)
	}()
	close(start)
	endpointAwait(t, joined)
	got := endpointAwait(t, results)
	if got.err != nil || len(got.candidates) != 1 || got.candidates[0].Priority >= count ||
		got.candidates[0].Name != "attempt-"+strconv.Itoa(int(got.candidates[0].Priority)) {
		t.Fatalf("concurrent provider result = %+v, %v; want one of the original attempts", got.candidates, got.err)
	}
	endpointQuiet(t, results)
	if err := e.SetLocationProvider(nil); err != nil {
		t.Fatalf("provider reset after overlapping completions = %v", err)
	}
}

func TestLocationAdmissionRejectionAndCancellation(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 1}})
	t.Cleanup(func() { _ = e.Close() })
	calls := locationTestDeferred(t, e, 2)
	target := RouteTarget{Host: "deferred.example.test"}
	results := make(chan locationTestOutcome, 4)
	done := locationTestRecord(results)
	if err := e.Locate(nil, target, done); !errors.Is(err, ErrInvalidLocation) { //nolint:staticcheck // Exercise rejection of a nil context.
		t.Fatalf("nil context = %v", err)
	}
	if err := e.Locate(t.Context(), RouteTarget{}, done); !errors.Is(err, ErrInvalidLocation) {
		t.Fatalf("empty host = %v", err)
	}
	if err := e.Locate(t.Context(), target, nil); !errors.Is(err, ErrInvalidLocation) {
		t.Fatalf("nil completion = %v", err)
	}
	cause := errors.New("caller canceled location")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	if err := e.Locate(ctx, target, done); !errors.Is(err, cause) {
		t.Fatalf("pre-canceled admission = %v; want %v", err, cause)
	}
	expired, expire := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer expire()
	if err := e.Locate(expired, target, done); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired admission = %v", err)
	}
	endpointQuiet(t, results)
	endpointQuiet(t, calls)

	type correlationKey struct{}
	ctx, cancel = context.WithCancelCause(context.WithValue(t.Context(), correlationKey{}, "request-31"))
	defer cancel(nil)
	if err := e.Locate(ctx, target, done); err != nil {
		t.Fatal(err)
	}
	request := endpointAwait(t, calls)
	if request.target != target || request.ctx.Value(correlationKey{}) != "request-31" {
		t.Fatalf("provider did not receive target/context correlation: %+v, %v", request.target, request.ctx.Value(correlationKey{}))
	}
	if err := e.Locate(t.Context(), target, done); !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("saturated location admission = %v", err)
	}
	endpointQuiet(t, results)
	endpointQuiet(t, calls)
	cancel(cause)
	endpointAwait(t, request.ctx.Done())
	got := endpointAwait(t, results)
	if len(got.candidates) != 0 || !errors.Is(got.err, cause) || !errors.Is(context.Cause(request.ctx), cause) {
		t.Fatalf("canceled result = %+v, %v; provider context cause %v", got.candidates, got.err, context.Cause(request.ctx))
	}
	request.complete([]LocationCandidate{locationTestCandidate("too-late", "192.0.2.1:5060", TransportUDP)}, nil)
	endpointQuiet(t, results)
}

func TestLocationCloseJoinsClaimedAndCancelsPending(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{LocationRequests: 2}})
	t.Cleanup(func() { _ = e.Close() })
	stopped := make(chan struct{}, 1)
	registerEndpointDispatchTest(t, e, Module{Name: "location-close", Stop: func(*Endpoint) error {
		stopped <- struct{}{}
		return nil
	}})
	calls := locationTestDeferred(t, e, 3)
	inCallback := make(chan locationTestOutcome, 1)
	releaseCallback := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseCallback) })
	defer release()
	duringCallback := make(chan error, 1)
	blocked := RouteTarget{Host: "claimed.example.test"}
	if err := e.Locate(t.Context(), blocked, func(candidates []LocationCandidate, err error) {
		inCallback <- locationTestOutcome{candidates, err}
		duringCallback <- e.SetLocationProvider(nil)
		<-releaseCallback
	}); err != nil {
		t.Fatal(err)
	}
	claimed := endpointAwait(t, calls)
	pendingResults := make(chan locationTestOutcome, 3)
	waiting := RouteTarget{Host: "pending.example.test"}
	if err := e.Locate(t.Context(), waiting, locationTestRecord(pendingResults)); err != nil {
		t.Fatal(err)
	}
	pending := endpointAwait(t, calls)
	want := []LocationCandidate{locationTestCandidate("settled", "192.0.2.1:5060", TransportUDP)}
	completed := make(chan struct{})
	go func() {
		claimed.complete(want, nil)
		close(completed)
	}()
	got := endpointAwait(t, inCallback)
	if got.err != nil || !slices.Equal(got.candidates, want) {
		t.Fatalf("claimed result = %+v, %v; want %+v", got.candidates, got.err, want)
	}
	if err := endpointAwait(t, duringCallback); !errors.Is(err, ErrLocationBusy) {
		t.Fatalf("location must remain counted inside caller completion: %v", err)
	}
	if err := e.Locate(t.Context(), waiting, locationTestRecord(pendingResults)); !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("request plus executing completion should consume both slots: %v", err)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, pendingResults)

	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	endpointAwait(t, pending.ctx.Done())
	got = endpointAwait(t, pendingResults)
	if len(got.candidates) != 0 || !errors.Is(got.err, ErrEndpointClosed) {
		t.Fatalf("pending shutdown result = %+v, %v; want %v", got.candidates, got.err, ErrEndpointClosed)
	}
	if err := e.Locate(t.Context(), waiting, locationTestRecord(pendingResults)); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("location admitted during close = %v", err)
	}
	endpointQuiet(t, stopped)
	endpointQuiet(t, closed)
	endpointQuiet(t, completed)
	release()
	endpointAwait(t, completed)
	endpointAwait(t, stopped)
	if err := endpointAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	if err := e.SetLocationProvider(nil); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("provider reset after endpoint closure = %v", err)
	}
	pending.complete(want, nil)
	claimed.complete(want, nil)
	endpointQuiet(t, pendingResults)
	endpointQuiet(t, inCallback)
	endpointQuiet(t, calls)
}

func TestLocationProviderCandidateValidationAndSecurity(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	udp := locationTestCandidate("plain-udp", "192.0.2.1:5060", TransportUDP)
	tls := locationTestCandidate("secure-tls", "192.0.2.2:5061", TransportTLS)
	for _, tc := range []struct {
		name      string
		target    RouteTarget
		values    []LocationCandidate
		wantError bool
	}{
		{name: "secure-required", target: RouteTarget{RequireSecure: true}, values: []LocationCandidate{tls, udp}, wantError: true},
		{name: "secure-preference-flag", target: RouteTarget{Transport: TransportInfo{Secure: true}}, values: []LocationCandidate{udp}, wantError: true},
		{name: "secure-explicit-type", target: RouteTarget{Transport: TransportInfo{Type: TransportTLS}}, values: []LocationCandidate{udp}, wantError: true},
		{name: "valid-TLS", target: RouteTarget{RequireSecure: true}, values: []LocationCandidate{tls}},
		{name: "local-transport", values: []LocationCandidate{locationTestCandidate("loop", "192.0.2.1:5060", TransportLoop)}, wantError: true},
		{name: "zero-port", values: []LocationCandidate{locationTestCandidate("port-absent", "192.0.2.1:0", TransportUDP)}, wantError: true},
		{name: "unspecified-address", values: []LocationCandidate{locationTestCandidate("unspecified", "[::]:5061", TransportTLS6)}, wantError: true},
		{name: "empty-success", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.target.Host = "secure-route.example.test"
			if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
				complete(tc.values, nil)
			}); err != nil {
				t.Fatal(err)
			}
			got := locationTestInline(t, e, t.Context(), tc.target)
			if tc.wantError {
				if !errors.Is(got.err, ErrInvalidLocation) || len(got.candidates) != 0 {
					t.Fatalf("invalid provider candidates = %+v, %v", got.candidates, got.err)
				}
			} else if got.err != nil || !slices.Equal(got.candidates, tc.values) {
				t.Fatalf("secure provider result = %+v, %v; want %+v", got.candidates, got.err, tc.values)
			}
		})
	}
}

func TestLocationLimitConfiguration(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	if e.limits.LocationRequests != 128 || e.limits.LocationCandidates != 64 {
		t.Fatalf("default location limits = %d requests, %d results", e.limits.LocationRequests, e.limits.LocationCandidates)
	}
	for _, limits := range []EndpointLimits{{LocationRequests: -1}, {LocationCandidates: -1}} {
		bad, err := NewEndpoint(Config{Limits: limits})
		if bad != nil {
			_ = bad.Close()
		}
		if bad != nil || err == nil {
			t.Fatalf("NewEndpoint with invalid location limits %+v = %p, %v", limits, bad, err)
		}
	}
}

type locationTestCustomContext struct {
	context.Context
	done     chan struct{}
	installs atomic.Int32
	stops    atomic.Int32
}

func (c *locationTestCustomContext) Done() <-chan struct{} { return c.done }

func (c *locationTestCustomContext) AfterFunc(fn func()) func() bool {
	c.installs.Add(1)
	stop := context.AfterFunc(c.Context, fn)
	return func() bool {
		c.stops.Add(1)
		return stop()
	}
}

func TestLocationCustomContextCancellationWithoutApplicationHooks(t *testing.T) {
	for _, callerCancels := range []bool{true, false} {
		name := "endpoint-closes"
		if callerCancels {
			name = "caller-cancels"
		}
		t.Run(name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			parent, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			ctx := &locationTestCustomContext{Context: parent, done: make(chan struct{})}
			calls := locationTestDeferred(t, e, 1)
			results := make(chan locationTestOutcome, 2)
			if err := e.Locate(ctx, RouteTarget{Host: "custom-context.example.test"}, locationTestRecord(results)); err != nil {
				t.Fatal(err)
			}
			req := endpointAwait(t, calls)
			closed := make(chan error, 1)
			cause := ErrEndpointClosed
			if callerCancels {
				cause = errors.New("application canceled location")
				cancel(cause)
				close(ctx.done)
			} else {
				go func() { closed <- e.Close() }()
			}
			got := endpointAwait(t, results)
			endpointAwait(t, req.ctx.Done())
			if len(got.candidates) != 0 || !errors.Is(got.err, cause) || !errors.Is(context.Cause(req.ctx), cause) {
				t.Fatalf("custom-context completion = %+v, %v; provider context cause %v; want %v",
					got.candidates, got.err, context.Cause(req.ctx), cause)
			}
			if callerCancels {
				go func() { closed <- e.Close() }()
			}
			if err := endpointAwait(t, closed); err != nil {
				t.Fatal(err)
			}
			req.complete(nil, errors.New("late custom-context result"))
			endpointQuiet(t, results)
			if installs, stops := ctx.installs.Load(), ctx.stops.Load(); installs != 0 || stops != 0 {
				t.Fatalf("custom context AfterFunc installed %d times and stopped %d times", installs, stops)
			}
		})
	}
}

type locationTestReentrantContext struct {
	context.Context
	armed atomic.Bool
	run   func()
}

func (c *locationTestReentrantContext) Done() <-chan struct{} {
	if c.armed.CompareAndSwap(true, false) {
		c.run()
	}
	return c.Context.Done()
}

func (c *locationTestReentrantContext) Value(key any) any {
	if c.armed.CompareAndSwap(true, false) {
		c.run()
	}
	return c.Context.Value(key)
}

func TestLocationCloseAllowsReentrantParentContextCleanup(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() {
		closed := make(chan error, 1)
		go func() { closed <- e.Close() }()
		if err := endpointAwait(t, closed); err != nil {
			t.Error(err)
		}
	})
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	hookEntered := make(chan int, 1)
	hookReturned := make(chan error, 1)
	unblockOnFailure := make(chan struct{})
	defer close(unblockOnFailure)
	ctx := &locationTestReentrantContext{Context: parent, run: func() {
		// Hold the parent method until reentrant Close returns. The test can
		// still release it if the outer Close is waiting for this same method.
		reentered := make(chan error, 1)
		go func() {
			e.mu.Lock()
			pending := e.location.PendingLocked()
			e.mu.Unlock()
			hookEntered <- pending
			reentered <- e.Close()
		}()
		select {
		case err := <-reentered:
			hookReturned <- err
		case <-unblockOnFailure:
		}
	}}
	calls := locationTestDeferred(t, e, 1)
	outcomes := make(chan locationTestOutcome, 2)
	if err := e.Locate(ctx, RouteTarget{Host: "reentrant-close.example.test"}, locationTestRecord(outcomes)); err != nil {
		t.Fatal(err)
	}
	request := endpointAwait(t, calls)
	ctx.armed.Store(true)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	if pending := endpointAwait(t, hookEntered); pending != 0 {
		t.Errorf("parent context cleanup began with %d location requests still counted", pending)
	}
	got := endpointAwait(t, outcomes)
	if len(got.candidates) != 0 || !errors.Is(got.err, ErrEndpointClosed) {
		t.Fatalf("deferred location completed with %+v, %v; want endpoint closure", got.candidates, got.err)
	}
	if err := endpointAwait(t, closed); err != nil {
		t.Fatalf("outer close = %v", err)
	}
	if err := endpointAwait(t, hookReturned); err != nil {
		t.Fatalf("reentrant close = %v", err)
	}
	request.complete(nil, errors.New("late location result"))
	endpointQuiet(t, outcomes)
}

type locationTestResolverContext struct {
	context.Context
	observe func(string)
}

func (c *locationTestResolverContext) Deadline() (time.Time, bool) {
	c.observe("Deadline")
	return c.Context.Deadline()
}

func (c *locationTestResolverContext) Value(key any) any {
	c.observe("Value")
	return c.Context.Value(key)
}

func TestLocationPlatformLookupDoesNotConsultActiveCallerContext(t *testing.T) {
	e := newEndpointTest(t, Config{})
	closeEndpoint := func() <-chan error {
		done := make(chan error, 1)
		go func() { done <- e.Close() }()
		return done
	}
	t.Cleanup(func() {
		if err := endpointAwait(t, closeEndpoint()); err != nil {
			t.Error(err)
		}
	})
	parent, cancel := context.WithTimeout(t.Context(), 2*endpointTestWait)
	defer cancel()
	activeMethod := make(chan string, 1)
	unblockOnFailure := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblockOnFailure) })
	defer release()
	var reenter atomic.Bool
	ctx := &locationTestResolverContext{Context: parent, observe: func(method string) {
		e.mu.Lock()
		pending := e.location.PendingLocked()
		e.mu.Unlock()
		if pending == 0 || !reenter.CompareAndSwap(false, true) {
			return
		}
		closed := closeEndpoint()
		activeMethod <- method
		select {
		case <-closed:
		case <-unblockOnFailure:
		}
	}}

	type submission struct {
		admission error
		outcome   locationTestOutcome
		inline    bool
	}
	returned := make(chan submission, 1)
	const port = 5071
	go func() {
		results := make(chan locationTestOutcome, 1)
		target := RouteTarget{Host: "localhost", Port: port, Transport: TransportTCP.Info()}
		err := e.Locate(ctx, target, locationTestRecord(results))
		select {
		case got := <-results:
			returned <- submission{admission: err, outcome: got, inline: true}
		default:
			returned <- submission{admission: err}
		}
	}()
	var result submission
	select {
	case method := <-activeMethod:
		release()
		endpointAwait(t, returned)
		t.Fatalf("built-in platform lookup called the application context's %s method during an active location", method)
	case result = <-returned:
	case <-time.After(endpointTestWait):
		t.Fatal("inline platform location did not return")
	}
	if result.admission != nil || !result.inline || result.outcome.err != nil || len(result.outcome.candidates) == 0 {
		t.Fatalf("localhost location = %+v; want a successful inline completion", result)
	}
	for _, candidate := range result.outcome.candidates {
		if candidate.Name != "localhost" || candidate.Address.Port() != port || !candidate.Address.Addr().IsLoopback() ||
			(candidate.Transport != TransportTCP && candidate.Transport != TransportTCP6) {
			t.Fatalf("localhost candidate = %+v; want loopback TCP at port %d", candidate, port)
		}
	}
	endpointQuiet(t, activeMethod)
	if err := endpointAwait(t, closeEndpoint()); err != nil {
		t.Fatal(err)
	}
}
func forbidLocationHostLookup(t *testing.T) func(context.Context, string, string) ([]netip.Addr, error) {
	t.Helper()
	return func(_ context.Context, network, address string) ([]netip.Addr, error) {
		t.Helper()
		t.Fatalf("unexpected backend lookup of %q using selector %q", address, network)
		return nil, nil
	}
}
