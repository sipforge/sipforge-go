package endpoint

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"net/netip"

	"github.com/sipforge/sipforge-go/sip"
)

// NewResponse prepares an owned, editable response to a received request.
// An empty reason uses the default phrase for code. It copies the identity
// and routing headers so the response can outlive in. On success the caller
// owns one reference to the unsent response.
func (e *Endpoint) NewResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	const op = "prepare response"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	if in == nil || in.message == nil || !in.message.IsRequest() {
		return nil, endpointError(op, "", errors.New("response requires a received SIP request"))
	}
	if in.message.Method().Kind() == sip.MethodAck {
		return nil, endpointError(op, "", errors.New("ACK does not receive a SIP response"))
	}
	if reason == "" {
		reason = sip.DefaultReasonPhrase(code)
	}
	message, err := sip.NewResponse(code, []byte(reason))
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	fields, err := collectResponseFields(in.message)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	if code != 100 && !fields.toHasTag {
		tag := e.responseTag(fields)
		to, err := appendAddressTag(fields.to, tag[:])
		if err != nil {
			return nil, endpointError(op, "", err)
		}
		fields.to = to
	}
	for i := range in.message.HeaderCount() {
		row, _ := in.message.HeaderAt(i)
		switch row.Type() {
		case sip.HeaderVia, sip.HeaderFrom, sip.HeaderTo, sip.HeaderCallID, sip.HeaderCSeq, sip.HeaderRecordRoute:
		default:
			// RFC 3261 section 8.2.6.1 preserves Timestamp on 100 Trying.
			if code != 100 || !bytes.EqualFold(row.WireName(), []byte("Timestamp")) {
				continue
			}
		}
		if i == fields.toIndex {
			row = fields.to
		}
		if err := message.AppendHeader(row); err != nil {
			return nil, endpointError(op, "", err)
		}
	}
	out := newSendContext(e, message)
	out.shared.webSocketResponse = captureWebSocketResponseFlow(in.transport)
	return out, nil
}

// webSocketResponseFlow identifies a receiving connection without retaining it.
type webSocketResponseFlow struct {
	endpoint *Endpoint
	order    uint64
}

func captureWebSocketResponseFlow(t *Transport) webSocketResponseFlow {
	if t == nil || t.state == nil || !t.state.info.Type.IsWebSocket() {
		return webSocketResponseFlow{}
	}
	return webSocketResponseFlow{endpoint: t.state.endpoint, order: t.state.order}
}

func (t *Transport) validateWebSocketResponse(out *SendContext) error {
	if !out.live() || out.Message().StatusCode() == 0 {
		return nil
	}
	if out.shared.webSocketResponse != captureWebSocketResponseFlow(t) {
		return ErrUnsuitableTransport
	}
	return nil
}

// responseFields borrows the received request during synchronous preparation.
// AppendHeader acquires independent storage before returning the response.
type responseFields struct {
	to        sip.Header
	from      []byte
	fromIsTag bool
	toIndex   int
	toHasTag  bool
	callID    []byte
	method    sip.Method
	sequence  uint32
	topVia    *sip.ViaHeader
}

func collectResponseFields(request *sip.Message) (responseFields, error) {
	fields := responseFields{toIndex: -1}
	for i := range request.HeaderCount() {
		row, _ := request.HeaderAt(i)
		switch row.Type() {
		case sip.HeaderFrom:
			if fields.from != nil {
				return responseFields{}, errors.New("duplicate From in received SIP request")
			}
			address, ok := row.Address()
			if !ok {
				return responseFields{}, errors.New("invalid From in received SIP request")
			}
			fields.from, fields.fromIsTag = address.Tag()
			if !fields.fromIsTag {
				fields.from = row.Value()
			}
		case sip.HeaderTo:
			if fields.toIndex >= 0 {
				return responseFields{}, errors.New("duplicate To in received SIP request")
			}
			address, ok := row.Address()
			if !ok {
				return responseFields{}, errors.New("invalid To in received SIP request")
			}
			fields.to, fields.toIndex = row, i
			_, fields.toHasTag = address.Tag()
		case sip.HeaderCallID:
			if fields.callID != nil {
				return responseFields{}, errors.New("duplicate Call-ID in received SIP request")
			}
			fields.callID, _ = row.CallID()
		case sip.HeaderCSeq:
			if fields.method.Kind() != sip.MethodInvalid {
				return responseFields{}, errors.New("duplicate CSeq in received SIP request")
			}
			sequence, method, ok := row.CSeq()
			if !ok || !method.Equal(request.Method()) {
				return responseFields{}, errors.New("CSeq does not match the received SIP request method")
			}
			fields.sequence, fields.method = sequence, method
		case sip.HeaderVia:
			via, ok := row.Via()
			if !ok {
				return responseFields{}, errors.New("invalid Via in received SIP request")
			}
			if fields.topVia == nil {
				fields.topVia = via
			}
		case sip.HeaderRecordRoute:
			if _, ok := row.Address(); !ok {
				return responseFields{}, errors.New("invalid Record-Route in received SIP request")
			}
		}
	}
	if len(fields.from) == 0 || fields.toIndex < 0 || len(fields.callID) == 0 ||
		fields.method.Kind() == sip.MethodInvalid || fields.topVia == nil {
		return responseFields{}, errors.New("received SIP request requires From, To, Call-ID, CSeq and Via")
	}
	return fields, nil
}

func (e *Endpoint) responseTag(fields responseFields) [32]byte {
	e.responseTagOnce.Do(func() { _, _ = rand.Read(e.responseTagKey[:]) })
	mac := hmac.New(sha256.New, e.responseTagKey[:])
	writeResponseTagPart(mac, fields.callID)
	// An existing From tag and a fallback From value are distinct inputs.
	fromKind := byte(0)
	if fields.fromIsTag {
		fromKind = 1
	}
	_, _ = mac.Write([]byte{fromKind})
	writeResponseTagPart(mac, fields.from)
	writeResponseTagPart(mac, fields.method.Token())
	var sequence [4]byte
	binary.BigEndian.PutUint32(sequence[:], fields.sequence)
	_, _ = mac.Write(sequence[:])
	branch, _ := fields.topVia.Branch()
	writeResponseTagPart(mac, branch)
	host := fields.topVia.SentByHost()
	if bytes.IndexByte(host, ':') >= 0 {
		if addr, err := netip.ParseAddr(string(host)); err == nil {
			host = addr.AppendTo(nil)
		}
	}
	writeResponseTagPart(mac, bytes.ToLower(host))
	port, hasPort := fields.topVia.SentByPort()
	var sentByPort [3]byte
	if hasPort {
		sentByPort[0] = 1
		binary.BigEndian.PutUint16(sentByPort[1:], port)
	}
	_, _ = mac.Write(sentByPort[:])
	var digest [sha256.Size]byte
	var tag [32]byte
	hex.Encode(tag[:], mac.Sum(digest[:0])[:16])
	return tag
}

func writeResponseTagPart(mac hash.Hash, value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = mac.Write(length[:])
	_, _ = mac.Write(value)
}
