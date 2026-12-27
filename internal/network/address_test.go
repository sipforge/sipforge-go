package network

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"testing"
	"time"
)

func TestNumericAddressValues(t *testing.T) {
	for _, tc := range []struct {
		spelling, canonical string
		want                netip.Addr
	}{
		{"192.0.2.7", "192.0.2.7", netip.AddrFrom4([4]byte{0xC0, 0, 2, 7})},
		{"255.255.255.255", "255.255.255.255", netip.AddrFrom4([4]byte{255, 255, 255, 255})},
		{"2001:0DB8:0000:0000:0000:0000:0000:0007", "2001:db8::7", netip.AddrFrom16([16]byte{0x20, 1, 0x0D, 0xB8, 15: 7})},
		{"2001:db8::7", "2001:db8::7", netip.AddrFrom16([16]byte{0x20, 1, 0x0D, 0xB8, 15: 7})},
		{"::ffff:192.0.2.7", "::ffff:192.0.2.7", netip.AddrFrom16([16]byte{10: 0xFF, 0xFF, 0xC0, 0, 2, 7})},
		{"::ffff:c000:207", "::ffff:192.0.2.7", netip.AddrFrom16([16]byte{10: 0xFF, 0xFF, 0xC0, 0, 2, 7})},
	} {
		t.Run(tc.spelling, func(t *testing.T) {
			got, err := netip.ParseAddr(tc.spelling)
			if err != nil || got != tc.want || got.Is4() != tc.want.Is4() || got.Is6() != tc.want.Is6() {
				t.Fatalf("parse = (%v, %v), want %v in the same family", got, err, tc.want)
			}
			if got.Is4() {
				if got.As4() != tc.want.As4() {
					t.Fatalf("IPv4 bytes = %x, want %x", got.As4(), tc.want.As4())
				}
			} else if got.As16() != tc.want.As16() {
				t.Fatalf("IPv6 bytes = %x, want %x", got.As16(), tc.want.As16())
			}
			checkAddressAppend(t, tc.canonical, func(dst []byte) ([]byte, error) { return got.AppendTo(dst), nil })
			roundTrip, err := netip.ParseAddr(string(got.AppendTo(nil)))
			if err != nil || roundTrip != tc.want {
				t.Fatalf("round trip = (%v, %v), want %v", roundTrip, err, tc.want)
			}
		})
	}
	for _, malformed := range []string{"192.0.2.256", "2001::db8::7"} {
		if got, err := netip.ParseAddr(malformed); err == nil {
			t.Errorf("malformed numeric address %q accepted as %v", malformed, got)
		}
	}
}

func TestSplitAndParseNumericEndpoints(t *testing.T) {
	for _, tc := range []struct {
		text, host, ip   string
		family, selected addressFamily
		port             uint16
	}{
		{"192.0.2.7:80", "192.0.2.7", "192.0.2.7", familyAny, familyIPv4, 80},
		{"192.0.2.7", "192.0.2.7", "192.0.2.7", familyAny, familyIPv4, 0},
		{"192.0.2.7:", "192.0.2.7", "192.0.2.7", familyAny, familyIPv4, 0},
		{"[2001:db8::7]:80", "2001:db8::7", "2001:db8::7", familyAny, familyIPv6, 80},
		{"[2001:db8::7]", "2001:db8::7", "2001:db8::7", familyAny, familyIPv6, 0},
		{"[2001:db8::7]:", "2001:db8::7", "2001:db8::7", familyAny, familyIPv6, 0},
		{"2001:db8::7:443", "2001:db8::7:443", "2001:db8::7:443", familyAny, familyIPv6, 0},
		{"[2001:db8::7]:443", "2001:db8::7", "2001:db8::7", familyIPv6, familyIPv6, 443},
		{"[fe80::1%1]:80", "fe80::1%1", "fe80::1%1", familyAny, familyIPv6, 80},
		{"[::ffff:192.0.2.7]:80", "::ffff:192.0.2.7", "::ffff:192.0.2.7", familyAny, familyIPv6, 80},
		{":80", "", "0.0.0.0", familyAny, familyIPv4, 80},
		{":", "", "0.0.0.0", familyAny, familyIPv4, 0},
		{":00080", "", "0.0.0.0", familyIPv4, familyIPv4, 80},
		{"[::]:80", "::", "::", familyAny, familyIPv6, 80},
		{"::", "::", "::", familyIPv6, familyIPv6, 0},
	} {
		t.Run(tc.text, func(t *testing.T) {
			host, selected, port, err := splitAddress(tc.text, tc.family)
			if err != nil || host != tc.host || selected != tc.selected || port != tc.port {
				t.Fatalf("split = (%q, %v, %d, %v), want (%q, %v, %d, nil)", host, selected, port, err, tc.host, tc.selected, tc.port)
			}
			got, err := parseNetworkEndpoint(t.Context(), tc.text, tc.family, true, forbidAddressLookup(t))
			want := testNetworkEndpoint(tc.ip, tc.port)
			if err != nil || got != want {
				t.Fatalf("parse = (%+v, %v), want (%+v, nil)", got, err, want)
			}
			if tc.host == "fe80::1%1" && (got.addrPort.Addr().Zone() != "1" || got.addrPort.Addr().WithZone("") != netip.MustParseAddr("fe80::1")) {
				t.Fatalf("scoped endpoint address = %v, want fe80::1 and zone 1", got.addrPort.Addr())
			}
		})
	}
}

func TestEndpointPortGrammar(t *testing.T) {
	for _, tc := range []struct {
		host, ip       string
		explicit       addressFamily
		expectResolver bool
	}{
		{"192.0.2.7", "192.0.2.7", familyIPv4, false},
		{"address-fixture.localhost", "127.0.0.1", familyIPv4, true},
		{"[2001:db8::7]", "2001:db8::7", familyIPv6, false},
	} {
		t.Run(tc.host, func(t *testing.T) {
			for _, family := range []addressFamily{familyAny, tc.explicit} {
				t.Run(fmt.Sprint(family), func(t *testing.T) {
					for _, port := range []struct {
						text string
						want uint16
					}{
						{"0", 0}, {"00080", 80}, {"65535", 65535},
					} {
						input := tc.host + ":" + port.text
						host, selected, splitPort, err := splitAddress(input, family)
						if err != nil || selected != tc.explicit || splitPort != port.want {
							t.Errorf("split %q = (%q, %v, %d, %v), want family %v and port %d", input, host, selected, splitPort, err, tc.explicit, port.want)
						}
						calls := 0
						got, err := parseNetworkEndpoint(t.Context(), input, family, true, func(_ context.Context, host string, selected addressFamily) (netip.Addr, error) {
							calls++
							if !tc.expectResolver || host != tc.host || selected != tc.explicit {
								t.Fatalf("unexpected lookup of %q for family %v", host, selected)
							}
							return netip.MustParseAddr(tc.ip), nil
						})
						want := testNetworkEndpoint(tc.ip, port.want)
						if err != nil || got != want || calls > 1 || (calls == 1) != tc.expectResolver {
							t.Errorf("parse %q = (%+v, %v), resolution calls %d, want %+v", input, got, err, calls, want)
						}
					}
					for _, port := range []string{"65536", "+80", "-80", " 80", "80 ", "\t80", "80\n", "http", "000080", "0x50", "４"} {
						input := tc.host + ":" + port
						if _, _, _, err := splitAddress(input, family); err == nil {
							t.Errorf("split accepted invalid port %q", input)
						}
						if _, err := parseNetworkEndpoint(t.Context(), input, family, true, forbidAddressLookup(t)); err == nil {
							t.Errorf("parse accepted invalid port %q", input)
						}
					}
				})
			}
		})
	}
}

func TestEndpointMalformedSyntaxAndIPv6Profile(t *testing.T) {
	for _, tc := range []struct {
		text   string
		family addressFamily
	}{
		{"", familyAny},
		{"[2001:db8::7", familyAny},
		{"192.0.2.7]", familyAny},
		{"[]:80", familyAny},
		{"[192.0.2.7]:80", familyAny},
		{"[address-fixture.invalid]:80", familyAny},
		{"[2001:db8::7]80", familyAny},
		{"[2001:db8::7]:80", familyIPv4},
		{"192.0.2.7:80", familyIPv6},
	} {
		t.Run(fmt.Sprintf("%q/family-%v", tc.text, tc.family), func(t *testing.T) {
			if _, _, _, err := splitAddress(tc.text, tc.family); err == nil {
				t.Errorf("split accepted %q with family %v", tc.text, tc.family)
			}
			if _, err := parseNetworkEndpoint(t.Context(), tc.text, tc.family, true, forbidAddressLookup(t)); err == nil {
				t.Errorf("parse accepted %q with family %v", tc.text, tc.family)
			}
		})
	}

	const ipv6 = "[2001:db8::7]:80"
	if _, err := parseNetworkEndpoint(t.Context(), ipv6, familyAny, false, forbidAddressLookup(t)); err == nil {
		t.Fatal("disabled IPv6 profile accepted an IPv6 endpoint")
	}
	host, family, port, err := splitAddress(ipv6, familyAny)
	if err != nil || host != "2001:db8::7" || family != familyIPv6 || port != 80 {
		t.Fatalf("IPv6 split = (%q, %v, %d, %v)", host, family, port, err)
	}
	if got, err := netip.ParseAddr(host); err != nil || got != netip.MustParseAddr("2001:db8::7") {
		t.Fatalf("IPv6 numeric conversion = (%v, %v)", got, err)
	}
	if got, err := parseNetworkEndpoint(t.Context(), "192.0.2.7:80", familyAny, false, forbidAddressLookup(t)); err != nil || got != testNetworkEndpoint("192.0.2.7", 80) {
		t.Fatalf("IPv4 endpoint in disabled IPv6 profile = (%+v, %v)", got, err)
	}
}

func TestLegacyIPv6WildcardProfile(t *testing.T) {
	for _, tc := range []struct {
		text string
		port uint16
	}{
		{":::80", 80}, {":::", 0},
	} {
		t.Run(tc.text, func(t *testing.T) {
			got, err := parseNetworkEndpoint(t.Context(), tc.text, familyAny, true, forbidAddressLookup(t))
			if err != nil || got != testNetworkEndpoint("::", tc.port) {
				t.Fatalf("legacy IPv6 wildcard = (%+v, %v), want :: with port %d", got, err, tc.port)
			}
			for _, family := range []addressFamily{familyAny, familyIPv4, familyIPv6} {
				if _, _, _, err := splitAddress(tc.text, family); err == nil {
					t.Errorf("split accepted legacy wildcard %q for family %v", tc.text, family)
				}
				if family != familyAny {
					if _, err := parseNetworkEndpoint(t.Context(), tc.text, family, true, forbidAddressLookup(t)); err == nil {
						t.Errorf("explicit family %v accepted legacy wildcard %q", family, tc.text)
					}
				}
			}
			if _, err := parseNetworkEndpoint(t.Context(), tc.text, familyAny, false, forbidAddressLookup(t)); err == nil {
				t.Errorf("disabled IPv6 profile accepted legacy wildcard %q", tc.text)
			}
		})
	}
}

func TestEndpointInjectedLookup(t *testing.T) {
	const unavailable = "address-fixture.invalid"
	host, family, port, err := splitAddress(unavailable+":80", familyAny)
	if err != nil || host != unavailable || family != familyIPv4 || port != 80 {
		t.Fatalf("split unresolved hostname = (%q, %v, %d, %v)", host, family, port, err)
	}
	if _, err := parseNetworkEndpoint(t.Context(), unavailable+":80", familyAny, true, nil); err == nil {
		t.Fatal("full parser accepted hostname without a resolver")
	}

	type testContextKey struct{}
	const marker = "endpoint fixture"
	ctx := context.WithValue(t.Context(), testContextKey{}, marker)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for _, tc := range []struct {
		name, host, answer string
		request, expected  addressFamily
		lookupErr          error
		wantErr            bool
	}{
		{"inferred IPv4", "Address-Fixture.localhost", "127.0.0.1", familyAny, familyIPv4, nil, false},
		{"explicit IPv6", "address-fixture.localhost", "2001:db8::7", familyIPv6, familyIPv6, nil, false},
		{"explicit mapped IPv6", "address-fixture.localhost", "::ffff:192.0.2.7", familyIPv6, familyIPv6, nil, false},
		{"unavailable", unavailable, "", familyAny, familyIPv4, errors.New("fixture resolver unavailable"), true},
		{"invalid answer", unavailable, "", familyAny, familyIPv4, nil, true},
		{"foreign IPv6 for IPv4", unavailable, "2001:db8::7", familyAny, familyIPv4, nil, true},
		{"mapped answer for native IPv4", unavailable, "::ffff:192.0.2.7", familyIPv4, familyIPv4, nil, true},
		{"foreign IPv4 for IPv6", unavailable, "192.0.2.7", familyIPv6, familyIPv6, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got, err := parseNetworkEndpoint(ctx, tc.host+":80", tc.request, true, func(callCtx context.Context, host string, family addressFamily) (netip.Addr, error) {
				calls++
				callDeadline, ok := callCtx.Deadline()
				if host != tc.host || family != tc.expected || callCtx.Value(testContextKey{}) != marker ||
					!ok || !callDeadline.Equal(deadline) {
					t.Fatalf("lookup got host %q, family %v, deadline (%v, %t), context marker %v",
						host, family, callDeadline, ok, callCtx.Value(testContextKey{}))
				}
				if tc.answer == "" {
					return netip.Addr{}, tc.lookupErr
				}
				return netip.MustParseAddr(tc.answer), tc.lookupErr
			})
			if calls != 1 {
				t.Fatalf("lookup count = %d, want 1", calls)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatalf("full parser accepted unavailable or foreign-family address %+v", got)
				}
				return
			}
			if err != nil || got != testNetworkEndpoint(tc.answer, 80) {
				t.Fatalf("resolved endpoint = (%+v, %v), want %v with port 80", got, err, tc.answer)
			}
		})
	}

	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := parseNetworkEndpoint(canceled, unavailable, familyAny, true, func(callCtx context.Context, _ string, _ addressFamily) (netip.Addr, error) {
		if !errors.Is(callCtx.Err(), context.Canceled) {
			t.Fatal("lookup context did not observe caller cancellation")
		}
		return netip.Addr{}, callCtx.Err()
	}); err == nil {
		t.Fatal("canceled hostname lookup succeeded")
	}
}

func TestEndpointCountedRenderingAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, ip, want string
		port           uint16
		withPort       bool
		bracket        bool
		roundTrip      bool
	}{
		{"IPv4 address", "192.0.2.7", "192.0.2.7", 0, false, false, true},
		{"IPv4 ignores brackets", "192.0.2.7", "192.0.2.7:0", 0, true, true, true},
		{"IPv4 zero port", "192.0.2.7", "192.0.2.7:0", 0, true, false, true},
		{"IPv4 explicit port", "192.0.2.7", "192.0.2.7:443", 443, true, false, true},
		{"IPv6 plain host", "2001:db8::7", "2001:db8::7", 0, false, false, true},
		{"IPv6 unbracketed with port", "2001:db8::7", "2001:db8::7:0", 0, true, false, false},
		{"IPv6 bracketed host", "2001:db8::7", "[2001:db8::7]", 0, false, true, true},
		{"IPv6 bracketed with zero port", "2001:db8::7", "[2001:db8::7]:0", 0, true, true, true},
		{"IPv6 bracketed with explicit port", "2001:db8::7", "[2001:db8::7]:443", 443, true, true, true},
		{"IPv6 scope retained", "fe80::1%1", "[fe80::1%1]:80", 80, true, true, true},
		{"mapped family is not unwrapped", "::ffff:192.0.2.7", "[::ffff:192.0.2.7]:80", 80, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := testNetworkEndpoint(tc.ip, tc.port)
			checkAddressAppend(t, tc.want, func(dst []byte) ([]byte, error) {
				return endpoint.appendText(dst, tc.withPort, tc.bracket)
			})
			if tc.roundTrip {
				rendered, err := endpoint.appendText(nil, tc.withPort, tc.bracket)
				if err != nil {
					t.Fatal(err)
				}
				parsed, err := parseNetworkEndpoint(t.Context(), string(rendered), familyAny, true, nil)
				if err != nil || parsed != endpoint {
					t.Fatalf("round trip = (%+v, %v), want %+v", parsed, err, endpoint)
				}
			}
		})
	}

	var invalid networkEndpoint
	dst := []byte("prefixXXXXX")
	if _, err := invalid.appendText(dst[:6], true, true); err == nil {
		t.Fatal("invalid address rendering succeeded")
	}
	if string(dst) != "prefixXXXXX" {
		t.Fatalf("invalid rendering changed destination to %q", dst)
	}
}

func TestEndpointAddressComparisonAndCopies(t *testing.T) {
	v4 := testNetworkEndpoint("192.0.2.7", 80)
	mapped := testNetworkEndpoint("::ffff:192.0.2.7", 80)
	if !v4.addrPort.Addr().Is4() || !mapped.addrPort.Addr().Is4In6() || v4.addrPort.Compare(mapped.addrPort) == 0 {
		t.Fatalf("native and mapped endpoint identities were merged: %v and %v", v4.addrPort, mapped.addrPort)
	}
	prior := testNetworkEndpoint("192.0.2.7", 65535)
	next := testNetworkEndpoint("192.0.2.8", 0)
	if prior.addrPort.Compare(next.addrPort) >= 0 {
		t.Fatal("address order did not take precedence over port order")
	}
	for _, host := range []string{"192.0.2.7", "2001:db8::7"} {
		for _, pair := range [][2]uint16{{32767, 32768}, {32768, 65535}} {
			a, z := testNetworkEndpoint(host, pair[0]), testNetworkEndpoint(host, pair[1])
			if a.addrPort.Compare(z.addrPort) >= 0 || z.addrPort.Compare(a.addrPort) <= 0 {
				t.Fatalf("compare same address %q ports %v did not preserve unsigned order", host, pair)
			}
		}
	}

	v4Destination := testNetworkEndpoint("192.0.2.8", 443)
	if got, ok := v4Destination.withAddressFrom(v4); !ok || got != testNetworkEndpoint("192.0.2.7", 443) {
		t.Fatalf("IPv4 address-only copy = (%+v, %t)", got, ok)
	}
	destination := testNetworkEndpoint("fe80::8%left", 443)
	destination.flow = 0x0102ABCD
	source := testNetworkEndpoint("fe80::7%right", 80)
	source.flow = 0x40
	want := testNetworkEndpoint("fe80::7%left", 443)
	want.flow = destination.flow
	if got, ok := destination.withAddressFrom(source); !ok || got != want {
		t.Fatalf("IPv6 address-only copy = (%+v, %t), want %+v", got, ok, want)
	}
	unscoped := testNetworkEndpoint("fe80::8", 443)
	if got, ok := unscoped.withAddressFrom(source); !ok || got != testNetworkEndpoint("fe80::7", 443) {
		t.Fatalf("address-only copy imported source zone or metadata: (%+v, %t)", got, ok)
	}
	for _, tc := range []struct{ dst, src networkEndpoint }{
		{v4, mapped}, {mapped, v4}, {destination, v4}, {destination, networkEndpoint{}}, {networkEndpoint{}, source},
	} {
		if got, ok := tc.dst.withAddressFrom(tc.src); ok || got != tc.dst {
			t.Fatalf("incompatible copy from %+v to %+v gave (%+v, %t)", tc.src, tc.dst, got, ok)
		}
	}

	for _, original := range []networkEndpoint{v4, unscoped, source} {
		value := original
		copyValue := value
		if copyValue != original || copyValue.addrPort.Compare(original.addrPort) != 0 {
			t.Fatalf("complete copy = %+v, want %+v", copyValue, original)
		}
		value.flow = 9999
		value.addrPort = netip.AddrPortFrom(value.addrPort.Addr(), 0)
		if copyValue != original {
			t.Fatal("complete copy changed after source was updated")
		}
	}
}

func TestEndpointPortAndWildcard(t *testing.T) {
	for _, tc := range []struct {
		ip          string
		unspecified bool
	}{
		{"0.0.0.0", true}, {"127.0.0.1", false}, {"::", true}, {"::1", false},
		{"192.0.2.7", false}, {"fe80::1%zone", false},
	} {
		t.Run(tc.ip, func(t *testing.T) {
			value := testNetworkEndpoint(tc.ip, 1)
			address := value.addrPort.Addr()
			for _, port := range []uint16{0, 80, 65535} {
				value.addrPort = netip.AddrPortFrom(value.addrPort.Addr(), port)
				if value.addrPort.Port() != port || value.addrPort.Addr() != address || value.addrPort.Addr().IsUnspecified() != tc.unspecified {
					t.Fatalf("after setting port %d, endpoint = %v, wildcard = %t", port, value.addrPort, value.addrPort.Addr().IsUnspecified())
				}
			}
		})
	}
}

func FuzzNetworkEndpointCountedRoundTrip(f *testing.F) {
	f.Add("192.0.2.7:00080", uint8(0), true)
	f.Add("[2001:db8::7]:65535", uint8(2), true)
	f.Add("[::ffff:192.0.2.7]:80", uint8(2), true)
	f.Add("2001:db8::7:443", uint8(0), true)
	f.Add("[fe80::1%1]:80", uint8(0), true)
	f.Add(":::80", uint8(0), true)
	f.Add(":80", uint8(0), false)
	f.Add("[::1]:80", uint8(0), false)
	f.Add("bad-address.invalid:80", uint8(0), true)
	f.Fuzz(func(t *testing.T, addr string, choice uint8, allowIPv6 bool) {
		if len(addr) > 1024 {
			return
		}
		family := [...]addressFamily{familyAny, familyIPv4, familyIPv6}[choice%3]
		_, splitFamily, splitPort, splitErr := splitAddress(addr, family)
		endpoint, err := parseNetworkEndpoint(t.Context(), addr, family, allowIPv6, nil)
		if err != nil {
			return
		}
		address := endpoint.addrPort.Addr()
		if !endpoint.addrPort.IsValid() || (address.Is6() && !allowIPv6) ||
			(family == familyIPv4 && !address.Is4()) || (family == familyIPv6 && !address.Is6()) {
			t.Fatalf("parser returned %v for input %q, family %v, IPv6 enabled %t", endpoint.addrPort, addr, family, allowIPv6)
		}
		if splitErr == nil && (endpoint.addrPort.Port() != splitPort ||
			(splitFamily == familyIPv4 && !address.Is4()) || (splitFamily == familyIPv6 && !address.Is6())) {
			t.Fatalf("split family %v and port %d differ from parsed endpoint %v", splitFamily, splitPort, endpoint.addrPort)
		}
		if address.Zone() != "" {
			return // The unambiguous round trip specifies unscoped endpoints.
		}
		want := endpoint.addrPort.String()
		checkAddressAppend(t, want, func(dst []byte) ([]byte, error) { return endpoint.appendText(dst, true, true) })
		roundTrip, err := parseNetworkEndpoint(t.Context(), want, familyAny, allowIPv6, nil)
		if err != nil || roundTrip != endpoint {
			t.Fatalf("canonical round trip = (%+v, %v), want %+v", roundTrip, err, endpoint)
		}
	})
}

func BenchmarkAddressValues(b *testing.B) {
	for _, tc := range []struct{ name, canonical, endpointText string }{
		{"IPv4", "192.0.2.7:50300", "192.0.2.7:50300"},
		{"IPv6", "[2001:db8::7]:50300", "[2001:db8::7]:50300"},
		{"IPv6-scoped", "[fe80::1%1]:50300", "[fe80::1%1]:50300"},
		{"IPv6-wildcard", "[::]:50300", ":::50300"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Run("netip", func(b *testing.B) {
				dst := make([]byte, 0, len(tc.canonical))
				b.SetBytes(int64(len(tc.canonical)))
				b.ReportAllocs()
				var got []byte
				for b.Loop() {
					addrPort, err := netip.ParseAddrPort(tc.canonical)
					if err != nil {
						b.Fatal(err)
					}
					got = addrPort.AppendTo(dst)
				}
				if string(got) != tc.canonical {
					b.Fatalf("rendered address = %q, want %q", got, tc.canonical)
				}
			})
			b.Run("endpoint", func(b *testing.B) {
				ctx := b.Context()
				dst := make([]byte, 0, len(tc.canonical))
				b.SetBytes(int64(len(tc.endpointText)))
				b.ReportAllocs()
				var got []byte
				for b.Loop() {
					endpoint, err := parseNetworkEndpoint(ctx, tc.endpointText, familyAny, true, nil)
					if err != nil {
						b.Fatal(err)
					}
					got, err = endpoint.appendText(dst, true, true)
					if err != nil {
						b.Fatal(err)
					}
				}
				if string(got) != tc.canonical {
					b.Fatalf("rendered address = %q, want %q", got, tc.canonical)
				}
			})
		})
	}
}

func testNetworkEndpoint(host string, port uint16) networkEndpoint {
	return networkEndpoint{addrPort: netip.AddrPortFrom(netip.MustParseAddr(host), port)}
}

func forbidAddressLookup(t *testing.T) func(context.Context, string, addressFamily) (netip.Addr, error) {
	t.Helper()
	return func(_ context.Context, host string, family addressFamily) (netip.Addr, error) {
		t.Helper()
		t.Fatalf("unexpected lookup of %q for family %v", host, family)
		return netip.Addr{}, nil
	}
}

func checkAddressAppend(t *testing.T, want string, appendText func([]byte) ([]byte, error)) {
	t.Helper()
	const prefix = "tag:"
	const guard = 1
	for _, spare := range []int{0, 5} {
		start := guard + len(prefix)
		end := start + len(want) + spare
		backing := bytes.Repeat([]byte{0xA5}, end+guard)
		copy(backing[guard:start], prefix)
		result, err := appendText(backing[guard:start:end])
		if err != nil || string(result) != prefix+want || &result[0] != &backing[guard] {
			t.Fatalf("append with %d spare bytes = (%q, %v), want %q in caller storage", spare, result, err, prefix+want)
		}
		expected := bytes.Repeat([]byte{0xA5}, len(backing))
		copy(expected[guard:start], prefix)
		copy(expected[start:end], want)
		if !bytes.Equal(backing, expected) {
			t.Fatalf("append with %d spare bytes changed guard or unused storage: %x, want %x", spare, backing, expected)
		}
	}
}
