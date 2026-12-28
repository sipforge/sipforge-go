package message_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const messageWireWait = 3 * time.Second

type messageWireEnd struct {
	endpoint  *sipforge.Endpoint
	address   netip.AddrPort
	transport *sipforge.Transport
}

func newMessageWireEnd(t *testing.T, timers sipforge.TransactionTimers) messageWireEnd {
	t.Helper()
	e, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, TransactionTimers: timers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	tr, err := e.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tr.Release)
	return messageWireEnd{endpoint: e, address: tr.LocalAddr(), transport: tr}
}

type messageWirePeer struct {
	conn    *net.UDPConn
	address netip.AddrPort
}

func newMessageWirePeer(t *testing.T) messageWirePeer {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return messageWirePeer{conn: conn, address: conn.LocalAddr().(*net.UDPAddr).AddrPort()}
}

func (p messageWirePeer) read(t *testing.T, from messageWireEnd) ([]byte, *sip.Message) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(messageWireWait)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8192)
	n, source, err := p.conn.ReadFromUDPAddrPort(buf)
	if err != nil || source != from.address {
		t.Fatalf("read packet from %s (wanted %s): %v", source, from.address, err)
	}
	wire := buf[:n:n]
	if length, err := sip.FrameLength(wire, sip.FramingStream, sip.Limits{}); err != nil || length != len(wire) {
		t.Fatalf("wire packet of %d octets does not have its exact counted extent: %d, %v", len(wire), length, err)
	}
	msg, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse packet: %v\n%s", err, wire)
	}
	return wire, msg
}

func (p messageWirePeer) write(t *testing.T, to messageWireEnd, wire []byte) {
	t.Helper()
	if n, err := p.conn.WriteToUDPAddrPort(wire, to.address); n != len(wire) || err != nil {
		t.Fatalf("write packet to %s: %d of %d bytes, %v", to.address, n, len(wire), err)
	}
}

func (p messageWirePeer) expectQuiet(t *testing.T) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8192)
	n, addr, err := p.conn.ReadFromUDPAddrPort(buf)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected SIP traffic from %s: %v\n%s", addr, err, buf[:n])
	}
}

func (p messageWirePeer) newRequest(t *testing.T, sender messageWireEnd, method string, cseq uint32, text []byte) (*sipforge.SendContext, string) {
	t.Helper()
	token, err := sip.BorrowMethod([]byte(method))
	if err != nil {
		t.Fatal(err)
	}
	target := "sip:reader@" + p.address.String() + ";transport=udp"
	out, err := sender.endpoint.NewRequest(sipforge.RequestSpec{
		Method: token, TargetText: []byte(target),
		FromText:   []byte("<sip:writer@example.test>;tag=writer"),
		ToText:     []byte("<sip:reader@example.test>"),
		CallIDText: fmt.Appendf(nil, "message-%d@example.test", cseq),
		CSeq:       cseq, HasCSeq: true, TextBody: text,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out, target
}

func messageHeader(t *testing.T, msg *sip.Message, kind sip.HeaderType) sip.Header {
	t.Helper()
	_, h, ok := msg.FindHeaderByType(kind, 0)
	if !ok {
		t.Fatalf("missing SIP header of type %v", kind)
	}
	return h
}

func requireNoMessageHeader(t *testing.T, msg *sip.Message, kind sip.HeaderType) {
	t.Helper()
	if _, h, ok := msg.FindHeaderByType(kind, 0); ok {
		t.Fatalf("unexpected %s header: %q", h.WireName(), h.Value())
	}
}

func requireMessageBody(t *testing.T, msg *sip.Message, media string, content []byte) {
	t.Helper()
	if length := string(messageHeader(t, msg, sip.HeaderContentLength).Value()); length != strconv.Itoa(len(content)) {
		t.Fatalf("Content-Length = %q, want %d", length, len(content))
	}
	body := msg.Body()
	if media == "" {
		if body != nil {
			t.Fatalf("bodyless packet exposes %+v", body)
		}
		requireNoMessageHeader(t, msg, sip.HeaderContentType)
		return
	}
	if body == nil {
		t.Fatal("body absent")
	}
	actual := body.MediaType()
	if got := string(actual.Type) + "/" + string(actual.Subtype); got != media || len(actual.Parameters) != 0 {
		t.Fatalf("body media = %q with parameters %v, want %q", got, actual.Parameters, media)
	}
	if got := string(messageHeader(t, msg, sip.HeaderContentType).Value()); got != media {
		t.Fatalf("Content-Type = %q, want %q", got, media)
	}
	if !bytes.Equal(body.Bytes(), content) {
		t.Fatalf("body octets = %q, want %q", body.Bytes(), content)
	}
}

func awaitMessageValue[T any](t *testing.T, arrivals <-chan T) T {
	t.Helper()
	select {
	case value := <-arrivals:
		return value
	case <-time.After(messageWireWait):
		t.Fatal("SIP processing did not reach the expected outcome")
		var zero T
		return zero
	}
}
