package dns_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/dns"
)

func dnsWireHeader(id, flags, questions, answers, authorities, additionals uint16) []byte {
	var wire []byte
	for _, field := range []uint16{id, flags, questions, answers, authorities, additionals} {
		wire = binary.BigEndian.AppendUint16(wire, field)
	}
	return wire
}

// These fixtures are independently encoded from the DNS wire field sizes.
func dnsWireName(labels ...string) []byte {
	var wire []byte
	for _, label := range labels {
		wire = append(wire, byte(len(label)))
		wire = append(wire, label...)
	}
	return append(wire, 0)
}

func dnsWirePointer(offset int) []byte {
	return []byte{0xc0 | byte(offset>>8), byte(offset)}
}

func dnsWireQuestion(wire, name []byte, typ, class uint16) []byte {
	wire = append(wire, name...)
	wire = binary.BigEndian.AppendUint16(wire, typ)
	return binary.BigEndian.AppendUint16(wire, class)
}

func dnsWireRecord(wire, name []byte, typ, class uint16, ttl uint32, data []byte) []byte {
	wire = append(wire, name...)
	wire = binary.BigEndian.AppendUint16(wire, typ)
	wire = binary.BigEndian.AppendUint16(wire, class)
	wire = binary.BigEndian.AppendUint32(wire, ttl)
	wire = binary.BigEndian.AppendUint16(wire, uint16(len(data)))
	return append(wire, data...)
}

func dnsPacket(t *testing.T, wire []byte) *dns.Packet {
	t.Helper()
	p, err := dns.ParsePacket(wire)
	if err != nil || p == nil {
		t.Fatalf("parse complete packet of %d octets: %v", len(wire), err)
	}
	return p
}

func TestDNSQueryExactWireCountAndCapacity(t *testing.T) {
	for _, test := range []struct {
		name   string
		typ    dns.Type
		labels []byte
	}{
		{"Example.test", dns.TypeA, []byte("\x07Example\x04test\x00")},
		{"Example.test.", dns.TypeA, []byte("\x07Example\x04test\x00")},
		{"Example.test", dns.TypeAAAA, []byte("\x07Example\x04test\x00")},
		{"Example.test", dns.Type(257), []byte("\x07Example\x04test\x00")},
		{"_sip._udp.Example.test", dns.TypeSRV, []byte("\x04_sip\x04_udp\x07Example\x04test\x00")},
	} {
		label := fmt.Sprintf("%s/type-%d", test.name, test.typ)
		t.Run(label, func(t *testing.T) {
			want := append([]byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00"), test.labels...)
			want = binary.BigEndian.AppendUint16(want, uint16(test.typ))
			want = append(want, 0, 1)
			dst := bytes.Repeat([]byte{0xa5}, len(want)+8)
			if n, err := dns.WriteQuery(dst[:len(want)], 0x1234, test.name, test.typ); err != nil ||
				n != len(want) || !bytes.Equal(dst[:n], want) {
				t.Fatalf("exact output length = %d, bytes = %x, error = %v, want %x", n, dst, err, want)
			}
			if !bytes.Equal(dst[len(want):], bytes.Repeat([]byte{0xa5}, 8)) {
				t.Fatal("query writer changed octets past the declared destination")
			}
			snapshot := bytes.Clone(dst)
			if n, err := dns.WriteQuery(dst[:len(want)-1], 0xffff, test.name, test.typ); !errors.Is(err, io.ErrShortBuffer) || n != 0 {
				t.Fatalf("one-short wire capacity returned %d, %v", n, err)
			}
			if !bytes.Equal(dst, snapshot) {
				t.Fatal("short output buffer was modified")
			}
		})
	}
}

func TestDNSNameSizeAndLabelBounds(t *testing.T) {
	maxLabels := []string{strings.Repeat("a", 63), strings.Repeat("b", 63), strings.Repeat("c", 63), strings.Repeat("d", 61)}
	atLimit := strings.Join(maxLabels, ".")
	var dst [12 + 255 + 4]byte
	n, err := dns.WriteQuery(dst[:], 9, atLimit, dns.TypeA)
	if err != nil || n != len(dst) {
		t.Fatalf("exact 255-octet encoded name: wrote %d, error %v", n, err)
	}
	p := dnsPacket(t, dst[:])
	if p.Questions[0].Name != atLimit {
		t.Fatal("255-octet encoded name did not round-trip")
	}

	for _, name := range []string{"..", "name..test", ".name", "name.test..", strings.Repeat("x", 64) + ".test", atLimit + "d"} {
		before := bytes.Clone(dst[:])
		if n, err := dns.WriteQuery(dst[:], 11, name, dns.TypeA); n != 0 || !errors.Is(err, dns.ErrInvalidName) {
			t.Fatalf("invalid query name %q: wrote %d, error %v", name, n, err)
		}
		if !bytes.Equal(dst[:], before) {
			t.Fatal("invalid query name changed destination")
		}
	}
	// The question uses the full valid name. The answer owner adds
	// a label before the pointer, exceeding the expanded name limit.
	tooLong := dnsWireQuestion(dnsWireHeader(9, 0x8180, 1, 1, 0, 0), dnsWireName(maxLabels...), 1, 1)
	tooLong = dnsWireRecord(tooLong, append([]byte{1, 'z'}, dnsWirePointer(12)...), 1, 1, 60, []byte{192, 0, 2, 8})
	if parsed, err := dns.ParsePacket(tooLong); parsed != nil || !errors.Is(err, dns.ErrInvalidPacket) {
		t.Fatalf("oversized expanded name decoded = %v, error %v", parsed != nil, err)
	}
}

func dnsAllSectionsFixture() []byte {
	wire := dnsWireQuestion(dnsWireHeader(0xcafe, 0x85b0, 1, 4, 1, 2), dnsWireName("Example", "test"), 28, 1)
	hostAt := len(wire)
	wire = dnsWireRecord(wire, []byte("\x04Host\xc0\x0c"), 1, 1, 70, []byte{192, 0, 2, 7})
	wire = dnsWireRecord(wire, dnsWirePointer(12), 5, 1, 300, dnsWirePointer(hostAt))
	wire = dnsWireRecord(wire, dnsWirePointer(12), 65400, 1, 123, []byte{0, 0xc0, 0xff})
	ipv6 := netip.MustParseAddr("2001:db8::7").As16()
	wire = dnsWireRecord(wire, dnsWirePointer(hostAt), 28, 1, 0xffffffff, ipv6[:])
	wire = dnsWireRecord(wire, dnsWirePointer(12), 2, 1, 60, []byte("\x02Ns\xc0\x0c"))
	wire = dnsWireRecord(wire, dnsWireName("7", "2", "0", "192", "in-addr", "arpa"), 12, 1, 89, []byte("\x07Reverse\xc0\x0c"))
	return dnsWireRecord(wire, dnsWireName("Class", "test"), 1, 3, 5, []byte{0, 4, 0xff})
}

func TestDNSPacketDecodesEnvelopeSectionsAndCountedRecordTypes(t *testing.T) {
	wire := dnsAllSectionsFixture()
	p := dnsPacket(t, wire)
	clear(wire)
	if p.ID != 0xcafe || p.Flags != 0x85b0 || p.Counts() != (dns.SectionCounts{Questions: 1, Answers: 4, Authorities: 1, Additionals: 2}) {
		t.Fatalf("decoded envelope = id %04x flags %04x counts %+v", p.ID, p.Flags, p.Counts())
	}
	if got := p.Questions[0]; got != (dns.Question{Name: "Example.test", Type: dns.TypeAAAA, Class: dns.ClassIN}) {
		t.Fatalf("question = %+v", got)
	}
	want := []dns.Record{
		{Name: "Host.Example.test", Type: dns.TypeA, Class: dns.ClassIN, TTL: 70, RDLength: 4, Address: netip.MustParseAddr("192.0.2.7")},
		{Name: "Example.test", Type: dns.TypeCNAME, Class: dns.ClassIN, TTL: 300, RDLength: 2, Target: "Host.Example.test"},
		{Name: "Example.test", Type: dns.Type(65400), Class: dns.ClassIN, TTL: 123, RDLength: 3, RData: []byte{0, 0xc0, 0xff}},
		{Name: "Host.Example.test", Type: dns.TypeAAAA, Class: dns.ClassIN, TTL: 0xffffffff, RDLength: 16, Address: netip.MustParseAddr("2001:db8::7")},
	}
	if !reflect.DeepEqual(p.Answers, want) {
		t.Fatalf("ordered typed and opaque answers = %+v, want %+v", p.Answers, want)
	}
	wantNS := dns.Record{Name: "Example.test", Type: dns.TypeNS, Class: dns.ClassIN, TTL: 60, RDLength: 5, Target: "Ns.Example.test"}
	if !reflect.DeepEqual(p.Authorities, []dns.Record{wantNS}) {
		t.Fatalf("authorities = %+v", p.Authorities)
	}
	wantAdditional := []dns.Record{
		{Name: "7.2.0.192.in-addr.arpa", Type: dns.TypePTR, Class: dns.ClassIN, TTL: 89, RDLength: 10, Target: "Reverse.Example.test"},
		{Name: "Class.test", Type: dns.TypeA, Class: dns.Class(3), TTL: 5, RDLength: 3, RData: []byte{0, 4, 0xff}},
	}
	if !reflect.DeepEqual(p.Additionals, wantAdditional) {
		t.Fatalf("additional section = %+v", p.Additionals)
	}
}

func TestDNSPacketRootQuestionCompleteNegativeAndTruncatedReplies(t *testing.T) {
	for _, flags := range []uint16{0x8183, 0x8380} {
		wire := dnsWireQuestion(dnsWireHeader(0x9efe, flags, 1, 0, 0, 0), []byte{0}, 16, 3)
		p := dnsPacket(t, wire)
		if p.ID != 0x9efe || p.Flags != flags || p.Counts() != (dns.SectionCounts{Questions: 1}) ||
			p.Questions[0] != (dns.Question{Name: "", Type: dns.Type(16), Class: dns.Class(3)}) {
			t.Fatalf("root DNS packet with flags %x decoded as %+v", flags, p)
		}
	}
}

func TestDNSSRVDataKeepsUnsignedFieldsAndUncompressedTarget(t *testing.T) {
	wire := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 2, 0, 0), dnsWireName("_sip", "_udp", "Example", "test"), 33, 1)
	name := dnsWireName("Sip", "example", "test")
	wire = dnsWireRecord(wire, dnsWirePointer(12), 33, 1, 900, append([]byte{0, 10, 0, 20, 0x13, 0xc4}, name...))
	wire = dnsWireRecord(wire, dnsWirePointer(12), 33, 1, 300, []byte{0xff, 0xff, 0x80, 0x01, 0, 0, 0})
	p := dnsPacket(t, wire)
	want := []dns.Record{
		{Name: "_sip._udp.Example.test", Type: dns.TypeSRV, Class: dns.ClassIN, TTL: 900, RDLength: uint16(6 + len(name)), SRV: dns.SRVData{Priority: 10, Weight: 20, Port: 5060, Target: "Sip.example.test"}},
		{Name: "_sip._udp.Example.test", Type: dns.TypeSRV, Class: dns.ClassIN, TTL: 300, RDLength: 7, SRV: dns.SRVData{Priority: 65535, Weight: 32769, Port: 0, Target: ""}},
	}
	if !reflect.DeepEqual(p.Answers, want) {
		t.Fatalf("decoded SRV records = %+v, want %+v", p.Answers, want)
	}
}

func TestDNSCloneRetainsAllOrSelectedIndependentSections(t *testing.T) {
	p := dnsPacket(t, dnsAllSectionsFixture())
	full := p.Clone(0)
	first := p.Clone(dns.OmitQuestions | dns.OmitAuthorities)
	second := p.Clone(dns.OmitAnswers | dns.OmitAdditionals)
	if !reflect.DeepEqual(full, p) || first.Counts() != (dns.SectionCounts{Answers: 4, Additionals: 2}) ||
		second.Counts() != (dns.SectionCounts{Questions: 1, Authorities: 1}) {
		t.Fatalf("duplicate sections: all %+v, first %+v, second %+v", full.Counts(), first.Counts(), second.Counts())
	}
	for _, copy := range []*dns.Packet{full, first, second} {
		if copy.ID != p.ID || copy.Flags != p.Flags {
			t.Fatal("packet duplication lost flags or identifier")
		}
	}
	if !reflect.DeepEqual(first.Answers, p.Answers) || !reflect.DeepEqual(first.Additionals, p.Additionals) ||
		!reflect.DeepEqual(second.Questions, p.Questions) || !reflect.DeepEqual(second.Authorities, p.Authorities) {
		t.Fatal("copy changed retained section values or order")
	}
	p.Questions[0].Name = "changed"
	p.Answers[0].Name = "changed"
	clear(p.Answers[2].RData)
	p.Authorities[0].Target = "changed"
	clear(p.Additionals[1].RData)
	*p = dns.Packet{}
	if full.Questions[0].Name != "Example.test" || first.Answers[0].Name != "Host.Example.test" ||
		!bytes.Equal(first.Answers[2].RData, []byte{0, 0xc0, 0xff}) ||
		second.Authorities[0].Target != "Ns.Example.test" || !bytes.Equal(first.Additionals[1].RData, []byte{0, 4, 0xff}) {
		t.Fatal("packet duplication aliased released source sections or record data")
	}
	first.Answers[2].RData[0] = 9
	if !bytes.Equal(full.Answers[2].RData, []byte{0, 0xc0, 0xff}) {
		t.Fatal("independent copies shared opaque RDATA")
	}
}

func TestDNSPacketRejectsIncompleteCountedFields(t *testing.T) {
	question := dnsWireQuestion(dnsWireHeader(8, 0x8100, 1, 0, 0, 0), dnsWireName("Example", "test"), 1, 1)
	withAnswer := dnsWireRecord(dnsWireHeader(8, 0x8380, 0, 1, 0, 0), []byte{0}, 1, 1, 30, []byte{192, 0, 2, 9})
	for _, test := range []struct {
		name string
		wire []byte
	}{
		{"empty packet", nil},
		{"eleven-octet header", make([]byte, 11)},
		{"declared question unavailable", dnsWireHeader(8, 0x8100, 1, 0, 0, 0)},
		{"declared answers unavailable", dnsWireHeader(8, 0x8180, 0, 65535, 0, 0)},
		{"partial question", question[:len(question)-1]},
		{"partial resource fields", withAnswer[:17]},
		{"partial counted RDATA with TC set", withAnswer[:len(withAnswer)-1]},
	} {
		t.Run(test.name, func(t *testing.T) {
			if parsed, err := dns.ParsePacket(test.wire); parsed != nil || !errors.Is(err, dns.ErrShortPacket) {
				t.Fatalf("short counted packet decoded = %t, error %v", parsed != nil, err)
			}
		})
	}
}

func TestDNSPacketRejectsInvalidNameAndTypedRDataShapes(t *testing.T) {
	name := dnsWireName("Example", "test")
	oneQuestion := func(labels []byte) []byte {
		return dnsWireQuestion(dnsWireHeader(8, 0x8100, 1, 0, 0, 0), labels, 1, 1)
	}
	withRecord := func(typ uint16, rdata []byte) []byte {
		wire := dnsWireQuestion(dnsWireHeader(8, 0x8180, 1, 1, 0, 0), name, typ, 1)
		return dnsWireRecord(wire, dnsWirePointer(12), typ, 1, 26, rdata)
	}
	for _, test := range []struct {
		name string
		wire []byte
	}{
		{"reserved label prefix", oneQuestion([]byte{0x40, 0})},
		{"pointer to same position", oneQuestion(dnsWirePointer(12))},
		{"pointer to a forward position", oneQuestion(dnsWirePointer(13))},
		{"pointer beyond message", oneQuestion(dnsWirePointer(0x3fff))},
		{"three-octet IN A", withRecord(1, []byte{192, 0, 2})},
		{"five-octet IN A", withRecord(1, []byte{192, 0, 2, 9, 0})},
		{"fifteen-octet IN AAAA", withRecord(28, make([]byte, 15))},
		{"seventeen-octet IN AAAA", withRecord(28, make([]byte, 17))},
		{"CNAME extra octet after pointer", withRecord(5, []byte{0xc0, 12, 0})},
		{"SRV Target must be uncompressed", withRecord(33, []byte{0, 1, 0, 2, 0x13, 0xc4, 0xc0, 12})},
		{"SRV extra octet after Target", withRecord(33, []byte{0, 1, 0, 2, 0x13, 0xc4, 0, 0})},
	} {
		t.Run(test.name, func(t *testing.T) {
			if parsed, err := dns.ParsePacket(test.wire); parsed != nil || !errors.Is(err, dns.ErrInvalidPacket) {
				t.Fatalf("invalid shape decoded = %t, error %v", parsed != nil, err)
			}
		})
	}
}

func TestDNSPacketLengthLimitsAndEarlierPointersAcrossOctetBoundary(t *testing.T) {
	wire := dnsWireRecord(dnsWireHeader(1, 0x8180, 0, 1, 0, 0), []byte{0}, 65355, 1, 0, make([]byte, 65535-23))
	p := dnsPacket(t, wire)
	if len(wire) != 65535 || len(p.Answers[0].RData) != 65535-23 {
		t.Fatalf("complete maximum counted packet length = %d, record = %d", len(wire), len(p.Answers[0].RData))
	}
	over := dnsWireRecord(dnsWireHeader(1, 0x8180, 0, 1, 0, 0), []byte{0}, 65355, 1, 0, make([]byte, 65536-23))
	if p, err := dns.ParsePacket(over); p != nil || !errors.Is(err, dns.ErrInvalidPacket) {
		t.Fatalf("oversized packet decoded = %t, error %v", p != nil, err)
	}

	packet := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 4, 0, 0), dnsWireName("Example", "test"), 1, 1)
	packet = dnsWireRecord(packet, dnsWirePointer(12), 65355, 1, 0, make([]byte, 300))
	hostAt := len(packet)
	packet = dnsWireRecord(packet, []byte("\x04Host\xc0\x0c"), 1, 1, 60, []byte{192, 0, 2, 44})
	aliasAt := len(packet)
	packet = dnsWireRecord(packet, dnsWirePointer(hostAt), 28, 1, 60, make([]byte, 16))
	packet = dnsWireRecord(packet, dnsWirePointer(12), 5, 1, 60, dnsWirePointer(aliasAt))
	got := dnsPacket(t, packet)
	if got.Answers[2].Name != "Host.Example.test" || got.Answers[3].Target != "Host.Example.test" || got.Answers[3].RDLength != 2 {
		t.Fatalf("whole and suffix pointers above offset 255 lost their original counted fields: %+v", got.Answers)
	}
}

func dnsAliasedRecord(wire []byte, owner, target string) []byte {
	return dnsWireRecord(wire, dnsWireName(strings.Split(owner, ".")...), 5, 1, 120, dnsWireName(strings.Split(target, ".")...))
}

func dnsAddressFixture(wire []byte, owner string, addr netip.Addr) []byte {
	kind := uint16(28)
	if addr.Is4() {
		kind = 1
	}
	return dnsWireRecord(wire, dnsWireName(strings.Split(owner, ".")...), kind, 1, 30, addr.AsSlice())
}

func TestDNSAddressExtractionDirectOrderLimitsAndDuplicates(t *testing.T) {
	first := netip.MustParseAddr("192.0.2.9")
	second := netip.MustParseAddr("192.0.2.72")
	v6 := netip.MustParseAddr("2001:db8::9")
	for _, test := range []struct {
		name string
		wire []netip.Addr
		want []netip.Addr
		ipv4 bool
	}{
		{"A direct", []netip.Addr{first}, []netip.Addr{first}, true},
		{"A direct generic", []netip.Addr{first}, []netip.Addr{first}, false},
		{"AAAA direct", []netip.Addr{v6}, []netip.Addr{v6}, false},
		{"A then AAAA", []netip.Addr{first, v6}, []netip.Addr{first, v6}, false},
		{"AAAA then A", []netip.Addr{v6, first}, []netip.Addr{v6, first}, false},
		{"bounded IPv4 duplicates", []netip.Addr{first, first, second}, []netip.Addr{first, first}, true},
		{"bounded generic duplicates", []netip.Addr{v6, v6, first}, []netip.Addr{v6, v6}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			question := uint16(1)
			if test.wire[0].Is6() {
				question = 28
			}
			wire := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, uint16(len(test.wire)), 0, 0), dnsWireName("MiXeD", "Example", "test"), question, 1)
			for _, addr := range test.wire {
				wire = dnsAddressFixture(wire, "mixed.example.test", addr)
			}
			p := dnsPacket(t, wire)
			dst := []netip.Addr{second, second, second}
			extract := p.ExtractAddresses
			if test.ipv4 {
				extract = p.ExtractIPv4
			}
			got, err := extract(dst[:len(test.want)])
			if err != nil || got.Name != "MiXeD.Example.test" || got.Alias != "" || !slices.Equal(got.Addresses, test.want) {
				t.Fatalf("extracted ordered direct result = %+v, error %v, want %v", got, err, test.want)
			}
			if !slices.Equal(dst[:len(test.want)], test.want) || dst[len(test.want)] != second {
				t.Fatalf("extraction wrote the wrong caller storage prefix: %v", dst)
			}
			if len(got.Addresses) != 0 && &got.Addresses[0] != &dst[0] {
				t.Fatal("address extraction returned storage unrelated to the caller's slice")
			}
		})
	}
}

func TestDNSAddressExtractionMatchesTwoAliasesWithOriginalResultSpelling(t *testing.T) {
	const query = "AlIaS.Example.test"
	const immediate = "First.Example.test"
	v4 := netip.MustParseAddr("203.0.113.8")
	v6 := netip.MustParseAddr("2001:db8::8")
	for _, count := range []uint16{1, 2} {
		for _, ipv4 := range []bool{false, true} {
			addr, typ := v4, uint16(1)
			if !ipv4 && count == 1 {
				addr, typ = v6, 28
			}
			wire := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, count+1, 0, 0), dnsWireName("AlIaS", "Example", "test"), typ, 1)
			wire = dnsAliasedRecord(wire, "alias.example.test", immediate)
			terminal := "first.EXAMPLE.test"
			if count == 2 {
				wire = dnsAliasedRecord(wire, terminal, "Last.Example.test")
				terminal = "LAST.example.test"
			}
			wire = dnsAddressFixture(wire, terminal, addr)
			packet := dnsPacket(t, wire)
			extract := packet.ExtractAddresses
			if ipv4 {
				extract = packet.ExtractIPv4
			}
			dst := make([]netip.Addr, 1)
			got, err := extract(dst)
			packet.Questions[0].Name = "reused"
			for i := range packet.Answers {
				packet.Answers[i] = dns.Record{}
			}
			*packet = dns.Packet{}
			clear(wire)
			if err != nil || got.Name != query || got.Alias != immediate || !slices.Equal(got.Addresses, []netip.Addr{addr}) {
				t.Fatalf("aliased result after releasing source = %+v, %v", got, err)
			}
		}
	}
}

func TestDNSAddressExtractionRejectsOutOfProfileEnvelopesBeforeWriting(t *testing.T) {
	const owner = "example.test"
	addr := netip.MustParseAddr("192.0.2.9")
	sentinel := netip.MustParseAddr("192.0.2.72")
	for _, test := range []struct {
		name              string
		flags, typ, class uint16
	}{
		{"not a reply", 0x0100, 1, 1},
		{"truncated", 0x8380, 1, 1},
		{"negative result", 0x8183, 1, 1},
		{"outside class IN", 0x8180, 1, 3},
		{"not an address question", 0x8180, 16, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := dnsWireQuestion(dnsWireHeader(1, test.flags, 1, 1, 0, 0), dnsWireName("example", "test"), test.typ, test.class)
			wire = dnsAddressFixture(wire, owner, addr)
			p := dnsPacket(t, wire)
			dst := []netip.Addr{sentinel}
			if _, err := p.ExtractAddresses(dst); !errors.Is(err, dns.ErrInvalidAnswer) || dst[0] != sentinel {
				t.Fatalf("out-of-profile packet wrote %v with error %v", dst, err)
			}
		})
	}
	// An invalid record beyond the returned prefix still makes the answer
	// invalid. The extractor must validate the full answer before writing.
	wire := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 2, 0, 0), dnsWireName("example", "test"), 1, 1)
	wire = dnsAddressFixture(wire, owner, addr)
	wire = dnsAddressFixture(wire, "other.test", addr)
	p := dnsPacket(t, wire)
	dst := []netip.Addr{sentinel}
	if _, err := p.ExtractAddresses(dst); !errors.Is(err, dns.ErrInvalidAnswer) || dst[0] != sentinel {
		t.Fatalf("invalid answer suffix wrote %v with error %v", dst, err)
	}
}

func TestDNSAddressExtractionDistinguishesNoAnswerFromInvalidAnswer(t *testing.T) {
	const query = "alias.example.test"
	name := dnsWireName("alias", "example", "test")
	first := netip.MustParseAddr("192.0.2.9")
	v6 := netip.MustParseAddr("2001:db8::9")

	additionalOnly := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 0, 0, 1), name, 1, 1)
	additionalOnly = dnsAddressFixture(additionalOnly, query, first)
	aliasOnly := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 1, 0, 0), name, 1, 1)
	aliasOnly = dnsAliasedRecord(aliasOnly, query, "last.example.test")
	threeLinks := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 4, 0, 0), name, 1, 1)
	threeLinks = dnsAliasedRecord(threeLinks, query, "first.example.test")
	threeLinks = dnsAliasedRecord(threeLinks, "first.example.test", "second.example.test")
	threeLinks = dnsAliasedRecord(threeLinks, "second.example.test", "last.example.test")
	threeLinks = dnsAddressFixture(threeLinks, "last.example.test", first)
	mismatchedOwner := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 1, 0, 0), name, 1, 1)
	mismatchedOwner = dnsAddressFixture(mismatchedOwner, "unrelated.example.test", first)
	onlyV6 := dnsWireQuestion(dnsWireHeader(1, 0x8180, 1, 1, 0, 0), name, 1, 1)
	onlyV6 = dnsAddressFixture(onlyV6, query, v6)
	for _, test := range []struct {
		name     string
		wire     []byte
		want     error
		ipv4Only bool
	}{
		{"address only in additionals", additionalOnly, dns.ErrNoAnswer, false},
		{"alias without terminal addresses", aliasOnly, dns.ErrNoAnswer, false},
		{"third alias link outside profile", threeLinks, dns.ErrInvalidAnswer, false},
		{"wrong direct owner", mismatchedOwner, dns.ErrInvalidAnswer, false},
		{"IPv6-only answer to IPv4 extractor", onlyV6, dns.ErrInvalidAnswer, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := dnsPacket(t, test.wire)
			dst := []netip.Addr{v6}
			if _, err := p.ExtractIPv4(dst); !errors.Is(err, test.want) || dst[0] != v6 {
				t.Fatalf("IPv4 failure = %v, caller storage %v, want %v", err, dst, test.want)
			}
			if !test.ipv4Only {
				if _, err := p.ExtractAddresses(dst); !errors.Is(err, test.want) || dst[0] != v6 {
					t.Fatalf("generic failure = %v, caller storage %v, want %v", err, dst, test.want)
				}
			}
		})
	}
}

func FuzzDNSCountedPacket(f *testing.F) {
	f.Add([]byte{})
	f.Add(dnsAllSectionsFixture())
	f.Add(dnsWireQuestion(dnsWireHeader(1, 0x8183, 1, 0, 0, 0), []byte{0}, 16, 3))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		original := bytes.Clone(data)
		p, err := dns.ParsePacket(data)
		if !bytes.Equal(data, original) {
			t.Fatal("packet decoding changed its input")
		}
		if err != nil {
			if p != nil {
				t.Fatal("failed packet decoding exposed a partial result")
			}
			return
		}
		if p == nil || len(data) < 12 {
			t.Fatal("packet decoding accepted an incomplete header")
		}
		want := dns.SectionCounts{
			Questions:   int(binary.BigEndian.Uint16(data[4:6])),
			Answers:     int(binary.BigEndian.Uint16(data[6:8])),
			Authorities: int(binary.BigEndian.Uint16(data[8:10])),
			Additionals: int(binary.BigEndian.Uint16(data[10:12])),
		}
		if p.Counts() != want || p.ID != binary.BigEndian.Uint16(data[:2]) || p.Flags != binary.BigEndian.Uint16(data[2:4]) {
			t.Fatalf("decoded packet lost counted header fields: %+v", p)
		}
		if clone := p.Clone(0); !reflect.DeepEqual(p, clone) {
			t.Fatal("cloning a valid counted packet lost fields")
		}
	})
}
