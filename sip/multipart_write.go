package sip

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

// RequiredCapacity returns a sufficient destination length for the multipart
// entity, including its delimiter lines. It never calls application writers.
// A CapacityError reports an unavailable or unrepresentable capacity.
func (m *Multipart) RequiredCapacity() (int, error) {
	n, err := requiredMultipartCapacity(m, 0)
	return n, publicMessageCapacityError(err)
}

// WriteToBuffer writes exactly one counted multipart entity into dst.
// Keep the entity, hooks and source bytes stable and separate from dst.
// An insufficient destination returns io.ErrShortBuffer. On failure,
// discard partial output.
func (m *Multipart) WriteToBuffer(dst []byte) (int, error) {
	n, err := writeMultipart(m, dst, 0)
	return n, publicMessageCapacityError(err)
}

func requiredMultipartCapacity(m *Multipart, depth int) (int, error) {
	size, _, err := measureMultipartCapacity(m, depth)
	return size, err
}

// Exact means every successful write has the measured size.
func measureMultipartCapacity(m *Multipart, depth int) (size int, exact bool, err error) {
	var capacities multipartCapacities
	measurement, err := capacities.measure(m, depth)
	return measurement.size, measurement.exact, err
}

type multipartCapacityKey struct {
	body  *Multipart
	depth int
}

type multipartCapacity struct {
	size  int
	exact bool
}

// Memoizing shared nested bodies keeps capacity estimation proportional to
// the graph rather than to its eventual wire expansion. Depth participates
// in the key because the same body can occur at several nesting levels.
type multipartCapacities struct {
	nested map[multipartCapacityKey]multipartCapacity
}

func (c *multipartCapacities) measure(m *Multipart, depth int) (multipartCapacity, error) {
	key := multipartCapacityKey{body: m, depth: depth}
	if measurement, found := c.nested[key]; found {
		return measurement, nil
	}
	w := sipURIWriter{countOnly: true}
	exact := true
	if err := emitMultipart(&w, m, depth, c, &exact); err != nil {
		return multipartCapacity{}, err
	}
	measurement := multipartCapacity{size: w.count, exact: exact}
	if c.nested != nil {
		c.nested[key] = measurement
	}
	return measurement, nil
}

func writeMultipart(m *Multipart, dst []byte, depth int) (int, error) {
	w := sipURIWriter{remaining: dst}
	if err := emitMultipart(&w, m, depth, nil, nil); err != nil {
		return 0, err
	}
	return len(dst) - len(w.remaining), nil
}

func emitMultipart(w *sipURIWriter, m *Multipart, depth int, capacities *multipartCapacities, exact *bool) error {
	if m == nil {
		return errors.New("missing multipart body")
	}
	if depth >= maxMultipartDepth {
		return errors.New("multipart nesting exceeds its limit")
	}
	if m.raw != nil {
		w.put(m.raw)
		return multipartWriterError(w)
	}
	if len(m.parts) == 0 {
		return errors.New("multipart body has no parts")
	}
	declared, err := multipartBoundary(m.media)
	if err != nil {
		return err
	}
	if !bytes.Equal(declared, m.boundary) {
		return errors.New("invalid MIME multipart boundary")
	}
	var markerStorage [72]byte
	marker := append(markerStorage[:0], '-', '-')
	marker = append(marker, m.boundary...)
	// Each part needs its trailing CRLF and at least the closing line.
	trailer := 2 + len(marker) + len("--\r\n")
	for i, part := range m.parts {
		w.put(marker)
		w.put([]byte("\r\n"))
		if err := multipartWriterError(w); err != nil {
			return err
		}
		begin := w.remaining
		if err := emitMultipartPart(w, part, marker, depth+1, trailer, capacities, exact); err != nil {
			return fmt.Errorf("write multipart part %d: %w", i+1, err)
		}
		if !w.countOnly && multipartDelimiterCollision(begin[:len(begin)-len(w.remaining)], marker) {
			return fmt.Errorf("multipart part %d contains its enclosing delimiter prefix", i+1)
		}
		w.put([]byte("\r\n"))
	}
	w.put(marker)
	w.put([]byte("--\r\n"))
	return multipartWriterError(w)
}

type multipartPartMetadata struct {
	media        messageMediaType
	hasMedia     bool
	explicitType bool
	hasLength    bool
	length       int
}

func inspectMultipartPart(part *MultipartPart, marker []byte) (multipartPartMetadata, error) {
	body := part.body.value
	media := body.media
	if body.multipart != nil {
		media = body.multipart.media
	}
	metadata := multipartPartMetadata{
		media:    media,
		hasMedia: len(media.major) != 0 || len(media.subtype) != 0 || len(media.parameters) != 0,
	}
	if metadata.hasMedia {
		if err := validateMultipartWireMedia(media); err != nil {
			return multipartPartMetadata{}, fmt.Errorf("invalid multipart body media type: %w", err)
		}
	}
	effective := media
	hasNonIdentityEncoding := false
	for _, row := range part.headers {
		if !validMultipartFieldName(row.name) {
			return multipartPartMetadata{}, errors.New("invalid MIME part field name")
		}
		if !validMultipartFieldValue(row.name, row.value) {
			return multipartPartMetadata{}, errors.New("invalid MIME part field value")
		}
		switch {
		case text.CompareFold(row.name, []byte("Content-Type")) == 0:
			if metadata.explicitType {
				return multipartPartMetadata{}, errors.New("duplicate MIME part Content-Type")
			}
			explicit, err := parseMultipartMediaType(row.value)
			if err != nil {
				return multipartPartMetadata{}, fmt.Errorf("invalid MIME part Content-Type: %w", err)
			}
			if err := validateMultipartWireMedia(explicit); err != nil {
				return multipartPartMetadata{}, fmt.Errorf("invalid MIME part Content-Type: %w", err)
			}
			if metadata.hasMedia && !equalMessageWireMedia(media, explicit) {
				return multipartPartMetadata{}, errors.New("MIME part Content-Type does not match the body")
			}
			effective = explicit
			metadata.explicitType = true
		case text.CompareFold(row.name, []byte("Content-Length")) == 0:
			if metadata.hasLength {
				return multipartPartMetadata{}, errors.New("duplicate MIME part Content-Length")
			}
			length, err := contentLengthSize(messageHeader(row))
			if err != nil {
				return multipartPartMetadata{}, fmt.Errorf("invalid MIME part Content-Length: %w", err)
			}
			metadata.hasLength, metadata.length = true, length
		case text.CompareFold(row.name, []byte("Content-Transfer-Encoding")) == 0:
			encoding := bytes.Trim(row.value, " \t")
			switch {
			case text.CompareFold(encoding, []byte("7bit")) == 0,
				text.CompareFold(encoding, []byte("8bit")) == 0,
				text.CompareFold(encoding, []byte("binary")) == 0:
			default:
				hasNonIdentityEncoding = true
			}
		}
		if multipartHeaderCollision(row, marker) {
			return multipartPartMetadata{}, errors.New("MIME part header begins with its enclosing delimiter prefix")
		}
	}
	isMultipart := text.CompareFold(effective.major, []byte("multipart")) == 0
	isRFC822 := text.CompareFold(effective.major, []byte("message")) == 0 &&
		text.CompareFold(effective.subtype, []byte("rfc822")) == 0
	implicitRFC822 := !metadata.hasMedia && !metadata.explicitType && part.owner != nil &&
		text.CompareFold(part.owner.media.subtype, []byte("digest")) == 0
	if hasNonIdentityEncoding && (isMultipart || isRFC822 || implicitRFC822) {
		return multipartPartMetadata{}, errors.New("MIME multipart and message/rfc822 require an identity transfer encoding")
	}
	if isMultipart {
		boundary, err := multipartBoundary(effective)
		if err != nil {
			return multipartPartMetadata{}, err
		}
		if bytes.HasPrefix(boundary, marker[2:]) {
			return multipartPartMetadata{}, errors.New("nested multipart boundary starts with its enclosing boundary")
		}
	}
	return metadata, nil
}

func validateMultipartWireMedia(media messageMediaType) error {
	if !validMultipartMediaToken(media.major) || !validMultipartMediaToken(media.subtype) {
		return errors.New("invalid MIME media type or subtype")
	}
	var names map[string]struct{}
	if len(media.parameters) > 1 {
		names = make(map[string]struct{}, len(media.parameters))
	}
	for _, param := range media.parameters {
		if !validMultipartMediaToken(param.name) {
			return errors.New("invalid MIME media parameter name")
		}
		for _, b := range param.value {
			if b > 0x7f || b == '\r' || b == '\n' {
				return errors.New("invalid MIME media parameter value")
			}
		}
		if names != nil {
			name := strings.ToLower(string(param.name))
			if _, duplicate := names[name]; duplicate {
				return errors.New("duplicate MIME media parameter name")
			}
			names[name] = struct{}{}
		}
	}
	return nil
}

func emitMultipartPart(w *sipURIWriter, part *MultipartPart, marker []byte, depth, trailer int, capacities *multipartCapacities, exact *bool) error {
	if part == nil || part.body == nil {
		return errors.New("multipart part has no body")
	}
	body := part.body.value
	metadata, err := inspectMultipartPart(part, marker)
	if err != nil {
		return err
	}

	switch {
	case body.multipart == nil && body.application == nil:
		n := len(body.content)
		if metadata.hasLength && n != metadata.length {
			return errors.New("MIME part body does not match Content-Length")
		}
		if multipartDelimiterCollision(body.content, marker) {
			return errors.New("MIME part payload contains its enclosing delimiter prefix")
		}
		emitMultipartPartHeaders(w, part.headers, metadata, n)
		w.put(body.content)
		return multipartWriterError(w)
	case w.countOnly:
		measurement, err := multipartPayloadCapacity(body, metadata, depth, capacities)
		if err != nil {
			return err
		}
		*exact = *exact && measurement.exact
		emitMultipartPartHeaders(w, part.headers, metadata, measurement.size)
		addMessageWireSize(w, measurement.size)
		return multipartWriterError(w)
	default:
		return emitVariableMultipartPart(w, part.headers, metadata, body, depth, trailer)
	}
}

// The return value locates the generated length digits relative to the
// destination remaining at entry. It is zero when no digits were generated.
func emitMultipartPartHeaders(w *sipURIWriter, headers []Header, metadata multipartPartMetadata, count int) (remaining int) {
	for _, row := range headers {
		w.put(row.name)
		w.put([]byte(": "))
		w.put(row.value)
		w.put([]byte("\r\n"))
	}
	if metadata.hasMedia && !metadata.explicitType {
		w.put([]byte("Content-Type: "))
		writeMultipartMedia(w, metadata.media)
		w.put([]byte("\r\n"))
		if !metadata.hasLength {
			w.put([]byte("Content-Length: "))
			remaining = len(w.remaining)
			var digits [messageDecimalWidth]byte
			w.put(strconv.AppendInt(digits[:0], int64(count), 10))
			w.put([]byte("\r\n"))
		}
	}
	w.put([]byte("\r\n"))
	return remaining
}

func writeMultipartMedia(w *sipURIWriter, media messageMediaType) {
	w.put(media.major)
	w.put([]byte("/"))
	w.put(media.subtype)
	for _, param := range media.parameters {
		w.put([]byte(";"))
		w.put(param.name)
		w.put([]byte("="))
		if validMultipartMediaToken(param.value) {
			w.put(param.value)
		} else {
			putQuotedMediaValue(w, param.value)
		}
	}
}

func multipartPayloadCapacity(body messageBody, metadata multipartPartMetadata, depth int, capacities *multipartCapacities) (multipartCapacity, error) {
	var measurement multipartCapacity
	if body.multipart != nil {
		if capacities.nested == nil {
			capacities.nested = make(map[multipartCapacityKey]multipartCapacity)
		}
		nested, err := capacities.measure(body.multipart, depth)
		if err != nil {
			return multipartCapacity{}, err
		}
		measurement = nested
	} else {
		if body.application.write == nil || body.application.hasMaxBytes && body.application.maxBytes < 0 {
			return multipartCapacity{}, errors.New("invalid application body writer")
		}
		if !body.application.hasMaxBytes {
			return multipartCapacity{}, errMessageSizeUnavailable
		}
		size := body.application.maxBytes
		measurement = multipartCapacity{size: size, exact: size == 0}
	}
	if metadata.hasLength {
		if measurement.exact && metadata.length != measurement.size {
			return multipartCapacity{}, errors.New("MIME part body does not match Content-Length")
		}
		if metadata.length > measurement.size {
			return multipartCapacity{}, errors.New("MIME part Content-Length exceeds its body size bound")
		}
		return multipartCapacity{size: metadata.length, exact: true}, nil
	}
	return measurement, nil
}

func emitVariableMultipartPart(w *sipURIWriter, headers []Header, metadata multipartPartMetadata, body messageBody, depth, trailer int) error {
	part := w.remaining
	lengthRemaining := emitMultipartPartHeaders(w, headers, metadata, 0)
	if w.short || len(w.remaining) < trailer {
		return io.ErrShortBuffer
	}
	space := len(w.remaining) - trailer
	if lengthRemaining != 0 {
		space = multipartPayloadSpace(space)
	}
	if metadata.hasLength {
		if metadata.length > space {
			return io.ErrShortBuffer
		}
		space = metadata.length
	}
	var n int
	var err error
	if body.multipart != nil {
		n, err = writeMultipart(body.multipart, w.remaining[:space:space], depth)
	} else {
		app := body.application
		if app.write == nil || app.hasMaxBytes && app.maxBytes < 0 {
			return errors.New("invalid application body writer")
		}
		if app.hasMaxBytes {
			if metadata.hasLength && metadata.length > app.maxBytes {
				return errors.New("MIME part Content-Length exceeds its body size bound")
			}
			space = min(space, app.maxBytes)
		}
		n, err = app.write(w.remaining[:space:space])
	}
	// The enclosing destination already has room for the declared span.
	if metadata.hasLength && errors.Is(err, io.ErrShortBuffer) {
		return errors.New("MIME part body does not match Content-Length")
	}
	if err != nil {
		return err
	}
	if n < 0 || n > space {
		return errors.New("MIME part writer returned an invalid byte count")
	}
	if metadata.hasLength && n != metadata.length {
		return errors.New("MIME part body does not match Content-Length")
	}
	w.remaining = w.remaining[n:]
	if lengthRemaining != 0 {
		// Insert any additional decimal digits after obtaining the actual
		// body length. The one-digit placeholder avoids sizing the body
		// again and permits an exact-sized destination on a retry.
		var scratch [messageDecimalWidth]byte
		digits := strconv.AppendInt(scratch[:0], int64(n), 10)
		extra := len(digits) - 1
		if len(w.remaining)-trailer < extra {
			return io.ErrShortBuffer
		}
		lengthStart := len(part) - lengthRemaining
		end := len(part) - len(w.remaining)
		copy(part[lengthStart+len(digits):end+extra], part[lengthStart+1:end])
		copy(part[lengthStart:], digits)
		w.remaining = w.remaining[extra:]
	}
	return nil
}

// Leave space for the actual decimal count without reserving more than the
// current destination needs. The part header already holds one digit.
func multipartPayloadSpace(budget int) int {
	var digits [messageDecimalWidth]byte
	for n := budget; ; n-- {
		extra := len(strconv.AppendInt(digits[:0], int64(n), 10)) - 1
		if n <= budget-extra {
			return n
		}
	}
}

func multipartWriterError(w *sipURIWriter) error {
	if w.short {
		if w.countOnly {
			return errMessageSizeOverflow
		}
		return io.ErrShortBuffer
	}
	return nil
}

func multipartDelimiterCollision(payload, marker []byte) bool {
	for {
		if bytes.HasPrefix(payload, marker) {
			return true
		}
		_, rest, found := bytes.Cut(payload, []byte("\r\n"))
		if !found {
			return false
		}
		payload = rest
	}
}

func multipartHeaderCollision(row Header, marker []byte) bool {
	for _, span := range [][]byte{row.name, []byte(": "), row.value} {
		n := min(len(marker), len(span))
		if !bytes.Equal(marker[:n], span[:n]) {
			return false
		}
		marker = marker[n:]
		if len(marker) == 0 {
			return true
		}
	}
	return false
}
