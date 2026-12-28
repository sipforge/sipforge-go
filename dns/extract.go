package dns

import (
	"errors"
	"net/netip"

	"github.com/sipforge/sipforge-go/internal/text"
)

var (
	// ErrNoAnswer indicates that a successful response has no terminal address
	// in its answer section.
	ErrNoAnswer = errors.New("DNS response has no address answer")
	// ErrInvalidAnswer indicates that a response or its answer is incompatible
	// with address extraction, or the destination slice has zero length.
	ErrInvalidAnswer = errors.New("invalid DNS address answer")
)

// AddressResult contains the question name, the immediate CNAME target if
// present, and the addresses written into the caller's destination slice.
// Names preserve their spelling and outlive the source packet. Addresses
// remain valid while the caller keeps the written destination entries.
type AddressResult struct {
	Name, Alias string
	Addresses   []netip.Addr
}

// ExtractIPv4 validates a complete successful Internet address response and
// writes the ordered prefix of its A answers into dst, including duplicates.
// The length of dst must be positive. On error dst is unchanged.
func (p *Packet) ExtractIPv4(dst []netip.Addr) (AddressResult, error) {
	return p.extractAddresses(dst, false)
}

// ExtractAddresses validates a complete successful Internet address response
// and writes the ordered prefix of its A and AAAA answers into dst. It
// preserves the address families and duplicates. The length of dst must be
// positive. On error dst is unchanged.
func (p *Packet) ExtractAddresses(dst []netip.Addr) (AddressResult, error) {
	return p.extractAddresses(dst, true)
}

func (p *Packet) extractAddresses(dst []netip.Addr, ipv6 bool) (AddressResult, error) {
	const opcodeMask uint16 = 0x7800
	const rcodeMask uint16 = 0x000f
	const envelopeMask = FlagResponse | FlagTruncated | opcodeMask | rcodeMask
	if p == nil || len(dst) == 0 || p.Flags&envelopeMask != FlagResponse || len(p.Questions) != 1 {
		return AddressResult{}, ErrInvalidAnswer
	}
	q := p.Questions[0]
	if q.Class != ClassIN || q.Type != TypeA && q.Type != TypeAAAA {
		return AddressResult{}, ErrInvalidAnswer
	}
	owner, alias := q.Name, ""
	answers := p.Answers
	for links := 0; len(answers) != 0 && answers[0].Type == TypeCNAME; links++ {
		record := answers[0]
		if links == 2 || record.Class != ClassIN || !sameAnswerName(record.Name, owner) ||
			sameAnswerName(record.Target, owner) || sameAnswerName(record.Target, q.Name) {
			return AddressResult{}, ErrInvalidAnswer
		}
		if links == 0 {
			alias = record.Target
		}
		owner, answers = record.Target, answers[1:]
	}
	if len(answers) == 0 {
		return AddressResult{}, ErrNoAnswer
	}
	// Validate the full answer before writing any prefix, including records
	// beyond the destination length.
	for _, record := range answers {
		v4 := record.Type == TypeA && record.Address.Is4()
		v6 := ipv6 && record.Type == TypeAAAA && record.Address.Is6() && record.Address.Zone() == ""
		if record.Class != ClassIN || !sameAnswerName(record.Name, owner) || !v4 && !v6 {
			return AddressResult{}, ErrInvalidAnswer
		}
	}
	n := min(len(dst), len(answers))
	for i, record := range answers[:n] {
		dst[i] = record.Address
	}
	return AddressResult{Name: q.Name, Alias: alias, Addresses: dst[:n:n]}, nil
}

func sameAnswerName(a, b string) bool {
	return text.CompareFold([]byte(a), []byte(b)) == 0
}
