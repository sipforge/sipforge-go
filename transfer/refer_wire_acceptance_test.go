package transfer_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

const peerWait = 3 * time.Second

type referWirePeer struct {
	endpoint  *sipforge.Endpoint
	transport *sipforge.Transport
	conn      *net.UDPConn
}

func newReferWirePeer(t *testing.T) *referWirePeer {
	t.Helper()
	p := &referWirePeer{}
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
	if err := p.endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		complete([]sipforge.LocationCandidate{{Name: "loopback-refer-peer", Address: p.address(), Transport: sipforge.TransportUDP}}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *referWirePeer) address() netip.AddrPort {
	return p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (p *referWirePeer) write(t *testing.T, wire []byte) {
	t.Helper()
	if n, err := p.conn.WriteToUDPAddrPort(wire, p.transport.LocalAddr()); err != nil || n != len(wire) {
		t.Fatalf("loopback write %d of %d: %v", n, len(wire), err)
	}
}

func (p *referWirePeer) read(t *testing.T) *sip.Message {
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

func (p *referWirePeer) expectQuiet(t *testing.T) {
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

func (p *referWirePeer) final(t *testing.T, status int, cseq string) *sip.Message {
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

func (p *referWirePeer) reply(t *testing.T, msg *sip.Message, status int, to, fields string) {
	t.Helper()
	p.write(t, fmt.Appendf(nil, "SIP/2.0 %d Test Response\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		status, headerValue(t, msg, sip.HeaderVia), headerValue(t, msg, sip.HeaderFrom), to,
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

func (p *referWirePeer) request(t *testing.T, method string) *sip.Message {
	t.Helper()
	got := p.read(t)
	if !got.IsRequest() || string(got.Method().Token()) != method {
		t.Fatalf("want %s request, got %q with status %d", method, got.Method().Token(), got.StatusCode())
	}
	return got
}

func (p *referWirePeer) register(t *testing.T, options transfer.ServiceOptions) (*event.Service, *transfer.Service) {
	t.Helper()
	events, err := event.NewService(p.endpoint, event.ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := transfer.Register(events, options)
	if err != nil {
		t.Fatal(err)
	}
	return events, svc
}

func (p *referWirePeer) dialog(t *testing.T) *sipforge.Dialog {
	t.Helper()
	from := fmt.Sprintf("<sip:sender@%s>", p.transport.LocalAddr())
	remote := fmt.Sprintf("<sip:recipient@%s>", p.address())
	contact := fmt.Sprintf("<sip:sender@%s;gr=sender-fixture>", p.transport.LocalAddr())
	dialog, err := p.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(from), RemoteText: []byte(remote), ContactText: []byte(contact),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	return dialog
}

func (p *referWirePeer) confirmedDialog(t *testing.T, gruu bool) *sipforge.Dialog {
	t.Helper()
	dialog := p.dialog(t)
	draft, err := dialog.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan *sipforge.Dialog, 1)
	tx, err := dialog.NewInviteTransaction(draft, func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
		if change.Kind == sipforge.TransactionReceive && change.StatusCode == 200 && change.Receive != nil {
			confirmed <- change.Receive.Dialog()
		}
	})
	if err != nil {
		draft.Release()
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	result, _, err := tx.SendInvite(t.Context(), draft, p.transport, p.address(), sipforge.InviteClientOptions{})
	if err != nil {
		draft.Release()
		t.Fatal(err)
	}
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	wire := p.request(t, "INVITE")
	remote := fmt.Sprintf("sip:established@%s", p.address())
	if gruu {
		remote += ";gr=remote-fixture"
	}
	p.reply(t, wire, 200, headerValue(t, wire, sip.HeaderTo)+";tag=old-dialog", fmt.Sprintf("Contact: <%s>\r\nRecord-Route: <sip:%s;lr>\r\n", remote, p.address()))
	active := awaitValue(t, confirmed)
	if active == nil {
		t.Fatal("INVITE response did not confirm its dialog")
	}
	t.Cleanup(active.Release)
	if active.Info().State != sipforge.DialogConfirmed {
		t.Fatal("INVITE test fixture did not establish a confirmed dialog")
	}
	ack, err := active.PrepareSuccessACK(tx)
	if err != nil {
		t.Fatal(err)
	}
	result, _, err = active.SendSuccessACK(t.Context(), ack, p.transport, p.address(), nil)
	if err != nil {
		ack.Release()
		t.Fatal(err)
	}
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	p.request(t, "ACK")
	return active
}

func headerFields(message *sip.Message, name string) []string {
	var values []string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), name) {
			values = append(values, string(row.Value()))
		}
	}
	return values
}

func referURI(t *testing.T, text string) *sip.URI {
	t.Helper()
	uri, err := sip.ParseURI([]byte(text), sip.URIParseOptions{})
	if err != nil {
		t.Fatalf("parse test URI: %v", err)
	}
	return uri
}

func referCSeq(t *testing.T, message *sip.Message) uint32 {
	t.Helper()
	_, row, exists := message.FindHeaderByType(sip.HeaderCSeq, 0)
	seq, method, parsed := row.CSeq()
	if !exists || !parsed || !method.Equal(message.Method()) {
		t.Fatalf("invalid request sequence: %q", row.Value())
	}
	return seq
}

func referTag(t *testing.T, message *sip.Message, which sip.HeaderType) string {
	t.Helper()
	_, row, exists := message.FindHeaderByType(which, 0)
	address, parsed := row.Address()
	if !exists || !parsed {
		t.Fatalf("missing or invalid address: %q", row.Value())
	}
	tag, _ := address.Tag()
	return string(tag)
}

func referTarget(t *testing.T, message *sip.Message) string {
	t.Helper()
	target, err := message.RequestTargetText()
	if err != nil {
		t.Fatal(err)
	}
	return string(target)
}

func referHeader(t *testing.T, name, value string) sip.Header {
	t.Helper()
	h, _, err := sip.ParseHeaderValue([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func awaitReferState(t *testing.T, states <-chan event.StateEvent, wanted event.State) event.StateEvent {
	t.Helper()
	for range 12 {
		got := awaitValue(t, states)
		if got.State == wanted {
			return got
		}
	}
	t.Fatalf("usage did not report %v", wanted)
	return event.StateEvent{}
}
