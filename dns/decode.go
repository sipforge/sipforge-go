package dns

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/netip"
)

const (
	questionFieldsSize  = 4  // QTYPE and QCLASS.
	recordFieldsSize    = 10 // TYPE, CLASS, TTL and RDLENGTH.
	serviceFieldsSize   = 6  // Priority, weight and port before the target.
	minimumQuestionSize = 1 + questionFieldsSize
	minimumRecordSize   = 1 + recordFieldsSize
)

// ParsePacket decodes one complete DNS message starting at its header and
// ending at its last section. The packet owns its names and record bytes.
// Preserve wire during the call. Complete negative or truncated replies
// retain their DNS flags and decode normally. Errors return a nil packet.
func ParsePacket(wire []byte) (*Packet, error) {
	if len(wire) < packetHeaderSize {
		return nil, fmt.Errorf("%w: message header", ErrShortPacket)
	}
	if len(wire) > maxPacketSize {
		return nil, fmt.Errorf("%w: message exceeds %d bytes", ErrInvalidPacket, maxPacketSize)
	}
	flags := binary.BigEndian.Uint16(wire[2:4])
	questions := int(binary.BigEndian.Uint16(wire[4:6]))
	// RFC 9619 constrains QDCOUNT only for the standard QUERY opcode.
	if flags&0x7800 == 0 && questions > 1 {
		return nil, fmt.Errorf("%w: a QUERY message may contain at most one question", ErrInvalidPacket)
	}
	answers := int(binary.BigEndian.Uint16(wire[6:8]))
	authorities := int(binary.BigEndian.Uint16(wire[8:10]))
	additionals := int(binary.BigEndian.Uint16(wire[10:12]))
	minimum := questions*minimumQuestionSize + (answers+authorities+additionals)*minimumRecordSize
	if len(wire)-packetHeaderSize < minimum {
		return nil, fmt.Errorf("%w: declared section counts exceed available bytes", ErrShortPacket)
	}
	packet := &Packet{ID: binary.BigEndian.Uint16(wire[:2]), Flags: flags}
	d := packetDecoder{nameDecoder: nameDecoder{wire: wire}, offset: packetHeaderSize}
	if questions != 0 {
		packet.Questions = make([]Question, questions)
		for i := range packet.Questions {
			question, err := d.question()
			if err != nil {
				return nil, fmt.Errorf("DNS question %d: %w", i+1, err)
			}
			packet.Questions[i] = question
		}
	}
	for _, section := range [...]struct {
		name  string
		count int
		rows  *[]Record
	}{
		{"answer", answers, &packet.Answers},
		{"authority", authorities, &packet.Authorities},
		{"additional", additionals, &packet.Additionals},
	} {
		if section.count == 0 {
			continue
		}
		if section.count > (len(wire)-d.offset)/minimumRecordSize {
			return nil, fmt.Errorf("%w: declared %s records exceed the remaining bytes", ErrShortPacket, section.name)
		}
		records := make([]Record, section.count)
		for i := range records {
			record, err := d.record()
			if err != nil {
				return nil, fmt.Errorf("DNS %s record %d: %w", section.name, i+1, err)
			}
			records[i] = record
		}
		*section.rows = records
	}
	if d.offset != len(wire) {
		return nil, fmt.Errorf("%w: data after the last section", ErrInvalidPacket)
	}
	return packet, nil
}

type packetDecoder struct {
	nameDecoder
	offset int
}

func (d *packetDecoder) question() (Question, error) {
	name, next, err := d.decode(d.offset, len(d.wire), true)
	if err != nil {
		return Question{}, err
	}
	if len(d.wire)-next < questionFieldsSize {
		return Question{}, fmt.Errorf("%w: question type or class", ErrShortPacket)
	}
	fields := d.wire[next : next+questionFieldsSize]
	d.offset = next + questionFieldsSize
	return Question{
		Name: name, Type: Type(binary.BigEndian.Uint16(fields[:2])), Class: Class(binary.BigEndian.Uint16(fields[2:])),
	}, nil
}

func (d *packetDecoder) record() (Record, error) {
	name, next, err := d.decode(d.offset, len(d.wire), true)
	if err != nil {
		return Record{}, err
	}
	if len(d.wire)-next < recordFieldsSize {
		return Record{}, fmt.Errorf("%w: resource record fields", ErrShortPacket)
	}
	fields := d.wire[next : next+recordFieldsSize]
	record := Record{
		Name: name, Type: Type(binary.BigEndian.Uint16(fields[:2])), Class: Class(binary.BigEndian.Uint16(fields[2:4])),
		TTL: binary.BigEndian.Uint32(fields[4:8]), RDLength: binary.BigEndian.Uint16(fields[8:]),
	}
	start := next + recordFieldsSize
	end := start + int(record.RDLength)
	if end > len(d.wire) {
		return Record{}, fmt.Errorf("%w: resource record data", ErrShortPacket)
	}
	if err := d.recordData(&record, start, end); err != nil {
		return Record{}, err
	}
	d.offset = end
	return record, nil
}

func (d *packetDecoder) recordData(record *Record, start, end int) error {
	payload := d.wire[start:end]
	if record.Class != ClassIN {
		record.RData = bytes.Clone(payload)
		d.recordOpaqueExtent(start, end)
		return nil
	}
	switch record.Type {
	case TypeA:
		if len(payload) != 4 {
			return fmt.Errorf("%w: IN A requires four RDATA bytes", ErrInvalidPacket)
		}
		record.Address = netip.AddrFrom4([4]byte(payload))
	case TypeAAAA:
		if len(payload) != 16 {
			return fmt.Errorf("%w: IN AAAA requires sixteen RDATA bytes", ErrInvalidPacket)
		}
		record.Address = netip.AddrFrom16([16]byte(payload))
	case TypeCNAME, TypeNS, TypePTR:
		target, err := d.recordTarget(start, end, true)
		if err != nil {
			return err
		}
		record.Target = target
	case TypeSRV:
		if len(payload) < serviceFieldsSize+1 {
			return fmt.Errorf("%w: incomplete IN SRV data", ErrInvalidPacket)
		}
		target, err := d.recordTarget(start+serviceFieldsSize, end, false)
		if err != nil {
			return err
		}
		record.SRV = SRVData{
			Priority: binary.BigEndian.Uint16(payload[:2]), Weight: binary.BigEndian.Uint16(payload[2:4]),
			Port: binary.BigEndian.Uint16(payload[4:6]), Target: target,
		}
	default:
		record.RData = bytes.Clone(payload)
		d.recordOpaqueExtent(start, end)
	}
	return nil
}

func (d *packetDecoder) recordTarget(start, end int, compressed bool) (string, error) {
	name, next, err := d.decode(start, end, compressed)
	if err != nil {
		// RDLENGTH was already satisfied by the packet. A target that cannot
		// fit its local extent is malformed rather than missing input bytes.
		return "", fmt.Errorf("%w: resource record target: %s", ErrInvalidPacket, err.Error())
	}
	if next != end {
		return "", fmt.Errorf("%w: data after resource record target", ErrInvalidPacket)
	}
	return name, nil
}
