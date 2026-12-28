package sip

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/text"
)

// ViaRPortState identifies whether a Via requests a response port or carries
// an explicit response port.
type ViaRPortState uint8

const (
	ViaRPortAbsent   ViaRPortState = iota // The rport parameter is omitted.
	ViaRPortBare                          // The rport parameter has no equals delimiter.
	ViaRPortNumbered                      // The rport parameter specifies a positive port.
)

// ViaHeader is a read-only view of one SIP Via hop. Byte accessors borrow
// stable storage from the header. Use Header.Clone to keep independent data.
type ViaHeader struct {
	transport []byte
	sentBy    uriHost
	port      uint16
	hasPort   bool

	branch     []byte
	ttl        uint8
	hasTTL     bool
	maddr      []byte
	received   []byte
	rport      uint16
	rportState ViaRPortState
	params     []routingParameter
}

func (h *ViaHeader) reset() {
	*h = ViaHeader{params: resetRoutingParameters(h.params)}
}

func parseRoutingViaInto(src []byte, h *ViaHeader) error {
	h.reset()
	src = bytes.Trim(src, " \t")
	hop, _, hasParams := bytes.Cut(src, []byte(";"))
	protocol, rest, ok := bytes.Cut(hop, []byte("/"))
	if !ok || text.CompareFold(bytes.Trim(protocol, " \t"), []byte("SIP")) != 0 {
		return errors.New("Via requires SIP sent-protocol")
	}
	version, rest, ok := bytes.Cut(rest, []byte("/"))
	if !ok || !bytes.Equal(bytes.Trim(version, " \t"), []byte("2.0")) {
		return errors.New("Via requires SIP version 2.0")
	}
	rest = bytes.TrimLeft(rest, " \t")
	transportEnd := bytes.IndexAny(rest, " \t")
	if transportEnd <= 0 || !validMessageToken(rest[:transportEnd]) {
		return errors.New("Via requires a transport token and sent-by")
	}
	sentBy := bytes.Trim(rest[transportEnd:], " \t")
	host, port, hasPort, err := parseViaSentBy(sentBy)
	if err != nil {
		return fmt.Errorf("invalid Via sent-by: %w", err)
	}
	h.transport = rest[:transportEnd:transportEnd]
	h.sentBy, h.port, h.hasPort = host, port, hasPort
	if hasParams {
		if err := parseRoutingParametersInto(src[len(hop):], &h.params); err != nil {
			h.reset()
			return fmt.Errorf("invalid Via parameters: %w", err)
		}
		for _, param := range h.params {
			if err := h.parseParameter(param); err != nil {
				h.reset()
				return err
			}
		}
	}
	return nil
}

func parseViaSentBy(src []byte) (uriHost, uint16, bool, error) {
	var host, port []byte
	var hasPort bool
	if len(src) != 0 && src[0] == '[' {
		end := bytes.IndexByte(src, ']')
		if end < 0 {
			return uriHost{}, 0, false, errors.New("unclosed IPv6 literal")
		}
		host = src[:end+1]
		suffix := bytes.TrimLeft(src[end+1:], " \t")
		if len(suffix) > 0 {
			if suffix[0] != ':' {
				return uriHost{}, 0, false, errors.New("expected port separator")
			}
			port, hasPort = suffix[1:], true
		}
	} else {
		host, port, hasPort = bytes.Cut(src, []byte(":"))
		host = bytes.TrimRight(host, " \t")
	}
	parsed, err := parseURIHost(host)
	if err != nil {
		return uriHost{}, 0, false, err
	}
	if !hasPort {
		return parsed, 0, false, nil
	}
	n, ok := parseURIUint(bytes.TrimLeft(port, " \t"), math.MaxUint16)
	if !ok {
		return uriHost{}, 0, false, errors.New("invalid port")
	}
	return parsed, uint16(n), true, nil
}

func (h *ViaHeader) parseParameter(param routingParameter) error {
	value := param.value
	switch {
	case text.CompareFold(param.name, []byte("branch")) == 0:
		if !param.hasValue || !validMessageToken(value) {
			return errors.New("Via branch requires a token")
		}
		if h.branch == nil {
			h.branch = value
		}
	case text.CompareFold(param.name, []byte("ttl")) == 0:
		ttl, ok := parseURIUint(value, math.MaxUint8)
		if !param.hasValue || len(value) > 3 || !ok {
			return errors.New("Via ttl requires up to three digits in the range 0–255")
		}
		if !h.hasTTL {
			h.ttl, h.hasTTL = uint8(ttl), true
		}
	case text.CompareFold(param.name, []byte("maddr")) == 0:
		host, err := parseURIHost(value)
		if !param.hasValue || err != nil {
			return errors.New("Via maddr requires a host")
		}
		if h.maddr == nil {
			h.maddr = host.text
		}
	case text.CompareFold(param.name, []byte("received")) == 0:
		addr, err := netip.ParseAddr(string(value))
		if !param.hasValue || err != nil || addr.Zone() != "" {
			return errors.New("Via received requires an unbracketed and unscoped IP address")
		}
		if h.received == nil {
			h.received = value
		}
	case text.CompareFold(param.name, []byte("rport")) == 0:
		if !param.hasValue {
			if h.rportState == ViaRPortAbsent {
				h.rportState = ViaRPortBare
			}
			return nil
		}
		n, ok := parseURIUint(value, math.MaxUint16)
		if !ok || n == 0 {
			return errors.New("Via rport value requires a positive port")
		}
		if h.rportState == ViaRPortAbsent {
			h.rportState, h.rport = ViaRPortNumbered, uint16(n)
		}
	default:
		// The parameter scanner also accepts unbracketed IPv6 values for
		// received. Generic parameters use the regular token/host grammar.
		if bytes.Contains(value, []byte(":")) && value[0] != '"' && value[0] != '[' {
			return errors.New("Via extension IPv6 literals require brackets")
		}
	}
	return nil
}

// Transport returns the read-only, case-preserving transport token.
func (h *ViaHeader) Transport() []byte {
	if h == nil {
		return nil
	}
	return slices.Clip(h.transport)
}

// SentByHost returns a read-only host spelling without IPv6 brackets.
func (h *ViaHeader) SentByHost() []byte {
	if h == nil {
		return nil
	}
	return slices.Clip(h.sentBy.text)
}

// SentByPort returns the port and whether it was supplied explicitly.
func (h *ViaHeader) SentByPort() (uint16, bool) {
	if h == nil {
		return 0, false
	}
	return h.port, h.hasPort
}

// Branch returns the read-only branch token and whether it is present.
func (h *ViaHeader) Branch() ([]byte, bool) {
	if h == nil {
		return nil, false
	}
	return slices.Clip(h.branch), h.branch != nil
}

// TTL returns the TTL and whether it is present.
func (h *ViaHeader) TTL() (uint8, bool) {
	if h == nil {
		return 0, false
	}
	return h.ttl, h.hasTTL
}

// MAddr returns the read-only maddr host spelling without IPv6 brackets.
// It returns nil when maddr is absent.
func (h *ViaHeader) MAddr() []byte {
	if h == nil {
		return nil
	}
	return slices.Clip(h.maddr)
}

// Received returns the read-only received address spelling, or nil when absent.
func (h *ViaHeader) Received() []byte {
	if h == nil {
		return nil
	}
	return slices.Clip(h.received)
}

// RPort returns the response port state and the port for the numbered form.
func (h *ViaHeader) RPort() (ViaRPortState, uint16) {
	if h == nil {
		return ViaRPortAbsent, 0
	}
	return h.rportState, h.rport
}

// Parameters returns an independently owned snapshot of all parameters in wire order.
func (h *ViaHeader) Parameters() []HeaderParameter {
	if h == nil {
		return nil
	}
	return snapshotRoutingParameters(h.params)
}

func (h *ViaHeader) clone() *ViaHeader {
	if h == nil {
		return nil
	}
	copy := *h
	copy.transport = cloneURIBytes(h.transport)
	copy.sentBy.text = cloneURIBytes(h.sentBy.text)
	copy.branch = cloneURIBytes(h.branch)
	copy.maddr = cloneURIBytes(h.maddr)
	copy.received = cloneURIBytes(h.received)
	copy.params = cloneRoutingParameters(h.params)
	return &copy
}

func (h *ViaHeader) write(w *sipURIWriter) error {
	if h == nil || len(h.transport) == 0 || len(h.sentBy.text) == 0 {
		return errors.New("invalid typed Via value")
	}
	if err := validateRoutingParameters(h.params); err != nil {
		return err
	}
	h.writeValue(w, true)
	return nil
}

func (h *ViaHeader) writeValue(w *sipURIWriter, canonical bool) {
	w.put([]byte("SIP/2.0/"))
	if canonical {
		for _, b := range h.transport {
			if b >= 'a' && b <= 'z' {
				b -= 'a' - 'A'
			}
			w.put([]byte{b})
		}
	} else {
		w.put(h.transport)
	}
	w.put([]byte(" "))
	if h.sentBy.ip.Is6() {
		w.put([]byte("["))
		w.put(h.sentBy.text)
		w.put([]byte("]"))
	} else {
		w.put(h.sentBy.text)
	}
	var digits [5]byte
	if h.hasPort {
		w.put([]byte(":"))
		w.put(strconv.AppendUint(digits[:0], uint64(h.port), 10))
	}
	for _, param := range h.params {
		switch {
		case canonical && text.CompareFold(param.name, []byte("ttl")) == 0:
			param.value = strconv.AppendUint(digits[:0], uint64(h.ttl), 10)
		case canonical && h.rportState == ViaRPortNumbered && text.CompareFold(param.name, []byte("rport")) == 0:
			param.value = strconv.AppendUint(digits[:0], uint64(h.rport), 10)
		}
		putRoutingParameter(w, param)
	}
}
