package sip

import (
	"bytes"

	"github.com/sipforge/sipforge-go/internal/framing"
)

// FramingMode selects how to interpret the supplied extent.
type FramingMode uint8

const (
	FramingStream   FramingMode = iota // Select the first SIP frame at the start of a stream prefix.
	FramingDatagram                    // Report the byte length of a complete packet.
)

// Limits bounds the selected SIP message. A zero field selects its default.
// Negative values are invalid. The header budget is capped by the message
// budget. The defaults are 64 KiB for the start line, header rows and
// separator together, and 1 MiB for the entire selected message.
type Limits struct {
	MaxHeaderBytes  int
	MaxMessageBytes int
}

// FrameErrorKind distinguishes framing errors from an incomplete stream prefix.
type FrameErrorKind uint8

const (
	FrameIncomplete    FrameErrorKind = FrameErrorKind(framing.FrameIncomplete)    // The stream prefix needs more bytes.
	FrameMissingLength FrameErrorKind = FrameErrorKind(framing.FrameMissingLength) // The stream header section has no Content-Length.
	FrameInvalidLength FrameErrorKind = FrameErrorKind(framing.FrameInvalidLength) // Content-Length is malformed or repeated.
	FrameTooLarge      FrameErrorKind = FrameErrorKind(framing.FrameTooLarge)      // The header section or selected message exceeds its budget.
	FrameTruncated     FrameErrorKind = FrameErrorKind(framing.FrameTruncated)     // A complete packet or ended stream contains a partial SIP message.
	FrameInvalidMode   FrameErrorKind = FrameErrorKind(framing.FrameInvalidMode)   // The framing mode is unknown.
	FrameInvalidLimits FrameErrorKind = FrameErrorKind(framing.FrameInvalidLimits) // A supplied byte limit is negative.
)

// FrameError reports why a SIP extent could not be selected.
type FrameError struct {
	Kind FrameErrorKind
}

// Error describes the framing failure.
func (e *FrameError) Error() string {
	switch e.Kind {
	case FrameIncomplete:
		return "incomplete SIP stream frame"
	case FrameMissingLength:
		return "missing SIP stream Content-Length"
	case FrameInvalidLength:
		return "invalid or repeated SIP Content-Length"
	case FrameTooLarge:
		return "SIP message exceeds its framing budget"
	case FrameTruncated:
		return "truncated SIP datagram message"
	case FrameInvalidMode:
		return "invalid SIP framing mode"
	case FrameInvalidLimits:
		return "invalid SIP framing limits"
	default:
		return "invalid SIP frame"
	}
}

// FrameLength returns the byte length of the first frame starting at src[0].
// In stream mode, skip any leading CRLF pairs before calling and keep the
// unconsumed suffix for the next call. In datagram mode it reports len(src)
// without reading SIP fields or applying limits. Use DatagramMessageLength
// to select the SIP extent of a packet before passing it to Parse.
// The function does not modify src and returns zero on failure.
func FrameLength(src []byte, mode FramingMode, limits Limits) (int, error) {
	switch mode {
	case FramingStream:
		return framedMessageLength(src, limits, true)
	case FramingDatagram:
		return len(src), nil
	default:
		return 0, &FrameError{Kind: FrameInvalidMode}
	}
}

// DatagramMessageLength selects the SIP extent in a complete packet. A
// present Content-Length declares the exact body extent and any extra packet
// bytes are excluded. Without Content-Length the entire packet is selected.
// Pass src[:n:n] to Parse on success. A failure returns zero.
func DatagramMessageLength(src []byte, limits Limits) (int, error) {
	return framedMessageLength(src, limits, false)
}

func framedMessageLength(src []byte, limits Limits, stream bool) (int, error) {
	headerLimit, messageLimit, ok := framing.Limits(limits.MaxHeaderBytes, limits.MaxMessageBytes)
	if !ok {
		return 0, &FrameError{Kind: FrameInvalidLimits}
	}
	const separator = framing.Separator
	end := bytes.Index(src[:min(len(src), headerLimit)], []byte(separator))
	if end < 0 {
		switch {
		case len(src) > headerLimit, stream && len(src) == headerLimit:
			return 0, &FrameError{Kind: FrameTooLarge}
		case stream:
			return 0, &FrameError{Kind: FrameIncomplete}
		default:
			return 0, &FrameError{Kind: FrameTruncated}
		}
	}
	bodyStart := end + len(separator)
	// The range includes the terminal CRLF of the last physical header,
	// keeping the empty line and the body out of the header scanner.
	length, present, failure := framing.ContentLength(src[:end+2], messageLimit-bodyStart)
	if failure != 0 {
		return 0, &FrameError{Kind: FrameErrorKind(failure)}
	}
	if !present {
		if stream {
			return 0, &FrameError{Kind: FrameMissingLength}
		}
		if len(src) > messageLimit {
			return 0, &FrameError{Kind: FrameTooLarge}
		}
		return len(src), nil
	}
	if length > len(src)-bodyStart {
		if stream {
			return 0, &FrameError{Kind: FrameIncomplete}
		}
		return 0, &FrameError{Kind: FrameTruncated}
	}
	return bodyStart + length, nil
}
