package endpoint

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
)

type locationDNSPeer struct {
	conn *net.UDPConn
	addr netip.AddrPort
}

func newLocationDNSPeer(t *testing.T) locationDNSPeer {
	t.Helper()
	local := netip.MustParseAddrPort("127.0.0.1:0")
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(local))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return locationDNSPeer{conn: conn, addr: conn.LocalAddr().(*net.UDPAddr).AddrPort()}
}

func newLocationDNSResolver(t *testing.T, peer locationDNSPeer, retry time.Duration, transmissions int) *dns.Resolver {
	t.Helper()
	settings := dns.DefaultSettings()
	settings.Servers = []netip.AddrPort{peer.addr}
	settings.RetryDelay = retry
	settings.Transmissions = transmissions
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := resolver.Close(); err != nil {
			t.Error(err)
		}
	})
	return resolver
}

func newConfiguredLocationTest(t *testing.T) (*Endpoint, locationDNSPeer) {
	t.Helper()
	peer := newLocationDNSPeer(t)
	resolver := newLocationDNSResolver(t, peer, 500*time.Millisecond, 2)
	e := newEndpointTest(t, Config{DNSResolver: resolver})
	t.Cleanup(func() { _ = e.Close() })
	return e, peer
}

type locationDNSQuestion struct {
	name string
	typ  dns.Type
}

type locationDNSQuery struct {
	wire     []byte
	id       uint16
	question dns.Question
	source   netip.AddrPort
}

func (p locationDNSPeer) receive(t *testing.T, expected ...locationDNSQuestion) map[locationDNSQuestion]locationDNSQuery {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	want := make(map[locationDNSQuestion]bool, len(expected))
	for _, q := range expected {
		q.name = strings.ToLower(q.name)
		want[q] = true
	}
	got := make(map[locationDNSQuestion]locationDNSQuery, len(expected))
	for range len(expected) {
		var wire [4096]byte
		n, from, err := p.conn.ReadFromUDPAddrPort(wire[:])
		if err != nil {
			t.Fatalf("read outstanding SIP location queries %v: %v", want, err)
		}
		packet, err := dns.ParsePacket(wire[:n])
		if err != nil || packet == nil || packet.Flags != 0x0100 || packet.Counts() != (dns.SectionCounts{Questions: 1}) || packet.Questions[0].Class != dns.ClassIN {
			t.Fatalf("SIP location sent an invalid standard IN query: %+v, %v", packet, err)
		}
		question := packet.Questions[0]
		key := locationDNSQuestion{name: strings.ToLower(question.Name), typ: question.Type}
		if !want[key] {
			t.Fatalf("unexpected or repeated configured DNS question %+v, still waiting for %v", question, want)
		}
		got[key] = locationDNSQuery{id: packet.ID, question: question, source: from, wire: bytes.Clone(wire[:n])}
		delete(want, key)
	}
	return got
}

func (p locationDNSPeer) one(t *testing.T, name string, typ dns.Type) locationDNSQuery {
	t.Helper()
	q := locationDNSQuestion{name: strings.ToLower(name), typ: typ}
	return p.receive(t, q)[q]
}

func (p locationDNSPeer) quiet(t *testing.T) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var wire [4096]byte
	n, source, err := p.conn.ReadFromUDPAddrPort(wire[:])
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unwanted configured DNS datagram from %v: %x, %v", source, wire[:n], err)
	}
}

func locationDNSName(wire []byte, name string) []byte {
	if name == "" || name == "." {
		return append(wire, 0)
	}
	for label := range strings.SplitSeq(strings.TrimSuffix(name, "."), ".") {
		wire = append(wire, byte(len(label)))
		wire = append(wire, label...)
	}
	return append(wire, 0)
}

func locationDNSReplyHeader(q locationDNSQuery, flags, answers, authorities uint16) []byte {
	var wire []byte
	for _, value := range []uint16{q.id, flags, 1, answers, authorities, 0} {
		wire = binary.BigEndian.AppendUint16(wire, value)
	}
	wire = locationDNSName(wire, q.question.Name)
	wire = binary.BigEndian.AppendUint16(wire, uint16(q.question.Type))
	return binary.BigEndian.AppendUint16(wire, uint16(q.question.Class))
}

func locationDNSRecord(wire, owner []byte, typ dns.Type, payload []byte) []byte {
	wire = append(wire, owner...)
	wire = binary.BigEndian.AppendUint16(wire, uint16(typ))
	wire = binary.BigEndian.AppendUint16(wire, 1)
	wire = binary.BigEndian.AppendUint32(wire, 60)
	wire = binary.BigEndian.AppendUint16(wire, uint16(len(payload)))
	return append(wire, payload...)
}

func (p locationDNSPeer) reply(t *testing.T, q locationDNSQuery, wire []byte) {
	t.Helper()
	if err := p.conn.SetWriteDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	n, err := p.conn.WriteToUDPAddrPort(wire, q.source)
	if err != nil || n != len(wire) {
		t.Fatalf("write configured DNS response: %d of %d octets, %v", n, len(wire), err)
	}
}

func (p locationDNSPeer) answer(t *testing.T, q locationDNSQuery, flags uint16, addresses ...string) {
	t.Helper()
	wire := locationDNSReplyHeader(q, flags, uint16(len(addresses)), 0)
	for _, address := range addresses {
		wire = locationDNSRecord(wire, []byte{0xc0, 0x0c}, q.question.Type, netip.MustParseAddr(address).AsSlice())
	}
	p.reply(t, q, wire)
}

type locationDNSSRV struct {
	target                 string
	priority, weight, port uint16
}

func (p locationDNSPeer) srv(t *testing.T, q locationDNSQuery, entries ...locationDNSSRV) {
	t.Helper()
	p.reply(t, q, locationDNSServiceReply(q, entries))
}

func locationDNSServiceReply(q locationDNSQuery, entries []locationDNSSRV) []byte {
	wire := locationDNSReplyHeader(q, 0x8180, uint16(len(entries)), 0)
	for _, record := range entries {
		var rdata []byte
		for _, field := range []uint16{record.priority, record.weight, record.port} {
			rdata = binary.BigEndian.AppendUint16(rdata, field)
		}
		rdata = locationDNSName(rdata, record.target)
		wire = locationDNSRecord(wire, []byte{0xc0, 0x0c}, dns.TypeSRV, rdata)
	}
	return wire
}

type configuredLocationToken struct{ label string }

type configuredLocationResult struct {
	token *configuredLocationToken
	locationTestOutcome
}

func configuredLocationSubmit(t *testing.T, ctx context.Context, e *Endpoint, target RouteTarget, token *configuredLocationToken) <-chan configuredLocationResult {
	t.Helper()
	results := make(chan configuredLocationResult, 4)
	if err := e.Locate(ctx, target, func(candidates []LocationCandidate, err error) {
		results <- configuredLocationResult{token: token, locationTestOutcome: locationTestOutcome{candidates, err}}
	}); err != nil {
		t.Fatalf("admit configured DNS location for %+v: %v", target, err)
	}
	return results
}

func configuredLocationInline(t *testing.T, e *Endpoint, target RouteTarget, token *configuredLocationToken) configuredLocationResult {
	t.Helper()
	results := configuredLocationSubmit(t, t.Context(), e, target, token)
	select {
	case got := <-results:
		endpointQuiet(t, results)
		if got.token != token {
			t.Fatal("configured DNS inline completion lost its caller token")
		}
		return got
	default:
		t.Fatal("configured DNS cache hit returned before the callback")
		return configuredLocationResult{}
	}
}

func configuredLocationRequire(t *testing.T, got configuredLocationResult, token *configuredLocationToken, want ...LocationCandidate) {
	t.Helper()
	if got.token != token || got.err != nil || !slices.Equal(got.candidates, want) {
		t.Fatalf("location outcome token=%v candidates=%+v error=%v, want token=%v candidates=%+v",
			got.token, got.candidates, got.err, token, want)
	}
}

func TestConfiguredSIPLocationExplicitPortUsesAddressFamiliesAndCompletesFromCache(t *testing.T) {
	e, peer := newConfiguredLocationTest(t)
	const name = "next.example.test"
	target := RouteTarget{Host: name, Port: 5060, Transport: TransportTCP.Info()}
	first := &configuredLocationToken{label: "cold address"}
	results := configuredLocationSubmit(t, t.Context(), e, target, first)
	a := locationDNSQuestion{name: name, typ: dns.TypeA}
	aaaa := locationDNSQuestion{name: name, typ: dns.TypeAAAA}
	children := peer.receive(t, a, aaaa)
	endpointQuiet(t, results)
	peer.answer(t, children[aaaa], 0x8180, "2001:db8::32")
	peer.answer(t, children[a], 0x8180, "192.0.2.31", "192.0.2.33")
	got := endpointAwait(t, results)
	want := []LocationCandidate{
		locationTestCandidate(name, "192.0.2.31:5060", TransportTCP),
		locationTestCandidate(name, "192.0.2.33:5060", TransportTCP),
		locationTestCandidate(name, "[2001:db8::32]:5060", TransportTCP6),
	}
	if got.token != first || got.err != nil || len(got.candidates) != len(want) {
		t.Fatalf("explicit default port location = %+v", got)
	}
	for _, candidate := range want {
		if !slices.Contains(got.candidates, candidate) {
			t.Fatalf("explicit default port lost candidate %+v: %+v", candidate, got.candidates)
		}
	}
	peer.answer(t, children[a], 0x8180, "192.0.2.99")
	second := &configuredLocationToken{label: "cached address"}
	// The receipt order of the cold DNS families is unrelated to the
	// callback's ownership. A repeated location must expose the same set.
	cached := configuredLocationInline(t, e, target, second)
	if cached.err != nil || len(cached.candidates) != len(want) {
		t.Fatalf("cached explicit-port result = %+v", cached)
	}
	for _, candidate := range want {
		if !slices.Contains(cached.candidates, candidate) {
			t.Fatalf("cached address path did not retain %+v", candidate)
		}
	}
	peer.quiet(t)
	endpointQuiet(t, results)
}

func TestConfiguredSIPLocationPreservesIPv6OnlyAndAggregatesAddressOutcomes(t *testing.T) {
	for _, test := range []struct {
		name      string
		transport TransportType
		ipv4      []string
		ipv6      []string
	}{
		{name: "IPv6 only", transport: TransportTCP6, ipv6: []string{"2001:db8::21"}},
		{name: "one usable family", transport: TransportUDP, ipv4: []string{"192.0.2.20", "192.0.2.22"}},
		{name: "all families return name error", transport: TransportTLS},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, peer := newConfiguredLocationTest(t)
			const host = "family.example.test"
			target := RouteTarget{Host: host, Port: 5071, Transport: test.transport.Info()}
			token := &configuredLocationToken{label: test.name}
			results := configuredLocationSubmit(t, t.Context(), e, target, token)
			wantQuestions := []locationDNSQuestion{{name: host, typ: dns.TypeAAAA}}
			if test.transport != TransportTCP6 {
				wantQuestions = append(wantQuestions, locationDNSQuestion{name: host, typ: dns.TypeA})
			}
			children := peer.receive(t, wantQuestions...)
			outcomes := map[dns.Type][]string{dns.TypeA: test.ipv4, dns.TypeAAAA: test.ipv6}
			var want []LocationCandidate
			for _, q := range wantQuestions {
				addresses := outcomes[q.typ]
				flags := uint16(0x8180)
				if len(addresses) == 0 {
					flags = 0x8183
				}
				peer.answer(t, children[q], flags, addresses...)
				for _, value := range addresses {
					addr := netip.MustParseAddr(value)
					want = append(want, LocationCandidate{Name: host, Address: netip.AddrPortFrom(addr, 5071), Transport: test.transport})
				}
			}
			got := endpointAwait(t, results)
			if len(want) == 0 {
				if got.token != token || got.candidates != nil || !errors.Is(got.err, dns.RCodeNameError) {
					t.Fatalf("all-family NXDOMAIN = %+v", got)
				}
			} else {
				configuredLocationRequire(t, got, token, want...)
			}
			peer.quiet(t)
			endpointQuiet(t, results)
		})
	}
}

func TestConfiguredSIPLocationUsesOnlyTheSelectedTransportSRVOwner(t *testing.T) {
	const domain, edge = "selected.example.test", "Advertised.example.test"
	for _, test := range []struct {
		name      string
		prefix    string
		requested TransportInfo
		secure    bool
		family    TransportType
		address   string
		ipv6Only  bool
	}{
		{name: "neutral UDP", prefix: "_sip._udp.", family: TransportUDP, address: "192.0.2.27"},
		{name: "explicit TCP over IPv6", prefix: "_sip._tcp.", requested: TransportTCP6.Info(), family: TransportTCP6, address: "2001:db8::27", ipv6Only: true},
		{name: "secure forces TLS", prefix: "_sips._tcp.", requested: TransportUDP.Info(), secure: true, family: TransportTLS6, address: "2001:db8::28"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, peer := newConfiguredLocationTest(t)
			token := &configuredLocationToken{label: test.name}
			target := RouteTarget{Host: domain, Transport: test.requested, RequireSecure: test.secure}
			results := configuredLocationSubmit(t, t.Context(), e, target, token)
			first := peer.one(t, test.prefix+domain, dns.TypeSRV)
			endpointQuiet(t, results)
			peer.srv(t, first, locationDNSSRV{target: edge, port: 5072, priority: 10, weight: 8})
			name := strings.ToLower(edge)
			children := []locationDNSQuestion{{name: name, typ: dns.TypeAAAA}}
			if !test.ipv6Only {
				children = append(children, locationDNSQuestion{name: name, typ: dns.TypeA})
			}
			got := peer.receive(t, children...)
			addr := netip.MustParseAddr(test.address)
			for _, q := range children {
				if (q.typ == dns.TypeA) == addr.Is4() {
					peer.answer(t, got[q], 0x8180, test.address)
				} else {
					peer.answer(t, got[q], 0x8180)
				}
			}
			configuredLocationRequire(t, endpointAwait(t, results), token, LocationCandidate{
				Name: edge, Address: netip.AddrPortFrom(addr, 5072), Transport: test.family, Priority: 10, Weight: 8,
			})
			peer.quiet(t)
			endpointQuiet(t, results)
		})
	}
}

func TestConfiguredSIPLocationRetainsSRVPriorityMultiplicityAndCompletesInlineFromCache(t *testing.T) {
	e, peer := newConfiguredLocationTest(t)
	const domain, first, second, last = "priority.example.test", "first.edge.test", "second.edge.test", "last.edge.test"
	target := RouteTarget{Host: domain, Transport: TransportTCP.Info()}
	cold := &configuredLocationToken{label: "cold service"}
	results := configuredLocationSubmit(t, t.Context(), e, target, cold)
	wire := peer.one(t, "_sip._tcp."+domain, dns.TypeSRV)
	peer.srv(t, wire,
		locationDNSSRV{target: last, priority: 30, weight: 6, port: 5080},
		locationDNSSRV{target: first, priority: 10, weight: 19, port: 5070},
		locationDNSSRV{target: second, priority: 10, weight: 2, port: 5071},
	)
	var wants []locationDNSQuestion
	for _, name := range []string{first, second, last} {
		wants = append(wants, locationDNSQuestion{name: name, typ: dns.TypeA}, locationDNSQuestion{name: name, typ: dns.TypeAAAA})
	}
	got := peer.receive(t, wants...)
	endpointQuiet(t, results)
	for _, name := range []string{last, second, first} {
		peer.answer(t, got[locationDNSQuestion{name: name, typ: dns.TypeAAAA}], 0x8180)
	}
	peer.answer(t, got[locationDNSQuestion{name: last, typ: dns.TypeA}], 0x8180, "192.0.2.30")
	peer.answer(t, got[locationDNSQuestion{name: second, typ: dns.TypeA}], 0x8180, "192.0.2.12")
	peer.answer(t, got[locationDNSQuestion{name: first, typ: dns.TypeA}], 0x8180, "192.0.2.10", "192.0.2.11")
	want := []LocationCandidate{
		{Name: first, Address: netip.MustParseAddrPort("192.0.2.10:5070"), Transport: TransportTCP, Priority: 10, Weight: 19},
		{Name: first, Address: netip.MustParseAddrPort("192.0.2.11:5070"), Transport: TransportTCP, Priority: 10, Weight: 19},
		{Name: second, Address: netip.MustParseAddrPort("192.0.2.12:5071"), Transport: TransportTCP, Priority: 10, Weight: 2},
		{Name: last, Address: netip.MustParseAddrPort("192.0.2.30:5080"), Transport: TransportTCP, Priority: 30, Weight: 6},
	}
	coldResult := endpointAwait(t, results)
	configuredLocationRequire(t, coldResult, cold, want...)
	coldResult.candidates[0].Name = "caller-edited.test"
	warm := &configuredLocationToken{label: "cached service"}
	configuredLocationRequire(t, configuredLocationInline(t, e, target, warm), warm, want...)
	peer.quiet(t)
	endpointQuiet(t, results)
}

func TestConfiguredSIPLocationFallsBackAfterInitialNXDOMAINNODATAAndRetryExhaustion(t *testing.T) {
	const domain = "fallback.example.test"
	for _, test := range []struct {
		name       string
		prefix     string
		transport  TransportType
		flags      uint16
		noReply    bool
		port       uint16
		typ        dns.Type
		address    string
		resultKind TransportType
	}{
		{name: "TCP IPv6 NXDOMAIN", prefix: "_sip._tcp.", transport: TransportTCP6, flags: 0x8183, port: 5060, typ: dns.TypeAAAA, address: "2001:db8::25", resultKind: TransportTCP6},
		{name: "TLS empty required service", prefix: "_sips._tcp.", transport: TransportTLS, flags: 0x8180, port: 5061, typ: dns.TypeA, address: "192.0.2.26", resultKind: TransportTLS},
		{name: "TLS service has no reply", prefix: "_sips._tcp.", transport: TransportTLS, noReply: true, port: 5061, typ: dns.TypeAAAA, address: "2001:db8::26", resultKind: TransportTLS6},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newLocationDNSPeer(t)
			resolver := newLocationDNSResolver(t, peer, 80*time.Millisecond, 2)
			e := newEndpointTest(t, Config{DNSResolver: resolver})
			t.Cleanup(func() { _ = e.Close() })
			token := &configuredLocationToken{label: test.name}
			results := configuredLocationSubmit(t, t.Context(), e, RouteTarget{Host: domain, Transport: test.transport.Info()}, token)
			owner := test.prefix + domain
			query := peer.one(t, owner, dns.TypeSRV)
			if test.noReply {
				repeated := peer.one(t, owner, dns.TypeSRV)
				if repeated.source != query.source || !bytes.Equal(repeated.wire, query.wire) {
					t.Fatal("configured location's retry changed the SRV request or UDP source")
				}
			} else {
				peer.answer(t, query, test.flags)
			}
			wantQueries := []locationDNSQuestion{{name: domain, typ: dns.TypeAAAA}}
			if test.transport == TransportTLS {
				wantQueries = append(wantQueries, locationDNSQuestion{name: domain, typ: dns.TypeA})
			}
			children := peer.receive(t, wantQueries...)
			endpointQuiet(t, results)
			for _, question := range wantQueries {
				if question.typ == test.typ {
					peer.answer(t, children[question], 0x8180, test.address)
				} else {
					peer.answer(t, children[question], 0x8180)
				}
			}
			configuredLocationRequire(t, endpointAwait(t, results), token, LocationCandidate{
				Name: domain, Address: netip.AddrPortFrom(netip.MustParseAddr(test.address), test.port), Transport: test.resultKind,
			})
			peer.quiet(t)
			endpointQuiet(t, results)
		})
	}
}

func TestConfiguredSIPLocationNeverFallsBackAfterRootOrReferral(t *testing.T) {
	const domain = "unavailable.example.test"
	for _, test := range []struct {
		name string
		root bool
	}{
		{name: "sole root target", root: true},
		{name: "authority referral"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, peer := newConfiguredLocationTest(t)
			token := &configuredLocationToken{label: test.name}
			results := configuredLocationSubmit(t, t.Context(), e, RouteTarget{Host: domain}, token)
			q := peer.one(t, "_sip._udp."+domain, dns.TypeSRV)
			if test.root {
				peer.srv(t, q, locationDNSSRV{target: "."})
			} else {
				referral := locationDNSReplyHeader(q, 0x8180, 0, 1)
				referral = locationDNSRecord(referral, locationDNSName(nil, "example.test"), dns.TypeNS,
					locationDNSName(nil, "authority.example.test"))
				peer.reply(t, q, referral)
			}
			got := endpointAwait(t, results)
			if got.token != token || got.err == nil || got.candidates != nil || test.root && !errors.Is(got.err, dns.ErrServiceUnavailable) {
				t.Fatalf("unavailable SRV outcome = %+v", got)
			}
			peer.quiet(t)
			endpointQuiet(t, results)
		})
	}
}

func TestConfiguredSIPLocationAdvertisedNameErrorsDoNotCauseOriginalHostFallback(t *testing.T) {
	const domain, dead, alive = "advertised.example.test", "dead.example.test", "alive.example.test"
	for _, someAvailable := range []bool{false, true} {
		t.Run(fmt.Sprintf("some-available-%t", someAvailable), func(t *testing.T) {
			e, peer := newConfiguredLocationTest(t)
			token := &configuredLocationToken{label: domain}
			results := configuredLocationSubmit(t, t.Context(), e, RouteTarget{Host: domain}, token)
			q := peer.one(t, "_sip._udp."+domain, dns.TypeSRV)
			peer.srv(t, q, locationDNSSRV{target: dead, port: 5070, priority: 5}, locationDNSSRV{target: alive, port: 5071, priority: 9, weight: 12})
			wantQueries := []locationDNSQuestion{{dead, dns.TypeA}, {dead, dns.TypeAAAA}, {alive, dns.TypeA}, {alive, dns.TypeAAAA}}
			children := peer.receive(t, wantQueries...)
			for _, q := range wantQueries {
				if someAvailable && q == (locationDNSQuestion{alive, dns.TypeA}) {
					peer.answer(t, children[q], 0x8180, "192.0.2.72")
				} else {
					peer.answer(t, children[q], 0x8183)
				}
			}
			got := endpointAwait(t, results)
			if someAvailable {
				configuredLocationRequire(t, got, token, LocationCandidate{
					Name: alive, Address: netip.MustParseAddrPort("192.0.2.72:5071"), Transport: TransportUDP, Priority: 9, Weight: 12,
				})
			} else if got.token != token || !errors.Is(got.err, dns.RCodeNameError) || got.candidates != nil {
				t.Fatalf("all advertised targets absent = %+v", got)
			}
			peer.quiet(t)
			endpointQuiet(t, results)
		})
	}
}

func TestConfiguredSIPLocationAdvertisedAddressTimeoutDoesNotCauseOriginalHostFallback(t *testing.T) {
	const domain, target = "advertised-timeout.example.test", "silent-target.example.test"
	peer := newLocationDNSPeer(t)
	resolver := newLocationDNSResolver(t, peer, 80*time.Millisecond, 2)
	e := newEndpointTest(t, Config{DNSResolver: resolver})
	t.Cleanup(func() { _ = e.Close() })
	token := &configuredLocationToken{label: domain}
	results := configuredLocationSubmit(t, t.Context(), e, RouteTarget{Host: domain, Transport: TransportTCP6.Info()}, token)
	q := peer.one(t, "_sip._tcp."+domain, dns.TypeSRV)
	peer.srv(t, q, locationDNSSRV{target: target, port: 5070})
	initial := peer.one(t, target, dns.TypeAAAA)
	retry := peer.one(t, target, dns.TypeAAAA)
	if initial.source != retry.source || !bytes.Equal(initial.wire, retry.wire) {
		t.Fatal("advertised target retry changed its DNS transaction")
	}
	got := endpointAwait(t, results)
	if got.token != token || !errors.Is(got.err, dns.ErrQueryTimeout) || got.candidates != nil {
		t.Fatalf("advertised target timeout = %+v", got)
	}
	peer.quiet(t)
	endpointQuiet(t, results)
}

func TestConfiguredSIPLocationPreservesProviderLiteralAndPlatformPrecedence(t *testing.T) {
	e, peer := newConfiguredLocationTest(t)
	const domain = "localhost"
	literal := RouteTarget{Host: "2001:db8::70", Port: 5071, Transport: TransportTCP.Info()}
	named := RouteTarget{Host: domain, Port: 5073, Transport: TransportTCP6.Info()}
	requests := make(chan RouteTarget, 4)
	override := LocationCandidate{Name: "provider-choice.test", Address: netip.MustParseAddrPort("192.0.2.71:5081"),
		Transport: TransportTCP, Priority: 4, Weight: 8}
	if err := e.SetLocationProvider(func(_ context.Context, got RouteTarget, complete func([]LocationCandidate, error)) {
		requests <- got
		complete([]LocationCandidate{override}, nil)
		complete(nil, errors.New("duplicate provider callback"))
	}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []RouteTarget{literal, named} {
		token := &configuredLocationToken{label: target.Host}
		configuredLocationRequire(t, configuredLocationInline(t, e, target, token), token, override)
		if got := endpointAwait(t, requests); got != target {
			t.Fatalf("installed provider got %+v, want %+v", got, target)
		}
	}
	peer.quiet(t)

	if err := e.SetLocationProvider(nil); err != nil {
		t.Fatal(err)
	}
	literalToken := &configuredLocationToken{label: "built-in literal"}
	configuredLocationRequire(t, configuredLocationInline(t, e, literal, literalToken), literalToken,
		locationTestCandidate(literal.Host, "[2001:db8::70]:5071", TransportTCP6))
	dnsToken := &configuredLocationToken{label: "configured hostname"}
	resolved := configuredLocationSubmit(t, t.Context(), e, named, dnsToken)
	q := peer.one(t, domain, dns.TypeAAAA)
	endpointQuiet(t, resolved)
	peer.answer(t, q, 0x8180, "2001:db8::73")
	configuredLocationRequire(t, endpointAwait(t, resolved), dnsToken,
		locationTestCandidate(domain, "[2001:db8::73]:5073", TransportTCP6))
	endpointQuiet(t, resolved)
	endpointQuiet(t, requests)

	plain := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = plain.Close() })
	local := RouteTarget{Host: domain, Port: 5074, Transport: TransportTCP.Info()}
	platformToken := &configuredLocationToken{label: "platform localhost"}
	got := configuredLocationInline(t, plain, local, platformToken)
	if got.err != nil || len(got.candidates) == 0 {
		t.Fatalf("platform localhost result = %+v", got)
	}
	for _, entry := range got.candidates {
		if entry.Name != "localhost" || entry.Address.Port() != 5074 || !entry.Address.Addr().IsLoopback() ||
			entry.Transport != TransportTCP && entry.Transport != TransportTCP6 || entry.Priority != 0 || entry.Weight != 0 {
			t.Fatalf("invalid platform localhost candidate %+v", entry)
		}
	}
	peer.quiet(t)
}

func TestConfiguredSIPLocationCancellationAndEndpointCloseLeaveSharedResolverUsable(t *testing.T) {
	for _, test := range []struct {
		name          string
		closeEndpoint bool
		service       bool
	}{
		{name: "cancel direct address"},
		{name: "close with direct address", closeEndpoint: true},
		{name: "cancel advertised address", service: true},
		{name: "close with advertised address", closeEndpoint: true, service: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newLocationDNSPeer(t)
			resolver := newLocationDNSResolver(t, peer, 500*time.Millisecond, 2)
			first := newEndpointTest(t, Config{DNSResolver: resolver})
			t.Cleanup(func() { _ = first.Close() })
			survivor := newEndpointTest(t, Config{DNSResolver: resolver})
			t.Cleanup(func() { _ = survivor.Close() })
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			const domain, edge = "shared-location.example.test", "shared-advertised.example.test"
			target := RouteTarget{Host: domain, Port: 5081, Transport: TransportTCP6.Info()}
			want := locationTestCandidate(domain, "[2001:db8::81]:5081", TransportTCP6)
			if test.service {
				target.Port = 0
				want.Name, want.Priority, want.Weight = edge, 6, 4
			}
			firstToken := &configuredLocationToken{label: "canceled location"}
			otherToken := &configuredLocationToken{label: "other endpoint"}
			firstResult := configuredLocationSubmit(t, ctx, first, target, firstToken)
			if test.service {
				srv := peer.one(t, "_sip._tcp."+domain, dns.TypeSRV)
				peer.srv(t, srv, locationDNSSRV{target: edge, port: 5081, priority: 6, weight: 4})
			}
			q := peer.one(t, want.Name, dns.TypeAAAA)
			otherResult := configuredLocationSubmit(t, t.Context(), survivor, target, otherToken)
			peer.quiet(t)
			wantErr := errors.New("caller canceled configured DNS location")
			if test.closeEndpoint {
				wantErr = ErrEndpointClosed
				if err := first.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel(wantErr)
			}
			got := endpointAwait(t, firstResult)
			if got.token != firstToken || !errors.Is(got.err, wantErr) || got.candidates != nil {
				t.Fatalf("terminated configured DNS location = %+v, want %v", got, wantErr)
			}
			peer.answer(t, q, 0x8180, "2001:db8::81")
			configuredLocationRequire(t, endpointAwait(t, otherResult), otherToken, want)
			endpointQuiet(t, firstResult)
			endpointQuiet(t, otherResult)

			const nextDomain = "later-location.example.test"
			freshToken := &configuredLocationToken{label: "fresh resolver work"}
			fresh := configuredLocationSubmit(t, t.Context(), survivor,
				RouteTarget{Host: nextDomain, Port: 5082, Transport: TransportTLS6.Info()}, freshToken)
			query := peer.one(t, nextDomain, dns.TypeAAAA)
			peer.answer(t, query, 0x8180, "2001:db8::82")
			configuredLocationRequire(t, endpointAwait(t, fresh), freshToken,
				locationTestCandidate(nextDomain, "[2001:db8::82]:5082", TransportTLS6))
			peer.quiet(t)
			endpointQuiet(t, firstResult)
			endpointQuiet(t, fresh)
		})
	}
}

func TestConfiguredSIPLocationCandidateBoundKeepsLowestSRVPriorities(t *testing.T) {
	peer := newLocationDNSPeer(t)
	resolver := newLocationDNSResolver(t, peer, 500*time.Millisecond, 2)
	e := newEndpointTest(t, Config{DNSResolver: resolver, Limits: EndpointLimits{LocationCandidates: 2}})
	t.Cleanup(func() { _ = e.Close() })
	const domain = "bounded.example.test"
	token := &configuredLocationToken{label: domain}
	results := configuredLocationSubmit(t, t.Context(), e,
		RouteTarget{Host: domain, Transport: TransportTCP6.Info()}, token)
	q := peer.one(t, "_sip._tcp."+domain, dns.TypeSRV)
	records := []locationDNSSRV{
		{target: "high.edge.test", priority: 30, port: 5073},
		{target: "low.edge.test", priority: 4, weight: 5, port: 5071},
		{target: "middle.edge.test", priority: 9, weight: 7, port: 5072},
	}
	wire := locationDNSServiceReply(q, records)
	binary.BigEndian.PutUint16(wire[10:12], uint16(len(records)))
	for i, addr := range []string{"2001:db8::33", "2001:db8::31", "2001:db8::32"} {
		wire = locationDNSRecord(wire, locationDNSName(nil, records[i].target), dns.TypeAAAA, netip.MustParseAddr(addr).AsSlice())
	}
	peer.reply(t, q, wire)
	configuredLocationRequire(t, endpointAwait(t, results), token,
		LocationCandidate{Name: "low.edge.test", Address: netip.MustParseAddrPort("[2001:db8::31]:5071"), Transport: TransportTCP6, Priority: 4, Weight: 5},
		LocationCandidate{Name: "middle.edge.test", Address: netip.MustParseAddrPort("[2001:db8::32]:5072"), Transport: TransportTCP6, Priority: 9, Weight: 7},
	)
	peer.quiet(t)
	endpointQuiet(t, results)
}
