package sip

import (
	"bytes"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// RequestRouteRewrite identifies one strict-route edit on its original
// message. Use it under the same exclusive-access rules as Message edits.
// Editing a Route row or reusing the message's parser scratch invalidates it.
type RequestRouteRewrite struct {
	message *Message
	state   *requestRouteState
}

type requestRouteState struct {
	target                *uriValue
	first                 messageHeader
	firstIndex, tailIndex int
	hasRemainder          bool
	previousSecure        bool
	previousWire          requestWireProfile
	restored              bool
}

func isRequestRoute(row messageHeader) bool {
	return row.kind == messageHeaderRoute || row.kind == messageHeaderGeneric && text.CompareFold(row.name, []byte("Route")) == 0
}

// FirstRoute returns the first logical Route value of a request as a typed
// row. The row can borrow message storage. A request without routes returns
// false. A malformed first Route produces an error.
func (m *Message) FirstRoute() (Header, bool, error) {
	index, row, _, err := m.firstRequestRoute()
	row.routeHidden = false
	return Header(row), index >= 0 && err == nil, err
}

// firstRequestRoute reports a generic row's still-unparsed suffix separately
// so the caller can remove only the first value while preserving its siblings.
func (m *Message) firstRequestRoute() (int, messageHeader, []byte, error) {
	if !m.IsRequest() {
		return -1, messageHeader{}, nil, errors.New("looking up a Route requires a SIP request")
	}
	for i, row := range m.envelope.rows {
		if !isRequestRoute(row) {
			continue
		}
		first, rest, err := parseFirstRouteValue(row)
		if err != nil {
			return -1, messageHeader{}, nil, err
		}
		return i, first, rest, nil
	}
	return -1, messageHeader{}, nil, nil
}

func parseFirstRouteValue(row messageHeader) (messageHeader, []byte, error) {
	if row.kind == messageHeaderRoute {
		return row, nil, nil
	}
	item, rest, _ := splitRoutingHeaderItem(row.value)
	row.kind = messageHeaderRoute
	row.value = slices.Clip(bytes.Trim(item, " \t"))
	if err := parseRoutingItem(&row, nil); err != nil {
		return messageHeader{}, nil, err
	}
	return row, bytes.TrimLeft(rest, " \t"), nil
}

func omitFirstRouteValue(row messageHeader) (messageHeader, bool) {
	if row.kind != messageHeaderGeneric {
		return messageHeader{}, false
	}
	_, rest, _ := splitRoutingHeaderItem(row.value)
	row.value = bytes.TrimLeft(rest, " \t")
	row.routeHidden = false
	return row, len(row.value) != 0
}

func validateRequestRouteGroup(row messageHeader) error {
	if row.kind != messageHeaderGeneric {
		return nil
	}
	row.kind = messageHeaderRoute
	_, err := appendParsedRoutingHeader(nil, row, nil)
	return err
}

// RewriteStrictRoute promotes the first strict SIP or SIPS Route to the
// Request-URI and appends the preceding target after all remaining Routes.
// The returned token can restore the original routing values. An invalid
// route, an active rewrite or a read-only message returns an error before any
// edit. Message body ownership is unaffected.
func (m *Message) RewriteStrictRoute() (*RequestRouteRewrite, error) {
	if err := m.checkEditable(); err != nil {
		return nil, err
	}
	if m.routeRewrite != nil {
		return nil, errors.New("SIP request already has a strict Route rewrite")
	}
	index, route, rest, err := m.firstRequestRoute()
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return nil, errors.New("SIP request has no Route to promote")
	}
	selected := route.routing.address.targetURI()
	if selected.sip == nil || selected.sip.LooseRouting() {
		return nil, errors.New("first SIP Route must be a strict SIP or SIPS URI")
	}
	original := m.envelope.rows[index]
	if err := validateRequestRouteGroup(original); err != nil {
		return nil, err
	}
	validation := sipURIWriter{countOnly: true}
	if err := emitRoutingURI(&validation, &selected, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest}); err != nil {
		return nil, err
	}
	if validation.short {
		return nil, errMessageSizeOverflow
	}
	start := &m.envelope.start
	previous := start.targetURI()
	owned := previous.clone()
	tail, err := newRouteFromTarget(owned)
	if err != nil {
		return nil, err
	}
	state := &requestRouteState{
		target: owned, first: original.clone(), firstIndex: index,
		hasRemainder: len(rest) != 0, previousSecure: m.routeSecure,
		previousWire: start.requestWire,
	}
	newSecure := m.routeSecure || (previous.sip != nil && previous.sip.secure)
	setRouteRequestTarget(start, selected.clone())
	if state.hasRemainder {
		row := &m.envelope.rows[index]
		row.value = slices.Clip(rest)
		row.routeHidden = false
	} else {
		m.envelope.rows = slices.Delete(m.envelope.rows, index, index+1)
	}
	state.tailIndex = len(m.envelope.rows)
	m.envelope.rows = append(m.envelope.rows, tail)
	m.routeSecure = newSecure
	m.routeRewrite = state
	return &RequestRouteRewrite{message: m, state: state}, nil
}

func newRouteFromTarget(target *uriValue) (messageHeader, error) {
	address := new(AddressHeader)
	if target.sip != nil {
		address.sipTarget = sipURI(*target.sip)
	} else {
		address.otherTarget = *target
	}
	options := SIPURIWriteOptions{ProtocolField: SIPURIProtocolRoute}
	wire := sipURIWriter{countOnly: true}
	if err := address.write(&wire, options); err != nil {
		return messageHeader{}, err
	}
	if wire.short {
		return messageHeader{}, errMessageSizeOverflow
	}
	value := make([]byte, wire.count)
	wire = sipURIWriter{remaining: value}
	if err := address.write(&wire, options); err != nil {
		return messageHeader{}, err
	}
	return messageHeader{name: []byte("Route"), kind: messageHeaderRoute, value: value, routing: &routingHeaderValue{address: address}}, nil
}

func setRouteRequestTarget(start *messageStartLine, target *uriValue) {
	start.sipTarget = sipURI{}
	start.otherTarget = uriValue{}
	if target.sip != nil {
		start.sipTarget = sipURI(*target.sip)
	} else {
		start.otherTarget = *target
	}
}

// Intact reports whether the original message still owns this routing edit.
func (r *RequestRouteRewrite) Intact() bool {
	return r != nil && r.state != nil && r.message.routeRewrite == r.state
}

// Restore restores the original routing values once, leaving unrelated edits
// in place. A stale rewrite returns an error without editing the message.
func (r *RequestRouteRewrite) Restore() (bool, error) {
	if r == nil || r.state == nil || r.state.restored {
		return false, nil
	}
	if !r.Intact() {
		return false, errors.New("SIP Route rewrite no longer matches the original message")
	}
	r.message.restoreRequestRoute(r.state)
	r.state.restored = true
	return true, nil
}

// CloneOriginal copies the message and restores the original request routing
// on the copy. The source and its rewrite stay unchanged. Unrelated message
// edits are preserved. A stale rewrite returns an error.
func (r *RequestRouteRewrite) CloneOriginal() (*Message, error) {
	if !r.Intact() {
		return nil, errors.New("SIP Route rewrite no longer matches the original message")
	}
	clone, err := r.message.Clone()
	if err != nil {
		return nil, err
	}
	state := *r.state
	state.target = state.target.clone()
	state.first = state.first.clone()
	clone.restoreRequestRoute(&state)
	return clone, nil
}

// restoreRequestRoute takes ownership of the saved fields.
func (m *Message) restoreRequestRoute(state *requestRouteState) {
	setRouteRequestTarget(&m.envelope.start, state.target)
	rows := slices.Delete(m.envelope.rows, state.tailIndex, state.tailIndex+1)
	if state.hasRemainder {
		rows[state.firstIndex] = state.first
	} else {
		rows = slices.Insert(rows, state.firstIndex, state.first)
	}
	m.envelope.rows = rows
	m.routeSecure = state.previousSecure
	m.envelope.start.requestWire = state.previousWire
	m.routeRewrite = nil
}

// RequestRoutingWire returns an owned bodyless rendering of the request line
// and its From, To and Route fields. It applies the message's current wire
// routing profile, including hidden Route omissions and SIPS projection.
// It neither changes the message nor calls body hooks.
func (m *Message) RequestRoutingWire() ([]byte, error) {
	if !m.IsRequest() {
		return nil, errors.New("request routing wire requires a SIP request")
	}
	var rows []messageHeader
	for _, row := range m.envelope.rows {
		kind := row.kind
		if kind == messageHeaderGeneric {
			kind = classifyMessageHeader(row.name)
		}
		switch kind {
		case messageHeaderFrom, messageHeaderTo, messageHeaderRoute:
			rows = append(rows, row)
		}
	}
	rows, err := prepareTypedWireRows(rows, nil)
	if err != nil {
		return nil, err
	}
	start := &m.envelope.start
	size := sipURIWriter{countOnly: true}
	if _, _, err := writeMessagePrefix(&size, start, rows, messageWireBody{}, messageWireMetadata{}, nil); err != nil {
		return nil, err
	}
	if size.short {
		return nil, errMessageSizeOverflow
	}
	wire := make([]byte, size.count)
	writer := sipURIWriter{remaining: wire}
	if _, _, err := writeMessagePrefix(&writer, start, rows, messageWireBody{}, messageWireMetadata{}, nil); err != nil {
		return nil, err
	}
	if writer.short {
		return nil, errMessageSizeOverflow
	}
	return wire[:len(wire)-len(writer.remaining)], nil
}

// HideFirstRoute marks the first SIP or SIPS Route carrying the hide URI
// parameter for omission in serialization. The visible row and any later
// values remain available in memory. Parsing alone never marks a row.
func (m *Message) HideFirstRoute() error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	index, route, _, err := m.firstRequestRoute()
	if err != nil {
		return err
	}
	if index < 0 {
		return errors.New("SIP request has no Route to hide")
	}
	selected := route.routing.address.targetURI()
	if _, ok := selected.sip.Parameter("hide"); !ok {
		return errors.New("first SIP or SIPS Route has no hide URI parameter")
	}
	row := &m.envelope.rows[index]
	if !row.routeHidden {
		if err := validateRequestRouteGroup(*row); err != nil {
			return err
		}
		row.routeHidden = true
		m.routeRewrite = nil
	}
	return nil
}

// RequiresSecureRoute reports whether the Request-URI, the first logical
// or emitted Route, or a former target saved by strict preparation requires
// a secure transport.
func (m *Message) RequiresSecureRoute() bool {
	return m.requiresSecureRoute(false, false)
}

// RequiresSecureRouteAfterFirstRouteOmitted reports the security requirement
// of the Request-URI, including saved strict routing state, the selected first
// Route, and the first emitted Route if the first logical Route were omitted.
// With remove set, it also considers the next logical Route after a strict
// removal. Existing local omissions apply in both cases. The message is unchanged.
func (m *Message) RequiresSecureRouteAfterFirstRouteOmitted(remove bool) bool {
	return m.requiresSecureRoute(true, remove)
}

func (m *Message) requiresSecureRoute(omitFirst, checkNextLogical bool) bool {
	if !m.IsRequest() {
		return false
	}
	target := m.envelope.start.targetURI()
	if m.routeSecure || m.envelope.start.requestWire == requestWireStatelessSIPS || (target.sip != nil && target.sip.secure) {
		return true
	}
	index, route, _, err := m.firstRequestRoute()
	if index < 0 || err != nil {
		return false
	}
	if secureRouteValue(route) {
		return true
	}
	if !omitFirst && !m.envelope.rows[index].routeHidden {
		return false
	}
	for i, row := range m.envelope.rows[index:] {
		if !isRequestRoute(row) {
			continue
		}
		if i == 0 {
			var remaining bool
			row, remaining = omitFirstRouteValue(row)
			if !remaining {
				continue
			}
		}
		if row.routeHidden {
			if checkNextLogical {
				first, _, err := parseFirstRouteValue(row)
				if err == nil && secureRouteValue(first) {
					return true
				}
				checkNextLogical = false
			}
			var remaining bool
			row, remaining = omitFirstRouteValue(row)
			if !remaining {
				continue
			}
		}
		first, _, err := parseFirstRouteValue(row)
		return err == nil && secureRouteValue(first)
	}
	return false
}

func secureRouteValue(route messageHeader) bool {
	selected := route.routing.address.targetURI()
	return selected.sip != nil && selected.sip.secure
}
