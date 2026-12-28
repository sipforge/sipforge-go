package sip

import (
	"bytes"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

type requestWireProfile uint8

const (
	requestWireDefault requestWireProfile = iota
	requestWireStateless
	requestWireStatelessSIPS
)

// EnableSIPSRouteWire enables stateless UAC wire validation and applies the
// all-SIPS route-set profile when the original Request-URI is SIPS. Sizing and
// serialization project SIP Route URIs and a promoted SIP Request-URI as
// SIPS. Message access and strict restoration use the original values.
func (m *Message) EnableSIPSRouteWire() error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if !m.IsRequest() {
		return errors.New("SIPS route wire preparation requires a SIP request")
	}
	target := m.envelope.start.targetURI()
	if rewrite := m.routeRewrite; rewrite != nil {
		target = *rewrite.target
	}
	m.envelope.start.requestWire = requestWireStateless
	if m.routeSecure || (target.sip != nil && target.sip.secure) {
		m.envelope.start.requestWire = requestWireStatelessSIPS
	}
	return nil
}

// The rows have already been grouped and had local Route omissions applied.
func validateStatelessRequestWire(start *messageStartLine, rows []messageHeader) error {
	target := start.targetURI()
	allSIPS := start.requestWire == requestWireStatelessSIPS
	if allSIPS && target.sip == nil {
		return errors.New("stateless SIPS request requires a SIP or SIPS Request-URI")
	}
	if hasStatelessTransportTLS(target.sip) {
		return errors.New("stateless SIP Request-URI cannot use transport=tls")
	}
	secureContact := target.sip != nil && (allSIPS || target.sip.secure)
	var seenRoute, incompatibleContact, wildcardContact, zeroExpiry bool
	var contacts int
	for _, row := range rows {
		switch row.kind {
		case messageHeaderRoute:
			address := row.routing.address.targetURI()
			if allSIPS && address.sip == nil {
				return errors.New("stateless SIPS route set requires SIP or SIPS Route URIs")
			}
			if hasStatelessTransportTLS(address.sip) {
				return errors.New("stateless SIP Route cannot use transport=tls")
			}
			if !seenRoute {
				seenRoute = true
				secureContact = secureContact || (address.sip != nil && address.sip.secure)
			}
		case messageHeaderContact:
			contacts++
			if row.routing.address.Wildcard() {
				wildcardContact = true
				continue
			}
			address := row.routing.address.targetURI()
			incompatibleContact = incompatibleContact || address.sip == nil || !address.sip.secure
			if hasStatelessTransportTLS(address.sip) {
				return errors.New("stateless SIP Contact cannot use transport=tls")
			}
		case messageHeaderRecordRoute:
			address := row.routing.address.targetURI()
			if hasStatelessTransportTLS(address.sip) {
				return errors.New("stateless SIP Record-Route cannot use transport=tls")
			}
		case messageHeaderExpires:
			zeroExpiry = row.number == 0
		}
	}
	if secureContact {
		if incompatibleContact {
			return errors.New("stateless SIPS request requires SIPS Contact URIs")
		}
		if wildcardContact && (contacts != 1 || !zeroExpiry || !bytes.Equal(start.method, []byte("REGISTER"))) {
			return errors.New("stateless SIPS wildcard Contact requires REGISTER with Expires 0")
		}
	}
	return nil
}

func hasStatelessTransportTLS(uri *SIPURI) bool {
	transport, ok := uri.Parameter("transport")
	return ok && text.CompareFold(transport, []byte("tls")) == 0
}

// ReplaceTopVia installs an owned copy of one typed Via as the first logical
// Via. Lower values retain their order, including a generic grouped suffix.
// When the request has no Via, this inserts a new first header.
func (m *Message) ReplaceTopVia(via Header) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if !m.IsRequest() || via.kind != messageHeaderVia || via.routing == nil || via.routing.via == nil {
		return errors.New("top Via replacement requires a SIP request and one typed Via")
	}
	row := messageHeader(via).clone()
	index := m.envelope.findHeaderByName([]byte("Via"), []byte("v"), 0)
	if index < 0 {
		m.insertFirstVia(0, row, nil)
		return nil
	}
	old := m.envelope.rows[index]
	if old.kind == messageHeaderGeneric {
		_, rest, more := splitRoutingHeaderItem(old.value)
		if more {
			old.value = slices.Clip(bytes.TrimLeft(rest, " \t"))
			parsed := old
			parsed.kind = messageHeaderVia
			if _, err := appendParsedRoutingHeader(nil, parsed, nil); err != nil {
				return err
			}
			m.insertFirstVia(index, row, &old)
			return nil
		}
	}
	m.envelope.rows[index] = row
	return nil
}

func (m *Message) insertFirstVia(index int, via messageHeader, suffix *messageHeader) {
	if suffix == nil {
		m.envelope.rows = slices.Insert(m.envelope.rows, index, via)
	} else {
		m.envelope.rows[index] = via
		m.envelope.rows = slices.Insert(m.envelope.rows, index+1, *suffix)
		index++
	}
	if rewrite := m.routeRewrite; rewrite != nil {
		if index <= rewrite.firstIndex {
			rewrite.firstIndex++
		}
		if index <= rewrite.tailIndex {
			rewrite.tailIndex++
		}
	}
}
