package dns

import (
	"encoding/binary"
	"errors"
	"testing"
)

func TestPacketDecoderLimitsQueryQuestionCount(t *testing.T) {
	for _, test := range []struct {
		name  string
		flags uint16
		count int
		valid bool
	}{
		{"standard query", 0x0100, 2, false},
		{"standard reply", 0x8183, 2, false},
		{"questionless reply", 0x8783, 0, true},
		{"another opcode", 0x8903, 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := make([]byte, 12)
			binary.BigEndian.PutUint16(wire[2:4], test.flags)
			binary.BigEndian.PutUint16(wire[4:6], uint16(test.count))
			for range test.count {
				wire = append(wire, 0, 0, 16, 0, 3) // Root TXT question in class CH.
			}
			packet, err := ParsePacket(wire)
			if !test.valid {
				if packet != nil || !errors.Is(err, ErrInvalidPacket) {
					t.Fatalf("packet = %+v, error = %v, want format error", packet, err)
				}
				return
			}
			if err != nil || packet.Flags != test.flags || len(packet.Questions) != test.count {
				t.Fatalf("packet = %+v, error = %v", packet, err)
			}
		})
	}
}

func TestPacketDecoderMaximumCountedExtent(t *testing.T) {
	const limit = 65535
	const dataOffset = 12 + 11 // Header, root owner and fixed record fields.
	wire := make([]byte, limit+1)
	wire[7] = 1                                               // Answer count.
	binary.BigEndian.PutUint16(wire[13:15], 65000)            // An opaque resource type.
	binary.BigEndian.PutUint16(wire[15:17], 1)                // Class IN.
	binary.BigEndian.PutUint16(wire[21:23], limit-dataOffset) // RDLENGTH.
	wire[limit-1] = 0xff
	packet, err := ParsePacket(wire[:limit])
	if err != nil || len(packet.Answers) != 1 || len(packet.Answers[0].RData) != limit-dataOffset {
		t.Fatalf("decode largest counted packet: %v", err)
	}
	wire[limit-1] = 0
	if packet.Answers[0].RData[limit-dataOffset-1] != 0xff {
		t.Fatal("counted record data did not survive input reuse")
	}
	if packet, err := ParsePacket(wire); packet != nil || !errors.Is(err, ErrInvalidPacket) {
		t.Fatalf("oversized packet = %v, error = %v", packet, err)
	}
}
