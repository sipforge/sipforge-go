package sip

import (
	"bytes"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

// SetTopViaBranch sets the branch parameter of the first logical Via without
// changing lower Via values. If the Via is absent or blank, this creates an
// inspectable typed placeholder. The placeholder cannot be serialized until
// it has been replaced with a Via containing the transport and sent-by.
func (m *Message) SetTopViaBranch(branch []byte) error {
	if !validMessageToken(branch) {
		return errors.New("setting a Via branch requires a SIP request and a branch token")
	}
	return m.changeTopViaBranch(branch)
}

// ClearTopViaBranch removes the first logical Via's branch. It preserves
// sent-by and lower Via values. An absent branch requires no edit.
func (m *Message) ClearTopViaBranch() error {
	return m.changeTopViaBranch(nil)
}

func (m *Message) changeTopViaBranch(branch []byte) error {
	if err := m.checkEditable(); err != nil {
		return err
	}
	if !m.IsRequest() {
		return errors.New("changing a Via branch requires a SIP request")
	}
	row := messageHeader{name: []byte("Via"), kind: messageHeaderVia}
	var via *ViaHeader
	if index := m.envelope.findHeaderByName([]byte("Via"), []byte("v"), 0); index >= 0 {
		old := m.envelope.rows[index]
		row.name = old.name
		if old.kind == messageHeaderVia {
			via = old.routing.via.clone()
		} else if len(bytes.Trim(old.value, " \t")) != 0 {
			item, _, _ := splitRoutingHeaderItem(old.value)
			via = new(ViaHeader)
			if err := parseRoutingViaInto(item, via); err != nil {
				return err
			}
		}
	}
	if via == nil {
		if len(branch) == 0 {
			return nil
		}
		return m.ReplaceTopVia(Header(branchViaPlaceholder(row.name, branch)))
	}
	if err := validateRoutingParameters(via.params); err != nil {
		return err
	}
	via.branch = slices.Clip(bytes.Clone(branch))
	index := slices.IndexFunc(via.params, func(parameter routingParameter) bool {
		return text.CompareFold(parameter.name, []byte("branch")) == 0
	})
	switch {
	case len(branch) == 0 && index < 0:
		return nil
	case len(branch) == 0:
		via.params = slices.Delete(via.params, index, index+1)
	case index < 0:
		via.params = append(via.params, routingParameter{name: []byte("branch"), value: via.branch, hasValue: true})
	default:
		via.params[index].value = via.branch
	}
	if len(via.transport) == 0 || len(via.sentBy.text) == 0 {
		if len(branch) != 0 {
			row.value = append([]byte(";branch="), via.branch...)
		}
	} else {
		wire := sipURIWriter{countOnly: true}
		via.writeValue(&wire, false)
		if wire.short {
			return errMessageSizeOverflow
		}
		row.value = make([]byte, wire.count)
		wire = sipURIWriter{remaining: row.value}
		via.writeValue(&wire, false)
	}
	row.routing = &routingHeaderValue{via: via}
	return m.ReplaceTopVia(Header(row))
}

func branchViaPlaceholder(name, branch []byte) messageHeader {
	branch = slices.Clip(bytes.Clone(branch))
	via := &ViaHeader{
		branch: branch,
		params: []routingParameter{{name: []byte("branch"), value: branch, hasValue: true}},
	}
	return messageHeader{
		name: name, kind: messageHeaderVia,
		value:   append([]byte(";branch="), branch...),
		routing: &routingHeaderValue{via: via},
	}
}
