package sip

import (
	"errors"
	"slices"
)

// SetRequestURI replaces the target of an editable request with an owned copy
// of a bare URI. It restores an active strict Route rewrite before replacing
// the target and updates any enabled request wire projection. An invalid
// target leaves the request unchanged.
func (m *Message) SetRequestURI(target *URI) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if !m.IsRequest() || target == nil {
		return errors.New("setting a Request-URI requires a SIP request and a bare URI")
	}
	value := uriValue(*target)
	if _, err := measureMessageRequestTarget(value); err != nil {
		return err
	}
	project := m.envelope.start.requestWire != requestWireDefault
	if state := m.routeRewrite; state != nil {
		rewrite := RequestRouteRewrite{message: m, state: state}
		if _, err := rewrite.Restore(); err != nil {
			return err
		}
	}
	setRouteRequestTarget(&m.envelope.start, value.clone())
	if project {
		return m.EnableSIPSRouteWire()
	}
	return nil
}

// PrependViaBranch adds a branch-only Via before the first existing Via of an
// editable request. The message owns the branch. Complete the new hop with
// ReplaceTopVia before encoding. Existing Via rows retain their values and order.
func (m *Message) PrependViaBranch(branch []byte) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if !m.IsRequest() || !validMessageToken(branch) {
		return errors.New("prepending a Via branch requires a SIP request and a branch token")
	}
	index := m.envelope.findHeaderByName([]byte("Via"), []byte("v"), 0)
	m.insertFirstVia(max(index, 0), branchViaPlaceholder([]byte("Via"), branch), nil)
	return nil
}

// RemoveTopVia removes one logical Via from an editable request or response.
// A grouped generic Via is parsed before editing and its remaining logical
// hops retain their order as typed rows. The returned hop owns its data.
// A message without Via returns false. An invalid first group leaves the
// message unchanged.
func (m *Message) RemoveTopVia() (Header, bool, error) {
	if err := m.checkEditable(); err != nil {
		return Header{}, false, err
	}
	index := m.envelope.findHeaderByName([]byte("Via"), []byte("v"), 0)
	if index < 0 {
		return Header{}, false, nil
	}
	row := m.envelope.rows[index]
	var remaining []messageHeader
	if row.kind != messageHeaderVia {
		row.kind = messageHeaderVia
		rows, err := appendParsedRoutingHeader(nil, row, nil)
		if err != nil {
			return Header{}, false, err
		}
		row, remaining = rows[0], rows[1:]
	}
	m.envelope.rows = slices.Replace(m.envelope.rows, index, index+1, remaining...)
	if rewrite := m.routeRewrite; rewrite != nil {
		delta := len(remaining) - 1
		if index < rewrite.firstIndex {
			rewrite.firstIndex += delta
		}
		if index < rewrite.tailIndex {
			rewrite.tailIndex += delta
		}
	}
	return Header(row).Clone(), true, nil
}
