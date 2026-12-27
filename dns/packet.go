// Package dns implements packet and lookup operations for explicitly
// configured DNS.
package dns

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
)

const (
	packetHeaderSize = 12
	maxPacketSize    = 65535
)

// Type is a DNS question or resource record type number.
type Type uint16

const (
	TypeA     Type = 1  // IPv4 host address.
	TypeNS    Type = 2  // Authoritative name server.
	TypeCNAME Type = 5  // Canonical name.
	TypePTR   Type = 12 // Domain name pointer.
	TypeAAAA  Type = 28 // IPv6 host address.
	TypeSRV   Type = 33 // Service target.
)

// Class is a DNS question or resource record class number.
type Class uint16

const ClassIN Class = 1 // Internet class.

const (
	FlagResponse         uint16 = 1 << 15 // QR.
	FlagTruncated        uint16 = 1 << 9  // TC.
	FlagRecursionDesired uint16 = 1 << 8  // RD.
)

var (
	// ErrShortPacket indicates that the counted input ends before an
	// indicated DNS field.
	ErrShortPacket = errors.New("short DNS packet")
	// ErrInvalidPacket indicates a malformed DNS message.
	ErrInvalidPacket = errors.New("invalid DNS packet")
	// ErrInvalidName indicates an invalid name for the query profile.
	ErrInvalidName = errors.New("invalid DNS name")
)

// Question holds one decoded question. The root name is empty.
type Question struct {
	Name  string
	Type  Type
	Class Class
}

// SRVData holds the 16-bit ordering and port values of one Internet SRV
// record. An empty Target represents the root label.
type SRVData struct {
	Priority uint16
	Weight   uint16
	Port     uint16
	Target   string
}

// Record contains owned resource record data. Address holds IN A or AAAA.
// Target holds IN CNAME, NS or PTR. SRV holds an IN SRV value. RData holds
// the original octets of other records. RDLength is the original encoded
// size even when a typed value occupies a different number of octets.
type Record struct {
	Name     string
	Type     Type
	Class    Class
	TTL      uint32
	RDLength uint16
	Address  netip.Addr
	Target   string
	SRV      SRVData
	RData    []byte
}

// Packet holds the original header ID and flags and four independent
// sections in wire order. A parsed packet owns its storage. Serialize edits
// with reads or use Clone for an independently editable copy.
type Packet struct {
	ID          uint16
	Flags       uint16
	Questions   []Question
	Answers     []Record
	Authorities []Record
	Additionals []Record
}

// SectionCounts counts the current entries in each packet section.
type SectionCounts struct {
	Questions, Answers, Authorities, Additionals int
}

// Counts reports the lengths of the sections. For a decoded packet these
// are the counts declared in its header.
func (p *Packet) Counts() SectionCounts {
	if p == nil {
		return SectionCounts{}
	}
	return SectionCounts{len(p.Questions), len(p.Answers), len(p.Authorities), len(p.Additionals)}
}

// Sections is a selectable set of packet sections.
type Sections uint8

const (
	OmitQuestions   Sections = 1 << iota // Exclude the question section.
	OmitAnswers                          // Exclude the answer section.
	OmitAuthorities                      // Exclude the authority section.
	OmitAdditionals                      // Exclude the additional section.
)

// Clone returns an independent copy with the selected sections omitted.
// The flags and identifier remain available even if all sections are omitted.
// A nil packet returns nil.
func (p *Packet) Clone(omit Sections) *Packet {
	if p == nil {
		return nil
	}
	copy := &Packet{ID: p.ID, Flags: p.Flags}
	if omit&OmitQuestions == 0 {
		copy.Questions = slices.Clone(p.Questions)
	}
	if omit&OmitAnswers == 0 {
		copy.Answers = cloneRecords(p.Answers)
	}
	if omit&OmitAuthorities == 0 {
		copy.Authorities = cloneRecords(p.Authorities)
	}
	if omit&OmitAdditionals == 0 {
		copy.Additionals = cloneRecords(p.Additionals)
	}
	return copy
}

func cloneRecords(records []Record) []Record {
	owned := slices.Clone(records)
	for i := range owned {
		owned[i].RData = bytes.Clone(owned[i].RData)
	}
	return owned
}
