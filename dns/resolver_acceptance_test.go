package dns_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/dns"
)

const resolverTestTimeout = 3 * time.Second

type resolverPeer struct {
	conn *net.UDPConn
	addr netip.AddrPort
}

func newResolverPeer(t *testing.T) resolverPeer {
	t.Helper()
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(loopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return resolverPeer{conn: conn, addr: conn.LocalAddr().(*net.UDPAddr).AddrPort()}
}

type resolverDatagram struct {
	source netip.AddrPort
	wire   []byte
	query  *dns.Packet
}

func (p resolverPeer) receive(t *testing.T, name string, typ dns.Type) resolverDatagram {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(resolverTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var frame [4096]byte
	n, source, err := p.conn.ReadFromUDPAddrPort(frame[:])
	if err != nil {
		t.Fatalf("read query for %s/%d: %v", name, typ, err)
	}
	packet := dnsPacket(t, frame[:n])
	want := dns.Question{Name: strings.TrimSuffix(name, "."), Type: typ, Class: dns.ClassIN}
	if packet.Flags != 0x0100 || packet.Counts() != (dns.SectionCounts{Questions: 1}) ||
		packet.Questions[0].Type != want.Type || packet.Questions[0].Class != want.Class || !strings.EqualFold(packet.Questions[0].Name, want.Name) {
		t.Fatalf("wire query = flags %04x, counts %+v, questions %+v; want standard recursive IN query %+v", packet.Flags, packet.Counts(), packet.Questions, want)
	}
	return resolverDatagram{source: source, wire: bytes.Clone(frame[:n]), query: packet}
}

func (p resolverPeer) write(t *testing.T, source netip.AddrPort, reply []byte) {
	t.Helper()
	if err := p.conn.SetWriteDeadline(time.Now().Add(resolverTestTimeout)); err != nil {
		t.Fatal(err)
	}
	n, err := p.conn.WriteToUDPAddrPort(reply, source)
	if err != nil || n != len(reply) {
		t.Fatalf("write fixture response %d of %d: %v", n, len(reply), err)
	}
}

func (p resolverPeer) quiet(t *testing.T, wait time.Duration) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	var frame [4096]byte
	n, from, err := p.conn.ReadFromUDPAddrPort(frame[:])
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected datagram from %v while expecting silence: %x, %v", from, frame[:n], err)
	}
}

type resolverAnswer struct {
	owner string
	typ   dns.Type
	ttl   uint32
	addr  netip.Addr
}

func resolverWireReply(id, flags uint16, question dns.Question, answers, additional []resolverAnswer) []byte {
	encodeName := func(name string) []byte {
		if name == "" || name == "." {
			return dnsWireName()
		}
		return dnsWireName(strings.Split(strings.TrimSuffix(name, "."), ".")...)
	}
	wire := dnsWireQuestion(dnsWireHeader(id, flags, 1, uint16(len(answers)), 0, uint16(len(additional))),
		encodeName(question.Name), uint16(question.Type), uint16(question.Class))
	for _, records := range [][]resolverAnswer{answers, additional} {
		for _, record := range records {
			wire = dnsWireRecord(wire, encodeName(record.owner), uint16(record.typ), 1, record.ttl, record.addr.AsSlice())
		}
	}
	return wire
}

func (p resolverPeer) answer(t *testing.T, d resolverDatagram, flags uint16, ttl uint32, address string) {
	t.Helper()
	question := d.query.Questions[0]
	var answers []resolverAnswer
	if address != "" {
		answers = append(answers, resolverAnswer{owner: question.Name, typ: question.Type, ttl: ttl, addr: netip.MustParseAddr(address)})
	}
	p.write(t, d.source, resolverWireReply(d.query.ID, flags, question, answers, nil))
}

func newResolverTest(t *testing.T, settings dns.Settings) *dns.Resolver {
	t.Helper()
	r, err := dns.NewResolver(dns.ResolverConfig{Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func resolverSettings(peers ...resolverPeer) dns.Settings {
	settings := dns.DefaultSettings()
	settings.Servers = nil
	for _, peer := range peers {
		settings.Servers = append(settings.Servers, peer.addr)
	}
	settings.RetryDelay = 350 * time.Millisecond
	settings.Transmissions = 2
	return settings
}

func resolverAwait[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(resolverTestTimeout):
		t.Fatalf("timed out waiting for %T", events)
		var zero T
		return zero
	}
}

func resolverNoResult[T any](t *testing.T, events <-chan T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unsolicited resolver completion: %+v", event)
	default:
	}
}

func resolverPending(t *testing.T, r *dns.Resolver, name string, typ dns.Type) (*dns.Query, chan dns.QueryResult) {
	t.Helper()
	result := make(chan dns.QueryResult, 4)
	q, err := r.Submit(t.Context(), name, typ, func(got dns.QueryResult) { result <- got })
	if q == nil || err != nil {
		t.Fatalf("cold submit %s/%d: query=%t error=%v", name, typ, q != nil, err)
	}
	return q, result
}

func resolverInline(t *testing.T, r *dns.Resolver, name string, typ dns.Type) dns.QueryResult {
	t.Helper()
	result := make(chan dns.QueryResult, 4)
	q, err := r.Submit(t.Context(), name, typ, func(got dns.QueryResult) { result <- got })
	if q != nil || err != nil {
		t.Fatalf("cached submit %s/%d: handle=%t error=%v", name, typ, q != nil, err)
	}
	select {
	case got := <-result:
		resolverNoResult(t, result)
		return got
	default:
		t.Fatal("cache hit returned before invoking its callback")
		return dns.QueryResult{}
	}
}

func resolverUnavailable(t *testing.T, r *dns.Resolver, name string, typ dns.Type, want error) {
	t.Helper()
	results := make(chan dns.QueryResult, 2)
	q, err := r.Submit(t.Context(), name, typ, func(got dns.QueryResult) { results <- got })
	if q != nil || !errors.Is(err, want) {
		t.Fatalf("rejected submit %s/%d: handle=%t error=%v, want %v", name, typ, q != nil, err, want)
	}
	resolverNoResult(t, results)
}

func resolverRequireAddress(t *testing.T, result dns.QueryResult, want string) {
	t.Helper()
	if result.Err != nil || result.Packet == nil || len(result.Packet.Answers) == 0 ||
		result.Packet.Answers[0].Address != netip.MustParseAddr(want) {
		t.Fatalf("resolver result packet=%+v error=%v, want address %s", result.Packet, result.Err, want)
	}
}

func TestDNSResolverOwnsSettingsAndDrivesTheConfiguredNumericPeer(t *testing.T) {
	defaults := dns.DefaultSettings()
	if defaults.RetryDelay <= 0 || defaults.Transmissions < 1 || defaults.MaxTTL <= 0 || defaults.NegativeTTL <= 0 {
		t.Fatalf("default resolver policy has invalid retry or cache settings: %+v", defaults)
	}
	withRetryDefaults := newResolverTest(t, dns.Settings{})
	if got := withRetryDefaults.Settings(); got.RetryDelay != defaults.RetryDelay || got.Transmissions != defaults.Transmissions || len(got.Servers) != 0 {
		t.Fatalf("zero retry settings did not select default delay and budget: %+v", got)
	}
	peer := newResolverPeer(t)
	settings := resolverSettings(peer)
	r := newResolverTest(t, settings)
	if got := r.Settings(); got.RetryDelay != settings.RetryDelay || got.Transmissions != settings.Transmissions ||
		len(got.Servers) != 1 || got.Servers[0] != peer.addr {
		t.Fatalf("initial resolver settings = %+v, want %+v", got, settings)
	}
	settings.Servers[0] = netip.AddrPort{}
	owned := r.Settings()
	owned.RetryDelay = 70 * time.Millisecond
	owned.Transmissions = 3
	if err := r.SetSettings(owned); err != nil {
		t.Fatal(err)
	}
	owned.Servers[0] = netip.AddrPort{}
	got := r.Settings()
	if got.RetryDelay != 70*time.Millisecond || got.Transmissions != 3 || got.Servers[0] != peer.addr {
		t.Fatalf("updated resolver settings lost values or changed storage ownership: %+v", got)
	}
	got.Servers[0] = netip.AddrPort{}
	got.RetryDelay = -time.Millisecond
	if err := r.SetSettings(got); err == nil {
		t.Fatal("invalid DNS settings were accepted")
	}
	if current := r.Settings(); current.Servers[0] != peer.addr || current.RetryDelay != 70*time.Millisecond {
		t.Fatalf("invalid settings corrupted the previous configuration: %+v", current)
	}

	_, result := resolverPending(t, r, "Configured.Example.test", dns.TypeA)
	datagram := peer.receive(t, "Configured.Example.test", dns.TypeA)
	resolverNoResult(t, result)
	peer.answer(t, datagram, 0x8180, 60, "192.0.2.56")
	answer := resolverAwait(t, result)
	resolverRequireAddress(t, answer, "192.0.2.56")
	if answer.Packet.ID != datagram.query.ID {
		t.Fatal("associated result changed the query's identifier")
	}
	resolverNoResult(t, result)

	empty := newResolverTest(t, resolverSettings())
	resolverUnavailable(t, empty, "fresh.Example.test", dns.TypeA, dns.ErrNoServers)
}

func TestDNSResolverCorrelatesPeerIDAndQuestionAndCompletesReverseReplies(t *testing.T) {
	peer, unrelatedPeer := newResolverPeer(t), newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	type completion struct {
		recipient string
		result    dns.QueryResult
	}
	events := make(chan completion, 8)
	submit := func(name string, typ dns.Type) {
		t.Helper()
		q, err := r.Submit(t.Context(), name, typ, func(result dns.QueryResult) {
			events <- completion{recipient: name, result: result}
		})
		if q == nil || err != nil {
			t.Fatalf("submit pending %q: handle=%t, error=%v", name, q != nil, err)
		}
	}
	const firstName, secondName = "First.Example.test", "Second.Example.test"
	submit(firstName, dns.TypeA)
	first := peer.receive(t, firstName, dns.TypeA)
	submit(secondName, dns.TypeAAAA)
	second := peer.receive(t, secondName, dns.TypeAAAA)

	q := first.query.Questions[0]
	wrongAnswer := []resolverAnswer{{owner: q.Name, typ: dns.TypeA, ttl: 30, addr: netip.MustParseAddr("203.0.113.57")}}
	// Exercise distinct association checks using only this local fixture.
	unrelatedPeer.write(t, first.source, resolverWireReply(first.query.ID, 0x8180, q, wrongAnswer, nil))
	peer.write(t, first.source, resolverWireReply(first.query.ID^1, 0x8180, q, wrongAnswer, nil))
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x0180, q, wrongAnswer, nil))
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x8980, q, wrongAnswer, nil))
	wrong := q
	wrong.Name = "other.Example.test"
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x8180, wrong, wrongAnswer, nil))
	wrong = q
	wrong.Class = dns.Class(3)
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x8180, wrong, wrongAnswer, nil))
	wrong = q
	wrong.Type = dns.TypePTR
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x8180, wrong, wrongAnswer, nil))
	peer.write(t, first.source, dnsWireHeader(first.query.ID, 0x8180, 1, 1, 0, 0))
	resolverNoResult(t, events)

	peer.answer(t, second, 0x8180, 30, "2001:db8::57")
	got := resolverAwait(t, events)
	if got.recipient != secondName {
		t.Fatalf("first callback went to %s, want %s", got.recipient, secondName)
	}
	resolverRequireAddress(t, got.result, "2001:db8::57")

	// Spelling of the returned question may differ in ASCII case.
	q.Name = "fIRST.eXAMPLE.TEST"
	answer := []resolverAnswer{{owner: q.Name, typ: dns.TypeA, ttl: 30, addr: netip.MustParseAddr("192.0.2.57")}}
	peer.write(t, first.source, resolverWireReply(first.query.ID, 0x8180, q, answer, nil))
	got = resolverAwait(t, events)
	if got.recipient != firstName {
		t.Fatalf("second callback went to %s, want %s", got.recipient, firstName)
	}
	resolverRequireAddress(t, got.result, "192.0.2.57")
	resolverNoResult(t, events)
}

func TestDNSResolverReportsDecodedPositiveEmptyNegativeAndTruncatedOutcomes(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	for _, test := range []struct {
		name, address string
		flags         uint16
		want          error
	}{
		{name: "positive.test", flags: 0x8180, address: "192.0.2.9"},
		{name: "nodata.test", flags: 0x8180},
		{name: "nonexistent.test", flags: 0x8183, want: dns.ResponseCode(3)},
		{name: "truncated.test", flags: 0x8380, want: dns.ErrTruncatedResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, events := resolverPending(t, r, test.name, dns.TypeA)
			d := peer.receive(t, test.name, dns.TypeA)
			peer.answer(t, d, test.flags, 60, test.address)
			got := resolverAwait(t, events)
			wantAnswers := 0
			if test.address != "" {
				wantAnswers = 1
			}
			if !errors.Is(got.Err, test.want) || got.Packet == nil || got.Packet.Flags != test.flags || got.Packet.ID != d.query.ID ||
				len(got.Packet.Answers) != wantAnswers {
				t.Fatalf("decoded DNS outcome = %+v, want flags %x and %v", got, test.flags, test.want)
			}
			if test.address != "" {
				resolverRequireAddress(t, got, test.address)
			}
			resolverNoResult(t, events)
			if test.flags&dns.FlagTruncated != 0 {
				_, renewed := resolverPending(t, r, test.name, dns.TypeA)
				again := peer.receive(t, test.name, dns.TypeA)
				peer.answer(t, again, 0x8180, 60, "192.0.2.10")
				resolverRequireAddress(t, resolverAwait(t, renewed), "192.0.2.10")
			}
		})
	}
}

func TestDNSResolverAutomaticRetryKeepsSocketAndIDThroughFinalReplyWait(t *testing.T) {
	for _, lateAnswer := range []bool{false, true} {
		t.Run(fmt.Sprintf("reply-after-retry-%t", lateAnswer), func(t *testing.T) {
			peer := newResolverPeer(t)
			settings := resolverSettings(peer)
			settings.RetryDelay = 60 * time.Millisecond
			settings.Transmissions = 2
			r := newResolverTest(t, settings)
			_, events := resolverPending(t, r, "retransmit.example.test", dns.TypeA)
			initial := peer.receive(t, "retransmit.example.test", dns.TypeA)
			replay := peer.receive(t, "retransmit.example.test", dns.TypeA)
			if initial.source != replay.source || !bytes.Equal(initial.wire, replay.wire) {
				t.Fatalf("retry changed its UDP binding or counted DNS datagram: %v and %v", initial.source, replay.source)
			}
			resolverNoResult(t, events)
			if lateAnswer {
				peer.answer(t, replay, 0x8180, 60, "192.0.2.71")
				resolverRequireAddress(t, resolverAwait(t, events), "192.0.2.71")
			} else {
				if result := resolverAwait(t, events); !errors.Is(result.Err, dns.ErrQueryTimeout) || result.Packet != nil {
					t.Fatalf("silent server completion = %+v, want timeout without packet", result)
				}
			}
			peer.quiet(t, settings.RetryDelay+10*time.Millisecond)
			resolverNoResult(t, events)
		})
	}
}

func TestDNSResolverColdProbesFavorsFasterPeerAndProbesAgainAfterReset(t *testing.T) {
	slow, fast := newResolverPeer(t), newResolverPeer(t)
	settings := resolverSettings(slow, fast)
	r := newResolverTest(t, settings)
	const firstName = "probe.example.test"
	_, first := resolverPending(t, r, firstName, dns.TypeA)
	atSlow := slow.receive(t, firstName, dns.TypeA)
	atFast := fast.receive(t, firstName, dns.TypeA)
	fast.answer(t, atFast, 0x8180, 60, "192.0.2.2")
	resolverRequireAddress(t, resolverAwait(t, first), "192.0.2.2")
	// The slow reply is released only after the faster peer's result. The
	// quiet window gives the active slower probe time to settle on loopback.
	slow.quiet(t, 35*time.Millisecond)
	slow.answer(t, atSlow, 0x8180, 60, "192.0.2.1")
	slow.quiet(t, 35*time.Millisecond)
	resolverNoResult(t, first)

	const preferredName = "preferred.example.test"
	_, preferred := resolverPending(t, r, preferredName, dns.TypeA)
	selected := fast.receive(t, preferredName, dns.TypeA)
	slow.quiet(t, 35*time.Millisecond)
	fast.answer(t, selected, 0x8180, 60, "192.0.2.2")
	resolverRequireAddress(t, resolverAwait(t, preferred), "192.0.2.2")

	r.ResetServers()
	const resetName = "after-reset.example.test"
	_, reset := resolverPending(t, r, resetName, dns.TypeA)
	resetSlow := slow.receive(t, resetName, dns.TypeA)
	resetFast := fast.receive(t, resetName, dns.TypeA)
	slow.answer(t, resetSlow, 0x8180, 60, "192.0.2.1")
	resolverRequireAddress(t, resolverAwait(t, reset), "192.0.2.1")
	fast.answer(t, resetFast, 0x8180, 60, "192.0.2.2")
	resolverNoResult(t, reset)
}

func resolverManualPacket(t *testing.T, question string, flags uint16, answers, additional []resolverAnswer) *dns.Packet {
	t.Helper()
	return dnsPacket(t, resolverWireReply(42, flags, dns.Question{Name: question, Type: dns.TypeA, Class: dns.ClassIN}, answers, additional))
}

func resolverManualAddress(owner, address string, ttl uint32) resolverAnswer {
	return resolverAnswer{owner: owner, typ: dns.TypeA, ttl: ttl, addr: netip.MustParseAddr(address)}
}

func TestDNSResolverManualCacheUsesFirstAnswerOrQuestionAndOwnsResults(t *testing.T) {
	r := newResolverTest(t, resolverSettings())
	if got := r.Count(); got != 0 {
		t.Fatalf("new cache count = %d, want zero", got)
	}
	const name = "manual.example.test"
	initial := resolverManualPacket(t, name, 0x8180, []resolverAnswer{resolverManualAddress(name, "192.0.2.1", 60)}, nil)
	if err := r.Insert(initial, false); err != nil {
		t.Fatal(err)
	}
	if got := r.Count(); got != 1 {
		t.Fatalf("cache count after one insert = %d, want one", got)
	}
	replacement := resolverManualPacket(t, "different-question.example.test", 0x8180, []resolverAnswer{
		resolverManualAddress(name, "192.0.2.2", 60),
	}, nil)
	if err := r.Insert(replacement, false); err != nil {
		t.Fatal(err)
	}
	replacement.Questions[0].Name = "caller-edited.test"
	replacement.Answers[0].Address = netip.MustParseAddr("203.0.113.99")
	if got := r.Count(); got != 1 {
		t.Fatalf("replacement created another cache key: count = %d", got)
	}
	got := resolverInline(t, r, "MANUAL.Example.test", dns.TypeA)
	resolverRequireAddress(t, got, "192.0.2.2")
	if got.Packet.Questions[0].Name != "different-question.example.test" {
		t.Fatalf("manual cache retained the wrong question snapshot: %+v", got.Packet.Questions)
	}
	got.Packet.Answers[0].Address = netip.MustParseAddr("203.0.113.88")
	resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.2")
	resolverUnavailable(t, r, name, dns.TypeAAAA, dns.ErrNoServers)
	resolverUnavailable(t, r, name+".", dns.TypeA, dns.ErrNoServers)
	resolverUnavailable(t, r, "different-question.example.test", dns.TypeA, dns.ErrNoServers)

	second := newResolverTest(t, resolverSettings())
	resolverUnavailable(t, second, name, dns.TypeA, dns.ErrNoServers)

	const badName = "absent.example.test"
	negative := resolverManualPacket(t, badName, 0x8183, nil, nil)
	if err := r.Insert(negative, false); err != nil {
		t.Fatal(err)
	}
	result := resolverInline(t, r, badName, dns.TypeA)
	if !errors.Is(result.Err, dns.ResponseCode(3)) || result.Packet == nil || result.Packet.Flags&15 != 3 || len(result.Packet.Answers) != 0 {
		t.Fatalf("manual negative cache outcome = %+v", result)
	}
	if got := r.Count(); got != 2 {
		t.Fatalf("answer-backed and negative cache count = %d, want two", got)
	}
}

func resolverWaitExpiry(t *testing.T, admittedAt time.Time, lifetime time.Duration) {
	t.Helper()
	expired := time.NewTimer(max(0, time.Until(admittedAt.Add(lifetime+35*time.Millisecond))))
	defer expired.Stop()
	select {
	case <-expired.C:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}

func TestDNSResolverManualTTLUsesShortestAnswerAndMaximumCeiling(t *testing.T) {
	for _, test := range []struct {
		name      string
		maxTTL    time.Duration
		firstTTL  uint32
		secondTTL uint32
		lifetime  time.Duration
	}{
		{name: "shortest answer TTL", maxTTL: 5 * time.Second, firstTTL: 3, secondTTL: 1, lifetime: time.Second},
		{name: "configured TTL ceiling", maxTTL: 115 * time.Millisecond, firstTTL: 5, secondTTL: 4, lifetime: 115 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newResolverPeer(t)
			settings := resolverSettings(peer)
			settings.MaxTTL = test.maxTTL
			r := newResolverTest(t, settings)
			const name = "ttl.example.test"
			packet := resolverManualPacket(t, name, 0x8180, []resolverAnswer{
				resolverManualAddress(name, "192.0.2.4", test.firstTTL),
				resolverManualAddress(name, "192.0.2.3", test.secondTTL),
			}, []resolverAnswer{resolverManualAddress("additional.example.test", "192.0.2.6", 0)})
			if err := r.Insert(packet, false); err != nil {
				t.Fatal(err)
			}
			admittedAt := time.Now()
			resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.4")
			resolverWaitExpiry(t, admittedAt, test.lifetime)
			_, events := resolverPending(t, r, name, dns.TypeA)
			wire := peer.receive(t, name, dns.TypeA)
			peer.answer(t, wire, 0x8180, 15, "192.0.2.7")
			resolverRequireAddress(t, resolverAwait(t, events), "192.0.2.7")
		})
	}
}

func TestDNSResolverNetworkCacheCompletesInlineAndExpiresNegativeAndEmpty(t *testing.T) {
	peer := newResolverPeer(t)
	settings := resolverSettings(peer)
	settings.MaxTTL = 2 * time.Second
	settings.NegativeTTL = 115 * time.Millisecond
	r := newResolverTest(t, settings)

	_, events := resolverPending(t, r, "network-positive.test", dns.TypeA)
	wire := peer.receive(t, "network-positive.test", dns.TypeA)
	peer.answer(t, wire, 0x8180, 60, "192.0.2.30")
	resolverRequireAddress(t, resolverAwait(t, events), "192.0.2.30")
	resolverRequireAddress(t, resolverInline(t, r, "NETWORK-positive.test", dns.TypeA), "192.0.2.30")
	peer.quiet(t, 15*time.Millisecond)

	for _, test := range []struct {
		name  string
		rcode uint16
		want  error
	}{
		{name: "network-negative.test", rcode: 3, want: dns.ResponseCode(3)},
		{name: "network-empty.test"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, live := resolverPending(t, r, test.name, dns.TypeA)
			request := peer.receive(t, test.name, dns.TypeA)
			peer.answer(t, request, 0x8180|test.rcode, 0, "")
			initial := resolverAwait(t, live)
			admittedAt := time.Now()
			hit := resolverInline(t, r, test.name, dns.TypeA)
			for _, got := range []dns.QueryResult{initial, hit} {
				if !errors.Is(got.Err, test.want) || got.Packet == nil || got.Packet.Flags&15 != test.rcode || len(got.Packet.Answers) != 0 {
					t.Fatalf("negative lifetime outcome = %+v, want RCODE %d and %v", got, test.rcode, test.want)
				}
			}
			peer.quiet(t, 15*time.Millisecond)
			resolverWaitExpiry(t, admittedAt, settings.NegativeTTL)
			_, miss := resolverPending(t, r, test.name, dns.TypeA)
			refreshed := peer.receive(t, test.name, dns.TypeA)
			peer.answer(t, refreshed, 0x8180, 60, "192.0.2.32")
			resolverRequireAddress(t, resolverAwait(t, miss), "192.0.2.32")
		})
	}
}

func TestDNSResolverZeroMaximumDisablesManualAndNetworkCache(t *testing.T) {
	peer := newResolverPeer(t)
	settings := resolverSettings(peer)
	settings.MaxTTL = 0
	r := newResolverTest(t, settings)
	const manualName = "manual-cache-disabled.test"
	manual := resolverManualPacket(t, manualName, 0x8180, []resolverAnswer{resolverManualAddress(manualName, "192.0.2.3", 60)}, nil)
	for _, permanent := range []bool{false, true} {
		if err := r.Insert(manual, permanent); err != nil {
			t.Fatal(err)
		}
	}
	for i, test := range []struct {
		name    string
		flags   uint16
		address string
	}{
		{name: "positive-cache-disabled.test", flags: 0x8180, address: "192.0.2.9"},
		{name: "negative-cache-disabled.test", flags: 0x8183},
		{name: manualName, flags: 0x8180, address: "192.0.2.10"},
		{name: "positive-cache-disabled.test", flags: 0x8180, address: "192.0.2.11"},
		{name: "negative-cache-disabled.test", flags: 0x8180, address: "192.0.2.12"},
	} {
		_, events := resolverPending(t, r, test.name, dns.TypeA)
		wire := peer.receive(t, test.name, dns.TypeA)
		peer.answer(t, wire, test.flags, 60, test.address)
		got := resolverAwait(t, events)
		if test.address == "" {
			if !errors.Is(got.Err, dns.ResponseCode(3)) || got.Packet == nil {
				t.Fatalf("uncached NXDOMAIN query %d = %+v", i, got)
			}
		} else {
			resolverRequireAddress(t, got, test.address)
		}
		if r.Count() != 0 {
			t.Fatal("disabled DNS cache stored a packet")
		}
	}
}

func TestDNSResolverSharedSubscribersCancelAndReceiveIndependentResults(t *testing.T) {
	peer := newResolverPeer(t)
	settings := resolverSettings(peer)
	r := newResolverTest(t, settings)
	const name = "shared.example.test"
	canceled, canceledEvents := resolverPending(t, r, name, dns.TypeA)
	first, firstEvents := resolverPending(t, r, "Shared.EXAMPLE.test", dns.TypeA)
	second, secondEvents := resolverPending(t, r, name, dns.TypeA)
	if canceled == first || first == second || canceled == second {
		t.Fatal("distinct subscriptions returned a shared cancellation handle")
	}
	wire := peer.receive(t, name, dns.TypeA)
	peer.quiet(t, 20*time.Millisecond)
	if !canceled.Cancel(true) {
		t.Fatal("first explicit cancellation did not claim its subscription")
	}
	select {
	case got := <-canceledEvents:
		if !errors.Is(got.Err, context.Canceled) || got.Packet != nil {
			t.Fatalf("cancellation result = %+v", got)
		}
	default:
		t.Fatal("notifying cancellation returned before invoking the callback")
	}
	if canceled.Cancel(true) {
		t.Fatal("cancellation handle claimed more than one result")
	}
	peer.answer(t, wire, 0x8180, 60, "192.0.2.55")
	one, two := resolverAwait(t, firstEvents), resolverAwait(t, secondEvents)
	resolverRequireAddress(t, one, "192.0.2.55")
	resolverRequireAddress(t, two, "192.0.2.55")
	one.Packet.Answers[0].Address = netip.MustParseAddr("203.0.113.56")
	resolverRequireAddress(t, two, "192.0.2.55")
	resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.55")
	if first.Cancel(true) || second.Cancel(true) {
		t.Fatal("completed subscription can still be canceled")
	}
	resolverNoResult(t, canceledEvents)
	resolverNoResult(t, firstEvents)
	resolverNoResult(t, secondEvents)
	peer.quiet(t, 20*time.Millisecond)
}

func TestDNSResolverSilentCancellationAllowsImmediateReplacementAndKeepsKeysScoped(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	const name = "replacement.example.test"
	old, oldEvents := resolverPending(t, r, name, dns.TypeA)
	exchange := peer.receive(t, name, dns.TypeA)
	if !old.Cancel(false) {
		t.Fatal("silent cancellation did not retire the first subscriber")
	}
	replacement, events := resolverPending(t, r, "REPLACEMENT.example.test", dns.TypeA)
	if replacement == old {
		t.Fatal("joining the pending exchange reused the retired subscription handle")
	}
	peer.quiet(t, 20*time.Millisecond)
	_, ipv6 := resolverPending(t, r, name, dns.TypeAAAA)
	ipv6Wire := peer.receive(t, name, dns.TypeAAAA)
	_, dotted := resolverPending(t, r, name+".", dns.TypeA)
	dottedWire := peer.receive(t, name+".", dns.TypeA)
	if dottedWire.source == exchange.source && dottedWire.query.ID == exchange.query.ID {
		t.Fatal("dotted request joined a pending exchange for an undotted name")
	}

	peer.answer(t, dottedWire, 0x8180, 60, "192.0.2.62")
	resolverRequireAddress(t, resolverAwait(t, dotted), "192.0.2.62")
	peer.answer(t, ipv6Wire, 0x8180, 60, "2001:db8::63")
	resolverRequireAddress(t, resolverAwait(t, ipv6), "2001:db8::63")
	peer.answer(t, exchange, 0x8180, 60, "192.0.2.61")
	resolverRequireAddress(t, resolverAwait(t, events), "192.0.2.61")
	resolverRequireAddress(t, resolverInline(t, r, name+".", dns.TypeA), "192.0.2.62")
	resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.61")
	resolverNoResult(t, oldEvents)
	resolverNoResult(t, events)
}

func TestDNSResolverContextCancellationOnlySettlesItsOwnSubscription(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	const name = "context.example.test"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events := make(chan dns.QueryResult, 4)
	ctxHandle, err := r.Submit(ctx, name, dns.TypeA, func(result dns.QueryResult) { events <- result })
	if ctxHandle == nil || err != nil {
		t.Fatalf("pending context submission = %t, %v", ctxHandle != nil, err)
	}
	survivor, survived := resolverPending(t, r, name, dns.TypeA)
	if survivor == ctxHandle {
		t.Fatal("context-dependent subscriber reused another handle")
	}
	wire := peer.receive(t, name, dns.TypeA)
	cancel()
	if got := resolverAwait(t, events); !errors.Is(got.Err, context.Canceled) || got.Packet != nil {
		t.Fatalf("context-canceled result = %+v", got)
	}
	peer.answer(t, wire, 0x8180, 60, "192.0.2.24")
	resolverRequireAddress(t, resolverAwait(t, survived), "192.0.2.24")
	if ctxHandle.Cancel(true) || survivor.Cancel(true) {
		t.Fatal("a completed subscription remained cancellable")
	}
	resolverNoResult(t, events)
	resolverNoResult(t, survived)
}

func TestDNSResolverClearAndResetRetainOnlyTheirApprovedCacheEntries(t *testing.T) {
	r := newResolverTest(t, resolverSettings())
	const finite, permanent, negative = "finite.test", "permanent.test", "negative.test"
	for _, test := range []struct {
		packet    *dns.Packet
		permanent bool
	}{
		{resolverManualPacket(t, finite, 0x8180, []resolverAnswer{resolverManualAddress(finite, "192.0.2.81", 90)}, nil), false},
		{resolverManualPacket(t, permanent, 0x8180, []resolverAnswer{resolverManualAddress(permanent, "192.0.2.82", 0)}, nil), true},
		{resolverManualPacket(t, negative, 0x8183, nil, nil), false},
	} {
		if err := r.Insert(test.packet, test.permanent); err != nil {
			t.Fatal(err)
		}
	}
	if count := r.Count(); count != 3 {
		t.Fatalf("seeded cache count = %d, want three", count)
	}
	r.ResetServers()
	resolverRequireAddress(t, resolverInline(t, r, finite, dns.TypeA), "192.0.2.81")
	resolverRequireAddress(t, resolverInline(t, r, permanent, dns.TypeA), "192.0.2.82")
	resolverUnavailable(t, r, negative, dns.TypeA, dns.ErrNoServers)
	if count := r.Count(); count != 2 {
		t.Fatalf("reset cache count = %d, want two", count)
	}
	r.ClearCache()
	resolverRequireAddress(t, resolverInline(t, r, permanent, dns.TypeA), "192.0.2.82")
	resolverUnavailable(t, r, finite, dns.TypeA, dns.ErrNoServers)
	if count := r.Count(); count != 1 {
		t.Fatalf("clear cache count = %d, want one", count)
	}
}

func TestDNSResolverHaltsOldSharingAndCacheGenerationsAfterClearOrReset(t *testing.T) {
	for _, test := range []struct {
		name  string
		fence func(*dns.Resolver)
	}{
		{"clear", (*dns.Resolver).ClearCache},
		{"reset", (*dns.Resolver).ResetServers},
	} {
		for _, deliverOldFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/old-first-%t", test.name, deliverOldFirst), func(t *testing.T) {
				peer := newResolverPeer(t)
				r := newResolverTest(t, resolverSettings(peer))
				const name = "generation.test"
				old, oldEvents := resolverPending(t, r, name, dns.TypeA)
				earlier := peer.receive(t, name, dns.TypeA)
				test.fence(r)
				if deliverOldFirst {
					peer.answer(t, earlier, 0x8180, 60, "192.0.2.66")
					resolverRequireAddress(t, resolverAwait(t, oldEvents), "192.0.2.66")
					if r.Count() != 0 {
						t.Fatal("old result populated a new cache generation")
					}
				}
				fresh, freshEvents := resolverPending(t, r, name, dns.TypeA)
				current := peer.receive(t, name, dns.TypeA)
				if !deliverOldFirst && current.source == earlier.source && current.query.ID == earlier.query.ID {
					t.Fatal("new query reused an old in-flight wire exchange")
				}
				peer.answer(t, current, 0x8180, 60, "192.0.2.67")
				resolverRequireAddress(t, resolverAwait(t, freshEvents), "192.0.2.67")
				if !deliverOldFirst {
					peer.answer(t, earlier, 0x8180, 60, "192.0.2.66")
					resolverRequireAddress(t, resolverAwait(t, oldEvents), "192.0.2.66")
				}
				resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.67")
				if r.Count() != 1 || old.Cancel(true) || fresh.Cancel(true) {
					t.Fatal("old or current settlement left an extra cache entry or live handle")
				}
				peer.quiet(t, 20*time.Millisecond)
				resolverNoResult(t, oldEvents)
				resolverNoResult(t, freshEvents)
			})
		}
	}
}

func TestDNSResolverOldProbeDoesNotSelectPeerAfterClearOrReset(t *testing.T) {
	for _, test := range []struct {
		name  string
		fence func(*dns.Resolver)
	}{
		{"clear", (*dns.Resolver).ClearCache},
		{"reset", (*dns.Resolver).ResetServers},
	} {
		t.Run(test.name, func(t *testing.T) {
			first, second := newResolverPeer(t), newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(first, second))
			const oldName, currentName = "old-probe.test", "current-probe.test"
			_, oldEvents := resolverPending(t, r, oldName, dns.TypeA)
			oldFirst := first.receive(t, oldName, dns.TypeA)
			oldSecond := second.receive(t, oldName, dns.TypeA)
			test.fence(r)
			first.answer(t, oldFirst, 0x8180, 60, "192.0.2.80")
			resolverRequireAddress(t, resolverAwait(t, oldEvents), "192.0.2.80")
			second.answer(t, oldSecond, 0x8180, 60, "192.0.2.81")
			_, current := resolverPending(t, r, currentName, dns.TypeA)
			a := first.receive(t, currentName, dns.TypeA)
			b := second.receive(t, currentName, dns.TypeA)
			second.answer(t, b, 0x8180, 60, "192.0.2.83")
			resolverRequireAddress(t, resolverAwait(t, current), "192.0.2.83")
			first.answer(t, a, 0x8180, 60, "192.0.2.82")
			resolverNoResult(t, oldEvents)
			resolverNoResult(t, current)
		})
	}
}

func TestDNSResolverCloseSettlesRemainingHandlesAndRejectsReentrantSubmit(t *testing.T) {
	for _, notify := range []bool{false, true} {
		t.Run(fmt.Sprintf("notify-%t", notify), func(t *testing.T) {
			peer := newResolverPeer(t)
			r := newResolverTest(t, resolverSettings(peer))
			const name = "during-close.test"
			type notified struct {
				result dns.QueryResult
				nested *dns.Query
				err    error
			}
			callbacks := make(chan notified, 4)
			nestedCallbacks := make(chan dns.QueryResult, 4)
			first, err := r.Submit(t.Context(), name, dns.TypeA, func(result dns.QueryResult) {
				nested, err := r.Submit(context.Background(), "submit-from-close.test", dns.TypeA, func(got dns.QueryResult) { nestedCallbacks <- got })
				callbacks <- notified{result: result, nested: nested, err: err}
			})
			if first == nil || err != nil {
				t.Fatalf("initial handle=%t error=%v", first != nil, err)
			}
			second, events := resolverPending(t, r, name, dns.TypeA)
			peer.receive(t, name, dns.TypeA)
			closeResolver := r.Close
			if notify {
				closeResolver = r.CloseWithNotification
			}
			if err := closeResolver(); err != nil {
				t.Fatal(err)
			}
			if notify {
				select {
				case got := <-callbacks:
					if !errors.Is(got.result.Err, context.Canceled) || got.result.Packet != nil ||
						got.nested != nil || !errors.Is(got.err, dns.ErrResolverClosed) {
						t.Fatalf("first close notification or reentrant submission = %+v", got)
					}
				default:
					t.Fatal("notifying close returned before delivering first notification")
				}
				select {
				case got := <-events:
					if !errors.Is(got.Err, context.Canceled) || got.Packet != nil {
						t.Fatalf("second close notification = %+v", got)
					}
				default:
					t.Fatal("notifying close returned before delivering second notification")
				}
			}
			if first.Cancel(true) || second.Cancel(true) {
				t.Fatal("closing the resolver did not invalidate its handles")
			}
			resolverUnavailable(t, r, name, dns.TypeA, dns.ErrResolverClosed)
			if err := r.CloseWithNotification(); err != nil {
				t.Fatal(err)
			}
			resolverNoResult(t, callbacks)
			resolverNoResult(t, events)
			resolverNoResult(t, nestedCallbacks)
		})
	}
}

func TestDNSResolverBoundsSubscribersAndRecoversAdmissionAfterCancellation(t *testing.T) {
	peer := newResolverPeer(t)
	settings := resolverSettings(peer)
	settings.RetryDelay = 5 * time.Second
	r := newResolverTest(t, settings)
	const name = "bounded-subscribers.test"
	var notifications atomic.Int32
	var handles []*dns.Query
	for range 1024 {
		q, err := r.Submit(t.Context(), name, dns.TypeA, func(dns.QueryResult) { notifications.Add(1) })
		if errors.Is(err, dns.ErrResolverLimit) {
			if q != nil {
				t.Fatal("admission refusal exposed a live subscription")
			}
			break
		}
		if err != nil || q == nil {
			t.Fatalf("unexpected subscription refusal after %d handles: %v", len(handles), err)
		}
		handles = append(handles, q)
	}
	if len(handles) == 0 || len(handles) == 1024 {
		t.Fatalf("shared subscriber admission was not bounded: %d accepted", len(handles))
	}
	peer.receive(t, name, dns.TypeA)
	peer.quiet(t, 20*time.Millisecond)
	if !handles[0].Cancel(false) {
		t.Fatal("could not retire one of the reservations")
	}
	replacement, _ := resolverPending(t, r, name, dns.TypeA)
	if !replacement.Cancel(false) {
		t.Fatal("released subscriber capacity did not accept a replacement")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if got := notifications.Load(); got != 0 {
		t.Fatalf("silent cancellation, admission refusal or close invoked %d callbacks", got)
	}
}

func TestDNSResolverChangingPeersKeepsAcceptedWorkOnItsOwnNetworkSnapshot(t *testing.T) {
	earlier, current := newResolverPeer(t), newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(earlier))
	const name = "peer-reconfiguration.test"
	_, oldEvents := resolverPending(t, r, name, dns.TypeA)
	old := earlier.receive(t, name, dns.TypeA)
	settings := r.Settings()
	settings.Servers = []netip.AddrPort{current.addr}
	if err := r.SetSettings(settings); err != nil {
		t.Fatal(err)
	}
	_, freshEvents := resolverPending(t, r, name, dns.TypeA)
	fresh := current.receive(t, name, dns.TypeA)
	current.answer(t, fresh, 0x8180, 60, "192.0.2.41")
	resolverRequireAddress(t, resolverAwait(t, freshEvents), "192.0.2.41")
	earlier.answer(t, old, 0x8180, 60, "192.0.2.40")
	resolverRequireAddress(t, resolverAwait(t, oldEvents), "192.0.2.40")
	resolverRequireAddress(t, resolverInline(t, r, name, dns.TypeA), "192.0.2.41")
	resolverNoResult(t, oldEvents)
	resolverNoResult(t, freshEvents)
}

func TestDNSResolverNetworkProgressContinuesWhileAnotherCallbackIsRunning(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	started := make(chan dns.QueryResult, 1)
	release := make(chan struct{})
	defer close(release)
	const delayed, prompt = "callback-in-progress.test", "separate-work.test"
	query, err := r.Submit(t.Context(), delayed, dns.TypeA, func(result dns.QueryResult) {
		started <- result
		<-release
	})
	if query == nil || err != nil {
		t.Fatalf("submit callback fixture: handle=%t error=%v", query != nil, err)
	}
	wire := peer.receive(t, delayed, dns.TypeA)
	peer.answer(t, wire, 0x8180, 60, "192.0.2.31")
	resolverRequireAddress(t, resolverAwait(t, started), "192.0.2.31")
	_, other := resolverPending(t, r, prompt, dns.TypeA)
	next := peer.receive(t, prompt, dns.TypeA)
	peer.answer(t, next, 0x8180, 60, "192.0.2.32")
	resolverRequireAddress(t, resolverAwait(t, other), "192.0.2.32")
}

func TestDNSResolverSharesEquivalentEscapedPendingNames(t *testing.T) {
	peer := newResolverPeer(t)
	r := newResolverTest(t, resolverSettings(peer))
	first, one := resolverPending(t, r, `\065.test`, dns.TypeA)
	wire := peer.receive(t, "A.test", dns.TypeA)
	second, two := resolverPending(t, r, "a.TEST", dns.TypeA)
	if first == second {
		t.Fatal("two equivalent query names shared a subscription handle")
	}
	peer.quiet(t, 25*time.Millisecond)
	peer.answer(t, wire, 0x8180, 60, "192.0.2.65")
	resolverRequireAddress(t, resolverAwait(t, one), "192.0.2.65")
	resolverRequireAddress(t, resolverAwait(t, two), "192.0.2.65")
	resolverRequireAddress(t, resolverInline(t, r, `\097.TEST`, dns.TypeA), "192.0.2.65")
	peer.quiet(t, 25*time.Millisecond)
	resolverNoResult(t, one)
	resolverNoResult(t, two)
}

func TestDNSResolverManualCacheCanonicalizesEscapesWithoutLosingFinalDot(t *testing.T) {
	r := newResolverTest(t, resolverSettings())
	insert := func(labels []string, name, address string) {
		t.Helper()
		encodedName := dnsWireName(labels...)
		wire := dnsWireQuestion(dnsWireHeader(42, 0x8180, 1, 1, 0, 0), encodedName, 1, 1)
		wire = dnsWireRecord(wire, dnsWirePointer(12), 1, 1, 60, netip.MustParseAddr(address).AsSlice())
		packet := dnsPacket(t, wire)
		if got := packet.Answers[0].Name; got != name {
			t.Fatalf("fixture decoded name %q, want %q", got, name)
		}
		if err := r.Insert(packet, true); err != nil {
			t.Fatal(err)
		}
	}

	insert([]string{"a.b", "test"}, `a\046b.test`, "192.0.2.46")
	for _, spelling := range []string{`a\046b.test`, `a\.b.test`, `A\.B.TEST`} {
		resolverRequireAddress(t, resolverInline(t, r, spelling, dns.TypeA), "192.0.2.46")
	}
	resolverUnavailable(t, r, "a.b.test", dns.TypeA, dns.ErrNoServers)
	resolverUnavailable(t, r, `a\.b.test.`, dns.TypeA, dns.ErrNoServers)

	insert([]string{"Tail."}, `Tail\046`, "192.0.2.47")
	for _, spelling := range []string{`TAIL\046`, `tail\.`} {
		resolverRequireAddress(t, resolverInline(t, r, spelling, dns.TypeA), "192.0.2.47")
	}
	resolverUnavailable(t, r, "Tail.", dns.TypeA, dns.ErrNoServers)
	resolverUnavailable(t, r, `tail\..`, dns.TypeA, dns.ErrNoServers)
	if got := r.Count(); got != 2 {
		t.Fatalf("spelling variants changed the cache entry count to %d", got)
	}
}
