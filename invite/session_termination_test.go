package invite_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"net"
	"strings"
	"sync"
	"sync/atomic"

	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

var sessionLocalEnd = invite.Cause{Code: 603, Reason: "Application ended the call"}

func sessionPrepareEnd(t *testing.T, session *invite.Session, method sip.MethodKind, cause invite.Cause) *invite.End {
	t.Helper()
	end, err := session.PrepareEnd(cause)
	if err != nil {
		t.Fatal(err)
	}
	if end == nil {
		t.Fatalf("no prepared end operation for method %v", method)
	}
	t.Cleanup(end.Release)
	if message := end.Message(); message == nil || message.Method().Kind() != method {
		t.Fatalf("prepared end message = %v, want method %v", message, method)
	}
	return end
}

func sessionSendEnd(t *testing.T, end *invite.End) {
	t.Helper()
	if err := end.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func sessionCSeqMethod(t *testing.T, message *sip.Message) string {
	t.Helper()
	_, method, found := strings.Cut(sessionHeader(message, "CSeq"), " ")
	if !found {
		t.Fatalf("missing CSeq method: %q", sessionHeader(message, "CSeq"))
	}
	return method
}

func TestSessionCancelWaitsForTryingAndSettlesOnInviteFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deferred bool
		code     int
		reason   string
	}{
		{name: "deferred before Trying", deferred: true, code: 487, reason: "Request Terminated"},
		{name: "explicit after Trying", code: 487, reason: "Request Terminated"},
		{name: "admitted CANCEL followed by Busy", code: 486, reason: "Busy Here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 110 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			trying, canceled := make(chan struct{}, 4), make(chan struct{}, 4)
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					if event.Kind != sipforge.TransactionReceive {
						return
					}
					switch {
					case event.StatusCode == 100 && tx.Info().Method.Kind() == sip.MethodInvite:
						trying <- struct{}{}
					case event.StatusCode == 200 && tx.Info().Method.Kind() == sip.MethodCancel:
						canceled <- struct{}{}
					}
				},
			})
			initial := sessionSendInvite(t, session, nil, transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			if tc.deferred {
				end, err := session.PrepareEnd(sessionLocalEnd)
				if err != nil || end != nil {
					if end != nil {
						end.Release()
					}
					t.Fatalf("end before provisional returned %v, %v", end, err)
				}
				sessionUDPQuiet(t, peer, 25*time.Millisecond)
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 100, "Trying", "", "", ""))
			sessionEvent(t, trying)
			if !tc.deferred {
				end := sessionPrepareEnd(t, session, sip.MethodCancel, sessionLocalEnd)
				sessionUDPQuiet(t, peer, 25*time.Millisecond)
				sessionSendEnd(t, end)
			}
			_, cancel := sessionUDPRequest(t, peer, sip.MethodCancel)
			sequence, _, _ := strings.Cut(sessionHeader(initial, "CSeq"), " ")
			if sessionHeader(cancel, "CSeq") != sequence+" CANCEL" {
				t.Fatalf("CANCEL CSeq = %q, want %s CANCEL", sessionHeader(cancel, "CSeq"), sequence)
			}
			for _, name := range []string{"Call-ID", "From", "To", "Via"} {
				if got, want := sessionHeader(cancel, name), sessionHeader(initial, name); got != want {
					t.Fatalf("CANCEL %s = %q, want %q", name, got, want)
				}
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(cancel, 200, "OK", "caller-peer", "", ""))
			sessionEvent(t, canceled)
			if state := session.Info().State; state != invite.Calling {
				t.Fatalf("CANCEL response changed state to %v", state)
			}
			sessionNoEvent(t, states)
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, tc.code, tc.reason, "caller-peer", "", ""))
			_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
			sessionACKIdentity(t, ack, initial, "caller-peer")
			if sessionHeader(ack, "Via") != sessionHeader(initial, "Via") {
				t.Fatalf("%d ACK did not match the INVITE transaction branch", tc.code)
			}
			event := sessionState(t, states, invite.Calling, invite.Disconnected)
			if event.Response == nil || event.Response.StatusCode() != tc.code {
				t.Fatalf("terminal response snapshot = %v, want received %d", event.Response, tc.code)
			}
			if info := session.Info(); info.LocalEnd.Code != sessionLocalEnd.Code || info.LocalEnd.Reason != sessionLocalEnd.Reason || info.EndStatus != tc.code {
				t.Fatalf("canceled session outcome = %+v, want local cause %+v and INVITE status %d", info, sessionLocalEnd, tc.code)
			}
		})
	}
}

func TestSessionClientSuccessSurvivesDeferredCancelAndEndsByBYE(t *testing.T) {
	for _, outcome := range []int{200, 408} {
		t.Run(fmt.Sprint(outcome), func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond, T2: 160 * time.Millisecond, TD: 220 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			fixtureVeto := errors.New("test rejected the first BYE write")
			var veto atomic.Bool
			veto.Store(outcome == 200)
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "invite-session-test-bye-veto",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if out.Message().Method().Kind() == sip.MethodBye && veto.Swap(false) {
						return fixtureVeto
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			states := make(chan invite.StateEvent, 8)
			session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
			})
			initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			deferred, err := session.PrepareEnd(invite.Cause{Code: 486, Reason: "Deferred before success"})
			if err != nil || deferred != nil {
				if deferred != nil {
					deferred.Release()
				}
				t.Fatalf("end before racing success = %v, %v", deferred, err)
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 200, "OK", "peer", contact, sessionAnswer))
			sessionState(t, states, invite.Calling, invite.Connecting)
			_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
			sessionACKIdentity(t, ack, initial, "peer")
			sessionState(t, states, invite.Connecting, invite.Confirmed)
			if info := session.Info(); !info.Participating || info.LocalEnd.Code != 0 {
				t.Fatalf("racing success did not clear the deferred end: %+v", info)
			}
			end := sessionPrepareEnd(t, session, sip.MethodBye, sessionLocalEnd)
			sessionUDPQuiet(t, peer, 25*time.Millisecond)
			if info := session.Info(); !info.Participating || info.State != invite.Confirmed {
				t.Fatalf("prepared but unsubmitted BYE changed participation: %+v", info)
			}
			if outcome == 200 {
				prepared := end.Message()
				if err := end.Send(t.Context()); !errors.Is(err, fixtureVeto) || end.Message() != prepared {
					t.Fatalf("rejected BYE send = %v, live draft = %v", err, end.Message() == prepared)
				}
				if info := session.Info(); !info.Participating || info.LocalEnd.Code != 0 {
					t.Fatalf("rejected BYE changed the session: %+v", info)
				}
				sessionUDPQuiet(t, peer, 25*time.Millisecond)
			}
			sessionSendEnd(t, end)
			_, bye := sessionUDPRequest(t, peer, sip.MethodBye)
			if info := session.Info(); info.Participating || info.State != invite.Confirmed {
				t.Fatalf("accepted BYE state before final = %+v", info)
			}
			if sessionHeader(bye, "Call-ID") != sessionHeader(initial, "Call-ID") || !strings.HasSuffix(sessionHeader(bye, "To"), ";tag=peer") {
				t.Fatalf("BYE does not target the confirmed dialog: %q / %q", sessionHeader(bye, "Call-ID"), sessionHeader(bye, "To"))
			}
			if outcome == 200 {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, outcome, "OK", "", "", ""))
			}
			sessionState(t, states, invite.Confirmed, invite.Disconnected)
			if info := session.Info(); info.Participating || info.LocalEnd.Code != sessionLocalEnd.Code || info.LocalEnd.Reason != sessionLocalEnd.Reason || info.EndStatus != outcome {
				t.Fatalf("settled BYE outcome = %+v, want local cause %+v and BYE status %d", info, sessionLocalEnd, outcome)
			}
		})
	}
}

func sessionWireDialogRequest(initial *sip.Message, target, method, via, to string, cseq int) []byte {
	return fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n",
		method, target, via, sessionHeader(initial, "From"), to, sessionHeader(initial, "Call-ID"), cseq, method)
}

func sessionInitialServerInvite(t *testing.T, transport *sipforge.Transport, peer *net.UDPConn, results <-chan sessionServerResult) (*invite.Session, *sip.Message, string, string) {
	t.Helper()
	address := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	wire := sessionWireInvite(target, "sip:caller@"+address, address, "UDP", sdpField, []byte(fullDescription))
	sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	return sessionServer(t, results), parseDescriptionMessage(t, wire), target, address
}

func TestSessionServerCancelEndsRingingAndFailureACKAddsNoState(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	session, initial, target, _ := sessionInitialServerInvite(t, transport, peer, results)
	sessionSendResponse(t, session, invite.Null, 180, "Ringing", nil)
	_, ringing := sessionUDPRead(t, peer)
	if ringing.StatusCode() != 180 {
		t.Fatalf("ringing status = %d", ringing.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Incoming)
	sessionState(t, states, invite.Incoming, invite.Early)
	via := sessionHeader(initial, "Via")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "CANCEL", via, sessionHeader(initial, "To"), sessionRequestSequence))
	statuses := make(map[string]int)
	var final *sip.Message
	for range 2 {
		_, response := sessionUDPRead(t, peer)
		method := sessionCSeqMethod(t, response)
		statuses[method] = response.StatusCode()
		if method == "INVITE" {
			final = response
		}
	}
	if statuses["CANCEL"] != 200 || statuses["INVITE"] != 487 {
		t.Fatalf("CANCEL and INVITE outcomes = %v, want CANCEL 200 and INVITE 487", statuses)
	}
	if event := sessionState(t, states, invite.Early, invite.Disconnected); event.Cause.Code != 487 {
		t.Fatalf("canceled server state cause = %+v, want 487", event.Cause)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "ACK", via, sessionHeader(final, "To"), sessionRequestSequence))
	sessionUDPQuiet(t, peer, 140*time.Millisecond)
	sessionNoEvent(t, states)
}

func TestSessionServerPeerBYEEndsParticipationBeforeOrAfterACK(t *testing.T) {
	for _, tc := range []struct {
		name         string
		ackBeforeBYE bool
		ackAfterBYE  bool
	}{
		{name: "ACK before BYE", ackBeforeBYE: true},
		{name: "ACK after BYE", ackAfterBYE: true},
		{name: "no ACK after BYE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t1 := 110 * time.Millisecond
			if !tc.ackBeforeBYE && !tc.ackAfterBYE {
				t1 = 14 * time.Millisecond
			}
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 150 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
			})
			session, initial, target, address := sessionInitialServerInvite(t, transport, peer, results)
			accepted := time.Now()
			sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
			successWire, success := sessionUDPRead(t, peer)
			if success.StatusCode() != 200 {
				t.Fatalf("first response = %d, want 200", success.StatusCode())
			}
			sessionState(t, states, invite.Null, invite.Connecting)
			from := invite.Connecting
			if tc.ackBeforeBYE {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(success, "To"), sessionRequestSequence, ""))
				sessionState(t, states, invite.Connecting, invite.Confirmed)
				from = invite.Confirmed
			}
			via := "SIP/2.0/UDP " + address + ";branch=z9hG4bK-session-peer-bye;rport"
			bye := sessionWireDialogRequest(initial, target, "BYE", via, sessionHeader(success, "To"), sessionRequestSequence+1)
			sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
			sessionReadPeerBYEResponse(t, peer, successWire)
			if event := sessionState(t, states, from, invite.Disconnected); event.Cause.Code != 200 {
				t.Fatalf("peer termination cause = %+v, want 200", event.Cause)
			}
			if info := session.Info(); info.Participating || info.LocalEnd.Code != 0 {
				t.Fatalf("peer BYE settled as a local end or kept participating: %+v", info)
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
			sessionReadPeerBYEResponse(t, peer, successWire)
			if !tc.ackBeforeBYE {
				wire, _ := sessionUDPRead(t, peer)
				if !bytes.Equal(wire, successWire) {
					t.Fatalf("INVITE success did not repeat unchanged after peer BYE: %q, want %q", wire, successWire)
				}
				if tc.ackAfterBYE {
					sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(success, "To"), sessionRequestSequence, ""))
					sessionUDPQuiet(t, peer, 330*time.Millisecond)
				} else {
					sessionReadOnlyFrozenResponses(t, peer, successWire, accepted.Add(64*t1+180*time.Millisecond))
					sessionUDPQuiet(t, peer, 170*time.Millisecond)
				}
				if info := session.Info(); info.State != invite.Disconnected || info.Cause.Code != 200 {
					t.Fatalf("success replay changed the peer termination outcome: %+v", info)
				}
			}
			sessionNoEvent(t, states)
		})
	}
}

func sessionReadPeerBYEResponse(t *testing.T, peer *net.UDPConn, success []byte) {
	t.Helper()
	deadline := time.Now().Add(sessionTestWait)
	for {
		wire, reply := sessionUDPReadUntil(t, peer, deadline)
		if bytes.Equal(wire, success) {
			continue
		}
		if reply.StatusCode() != 200 || sessionCSeqMethod(t, reply) != "BYE" {
			t.Fatalf("peer BYE response = %d / %q", reply.StatusCode(), sessionHeader(reply, "CSeq"))
		}
		return
	}
}

func sessionReadOnlyFrozenResponses(t *testing.T, peer *net.UDPConn, success []byte, deadline time.Time) {
	t.Helper()
	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var wire [8192]byte
	for {
		n, _, err := peer.ReadFromUDPAddrPort(wire[:])
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				return
			}
			t.Fatal(err)
		}
		if !bytes.Equal(wire[:n], success) {
			t.Fatalf("unexpected datagram after peer BYE: %q, want frozen INVITE success", wire[:n])
		}
	}
}

func TestSessionServerSubmittedBYEWaitsForACKOrOriginalDeadline(t *testing.T) {
	for _, acknowledged := range []bool{true, false} {
		name, t1 := "missing ACK", 10*time.Millisecond
		if acknowledged {
			name, t1 = "matching ACK", 120*time.Millisecond
		}
		t.Run(name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: t1, T2: 140 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			confirmedAtTransmit := make(chan bool, 4)
			var confirmed atomic.Bool
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "invite-session-test-gated-bye-order",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if out.Message().Method().Kind() == sip.MethodBye {
						confirmedAtTransmit <- confirmed.Load()
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) {
					if event.State == invite.Confirmed {
						confirmed.Store(true)
					}
					states <- event
				},
			})
			session, initial, target, address := sessionInitialServerInvite(t, transport, peer, results)
			accepted := time.Now()
			sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
			wire, success := sessionUDPRead(t, peer)
			if success.StatusCode() != 200 {
				t.Fatalf("first response = %d, want 200", success.StatusCode())
			}
			sessionState(t, states, invite.Null, invite.Connecting)
			end := sessionPrepareEnd(t, session, sip.MethodBye, sessionLocalEnd)
			before := session.Info()
			sessionSendEnd(t, end)
			if info := session.Info(); info.State != invite.Connecting || info.Participating != before.Participating {
				t.Fatalf("queued BYE changed state or participation: %+v", info)
			}
			sessionNoEvent(t, states)
			if acknowledged {
				sessionUDPQuiet(t, peer, 25*time.Millisecond)
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(success, "To"), sessionRequestSequence, ""))
				sessionState(t, states, invite.Connecting, invite.Confirmed)
			}
			var bye *sip.Message
			deadline := time.Now().Add(sessionTestWait)
			for bye == nil {
				datagram, message := sessionUDPReadUntil(t, peer, deadline)
				if message.Method().Kind() == sip.MethodBye {
					bye = message
					break
				}
				if !bytes.Equal(datagram, wire) {
					t.Fatalf("unexpected datagram before gated BYE: %q", datagram)
				}
			}
			if sentAfterConfirmation := sessionEvent(t, confirmedAtTransmit); sentAfterConfirmation != acknowledged {
				t.Fatalf("BYE transmit observed confirmation %v, want %v", sentAfterConfirmation, acknowledged)
			}
			if sessionHeader(bye, "To") != sessionHeader(initial, "From") || sessionHeader(bye, "From") != sessionHeader(success, "To") {
				t.Fatalf("gated BYE tags do not target the dialog: To %q / From %q", sessionHeader(bye, "To"), sessionHeader(bye, "From"))
			}
			if !acknowledged {
				if elapsed := time.Since(accepted); elapsed+15*time.Millisecond < 64*t1 {
					t.Fatalf("BYE without ACK was sent after %v, want at least %v", elapsed, 64*t1)
				}
				if reason := sessionHeader(bye, "Reason"); !strings.HasPrefix(reason, "SIP;cause=408") {
					t.Fatalf("unacknowledged dialog BYE reason = %q, want SIP cause 408", reason)
				}
			} else {
				via := "SIP/2.0/UDP " + address + ";branch=z9hG4bK-session-crossing-bye;rport"
				crossing := sessionWireDialogRequest(initial, target, "BYE", via, sessionHeader(success, "To"), sessionRequestSequence+1)
				sessionUDPWrite(t, peer, transport.LocalAddr(), crossing)
				_, reply := sessionUDPRead(t, peer)
				if reply.StatusCode() != 200 || sessionHeader(reply, "CSeq") != fmt.Sprintf("%d BYE", sessionRequestSequence+1) {
					t.Fatalf("crossing BYE reply = %d / %q", reply.StatusCode(), sessionHeader(reply, "CSeq"))
				}
				if info := session.Info(); info.State != invite.Confirmed || info.LocalEnd.Code != sessionLocalEnd.Code {
					t.Fatalf("crossing BYE replaced the local end: %+v", info)
				}
				sessionNoEvent(t, states)
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(bye, 200, "OK", "", "", ""))
			if acknowledged {
				sessionState(t, states, invite.Confirmed, invite.Disconnected)
				if info := session.Info(); info.LocalEnd.Code != sessionLocalEnd.Code || info.EndStatus != 200 || info.Participating {
					t.Fatalf("acknowledged callee end outcome = %+v", info)
				}
			} else if event := sessionState(t, states, invite.Connecting, invite.Disconnected); event.Cause.Code != 408 || event.Cause.Received {
				t.Fatalf("unacknowledged callee end cause = %+v, want local 408", event.Cause)
			}
		})
	}
}

func TestSessionCancelVetoDoesNotClaimRacingInviteFailure(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 110 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	veto := errors.New("test rejected the prepared CANCEL")
	entered := make(chan struct{}, 2)
	resume := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-cancel-veto-race",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if out.Message().Method().Kind() == sip.MethodCancel {
				entered <- struct{}{}
				<-resume
				return veto
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 8)
	trying := make(chan struct{}, 2)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, _ *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionReceive && event.StatusCode == 100 {
				trying <- struct{}{}
			}
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 100, "Trying", "", "", ""))
	sessionEvent(t, trying)
	end := sessionPrepareEnd(t, session, sip.MethodCancel, sessionLocalEnd)
	ctx := t.Context()
	submitted := make(chan error, 1)
	settled := make(chan struct{})
	go func() {
		defer close(settled)
		submitted <- end.Send(ctx)
	}()
	defer func() {
		unblock()
		select {
		case <-settled:
		case <-time.After(sessionTestWait):
			t.Error("vetoed CANCEL submission did not finish")
		}
	}()
	sessionEvent(t, entered)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 487, "Request Terminated", "peer", "", ""))
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, "peer")
	unblock()
	if err := sessionEvent(t, submitted); !errors.Is(err, veto) {
		t.Fatalf("CANCEL send = %v, want the transmit veto", err)
	}
	if end.Message() == nil {
		t.Fatal("vetoed CANCEL consumed the application's prepared End")
	}
	if event := sessionState(t, states, invite.Calling, invite.Disconnected); event.Cause.Code != 487 || !event.Cause.Received {
		t.Fatalf("racing INVITE result = %+v, want received 487", event.Cause)
	}
	if info := session.Info(); info.LocalEnd.Code != 0 {
		t.Fatalf("vetoed CANCEL claimed the terminal cause: %+v", info)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
}

func TestSessionServerPrepareEndRefusesPendingInvite(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	session, initial, target, _ := sessionInitialServerInvite(t, transport, peer, results)
	end, err := session.PrepareEnd(invite.Cause{Code: 486, Reason: "Unavailable by request"})
	if err != nil || end == nil {
		t.Fatalf("prepare initial refusal = %v, %v", end, err)
	}
	defer end.Release()
	if draft := end.Message(); draft == nil || draft.StatusCode() != 486 || string(draft.ReasonPhrase()) != "Unavailable by request" {
		t.Fatalf("unexpected prepared initial refusal: %v", draft)
	}
	if info := session.Info(); info.State != invite.Null || info.LocalEnd.Code != 0 {
		t.Fatalf("preparing refusal changed the server state: %+v", info)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionSendEnd(t, end)
	_, final := sessionUDPRead(t, peer)
	if final.StatusCode() != 486 || sessionCSeqMethod(t, final) != "INVITE" {
		t.Fatalf("initial refusal response = %d / %q", final.StatusCode(), sessionHeader(final, "CSeq"))
	}
	sessionState(t, states, invite.Null, invite.Disconnected)
	if info := session.Info(); info.LocalEnd.Code != 486 || info.LocalEnd.Reason != "Unavailable by request" {
		t.Fatalf("initial refusal did not retain the supplied local cause: %+v", info)
	}
	if !session.Release() {
		t.Fatal("local refusal retained the ended session after the final was submitted")
	}
	via := sessionHeader(initial, "Via")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "CANCEL", via, sessionHeader(initial, "To"), sessionRequestSequence))
	_, cancel := sessionUDPRead(t, peer)
	if cancel.StatusCode() != 200 || sessionCSeqMethod(t, cancel) != "CANCEL" {
		t.Fatalf("CANCEL after the released session's final = %d / %q", cancel.StatusCode(), sessionHeader(cancel, "CSeq"))
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "ACK", via, sessionHeader(final, "To"), sessionRequestSequence))
	sessionUDPQuiet(t, peer, 140*time.Millisecond)
	sessionNoEvent(t, states)
}

type sessionStagedSendContext struct {
	context.Context
	enter  func()
	resume <-chan struct{}
}

func (ctx sessionStagedSendContext) Deadline() (time.Time, bool) {
	ctx.enter()
	select {
	case <-ctx.resume:
	case <-ctx.Done():
	}
	return ctx.Context.Deadline()
}

func TestSessionServerCancelWinsBeforeStagedApplicationFinalAdmission(t *testing.T) {
	for _, applicationStatus := range []int{200, 487} {
		t.Run(fmt.Sprint(applicationStatus), func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
			})
			session, initial, target, _ := sessionInitialServerInvite(t, transport, peer, results)
			sessionSendResponse(t, session, invite.Null, 180, "Ringing", nil)
			_, ringing := sessionUDPRead(t, peer)
			if ringing.StatusCode() != 180 {
				t.Fatalf("ringing status = %d", ringing.StatusCode())
			}
			sessionState(t, states, invite.Null, invite.Incoming)
			sessionState(t, states, invite.Incoming, invite.Early)

			var send func(context.Context) error
			var message func() *sip.Message
			var release func()
			if applicationStatus == 200 {
				out, err := session.PrepareResponse(200, "OK", pionDescription(t, []byte(sessionAnswer)))
				if err != nil {
					t.Fatal(err)
				}
				send = func(ctx context.Context) error {
					_, _, err := session.SendResponse(ctx, out)
					return err
				}
				message, release = out.Message, out.Release
			} else {
				end, err := session.PrepareEnd(invite.Cause{Code: 487, Reason: "Application's own refusal"})
				if err != nil || end == nil {
					t.Fatalf("prepare staged server end = %v, %v", end, err)
				}
				send, message, release = end.Send, end.Message, end.Release
			}
			started := make(chan struct{})
			resume := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			bound, cancel := context.WithTimeout(t.Context(), 2*sessionTestWait)
			defer cancel()
			ctx := sessionStagedSendContext{bound, sync.OnceFunc(func() { close(started) }), resume}
			submitted := make(chan error, 1)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				submitted <- send(ctx)
			}()
			defer func() {
				unblock()
				select {
				case <-finished:
					if message() != nil {
						release()
					}
				case <-time.After(sessionTestWait):
					t.Error("staged application final did not finish")
				}
			}()
			sessionEvent(t, started)
			via := sessionHeader(initial, "Via")
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "CANCEL", via, sessionHeader(initial, "To"), sessionRequestSequence))
			statuses := make(map[string]int)
			var final *sip.Message
			for range 2 {
				_, response := sessionUDPRead(t, peer)
				method := sessionCSeqMethod(t, response)
				statuses[method] = response.StatusCode()
				if method == "INVITE" {
					final = response
				}
			}
			if statuses["CANCEL"] != 200 || statuses["INVITE"] != 487 {
				t.Fatalf("CANCEL and INVITE outcomes = %v, want CANCEL 200 and INVITE 487", statuses)
			}
			event := sessionState(t, states, invite.Early, invite.Disconnected)
			if info := session.Info(); info.LocalEnd.Code != 0 || info.EndStatus != 487 || event.Cause.Code != 487 || event.Cause.Reason == "Application's own refusal" {
				t.Fatalf("an unsent application final influenced the cancellation: %+v, cause %+v", info, event.Cause)
			}
			unblock()
			if err := sessionEvent(t, submitted); !errors.Is(err, sipforge.ErrTransactionState) || message() == nil {
				t.Fatalf("losing application final submission = %v; prepared message = %v", err, message())
			}
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireDialogRequest(initial, target, "ACK", via, sessionHeader(final, "To"), sessionRequestSequence))
			sessionUDPQuiet(t, peer, 140*time.Millisecond)
			sessionNoEvent(t, states)
		})
	}
}

func TestSessionServerPeerBYEResponseVetoRetiresTransaction(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 110 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	vetoed := make(chan struct{}, 2)
	veto := errors.New("test rejected the 200 response to peer BYE")
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-peer-bye-response-veto",
		TransmitResponse: func(out *sipforge.SendContext) error {
			message := out.Message()
			if message.StatusCode() == 200 && strings.HasSuffix(sessionHeader(message, "CSeq"), " BYE") {
				vetoed <- struct{}{}
				return veto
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
	session, initial, target, address := sessionInitialServerInvite(t, transport, peer, results)
	dialog := session.Dialog()
	if dialog == nil {
		t.Fatal("server session has no dialog")
	}
	defer dialog.Release()
	retired := make(chan sipforge.TransactionKey, 2)
	observer, err := dialog.AddUsage(sipforge.DialogUsageOptions{
		Method: sip.MethodBye,
		OnTransaction: func(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.State == sipforge.TransactionDestroyed {
				retired <- tx.Info().Key
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Release()
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	_, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("first response = %d, want 200", success.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	to := sessionHeader(success, "To")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", to, sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	via := "SIP/2.0/UDP " + address + ";branch=z9hG4bK-session-vetoed-bye;rport"
	bye := sessionWireDialogRequest(initial, target, "BYE", via, to, sessionRequestSequence+1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
	sessionEvent(t, vetoed)
	sessionState(t, states, invite.Confirmed, invite.Disconnected)
	key := sessionEvent(t, retired)
	if tx := endpoint.FindTransaction(key); tx != nil {
		info := tx.Info()
		tx.Release()
		t.Fatalf("vetoed BYE transaction remained registered: %+v", info)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionNoEvent(t, states)
}

func sessionEndpointWithUsageLimit(t *testing.T, modules int) (*sipforge.Endpoint, *invite.Service) {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		Limits:             sipforge.EndpointLimits{Modules: modules},
		TransactionTimers:  sipforge.TransactionTimers{T1: 110 * time.Millisecond},
	})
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

func TestSessionServerReservesBYEHandlerBeforeSuccessUnderUsageLimit(t *testing.T) {
	endpoint, service := sessionEndpointWithUsageLimit(t, 3)
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	session, initial, target, address := sessionInitialServerInvite(t, transport, peer, results)
	dialog := session.Dialog()
	if dialog == nil {
		t.Fatal("server session has no dialog")
	}
	defer dialog.Release()
	options := sipforge.DialogUsageOptions{
		Method:  sip.MethodOptions,
		Receive: func(*sipforge.Dialog, *sipforge.ReceiveContext) bool { return false },
	}
	remaining, err := dialog.AddUsage(options)
	if err != nil {
		t.Fatalf("could not occupy remaining application usage slot: %v", err)
	}
	defer remaining.Release()
	if extra, err := dialog.AddUsage(options); !errors.Is(err, sipforge.ErrEndpointCapacity) {
		extra.Release()
		t.Fatalf("usage capacity was not reserved before the success: %v", err)
	}
	if state := session.Info().State; state != invite.Null {
		t.Fatalf("usage registration changed the session state: %v", state)
	}

	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	wire, success := sessionUDPRead(t, peer)
	if success.StatusCode() != 200 {
		t.Fatalf("first response under usage limit = %d, want 200", success.StatusCode())
	}
	sessionState(t, states, invite.Null, invite.Connecting)
	to := sessionHeader(success, "To")
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", to, sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	// Use the last slot liberated by the ACK observer if the implementation
	// releases that observer at confirmation. Keep it occupied during BYE.
	afterACK, err := dialog.AddUsage(options)
	if err != nil && !errors.Is(err, sipforge.ErrEndpointCapacity) {
		t.Fatal(err)
	}
	defer afterACK.Release()
	via := "SIP/2.0/UDP " + address + ";branch=z9hG4bK-session-capacity-bye;rport"
	bye := sessionWireDialogRequest(initial, target, "BYE", via, to, sessionRequestSequence+1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
	sessionReadPeerBYEResponse(t, peer, wire)
	if event := sessionState(t, states, invite.Confirmed, invite.Disconnected); event.Cause.Code != 200 {
		t.Fatalf("reserved BYE handler reported terminal cause %+v, want 200", event.Cause)
	}
}

func TestSessionDeferredCancelVetoReportsFailureAndAllowsExplicitRetry(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	veto := errors.New("test rejected deferred CANCEL on first provisional response")
	var rejectOnce atomic.Bool
	rejectOnce.Store(true)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-deferred-cancel-veto",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if out.Message().Method().Kind() == sip.MethodCancel && rejectOnce.Swap(false) {
				return veto
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 8)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	end, err := session.PrepareEnd(sessionLocalEnd)
	if err != nil || end != nil {
		end.Release()
		t.Fatalf("end before provisional returned %v, %v", end, err)
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 180, "Ringing", "peer", contact, ""))
	sessionState(t, states, invite.Calling, invite.Early)
	if info := session.Info(); info.State != invite.Early || info.LocalEnd.Code != sessionLocalEnd.Code || !errors.Is(info.LocalEnd.Err, veto) {
		t.Fatalf("deferred CANCEL veto was not exposed while ringing: %+v", info)
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)

	retryCause := invite.Cause{Code: 480, Reason: "Application retry"}
	retry := sessionPrepareEnd(t, session, sip.MethodCancel, retryCause)
	sessionSendEnd(t, retry)
	_, cancel := sessionUDPRequest(t, peer, sip.MethodCancel)
	if sessionHeader(cancel, "Via") != sessionHeader(initial, "Via") || sessionHeader(cancel, "Call-ID") != sessionHeader(initial, "Call-ID") {
		t.Fatalf("retried CANCEL no longer matches the original INVITE: Via %q / Call-ID %q", sessionHeader(cancel, "Via"), sessionHeader(cancel, "Call-ID"))
	}
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(cancel, 200, "OK", "peer", "", ""))
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 487, "Request Terminated", "peer", "", ""))
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionACKIdentity(t, ack, initial, "peer")
	sessionState(t, states, invite.Early, invite.Disconnected)
	if info := session.Info(); info.EndStatus != 487 || info.LocalEnd.Code != retryCause.Code || info.LocalEnd.Reason != retryCause.Reason || info.LocalEnd.Err != nil {
		t.Fatalf("retry outcome = %+v, want explicit cause %+v and INVITE status 487", info, retryCause)
	}
}

func TestSessionCancelRetransmissionFailurePreservesAdmittedCause(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 20 * time.Millisecond, T2: 90 * time.Millisecond, TD: 2 * time.Second})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	trying := make(chan struct{}, 2)
	replayFailures := make(chan error, 2)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if tx.Info().Method.Kind() == sip.MethodInvite && event.Kind == sipforge.TransactionReceive && event.StatusCode == 100 {
				trying <- struct{}{}
			}
			if tx.Info().Method.Kind() == sip.MethodCancel && event.Kind == sipforge.TransactionTransportFailure {
				replayFailures <- event.Err
			}
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(initial, 100, "Trying", "", "", ""))
	sessionEvent(t, trying)
	end := sessionPrepareEnd(t, session, sip.MethodCancel, sessionLocalEnd)
	sessionSendEnd(t, end)
	sessionUDPRequest(t, peer, sip.MethodCancel)
	if err := transport.PauseUDP(sipforge.UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	if err := sessionEvent(t, replayFailures); err == nil {
		t.Fatal("CANCEL retransmission through the closed socket did not report failure")
	}
	if info := session.Info(); info.State != invite.Calling {
		t.Fatalf("CANCEL retransmission failure ended the INVITE before its deadline: %+v", info)
	}
	event := sessionState(t, states, invite.Calling, invite.Disconnected)
	if event.Response != nil || !errors.Is(event.Cause.Err, sipforge.ErrInviteCancelled) {
		t.Fatalf("INVITE terminal result after delivered CANCEL = %+v, want local cancellation deadline", event)
	}
	if info := session.Info(); info.LocalEnd.Code != sessionLocalEnd.Code || info.LocalEnd.Reason != sessionLocalEnd.Reason || info.EndStatus != 0 {
		t.Fatalf("CANCEL retransmission failure lost the admitted cause: %+v", info)
	}
}

type observedSessionBYE struct {
	transaction sipforge.TransactionKey
	dialog      sipforge.DialogKey
	associated  bool
	err         error
}

func sessionObserveUnhandledBYE(t *testing.T, endpoint *sipforge.Endpoint) <-chan observedSessionBYE {
	t.Helper()
	observations := make(chan observedSessionBYE, 2)
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-observe-unhandled-bye",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			method := in.Message().Method()
			if method.Kind() != sip.MethodBye {
				return false
			}
			txKey, txErr := in.TransactionKey(sipforge.TransactionServer, method)
			dialog := in.Dialog()
			var dialogKey sipforge.DialogKey
			if dialog != nil {
				dialogKey = dialog.Info().Key
				dialog.Release()
			}
			observations <- observedSessionBYE{txKey, dialogKey, in.Transaction() != nil, txErr}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return observations
}

func sessionAssertUnhandledBYE(t *testing.T, endpoint *sipforge.Endpoint, observations <-chan observedSessionBYE, dialog sipforge.DialogKey) {
	t.Helper()
	observed := sessionEvent(t, observations)
	if observed.err != nil || observed.dialog != dialog || observed.associated {
		t.Fatalf("ordinary module observed BYE on %+v, transaction associated %v, key error %v; want dialog %+v without an associated transaction", observed.dialog, observed.associated, observed.err, dialog)
	}
	if tx := endpoint.FindTransaction(observed.transaction); tx != nil {
		info := tx.Info()
		tx.Release()
		t.Fatalf("unhandled BYE allocated a server transaction: %+v", info)
	}
}

func TestSessionBYEUsageDoesNotAllocateOutsideActiveDialog(t *testing.T) {
	t.Run("reserved server usage on an early dialog", func(t *testing.T) {
		endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 110 * time.Millisecond})
		transport, peer := sessionUDP(t, endpoint)
		states := make(chan invite.StateEvent, 8)
		results := sessionServerReceiver(t, endpoint, service, transport.LocalAddr(), "", invite.SessionOptions{
			OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		})
		observations := sessionObserveUnhandledBYE(t, endpoint)
		session, initial, target, address := sessionInitialServerInvite(t, transport, peer, results)
		sessionSendResponse(t, session, invite.Null, 180, "Ringing", nil)
		_, progress := sessionUDPRead(t, peer)
		if progress.StatusCode() != 180 {
			t.Fatalf("first response = %d, want 180", progress.StatusCode())
		}
		sessionState(t, states, invite.Null, invite.Incoming)
		sessionState(t, states, invite.Incoming, invite.Early)
		via := "SIP/2.0/UDP " + address + ";branch=z9hG4bK-session-early-bye;rport"
		bye := sessionWireDialogRequest(initial, target, "BYE", via, sessionHeader(progress, "To"), sessionRequestSequence+1)
		sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
		sessionAssertUnhandledBYE(t, endpoint, observations, session.Info().Dialog)
		if state := session.Info().State; state != invite.Early {
			t.Fatalf("unhandled early BYE changed the session state: %v", state)
		}
		sessionUDPQuiet(t, peer, 25*time.Millisecond)
		sessionNoEvent(t, states)
	})

	t.Run("released client usage on a retained confirmed dialog", func(t *testing.T) {
		endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 110 * time.Millisecond})
		transport, peer := sessionUDP(t, endpoint)
		observations := sessionObserveUnhandledBYE(t, endpoint)
		states := make(chan invite.StateEvent, 8)
		session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
			OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		})
		initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
		sessionState(t, states, invite.Null, invite.Calling)
		success := sessionResponse(initial, 200, "OK", "peer", contact, sessionAnswer)
		sessionUDPWrite(t, peer, transport.LocalAddr(), success)
		sessionState(t, states, invite.Calling, invite.Connecting)
		sessionUDPRequest(t, peer, sip.MethodAck)
		sessionState(t, states, invite.Connecting, invite.Confirmed)
		dialog := session.Dialog()
		if dialog == nil {
			t.Fatal("confirmed session has no dialog")
		}
		defer dialog.Release()
		end := sessionPrepareEnd(t, session, sip.MethodBye, sessionLocalEnd)
		sessionSendEnd(t, end)
		_, local := sessionUDPRequest(t, peer, sip.MethodBye)
		sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(local, 200, "OK", "", "", ""))
		sessionState(t, states, invite.Confirmed, invite.Disconnected)
		info := dialog.Info()
		if info.State != sipforge.DialogConfirmed {
			t.Fatalf("expected a retained confirmed dialog after the session ended, got %+v", info)
		}
		response := parseDescriptionMessage(t, success)
		bye := fmt.Appendf(nil, "BYE sip:caller@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-session-bye-after-end;rport\r\n"+
			"Max-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 91 BYE\r\nContent-Length: 0\r\n\r\n",
			transport.LocalAddr(), sessionPeerAddress(peer), sessionHeader(response, "To"), sessionHeader(response, "From"), info.Key.CallID)
		sessionUDPWrite(t, peer, transport.LocalAddr(), bye)
		sessionAssertUnhandledBYE(t, endpoint, observations, info.Key)
		sessionUDPQuiet(t, peer, 25*time.Millisecond)
		sessionNoEvent(t, states)
	})
}
