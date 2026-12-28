package presence

import (
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
)

// BuildXPIDF builds an owned legacy presence body for entity. It uses the
// first entry's basic availability, or closed status if entries is empty.
func BuildXPIDF(entity string, entries []TupleStatus) (*sip.Body, error) {
	doc, err := NewXPIDF(entity)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 || !entries[0].Open {
		if err := doc.SetBasic(false); err != nil {
			return nil, err
		}
	}
	size, err := doc.encodedSize()
	if err != nil {
		return nil, err
	}
	wire := make([]byte, size)
	n, err := doc.root.MarshalTo(wire, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidXPIDF, err)
	}
	return sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("xpidf+xml")}, wire[:n])
}

// DecodeXPIDF returns an owned document and the first supported record.
// Its typed contact comes from the presentity URI.
func DecodeXPIDF(input []byte) (*XPIDFDocument, []TupleStatus, error) {
	raw, err := ParseXPIDF(input)
	if err != nil {
		return nil, nil, err
	}
	doc := raw.Clone()
	uri, err := decodePIDFText(doc.PresentityURI())
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid presentity URI: %s", ErrInvalidXPIDF, err.Error())
	}
	return doc, []TupleStatus{{Open: doc.BasicOpen(), Contact: strings.Trim(uri, " \t\r\n")}}, nil
}
