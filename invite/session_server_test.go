package invite_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const sessionRequestSequence = 314

func sessionWireInvite(target, contact, sentBy, protocol, fields string, body []byte) []byte {
	wire := fmt.Appendf(nil, "INVITE %s SIP/2.0\r\nVia: SIP/2.0/%s %s;branch=z9hG4bK-session-initial;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:caller@example.test>;tag=caller\r\nTo: <sip:callee@example.test>\r\n"+
		"Call-ID: initial-session@example.test\r\nCSeq: %d INVITE\r\nContact: <%s>\r\n%sContent-Length: %d\r\n\r\n",
		target, protocol, sentBy, sessionRequestSequence, contact, fields, len(body))
	return append(wire, body...)
}

func sessionWireACK(target, sentBy, protocol, to string, sequence int, body string) []byte {
	wire := fmt.Appendf(nil, "ACK %s SIP/2.0\r\nVia: SIP/2.0/%s %s;branch=z9hG4bK-session-ack-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:caller@example.test>;tag=caller\r\nTo: %s\r\n"+
		"Call-ID: initial-session@example.test\r\nCSeq: %d ACK\r\n", target, protocol, sentBy, sequence, to, sequence)
	if body != "" {
		wire = append(wire, sdpField...)
	}
	return fmt.Appendf(wire, "Content-Length: %d\r\n\r\n%s", len(body), body)
}

type sessionServerResult struct {
	session *invite.Session
	err     error
}

func sessionServerReceiver(t *testing.T, endpoint *sipforge.Endpoint, service *invite.Service, address netip.AddrPort, transport string, options invite.SessionOptions) <-chan sessionServerResult {
	t.Helper()
	results := make(chan sessionServerResult, 4)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-server",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := service.NewServer(in, invite.ServerOptions{
				SessionOptions: options,
				Dialog: sipforge.ServerDialogOptions{
					ContactText: []byte("<sip:callee@" + address.String() + transport + ">"),
				},
			})
			results <- sessionServerResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func sessionServer(t *testing.T, results <-chan sessionServerResult) *invite.Session {
	t.Helper()
	result := sessionEvent(t, results)
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.session == nil {
		t.Fatal("server session is absent")
	}
	t.Cleanup(func() { result.session.Release() })
	if state := result.session.Info().State; state != invite.Null {
		t.Fatalf("new server state = %v, want Null", state)
	}
	return result.session
}

func sessionSendResponse(t *testing.T, session *invite.Session, state invite.State, code int, reason string, description *sdp.SessionDescription) {
	t.Helper()
	out, err := session.PrepareResponse(code, reason, description)
	if err != nil {
		t.Fatal(err)
	}
	if current := session.Info().State; current != state {
		out.Release()
		t.Fatalf("state after preparing %d = %v, want %v", code, current, state)
	}
	if out.Message().StatusCode() != code || (reason != "" && string(out.Message().ReasonPhrase()) != reason) {
		out.Release()
		t.Fatalf("prepared response does not carry status %d %q", code, reason)
	}
	result, pending, err := session.SendResponse(t.Context(), out)
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
}

func TestInitialServerFirstResponseAndLocalRejection(t *testing.T) {
	for _, first := range []int{100, 180, 486} {
		t.Run(strconv.Itoa(first), func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 80 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
			})
			peerAddress := sessionPeerAddress(peer).String()
			target := "sip:callee@" + transport.LocalAddr().String()
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+peerAddress, peerAddress, "UDP", "Timestamp: 12.5\r\n", nil))
			session := sessionServer(t, results)
			sessionNoEvent(t, states)
			sessionUDPQuiet(t, peer, 30*time.Millisecond)

			sessionSendResponse(t, session, invite.Null, first, "Fixture response", nil)
			_, response := sessionUDPRead(t, peer)
			if response.StatusCode() != first || string(response.ReasonPhrase()) != "Fixture response" {
				t.Fatalf("first response = %d %q, want %d Fixture response", response.StatusCode(), response.ReasonPhrase(), first)
			}
			switch first {
			case 100:
				sessionState(t, states, invite.Null, invite.Incoming)
				if sessionHeader(response, "To") != "<sip:callee@example.test>" || !strings.HasPrefix(sessionHeader(response, "Timestamp"), "12.5") {
					t.Fatalf("100 To / Timestamp = %q / %q", sessionHeader(response, "To"), sessionHeader(response, "Timestamp"))
				}
				sessionSendResponse(t, session, invite.Incoming, 180, "Ringing", nil)
				_, ringing := sessionUDPRead(t, peer)
				if ringing.StatusCode() != 180 || !strings.Contains(sessionHeader(ringing, "To"), ";tag=") {
					t.Fatalf("ringing response = %d, To %q", ringing.StatusCode(), sessionHeader(ringing, "To"))
				}
				sessionState(t, states, invite.Incoming, invite.Early)
			case 180:
				sessionState(t, states, invite.Null, invite.Incoming)
				sessionState(t, states, invite.Incoming, invite.Early)
				if !strings.Contains(sessionHeader(response, "To"), ";tag=") {
					t.Fatalf("ringing To is untagged: %q", sessionHeader(response, "To"))
				}
			case 486:
				event := sessionState(t, states, invite.Null, invite.Disconnected)
				if event.Cause.Code != 486 || event.Cause.Received {
					t.Fatalf("local rejection cause = %+v", event.Cause)
				}
			}
			sessionUDPQuiet(t, peer, 30*time.Millisecond)
			sessionNoEvent(t, states)
		})
	}
}

func TestInitialServerOfferedPreviewAndSuccessACK(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	offers := make(chan *sdp.SessionDescription, 4)
	exchanges := make(chan invite.ExchangeResult, 8)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState:    func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOffer:    func(_ *invite.Session, offer *sdp.SessionDescription) { offers <- offer },
		OnExchange: func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
	})
	peerAddress := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+peerAddress, peerAddress, "UDP", sdpField, []byte(fullDescription)))
	session := sessionServer(t, results)
	requireDescription(t, sessionEvent(t, offers), []byte(fullDescription))
	if err := session.SetAnswer(pionDescription(t, []byte(sessionAnswer))); err != nil {
		t.Fatal(err)
	}
	sessionSendResponse(t, session, invite.Null, 183, "Session Progress", nil)
	_, provisional := sessionUDPRead(t, peer)
	if provisional.StatusCode() != 183 {
		t.Fatalf("provisional status = %d, want 183", provisional.StatusCode())
	}
	sessionBody(t, provisional, sessionAnswer)
	sessionState(t, states, invite.Null, invite.Incoming)
	sessionState(t, states, invite.Incoming, invite.Early)

	sessionSendResponse(t, session, invite.Early, 200, "OK", nil)
	firstWire, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("final status = %d, want 200", success.StatusCode())
	}
	sessionBody(t, success, sessionAnswer)
	sessionState(t, states, invite.Early, invite.Connecting)
	to := sessionHeader(success, "To")
	if to != sessionHeader(provisional, "To") || !strings.Contains(to, ";tag=") {
		t.Fatalf("success To = %q, provisional To = %q", to, sessionHeader(provisional, "To"))
	}

	for _, bad := range []struct {
		to       string
		sequence int
	}{
		{to, sessionRequestSequence + 1},
		{"<sip:callee@example.test>;tag=unrelated", sessionRequestSequence},
	} {
		sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, peerAddress, "UDP", bad.to, bad.sequence, ""))
		replay, _ := sessionUDPRead(t, peer)
		if !bytes.Equal(replay, firstWire) {
			t.Fatalf("success repeat after unrelated ACK = %q, want %q", replay, firstWire)
		}
		sessionNoEvent(t, states)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, peerAddress, "UDP", to, sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionUDPQuiet(t, peer, 135*time.Millisecond)
	sessionNoEvent(t, states)
	outcome := sessionEvent(t, exchanges)
	if outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	requireDescription(t, outcome.Local, []byte(sessionAnswer))
	requireDescription(t, outcome.Remote, []byte(fullDescription))
	sessionNoEvent(t, exchanges)
}

type sessionTCPPeer struct {
	conn   net.Conn
	reader *bufio.Reader
}

func sessionTCPConnect(t *testing.T, address netip.AddrPort) sessionTCPPeer {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", address.String(), sessionTestWait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return sessionTCPPeer{conn, bufio.NewReader(conn)}
}

func (peer sessionTCPPeer) write(t *testing.T, wire []byte) {
	t.Helper()
	if err := peer.conn.SetWriteDeadline(time.Now().Add(sessionTestWait)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.conn.Write(wire); err != nil || n != len(wire) {
		t.Fatalf("TCP write = %d / %d, %v", n, len(wire), err)
	}
}

func (peer sessionTCPPeer) read(t *testing.T, deadline time.Time) ([]byte, *sip.Message) {
	t.Helper()
	if err := peer.conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var wire []byte
	var length int
	for {
		line, err := peer.reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SIP stream: %v after %q", err, wire)
		}
		wire = append(wire, line...)
		if line == "\r\n" {
			break
		}
		if name, value, found := strings.Cut(line, ":"); found && (strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "l")) {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 || length > 8192 {
				t.Fatalf("unexpected TCP Content-Length %q", value)
			}
		}
		if len(wire) > 8192 {
			t.Fatal("SIP header block exceeded fixture capacity")
		}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(peer.reader, body); err != nil {
		t.Fatal(err)
	}
	wire = append(wire, body...)
	return wire, parseDescriptionMessage(t, wire)
}

func (peer sessionTCPPeer) quiet(t *testing.T, wait time.Duration) {
	t.Helper()
	if err := peer.conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	value, err := peer.reader.Peek(1)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("wanted TCP read timeout, got %q, %v", value, err)
	}
}

func sessionTCPServer(t *testing.T, endpoint *sipforge.Endpoint, service *invite.Service, options invite.SessionOptions) (sessionTCPPeer, string, string, <-chan sessionServerResult) {
	t.Helper()
	listener, err := endpoint.StartTCP(sessionLoopback, sipforge.TCPListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	results := sessionServerReceiver(t, endpoint, service, listener.LocalAddr(), ";transport=tcp", options)
	peer := sessionTCPConnect(t, listener.LocalAddr())
	target := "sip:callee@" + listener.LocalAddr().String() + ";transport=tcp"
	return peer, peer.conn.LocalAddr().String(), target, results
}

func TestInitialServerDirectOfferlessSuccessOnTCP(t *testing.T) {
	t1 := 30 * time.Millisecond
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 90 * time.Millisecond})
	states := make(chan invite.StateEvent, 8)
	exchanges := make(chan invite.ExchangeResult, 8)
	retired := make(chan time.Time, 2)
	peer, peerAddress, target, results := sessionTCPServer(t, endpoint, service, invite.SessionOptions{
		OnState:    func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnExchange: func(_ *invite.Session, event invite.ExchangeResult) { exchanges <- event },
		OnTransaction: func(_ *invite.Session, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.State == sipforge.TransactionDestroyed {
				retired <- time.Now()
			}
		},
	})
	peer.write(t, sessionWireInvite(target, "sip:caller@"+peerAddress+";transport=tcp", peerAddress, "TCP", "", nil))
	session := sessionServer(t, results)
	out, err := session.PrepareResponse(200, "OK", nil)
	if err == nil {
		out.Release()
		t.Fatal("offerless INVITE permitted 200 without an offer")
	}
	start := time.Now()
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(fullDescription)))
	wire, success := peer.read(t, time.Now().Add(sessionTestWait))
	if success.StatusCode() != 200 {
		t.Fatalf("first response = %d, want direct 200", success.StatusCode())
	}
	sessionBody(t, success, fullDescription)
	sessionState(t, states, invite.Null, invite.Connecting)
	sessionNoEvent(t, exchanges)
	repeat, _ := peer.read(t, time.Now().Add(sessionTestWait))
	if !bytes.Equal(repeat, wire) {
		t.Fatalf("TCP retransmission changed:\n%s\nwant:\n%s", repeat, wire)
	}
	peer.write(t, sessionWireACK(target, peerAddress, "TCP", sessionHeader(success, "To"), sessionRequestSequence, sessionAnswer))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	exchange := sessionEvent(t, exchanges)
	if exchange.Err != nil || exchange.Preview {
		t.Fatalf("delayed offer exchange = %+v", exchange)
	}
	requireDescription(t, exchange.Local, []byte(fullDescription))
	requireDescription(t, exchange.Remote, []byte(sessionAnswer))
	peer.quiet(t, 110*time.Millisecond)
	sessionNoEvent(t, retired)
	if elapsed := sessionEvent(t, retired).Sub(start); elapsed+15*time.Millisecond < 64*t1 {
		t.Fatalf("ACK ended the INVITE transaction after %v, want independent Timer L at %v", elapsed, 64*t1)
	}
	if state := session.Info().State; state != invite.Confirmed {
		t.Fatalf("Timer L cleanup changed Confirmed session state to %v", state)
	}
	sessionNoEvent(t, states)
	sessionNoEvent(t, exchanges)
}

func TestInitialServerTCPRepeatsUntilFixedTimeoutAndIgnoresLateACK(t *testing.T) {
	t1 := 25 * time.Millisecond
	t2 := 80 * time.Millisecond
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: t2, TD: 400 * time.Millisecond})
	states := make(chan invite.StateEvent, 8)
	peer, peerAddress, target, results := sessionTCPServer(t, endpoint, service, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	peer.write(t, sessionWireInvite(target, "sip:caller@"+peerAddress+";transport=tcp", peerAddress, "TCP", sdpField, []byte(fullDescription)))
	session := sessionServer(t, results)
	start := time.Now()
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	firstWire, success := peer.read(t, start.Add(sessionTestWait))
	if success.StatusCode() != 200 {
		t.Fatalf("first response = %d, want 200", success.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	if err := endpoint.SetTransactionTimers(sipforge.TransactionTimers{T1: 5 * time.Millisecond, T2: 10 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}

	repeats := 0
	interval, minimum := t1, time.Duration(0)
	var bye *sip.Message
	for bye == nil {
		wire, message := peer.read(t, start.Add(64*t1+700*time.Millisecond))
		if message.Method().Kind() == sip.MethodBye {
			bye = message
			break
		}
		if !bytes.Equal(wire, firstWire) {
			t.Fatalf("TCP retransmission changed:\n%s\nwant:\n%s", wire, firstWire)
		}
		repeats++
		minimum += interval
		interval = min(2*interval, t2)
		if elapsed := time.Since(start); elapsed+15*time.Millisecond < minimum {
			t.Fatalf("TCP repeat %d after %v, want no earlier than %v", repeats, elapsed, minimum)
		}
	}
	if elapsed := time.Since(start); elapsed+15*time.Millisecond < 64*t1 || repeats < 4 {
		t.Fatalf("timeout BYE after %v and %d repeats, want deadline %v with repeated 2xx", elapsed, repeats, 64*t1)
	}
	if reason := sessionHeader(bye, "Reason"); !strings.HasPrefix(reason, "SIP;cause=408") {
		t.Fatalf("timeout BYE Reason = %q", reason)
	}
	if state := session.Info().State; state != invite.Connecting {
		t.Fatalf("state before BYE completion = %v, want Connecting", state)
	}
	peer.write(t, sessionWireACK(target, peerAddress, "TCP", sessionHeader(success, "To"), sessionRequestSequence, ""))
	peer.write(t, sessionResponse(bye, 200, "OK", "", "", ""))
	event := sessionState(t, states, invite.Connecting, invite.Disconnected)
	if event.Cause.Code != 408 || event.Cause.Received {
		t.Fatalf("late ACK terminal cause = %+v", event.Cause)
	}
	peer.quiet(t, 120*time.Millisecond)
	sessionNoEvent(t, states)
}

func TestInitialServerAnswersFromOfferCallback(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	completed := make(chan error, 4)
	answer := pionDescription(t, []byte(sessionAnswer))
	ctx := t.Context()
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOfferDetail: func(session *invite.Session, event invite.OfferEvent) {
			if event.CSeq != sessionRequestSequence || event.Description == nil {
				completed <- fmt.Errorf("unexpected incoming offer: %+v", event)
				return
			}
			if err := session.SetAnswer(answer); err != nil {
				completed <- err
				return
			}
			out, err := session.PrepareResponse(200, "OK", nil)
			if err != nil {
				completed <- err
				return
			}
			result, pending, err := session.SendResponse(ctx, out)
			if err != nil {
				out.Release()
			} else if !pending {
				err = result.Err
			}
			completed <- err
		},
	})
	address := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+address, address, "UDP", sdpField, []byte(fullDescription)))
	if err := sessionEvent(t, completed); err != nil {
		t.Fatal(err)
	}
	accepted := sessionEvent(t, results)
	if accepted.err != nil {
		t.Fatal(accepted.err)
	}
	defer accepted.session.Release()
	_, response := sessionUDPRead(t, peer)
	if response.StatusCode() != 200 {
		t.Fatalf("first response from offer callback = %d, want 200", response.StatusCode())
	}
	sessionBody(t, response, sessionAnswer)
	sessionState(t, states, invite.Null, invite.Connecting)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(response, "To"), sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionNoEvent(t, states)
}

func TestInitialServerRejectsSDPReplacedByTransmitHook(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	unexpectedAnswer, err := invite.NewDescriptionBody(pionDescription(t, []byte(strings.Replace(sessionAnswer, "44500", "44502", 1))))
	if err != nil {
		t.Fatal(err)
	}
	var replace atomic.Bool
	replace.Store(true)
	_, err = endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-response-sdp-replacement",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 200 && replace.Swap(false) {
				return out.Message().SetBody(unexpectedAnswer)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	peerAddress := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+peerAddress, peerAddress, "UDP", sdpField, []byte(fullDescription)))
	session := sessionServer(t, results)
	out, err := session.PrepareResponse(200, "OK", pionDescription(t, []byte(sessionAnswer)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	answer := out.Message().Body()
	if _, pending, err := session.SendResponse(t.Context(), out); !errors.Is(err, invite.ErrInvalidDescription) || pending || replace.Load() {
		t.Fatalf("mutated response submission = pending %v, error %v, hook invoked %v", pending, err, !replace.Load())
	}
	if state := session.Info().State; state != invite.Null || out.Message() == nil {
		t.Fatalf("invalid encoded response has state %v, draft = %v", state, out.Message())
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionNoEvent(t, states)
	if err := out.Message().SetBody(answer); err != nil {
		t.Fatal(err)
	}
	result, pending, err := session.SendResponse(t.Context(), out)
	if err != nil || (!pending && result.Err != nil) {
		t.Fatalf("resubmit restored response = %+v, pending %v, error %v", result, pending, err)
	}
	_, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("retried response = %d, want 200", success.StatusCode())
	}
	sessionBody(t, success, sessionAnswer)
	sessionState(t, states, invite.Null, invite.Connecting)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, peerAddress, "UDP", sessionHeader(success, "To"), sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
}

func TestInitialServerMatchesACKAfterInviteTransactionRetires(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 100 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	transactions := make(chan *sipforge.Transaction, 2)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionTransmit && event.State == sipforge.TransactionAccepted {
				transactions <- tx.Retain()
			}
		},
	})
	address := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+address, address, "UDP", sdpField, []byte(fullDescription)))
	session := sessionServer(t, results)
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	wire, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("first response = %d, want 200", success.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	tx := sessionEvent(t, transactions)
	if tx == nil {
		t.Fatal("could not retain the accepted INVITE transaction")
	}
	defer tx.Release()
	if err := tx.Terminate(0); err != nil {
		t.Fatal(err)
	}
	if found := endpoint.FindTransaction(tx.Info().Key); found != nil {
		found.Release()
		t.Fatal("terminated INVITE transaction remains registered")
	}
	replay, _ := sessionUDPRead(t, peer)
	if !bytes.Equal(replay, wire) {
		t.Fatalf("success replay changed upon transaction retirement:\n%s\nwant:\n%s", replay, wire)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(success, "To"), sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionUDPQuiet(t, peer, 220*time.Millisecond)
	sessionNoEvent(t, states)
}
