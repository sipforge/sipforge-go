package sip

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
)

const messageVersion = "SIP/2.0"

var (
	errMessageStartSyntax = errors.New("invalid SIP start line syntax")
	errMessageStatusValue = errors.New("SIP status must be between 100 and 699")
)

type messageStartLine struct {
	method      []byte
	status      int
	reason      []byte
	sipTarget   sipURI
	otherTarget uriValue
	requestWire requestWireProfile
}

// targetURI creates the SIP view on demand so copied metadata points into its
// own inline storage.
func (s *messageStartLine) targetURI() uriValue {
	if target := (*SIPURI)(&s.sipTarget); target.valid() {
		return uriValue{sip: target}
	}
	return s.otherTarget
}

// parseMessageStartLine borrows one physical line without its terminal CRLF.
// It clears any previous metadata, including on failure.
func parseMessageStartLine(src []byte, dst *messageStartLine) error {
	*dst = messageStartLine{}
	if isMessageStatusLine(src) {
		status, reason, err := parseMessageStatusLineText(src)
		if err != nil {
			return err
		}
		dst.status, dst.reason = status, reason
		return nil
	}

	method, rest, found := bytes.Cut(src, []byte(" "))
	if !found || !validMessageToken(method) {
		return fmt.Errorf("%w: invalid request method", errMessageStartSyntax)
	}
	target, version, found := bytes.Cut(rest, []byte(" "))
	if !found || text.CompareFold(version, []byte(messageVersion)) != 0 {
		return fmt.Errorf("%w: expected SIP/2.0 request version", errMessageStartSyntax)
	}
	scheme, _, found := bytes.Cut(target, []byte(":"))
	if !found {
		return fmt.Errorf("%w: missing Request-URI scheme", errMessageStartSyntax)
	}
	if text.CompareFold(scheme, []byte("sip")) == 0 || text.CompareFold(scheme, []byte("sips")) == 0 {
		sipTarget, err := parseSIPURIValue(target, false)
		if err != nil {
			return fmt.Errorf("%w: invalid SIP Request-URI", errMessageStartSyntax)
		}
		dst.sipTarget = sipTarget
	} else {
		otherTarget, err := parseBareURIValue(target, false)
		if err != nil || (otherTarget.opaque != nil && !validAbsoluteOpaqueContent(otherTarget.opaque.content)) {
			return fmt.Errorf("%w: invalid absolute Request-URI", errMessageStartSyntax)
		}
		dst.otherTarget = *otherTarget
	}
	dst.method = slices.Clip(method)
	return nil
}

func isMessageStatusLine(src []byte) bool {
	const prefix = "SIP/"
	return len(src) >= len(prefix) && text.CompareFold(src[:len(prefix)], []byte(prefix)) == 0
}

// parseMessageStatusLine accepts the counted end or one terminal CRLF.
func parseMessageStatusLine(src []byte) (int, []byte, error) {
	src, _ = bytes.CutSuffix(src, []byte("\r\n"))
	return parseMessageStatusLineText(src)
}

func parseMessageStatusLineText(src []byte) (int, []byte, error) {
	version, rest, found := bytes.Cut(src, []byte(" "))
	if !found || text.CompareFold(version, []byte(messageVersion)) != 0 {
		return 0, nil, fmt.Errorf("%w: expected SIP/2.0 response version", errMessageStartSyntax)
	}
	code, reason, found := bytes.Cut(rest, []byte(" "))
	if !found || len(code) != 3 || !uriDigit(code[0]) || !uriDigit(code[1]) || !uriDigit(code[2]) {
		return 0, nil, fmt.Errorf("%w: expected three status digits and a space", errMessageStartSyntax)
	}
	status := int(code[0]-'0')*100 + int(code[1]-'0')*10 + int(code[2]-'0')
	if !validMessageStatus(status) {
		return 0, nil, errMessageStatusValue
	}
	reason = bytes.TrimLeft(reason, " \t")
	if !validMessageReason(reason) {
		return 0, nil, fmt.Errorf("%w: invalid response reason phrase", errMessageStartSyntax)
	}
	return status, slices.Clip(reason), nil
}

func validMessageStatus(status int) bool {
	return status >= 100 && status <= 699
}

func validMessageToken(src []byte) bool {
	if len(src) == 0 {
		return false
	}
	for _, b := range src {
		if !messageTokenByte(b) {
			return false
		}
	}
	return true
}

func messageTokenByte(b byte) bool {
	return uriAlphanum(b) || uriTokenPunctuation(b)
}

func validMessageReason(reason []byte) bool {
	const reserved = ";/?:@&=+$,"
	for len(reason) > 0 {
		b := reason[0]
		size := 1
		switch {
		case b == ' ', b == '\t', uriAlphanum(b), strings.IndexByte(uriUnreservedMarks+reserved, b) >= 0:
		case b == '%':
			if len(reason) < 3 || !uriHex(reason[1]) || !uriHex(reason[2]) {
				return false
			}
			size = 3
		case b >= utf8.RuneSelf:
			_, size = utf8.DecodeRune(reason)
			if size == 1 {
				return false
			}
		default:
			return false
		}
		reason = reason[size:]
	}
	return true
}

// defaultMessageReason uses the response names in RFC 3261 section 21.
func defaultMessageReason(status int) string {
	switch status {
	case 100:
		return "Trying"
	case 180:
		return "Ringing"
	case 181:
		return "Call Is Being Forwarded"
	case 182:
		return "Queued"
	case 183:
		return "Session Progress"
	case 200:
		return "OK"
	case 300:
		return "Multiple Choices"
	case 301:
		return "Moved Permanently"
	case 302:
		return "Moved Temporarily"
	case 305:
		return "Use Proxy"
	case 380:
		return "Alternative Service"
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 402:
		return "Payment Required"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 406, 606:
		return "Not Acceptable"
	case 407:
		return "Proxy Authentication Required"
	case 408:
		return "Request Timeout"
	case 410:
		return "Gone"
	case 413:
		return "Request Entity Too Large"
	case 414:
		return "Request-URI Too Long"
	case 415:
		return "Unsupported Media Type"
	case 416:
		return "Unsupported URI Scheme"
	case 420:
		return "Bad Extension"
	case 421:
		return "Extension Required"
	case 423:
		return "Interval Too Brief"
	case 480:
		return "Temporarily Unavailable"
	case 481:
		return "Call/Transaction Does Not Exist"
	case 482:
		return "Loop Detected"
	case 483:
		return "Too Many Hops"
	case 484:
		return "Address Incomplete"
	case 485:
		return "Ambiguous"
	case 486:
		return "Busy Here"
	case 487:
		return "Request Terminated"
	case 488:
		return "Not Acceptable Here"
	case 491:
		return "Request Pending"
	case 493:
		return "Undecipherable"
	case 500:
		return "Server Internal Error"
	case 501:
		return "Not Implemented"
	case 502:
		return "Bad Gateway"
	case 503:
		return "Service Unavailable"
	case 504:
		return "Server Time-out"
	case 505:
		return "Version Not Supported"
	case 513:
		return "Message Too Large"
	case 600:
		return "Busy Everywhere"
	case 603:
		return "Decline"
	case 604:
		return "Does Not Exist Anywhere"
	default:
		return "Unknown"
	}
}
