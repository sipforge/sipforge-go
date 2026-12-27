package sip

import (
	"errors"
	"slices"
)

// RequestTargetText returns the owned Request-URI text that the current
// message would put on the wire, including any routing and SIPS projection.
// It sizes and writes only the start line and never invokes the body writer.
func (m *Message) RequestTargetText() ([]byte, error) {
	if !m.IsRequest() {
		return nil, errors.New("request target text requires a SIP request")
	}
	start := &m.envelope.start
	size := sipURIWriter{countOnly: true}
	if err := writeMessageStart(&size, start); err != nil {
		return nil, err
	}
	if size.short {
		return nil, errMessageSizeOverflow
	}
	line := make([]byte, size.count)
	wire := sipURIWriter{remaining: line}
	if err := writeMessageStart(&wire, start); err != nil {
		return nil, err
	}
	if wire.short {
		return nil, errMessageSizeOverflow
	}
	return slices.Clip(line[len(start.method)+1 : len(line)-len(" "+messageVersion+"\r\n")]), nil
}
