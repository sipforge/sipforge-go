package sip

import (
	"errors"
	"net/netip"
	"strconv"

	"github.com/sipforge/sipforge-go/internal/text"
)

// ParseReceived parses one selected frame and returns a read-only message. For
// a request with an observed peer IP, it annotates the first typed Via with
// that address and fills a bare rport if the peer port is positive. The source
// bytes stay intact. The result follows Parse's input and scratch lifetimes.
func (p *Parser) ParseReceived(src []byte, scratch *Scratch, peer netip.AddrPort) (*Message, error) {
	message, err := p.Parse(src, scratch)
	if err != nil {
		return nil, err
	}
	addr := peer.Addr().Unmap().WithZone("")
	if addr.IsValid() && !addr.IsUnspecified() && message.IsRequest() {
		for i := range message.envelope.rows {
			row := &message.envelope.rows[i]
			if row.kind != messageHeaderVia || row.routing == nil || row.routing.via == nil {
				continue
			}
			via := row.routing.via
			via.observePeer(addr, peer.Port())
			// Parse accepts repeated parameters for inspection. Keep those rows
			// readable even though the forwarding writer rejects duplicates.
			size := sipURIWriter{countOnly: true}
			via.writeValue(&size, false)
			if size.short {
				return nil, errors.New("annotated SIP Via is too large")
			}
			row.value = make([]byte, size.count)
			writer := sipURIWriter{remaining: row.value}
			via.writeValue(&writer, false)
			break
		}
	}
	message.readOnly = true
	return message, nil
}

func (h *ViaHeader) observePeer(addr netip.Addr, port uint16) {
	received := addr.AppendTo(nil)
	var foundReceived bool
	for i := range h.params {
		param := &h.params[i]
		switch {
		case !foundReceived && text.CompareFold(param.name, []byte("received")) == 0:
			param.value = received
			foundReceived = true
		case port != 0 && h.rportState == ViaRPortBare && text.CompareFold(param.name, []byte("rport")) == 0:
			param.value, param.hasValue = strconv.AppendUint(nil, uint64(port), 10), true
			h.rport, h.rportState = port, ViaRPortNumbered
		}
	}
	if !foundReceived {
		h.params = append(h.params, routingParameter{name: []byte("received"), value: received, hasValue: true})
	}
	h.received = received
}
