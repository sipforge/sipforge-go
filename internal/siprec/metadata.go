// Package siprec provides SIP recording wire primitives shared by the
// recording and INVITE packages.
package siprec

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	// MetadataSubtype is the corrected MIME subtype for recording metadata.
	MetadataSubtype = "rs-metadata+xml"
	// LegacyMetadataSubtype is the receive-only MIME subtype.
	LegacyMetadataSubtype = "rs-metadata"
	// MetadataDisposition is the disposition type for a recording entity.
	MetadataDisposition = "recording-session"

	// Match the SIP multipart codec's nesting bound.
	metadataMultipartDepth = 32
)

// FindMetadata borrows a single recognized payload without applying outbound
// labeling policy. The legacy type requires explicit opt-in.
func FindMetadata(message sipforge.MessageView, allowLegacy bool) (payload []byte, present bool, err error) {
	metadata, err := scanMetadata(message, allowLegacy, false)
	return metadata.payload, metadata.present, err
}

// MetadataSnapshot retains the presence, length and digest of the counted
// recording metadata to be sent. Its zero value describes an INVITE exchange
// without metadata.
type MetadataSnapshot struct {
	digest  [sha256.Size]byte
	length  int
	present bool
}

// Present reports whether the message carried a recording metadata entity.
func (s MetadataSnapshot) Present() bool { return s.present }

// CaptureMetadata validates outbound MIME labels and snapshots the selected
// metadata bytes. It does not interpret XML or invoke application writers.
func CaptureMetadata(message sipforge.MessageView) (MetadataSnapshot, error) {
	metadata, err := scanMetadata(message, false, true)
	return metadata.snapshot(), err
}

// Check verifies the encoded message's MIME labels, metadata presence and
// counted bytes against the captured values.
func (expected MetadataSnapshot) Check(message sipforge.MessageView) error {
	actual, err := scanMetadata(message, false, true)
	if err != nil {
		return err
	}
	if actual.snapshot() != expected {
		return errors.New("encoded recording exchange changed metadata")
	}
	return nil
}

type metadataCandidate struct {
	payload []byte
	present bool
}

func (c metadataCandidate) snapshot() MetadataSnapshot {
	if !c.present {
		return MetadataSnapshot{}
	}
	return MetadataSnapshot{digest: sha256.Sum256(c.payload), length: len(c.payload), present: true}
}

func scanMetadata(message sipforge.MessageView, allowLegacy, outbound bool) (metadataCandidate, error) {
	if message == nil {
		return metadataCandidate{}, nil
	}
	withBody, ok := message.(interface{ Body() *sip.Body })
	if !ok {
		cloned, err := message.Clone()
		if err != nil {
			return metadataCandidate{}, fmt.Errorf("read recording message body: %w", err)
		}
		message, withBody = cloned, cloned
	}
	body := withBody.Body()
	media, err := effectiveEntityMedia(message, body.MediaType(), true)
	if err != nil {
		return metadataCandidate{}, err
	}
	scan := metadataScan{allowLegacy: allowLegacy, outbound: outbound}
	if err := scan.inspect(body, media, message, 0); err != nil {
		return metadataCandidate{}, err
	}
	if outbound && scan.metadata.present && scan.hasSDP && !isMedia(media, "multipart", "mixed") {
		return metadataCandidate{}, errors.New("recording metadata with SDP requires multipart/mixed")
	}
	return scan.metadata, nil
}

type metadataScan struct {
	allowLegacy bool
	outbound    bool
	metadata    metadataCandidate
	hasSDP      bool
	empty       map[*sip.Multipart]int
}

func (s *metadataScan) inspect(body *sip.Body, media sip.MediaType, headers entityHeaders, depth int) error {
	switch {
	case isMedia(media, "application", LegacyMetadataSubtype), isMedia(media, "application", MetadataSubtype):
		if equalMIMEName(media.Subtype, LegacyMetadataSubtype) {
			if s.outbound {
				return errors.New("legacy recording metadata media type is receive-only")
			}
			if !s.allowLegacy {
				return nil
			}
		}
		if s.metadata.present {
			return errors.New("multiple recording metadata entities")
		}
		if s.outbound {
			if err := checkMetadataDisposition(headers); err != nil {
				return err
			}
		}
		s.metadata = metadataCandidate{payload: body.Bytes(), present: true}
	case s.outbound && isMedia(media, "application", "sdp"):
		s.hasSDP = true
	case equalMIMEName(media.Type, "multipart"):
		return s.inspectMultipart(body, media, depth)
	}
	return nil
}

func (s *metadataScan) inspectMultipart(body *sip.Body, media sip.MediaType, depth int) error {
	if depth >= metadataMultipartDepth {
		return errors.New("recording MIME multipart nesting exceeds the limit")
	}
	parts, err := body.Multipart()
	if err == nil && parts == nil {
		// A body may defer its media type to the enclosing Content-Type field.
		parts, err = sip.ParseMultipart(body.Bytes(), media)
	}
	if err != nil {
		return fmt.Errorf("read recording MIME multipart: %w", err)
	}
	if previous, ok := s.empty[parts]; ok && previous >= depth {
		return nil
	}
	constructed := parts.Raw() == nil
	wasPresent := s.metadata.present
	for i := range parts.PartCount() {
		part := parts.PartAt(i)
		partBody := part.Body()
		partMedia := partBody.MediaType()
		if constructed {
			partMedia, err = effectiveEntityMedia(part, partMedia, false)
			if err != nil {
				return err
			}
		}
		if err := s.inspect(partBody, partMedia, part, depth+1); err != nil {
			return err
		}
	}
	// Constructed entities may share a subtree. Cache scans without metadata
	// only, since a second occurrence of metadata is ambiguous.
	if constructed && s.metadata.present == wasPresent {
		if s.empty == nil {
			s.empty = make(map[*sip.Multipart]int)
		}
		s.empty[parts] = depth
	}
	return nil
}

type entityHeaders interface {
	HeaderCount() int
	HeaderAt(int) (sip.Header, bool)
}

func checkMetadataDisposition(headers entityHeaders) error {
	found := false
	for i := range headers.HeaderCount() {
		row, _ := headers.HeaderAt(i)
		if !equalMIMEName(row.WireName(), "Content-Disposition") {
			continue
		}
		if found {
			return errors.New("multiple Content-Disposition fields on recording metadata")
		}
		found = true
		value := row.Value()
		token, _, _ := bytes.Cut(value, []byte(";"))
		if !equalMIMEName(bytes.Trim(token, " \t"), MetadataDisposition) {
			return errors.New("recording metadata requires recording-session disposition")
		}
		if _, err := sip.ParseHeaderParameters(value[len(token):]); err != nil {
			return errors.New("invalid recording metadata disposition parameters")
		}
	}
	if !found {
		return errors.New("recording metadata requires recording-session disposition")
	}
	return nil
}

func effectiveEntityMedia(headers entityHeaders, bodyMedia sip.MediaType, sipMessage bool) (sip.MediaType, error) {
	var explicit sip.MediaType
	for i := range headers.HeaderCount() {
		row, _ := headers.HeaderAt(i)
		if !contentTypeName(row.WireName(), sipMessage) {
			continue
		}
		if len(explicit.Type) != 0 {
			return sip.MediaType{}, errors.New("multiple Content-Type fields in a recording entity")
		}
		var ok bool
		if explicit, ok = row.ContentType(); !ok {
			parsed, count, err := sip.ParseHeaderValue([]byte("Content-Type"), row.Value())
			explicit, ok = parsed.ContentType()
			if err != nil || !ok || count != len(row.Value()) {
				return sip.MediaType{}, errors.New("invalid Content-Type field in a recording entity")
			}
		}
	}
	if len(bodyMedia.Type) == 0 {
		return explicit, nil
	}
	if len(explicit.Type) != 0 && !sameMedia(bodyMedia, explicit) {
		return sip.MediaType{}, errors.New("recording entity body conflicts with Content-Type")
	}
	return bodyMedia, nil
}

func sameMedia(a, b sip.MediaType) bool {
	if text.CompareFold(a.Type, b.Type) != 0 || text.CompareFold(a.Subtype, b.Subtype) != 0 ||
		len(a.Parameters) != len(b.Parameters) {
		return false
	}
	if len(a.Parameters) == 0 {
		return true
	}
	values := make(map[string][]byte, len(a.Parameters))
	for _, parameter := range a.Parameters {
		values[strings.ToLower(string(parameter.Name))] = parameter.Value
	}
	for _, parameter := range b.Parameters {
		name := strings.ToLower(string(parameter.Name))
		if value, ok := values[name]; !ok || !bytes.Equal(value, parameter.Value) {
			return false
		}
		delete(values, name)
	}
	return true
}

func contentTypeName(name []byte, sipMessage bool) bool {
	return equalMIMEName(name, "Content-Type") || sipMessage && equalMIMEName(name, "c")
}

func isMedia(media sip.MediaType, mediaType, subtype string) bool {
	return equalMIMEName(media.Type, mediaType) && equalMIMEName(media.Subtype, subtype)
}

func equalMIMEName(value []byte, expected string) bool {
	return text.CompareFold(value, []byte(expected)) == 0
}
