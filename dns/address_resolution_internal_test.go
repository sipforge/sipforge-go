package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestResolveAddressFamilyCacheUsesSubmittedOwner(t *testing.T) {
	r, err := NewResolver(ResolverConfig{Settings: DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	addr := netip.MustParseAddr("2001:db8::10")
	packet := &Packet{
		Flags:     FlagResponse,
		Questions: []Question{{Name: "different.example.test", Type: TypeA, Class: ClassIN}},
		Answers:   []Record{{Name: "Edge.example.test", Type: TypeAAAA, Class: ClassIN, Address: addr}},
	}
	if err := r.Insert(packet, true); err != nil {
		t.Fatal(err)
	}
	packet.Answers[0].Address = netip.Addr{}
	for range 2 {
		calls := 0
		err := r.ResolveAddressFamily(t.Context(), `\069dge.EXAMPLE.test`, ServiceIPv6, func(addrs []netip.Addr, err error) {
			calls++
			if err != nil || !slices.Equal(addrs, []netip.Addr{addr}) {
				t.Errorf("cached addresses = %v, %v", addrs, err)
				return
			}
			addrs[0] = netip.Addr{}
		})
		if err != nil || calls != 1 {
			t.Fatalf("cached submission = %v, got %d inline callbacks", err, calls)
		}
	}
}

func TestResolveAddressFamilySubmissionRejectsWithoutCallback(t *testing.T) {
	r, err := NewResolver(ResolverConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		label  string
		ctx    context.Context
		name   string
		family ServiceFamily
		want   error
	}{
		{"dual-stack", t.Context(), "lookup.test", ServiceDualStack, nil},
		{"invalid-family", t.Context(), "lookup.test", ServiceFamily(255), nil},
		{"invalid-name", t.Context(), "lookup..test", ServiceIPv4, ErrInvalidName},
		{"no-servers", t.Context(), "lookup.test", ServiceIPv4, ErrNoServers},
		{"canceled", canceled, "lookup.test", ServiceIPv6, context.Canceled},
	} {
		t.Run(test.label, func(t *testing.T) {
			err := r.ResolveAddressFamily(test.ctx, test.name, test.family, func([]netip.Addr, error) {
				t.Error("rejected query ran its callback")
			})
			if err == nil || test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("submission error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestResolveAddressFamilyColdKeepsTypedDNSOutcomes(t *testing.T) {
	const name = "lookup.test"
	aliasName := []byte("\x04edge\x06lookup\x04test\x00")
	questionPointer := []byte{0xc0, packetHeaderSize}
	addr := netip.MustParseAddr("2001:db8::7")
	v6 := addr.As16()
	v4 := [4]byte{192, 0, 2, 7}
	aliasAnswers := appendAddressResolutionRecord(nil, questionPointer, TypeCNAME, aliasName)
	aliasAnswers = appendAddressResolutionRecord(aliasAnswers, aliasName, TypeAAAA, v6[:])
	ipv4Answer := appendAddressResolutionRecord(nil, questionPointer, TypeA, v4[:])
	const largeCount = 65
	var largeAnswers []byte
	largeAddrs := make([]netip.Addr, largeCount)
	for i := range largeAddrs {
		v6[15] = byte(i + 1)
		largeAddrs[i] = netip.AddrFrom16(v6)
		largeAnswers = appendAddressResolutionRecord(largeAnswers, questionPointer, TypeAAAA, v6[:])
	}
	invalidSuffix := appendAddressResolutionRecord(slices.Clone(largeAnswers), aliasName, TypeAAAA, v6[:])
	for _, test := range []struct {
		label   string
		flags   uint16
		records uint16
		answers []byte
		want    []netip.Addr
		wantErr error
	}{
		{"alias", 0, 2, aliasAnswers, []netip.Addr{addr}, nil},
		{"name-error", uint16(RCodeNameError), 0, nil, nil, RCodeNameError},
		{"truncated", FlagTruncated, 0, nil, nil, ErrTruncatedResponse},
		{"empty", 0, 0, nil, nil, ErrNoAnswer},
		{"wrong-family", 0, 1, ipv4Answer, nil, ErrInvalidAnswer},
		{"65-valid-addresses", 0, largeCount, largeAnswers, largeAddrs, nil},
		{"invalid-owner-after-65-valid-addresses", 0, largeCount + 1, invalidSuffix, nil, ErrInvalidAnswer},
	} {
		t.Run(test.label, func(t *testing.T) {
			peer := exchangeTestPeer(t)
			settings := DefaultSettings()
			settings.Servers = []netip.AddrPort{peer.LocalAddr().(*net.UDPAddr).AddrPort()}
			settings.RetryDelay = time.Minute
			r, err := NewResolver(ResolverConfig{Settings: settings})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Close() })
			type completion struct {
				addrs []netip.Addr
				err   error
			}
			done := make(chan completion, 2)
			if err := r.ResolveAddressFamily(t.Context(), name, ServiceIPv6, func(addrs []netip.Addr, err error) {
				done <- completion{addrs, err}
			}); err != nil {
				t.Fatal(err)
			}
			if err := peer.SetReadDeadline(time.Now().Add(exchangeTestWait)); err != nil {
				t.Fatal(err)
			}
			var wire [512]byte
			n, source, err := peer.ReadFromUDPAddrPort(wire[:])
			if err != nil {
				t.Fatal(err)
			}
			query, err := ParsePacket(wire[:n])
			wantQuestion := []Question{{Name: name, Type: TypeAAAA, Class: ClassIN}}
			if err != nil || !slices.Equal(query.Questions, wantQuestion) || len(done) != 0 {
				t.Fatalf("cold query = %+v, %v with %d premature completions", query, err, len(done))
			}
			binary.BigEndian.PutUint16(wire[6:8], test.records)
			sendExchangeTestReply(t, peer, source, append(wire[:n], test.answers...), test.flags)
			got := waitExchangeTest(t, done)
			if !errors.Is(got.err, test.wantErr) || !slices.Equal(got.addrs, test.want) || (got.addrs == nil) != (test.want == nil) {
				t.Fatalf("addresses = %v, %v, want %v, %v", got.addrs, got.err, test.want, test.wantErr)
			}
			if err := r.CloseWithNotification(); err != nil || len(done) != 0 {
				t.Fatalf("close returned %v with %d duplicate completions", err, len(done))
			}
		})
	}
}

func appendAddressResolutionRecord(packet, owner []byte, typ Type, data []byte) []byte {
	packet = append(packet, owner...)
	packet = binary.BigEndian.AppendUint16(packet, uint16(typ))
	packet = binary.BigEndian.AppendUint16(packet, uint16(ClassIN))
	packet = binary.BigEndian.AppendUint32(packet, 60)
	packet = binary.BigEndian.AppendUint16(packet, uint16(len(data)))
	return append(packet, data...)
}

func TestResolveServiceDistinguishesReferralFromEmptyAnswer(t *testing.T) {
	const prefix, domain = "_sip._udp.", "lookup.test"
	for _, test := range []struct {
		name        string
		authorities []Record
		want        error
	}{
		{"empty", nil, ErrNoService},
		{"referral", []Record{{Name: "test", Type: TypeNS, Class: ClassIN, Target: "ns.test"}}, ErrServiceReferral},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := NewResolver(ResolverConfig{Settings: DefaultSettings()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Close() })
			packet := &Packet{
				Flags:       FlagResponse,
				Questions:   []Question{{Name: prefix + domain, Type: TypeSRV, Class: ClassIN}},
				Authorities: test.authorities,
			}
			if err := r.Insert(packet, true); err != nil {
				t.Fatal(err)
			}
			calls := 0
			q, err := r.ResolveService(t.Context(), prefix, domain, 5060, ServiceOptions{Fallback: ServiceFallbackNone}, func(result ServiceResult) {
				calls++
				if result.Endpoints != nil || result.Err != test.want || !errors.Is(result.Err, ErrNoService) { //nolint:errorlint // The referral and the empty answer return distinct sentinels.
					t.Errorf("service result = %+v, want %v", result, test.want)
				}
			})
			if err != nil || q != nil || calls != 1 {
				t.Fatalf("cached service admission = %v, %v with %d inline completions", q, err, calls)
			}
		})
	}
}
