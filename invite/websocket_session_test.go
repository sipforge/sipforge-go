package invite_test

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestInviteSuccessACKAndBYEUsePinnedWebSocket(t *testing.T) {
	client, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	server, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	listener, err := server.StartWS(sessionLoopback, sipforge.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var lookups atomic.Int32
	if err := client.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		lookups.Add(1)
		done(nil, errors.New("pinned WebSocket unexpectedly requested location"))
	}); err != nil {
		t.Fatal(err)
	}
	// Candidate acquisition validates that no location is needed once a
	// concrete peer and the original authority were already selected.
	flow, err := client.AcquireWebSocketCandidate(t.Context(), sipforge.RouteTarget{
		Host: "edge.invalid", ReferenceHost: "edge.invalid", Transport: sipforge.TransportWS.Info(),
	}, sipforge.LocationCandidate{
		Name: "resolved.invalid", Address: listener.LocalAddr(), Transport: sipforge.TransportWS,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer flow.Release()

	const remoteTarget = "sip:callee@contact.invalid;transport=ws"
	contact, _, err := sip.ParseHeaderValue([]byte("Contact"), []byte("<"+remoteTarget+">"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp")}, []byte(sessionAnswer))
	if err != nil {
		t.Fatal(err)
	}
	type request struct {
		method sip.MethodKind
		target string
		peer   netip.AddrPort
	}
	requests := make(chan request, 8)
	_, err = server.RegisterModule(sipforge.Module{Name: "test-WebSocket-dialog", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		message, err := in.Message().Clone()
		if err != nil {
			t.Error(err)
			return true
		}
		peer, _ := in.Peer()
		target, err := message.RequestTargetText()
		if err != nil {
			t.Error(err)
			return true
		}
		kind := message.Method().Kind()
		requests <- request{method: kind, target: string(target), peer: peer}
		var extra []sip.Header
		var answer *sip.Body
		if kind == sip.MethodInvite {
			extra, answer = []sip.Header{contact}, body
		}
		if kind == sip.MethodInvite || kind == sip.MethodBye {
			if _, _, err := server.Respond(t.Context(), in, 200, "", extra, answer, sipforge.ResponseSendOptions{}, nil); err != nil {
				t.Error(err)
			}
		}
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	dialog, err := client.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<sip:caller@example.test>"),
		RemoteText:  []byte("<sip:callee@example.test>"),
		ContactText: []byte("<sip:caller@caller.invalid;transport=ws>"),
		TargetText:  []byte("sip:callee@example.test"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dialog.Release()
	states := make(chan invite.StateEvent, 8)
	session, err := service.NewClient(dialog, invite.SessionOptions{
		OnState: func(_ *invite.Session, state invite.StateEvent) { states <- state },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Release()
	out, err := session.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	if result, pending, err := session.SendInvite(t.Context(), out, flow, netip.AddrPort{}, invite.ClientSendOptions{}); err != nil || (!pending && result.Err != nil) {
		out.Release()
		t.Fatalf("INVITE = %+v, pending %t, %v", result, pending, err)
	}
	initial := sessionEvent(t, requests)
	ack := sessionEvent(t, requests)
	if initial.method != sip.MethodInvite || ack.method != sip.MethodAck || initial.peer != ack.peer || ack.target != remoteTarget {
		t.Fatalf("INVITE %+v, ACK %+v", initial, ack)
	}
	sessionState(t, states, invite.Null, invite.Calling)
	sessionState(t, states, invite.Calling, invite.Connecting)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	end, err := session.PrepareEnd(invite.Cause{})
	if err != nil {
		t.Fatal(err)
	}
	defer end.Release()
	if err := end.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	bye := sessionEvent(t, requests)
	if bye.method != sip.MethodBye || initial.peer != bye.peer || bye.target != remoteTarget || lookups.Load() != 0 {
		t.Fatalf("INVITE %+v, BYE %+v, lookups %d", initial, bye, lookups.Load())
	}
	sessionState(t, states, invite.Confirmed, invite.Disconnected)
}

func TestInviteSuccessACKUsesResolvedWSSService(t *testing.T) {
	const authority = "example.com"
	const serviceOwner = "_sips._ws." + authority
	const srvTarget = "wss-node.example.test"
	type upgrade struct {
		conn      *websocket.Conn
		host, sni string
		err       error
	}
	upgrades := make(chan upgrade, 2)
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"sip"}})
		upgrades <- upgrade{conn: conn, host: r.Host, sni: r.TLS.ServerName, err: err}
	}))
	defer peer.Close()
	address := peer.Listener.Addr().(*net.TCPAddr).AddrPort()

	// Only the SRV answer and its target address exist. A second lookup of
	// the original authority using the resolved port cannot succeed.
	resolver, err := dns.NewResolver(dns.ResolverConfig{Settings: dns.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	defer resolver.Close()
	if err := resolver.Insert(&dns.Packet{
		Flags: dns.FlagResponse,
		Answers: []dns.Record{{
			Name: serviceOwner, Type: dns.TypeSRV, Class: dns.ClassIN, TTL: 60,
			SRV: dns.SRVData{Target: srvTarget, Port: address.Port()},
		}},
		Additionals: []dns.Record{{Name: srvTarget, Type: dns.TypeA, Class: dns.ClassIN, TTL: 60, Address: address.Addr()}},
	}, true); err != nil {
		t.Fatal(err)
	}
	client, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, DNSResolver: resolver})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	service, err := invite.NewService(client)
	if err != nil {
		t.Fatal(err)
	}
	udp, udpPeer := sessionUDP(t, client)
	states := make(chan invite.StateEvent, 8)
	session, _, _ := sessionClient(t, client, service, udp, udpPeer, invite.SessionOptions{
		OnState: func(_ *invite.Session, state invite.StateEvent) { states <- state },
	})
	roots := x509.NewCertPool()
	roots.AddCert(peer.Certificate())
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{Roots: roots, ExpectedIdentity: authority})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	out, err := session.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	if result, pending, err := session.SendInvite(ctx, out, udp, sessionPeerAddress(udpPeer), invite.ClientSendOptions{TLSClientPolicy: policy}); err != nil || (!pending && result.Err != nil) {
		out.Release()
		t.Fatalf("INVITE = %+v, pending %t, %v", result, pending, err)
	}
	_, initial := sessionUDPRequest(t, udpPeer, sip.MethodInvite)
	const remoteTarget = "sips:callee@" + authority + ";transport=ws"
	sessionUDPWrite(t, udpPeer, udp.LocalAddr(), sessionResponse(initial, 200, "OK", "wss-answer", remoteTarget, sessionAnswer))
	connection := sessionEvent(t, upgrades)
	if connection.err != nil {
		t.Fatal(connection.err)
	}
	defer func() { _ = connection.conn.CloseNow() }()
	if host := net.JoinHostPort(authority, strconv.Itoa(int(address.Port()))); connection.host != host || connection.sni != authority {
		t.Fatalf("WebSocket HTTP/TLS authority = %q/%q, want %q/%q", connection.host, connection.sni, host, authority)
	}
	_, wire, err := connection.conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ack := parseDescriptionMessage(t, wire)
	target, err := ack.RequestTargetText()
	if err != nil || string(target) != remoteTarget || ack.Method().Kind() != sip.MethodAck {
		t.Fatalf("ACK method = %s, target %q, err %v", ack.Method().Token(), target, err)
	}
	_, row, _ := ack.FindHeaderByType(sip.HeaderVia, 0)
	via, _ := row.Via()
	if string(via.Transport()) != "WSS" {
		t.Fatalf("ACK Via transport = %q", via.Transport())
	}
	sessionState(t, states, invite.Null, invite.Calling)
	sessionState(t, states, invite.Calling, invite.Connecting)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
}
