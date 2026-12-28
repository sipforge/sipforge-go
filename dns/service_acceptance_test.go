package dns_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
)

const serviceTestPrefix = "_sample._udp."

type serviceSRVFixture struct {
	target                 string
	priority, weight, port uint16
}

func serviceWireName(name string) []byte {
	if name == "" || name == "." {
		return dnsWireName()
	}
	return dnsWireName(strings.Split(strings.TrimSuffix(name, "."), ".")...)
}

func serviceSRVWire(id, flags uint16, question string, advertised []serviceSRVFixture, additional []resolverAnswer, referral bool) []byte {
	var authorityCount uint16
	if referral {
		authorityCount = 1
	}
	wire := dnsWireQuestion(dnsWireHeader(id, flags, 1, uint16(len(advertised)), authorityCount, uint16(len(additional))),
		serviceWireName(question), uint16(dns.TypeSRV), uint16(dns.ClassIN))
	for _, record := range advertised {
		var data []byte
		for _, field := range []uint16{record.priority, record.weight, record.port} {
			data = binary.BigEndian.AppendUint16(data, field)
		}
		data = append(data, serviceWireName(record.target)...)
		wire = dnsWireRecord(wire, dnsWirePointer(12), uint16(dns.TypeSRV), uint16(dns.ClassIN), 60, data)
	}
	if referral {
		wire = dnsWireRecord(wire, serviceWireName("referral.test"), uint16(dns.TypeNS), uint16(dns.ClassIN), 60,
			serviceWireName("nameserver.referral.test"))
	}
	for _, record := range additional {
		wire = dnsWireRecord(wire, serviceWireName(record.owner), uint16(record.typ), uint16(dns.ClassIN), record.ttl, record.addr.AsSlice())
	}
	return wire
}

func serviceWriteSRV(t *testing.T, peer resolverPeer, q resolverDatagram, flags uint16, advertised []serviceSRVFixture, additional []resolverAnswer) {
	t.Helper()
	response := serviceSRVWire(q.query.ID, flags, q.query.Questions[0].Name, advertised, additional, false)
	peer.write(t, q.source, response)
}

func servicePending(t *testing.T, r *dns.Resolver, domain string, defaultPort uint16, options dns.ServiceOptions) (*dns.ServiceQuery, chan dns.ServiceResult) {
	t.Helper()
	results := make(chan dns.ServiceResult, 4)
	q, err := r.ResolveService(t.Context(), serviceTestPrefix, domain, defaultPort, options, func(got dns.ServiceResult) { results <- got })
	if q == nil || err != nil {
		t.Fatalf("submit pending service for %q: handle=%t error=%v", domain, q != nil, err)
	}
	return q, results
}

func serviceInline(t *testing.T, r *dns.Resolver, domain string, defaultPort uint16, options dns.ServiceOptions) dns.ServiceResult {
	t.Helper()
	results := make(chan dns.ServiceResult, 4)
	q, err := r.ResolveService(t.Context(), serviceTestPrefix, domain, defaultPort, options, func(got dns.ServiceResult) { results <- got })
	if q != nil || err != nil {
		t.Fatalf("fully cached service for %q: handle=%t error=%v", domain, q != nil, err)
	}
	select {
	case got := <-results:
		resolverNoResult(t, results)
		return got
	default:
		t.Fatal("fully cached service did not complete before ResolveService returned")
		return dns.ServiceResult{}
	}
}

func serviceAddresses(values ...string) []netip.Addr {
	addrs := make([]netip.Addr, len(values))
	for i, value := range values {
		addrs[i] = netip.MustParseAddr(value)
	}
	return addrs
}

func serviceRequireEndpoints(t *testing.T, got dns.ServiceResult, want ...dns.ServiceEndpoint) {
	t.Helper()
	if got.Err != nil || len(got.Endpoints) != len(want) {
		t.Fatalf("service result = %+v, want %+v", got, want)
	}
	for i, wantEndpoint := range want {
		endpoint := got.Endpoints[i]
		if endpoint.Target != wantEndpoint.Target || endpoint.Port != wantEndpoint.Port || endpoint.Priority != wantEndpoint.Priority ||
			endpoint.Weight != wantEndpoint.Weight || !serviceSameAddresses(endpoint.Addresses, wantEndpoint.Addresses) {
			t.Fatalf("ordered endpoint %d = %+v, want %+v", i, endpoint, wantEndpoint)
		}
	}
}

func serviceSameAddresses(first, second []netip.Addr) bool {
	a, b := slices.Clone(first), slices.Clone(second)
	slices.SortFunc(a, netip.Addr.Compare)
	slices.SortFunc(b, netip.Addr.Compare)
	return slices.Equal(a, b)
}

type serviceQuestion struct {
	name string
	typ  dns.Type
}

func serviceChildren(t *testing.T, peer resolverPeer, expected ...serviceQuestion) map[serviceQuestion]resolverDatagram {
	t.Helper()
	if err := peer.conn.SetReadDeadline(time.Now().Add(resolverTestTimeout)); err != nil {
		t.Fatal(err)
	}
	want := make(map[serviceQuestion]bool, len(expected))
	for _, question := range expected {
		question.name = strings.ToLower(question.name)
		want[question] = true
	}
	got := make(map[serviceQuestion]resolverDatagram, len(expected))
	for range len(expected) {
		var wire [4096]byte
		n, from, err := peer.conn.ReadFromUDPAddrPort(wire[:])
		if err != nil {
			t.Fatalf("pending address children %v: %v", want, err)
		}
		p := dnsPacket(t, wire[:n])
		if p.Flags != 0x0100 || p.Counts() != (dns.SectionCounts{Questions: 1}) || p.Questions[0].Class != dns.ClassIN {
			t.Fatalf("unexpected child query envelope: %+v", p)
		}
		question := serviceQuestion{name: strings.ToLower(p.Questions[0].Name), typ: p.Questions[0].Type}
		if !want[question] {
			t.Fatalf("unexpected or repeated child question %+v; still waiting for %v", question, want)
		}
		got[question] = resolverDatagram{source: from, wire: bytes.Clone(wire[:n]), query: p}
		delete(want, question)
	}
	return got
}

func TestDNSServiceColdSRVUsesMatchingAdditionalAndStablePriorityOrder(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	const domain = "srv.test"
	const defaultPort = 9999
	handle, results := servicePending(t, r, domain, defaultPort, dns.ServiceOptions{})
	wire := peer.receive(t, "_sample._udp.srv.test", dns.TypeSRV)
	resolverNoResult(t, results)
	serviceWriteSRV(t, peer, wire, 0x8180, []serviceSRVFixture{
		{target: "Last.srv.test", priority: 40, weight: 12, port: 5080},
		{target: "First.srv.test", priority: 10, weight: 40000, port: 5061},
		{target: "Second.srv.test", priority: 10, weight: 2, port: 0},
	}, []resolverAnswer{
		resolverManualAddress("FIRST.srv.test", "192.0.2.10", 60),
		resolverManualAddress("fIRSt.SRV.test", "192.0.2.11", 60),
		resolverManualAddress("Other.srv.test", "192.0.2.90", 60),
		resolverManualAddress("LAST.srv.test", "192.0.2.40", 60),
		{owner: "second.srv.test", typ: dns.TypeAAAA, ttl: 60, addr: netip.MustParseAddr("2001:db8::90")},
	})
	child := peer.receive(t, "Second.srv.test", dns.TypeA)
	resolverNoResult(t, results)
	peer.quiet(t, 20*time.Millisecond)
	peer.answer(t, child, 0x8180, 60, "192.0.2.20")
	want := []dns.ServiceEndpoint{
		{Target: "First.srv.test", Priority: 10, Weight: 40000, Port: 5061, Addresses: serviceAddresses("192.0.2.10", "192.0.2.11")},
		{Target: "Second.srv.test", Priority: 10, Weight: 2, Port: 0, Addresses: serviceAddresses("192.0.2.20")},
		{Target: "Last.srv.test", Priority: 40, Weight: 12, Port: 5080, Addresses: serviceAddresses("192.0.2.40")},
	}
	got := resolverAwait(t, results)
	serviceRequireEndpoints(t, got, want...)
	if handle.Cancel(true) {
		t.Fatal("completed service handle accepted cancellation")
	}
	got.Endpoints[0].Addresses[0] = netip.MustParseAddr("203.0.113.1")
	got.Endpoints[1].Target = "changed.test"
	serviceRequireEndpoints(t, serviceInline(t, r, domain, defaultPort, dns.ServiceOptions{}), want...)
	resolverNoResult(t, results)
	peer.quiet(t, 20*time.Millisecond)
}

func TestDNSServicePartiallyCachedSRVWaitsForColdChildThenCompletesInline(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	const domain, target = "cached-service.test", "target.cached-service.test"
	packet := dnsPacket(t, serviceSRVWire(42, 0x8180, serviceTestPrefix+domain,
		[]serviceSRVFixture{{target: target, priority: 7, weight: 2, port: 5199}}, nil, false))
	if err := r.Insert(packet, true); err != nil {
		t.Fatal(err)
	}
	_, results := servicePending(t, r, domain, 5070, dns.ServiceOptions{})
	child := peer.receive(t, target, dns.TypeA)
	resolverNoResult(t, results)
	peer.answer(t, child, 0x8180, 60, "192.0.2.52")
	want := dns.ServiceEndpoint{Target: target, Priority: 7, Weight: 2, Port: 5199, Addresses: serviceAddresses("192.0.2.52")}
	serviceRequireEndpoints(t, resolverAwait(t, results), want)
	serviceRequireEndpoints(t, serviceInline(t, r, strings.ToUpper(domain), 5070, dns.ServiceOptions{}), want)
	peer.quiet(t, 20*time.Millisecond)
	resolverNoResult(t, results)
}

func TestDNSServiceAddressFamiliesUseAdditionalIndependently(t *testing.T) {
	const domain, target = "family.test", "target.family.test"
	lowerTarget := strings.ToLower(target)
	for _, test := range []struct {
		name       string
		options    dns.ServiceOptions
		additional []resolverAnswer
		lookups    []serviceQuestion
		families   []string
	}{
		{
			name:     "default only A",
			lookups:  []serviceQuestion{{lowerTarget, dns.TypeA}},
			families: []string{"192.0.2.71"},
		},
		{
			name:       "IPv6 excludes matching A Additional",
			options:    dns.ServiceOptions{Family: dns.ServiceIPv6},
			additional: []resolverAnswer{resolverManualAddress("TARGET.family.test", "192.0.2.88", 60)},
			lookups:    []serviceQuestion{{lowerTarget, dns.TypeAAAA}},
			families:   []string{"2001:db8::71"},
		},
		{
			name:     "dual stack waits for both requested answers",
			options:  dns.ServiceOptions{Family: dns.ServiceDualStack},
			lookups:  []serviceQuestion{{lowerTarget, dns.TypeA}, {lowerTarget, dns.TypeAAAA}},
			families: []string{"192.0.2.71", "2001:db8::71"},
		},
		{
			name:       "dual stack uses Additional AAAA but still queries A",
			options:    dns.ServiceOptions{Family: dns.ServiceDualStack},
			additional: []resolverAnswer{{owner: "TARGET.family.test", typ: dns.TypeAAAA, ttl: 60, addr: netip.MustParseAddr("2001:db8::81")}},
			lookups:    []serviceQuestion{{lowerTarget, dns.TypeA}},
			families:   []string{"192.0.2.71", "2001:db8::81"},
		},
		{
			name:    "IPv6 uses matching Additional AAAA only",
			options: dns.ServiceOptions{Family: dns.ServiceIPv6},
			additional: []resolverAnswer{
				resolverManualAddress("target.family.test", "192.0.2.88", 60),
				{owner: "TARGET.family.test", typ: dns.TypeAAAA, ttl: 60, addr: netip.MustParseAddr("2001:db8::81")},
			},
			families: []string{"2001:db8::81"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			_, events := servicePending(t, r, domain, 5555, test.options)
			q := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			serviceWriteSRV(t, peer, q, 0x8180, []serviceSRVFixture{{target: target, port: 5060}}, test.additional)
			if len(test.lookups) != 0 {
				children := serviceChildren(t, peer, test.lookups...)
				resolverNoResult(t, events)
				if child, ok := children[serviceQuestion{lowerTarget, dns.TypeAAAA}]; ok {
					peer.answer(t, child, 0x8180, 60, "2001:db8::71")
				}
				if child, ok := children[serviceQuestion{lowerTarget, dns.TypeA}]; ok {
					resolverNoResult(t, events)
					peer.answer(t, child, 0x8180, 60, "192.0.2.71")
				}
			}
			serviceRequireEndpoints(t, resolverAwait(t, events),
				dns.ServiceEndpoint{Target: target, Port: 5060, Addresses: serviceAddresses(test.families...)})
			peer.quiet(t, 20*time.Millisecond)
			resolverNoResult(t, events)
		})
	}
}

func TestDNSServiceCachedSRVDoesNotReuseZeroTTLAdditionalAddress(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	const domain, target = "additional-ttl.test", "target.additional-ttl.test"
	_, first := servicePending(t, r, domain, 9999, dns.ServiceOptions{})
	q := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
	serviceWriteSRV(t, peer, q, 0x8180, []serviceSRVFixture{{target: target, port: 5077}},
		[]resolverAnswer{resolverManualAddress(target, "192.0.2.31", 0)})
	serviceRequireEndpoints(t, resolverAwait(t, first),
		dns.ServiceEndpoint{Target: target, Port: 5077, Addresses: serviceAddresses("192.0.2.31")})
	peer.quiet(t, 20*time.Millisecond)
	_, second := servicePending(t, r, domain, 9999, dns.ServiceOptions{})
	a := peer.receive(t, target, dns.TypeA)
	resolverNoResult(t, second)
	peer.answer(t, a, 0x8180, 60, "192.0.2.32")
	serviceRequireEndpoints(t, resolverAwait(t, second),
		dns.ServiceEndpoint{Target: target, Port: 5077, Addresses: serviceAddresses("192.0.2.32")})
	peer.quiet(t, 20*time.Millisecond)
	resolverNoResult(t, first)
	resolverNoResult(t, second)
}

func TestDNSServiceFallbackUsesOriginalDomainAndRequestedFamilies(t *testing.T) {
	const domain = "fallback.test"
	const defaultPort = 5098
	for _, test := range []struct {
		name      string
		flags     uint16
		options   dns.ServiceOptions
		referral  bool
		lookups   []serviceQuestion
		emptyIPv4 bool
		want      []string
		wantErr   error
	}{
		{name: "default NXDOMAIN is returned", flags: 0x8183, wantErr: dns.RCodeNameError},
		{
			name: "default nonreferral NODATA uses A", flags: 0x8180,
			lookups: []serviceQuestion{{domain, dns.TypeA}}, want: []string{"192.0.2.42"},
		},
		{
			name: "explicit no fallback after NXDOMAIN", flags: 0x8183,
			options: dns.ServiceOptions{Fallback: dns.ServiceFallbackNone}, wantErr: dns.RCodeNameError,
		},
		{
			name: "explicit no fallback after NODATA", flags: 0x8180,
			options: dns.ServiceOptions{Fallback: dns.ServiceFallbackNone}, wantErr: dns.ErrNoService,
		},
		{
			name: "target IPv6 does not implicitly opt into default A fallback", flags: 0x8180,
			options: dns.ServiceOptions{Family: dns.ServiceIPv6}, wantErr: dns.ErrNoService,
		},
		{name: "authority referral does not use default fallback", flags: 0x8180, referral: true},
		{
			name: "IPv4 fallback after NXDOMAIN is independent of IPv6 target policy", flags: 0x8183,
			options: dns.ServiceOptions{Family: dns.ServiceIPv6, Fallback: dns.ServiceFallbackIPv4},
			lookups: []serviceQuestion{{domain, dns.TypeA}}, want: []string{"192.0.2.42"},
		},
		{
			name: "IPv6 fallback after NXDOMAIN", flags: 0x8183,
			options: dns.ServiceOptions{Fallback: dns.ServiceFallbackIPv6},
			lookups: []serviceQuestion{{domain, dns.TypeAAAA}}, want: []string{"2001:db8::42"},
		},
		{
			name: "IPv6 fallback after NODATA", flags: 0x8180,
			options: dns.ServiceOptions{Fallback: dns.ServiceFallbackIPv6},
			lookups: []serviceQuestion{{domain, dns.TypeAAAA}}, want: []string{"2001:db8::42"},
		},
		{
			name: "dual fallback with available IPv6 only", flags: 0x8183,
			options: dns.ServiceOptions{Fallback: dns.ServiceFallbackDualStack},
			lookups: []serviceQuestion{{domain, dns.TypeA}, {domain, dns.TypeAAAA}}, emptyIPv4: true,
			want: []string{"2001:db8::42"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			_, results := servicePending(t, r, domain, defaultPort, test.options)
			q := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			peer.write(t, q.source, serviceSRVWire(q.query.ID, test.flags, q.query.Questions[0].Name, nil, nil, test.referral))
			if len(test.lookups) != 0 {
				children := serviceChildren(t, peer, test.lookups...)
				resolverNoResult(t, results)
				if child, ok := children[serviceQuestion{domain, dns.TypeA}]; ok {
					addr := "192.0.2.42"
					if test.emptyIPv4 {
						addr = ""
					}
					peer.answer(t, child, 0x8180, 60, addr)
				}
				if child, ok := children[serviceQuestion{domain, dns.TypeAAAA}]; ok {
					resolverNoResult(t, results)
					peer.answer(t, child, 0x8180, 60, "2001:db8::42")
				}
			}
			got := resolverAwait(t, results)
			switch {
			case test.referral:
				if got.Err == nil || got.Endpoints != nil {
					t.Fatalf("referral was treated as successful service data: %+v", got)
				}
			case test.wantErr != nil:
				if !errors.Is(got.Err, test.wantErr) || got.Endpoints != nil {
					t.Fatalf("initial missing service result = %+v, want %v with no endpoint slice", got, test.wantErr)
				}
			default:
				serviceRequireEndpoints(t, got, dns.ServiceEndpoint{Target: domain, Port: defaultPort, Addresses: serviceAddresses(test.want...)})
			}
			peer.quiet(t, 20*time.Millisecond)
			resolverNoResult(t, results)
		})
	}
}

func TestDNSServiceSoleRootTargetDoesNotFallbackEvenWhenEnabled(t *testing.T) {
	const domain = "no-service.test"
	for _, mode := range []dns.ServiceFallback{dns.ServiceFallbackDefault, dns.ServiceFallbackDualStack} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			_, results := servicePending(t, r, domain, 5050, dns.ServiceOptions{Fallback: mode})
			q := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			serviceWriteSRV(t, peer, q, 0x8180, []serviceSRVFixture{{target: "."}}, nil)
			if got := resolverAwait(t, results); !errors.Is(got.Err, dns.ErrServiceUnavailable) || got.Endpoints != nil {
				t.Fatalf("sole root service outcome = %+v", got)
			}
			peer.quiet(t, 25*time.Millisecond)
			resolverNoResult(t, results)
		})
	}
}

func TestDNSServiceAdvertisedAddressFailureDoesNotFallback(t *testing.T) {
	const domain, badTarget, goodTarget = "targets.test", "missing.targets.test", "found.targets.test"
	for _, another := range []bool{false, true} {
		t.Run(fmt.Sprintf("another-target-succeeds-%t", another), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			_, results := servicePending(t, r, domain, 5190, dns.ServiceOptions{Fallback: dns.ServiceFallbackIPv4})
			q := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			records := []serviceSRVFixture{{target: badTarget, priority: 1, weight: 5, port: 5070}}
			expected := []serviceQuestion{{badTarget, dns.TypeA}}
			if another {
				records = append(records, serviceSRVFixture{target: goodTarget, priority: 8, weight: 6, port: 5071})
				expected = append(expected, serviceQuestion{goodTarget, dns.TypeA})
			}
			serviceWriteSRV(t, peer, q, 0x8180, records, nil)
			children := serviceChildren(t, peer, expected...)
			peer.answer(t, children[serviceQuestion{badTarget, dns.TypeA}], 0x8183, 0, "")
			if another {
				resolverNoResult(t, results)
				peer.answer(t, children[serviceQuestion{goodTarget, dns.TypeA}], 0x8180, 60, "192.0.2.51")
			}
			got := resolverAwait(t, results)
			if another {
				serviceRequireEndpoints(t, got, dns.ServiceEndpoint{
					Target: goodTarget, Priority: 8, Weight: 6, Port: 5071, Addresses: serviceAddresses("192.0.2.51"),
				})
			} else if !errors.Is(got.Err, dns.RCodeNameError) || got.Endpoints == nil || len(got.Endpoints) != 0 {
				t.Fatalf("all advertised targets failed: %+v, want NXDOMAIN with a present empty result", got)
			}
			peer.quiet(t, 20*time.Millisecond)
			resolverNoResult(t, results)
		})
	}
}

func TestDNSServiceTargetsRejectAliasesButFallbackCanFollowCNAME(t *testing.T) {
	const domain, target, alias = "alias-service.test", "target.alias-service.test", "canonical.alias-service.test"
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback-%t", fallback), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			_, results := servicePending(t, r, domain, 5075, dns.ServiceOptions{Fallback: dns.ServiceFallbackIPv4})
			initial := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			qname := target
			if fallback {
				serviceWriteSRV(t, peer, initial, 0x8183, nil, nil)
				qname = domain
			} else {
				serviceWriteSRV(t, peer, initial, 0x8180, []serviceSRVFixture{{target: target, port: 5060}}, nil)
			}
			q := peer.receive(t, qname, dns.TypeA)
			reply := dnsWireQuestion(dnsWireHeader(q.query.ID, 0x8180, 1, 2, 0, 0),
				serviceWireName(q.query.Questions[0].Name), uint16(dns.TypeA), uint16(dns.ClassIN))
			reply = dnsAliasedRecord(reply, q.query.Questions[0].Name, alias)
			reply = dnsAddressFixture(reply, alias, netip.MustParseAddr("192.0.2.55"))
			peer.write(t, q.source, reply)
			got := resolverAwait(t, results)
			if fallback {
				serviceRequireEndpoints(t, got, dns.ServiceEndpoint{Target: domain, Port: 5075, Addresses: serviceAddresses("192.0.2.55")})
			} else if got.Err == nil || got.Endpoints == nil || len(got.Endpoints) != 0 {
				t.Fatalf("aliased advertised target produced endpoints: %+v", got)
			}
			resolverNoResult(t, results)
			peer.quiet(t, 25*time.Millisecond)
		})
	}
}

func TestDNSServiceCancelsOnlyItsAggregateDuringSharedTargetLookup(t *testing.T) {
	const domain, target = "cancel-service.test", "target.cancel-service.test"
	for _, notify := range []bool{false, true} {
		t.Run(fmt.Sprintf("notify-%t", notify), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			service, results := servicePending(t, r, domain, 5030, dns.ServiceOptions{})
			initial := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			serviceWriteSRV(t, peer, initial, 0x8180, []serviceSRVFixture{{target: target, port: 5060}}, nil)
			child := peer.receive(t, target, dns.TypeA)
			other, otherResults := resolverPending(t, r, strings.ToUpper(target), dns.TypeA)
			peer.quiet(t, 20*time.Millisecond)
			if !service.Cancel(notify) {
				t.Fatal("cancellation did not claim service with a pending target")
			}
			if notify {
				select {
				case got := <-results:
					if !errors.Is(got.Err, context.Canceled) || got.Endpoints != nil {
						t.Fatalf("service cancellation notification = %+v", got)
					}
				default:
					t.Fatal("Cancel(true) returned before notification")
				}
			}
			if service.Cancel(true) {
				t.Fatal("terminal service was canceled a second time")
			}
			peer.answer(t, child, 0x8180, 60, "192.0.2.61")
			resolverRequireAddress(t, resolverAwait(t, otherResults), "192.0.2.61")
			if other.Cancel(true) {
				t.Fatal("completed independent address query remained pending")
			}
			// The independently held target shares the resolver's DNS child,
			// so its observed result is a barrier for the late wire reply.
			serviceRequireEndpoints(t, serviceInline(t, r, domain, 5030, dns.ServiceOptions{}),
				dns.ServiceEndpoint{Target: target, Port: 5060, Addresses: serviceAddresses("192.0.2.61")})
			resolverNoResult(t, results)
			resolverNoResult(t, otherResults)
			peer.quiet(t, 20*time.Millisecond)
		})
	}
}

func TestDNSServiceResolverCloseSettlesAnAdmittedAggregate(t *testing.T) {
	for _, notify := range []bool{false, true} {
		t.Run(fmt.Sprintf("notify-%t", notify), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			type observed struct {
				result dns.ServiceResult
				nested *dns.ServiceQuery
				err    error
			}
			results := make(chan observed, 4)
			nestedResults := make(chan dns.ServiceResult, 4)
			const domain, target = "close-service.test", "target.close-service.test"
			q, err := r.ResolveService(t.Context(), serviceTestPrefix, domain, 5090, dns.ServiceOptions{}, func(result dns.ServiceResult) {
				nested, err := r.ResolveService(context.Background(), serviceTestPrefix, "nested-service.test", 5090, dns.ServiceOptions{},
					func(got dns.ServiceResult) { nestedResults <- got })
				results <- observed{result: result, nested: nested, err: err}
			})
			if q == nil || err != nil {
				t.Fatalf("pending service before close = handle %t, %v", q != nil, err)
			}
			initial := peer.receive(t, serviceTestPrefix+domain, dns.TypeSRV)
			serviceWriteSRV(t, peer, initial, 0x8180, []serviceSRVFixture{{target: target, port: 5060}}, nil)
			child := peer.receive(t, target, dns.TypeA)
			closeResolver := r.Close
			if notify {
				closeResolver = r.CloseWithNotification
			}
			if err := closeResolver(); err != nil {
				t.Fatal(err)
			}
			if notify {
				select {
				case got := <-results:
					if !errors.Is(got.result.Err, context.Canceled) || got.result.Endpoints != nil ||
						got.nested != nil || !errors.Is(got.err, dns.ErrResolverClosed) {
						t.Fatalf("notifying close result = %+v", got)
					}
				default:
					t.Fatal("notifying Close returned before the aggregate callback")
				}
			}
			late, err := r.ResolveService(t.Context(), serviceTestPrefix, domain, 5090, dns.ServiceOptions{},
				func(got dns.ServiceResult) { nestedResults <- got })
			if q.Cancel(true) || late != nil || !errors.Is(err, dns.ErrResolverClosed) {
				t.Fatal("closed resolver did not retire aggregate admission")
			}
			peer.answer(t, child, 0x8180, 60, "192.0.2.63")
			peer.quiet(t, 25*time.Millisecond)
			resolverNoResult(t, results)
			resolverNoResult(t, nestedResults)
		})
	}
}

func TestDNSServiceRejectsInitialNoServerWithoutInvokingCallback(t *testing.T) {
	r := newResolverTest(t, resolverSettings())
	events := make(chan dns.ServiceResult, 4)
	q, err := r.ResolveService(t.Context(), serviceTestPrefix, "unconfigured-service.test", 5090, dns.ServiceOptions{},
		func(result dns.ServiceResult) { events <- result })
	if q != nil || !errors.Is(err, dns.ErrNoServers) {
		t.Fatalf("initial service without a resolution path: handle=%t error=%v", q != nil, err)
	}
	resolverNoResult(t, events)
}
