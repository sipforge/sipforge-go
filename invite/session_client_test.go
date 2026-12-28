package invite_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

var sessionLoopback = netip.MustParseAddrPort("127.0.0.1:0")

const sessionTestWait = 3 * time.Second
const sessionAnswer = "v=0\r\no=callee 23456 1 IN IP4 192.0.2.30\r\ns=Answer\r\nc=IN IP4 192.0.2.30\r\nt=0 0\r\n" +
	"m=audio 44500 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=recvonly\r\n" +
	"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"

func sessionEndpoint(t *testing.T, timers sipforge.TransactionTimers) (*sipforge.Endpoint, *invite.Service) {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, TransactionTimers: timers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := invite.NewService(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint, service
}

func sessionUDP(t *testing.T, endpoint *sipforge.Endpoint) (*sipforge.Transport, *net.UDPConn) {
	t.Helper()
	transport, err := endpoint.StartUDP(sessionLoopback, sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return transport, peer
}

func sessionPeerAddress(peer *net.UDPConn) netip.AddrPort {
	return peer.LocalAddr().(*net.UDPAddr).AddrPort()
}

func sessionUDPRead(t *testing.T, peer *net.UDPConn) ([]byte, *sip.Message) {
	t.Helper()
	return sessionUDPReadUntil(t, peer, time.Now().Add(sessionTestWait))
}

func sessionUDPReadUntil(t *testing.T, peer *net.UDPConn, deadline time.Time) ([]byte, *sip.Message) {
	t.Helper()
	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, 8192)
	n, _, err := peer.ReadFromUDPAddrPort(wire)
	if err != nil {
		t.Fatal(err)
	}
	wire = wire[:n]
	return wire, parseDescriptionMessage(t, wire)
}

func sessionUDPRequest(t *testing.T, peer *net.UDPConn, method sip.MethodKind) ([]byte, *sip.Message) {
	t.Helper()
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, message := sessionUDPReadUntil(t, peer, deadline)
		if message.Method().Kind() == method {
			return wire, message
		}
		if message.Method().Kind() != sip.MethodInvite {
			t.Fatalf("unexpected datagram while waiting for method %v: %q", method, wire)
		}
	}
}

func sessionUDPWrite(t *testing.T, peer *net.UDPConn, target netip.AddrPort, wire []byte) {
	t.Helper()
	if err := peer.SetWriteDeadline(time.Now().Add(sessionTestWait)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.WriteToUDPAddrPort(wire, target); err != nil || n != len(wire) {
		t.Fatalf("UDP write = %d / %d, %v", n, len(wire), err)
	}
}

func sessionUDPQuiet(t *testing.T, peer *net.UDPConn, wait time.Duration) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	var wire [8192]byte
	n, _, err := peer.ReadFromUDPAddrPort(wire[:])
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("wanted UDP read timeout, got %q, %v", wire[:n], err)
	}
}

type sessionHeaders interface {
	FindHeaderByName(name, alternate []byte, start int) (int, sip.Header, bool)
}

func sessionHeader(message sessionHeaders, name string) string {
	_, header, _ := message.FindHeaderByName([]byte(name), nil, 0)
	return string(header.Value())
}

func sessionResponse(request *sip.Message, code int, reason, tag, contact, body string) []byte {
	to := sessionHeader(request, "To")
	if tag != "" {
		to += ";tag=" + tag
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n",
		code, reason, sessionHeader(request, "Via"), sessionHeader(request, "From"), to,
		sessionHeader(request, "Call-ID"), sessionHeader(request, "CSeq"))
	if contact != "" {
		wire = fmt.Appendf(wire, "Contact: <%s>\r\n", contact)
	}
	if body != "" {
		wire = append(wire, sdpField...)
	}
	return fmt.Appendf(wire, "Content-Length: %d\r\n\r\n%s", len(body), body)
}

func sessionBody(t *testing.T, message *sip.Message, want string) {
	t.Helper()
	var body []byte
	if message.Body() != nil {
		body = message.Body().Bytes()
	}
	if string(body) != want {
		t.Fatalf("SIP body = %q, want %q", body, want)
	}
}

func sessionEvent[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	var zero T
	select {
	case event := <-events:
		return event
	case <-time.After(sessionTestWait):
		t.Fatalf("timed out waiting for %T event", zero)
		return zero
	}
}

func sessionNoEvent[T any](t *testing.T, events <-chan T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected event: %+v", event)
	default:
	}
}

func sessionState(t *testing.T, events <-chan invite.StateEvent, from, to invite.State) invite.StateEvent {
	t.Helper()
	event := sessionEvent(t, events)
	if event.Previous != from || event.State != to {
		t.Fatalf("session transition = %v -> %v, want %v -> %v", event.Previous, event.State, from, to)
	}
	return event
}

func sessionClient(t *testing.T, endpoint *sipforge.Endpoint, service *invite.Service, transport *sipforge.Transport, peer *net.UDPConn, options invite.SessionOptions) (*invite.Session, *sipforge.Dialog, string) {
	t.Helper()
	contact := "sip:callee@" + sessionPeerAddress(peer).String()
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<sip:caller@example.test>"),
		RemoteText:  []byte("<sip:callee@example.test>"),
		ContactText: []byte("<sip:caller@" + transport.LocalAddr().String() + ">"),
		TargetText:  []byte(contact),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	session, err := service.NewClient(dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Release() })
	return session, dialog, contact
}

func sessionSendInvite(t *testing.T, session *invite.Session, offer *sdp.SessionDescription, transport *sipforge.Transport, peer *net.UDPConn) *sip.Message {
	t.Helper()
	out, err := session.PrepareInvite(offer)
	if err != nil {
		t.Fatal(err)
	}
	if state := session.Info().State; state != invite.Null {
		out.Release()
		t.Fatalf("state after preparation = %v, want Null", state)
	}
	result, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(peer), invite.ClientSendOptions{})
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	_, message := sessionUDPRequest(t, peer, sip.MethodInvite)
	return message
}

func sessionACKIdentity(t *testing.T, ack, initial *sip.Message, remoteTag string) {
	t.Helper()
	sequence, _, _ := strings.Cut(sessionHeader(initial, "CSeq"), " ")
	if got := sessionHeader(ack, "CSeq"); got != sequence+" ACK" {
		t.Fatalf("ACK CSeq = %q, want %s ACK", got, sequence)
	}
	if sessionHeader(ack, "Call-ID") != sessionHeader(initial, "Call-ID") ||
		!strings.HasSuffix(sessionHeader(ack, "To"), ";tag="+remoteTag) {
		t.Fatalf("ACK identity = %q, %q", sessionHeader(ack, "Call-ID"), sessionHeader(ack, "To"))
	}
}

func TestInitialClientOfferedPreviewAndSuccessACKReplay(t *testing.T) {
	for _, name := range []string{"repeated preview", "different final description"} {
		t.Run(name, func(t *testing.T) {
			answer := sessionAnswer
			if name == "different final description" {
				answer = strings.Replace(sessionAnswer, "44500", "44502", 1)
			}
			testInitialClientOfferedPreview(t, answer)
		})
	}
}

func testInitialClientOfferedPreview(t *testing.T, finalAnswer string) {
	t.Helper()
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	transactions := make(chan int, 8)
	exchanges := make(chan invite.ExchangeResult, 8)
	session, originatingDialog, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionReceive {
				transactions <- event.StatusCode
			}
		},
		OnExchange: func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionBody(t, initial, fullDescription)
	sessionState(t, states, invite.Null, invite.Calling)

	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 100, "Trying", "", "", ""))
	if code := sessionEvent(t, transactions); code != 100 {
		t.Fatalf("transaction response = %d, want 100", code)
	}
	if state := session.Info().State; state != invite.Calling {
		t.Fatalf("state after untagged 100 = %v, want Calling", state)
	}
	sessionNoEvent(t, states)

	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "peer", contact, ""))
	sessionState(t, states, invite.Calling, invite.Early)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 183, "Session Progress", "peer", contact, sessionAnswer))
	preview := sessionEvent(t, exchanges)
	if !preview.Preview || preview.Err != nil {
		t.Fatalf("preview exchange = %+v", preview)
	}
	requireDescription(t, preview.Local, []byte(fullDescription))
	requireDescription(t, preview.Remote, []byte(sessionAnswer))
	preview.Remote.SessionName = "Application's copy"

	success := sessionResponse(initial, 200, "OK", "peer", contact, finalAnswer)
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	sessionState(t, states, invite.Early, invite.Connecting)
	firstWire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	selectedDialog := session.Dialog()
	if selectedDialog == nil {
		t.Fatal("confirmed session has no selected dialog")
	}
	defer selectedDialog.Release()
	for _, dialog := range []*sipforge.Dialog{originatingDialog, selectedDialog} {
		found := service.FindSession(dialog)
		if found == nil {
			t.Fatalf("dialog %+v no longer resolves to its session", dialog.Info().Key)
		}
		info := found.Info()
		final := found.Release()
		if info.State != invite.Confirmed || info.Dialog.RemoteTag != "peer" || final {
			t.Fatalf("retained lookup = %+v, final release %v", info, final)
		}
	}
	sessionACKIdentity(t, ack, initial, "peer")
	sessionBody(t, ack, "")
	if sessionHeader(ack, "Via") == sessionHeader(initial, "Via") {
		t.Fatal("2xx ACK reused the INVITE transaction branch")
	}

	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(replay, firstWire) {
		t.Fatalf("replayed ACK changed:\n%s\nwant:\n%s", replay, firstWire)
	}
	sessionNoEvent(t, exchanges)
	sessionNoEvent(t, states)
}

func TestInitialClientDelayedOfferDelegation(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	type suppliedOffer struct {
		event invite.OfferEvent
		state invite.State
	}
	offers := make(chan suppliedOffer, 8)
	basicOffers := make(chan struct{}, 8)
	ackRequests := make(chan invite.State, 8)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOffer: func(_ *invite.Session, _ *sdp.SessionDescription) { basicOffers <- struct{}{} },
		OnOfferDetail: func(s *invite.Session, event invite.OfferEvent) {
			offers <- suppliedOffer{event, s.Info().State}
		},
		OnACK: func(s *invite.Session) { ackRequests <- s.Info().State },
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionBody(t, initial, "")
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 183, "Session Progress", "peer", contact, fullDescription))
	sessionState(t, states, invite.Calling, invite.Early)
	sessionNoEvent(t, offers)

	success := sessionResponse(initial, 200, "OK", "peer", contact, fullDescription)
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	sessionState(t, states, invite.Early, invite.Connecting)
	offer := sessionEvent(t, offers)
	if offer.state != invite.Connecting || offer.event.Dialog.RemoteTag != "peer" || offer.event.CSeq != session.Info().CSeq {
		t.Fatalf("offer notification = %+v, session = %+v", offer, session.Info())
	}
	requireDescription(t, offer.event.Description, []byte(fullDescription))
	sessionNoEvent(t, basicOffers)
	if ack, err := session.PrepareACK(); err == nil {
		ack.Release()
		t.Fatal("prepared a success ACK before the required delayed answer")
	}
	answer := pionDescription(t, []byte(sessionAnswer))
	if err := session.SetAnswer(answer); err != nil {
		t.Fatal(err)
	}
	answer.SessionName = "Application's copy"
	if state := sessionEvent(t, ackRequests); state != invite.Connecting {
		t.Fatalf("ACK delegation state = %v, want Connecting", state)
	}
	ack, err := session.PrepareACK()
	if err != nil {
		t.Fatal(err)
	}
	if state := session.Info().State; state != invite.Connecting {
		ack.Release()
		t.Fatalf("state after ACK preparation = %v, want Connecting", state)
	}
	sessionBody(t, ack.Message(), sessionAnswer)
	sessionUDPQuiet(t, peer, 30*time.Millisecond)
	if err := session.SendACK(t.Context(), ack); err != nil {
		ack.Release()
		t.Fatal(err)
	}
	wire, sent := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, sent, initial, "peer")
	sessionBody(t, sent, sessionAnswer)
	sessionState(t, states, invite.Connecting, invite.Confirmed)

	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
	if !bytes.Equal(replay, wire) {
		t.Fatalf("replayed ACK changed:\n%s\nwant:\n%s", replay, wire)
	}
	sessionNoEvent(t, ackRequests)
	sessionNoEvent(t, offers)
	sessionNoEvent(t, states)
}

func TestInitialClientRejectsDelayedOfferWithACKThenBYE(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	rejected := make(chan error, 2)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOffer: func(s *invite.Session, _ *sdp.SessionDescription) {
			rejected <- s.RejectOffer()
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	timing := []string{"t=3450010000 3450017200", "r=604800 3600 0 90000", "r=3600 60 0", "t=3450020000 3450027200", "r=86400 1800 0"}
	description := strings.NewReplacer(
		"o=fixture 12345 67890 IN IP4 192.0.2.10", "o=- 12345 1 IN IP4 0.0.0.0",
		"t=0 0", strings.Join(timing, "\r\n"),
	).Replace(fullDescription)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "peer", contact, description))
	sessionState(t, states, invite.Calling, invite.Connecting)
	if err := sessionEvent(t, rejected); err != nil {
		t.Fatal(err)
	}
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, "peer")
	if ack.Body() == nil {
		t.Fatal("rejected delayed offer has a bodyless ACK")
	}
	offer := pionDescription(t, []byte(description))
	answer := pionDescription(t, ack.Body().Bytes())
	answerOrigin := answer.Origin
	answerOrigin.SessionVersion = offer.Origin.SessionVersion
	if len(answer.MediaDescriptions) != len(offer.MediaDescriptions) || answerOrigin == offer.Origin {
		t.Fatalf("rejection answer did not supply its own origin and matching media: %+v", answer)
	}
	var gotTiming []string
	for line := range bytes.SplitSeq(ack.Body().Bytes(), []byte("\r\n")) {
		if bytes.HasPrefix(line, []byte("t=")) || bytes.HasPrefix(line, []byte("r=")) {
			gotTiming = append(gotTiming, string(line))
		}
	}
	if !slices.Equal(gotTiming, timing) {
		t.Fatalf("rejection answer timing = %q, want %q", gotTiming, timing)
	}
	for i, line := range answer.MediaDescriptions {
		media := line.MediaName
		original := offer.MediaDescriptions[i].MediaName
		if media.Media != original.Media || media.Port.Value != 0 || !slices.Equal(media.Protos, original.Protos) || len(media.Formats) == 0 {
			t.Fatalf("rejected media %d = %+v, offered %+v", i, media, original)
		}
		for _, format := range media.Formats {
			if !slices.Contains(original.Formats, format) {
				t.Fatalf("rejected media %d format %q was not offered", i, format)
			}
		}
	}
	_, bye := sessionUDPRequest(t, peer, sip.MethodBye)
	if sessionHeader(bye, "Call-ID") != sessionHeader(initial, "Call-ID") || !strings.HasSuffix(sessionHeader(bye, "To"), ";tag=peer") {
		t.Fatalf("BYE does not target the successful dialog: %q / %q", sessionHeader(bye, "Call-ID"), sessionHeader(bye, "To"))
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionState(t, states, invite.Confirmed, invite.Disconnected)
}

func TestInitialClientTerminalCauses(t *testing.T) {
	for _, tc := range []struct {
		name, reason, body string
		code               int
		received           bool
	}{
		{name: "busy", code: 486, reason: "Busy Here", received: true},
		{name: "capabilities on 488", code: 488, reason: "Not Acceptable Here", body: sessionAnswer, received: true},
		{name: "timeout", code: 408},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 20 * time.Millisecond, TD: 180 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			exchanges := make(chan invite.ExchangeResult, 4)
			session, dialog, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState:    func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnExchange: func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
			})
			held := service.FindSession(dialog)
			if held == nil {
				t.Fatal("dialog has no associated session")
			}
			defer func() {
				if held != nil {
					held.Release()
				}
			}()
			initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			if tc.received {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, tc.code, tc.reason, "peer", "", tc.body))
				_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
				sessionACKIdentity(t, ack, initial, "peer")
				if sessionHeader(ack, "Via") != sessionHeader(initial, "Via") {
					t.Fatal("failure ACK did not reuse the INVITE transaction branch")
				}
			}
			event := sessionState(t, states, invite.Calling, invite.Disconnected)
			info := held.Info()
			if event.Cause.Code != tc.code || event.Cause.Received != tc.received || info.State != invite.Disconnected ||
				info.Cause.Code != tc.code || info.Cause.Received != tc.received {
				t.Fatalf("terminal event = %+v, retained session = %+v", event, info)
			}
			if (event.Response != nil) != tc.received {
				t.Fatalf("terminal response = %v, want received %v", event.Response, tc.received)
			}
			if tc.received {
				response, err := event.Response.Clone()
				if err != nil || response.StatusCode() != tc.code || event.Cause.Reason != tc.reason {
					t.Fatalf("owned response snapshot = %v, %v", response, err)
				}
				sessionBody(t, response, tc.body)
			} else if !errors.Is(event.Cause.Err, sipforge.ErrTransactionTimeout) {
				t.Fatalf("local timeout cause = %v", event.Cause.Err)
			}
			select {
			case exchange := <-exchanges:
				if exchange.Remote != nil || exchange.Err == nil {
					t.Fatalf("non-success INVITE produced a successful exchange: %+v", exchange)
				}
			default:
			}
			another := held.Retain()
			if another == nil || another.Release() {
				t.Fatal("non-final session release reported destruction")
			}
			if session.Release() {
				t.Fatal("release of original handle destroyed the retained session")
			}
			if err := endpoint.Close(); err != nil {
				t.Fatal(err)
			}
			if state := held.Info(); state.State != invite.Disconnected || state.Cause.Code != tc.code {
				t.Fatalf("terminal state after endpoint shutdown = %+v", state)
			}
			final := held.Release()
			held = nil
			if !final {
				t.Fatal("final session release did not report destruction")
			}
		})
	}
}

func TestInitialClientCanceledSubmissionPreservesPreparedInvite(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 4)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	out, err := session.PrepareInvite(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, pending, err := session.SendInvite(ctx, out, transport, sessionPeerAddress(peer), invite.ClientSendOptions{}); err == nil || pending {
		t.Fatalf("canceled submission = pending %v, error %v", pending, err)
	}
	if state := session.Info().State; state != invite.Null || out.Message() == nil {
		t.Fatalf("canceled submission has state %v, draft = %v", state, out.Message())
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionNoEvent(t, states)
	result, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(peer), invite.ClientSendOptions{})
	if err != nil || (!pending && result.Err != nil) {
		t.Fatalf("resubmit prepared INVITE = %+v, pending %v, error %v", result, pending, err)
	}
	sessionUDPRequest(t, peer, sip.MethodInvite)
	sessionState(t, states, invite.Null, invite.Calling)
}

func TestInitialClientDelegatedACKOwnershipAndStrictRouteRetry(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 200 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	proxy, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	strict := "sip:proxy@" + sessionPeerAddress(proxy).String()
	unexpectedAnswer, err := invite.NewDescriptionBody(pionDescription(t, []byte(sessionAnswer)))
	if err != nil {
		t.Fatal(err)
	}
	fixtureVeto := errors.New("test veto for the prepared ACK")
	var attempts atomic.Int32
	_, err = endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-ack-veto",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if out.Message().Method().Kind() != sip.MethodAck {
				return nil
			}
			switch attempts.Add(1) {
			case 1:
				return fixtureVeto
			case 2:
				return out.Message().SetBody(unexpectedAnswer)
			default:
				return nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 8)
	delegations := make(chan struct{}, 4)
	type ackHandles struct{ submitted, retained *sipforge.SendContext }
	var handles atomic.Pointer[ackHandles]
	confirmedOwnership := make(chan bool, 4)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) {
			if event.State == invite.Confirmed {
				observed := handles.Load()
				confirmedOwnership <- observed != nil && observed.submitted.Message() == nil && observed.retained.Message() != nil
			}
			states <- event
		},
		OnACK: func(*invite.Session) { delegations <- struct{}{} },
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	success := sessionResponse(initial, 200, "OK", "peer", contact, sessionAnswer)
	success = bytes.Replace(success, []byte("\r\nVia:"), []byte("\r\nRecord-Route: <"+strict+">\r\nVia:"), 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), success)
	connecting := sessionState(t, states, invite.Calling, invite.Connecting)
	if connecting.Response == nil || connecting.Response.StatusCode() != 200 {
		t.Fatalf("Connecting did not own the successful response: %+v", connecting)
	}
	sessionEvent(t, delegations)
	ack, err := session.PrepareACK()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if ack.Message() != nil {
			ack.Release()
		}
	}()
	saved := ack.Retain()
	if saved == nil {
		t.Fatal("could not independently retain prepared ACK")
	}
	defer saved.Release()
	handles.Store(&ackHandles{ack, saved})
	if err := session.SendACK(t.Context(), ack); !errors.Is(err, fixtureVeto) {
		t.Fatalf("first ACK send = %v, want the local hook veto", err)
	}
	if ack.Message() == nil || session.Info().State != invite.Connecting {
		t.Fatal("first ACK refusal consumed the draft or confirmed the session")
	}
	if err := session.SendACK(t.Context(), ack); !errors.Is(err, invite.ErrInvalidDescription) {
		t.Fatalf("ACK with SDP added by transmit hook = %v, want invalid description", err)
	}
	if ack.Message() == nil || session.Info().State != invite.Connecting {
		t.Fatal("invalid encoded ACK consumed the draft or confirmed the session")
	}
	sessionUDPQuiet(t, proxy, 25*time.Millisecond)
	sessionNoEvent(t, states)
	if err := ack.Message().SetBody(nil); err != nil {
		t.Fatal(err)
	}
	if err := session.SendACK(t.Context(), ack); err != nil {
		t.Fatal(err)
	}
	wire, sent := sessionUDPRequest(t, proxy, sip.MethodAck)
	if !bytes.HasPrefix(wire, []byte("ACK "+strict+" SIP/2.0\r\n")) || !strings.Contains(sessionHeader(sent, "Route"), "<"+contact+">") {
		t.Fatalf("retried ACK did not traverse the strict route:\n%s", wire)
	}
	sessionACKIdentity(t, sent, initial, "peer")
	sessionBody(t, sent, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	if owned := sessionEvent(t, confirmedOwnership); !owned {
		t.Fatal("Confirmed callback observed incorrect transferred and retained ACK ownership")
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
}

func TestInitialSessionLookupAndFinalReleaseAreAtomic(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	transport, peer := sessionUDP(t, endpoint)
	for range 16 {
		session, dialog, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{})
		start := make(chan struct{})
		lookups := make(chan *invite.Session, 1)
		go func() {
			<-start
			lookups <- service.FindSession(dialog)
		}()
		close(start)
		final := session.Release()
		found := sessionEvent(t, lookups)
		if found != nil {
			foundFinal := found.Release()
			if final || !foundFinal {
				t.Fatalf("lookup acquired a live hold, original final = %v, lookup final = %v", final, foundFinal)
			}
		} else if !final {
			t.Fatal("final owner did not report destruction")
		}
		if leaked := service.FindSession(dialog); leaked != nil {
			leaked.Release()
			t.Fatal("session remained in dialog lookup after final release")
		}
	}
}
