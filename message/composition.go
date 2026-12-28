package message

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	// CompositionNamespace is the namespace of an RFC 3994 document.
	CompositionNamespace = "urn:ietf:params:xml:ns:im-iscomposing"
	// CompositionMediaType is the registered SIP type of a composition body.
	CompositionMediaType = "application/im-iscomposing+xml"
)

// ErrInvalidComposition identifies a structurally or semantically invalid
// composition indication.
var ErrInvalidComposition = errors.New("invalid composition indication")

// Composition describes one activity indication. The zero value indicates
// idle. Empty LastActive and Refresh omit their XML fields. MediaHint's
// presence is implied by nonempty text or explicitly set by HasMediaHint.
// LastActive uses the XML Schema dateTime syntax and Refresh is a positive
// decimal number of seconds. Idle construction omits Refresh.
type Composition struct {
	Active       bool
	LastActive   string
	MediaHint    string
	HasMediaHint bool
	Refresh      string
}

// BuildCompositionXML encodes one indication as an owned UTF-8 XML 1.0
// document. Output is bounded by xmltree.MaxInputBytes.
func BuildCompositionXML(value Composition) ([]byte, error) {
	if len(value.LastActive) > xmltree.MaxInputBytes || len(value.MediaHint) > xmltree.MaxInputBytes || len(value.Refresh) > xmltree.MaxInputBytes {
		return nil, xmltree.ErrLimit
	}
	lastActive, refresh := trimCompositionSpace(value.LastActive), trimCompositionSpace(value.Refresh)
	if value.LastActive != "" && !validCompositionDateTime(lastActive) {
		return nil, fmt.Errorf("%w: invalid lastactive", ErrInvalidComposition)
	}
	if value.Refresh != "" && !validCompositionRefresh(refresh) {
		return nil, fmt.Errorf("%w: invalid refresh", ErrInvalidComposition)
	}
	if !validCompositionText(value.MediaHint) {
		return nil, fmt.Errorf("%w: invalid contenttype text", ErrInvalidComposition)
	}
	state := "idle"
	if value.Active {
		state = "active"
	}
	output := compositionXMLBuffer{}
	output.buffer.WriteString(xml.Header)
	encoder := xml.NewEncoder(&output)
	root := xml.StartElement{Name: xml.Name{Local: "isComposing"}, Attr: []xml.Attr{
		{Name: xml.Name{Local: "xmlns"}, Value: CompositionNamespace},
	}}
	if err := encoder.EncodeToken(root); err != nil {
		return nil, err
	}
	fields := [...]struct {
		name, text string
		include    bool
	}{
		{"state", state, true},
		{"lastactive", lastActive, value.LastActive != ""},
		{"contenttype", value.MediaHint, value.HasMediaHint || value.MediaHint != ""},
		{"refresh", refresh, value.Active && value.Refresh != ""},
	}
	for _, field := range fields {
		if field.include {
			if err := encoder.EncodeElement(field.text, xml.StartElement{Name: xml.Name{Local: field.name}}); err != nil {
				return nil, err
			}
		}
	}
	if err := encoder.EncodeToken(root.End()); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return slices.Clip(output.buffer.Bytes()), nil
}

// BuildCompositionBody constructs an owned SIP body containing the same XML
// bytes as BuildCompositionXML and the registered composition media type.
func BuildCompositionBody(value Composition) (*sip.Body, error) {
	wire, err := BuildCompositionXML(value)
	if err != nil {
		return nil, err
	}
	return sip.NewBody(compositionSIPMedia(), wire)
}

// WriteCompositionBody copies an already-rendered composition body into dst.
// It returns the exact count. A short destination returns io.ErrShortBuffer
// without modifying dst. The source must be a nonempty raw body with the
// registered composition type and UTF-8 encoding.
func WriteCompositionBody(dst []byte, body *sip.Body) (int, error) {
	if body == nil || !compositionBodyMediaMatches(body.MediaType()) {
		return 0, fmt.Errorf("%w: expected a UTF-8 composition body", ErrInvalidComposition)
	}
	content := body.Bytes()
	if len(content) == 0 {
		return 0, fmt.Errorf("%w: expected counted composition XML", ErrInvalidComposition)
	}
	if len(content) > xmltree.MaxInputBytes {
		return 0, xmltree.ErrLimit
	}
	if len(dst) < len(content) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, content), nil
}

func compositionSIPMedia() sip.MediaType {
	return sip.MediaType{Type: []byte("application"), Subtype: []byte("im-iscomposing+xml")}
}

func compositionBodyMediaMatches(media sip.MediaType) bool {
	if !compositionSIPMedia().Match(media, sip.MediaTypeOnly) {
		return false
	}
	if len(media.Parameters) == 0 {
		return true
	}
	return len(media.Parameters) == 1 && bytes.EqualFold(media.Parameters[0].Name, []byte("charset")) &&
		bytes.EqualFold(media.Parameters[0].Value, []byte("UTF-8"))
}

func validCompositionText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}

type compositionXMLBuffer struct{ buffer bytes.Buffer }

func (b *compositionXMLBuffer) Write(value []byte) (int, error) {
	if len(value) > xmltree.MaxInputBytes-b.buffer.Len() {
		return 0, xmltree.ErrLimit
	}
	return b.buffer.Write(value)
}
