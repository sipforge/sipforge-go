package recording

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/xmltree"
)

const (
	// MetadataNamespace is the XML namespace for SIP recording metadata.
	MetadataNamespace = "urn:ietf:params:xml:ns:recording:1"
	xmlNamespace      = "http://www.w3.org/XML/1998/namespace"
	xmlnsNamespace    = "http://www.w3.org/2000/xmlns/"
)

// ErrInvalidMetadata identifies malformed recording XML or modeled fields.
var ErrInvalidMetadata = errors.New("invalid recording metadata")

// MetadataMode describes how one recording document relates to the baseline.
type MetadataMode string

const (
	// MetadataComplete describes a complete recording snapshot.
	MetadataComplete MetadataMode = "complete"
	// MetadataPartial describes changes relative to the application baseline.
	MetadataPartial MetadataMode = "partial"
)

// MetadataStream represents the ID and optional session ID and media label
// of a stream. Identifiers and labels are opaque strings.
type MetadataStream struct {
	ID, SessionID, Label string
}

// MetadataDocument holds independently owned fields of one recording XML
// document. Read or modify Streams according to the application's ownership
// rules. The lexical tree and the typed fields are separate snapshots.
type MetadataDocument struct {
	Mode    MetadataMode
	Streams []MetadataStream
	root    *xmltree.Element
}

// Root returns an independent lexical tree, including unmodeled content and
// foreign extensions. A zero MetadataDocument returns nil.
func (d MetadataDocument) Root() *xmltree.Element { return d.root.Clone() }

// ParseMetadata parses a counted SIP recording document with an explicit XML
// 1.0 UTF-8 declaration. The result owns its storage. The typed projection
// includes the mode and streams in document order. The application owns
// identity, baseline, and merge decisions.
func ParseMetadata(payload []byte) (MetadataDocument, error) {
	if len(payload) > xmltree.MaxInputBytes {
		return MetadataDocument{}, fmt.Errorf("%w: %w", ErrInvalidMetadata, xmltree.ErrLimit)
	}
	root, names, err := parseRecordingXML(bytes.Clone(payload), "recording")
	if err != nil {
		return MetadataDocument{}, err
	}
	if !hasUTF8Declaration(payload) {
		return MetadataDocument{}, metadataError("missing UTF-8 declaration")
	}
	result := MetadataDocument{Mode: MetadataComplete, root: root}
	modeSet := false
	for _, node := range root.Children() {
		switch names[node] {
		case "datamode":
			if modeSet || len(node.Children()) != 0 {
				return MetadataDocument{}, metadataError("invalid or repeated datamode")
			}
			modeSet = true
			result.Mode = MetadataMode(strings.Trim(decodeRecordingText(node.Content, false), " \t\r\n"))
			if result.Mode != MetadataComplete && result.Mode != MetadataPartial {
				return MetadataDocument{}, metadataError("invalid datamode")
			}
		case "stream":
			stream, err := readMetadataStream(node, names)
			if err != nil {
				return MetadataDocument{}, err
			}
			result.Streams = append(result.Streams, stream)
		}
	}
	return result, nil
}

func readMetadataStream(node *xmltree.Element, names map[*xmltree.Element]string) (MetadataStream, error) {
	var stream MetadataStream
	for _, attribute := range node.Attributes() {
		switch string(attribute.Name) {
		case "stream_id":
			stream.ID = decodeRecordingText(attribute.Value, true)
		case "session_id":
			stream.SessionID = decodeRecordingText(attribute.Value, true)
		}
	}
	if strings.Trim(stream.ID, " \t\r\n") == "" {
		return MetadataStream{}, metadataError("missing stream_id")
	}
	if len(node.Content) != 0 {
		return MetadataStream{}, metadataError("unexpected stream text")
	}
	labelSet := false
	for _, child := range node.Children() {
		if names[child] != "label" {
			continue
		}
		if labelSet || len(child.Children()) != 0 {
			return MetadataStream{}, metadataError("invalid or repeated stream label")
		}
		labelSet = true
		stream.Label = decodeRecordingText(child.Content, false)
	}
	return stream, nil
}

// NewSnapshotRequest returns counted UTF-8 XML for a request for a complete
// snapshot. An empty reason omits the optional requestreason. The caller
// submits this payload as recording metadata in its own SIP transaction.
func NewSnapshotRequest(reason string) ([]byte, error) {
	if len(reason) > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, xmltree.ErrLimit)
	}
	if !utf8.ValidString(reason) {
		return nil, metadataError("invalid UTF-8 snapshot reason")
	}
	for _, r := range reason {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff {
			return nil, metadataError("invalid XML character in snapshot reason")
		}
	}
	root := &xmltree.Element{Name: []byte("requestsnapshot")}
	if err := root.AppendAttribute(&xmltree.Attribute{Name: []byte("xmlns"), Value: []byte(MetadataNamespace)}); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
	}
	if reason != "" {
		var escaped bytes.Buffer
		// Encode leading spaces so the lexical parser retains the string
		// independently of its treatment of indentation.
		text := strings.TrimLeft(reason, " ")
		for range len(reason) - len(text) {
			escaped.WriteString("&#32;")
		}
		if err := xml.EscapeText(&escaped, []byte(text)); err != nil {
			return nil, err
		}
		if err := root.AppendChild(&xmltree.Element{Name: []byte("requestreason"), Content: escaped.Bytes()}); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
		}
	}
	size, err := root.EncodedSize(true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
	}
	if size > xmltree.MaxInputBytes {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, xmltree.ErrLimit)
	}
	out := make([]byte, size)
	count, err := root.MarshalTo(out, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
	}
	return out[:count], nil
}

// ParseSnapshotRequest reads a counted SIP recording snapshot request. It
// returns the decoded optional reason, or the empty string if omitted. The
// result owns its bytes. An XML declaration, if supplied, must use UTF-8.
func ParseSnapshotRequest(payload []byte) (reason string, err error) {
	root, names, err := parseRecordingXML(payload, "requestsnapshot")
	if err != nil {
		return "", err
	}
	reasonSet := false
	for _, child := range root.Children() {
		switch names[child] {
		case "":
			// Foreign extensions are independent of the reason.
		case "requestreason":
			if reasonSet || len(child.Children()) != 0 {
				return "", metadataError("invalid or repeated requestreason")
			}
			reasonSet = true
			reason = decodeRecordingText(child.Content, false)
		default:
			return "", metadataError("unexpected snapshot request child")
		}
	}
	return reason, nil
}

func metadataError(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidMetadata, reason) }

// parseRecordingXML applies the lexical parser's counted limits before
// resolving qualified names. Callers may select the modeled direct children
// while keeping other content in its original lexical form.
func parseRecordingXML(payload []byte, localName string) (*xmltree.Element, map[*xmltree.Element]string, error) {
	root, err := xmltree.ParseWithOptions(payload, xmltree.ParseOptions{CaseSensitiveEndTags: true})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
	}
	scope := recordingXMLScope{
		bindings: map[string]string{"xml": xmlNamespace},
		names:    make(map[*xmltree.Element]string),
	}
	if err := scope.visit(root); err != nil {
		return nil, nil, err
	}
	if scope.names[root] != localName || len(root.Content) != 0 {
		return nil, nil, metadataError("unexpected recording document root")
	}
	for node, name := range scope.names {
		if node != root && name == localName {
			return nil, nil, metadataError("repeated recording document root")
		}
	}
	return root, scope.names, nil
}

// The lexical parser has already validated the declaration, including order
// and values of any pseudo-attributes. Here we only require its encoding.
func hasUTF8Declaration(payload []byte) bool {
	payload = bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf})
	rest, ok := bytes.CutPrefix(payload, []byte("<?xml"))
	if !ok || len(rest) == 0 || !strings.ContainsRune(" \t\r\n", rune(rest[0])) {
		return false
	}
	declaration, _, _ := bytes.Cut(rest, []byte("?>"))
	return bytes.Contains(declaration, []byte("encoding"))
}

type recordingXMLScope struct {
	bindings map[string]string
	names    map[*xmltree.Element]string
}

func (s *recordingXMLScope) visit(node *xmltree.Element) error {
	attributes := node.Attributes()
	var undo []struct{ prefix, previous string }
	for _, attribute := range attributes {
		prefix, local, ok := recordingQName(attribute.Name)
		if !ok {
			return metadataError("invalid attribute name")
		}
		if prefix == "xmlns" || prefix == "" && local == "xmlns" {
			declared := ""
			if prefix == "xmlns" {
				declared = local
			}
			uri := decodeRecordingText(attribute.Value, true)
			if declared == "xmlns" || uri == xmlnsNamespace || (declared == "xml") != (uri == xmlNamespace) || declared != "" && uri == "" {
				return metadataError("invalid namespace declaration")
			}
			undo = append(undo, struct{ prefix, previous string }{declared, s.bindings[declared]})
			s.bindings[declared] = uri
		}
	}
	prefix, local, ok := recordingQName(node.Name)
	space := s.bindings[prefix]
	if !ok || prefix == "xmlns" || prefix != "" && space == "" {
		return metadataError("invalid element namespace")
	}
	if space == MetadataNamespace {
		s.names[node] = local
	}
	if err := s.checkAttributes(attributes); err != nil {
		return err
	}
	for _, child := range node.Children() {
		if err := s.visit(child); err != nil {
			return err
		}
	}
	for _, binding := range slices.Backward(undo) {
		if binding.previous == "" {
			delete(s.bindings, binding.prefix)
		} else {
			s.bindings[binding.prefix] = binding.previous
		}
	}
	return nil
}

func (s *recordingXMLScope) checkAttributes(attributes []*xmltree.Attribute) error {
	var qualified map[xml.Name]struct{}
	for _, attribute := range attributes {
		prefix, local, _ := bytes.Cut(attribute.Name, []byte(":"))
		if len(local) == 0 || bytes.Equal(prefix, []byte("xmlns")) {
			continue
		}
		space := s.bindings[string(prefix)]
		if space == "" {
			return metadataError("undeclared attribute namespace")
		}
		name := xml.Name{Space: space, Local: string(local)}
		if _, ok := qualified[name]; ok {
			return metadataError("duplicate expanded attribute name")
		}
		if qualified == nil {
			qualified = make(map[xml.Name]struct{})
		}
		qualified[name] = struct{}{}
	}
	return nil
}

func recordingQName(name []byte) (prefix, local string, ok bool) {
	first, rest, qualified := bytes.Cut(name, []byte(":"))
	if !qualified {
		return "", string(first), true
	}
	if len(first) == 0 || len(rest) == 0 || bytes.ContainsRune(rest, ':') {
		return "", "", false
	}
	_, width := utf8.DecodeRune(rest)
	if _, err := xmltree.NewElement(rest[:width]); err != nil {
		return "", "", false
	}
	return string(first), string(rest), true
}

func decodeRecordingText(raw []byte, attribute bool) string {
	markers := "&\r"
	if attribute {
		markers += "\n\t"
	}
	index := bytes.IndexAny(raw, markers)
	if index < 0 {
		return string(raw)
	}
	var value strings.Builder
	value.Grow(len(raw))
	for index >= 0 {
		value.Write(raw[:index])
		marker := raw[index]
		raw = raw[index+1:]
		switch marker {
		case '&':
			var reference []byte
			reference, raw, _ = bytes.Cut(raw, []byte(";"))
			value.WriteRune(recordingReference(reference))
		case '\r':
			raw = bytes.TrimPrefix(raw, []byte("\n"))
			if attribute {
				value.WriteByte(' ')
			} else {
				value.WriteByte('\n')
			}
		default:
			value.WriteByte(' ')
		}
		index = bytes.IndexAny(raw, markers)
	}
	value.Write(raw)
	return value.String()
}

// The lexical parser has already checked XML reference grammar and range.
func recordingReference(reference []byte) rune {
	switch string(reference) {
	case "amp":
		return '&'
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "apos":
		return '\''
	case "quot":
		return '"'
	}
	digits, base := reference[1:], 10
	if digits[0] == 'x' {
		digits, base = digits[1:], 16
	}
	codepoint, _ := strconv.ParseUint(string(digits), base, 32)
	return rune(codepoint)
}
