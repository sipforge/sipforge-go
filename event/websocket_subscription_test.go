package event_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSubscriptionWebSocketProviderPreservesAuthorityAndReplyFlow(t *testing.T) {
	const authority = "example.com"
	const eventName = "websocket-subscription"
	type upgrade struct {
		conn      *websocket.Conn
		host, sni string
		err       error
	}
	upgrades := make(chan upgrade, 4)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"sip"}})
		upgrades <- upgrade{conn: conn, host: r.Host, sni: r.TLS.ServerName, err: err}
	}))
	defer server.Close()
	address := server.Listener.Addr().(*net.TCPAddr).AddrPort()
	e := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, e, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: eventName, DefaultExpires: 60})

	var lookups atomic.Int32
	if err := e.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		lookups.Add(1)
		if target.Host != authority || target.Transport.Type != sipforge.TransportWSS {
			done(nil, errors.New("unexpected WebSocket subscription next hop"))
			return
		}
		done([]sipforge.LocationCandidate{{Name: "resolved.example.test", Address: address, Transport: sipforge.TransportWSS}}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	dialog, err := e.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<sips:subscriber@subscriber.invalid>"),
		RemoteText:  []byte("<sips:notifier@example.com>"),
		ContactText: []byte("<sips:callback@subscriber.invalid;transport=ws>"),
		TargetText:  []byte("sips:notifier@example.com;transport=ws"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dialog.Release()
	notifications := make(chan event.NotifyEvent, 2)
	sub, err := service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte(eventName)},
		OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
			notifications <- event.NotifyEvent{Dialog: incoming.Dialog, Subscription: incoming.Subscription}
			return event.NotifyResponse{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{Roots: roots, ExpectedIdentity: authority})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	out, err := sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.SendSubscribe(ctx, out, event.SubscribeSendOptions{TLSClientPolicy: policy}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	connection := waitEventValue(t, upgrades)
	if connection.err != nil {
		t.Fatal(connection.err)
	}
	defer func() { _ = connection.conn.CloseNow() }()
	if host := net.JoinHostPort(authority, strconv.Itoa(int(address.Port()))); connection.host != host || connection.sni != authority {
		t.Fatalf("WebSocket HTTP/TLS authority = %q/%q, want %q/%q", connection.host, connection.sni, host, authority)
	}
	read := func() *sip.Message {
		_, wire, err := connection.conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		message, err := sip.Parse(wire)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	request := read()
	_, via, _ := request.FindHeaderByType(sip.HeaderVia, 0)
	sentVia, _ := via.Via()
	if string(request.Method().Token()) != "SUBSCRIBE" || string(sentVia.Transport()) != "WSS" || lookups.Load() != 1 {
		t.Fatalf("outgoing method %s, Via protocol %s, lookups %d", request.Method().Token(), sentVia.Transport(), lookups.Load())
	}
	const remoteTag = "websocket-notifier"
	local := eventValue(t, request, sip.HeaderFrom)
	remote := eventValue(t, request, sip.HeaderTo) + ";tag=" + remoteTag
	callID := eventValue(t, request, sip.HeaderCallID)
	response := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\nExpires: 60\r\nContent-Length: 0\r\n\r\n",
		via.Value(), local, remote, callID, eventValue(t, request, sip.HeaderCSeq))
	if err := connection.conn.Write(ctx, websocket.MessageText, response); err != nil {
		t.Fatal(err)
	}
	notify := fmt.Appendf(nil, "NOTIFY sips:callback@subscriber.invalid;transport=ws SIP/2.0\r\nVia: SIP/2.0/WSS notifier.invalid;branch=z9hG4bK-event-wss\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 1 NOTIFY\r\nContact: <sips:notifier@example.com;transport=ws>\r\nEvent: %s\r\nSubscription-State: active;expires=60\r\nContent-Length: 0\r\n\r\n",
		remote, local, callID, eventValue(t, request, sip.HeaderEvent))
	if err := connection.conn.Write(ctx, websocket.MessageText, notify); err != nil {
		t.Fatal(err)
	}
	reply := read()
	if reply.StatusCode() != 200 || eventValue(t, reply, sip.HeaderCSeq) != "1 NOTIFY" {
		t.Fatalf("NOTIFY reply = %d, CSeq %q", reply.StatusCode(), eventValue(t, reply, sip.HeaderCSeq))
	}
	if incoming := waitEventValue(t, notifications); incoming.Dialog.RemoteTag != remoteTag || lookups.Load() != 1 {
		t.Fatalf("subscription notification dialog = %+v, lookups %d", incoming.Dialog, lookups.Load())
	}
}
