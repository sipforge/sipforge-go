package presence_test

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

const presencePeerWait = 3 * time.Second

type presenceWirePeer struct {
	endpoint  *sipforge.Endpoint
	transport *sipforge.Transport
	conn      *net.UDPConn
}

func newPresenceWirePeer(t *testing.T) *presenceWirePeer {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		TransactionTimers:  sipforge.TransactionTimers{T1: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &presenceWirePeer{endpoint: endpoint, transport: transport, conn: conn}
}

func (p *presenceWirePeer) service(t *testing.T, events event.ServiceOptions, options presence.PackageOptions) *event.Service {
	t.Helper()
	service, err := event.NewService(p.endpoint, events)
	if err != nil {
		t.Fatal(err)
	}
	if err := presence.Register(service, options); err != nil {
		t.Fatal(err)
	}
	return service
}

func (p *presenceWirePeer) address() netip.AddrPort {
	return p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (p *presenceWirePeer) write(t *testing.T, wire []byte) {
	t.Helper()
	if n, err := p.conn.WriteToUDPAddrPort(wire, p.transport.LocalAddr()); err != nil || n != len(wire) {
		t.Fatalf("loopback write %d of %d: %v", n, len(wire), err)
	}
}

func (p *presenceWirePeer) read(t *testing.T) *sip.Message {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(presencePeerWait)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16384)
	n, source, err := p.conn.ReadFromUDPAddrPort(buf)
	if err != nil || source != p.transport.LocalAddr() {
		t.Fatalf("loopback read from %s: %v", source, err)
	}
	message, err := sip.Parse(buf[:n])
	if err != nil {
		t.Fatalf("parse packet: %v\n%s", err, buf[:n])
	}
	return message
}

func (p *presenceWirePeer) expectRequest(t *testing.T, method string) *sip.Message {
	t.Helper()
	msg := p.read(t)
	if !msg.IsRequest() || string(msg.Method().Token()) != method {
		t.Fatalf("loopback expected %s, got method %q status %d", method, msg.Method().Token(), msg.StatusCode())
	}
	return msg
}

func (p *presenceWirePeer) expectFinal(t *testing.T, code int, cseq string) *sip.Message {
	t.Helper()
	for range 8 {
		msg := p.read(t)
		if !msg.IsRequest() && msg.StatusCode() < 200 {
			continue
		}
		if msg.IsRequest() || msg.StatusCode() != code || presenceHeader(t, msg, sip.HeaderCSeq) != cseq {
			t.Fatalf("expected %d response to %s, got method %q status %d for %q", code, cseq, msg.Method().Token(),
				msg.StatusCode(), presenceHeader(t, msg, sip.HeaderCSeq))
		}
		return msg
	}
	t.Fatalf("no final response to %s", cseq)
	return nil
}

func (p *presenceWirePeer) expectQuiet(t *testing.T) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(35 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16384)
	n, _, err := p.conn.ReadFromUDPAddrPort(buf)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected SIP packet or read error: %v\n%s", err, buf[:n])
	}
}

func (p *presenceWirePeer) reply(t *testing.T, msg *sip.Message, code int, to, fields string) {
	t.Helper()
	p.write(t, fmt.Appendf(nil, "SIP/2.0 %d Test Response\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		code, presenceHeader(t, msg, sip.HeaderVia), presenceHeader(t, msg, sip.HeaderFrom),
		to, presenceHeader(t, msg, sip.HeaderCallID), presenceHeader(t, msg, sip.HeaderCSeq), fields))
}

func presenceHeader(t *testing.T, msg *sip.Message, kind sip.HeaderType) string {
	t.Helper()
	_, row, found := msg.FindHeaderByType(kind, 0)
	if !found {
		t.Fatalf("no SIP header of type %v", kind)
	}
	return string(row.Value())
}

func presenceAcceptValues(t *testing.T, msg *sip.Message) []string {
	t.Helper()
	var values []string
	for i := range msg.HeaderCount() {
		h, _ := msg.HeaderAt(i)
		if h.Type() != sip.HeaderAccept {
			continue
		}
		fields, ok := h.ListValues()
		if !ok {
			t.Fatalf("Accept is not a typed list: %q", h.Value())
		}
		for _, field := range fields {
			values = append(values, string(field))
		}
	}
	return values
}

func receivePresenceValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(presencePeerWait):
		t.Fatal("presence callback did not run")
		var zero T
		return zero
	}
}

func eventuallyPresence(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(presencePeerWait)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("presence state did not settle")
		}
	}
}

func requirePresenceBodyless(t *testing.T, msg *sip.Message) {
	t.Helper()
	if body := msg.Body(); body != nil && len(body.Bytes()) != 0 {
		t.Fatalf("expected bodyless message, got %q", body.Bytes())
	}
	if got := pidfPublicationValues(msg, "Content-Type"); len(got) != 0 {
		t.Fatalf("bodyless packet has Content-Type %q", got)
	}
}

func TestPresencePackageRegistrationAndPreparedSubscribe(t *testing.T) {
	for _, test := range []struct {
		name          string
		compatibility bool
		want          uint32
	}{
		{name: "standards duration", want: 3600},
		{name: "compatibility duration", compatibility: true, want: 600},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := newPresenceWirePeer(t)
			service := p.service(t, event.ServiceOptions{}, presence.PackageOptions{CompatibilityExpiry: test.compatibility})
			pkg, ok := service.Package("PrEsEnCe")
			wantMedia := []string{"application/pidf+xml", "application/xpidf+xml"}
			if !ok || pkg.Name != "presence" || !pkg.Notifier || pkg.DefaultExpires != test.want || !slices.Equal(pkg.MediaTypes, wantMedia) {
				t.Fatalf("registered event package = %+v, %t", pkg, ok)
			}
			if got := service.AllowEvents(); !slices.Equal(got, []string{"presence"}) {
				t.Fatalf("Allow-Events = %q", got)
			}
			capability, _ := p.endpoint.Capability(sip.HeaderAccept)
			media, _ := capability.ListValues()
			if len(media) != 2 || string(media[0]) != wantMedia[0] || string(media[1]) != wantMedia[1] {
				t.Fatalf("endpoint Accept capability = %q", media)
			}
			value := []byte("application-value")
			header, _, err := sip.ParseHeaderValue([]byte("X-Presence-Fixture"), value)
			if err != nil {
				t.Fatal(err)
			}
			sub := newPresenceClientOnPeer(t, p, service, presence.SubscriberOptions{OmitEventID: true, Headers: []sip.Header{header}})
			clear(value)
			if info := sub.Info(); info.State != event.Null || len(sub.Status().Tuples) != 0 {
				t.Fatalf("new subscriber = %+v, status=%+v", info, sub.Status())
			}
			for _, operation := range []event.SubscribeOptions{{}, {HasExpires: true, Expires: 0}} {
				draft, err := sub.PrepareSubscribe(operation)
				if err != nil {
					t.Fatal(err)
				}
				msg := draft.Message()
				wantExpires := int(test.want)
				if operation.HasExpires {
					wantExpires = 0
				}
				if got := presenceHeader(t, msg, sip.HeaderExpires); got != strconv.Itoa(wantExpires) {
					t.Fatalf("prepared Expires = %q want %d", got, wantExpires)
				}
				if got := presenceHeader(t, msg, sip.HeaderEvent); got != "presence" {
					t.Fatalf("prepared Event = %q", got)
				}
				if got := presenceAcceptValues(t, msg); !slices.Equal(got, wantMedia) {
					t.Fatalf("prepared Accept = %q", got)
				}
				if got := pidfPublicationValues(msg, "X-Presence-Fixture"); !slices.Equal(got, []string{"application-value"}) {
					t.Fatalf("prepared application header = %q", got)
				}
				requirePresenceBodyless(t, msg)
				draft.Release()
			}
			p.expectQuiet(t)
			if state := sub.Info().State; state != event.Null {
				t.Fatalf("preparation changed subscriber to %v", state)
			}
		})
	}
}

func presenceBodyMedia(t *testing.T, msg *sip.Message) string {
	t.Helper()
	body := msg.Body()
	if body == nil || len(body.Bytes()) == 0 {
		t.Fatal("expected a full presence document")
	}
	media := body.MediaType()
	return strings.ToLower(string(media.Type) + "/" + string(media.Subtype))
}
