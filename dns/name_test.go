package dns

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func TestDNSQueryEscapedLabelRoundTrip(t *testing.T) {
	var wire [512]byte
	size, err := WriteQuery(wire[:], 7, `a\.b.c\092\000\255.`, TypeA)
	if err != nil {
		t.Fatal(err)
	}
	packet, err := ParsePacket(wire[:size])
	if err != nil {
		t.Fatal(err)
	}
	if got, want := packet.Questions[0].Name, `a\046b.c\092\000\255`; got != want {
		t.Fatalf("decoded name %q, want %q", got, want)
	}
	var again [512]byte
	n, err := WriteQuery(again[:], packet.ID, packet.Questions[0].Name, TypeA)
	if err != nil || n != size || string(again[:n]) != string(wire[:size]) {
		t.Fatalf("encoded escaped name differs: length %d, error %v", n, err)
	}
}

func TestDNSPacketManyEarlierNamePointers(t *testing.T) {
	const records = 900
	wire := make([]byte, 512)
	length, err := WriteQuery(wire, 1, "Name.example", TypeA)
	if err != nil {
		t.Fatal(err)
	}
	wire = wire[:length]
	binary.BigEndian.PutUint16(wire[2:4], FlagResponse)
	binary.BigEndian.PutUint16(wire[6:8], records)
	previous := packetHeaderSize
	for range records {
		offset := len(wire)
		wire = binary.BigEndian.AppendUint16(wire, 0xc000|uint16(previous))
		wire = binary.BigEndian.AppendUint16(wire, uint16(TypeA))
		wire = binary.BigEndian.AppendUint16(wire, uint16(ClassIN))
		wire = binary.BigEndian.AppendUint32(wire, 10)
		wire = binary.BigEndian.AppendUint16(wire, 4)
		wire = append(wire, 192, 0, 2, 1)
		previous = offset
	}
	packet, err := ParsePacket(wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Answers) != records {
		t.Fatalf("decoded %d records, want %d", len(packet.Answers), records)
	}
	for i, answer := range packet.Answers {
		if answer.Name != "Name.example" {
			t.Fatalf("answer %d owner %q", i, answer.Name)
		}
	}
}

func TestDNSPacketNamePointerRequiresEarlierOccurrence(t *testing.T) {
	t.Run("inside its own literal label", func(t *testing.T) {
		wire := make([]byte, 12)
		wire[5] = 1
		wire = append(wire, 1, 0, 0xc0, 13, 0, 1, 0, 1)
		if packet, err := ParsePacket(wire); packet != nil || !errors.Is(err, ErrInvalidPacket) {
			t.Fatalf("packet = %+v, error = %v, want invalid packet", packet, err)
		}
	})
	t.Run("inside earlier fixed record fields", func(t *testing.T) {
		wire := make([]byte, 12)
		wire[7] = 2
		wire = appendNameFixtureRecord(wire, []byte{0}, TypeA, []byte{192, 0, 2, 1})
		// Offset 13 is the high type byte of the first RR, not its root owner.
		wire = appendNameFixtureRecord(wire, []byte{0xc0, 13}, TypeA, []byte{192, 0, 2, 2})
		if packet, err := ParsePacket(wire); packet != nil || !errors.Is(err, ErrInvalidPacket) {
			t.Fatalf("packet = %+v, error = %v, want invalid packet", packet, err)
		}
	})
	t.Run("inside an earlier target's own literal label", func(t *testing.T) {
		wire := make([]byte, 12)
		wire[7] = 2
		const exchangeOffset = 12 + 11 + 2
		mxData := []byte{0, 10, 1, 0, 0xc0, exchangeOffset + 1}
		wire = appendNameFixtureRecord(wire, []byte{0}, 15, mxData)
		wire = appendNameFixtureRecord(wire, []byte{0xc0, exchangeOffset}, TypeA, []byte{192, 0, 2, 1})
		if packet, err := ParsePacket(wire); packet != nil || !errors.Is(err, ErrInvalidPacket) {
			t.Fatalf("packet = %+v, error = %v, want invalid packet", packet, err)
		}
	})
	t.Run("beyond the earlier opaque data extent", func(t *testing.T) {
		wire := make([]byte, 12)
		wire[7] = 3
		const dataOffset = 12 + 11
		wire = appendNameFixtureRecord(wire, []byte{0}, 65000, []byte{2, 'x'})
		wire = appendNameFixtureRecord(wire, []byte{0}, TypeA, []byte{192, 0, 2, 1})
		wire = appendNameFixtureRecord(wire, []byte{0xc0, dataOffset}, TypeA, []byte{192, 0, 2, 2})
		if packet, err := ParsePacket(wire); packet != nil || !errors.Is(err, ErrInvalidPacket) {
			t.Fatalf("packet = %+v, error = %v, want invalid packet", packet, err)
		}
	})
}

func TestDNSPacketNamePointerAllowsEarlierBinaryLabel(t *testing.T) {
	wire := make([]byte, 12)
	wire[5], wire[7] = 1, 1
	wire = append(wire, 1, 0, 0, 0, 1, 0, 1)
	wire = appendNameFixtureRecord(wire, []byte{1, 'a', 0xc0, 12}, TypeA, []byte{192, 0, 2, 1})
	packet, err := ParsePacket(wire)
	if err != nil {
		t.Fatal(err)
	}
	if question, owner := packet.Questions[0].Name, packet.Answers[0].Name; question != `\000` || owner != `a.\000` {
		t.Fatalf("question = %q, answer owner = %q", question, owner)
	}
}

func TestDNSPacketNamePointerCanUseEarlierOpaqueMXExchange(t *testing.T) {
	wire := make([]byte, 12)
	wire[7] = 3
	mxData := []byte{0, 10, 4, 'M', 'a', 'i', 'l', 4, 't', 'e', 's', 't', 0}
	const exchangeOffset = 12 + 11 + 2 // Header, root owner and RR fields, MX preference.
	wire = appendNameFixtureRecord(wire, []byte{0}, 15, mxData)
	// The first pointer discovers the exchange in opaque RDATA. The second
	// can use the verified suffix without changing the opaque record.
	pointer := []byte{0xc0, exchangeOffset}
	wire = appendNameFixtureRecord(wire, []byte{1, 'a', 0}, TypeCNAME, pointer)
	wire = appendNameFixtureRecord(wire, pointer, TypeA, []byte{192, 0, 2, 1})
	packet, err := ParsePacket(wire)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(packet.Answers[0].RData, mxData) || packet.Answers[1].Target != "Mail.test" || packet.Answers[2].Name != "Mail.test" {
		t.Fatalf("decoding changed the MX data or lost its exchange: %+v", packet.Answers)
	}
}

func appendNameFixtureRecord(wire, owner []byte, typ Type, payload []byte) []byte {
	wire = append(wire, owner...)
	wire = binary.BigEndian.AppendUint16(wire, uint16(typ))
	wire = binary.BigEndian.AppendUint16(wire, 1)
	wire = binary.BigEndian.AppendUint32(wire, 10)
	wire = binary.BigEndian.AppendUint16(wire, uint16(len(payload)))
	return append(wire, payload...)
}
