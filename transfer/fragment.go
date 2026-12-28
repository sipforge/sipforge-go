package transfer

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/sipforge/sipforge-go/sip"
)

// MediaType is the representation carried by implicit REFER notifications.
const MediaType = "message/sipfrag"

var (
	errFragmentMedia = errors.New("REFER report requires SIP/2.0 message/sipfrag")
	errFragment      = errors.New("invalid REFER status fragment")
)

// StatusFragment is an independent snapshot of a refer report. The code
// describes the referred action. Bytes preserves the complete counted body.
type StatusFragment struct {
	StatusCode int
	Reason     string
	Media      sip.MediaType
	Bytes      []byte
}

// NewStatusBody encodes one SIP/2.0 response line followed by CRLF. An empty
// reason uses the standard phrase for the status, if one is defined.
func NewStatusBody(statusCode int, reason string) (*sip.Body, error) {
	if reason == "" {
		reason = sip.DefaultReasonPhrase(statusCode)
	}
	if _, err := sip.NewResponse(statusCode, []byte(reason)); err != nil {
		return nil, err
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\n", statusCode, reason)
	return sip.NewBody(sip.MediaType{Type: []byte("message"), Subtype: []byte("sipfrag")}, wire)
}

// ParseStatusFragment validates the SIP/2.0 response subset in body. It
// returns independent copies of its original bytes and media parameters.
func ParseStatusFragment(body *sip.Body) (StatusFragment, error) {
	if body == nil {
		return StatusFragment{}, errFragment
	}
	media := body.MediaType()
	if !bytes.EqualFold(media.Type, []byte("message")) || !bytes.EqualFold(media.Subtype, []byte("sipfrag")) {
		return StatusFragment{}, errFragmentMedia
	}
	var version bool
	for _, parameter := range media.Parameters {
		if bytes.EqualFold(parameter.Name, []byte("version")) {
			if version || !bytes.Equal(parameter.Value, []byte("2.0")) {
				return StatusFragment{}, errFragmentMedia
			}
			version = true
		}
	}
	wire := body.Bytes()
	line, rest, complete := bytes.Cut(wire, []byte("\r\n"))
	if !complete {
		return StatusFragment{}, errFragment
	}
	code, reason, err := sip.ParseStatusLine(line)
	if err != nil || len(rest) != 0 && !validFragmentRemainder(wire) {
		return StatusFragment{}, errFragment
	}
	return StatusFragment{StatusCode: code, Reason: string(reason), Media: media, Bytes: bytes.Clone(wire)}, nil
}

func validFragmentRemainder(wire []byte) bool {
	parserInput := wire
	if !bytes.Contains(wire, []byte("\r\n\r\n")) {
		if !bytes.HasSuffix(wire, []byte("\r\n")) {
			return false
		}
		// A fragment may end with the last header's CRLF. The envelope
		// decoder needs the optional separating line to delimit its headers.
		parserInput = append(slices.Clone(wire), '\r', '\n')
	}
	var invalid bool
	parser := sip.NewParser(sip.ParserOptions{Diagnostic: func(*sip.ParseError) { invalid = true }})
	message, err := parser.Parse(parserInput, nil)
	if err != nil || invalid {
		return false
	}
	var length uint64
	var haveLength, haveType bool
	seen := make(map[sip.HeaderType]bool, 4)
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if _, err := row.WriteToBuffer(nil); err != nil && !errors.Is(err, io.ErrShortBuffer) {
			return false
		}
		kind := row.Type()
		switch kind {
		case sip.HeaderFrom, sip.HeaderTo, sip.HeaderCallID, sip.HeaderCSeq:
			if seen[kind] {
				return false
			}
			seen[kind] = true
		case sip.HeaderContentLength:
			if haveLength {
				return false
			}
			length, haveLength = row.NumericValue()
		case sip.HeaderContentType:
			if haveType {
				return false
			}
			haveType = true
		}
	}
	size := len(message.Body().Bytes())
	return size == 0 || haveType && haveLength && length == uint64(size)
}

func cloneStatus(status StatusFragment) StatusFragment {
	status.Bytes = bytes.Clone(status.Bytes)
	status.Media.Type = bytes.Clone(status.Media.Type)
	status.Media.Subtype = bytes.Clone(status.Media.Subtype)
	status.Media.Parameters = slices.Clone(status.Media.Parameters)
	for i := range status.Media.Parameters {
		parameter := &status.Media.Parameters[i]
		parameter.Name = bytes.Clone(parameter.Name)
		parameter.Value = bytes.Clone(parameter.Value)
	}
	return status
}
