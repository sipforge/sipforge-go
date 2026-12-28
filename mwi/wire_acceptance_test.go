package mwi_test

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const peerWait = 3 * time.Second

type mwiPeer struct {
	endpoint  *sipforge.Endpoint
	transport *sipforge.Transport
	conn      *net.UDPConn
}

func newMWIPeer(t *testing.T) *mwiPeer {
	t.Helper()
	p := &mwiPeer{}
	var err error
	p.endpoint, err = sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		TransactionTimers:  sipforge.TransactionTimers{T1: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	p.transport, err = p.endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.transport.Release)
	p.conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

func (p *mwiPeer) address() netip.AddrPort {
	return p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (p *mwiPeer) write(t *testing.T, wire []byte) {
	t.Helper()
	if n, err := p.conn.WriteToUDPAddrPort(wire, p.transport.LocalAddr()); err != nil || n != len(wire) {
		t.Fatalf("loopback write %d of %d: %v", n, len(wire), err)
	}
}

func (p *mwiPeer) read(t *testing.T) *sip.Message {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(peerWait)); err != nil {
		t.Fatal(err)
	}
	packet := make([]byte, 8192)
	n, source, err := p.conn.ReadFromUDPAddrPort(packet)
	if err != nil || source != p.transport.LocalAddr() {
		t.Fatalf("loopback read from %s: %v", source, err)
	}
	message, err := sip.Parse(packet[:n])
	if err != nil {
		t.Fatalf("parse packet: %v\n%s", err, packet[:n])
	}
	return message
}

func (p *mwiPeer) expectQuiet(t *testing.T) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	packet := make([]byte, 8192)
	n, _, err := p.conn.ReadFromUDPAddrPort(packet)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected SIP packet or read error: %v\n%s", err, packet[:n])
	}
}

func headerValue(t *testing.T, msg *sip.Message, kind sip.HeaderType) string {
	t.Helper()
	_, row, found := msg.FindHeaderByType(kind, 0)
	if !found {
		t.Fatalf("missing SIP header of type %v", kind)
	}
	return string(row.Value())
}

func (p *mwiPeer) final(t *testing.T, status int, cseq string) *sip.Message {
	t.Helper()
	for range 8 {
		msg := p.read(t)
		if !msg.IsRequest() && msg.StatusCode() < 200 {
			continue
		}
		if msg.IsRequest() || msg.StatusCode() != status || headerValue(t, msg, sip.HeaderCSeq) != cseq {
			t.Fatalf("want %d response to %s, got method %q status %d and CSeq %q",
				status, cseq, msg.Method().Token(), msg.StatusCode(), headerValue(t, msg, sip.HeaderCSeq))
		}
		return msg
	}
	t.Fatal("no final response")
	return nil
}

func (p *mwiPeer) reply(t *testing.T, msg *sip.Message, to, fields string) {
	t.Helper()
	p.write(t, fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		headerValue(t, msg, sip.HeaderVia), headerValue(t, msg, sip.HeaderFrom), to,
		headerValue(t, msg, sip.HeaderCallID), headerValue(t, msg, sip.HeaderCSeq), fields))
}

func awaitValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(peerWait):
		t.Fatal("SIP callback did not run")
		var zero T
		return zero
	}
}

func (p *mwiPeer) request(t *testing.T, method string) *sip.Message {
	t.Helper()
	m := p.read(t)
	if !m.IsRequest() || string(m.Method().Token()) != method {
		t.Fatalf("want %s request, got %q with status %d", method, m.Method().Token(), m.StatusCode())
	}
	return m
}

type receivedBody struct {
	present         bool
	media           string
	typedParameters int
	body            string
}

func readBody(m *sip.Message) receivedBody {
	if body := m.Body(); body != nil {
		media := body.MediaType()
		return receivedBody{true, string(media.Type) + "/" + string(media.Subtype), len(media.Parameters), string(body.Bytes())}
	}
	return receivedBody{}
}

func requireBody(t *testing.T, m *sip.Message, media, content string) {
	t.Helper()
	actual := readBody(m)
	if media == "" && content == "" {
		if actual.present {
			t.Fatalf("wanted absent body, got %+v", actual)
		}
		return
	}
	if !actual.present || actual.media != media || actual.typedParameters != 0 || actual.body != content {
		t.Fatalf("body = %+v, want media %q and content %q", actual, media, content)
	}
}

const summaryMedia = "application/simple-message-summary"
const waitingGroup = "Messages-Waiting: yes\r\nMessage-Account: sip:team-voicemail@example.test\r\nVoice-Message: 4294967295/1 (1/0)\r\n"
const waitingPlain = "Messages-Waiting: yes\r\nVoice-Message: 2/1\r\n"
const waitingEmpty = "Messages-Waiting: no\r\nVoice-Message: 0/1\r\n"
