package network

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type observedHostLookupCause struct {
	called bool
}

func (*observedHostLookupCause) Error() string { return "caller canceled host lookup" }

func (c *observedHostLookupCause) Is(error) bool {
	c.called = true
	return false
}

func TestHostLookupCancellationDoesNotInvokeApplicationCause(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := new(observedHostLookupCause)
	cancel(cause)
	err := Cancellation(ctx)
	if cause.called {
		t.Fatal("cancellation invoked an application error method")
	}
	if !errors.Is(err, cause) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost its cause or status: %v", err)
	}
}

func TestHostLookupFamilyCapacityAndRetention(t *testing.T) {
	const host = "address-fixture.localhost"
	type lookupContextKey struct{}
	v4 := netip.MustParseAddr("127.0.0.1")
	v4Second := netip.MustParseAddr("127.0.0.2")
	v6 := netip.MustParseAddr("::1")
	mapped := netip.MustParseAddr("::ffff:127.0.0.1")
	scoped := netip.MustParseAddr("fe80::1%fixture")
	for _, tc := range []struct {
		name, network string
		family        addressFamily
		capacity      int
		answers, want []netip.Addr
	}{
		{
			"unspecified retains typed mixed results", "ip", familyAny, 7,
			[]netip.Addr{v6, {}, v4, mapped, scoped, v4Second}, []netip.Addr{v6, v4, mapped, scoped, v4Second},
		},
		{
			"unspecified single-family fixture", "ip", familyAny, 2,
			[]netip.Addr{v4}, []netip.Addr{v4},
		},
		{
			"explicit IPv4 leaves typed mapped answers excluded", "ip4", familyIPv4, 4,
			[]netip.Addr{v6, mapped, v4, {}, v4Second}, []netip.Addr{v4, v4Second},
		},
		{
			"explicit IPv6 preserves provider order and zone", "ip6", familyIPv6, 4,
			[]netip.Addr{v4, scoped, mapped, {}, v6}, []netip.Addr{scoped, mapped, v6},
		},
		{
			"capacity one scans for first matching address only", "ip4", familyIPv4, 1,
			[]netip.Addr{v6, {}, v4, v4Second}, []netip.Addr{v4},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), lookupContextKey{}, host)
			backing := guardedHostLookupStorage(tc.capacity)
			dst := backing[1 : 1+tc.capacity] // Spare cap must not expand writable length.
			answers := slices.Clone(tc.answers)
			calls := 0
			n, err := lookupHost(ctx, host, tc.family, dst, func(callCtx context.Context, network, name string) ([]netip.Addr, error) {
				calls++
				if callCtx.Value(lookupContextKey{}) != host || network != tc.network || name != host {
					t.Fatalf("backend lookup for %q with selector %q did not receive caller arguments", name, network)
				}
				return answers, nil
			})
			if err != nil || n != len(tc.want) || calls != 1 {
				t.Fatalf("lookup = (%d, %v), backend calls = %d, want %d successful results", n, err, calls, len(tc.want))
			}
			if !slices.Equal(answers, tc.answers) {
				t.Fatal("lookup mutated the backend's address slice")
			}
			assertHostLookupStorage(t, backing, tc.want...)

			for i := range answers {
				answers[i] = v4Second
			}
			another := guardedHostLookupStorage(1)
			n, err = lookupHost(ctx, host, familyAny, another[1:2:2], func(context.Context, string, string) ([]netip.Addr, error) {
				return answers, nil
			})
			if n != 1 || err != nil {
				t.Fatalf("separate repeated lookup = (%d, %v)", n, err)
			}
			assertHostLookupStorage(t, another, v4Second)
			assertHostLookupStorage(t, backing, tc.want...)
		})
	}
}

func TestHostLookupFailureAndCancellationPreserveStorage(t *testing.T) {
	const host = "address-fixture.invalid"
	canceled, cancel := context.WithCancelCause(t.Context())
	beforeCause := errors.New("fixture cancellation before lookup")
	cancel(beforeCause)
	deadlineCause := errors.New("fixture deadline before lookup")
	expired, stopDeadline := context.WithDeadlineCause(t.Context(), time.Time{}, deadlineCause)
	defer stopDeadline()
	resolverErr := errors.New("fixture resolver unavailable")
	for _, tc := range []struct {
		name, host  string
		ctx         context.Context
		family      addressFamily
		capacity    int
		calls       int
		answers     []netip.Addr
		backendErr  error
		expectCause error
	}{
		{name: "empty host", ctx: t.Context(), family: familyAny, capacity: 1},
		{name: "unsupported family", host: host, ctx: t.Context(), family: addressFamily(255), capacity: 1},
		{name: "zero writable length with spare capacity", host: host, ctx: t.Context(), family: familyIPv4},
		{name: "already canceled hostname", host: host, ctx: canceled, family: familyAny, capacity: 1, expectCause: beforeCause},
		{name: "already canceled numeric literal", host: "127.0.0.1", ctx: canceled, family: familyIPv4, capacity: 1, expectCause: beforeCause},
		{name: "already expired deadline", host: host, ctx: expired, family: familyAny, capacity: 1, expectCause: deadlineCause},
		{name: "resolver error even with answer", host: host, ctx: t.Context(), family: familyAny, capacity: 1, calls: 1,
			answers: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, backendErr: resolverErr, expectCause: resolverErr},
		{name: "resolver returns no matching typed answer", host: host, ctx: t.Context(), family: familyIPv4, capacity: 3, calls: 1,
			answers: []netip.Addr{{}, netip.MustParseAddr("::ffff:127.0.0.1"), netip.MustParseAddr("::1")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := guardedHostLookupStorage(tc.capacity)
			calls := 0
			n, err := lookupHost(tc.ctx, tc.host, tc.family, backing[1:1+tc.capacity], func(_ context.Context, _, _ string) ([]netip.Addr, error) {
				calls++
				return tc.answers, tc.backendErr
			})
			if n != 0 || err == nil || calls != tc.calls || (tc.expectCause != nil && !errors.Is(err, tc.expectCause)) {
				t.Fatalf("failed lookup = (%d, %v), backend calls = %d, want zero results, %d calls and cause %v",
					n, err, calls, tc.calls, tc.expectCause)
			}
			if standard := tc.ctx.Err(); standard != nil && !errors.Is(err, standard) {
				t.Fatalf("lookup error %v lost standard context error %v", err, standard)
			}
			assertHostLookupStorage(t, backing)
		})
	}

	t.Run("backend returned an answer after cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		cause := errors.New("fixture canceled while resolving")
		backing := guardedHostLookupStorage(2)
		n, err := lookupHost(ctx, host, familyAny, backing[1:3:3], func(callCtx context.Context, network, name string) ([]netip.Addr, error) {
			if network != "ip" || name != host || callCtx.Err() != nil {
				t.Fatal("unexpected context, selector or name at backend entry")
			}
			cancel(cause)
			if !errors.Is(context.Cause(callCtx), cause) {
				t.Fatal("backend context did not observe cancellation")
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		})
		if n != 0 || !errors.Is(err, cause) || !errors.Is(err, context.Canceled) {
			t.Fatalf("lookup returned (%d, %v) after cancellation, want context.Canceled and cause %v", n, err, cause)
		}
		assertHostLookupStorage(t, backing)
	})
}

func TestHostLookupNumericLoopbacks(t *testing.T) {
	for _, tc := range []struct {
		ip     string
		family addressFamily
	}{
		{"127.0.0.1", familyIPv4},
		{"::1", familyIPv6},
		{"::ffff:127.0.0.1", familyIPv6},
	} {
		t.Run(tc.ip, func(t *testing.T) {
			ip := netip.MustParseAddr(tc.ip)
			for _, family := range []addressFamily{familyAny, tc.family} {
				backing := guardedHostLookupStorage(2)
				n, err := lookupHost(t.Context(), tc.ip, family, backing[1:3:3], forbidHostLookup(t))
				if err != nil || n != 1 {
					t.Fatalf("numeric lookup with family %v = (%d, %v)", family, n, err)
				}
				assertHostLookupStorage(t, backing, ip)
			}
			got, err := lookupEndpointHost(t.Context(), tc.ip, tc.family)
			if err != nil || got != ip {
				t.Fatalf("built-in numeric callback = (%v, %v), want %v", got, err, ip)
			}
		})
	}

	first, second := guardedHostLookupStorage(1), guardedHostLookupStorage(1)
	for _, tc := range []struct {
		ip      string
		backing []networkEndpoint
	}{
		{"127.0.0.1", first}, {"127.0.0.2", second},
	} {
		if n, err := lookupHost(t.Context(), tc.ip, familyIPv4, tc.backing[1:2:2], nil); n != 1 || err != nil {
			t.Fatalf("consecutive numeric lookup of %q = (%d, %v)", tc.ip, n, err)
		}
	}
	assertHostLookupStorage(t, first, netip.MustParseAddr("127.0.0.1"))
	assertHostLookupStorage(t, second, netip.MustParseAddr("127.0.0.2"))

	if _, err := parseNetworkEndpoint(t.Context(), "[::1]:80", familyIPv6, false, nil); err == nil {
		t.Fatal("IPv6 endpoint parsing was enabled in the disabled profile")
	}
	var ipv6 [1]networkEndpoint
	if n, err := lookupHost(t.Context(), "::1", familyIPv6, ipv6[:], nil); n != 1 || err != nil || ipv6[0] != testNetworkEndpoint("::1", 0) {
		t.Fatalf("IPv6 host lookup with endpoint parsing disabled = (%d, %+v, %v)", n, ipv6[0], err)
	}
}

func TestHostLookupCrossFamilyProfiles(t *testing.T) {
	for _, tc := range []struct {
		name, literal, network string
		family                 addressFamily
		answer, want           netip.Addr
	}{
		{"resolver supplies IPv4-mapped IPv6", "127.0.0.1", "ip6", familyIPv6, netip.MustParseAddr("::ffff:127.0.0.1"), netip.MustParseAddr("::ffff:127.0.0.1")},
		{"resolver supplies no IPv4 for native IPv6", "::1", "ip4", familyIPv4, netip.Addr{}, netip.Addr{}},
		{"resolver supplies IPv6 for the IPv4 request", "::1", "ip4", familyIPv4, netip.MustParseAddr("::1"), netip.Addr{}},
		{"resolver supplies mapped rather than native IPv4", "::ffff:127.0.0.1", "ip4", familyIPv4, netip.MustParseAddr("::ffff:127.0.0.1"), netip.Addr{}},
		{"resolver supplies no synthesized IPv6 mapping", "127.0.0.1", "ip6", familyIPv6, netip.Addr{}, netip.Addr{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := guardedHostLookupStorage(1)
			calls := 0
			n, err := lookupHost(t.Context(), tc.literal, tc.family, backing[1:2:2], func(_ context.Context, network, host string) ([]netip.Addr, error) {
				calls++
				if network != tc.network || host != tc.literal {
					t.Fatalf("cross-family lookup = (%q, %q), want (%q, %q)", network, host, tc.network, tc.literal)
				}
				if !tc.answer.IsValid() {
					return nil, nil
				}
				return []netip.Addr{tc.answer}, nil
			})
			if calls != 1 {
				t.Fatalf("cross-family lookup called backend %d times, want one", calls)
			}
			if tc.want.IsValid() {
				if n != 1 || err != nil {
					t.Fatalf("cross-family successful lookup = (%d, %v)", n, err)
				}
				assertHostLookupStorage(t, backing, tc.want)
			} else {
				if n != 0 || err == nil {
					t.Fatalf("cross-family lookup = (%d, %v), target family unavailable", n, err)
				}
				assertHostLookupStorage(t, backing)
			}
		})
	}
}

func TestPlatformHostAddressNormalization(t *testing.T) {
	mapped := netip.MustParseAddr("::ffff:127.0.0.1")
	v4, v6 := netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")
	scoped := netip.MustParseAddr("fe80::1%fixture")
	for _, tc := range []struct {
		name, network string
		numeric       bool
		address, want netip.Addr
	}{
		{"platform hostname with family inference", "ip", false, mapped, v4},
		{"platform hostname with explicit IPv4", "ip4", false, mapped, v4},
		{"platform hostname with explicit IPv6", "ip6", false, mapped, mapped},
		{"cross-family numeric answer stays mapped", "ip4", true, mapped, mapped},
		{"numeric IPv6 mapped answer stays mapped", "ip6", true, mapped, mapped},
		{"IPv6 native hostname", "ip", false, v6, v6},
		{"IPv4 native hostname", "ip4", false, v4, v4},
		{"IPv6 scope stays intact", "ip", false, scoped, scoped},
		{"invalid address stays invalid", "ip", false, netip.Addr{}, netip.Addr{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizePlatformHostAddress(tc.network, tc.numeric, tc.address); got != tc.want {
				t.Fatalf("normalized typed address = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConvertNetworkEndpointFamilies(t *testing.T) {
	source4 := testNetworkEndpoint("192.0.2.7", 443)
	source6 := testNetworkEndpoint("2001:db8::7%fixture", 443)
	source6.flow = 0x1234ABCD
	for _, tc := range []struct {
		name   string
		source networkEndpoint
		family addressFamily
	}{
		{"IPv4 identity", source4, familyIPv4}, {"IPv6 identity with scope and flow", source6, familyIPv6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyValue, err := convertNetworkEndpoint(t.Context(), tc.source, tc.family, forbidHostLookup(t))
			if err != nil || copyValue != tc.source {
				t.Fatalf("same-family result = (%+v, %v), want complete %+v", copyValue, err, tc.source)
			}
			updated := netip.AddrPortFrom(copyValue.addrPort.Addr(), 0)
			copyValue.addrPort = updated
			if tc.source.addrPort.Port() != 443 {
				t.Fatal("converted copy changed original port")
			}
		})
	}

	t.Run("controlled mapped address preserves port", func(t *testing.T) {
		mapped := netip.MustParseAddr("::ffff:192.0.2.7")
		got, err := convertNetworkEndpoint(t.Context(), source4, familyIPv6, func(_ context.Context, network, address string) ([]netip.Addr, error) {
			if network != "ip6" || address != "192.0.2.7" {
				t.Fatalf("conversion lookup = (%q, %q), want IPv6 for numeric source", network, address)
			}
			return []netip.Addr{source4.addrPort.Addr(), mapped}, nil
		})
		if err != nil || got != testNetworkEndpoint("::ffff:192.0.2.7", 443) {
			t.Fatalf("mapped conversion = (%+v, %v)", got, err)
		}
	})

	t.Run("cross-family zone comes from result", func(t *testing.T) {
		result := netip.MustParseAddr("fe80::7%target")
		got, err := convertNetworkEndpoint(t.Context(), source4, familyIPv6, func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{result}, nil
		})
		if err != nil || got != testNetworkEndpoint("fe80::7%target", 443) {
			t.Fatalf("scoped conversion = (%+v, %v)", got, err)
		}
	})

	t.Run("cross-family conversion drops source scope and flow", func(t *testing.T) {
		result := netip.MustParseAddr("192.0.2.7")
		got, err := convertNetworkEndpoint(t.Context(), source6, familyIPv4, func(_ context.Context, network, address string) ([]netip.Addr, error) {
			if network != "ip4" || address != "2001:db8::7%fixture" {
				t.Fatalf("conversion lookup = (%q, %q), want IPv4 for original scoped numeric source", network, address)
			}
			return []netip.Addr{result}, nil
		})
		if err != nil || got != testNetworkEndpoint("192.0.2.7", 443) {
			t.Fatalf("result retained source metadata or lost port: (%+v, %v)", got, err)
		}
	})

	for _, ip := range []string{"2001:db8::7", "::ffff:192.0.2.7", "::192.0.2.7"} {
		t.Run("no IPv4 for "+ip, func(t *testing.T) {
			source := testNetworkEndpoint(ip, 443)
			got, err := convertNetworkEndpoint(t.Context(), source, familyIPv4, func(_ context.Context, network, address string) ([]netip.Addr, error) {
				if network != "ip4" || address != source.addrPort.Addr().String() {
					t.Fatalf("conversion lookup = (%q, %q), want IPv4 for numeric source %v", network, address, source.addrPort.Addr())
				}
				return []netip.Addr{source.addrPort.Addr()}, nil
			})
			if err == nil || got.addrPort.IsValid() {
				t.Fatalf("conversion gave usable endpoint %+v for unavailable family, error %v", got, err)
			}
		})
	}
	for _, tc := range []struct {
		source networkEndpoint
		family addressFamily
	}{
		{source4, familyAny}, {source6, addressFamily(255)}, {networkEndpoint{}, familyIPv4},
	} {
		if got, err := convertNetworkEndpoint(t.Context(), tc.source, tc.family, forbidHostLookup(t)); err == nil || got.addrPort.IsValid() {
			t.Fatalf("invalid conversion returned (%+v, %v)", got, err)
		}
	}
}

func TestLocalHostnameValue(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Skip("operating system did not supply a hostname")
	}
	if len(hostname) == 0 {
		t.Fatal("operating system reported an empty hostname")
	}
}

func TestLocalLoopbackInterfaceValues(t *testing.T) {
	addresses := localLoopbackTestAddresses(t)
	for _, tc := range []struct {
		name, input string
		family      addressFamily
		ipv4        bool
	}{
		{"IPv4", "127.0.0.1", familyIPv4, true}, {"IPv6", "::1", familyIPv6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requested := netip.MustParseAddr(tc.input)
			matches := func(local netip.Addr) bool { return local.IsLoopback() && local.Is4() == tc.ipv4 }
			local, peer, err := loopbackInterface(tc.family, requested)
			if !slices.ContainsFunc(addresses, matches) {
				if err == nil || local.IsValid() {
					t.Fatalf("loopback query reported address %v in a family without a local interface, error %v", local, err)
				}
				t.Log("local interface unavailable in this family; absence behavior verified")
				return
			}
			if err != nil || !matches(local) || !slices.Contains(addresses, local) || peer != requested {
				t.Fatalf("loopback query = (%v, %v, %v), want a local loopback of this family and peer %v", local, peer, err, requested)
			}
			localOnly, _, err := loopbackInterface(tc.family, requested)
			if err != nil || !matches(localOnly) || !slices.Contains(addresses, localOnly) {
				t.Fatalf("loopback query ignoring peer = (%v, %v)", localOnly, err)
			}
		})
	}
}

func TestLoopbackInterfaceRejectsInvalidDestination(t *testing.T) {
	for _, tc := range []struct {
		family addressFamily
		peer   netip.Addr
	}{
		{familyIPv4, netip.MustParseAddr("::1")},
		{familyIPv6, netip.MustParseAddr("127.0.0.1")},
		{familyIPv4, netip.MustParseAddr("192.0.2.7")},
		{familyIPv6, netip.MustParseAddr("2001:db8::7")},
		{familyIPv4, netip.Addr{}},
	} {
		if local, _, err := loopbackInterface(tc.family, tc.peer); err == nil || local.IsValid() {
			t.Fatalf("invalid loopback query (family %v, peer %v) returned %v, error %v", tc.family, tc.peer, local, err)
		}
	}
}

func BenchmarkHostLookup(b *testing.B) {
	for _, tc := range []struct {
		name, literal string
		family        addressFamily
	}{
		{"IPv4", "127.0.0.1", familyIPv4},
		{"IPv6", "::1", familyIPv6},
		{"mapped-IPv6", "::ffff:127.0.0.1", familyIPv6},
	} {
		b.Run(tc.name, func(b *testing.B) {
			want := netip.AddrPortFrom(netip.MustParseAddr(tc.literal), 0)
			b.Run("netip", func(b *testing.B) {
				var result netip.AddrPort
				b.ReportAllocs()
				for b.Loop() {
					ip, err := netip.ParseAddr(tc.literal)
					if err != nil {
						b.Fatal(err)
					}
					result = netip.AddrPortFrom(ip, 0)
				}
				if result != want {
					b.Fatalf("numeric baseline = %v, want %v", result, want)
				}
			})
			b.Run("bounded", func(b *testing.B) {
				ctx := b.Context()
				var result [1]networkEndpoint
				b.ReportAllocs()
				for b.Loop() {
					n, err := lookupHost(ctx, tc.literal, tc.family, result[:], nil)
					if n != 1 || err != nil {
						b.Fatalf("bounded numeric lookup = (%d, %v)", n, err)
					}
				}
				if result[0].addrPort != want {
					b.Fatalf("bounded numeric lookup = %v, want %v", result[0].addrPort, want)
				}
			})
		})
	}
	b.Run("controlled-family-filter", func(b *testing.B) {
		ctx := b.Context()
		var result [1]networkEndpoint
		wanted := netip.MustParseAddr("127.0.0.1")
		answers := []netip.Addr{netip.MustParseAddr("::1"), {}, netip.MustParseAddr("::ffff:127.0.0.1"), wanted, netip.MustParseAddr("127.0.0.2")}
		lookup := func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil }
		b.ReportAllocs()
		for b.Loop() {
			n, err := lookupHost(ctx, "address-fixture.localhost", familyIPv4, result[:], lookup)
			if n != 1 || err != nil {
				b.Fatalf("bounded hostname lookup = (%d, %v)", n, err)
			}
		}
		if result[0].addrPort != netip.AddrPortFrom(wanted, 0) {
			b.Fatalf("filtered IPv4 answer = %v, want %v", result[0].addrPort, wanted)
		}
	})
}

func forbidHostLookup(t *testing.T) hostLookup {
	t.Helper()
	return func(_ context.Context, network, address string) ([]netip.Addr, error) {
		t.Helper()
		t.Fatalf("unexpected backend lookup of %q using selector %q", address, network)
		return nil, nil
	}
}

func guardedHostLookupStorage(capacity int) []networkEndpoint {
	backing := make([]networkEndpoint, capacity+2)
	for i := range backing {
		backing[i] = testNetworkEndpoint("203.0.113.99", 49152)
		backing[i].flow = uint32(i + 1)
	}
	return backing
}

func assertHostLookupStorage(t *testing.T, backing []networkEndpoint, want ...netip.Addr) {
	t.Helper()
	expected := guardedHostLookupStorage(len(backing) - 2)
	for i, addr := range want {
		expected[i+1] = networkEndpoint{addrPort: netip.AddrPortFrom(addr, 0)}
	}
	if !slices.Equal(backing, expected) {
		t.Fatalf("lookup backing = %+v, want %+v including guards and unused results", backing, expected)
	}
}

func localLoopbackTestAddresses(t *testing.T) []netip.Addr {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal("cannot enumerate local network interfaces")
	}
	var addresses []netip.Addr
	for _, local := range interfaces {
		if local.Flags&(net.FlagLoopback|net.FlagUp) != net.FlagLoopback|net.FlagUp {
			continue
		}
		bound, err := local.Addrs()
		if err != nil {
			t.Fatal("cannot inspect addresses of an up loopback interface")
		}
		for _, address := range bound {
			text, _, _ := strings.Cut(address.String(), "/")
			if ip, err := netip.ParseAddr(text); err == nil {
				addresses = append(addresses, ip)
			}
		}
	}
	return addresses
}
