package forwarding

import (
	"bytes"
	"strings"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
)

// StrictRoute records the projected target and tail of a strict-route edit.
type StrictRoute struct {
	target, tail string
}

// CaptureStrictRoute snapshots a just-applied strict rewrite. The rewrite
// appends the original request target as the last header.
func CaptureStrictRoute(message *sip.Message) (StrictRoute, error) {
	projected, err := message.RequestTargetText()
	if err != nil {
		return StrictRoute{}, err
	}
	tail, _ := message.HeaderAt(message.HeaderCount() - 1)
	return StrictRoute{target: string(projected), tail: string(tail.Value())}, nil
}

func (route StrictRoute) matches(message *sip.Message, target []byte) bool {
	if route.target != string(target) {
		return false
	}
	for i := message.HeaderCount() - 1; i >= 0; i-- {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), "Route") {
			return route.tail == string(row.Value())
		}
	}
	return false
}

// SchemeConstraint records the original SIP resource scheme. A zero value
// permits any projected scheme.
type SchemeConstraint struct {
	PlainSIP, SecureSIP bool
}

// ValidateWire checks the projected request and the transport security before
// encoding. A SIP resource can temporarily use a SIPS target when a valid
// strict rewrite preserves the original resource in the Route tail.
func (c SchemeConstraint) ValidateWire(message *sip.Message, secure bool, edit *sip.RequestRouteRewrite, strict StrictRoute) error {
	if !c.PlainSIP && !c.SecureSIP {
		return nil
	}
	if c.SecureSIP && !secure {
		return routing.ErrUnsuitableTransport
	}
	target, err := message.RequestTargetText()
	if err != nil {
		return err
	}
	sips := bytes.HasPrefix(target, []byte("sips:"))
	if c.SecureSIP && !sips {
		return routing.ErrInvalidRoute
	}
	if c.PlainSIP && (sips || strict.target != "") &&
		((edit != nil && !edit.Intact()) || !strict.matches(message, target)) {
		return routing.ErrInvalidRoute
	}
	return nil
}
