package invite

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// ErrInvalidDescription indicates malformed or ambiguous session SDP.
var ErrInvalidDescription = errors.New("invalid session description")

// NewDescriptionBody encodes a full session description as an owned
// application/sdp body. Keep description stable until the call returns.
func NewDescriptionBody(description *sdp.SessionDescription) (*sip.Body, error) {
	if description == nil {
		return nil, fmt.Errorf("%w: missing SDP document", ErrInvalidDescription)
	}
	for _, medium := range description.MediaDescriptions {
		if medium == nil {
			return nil, fmt.Errorf("%w: nil SDP media description", ErrInvalidDescription)
		}
	}
	wire, err := description.Marshal()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot serialize SDP", ErrInvalidDescription)
	}
	if _, err := parseFullDescription(wire); err != nil {
		return nil, err
	}
	media := sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp")}
	return sip.NewBody(media, wire)
}

// NewMixedDescriptionBody constructs an appendable multipart/mixed entity
// with an owned application/sdp first part. Pass an empty boundary to
// generate one. Keep description and boundary stable until the call returns.
func NewMixedDescriptionBody(description *sdp.SessionDescription, boundary []byte) (*sip.Multipart, error) {
	body, err := NewDescriptionBody(description)
	if err != nil {
		return nil, err
	}
	mixed, err := sip.NewMultipart(sip.MediaType{}, boundary)
	if err != nil {
		return nil, err
	}
	part := sip.NewMultipartPart()
	if err := part.SetBody(body); err != nil {
		return nil, err
	}
	if err := mixed.AppendPart(part); err != nil {
		return nil, err
	}
	return mixed, nil
}

func parseFullDescription(wire []byte) (*sdp.SessionDescription, error) {
	if err := validateFullSDPLines(wire); err != nil {
		return nil, err
	}
	description := new(sdp.SessionDescription)
	if err := description.Unmarshal(wire); err != nil {
		// Pion diagnostics can include fields from the caller's document.
		return nil, fmt.Errorf("%w: malformed SDP", ErrInvalidDescription)
	}
	for _, medium := range description.MediaDescriptions {
		if description.ConnectionInformation == nil && medium.ConnectionInformation == nil {
			return nil, fmt.Errorf("%w: missing SDP connection information for media", ErrInvalidDescription)
		}
	}
	return description, nil
}

// Pion handles SDP syntax and typed fields. Check full-document constraints
// that it accepts permissively, including fields it can silently default.
func validateFullSDPLines(wire []byte) error {
	lineNumber := 0
	hasTiming := false
	for line := range bytes.Lines(wire) {
		lineNumber++
		if text, hasLF := bytes.CutSuffix(line, []byte("\n")); hasLF {
			line, _ = bytes.CutSuffix(text, []byte("\r"))
		}
		if len(line) < 2 || line[1] != '=' || bytes.ContainsAny(line, "\r\x00") {
			return fmt.Errorf("%w: malformed SDP line %d", ErrInvalidDescription, lineNumber)
		}
		switch lineNumber {
		case 1:
			if !bytes.Equal(line, []byte("v=0")) {
				return fmt.Errorf("%w: expected SDP version 0", ErrInvalidDescription)
			}
		case 2:
			fields := bytes.Fields(line[2:])
			if line[0] != 'o' || len(fields) != 6 || !validSDPDecimal(fields[1]) || !validSDPDecimal(fields[2]) {
				return fmt.Errorf("%w: expected complete SDP origin", ErrInvalidDescription)
			}
		case 3:
			if line[0] != 's' || len(line) == 2 {
				return fmt.Errorf("%w: expected nonempty SDP session name", ErrInvalidDescription)
			}
		default:
			switch line[0] {
			case 't':
				fields := bytes.Fields(line[2:])
				if len(fields) != 2 || !validSDPTime(fields[0]) || !validSDPTime(fields[1]) {
					return fmt.Errorf("%w: invalid SDP timing on line %d", ErrInvalidDescription, lineNumber)
				}
				hasTiming = true
			case 'c':
				if len(bytes.Fields(line[2:])) != 3 {
					return fmt.Errorf("%w: expected complete SDP connection information", ErrInvalidDescription)
				}
			case 'm':
				if !validSDPMedia(line[2:]) {
					return fmt.Errorf("%w: invalid SDP media on line %d", ErrInvalidDescription, lineNumber)
				}
			case 'a':
				name, value, hasValue := bytes.Cut(line[2:], []byte(":"))
				if !validSDPToken(name) || hasValue && len(value) == 0 {
					return fmt.Errorf("%w: invalid SDP attribute on line %d", ErrInvalidDescription, lineNumber)
				}
			}
		}
	}
	if !hasTiming {
		return fmt.Errorf("%w: missing SDP timing", ErrInvalidDescription)
	}
	return nil
}

func validSDPDecimal(field []byte) bool {
	_, err := strconv.ParseUint(string(field), 10, 64)
	return err == nil
}

func validSDPTime(field []byte) bool {
	if bytes.Equal(field, []byte("0")) {
		return true
	}
	return len(field) >= 10 && field[0] != '0' && validSDPDecimal(field)
}

func validSDPMedia(value []byte) bool {
	fields := bytes.Fields(value)
	if len(fields) < 4 || !validSDPToken(fields[0]) || !validSDPMediaPort(fields[1]) {
		return false
	}
	for component := range bytes.SplitSeq(fields[2], []byte("/")) {
		if !validSDPToken(component) {
			return false
		}
	}
	for _, format := range fields[3:] {
		if !validSDPToken(format) {
			return false
		}
	}
	return true
}

func validSDPMediaPort(field []byte) bool {
	port, count, hasCount := bytes.Cut(field, []byte("/"))
	if !validSDPDecimal(port) {
		return false
	}
	if !hasCount {
		return true
	}
	return len(count) != 0 && count[0] != '0' && validSDPDecimal(count)
}

// SDP token syntax permits these ASCII marks in addition to alphanumerics.
var sdpTokenChars = text.ASCIILetters().Union(text.ASCIIDigits()).
	Union(text.NewByteSet("!#$%&'*+-.^_`{|}~"))

func validSDPToken(value []byte) bool {
	for _, b := range value {
		if !sdpTokenChars.Has(b) {
			return false
		}
	}
	return len(value) != 0
}
