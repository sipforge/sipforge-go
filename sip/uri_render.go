package sip

import (
	"errors"
	"io"
	"math"
	"net/netip"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/text"
)

type uriContext uint8

const (
	uriOther uriContext = iota
	uriRequest
	uriFromTo
	uriContact
	uriRoute
)

type uriProtocolField uint8

const (
	uriProtocolRequest uriProtocolField = iota
	uriProtocolFromTo
	uriProtocolRegistrationContact
	uriProtocolRedirectionContact
	uriProtocolDialogContact
	uriProtocolRoute
	uriProtocolRecordRoute
)

type uriRenderMask uint8

const (
	uriRenderPort uriRenderMask = 1 << iota
	uriRenderTransport
	uriRenderMaddr
	uriRenderTTL
	uriRenderLR
	uriRenderMethod
	uriRenderHeaders
)

const (
	uriRenderRouteFields   = uriRenderPort | uriRenderTransport | uriRenderMaddr | uriRenderLR
	uriRenderContactFields = uriRenderPort | uriRenderTransport | uriRenderMaddr | uriRenderTTL | uriRenderHeaders
	uriRenderOtherFields   = uriRenderRouteFields | uriRenderTTL | uriRenderMethod | uriRenderHeaders
)

func (u *sipURI) writeSIPURI(dst []byte, context uriContext, includeFromToPort bool) (int, error) {
	mask, ok := uriUtilityRenderMask(context, includeFromToPort)
	if !ok {
		return 0, errors.New("invalid SIP URI rendering context")
	}
	return u.writeURIFields(dst, mask)
}

func uriUtilityRenderMask(context uriContext, includeFromToPort bool) (uriRenderMask, bool) {
	switch context {
	case uriOther:
		return uriRenderOtherFields, true
	case uriRequest:
		return uriRenderRouteFields | uriRenderTTL, true
	case uriFromTo:
		if includeFromToPort {
			return uriRenderPort, true
		}
		return 0, true
	case uriContact:
		return uriRenderContactFields, true
	case uriRoute:
		return uriRenderRouteFields, true
	default:
		return 0, false
	}
}

func (u *sipURI) writeProtocolSIPURI(dst []byte, field uriProtocolField) (int, error) {
	mask, err := u.validatedProtocolRenderMask(field)
	if err != nil {
		return 0, err
	}
	return u.writeURIFields(dst, mask)
}

func (u *sipURI) validatedProtocolRenderMask(field uriProtocolField) (uriRenderMask, error) {
	var mask uriRenderMask
	switch field {
	case uriProtocolRequest:
		mask = uriRenderRouteFields | uriRenderTTL
	case uriProtocolFromTo:
	case uriProtocolRegistrationContact, uriProtocolRedirectionContact:
		mask = uriRenderContactFields
	case uriProtocolDialogContact, uriProtocolRoute, uriProtocolRecordRoute:
		mask = uriRenderRouteFields
	default:
		return 0, errors.New("invalid SIP URI protocol field")
	}

	if !u.protocolURIParametersUnique() {
		return 0, errors.New("repeated SIP URI protocol parameter")
	}
	for _, parameter := range u.parameters {
		name, required := uriParameterRendering(parameter.name.value)
		if name != "" && (required == 0 || mask&required != 0) && !validURIProtocolParameter(name, parameter) {
			return 0, errors.New("invalid recognized SIP URI protocol parameter")
		}
	}
	if err := u.validateSIPURITransportParameters(mask); err != nil {
		return 0, err
	}
	return mask, nil
}

func validURIProtocolParameter(name string, parameter uriPair) bool {
	switch name {
	case "lr":
		return !parameter.hasValue
	case "maddr":
		_, err := parseURIHost(parameter.value.raw)
		return err == nil
	case "ttl":
		// The parser checks the decoded number and the writer emits digits.
		return parameter.hasValue
	default:
		if len(parameter.value.value) == 0 {
			return false
		}
		for _, b := range parameter.value.value {
			if !uriAlphanum(b) && !uriTokenPunctuation(b) {
				return false
			}
		}
		return true
	}
}

func uriTokenPunctuation(b byte) bool {
	switch b {
	case '-', '.', '!', '%', '*', '_', '+', '`', '\'', '~':
		return true
	default:
		return false
	}
}

func (u *sipURI) protocolURIParametersUnique() bool {
	if len(u.parameters) < 2 {
		return true
	}
	seen := make(map[string]struct{}, len(u.parameters))
	for _, parameter := range u.parameters {
		key := protocolURIComponentKey(parameter.name, true)
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

func (u *sipURI) validateSIPURITransportParameters(mask uriRenderMask) error {
	var explicit *uriPair
	if mask&uriRenderTransport != 0 {
		explicit = u.firstURIParameter("transport")
	}
	explicitUDP := explicit != nil && text.CompareFold(explicit.value.value, []byte("udp")) == 0
	if u.secure && explicitUDP {
		return errors.New("SIPS URI cannot select UDP")
	}
	if !u.ttlPresent || mask&uriRenderTTL == 0 {
		return nil
	}
	if u.secure || (explicit != nil && !explicitUDP) {
		return errors.New("SIP URI TTL requires UDP")
	}
	maddr := u.firstURIParameter("maddr")
	if maddr == nil {
		return errors.New("SIP URI TTL requires an maddr parameter")
	}
	host, err := parseURIHost(maddr.value.raw)
	if err != nil {
		return errors.New("SIP URI TTL requires a valid multicast maddr")
	}
	if host.ip.IsValid() && !host.ip.IsMulticast() {
		return errors.New("SIP URI TTL requires a multicast maddr")
	}
	return nil
}

func (u *sipURI) validateSIPURITransport(transport string, reliable bool, resolvedMaddr netip.Addr) error {
	if err := u.validateSIPURITransportParameters(uriRenderTransport | uriRenderTTL); err != nil {
		return err
	}
	if u.secure && (!reliable || text.CompareFold([]byte(transport), []byte("udp")) == 0) {
		return errors.New("SIPS URI requires a reliable transport")
	}
	if u.ttlPresent && (text.CompareFold([]byte(transport), []byte("udp")) != 0 || !resolvedMaddr.IsMulticast()) {
		return errors.New("SIP URI TTL requires UDP and a multicast maddr")
	}
	return nil
}

func (u *sipURI) writeURIFields(dst []byte, mask uriRenderMask) (int, error) {
	writer := u.emitURIFields(sipURIWriter{remaining: dst}, mask)
	if writer.short {
		return 0, io.ErrShortBuffer
	}
	return len(dst) - len(writer.remaining), nil
}

func (u *sipURI) emitURIFields(writer sipURIWriter, mask uriRenderMask) sipURIWriter {
	if u.secure {
		writer.put([]byte("sips:"))
	} else {
		writer.put([]byte("sip:"))
	}
	if u.user.raw != nil {
		writer.put(u.user.raw)
		if u.password.raw != nil {
			writer.put([]byte(":"))
			writer.put(u.password.raw)
		}
		writer.put([]byte("@"))
	}
	if u.host.ip.Is6() {
		writer.put([]byte("["))
		writer.put(u.host.text)
		writer.put([]byte("]"))
	} else {
		writer.put(u.host.text)
	}
	if u.port != 0 && mask&uriRenderPort != 0 {
		var digits [5]byte
		writer.put([]byte(":"))
		writer.put(strconv.AppendUint(digits[:0], uint64(u.port), 10))
	}
	for _, parameter := range u.parameters {
		name, required := uriParameterRendering(parameter.name.value)
		if required != 0 && mask&required == 0 {
			continue
		}
		writer.put([]byte(";"))
		if name == "" {
			writer.put(parameter.name.raw)
		} else {
			writer.put([]byte(name))
		}
		if parameter.hasValue {
			writer.put([]byte("="))
			if required == uriRenderTTL {
				var digits [3]byte
				value, _, _ := text.ParseUintPrefix(parameter.value.value)
				writer.put(strconv.AppendUint(digits[:0], value, 10))
			} else {
				writer.put(parameter.value.raw)
			}
		}
	}
	if mask&uriRenderHeaders != 0 {
		for i, header := range u.headers {
			if i == 0 {
				writer.put([]byte("?"))
			} else {
				writer.put([]byte("&"))
			}
			writer.put(header.name.raw)
			writer.put([]byte("="))
			writer.put(header.value.raw)
		}
	}
	return writer
}

type sipURIWriter struct {
	remaining []byte
	count     int
	countOnly bool // Requires an empty remaining slice.
	short     bool // Reports count overflow in count-only mode.
}

func (w *sipURIWriter) put(src []byte) {
	written := copy(w.remaining, src)
	w.remaining = w.remaining[written:]
	if written < len(src) {
		if w.countOnly && len(src) <= math.MaxInt-w.count {
			w.count += len(src)
			return
		}
		w.short = true
	}
}

func uriParameterRendering(name []byte) (string, uriRenderMask) {
	switch {
	case text.CompareFold(name, []byte("user")) == 0:
		return "user", 0
	case text.CompareFold(name, []byte("transport")) == 0:
		return "transport", uriRenderTransport
	case text.CompareFold(name, []byte("maddr")) == 0:
		return "maddr", uriRenderMaddr
	case text.CompareFold(name, []byte("ttl")) == 0:
		return "ttl", uriRenderTTL
	case text.CompareFold(name, []byte("lr")) == 0:
		return "lr", uriRenderLR
	case text.CompareFold(name, []byte("method")) == 0:
		return "method", uriRenderMethod
	default:
		return "", 0
	}
}

// SIP URI equality folds escapes except for reserved characters. Keep an
// escaped percent distinct from the delimiter of a preserved escape as well.
func protocolURIComponentKey(component uriComponent, fold bool) string {
	const hex = "0123456789ABCDEF"
	key := make([]byte, 0, len(component.raw))
	i := 0
	for _, b := range component.value {
		escaped := component.raw[i] == '%'
		if escaped {
			i += 3
		} else {
			i++
		}
		if escaped && uriPreserveEscape(b) {
			key = append(key, '%', hex[b>>4], hex[b&0x0F])
			continue
		}
		if fold && 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		key = append(key, b)
	}
	return string(key)
}

func uriPreserveEscape(b byte) bool {
	switch b {
	case ';', '/', '?', ':', '@', '&', '=', '+', '$', ',', '%':
		return true
	default:
		return false
	}
}
