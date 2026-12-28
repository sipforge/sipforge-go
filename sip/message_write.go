package sip

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
)

var errMessageSizeUnavailable = errors.New("SIP application body size is unavailable")

type messageWireBody struct {
	media       messageMediaType
	content     []byte
	write       func([]byte) (int, error)
	maxBytes    int
	hasMaxBytes bool
	exactSize   bool
	multipart   *Multipart
}

type messageWireMetadata struct {
	hasMedia         bool
	hasContentType   bool
	hasContentLength bool
	explicitLength   int
}

func requiredMessageCapacity(start *messageStartLine, rows []messageHeader, body messageWireBody) (int, error) {
	return requiredMessageCapacityWithOptions(start, rows, body, nil)
}

func requiredMessageCapacityWithOptions(start *messageStartLine, rows []messageHeader, body messageWireBody, options *HeaderWriteOptions) (int, error) {
	body, err := prepareMessageMultipart(body, rows, true)
	if err != nil {
		return 0, err
	}
	rows, err = prepareTypedWireRows(rows, options)
	if err != nil {
		return 0, err
	}
	metadata, err := assessMessageWireMetadata(rows, body)
	if err != nil {
		return 0, err
	}
	wire := sipURIWriter{countOnly: true}
	if _, _, err := writeMessagePrefix(&wire, start, rows, body, metadata, options); err != nil {
		return 0, err
	}
	count := len(body.content)
	if body.write != nil {
		if !body.hasMaxBytes {
			return 0, errMessageSizeUnavailable
		}
		count = body.maxBytes
		if metadata.hasContentLength {
			count = metadata.explicitLength
		}
	}
	addMessageWireSize(&wire, count)
	if wire.short {
		return 0, errMessageSizeOverflow
	}
	return wire.count, nil
}

func writeMessageEnvelope(dst []byte, start *messageStartLine, rows []messageHeader, body messageWireBody) (int, error) {
	return writeMessageEnvelopeWithOptions(dst, start, rows, body, nil)
}

func writeMessageEnvelopeWithOptions(dst []byte, start *messageStartLine, rows []messageHeader, body messageWireBody, options *HeaderWriteOptions) (int, error) {
	body, err := prepareMessageMultipart(body, rows, false)
	if err != nil {
		return 0, err
	}
	rows, err = prepareTypedWireRows(rows, options)
	if err != nil {
		return 0, err
	}
	metadata, err := assessMessageWireMetadata(rows, body)
	if err != nil {
		return 0, err
	}
	wire := sipURIWriter{remaining: dst}
	lengthRemaining, width, err := writeMessagePrefix(&wire, start, rows, body, metadata, options)
	if err != nil {
		return 0, err
	}
	if wire.short {
		return 0, io.ErrShortBuffer
	}
	if body.write == nil {
		wire.put(body.content)
		if wire.short {
			return 0, io.ErrShortBuffer
		}
		return len(dst) - len(wire.remaining), nil
	}

	space := len(wire.remaining)
	if body.hasMaxBytes {
		space = min(space, body.maxBytes)
	}
	if metadata.hasContentLength {
		if metadata.explicitLength > space {
			return 0, io.ErrShortBuffer
		}
		space = metadata.explicitLength
	}
	count, err := body.write(wire.remaining[:space:space])
	if err != nil {
		if body.multipart != nil && metadata.hasContentLength && errors.Is(err, io.ErrShortBuffer) {
			return 0, errors.New("SIP multipart body does not match Content-Length")
		}
		return 0, fmt.Errorf("write SIP application body: %w", err)
	}
	if count < 0 || count > space {
		return 0, errors.New("SIP application body returned an invalid byte count")
	}
	if metadata.hasContentLength && count != metadata.explicitLength {
		return 0, errors.New("SIP application body does not match Content-Length")
	}
	if count > 0 && !metadata.hasContentType && !metadata.hasMedia {
		return 0, errors.New("nonempty SIP body requires Content-Type")
	}
	end := len(dst) - len(wire.remaining) + count
	if width != 0 {
		var digits [messageDecimalWidth]byte
		length := strconv.AppendInt(digits[:0], int64(count), 10)
		lengthStart := len(dst) - lengthRemaining
		copy(dst[lengthStart+len(length):], dst[lengthStart+width:end])
		copy(dst[lengthStart:], length)
		end -= width - len(length)
	}
	return end, nil
}

func prepareMessageMultipart(body messageWireBody, rows []messageHeader, sizing bool) (messageWireBody, error) {
	m := body.multipart
	if m == nil {
		return body, nil
	}
	if m.raw != nil {
		body.content = m.raw
		return body, nil
	}
	body.write = m.WriteToBuffer
	if sizing || hasMessageExplicitLength(rows) {
		size, exact, err := measureMultipartCapacity(m, 0)
		if !sizing && (errors.Is(err, errMessageSizeUnavailable) || errors.Is(err, errMessageSizeOverflow)) {
			// A declared length still bounds the write when application output
			// has no representable capacity estimate.
			return body, nil
		}
		if err != nil {
			return messageWireBody{}, err
		}
		body.maxBytes, body.hasMaxBytes = size, true
		body.exactSize = exact
	}
	return body, nil
}

func hasMessageExplicitLength(rows []messageHeader) bool {
	for _, row := range rows {
		if isContentLengthName(row.name) {
			return true
		}
	}
	return false
}

func assessMessageWireMetadata(rows []messageHeader, body messageWireBody) (messageWireMetadata, error) {
	if body.write != nil && body.hasMaxBytes && body.maxBytes < 0 {
		return messageWireMetadata{}, errors.New("negative SIP application body size bound")
	}
	metadata := messageWireMetadata{hasMedia: len(body.media.major) > 0 || len(body.media.subtype) > 0 || len(body.media.parameters) > 0}
	if metadata.hasMedia {
		if err := validateMessageWireMedia(body.media); err != nil {
			return messageWireMetadata{}, fmt.Errorf("invalid SIP body media type: %w", err)
		}
	}
	var routing routingWireRows
	for _, row := range rows {
		kind := row.kind
		if kind == messageHeaderGeneric {
			kind = classifyMessageHeader(row.name)
		}
		if !validMessageToken(row.name) || !validHeaderFieldValue(kind, row.value) {
			return messageWireMetadata{}, errors.New("invalid SIP header row")
		}
		switch kind {
		case messageHeaderContentType:
			if metadata.hasContentType {
				return messageWireMetadata{}, errors.New("duplicate SIP Content-Type")
			}
			var media messageMediaType
			if row.kind == messageHeaderContentType && row.entity != nil {
				media = row.entity.media
			} else {
				var err error
				media, err = parseMessageMediaType(row.value)
				if err != nil {
					return messageWireMetadata{}, fmt.Errorf("invalid SIP Content-Type: %w", err)
				}
			}
			if err := validateMessageWireMedia(media); err != nil {
				return messageWireMetadata{}, fmt.Errorf("invalid SIP Content-Type: %w", err)
			}
			if metadata.hasMedia && !equalMessageWireMedia(media, body.media) {
				return messageWireMetadata{}, errors.New("SIP body media type does not match Content-Type")
			}
			metadata.hasContentType = true
		case messageHeaderContentLength:
			if metadata.hasContentLength {
				return messageWireMetadata{}, errors.New("duplicate SIP Content-Length")
			}
			n, err := contentLengthSize(row)
			if err != nil {
				return messageWireMetadata{}, err
			}
			metadata.hasContentLength = true
			metadata.explicitLength = n
		}
		if err := routing.assess(row); err != nil {
			return messageWireMetadata{}, err
		}
	}
	knownLength := metadata.explicitLength
	if body.write == nil {
		knownLength = len(body.content)
		if metadata.hasContentLength && knownLength != metadata.explicitLength {
			return messageWireMetadata{}, errors.New("SIP body does not match Content-Length")
		}
	} else if metadata.hasContentLength && body.hasMaxBytes {
		if body.exactSize && metadata.explicitLength != body.maxBytes {
			return messageWireMetadata{}, errors.New("SIP multipart body does not match Content-Length")
		}
		if metadata.explicitLength > body.maxBytes {
			return messageWireMetadata{}, errors.New("SIP Content-Length exceeds the body size bound")
		}
	}
	if knownLength > 0 && !metadata.hasContentType && !metadata.hasMedia {
		return messageWireMetadata{}, errors.New("nonempty SIP body requires Content-Type")
	}
	return metadata, nil
}

// Every nonnegative int fits in at most 19 decimal digits, even on 64-bit Go.
const messageDecimalWidth = 19

// For generated application lengths the returned offset is measured in bytes
// remaining at the placeholder. The caller converts it to a destination index.
func writeMessagePrefix(wire *sipURIWriter, start *messageStartLine, rows []messageHeader, body messageWireBody, metadata messageWireMetadata, options *HeaderWriteOptions) (lengthRemaining, width int, err error) {
	if start != nil && start.requestWire != requestWireDefault {
		if err := validateStatelessRequestWire(start, rows); err != nil {
			return 0, 0, err
		}
	}
	if err := writeMessageStart(wire, start); err != nil {
		return 0, 0, err
	}
	contactField := messageContactField(start, rows)
	for _, row := range rows {
		if start.requestWire == requestWireStatelessSIPS && row.kind == messageHeaderRoute {
			// Use a local projection so routing snapshots and strict undo keep
			// the original values and independently owned parsed fields.
			address := *row.routing.address
			if (*SIPURI)(&address.sipTarget).valid() {
				address.sipTarget.secure = true
			}
			routing := *row.routing
			routing.address = &address
			row.routing = &routing
		}
		if err := writeHeaderRow(wire, row, contactField, options); err != nil {
			return 0, 0, err
		}
		wire.put([]byte("\r\n"))
	}
	if metadata.hasMedia && !metadata.hasContentType {
		wire.put([]byte(headerProfileName(messageHeaderContentType, options)))
		wire.put([]byte(": "))
		writeMessageMedia(wire, body.media)
		wire.put([]byte("\r\n"))
	}
	if !metadata.hasContentLength {
		wire.put([]byte(headerProfileName(messageHeaderContentLength, options)))
		wire.put([]byte(": "))
		var digits [messageDecimalWidth]byte
		if body.write == nil {
			wire.put(strconv.AppendInt(digits[:0], int64(len(body.content)), 10))
		} else {
			lengthRemaining, width = len(wire.remaining), len(digits)
			if body.hasMaxBytes && body.multipart == nil {
				width = len(strconv.AppendInt(digits[:0], int64(body.maxBytes), 10))
			}
			wire.put(digits[:width])
		}
		wire.put([]byte("\r\n"))
	}
	wire.put([]byte("\r\n"))
	return lengthRemaining, width, nil
}

func writeMessageStart(wire *sipURIWriter, start *messageStartLine) error {
	if start == nil {
		return errors.New("missing SIP start line")
	}
	if len(start.method) == 0 {
		if !validMessageStatus(start.status) || !validMessageReason(start.reason) {
			return errors.New("invalid SIP response line")
		}
		var digits [3]byte
		wire.put([]byte(messageVersion + " "))
		wire.put(strconv.AppendInt(digits[:0], int64(start.status), 10))
		wire.put([]byte(" "))
		wire.put(start.reason)
		wire.put([]byte("\r\n"))
		return nil
	}
	if !validMessageToken(start.method) {
		return errors.New("invalid SIP request method")
	}
	target := start.targetURI()
	if !target.isBare() {
		return errors.New("SIP request requires a valid bare URI")
	}
	if start.requestWire == requestWireStatelessSIPS && target.sip != nil && !target.sip.secure {
		upgraded := *target.sip
		upgraded.secure = true
		target.sip = &upgraded
	}
	wire.put(start.method)
	wire.put([]byte(" "))
	if wire.countOnly {
		n, err := measureMessageRequestTarget(target)
		if err != nil {
			return err
		}
		addMessageWireSize(wire, n)
	} else if !wire.short {
		n, err := target.write(wire.remaining, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest})
		if err != nil {
			return err
		}
		wire.remaining = wire.remaining[n:]
	}
	wire.put([]byte(" " + messageVersion + "\r\n"))
	return nil
}

func addMessageWireSize(wire *sipURIWriter, count int) {
	if count > math.MaxInt-wire.count {
		wire.short = true
		return
	}
	wire.count += count
}

func validateMessageWireMedia(media messageMediaType) error {
	if !validMessageToken(media.major) || !validMessageToken(media.subtype) {
		return errors.New("invalid media type or subtype")
	}
	var names map[string]struct{}
	if len(media.parameters) > 1 {
		names = make(map[string]struct{}, len(media.parameters))
	}
	for _, param := range media.parameters {
		if !validMessageToken(param.name) || !validDecodedMediaParameter(param.value) {
			return errors.New("invalid media parameter")
		}
		if names != nil {
			name := strings.ToLower(string(param.name))
			if _, repeated := names[name]; repeated {
				return errors.New("duplicate media parameter name")
			}
			names[name] = struct{}{}
		}
	}
	return nil
}

func equalMessageWireMedia(a, b messageMediaType) bool {
	if text.CompareFold(a.major, b.major) != 0 || text.CompareFold(a.subtype, b.subtype) != 0 ||
		len(a.parameters) != len(b.parameters) {
		return false
	}
	if slices.EqualFunc(a.parameters, b.parameters, func(a, b messageMediaParameter) bool {
		return text.CompareFold(a.name, b.name) == 0 && bytes.Equal(a.value, b.value)
	}) {
		return true
	}
	values := make(map[string][]byte, len(a.parameters))
	for _, param := range a.parameters {
		values[strings.ToLower(string(param.name))] = param.value
	}
	for _, param := range b.parameters {
		value, found := values[strings.ToLower(string(param.name))]
		if !found || !bytes.Equal(value, param.value) {
			return false
		}
	}
	return true
}

func writeMessageMedia(wire *sipURIWriter, media messageMediaType) {
	wire.put(media.major)
	wire.put([]byte("/"))
	wire.put(media.subtype)
	for _, param := range media.parameters {
		wire.put([]byte(";"))
		wire.put(param.name)
		wire.put([]byte("="))
		if validMessageToken(param.value) {
			wire.put(param.value)
			continue
		}
		putQuotedMediaValue(wire, param.value)
	}
}
