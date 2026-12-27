package dns

import (
	"errors"
	"net/netip"
	"slices"
	"testing"
)

func TestExtractAddressesKeepsOrderedPrefixAndSpellings(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.7")
	aaaa := netip.MustParseAddr("::ffff:192.0.2.8")
	spare := netip.MustParseAddr("192.0.2.99")
	packet := &Packet{
		Flags:     FlagResponse | FlagRecursionDesired,
		Questions: []Question{{Name: "QuErY.example.test", Type: TypeA, Class: ClassIN}},
		Answers: []Record{
			{Name: "query.example.test", Type: TypeCNAME, Class: ClassIN, Target: "First.Example.test"},
			{Name: "first.example.test", Type: TypeCNAME, Class: ClassIN, Target: "Last.Example.test"},
			{Name: "LAST.example.test", Type: TypeA, Class: ClassIN, Address: a},
			{Name: "last.example.test", Type: TypeAAAA, Class: ClassIN, Address: aaaa},
			{Name: "last.example.test", Type: TypeA, Class: ClassIN, Address: a},
			{Name: "last.example.test", Type: TypeA, Class: ClassIN, Address: spare},
		},
	}
	storage := []netip.Addr{spare, spare, spare, spare}
	got, err := packet.ExtractAddresses(storage[:3])
	if err != nil {
		t.Fatal(err)
	}
	clear(packet.Answers)
	clear(packet.Questions)
	if got.Name != "QuErY.example.test" || got.Alias != "First.Example.test" ||
		!slices.Equal(got.Addresses, []netip.Addr{a, aaaa, a}) || storage[3] != spare {
		t.Fatalf("extract = %+v, caller storage %v", got, storage)
	}
}

func TestExtractIPv4RefusesMalformedSuffixWithoutWriting(t *testing.T) {
	const owner = "K.example.test"
	address := netip.MustParseAddr("192.0.2.7")
	spare := netip.MustParseAddr("192.0.2.99")
	for _, candidate := range []struct {
		name   string
		suffix Record
	}{
		{"AAAA beyond capacity", Record{Name: owner, Type: TypeAAAA, Class: ClassIN, Address: netip.IPv6Loopback()}},
		{"Unicode-equivalent owner", Record{Name: "K.example.test", Type: TypeA, Class: ClassIN, Address: address}},
		{"wrong class", Record{Name: owner, Type: TypeA, Class: 2, Address: address}},
		{"missing typed address", Record{Name: owner, Type: TypeA, Class: ClassIN}},
		{"CNAME after an address", Record{Name: owner, Type: TypeCNAME, Class: ClassIN, Target: "other.example.test"}},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			packet := &Packet{
				Flags:     FlagResponse,
				Questions: []Question{{Name: owner, Type: TypeA, Class: ClassIN}},
				Answers:   []Record{{Name: "k.example.test", Type: TypeA, Class: ClassIN, Address: address}, candidate.suffix},
			}
			storage := []netip.Addr{spare}
			got, err := packet.ExtractIPv4(storage)
			if !errors.Is(err, ErrInvalidAnswer) || len(got.Addresses) != 0 || storage[0] != spare {
				t.Fatalf("extract = %+v, %v, caller storage %v", got, err, storage)
			}
		})
	}
}

func TestExtractAddressesDistinguishesUnansweredAndInvalidChains(t *testing.T) {
	const name, first, last = "query.example.test", "first.example.test", "last.example.test"
	toFirst := Record{Name: name, Type: TypeCNAME, Class: ClassIN, Target: first}
	toLast := Record{Name: first, Type: TypeCNAME, Class: ClassIN, Target: last}
	toQuery := Record{Name: first, Type: TypeCNAME, Class: ClassIN, Target: "QUERY.example.test"}
	address := Record{Name: name, Type: TypeA, Class: ClassIN, Address: netip.MustParseAddr("192.0.2.7")}
	storage := make([]netip.Addr, 1)
	for _, candidate := range []struct {
		name    string
		flags   uint16
		answers []Record
		want    error
	}{
		{"additional only", FlagResponse, nil, ErrNoAnswer},
		{"CNAME only", FlagResponse, []Record{toFirst}, ErrNoAnswer},
		{"two CNAMEs only", FlagResponse, []Record{toFirst, toLast}, ErrNoAnswer},
		{"alias loops to question", FlagResponse, []Record{toFirst, toQuery, address}, ErrInvalidAnswer},
		{"three CNAMEs", FlagResponse, []Record{toFirst, toLast, {Name: last, Type: TypeCNAME, Class: ClassIN, Target: "extra.example.test"}}, ErrInvalidAnswer},
		{"truncated response", FlagResponse | FlagTruncated, []Record{address}, ErrInvalidAnswer},
		{"negative response", FlagResponse | 3, nil, ErrInvalidAnswer},
		{"nonstandard opcode", FlagResponse | 1<<11, []Record{address}, ErrInvalidAnswer},
		{"query", FlagRecursionDesired, nil, ErrInvalidAnswer},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			packet := &Packet{
				Flags:       candidate.flags,
				Questions:   []Question{{Name: name, Type: TypeA, Class: ClassIN}},
				Answers:     candidate.answers,
				Additionals: []Record{address},
			}
			if _, err := packet.ExtractAddresses(storage); !errors.Is(err, candidate.want) {
				t.Fatalf("extract error = %v, want %v", err, candidate.want)
			}
		})
	}
}
