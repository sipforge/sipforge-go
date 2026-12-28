package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

type inviteServerTestPeer struct {
	protocol string
	sentBy   string
	read     func() []byte
	write    func([]byte)
	quiet    func()
}

func newInviteServerTestPeer(t *testing.T, e *Endpoint, reliable bool) inviteServerTestPeer {
	t.Helper()
	if reliable {
		listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
		conn := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
		return inviteServerTestPeer{
			protocol: "TCP", sentBy: conn.LocalAddr().String(),
			read:  func() []byte { return readNonInviteClientStreamMessage(t, conn) },
			write: func(wire []byte) { tcpEndpointRawWrite(t, conn, wire) },
			quiet: func() { requireNonInviteClientTCPQuiet(t, conn, 25*time.Millisecond) },
		}
	}
	conn := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	return inviteServerTestPeer{
		protocol: "UDP", sentBy: udpEndpointTestAddr(conn).String(),
		read: func() []byte {
			wire, from := readEndpointUDPTest(t, conn)
			if from != transport.LocalAddr() {
				t.Fatalf("INVITE response from %v; want original UDP flow %v", from, transport.LocalAddr())
			}
			return wire
		},
		write: func(wire []byte) { writeEndpointUDPTest(t, conn, transport.LocalAddr(), wire) },
		quiet: func() { requireEndpointUDPQuiet(t, conn) },
	}
}

func (p inviteServerTestPeer) request(method, branch, sentBy, callID, toTag string, seq int) []byte {
	if sentBy == "" {
		sentBy = p.sentBy
	}
	to := "<sip:server@example.test>"
	if toTag != "" {
		to += ";tag=" + toTag
	}
	param := ""
	if p.protocol == "UDP" {
		param = ";rport"
	}
	return fmt.Appendf(nil,
		"%s sip:server@example.test SIP/2.0\r\nVia: SIP/2.0/%s %s;branch=%s%s\r\n"+
			"From: <sip:caller@example.test>;tag=invite-server-fixture\r\nTo: %s\r\n"+
			"Call-ID: %s\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n",
		method, p.protocol, sentBy, branch, param, to, callID, seq, method)
}

func (p inviteServerTestPeer) barrier(t *testing.T, requests <-chan *ReceiveContext) {
	t.Helper()
	const id = "barrier-for-invite-server"
	p.write(p.request("OPTIONS", "z9hG4bK-server-barrier", p.sentBy, id, "", 27))
	in := requireInviteServerCoreRequest(t, requests, "OPTIONS", id)
	in.Release()
}

func requireInviteServerCoreRequest(t *testing.T, requests <-chan *ReceiveContext, method, callID string) *ReceiveContext {
	t.Helper()
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone network request")
	}
	if gotID, gotMethod := transactionIndexCallID(in), string(in.Message().Method().Token()); gotID != callID || gotMethod != method {
		in.Release()
		t.Fatalf("ordinary request dispatch saw %s for %q; want %s for %q", gotMethod, gotID, method, callID)
	}
	return in
}

type inviteServerTestEvent struct {
	inviteClientTestEvent
	method string
	timers inviteServerTestTimers
}

type inviteServerTestTransaction struct {
	tx      *Transaction
	in      *ReceiveContext
	events  chan inviteServerTestEvent
	initial TransactionInfo
	callID  string
}

func registerInviteServerTestTransaction(t *testing.T, e *Endpoint, in *ReceiveContext, options InviteServerOptions) inviteServerTestTransaction {
	t.Helper()
	t.Cleanup(in.Release)
	events := make(chan inviteServerTestEvent, 16)
	tx, err := e.NewInviteServerTransaction(in, options, func(tx *Transaction, event TransactionEvent) {
		got := inviteServerTestEvent{inviteClientTestEvent: captureInviteClientTestEvent(tx, event.Receive)}
		got.kind, got.previous, got.status, got.err = event.Kind, event.Previous, event.StatusCode, event.Err
		got.timers = inviteServerTestTimerSnapshot(tx)
		if event.Receive != nil {
			got.method = string(event.Receive.Message().Method().Token())
		}
		events <- got
	})
	if err != nil || tx == nil {
		t.Fatalf("register INVITE server = %v, %v", tx, err)
	}
	t.Cleanup(tx.Release)
	initial := tx.Info()
	if initial.State != TransactionNull || initial.Role != TransactionServer || initial.CSeq != 27 ||
		initial.Branch == "" || string(initial.Method.Token()) != "INVITE" {
		t.Fatalf("new INVITE server = %+v; want Null with original identity", initial)
	}
	x := inviteServerTestTransaction{tx: tx, in: in, events: events, initial: initial, callID: transactionIndexCallID(in)}
	x.requireNoEvent(t)
	if err := tx.FeedRequest(in); err != nil {
		t.Fatalf("feed initial INVITE = %v", err)
	}
	event := statelessInlineValue(t, events)
	x.requireState(t, event, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if !event.matched || event.method != "INVITE" || event.callID != x.callID || event.err != nil || in.Transaction() != nil {
		t.Fatalf("Trying event = %+v; want one scoped initial INVITE", event)
	}
	return x
}

func (x inviteServerTestTransaction) requireState(t *testing.T, got inviteServerTestEvent, kind TransactionEventKind, before, state TransactionState, status int) {
	t.Helper()
	if got.kind != kind || got.previous != before || got.info.Key != x.initial.Key ||
		got.info.State != state || got.info.StatusCode != status || got.status != status {
		t.Fatalf("INVITE server event = %+v; want %v %v → %v, status %d and original key",
			got, kind, before, state, status)
	}
}

func (x inviteServerTestTransaction) requireNoEvent(t *testing.T) {
	t.Helper()
	select {
	case event := <-x.events:
		t.Fatalf("unexpected INVITE server event %+v", event)
	default:
	}
}

func (x inviteServerTestTransaction) requireRetired(t *testing.T, state TransactionState, status int, wantErr error) {
	t.Helper()
	for _, next := range []TransactionState{TransactionTerminated, TransactionDestroyed} {
		got := endpointAwait(t, x.events)
		x.requireState(t, got, TransactionProtocolTimer, state, next, status)
		if !errors.Is(got.err, wantErr) || got.matched {
			t.Fatalf("retirement event = %+v; want error %v and no received message", got, wantErr)
		}
		state = next
	}
	requireTransactionIndexMiss(t, x.tx.record.endpoint, x.initial.Key)
	x.requireNoEvent(t)
}

func (x inviteServerTestTransaction) send(t *testing.T, peer inviteServerTestPeer, before, state TransactionState, code int, reason string) (*sip.Message, []byte, inviteServerTestEvent) {
	t.Helper()
	out := nonInviteServerTestResponse(t, x.tx.record.endpoint, x.in, code, reason)
	result, pending, err := x.tx.SendInviteResponse(t.Context(), out)
	if err != nil || (pending && result != (TransportSendResult{})) || out.Message() != nil {
		t.Fatalf("send INVITE response = %+v, pending %t, %v, caller live %t", result, pending, err, out.Message() != nil)
	}
	wire := peer.read()
	if !pending {
		requireStatelessPositiveCount(t, result, wire)
	}
	event := endpointAwait(t, x.events)
	x.requireState(t, event, TransactionTransmit, before, state, code)
	if event.err != nil || event.matched {
		t.Fatalf("response submission event = %+v; want local successful transmit", event)
	}
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := preparedHeader(t, message, sip.HeaderCallID).CallID()
	cseq, method, _ := preparedHeader(t, message, sip.HeaderCSeq).CSeq()
	if message.StatusCode() != code || string(id) != x.callID || cseq != 27 || string(method.Token()) != "INVITE" {
		t.Fatalf("sent response differs from the intended status/identity: %q", wire)
	}
	return message, wire, event
}

type inviteServerTestTimers struct {
	g, h, i, l time.Time
	interval   time.Duration
}

func (x inviteServerTestTransaction) timers() inviteServerTestTimers {
	return inviteServerTestTimerSnapshot(x.tx)
}

func inviteServerTestTimerSnapshot(tx *Transaction) inviteServerTestTimers {
	r := tx.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	s := &r.inviteServer
	return inviteServerTestTimers{s.GDeadline, s.HDeadline, s.IDeadline, s.LDeadline, s.GInterval}
}

func (x inviteServerTestTransaction) expireAt(t *testing.T, now time.Time) {
	t.Helper()
	r := x.tx.record
	e := r.endpoint
	e.mu.Lock()
	if err := r.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		t.Fatalf("claim server timer test lane = %v", err)
	}
	held := r.claimEventLaneLocked()
	e.mu.Unlock()
	defer r.releaseEventLane(held)
	r.expireInviteServer(now)
}

func TestInviteServerDirectTryingAndLatestUDPReplay(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	peer := newInviteServerTestPeer(t, e, false)
	const callID = "direct-invite-server"
	wire := peer.request("INVITE", "z9hG4bK-invite-direct", "", callID, "", 27)
	peer.write(wire)
	x := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
		InviteServerOptions{EarlyResponseGuaranteed: true})

	peer.write(wire)
	peer.barrier(t, requests)
	requireTransactionIndexHit(t, e, x.initial.Key, TransactionTrying)
	x.requireNoEvent(t)
	peer.quiet()

	x.send(t, peer, TransactionTrying, TransactionProceeding, 183, "Early media")
	_, provisional, _ := x.send(t, peer, TransactionProceeding, TransactionProceeding, 180, "Latest ringing")
	peer.write(wire)
	if replay := peer.read(); !bytes.Equal(replay, provisional) {
		t.Fatal("duplicate INVITE did not replay the latest provisional bytes")
	}
	peer.barrier(t, requests)
	x.requireNoEvent(t)

	_, final, _ := x.send(t, peer, TransactionProceeding, TransactionCompleted, 486, "")
	boundaries := x.timers()
	peer.write(wire)
	if replay := peer.read(); !bytes.Equal(replay, final) {
		t.Fatal("duplicate INVITE did not replay the last failure bytes")
	}
	peer.barrier(t, requests)
	if after := x.timers(); after != boundaries {
		t.Fatalf("duplicate INVITE changed G/H: before %+v, after %+v", boundaries, after)
	}
	x.requireNoEvent(t)
}

func TestInviteServerFailureTimersGAndHForUnansweredUDPAndTCP(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reliable bool
	}{
		{name: "udp"},
		{name: "tcp", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			profile.T2 = 9 * time.Second
			e, requests := nonInviteServerTestEndpoint(t, profile)
			peer := newInviteServerTestPeer(t, e, tc.reliable)
			const callID = "unanswered-invite-server"
			peer.write(peer.request("INVITE", "z9hG4bK-invite-unanswered", "", callID, "", 27))
			x := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
				InviteServerOptions{EarlyResponseGuaranteed: true})
			start := time.Now()
			_, original, completed := x.send(t, peer, TransactionTrying, TransactionCompleted, 486, "")
			initial := x.timers()
			requireInviteClientDeadline(t, initial.h, start, completed.at, 64*profile.T1)

			if tc.reliable {
				if !initial.g.IsZero() {
					t.Fatalf("reliable Completed armed G: %+v", initial)
				}
				started := initial.h.Add(-64 * profile.T1)
				for _, step := range []time.Duration{1, 3, 5} {
					x.expireAt(t, started.Add(step*profile.T1))
				}
			} else {
				if initial.interval != profile.T1 || initial.h.Sub(initial.g) != 63*profile.T1 {
					t.Fatalf("UDP initial G/H timers = %+v; want T1 and 64 T1 from one start", initial)
				}
				x.expireAt(t, initial.g.Add(-time.Nanosecond))
				peer.quiet()
				current := initial
				for repeat := range 3 {
					x.expireAt(t, current.g)
					if replay := peer.read(); !bytes.Equal(replay, original) {
						t.Fatalf("failure playback %d did not preserve the original bytes", repeat+1)
					}
					next := x.timers()
					interval := min(profile.T2, 2*current.interval)
					if next.interval != interval || next.g.Sub(current.g) != interval || !next.h.Equal(initial.h) {
						t.Fatalf("G #%d timers = %+v; want interval %s and original H", repeat+1, next, interval)
					}
					current = next
				}
			}
			x.requireNoEvent(t)
			x.expireAt(t, initial.h)
			x.requireRetired(t, TransactionCompleted, 486, ErrTransactionTimeout)
			peer.quiet()
		})
	}
}

func TestInviteServerConfiguredProfileMeasuresBDHIndependently(t *testing.T) {
	profile := inviteClientTestProfile()
	e, requests := nonInviteServerTestEndpoint(t, profile)
	serverPeer := newInviteServerTestPeer(t, e, false)
	clientPeer := newInviteClientTestPeer(t, e, false)
	const callID = "configured-h"
	serverPeer.write(serverPeer.request("INVITE", "z9hG4bK-configured-h", "", callID, "", 27))
	server := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
		InviteServerOptions{EarlyResponseGuaranteed: true, UseConfiguredTimeouts: true})

	clientB := newInviteClientTestTransaction(t, e, "configured-b")
	clientB.options.UseConfiguredTimeouts = true
	startB := time.Now()
	_, _, sentB := clientB.submit(t, clientPeer)
	deadlineB := clientB.timers().timeout
	requireInviteClientDeadline(t, deadlineB, startB, sentB.at, profile.TD)

	clientD := newInviteClientTestTransaction(t, e, "configured-d")
	clientD.options.UseConfiguredTimeouts = true
	requestD, _, _ := clientD.submit(t, clientPeer)
	startD := time.Now()
	inviteClientTestReply(t, clientPeer, requestD, 486, "configured-d-peer")
	finalD := clientD.requireReceived(t, TransactionCalling, TransactionCompleted, 486, "configured-d-peer")
	requireInviteClientACK(t, clientPeer, "configured-d-peer")
	deadlineD := clientD.timers().retain
	requireInviteClientDeadline(t, deadlineD, startD, finalD.at, profile.TD)

	startH := time.Now()
	_, _, finalH := server.send(t, serverPeer, TransactionTrying, TransactionCompleted, 486, "")
	deadlineH := server.timers().h
	requireInviteClientDeadline(t, deadlineH, startH, finalH.at, profile.TD)
	if !deadlineB.Before(deadlineD) || !deadlineD.Before(deadlineH) {
		t.Fatalf("B, D and H should have distinct starting events: %s %s %s", deadlineB, deadlineD, deadlineH)
	}

	clientB.expireAt(t, deadlineB)
	clientB.requireRetired(t, TransactionCalling, 408, ErrTransactionTimeout)
	clientD.expireAt(t, deadlineD)
	clientD.requireRetired(t, TransactionCompleted, 486, nil)
	server.expireAt(t, deadlineH)
	server.requireRetired(t, TransactionCompleted, 408, ErrTransactionTimeout)
	clientPeer.requireQuiet()
	serverPeer.quiet()
}

func TestInviteServerACKKeyConfirmationAndTimerI(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reliable bool
	}{
		{name: "udp"},
		{name: "tcp", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e, requests := nonInviteServerTestEndpoint(t, profile)
			peer := newInviteServerTestPeer(t, e, tc.reliable)
			const (
				callID = "invite-to-confirm"
				branch = "z9hG4bK-invite-to-confirm"
			)
			request := peer.request("INVITE", branch, "", callID, "", 27)
			peer.write(request)
			x := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
				InviteServerOptions{EarlyResponseGuaranteed: true})
			failure, _, _ := x.send(t, peer, TransactionTrying, TransactionCompleted, 486, "")
			tag := preparedTag(t, failure, sip.HeaderTo)
			var other *inviteServerTestTransaction
			if !tc.reliable {
				const otherID = "other-active-invite"
				peer.write(peer.request("INVITE", "z9hG4bK-other-active-invite", "", otherID, "", 27))
				y := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", otherID),
					InviteServerOptions{EarlyResponseGuaranteed: true})
				y.send(t, peer, TransactionTrying, TransactionCompleted, 486, "")
				other = &y
			}
			for _, wrong := range []struct{ branch, sentBy string }{
				{branch: "z9hG4bK-unmatched"},
				{branch: branch, sentBy: "different.example.test:5060"},
			} {
				peer.write(peer.request("ACK", wrong.branch, wrong.sentBy, callID, tag, 27))
				unmatched := requireInviteServerCoreRequest(t, requests, "ACK", callID)
				unmatched.Release()
				requireTransactionIndexHit(t, e, x.initial.Key, TransactionCompleted)
				x.requireNoEvent(t)
			}

			start := time.Now()
			ack := peer.request("ACK", branch, "", callID, tag, 27)
			peer.write(ack)
			confirmed := endpointAwait(t, x.events)
			x.requireState(t, confirmed, TransactionReceive, TransactionCompleted, TransactionConfirmed, 486)
			if !confirmed.matched || confirmed.method != "ACK" || confirmed.callID != callID || confirmed.err != nil ||
				!confirmed.timers.g.IsZero() || !confirmed.timers.h.IsZero() {
				t.Fatalf("confirmation = %+v; want one matched ACK with G and H stopped", confirmed)
			}
			if tc.reliable {
				if !confirmed.timers.i.IsZero() {
					t.Fatalf("TCP confirmation armed I at %s", confirmed.timers.i)
				}
			} else {
				requireInviteClientDeadline(t, confirmed.timers.i, start, confirmed.at, profile.T4)
				requireTransactionIndexHit(t, e, other.initial.Key, TransactionCompleted)
				other.requireNoEvent(t)
				peer.write(ack)
				peer.write(request)
				peer.barrier(t, requests)
				x.requireNoEvent(t)
				if got := x.timers(); !got.i.Equal(confirmed.timers.i) {
					t.Fatalf("duplicate ACK or INVITE moved I from %s to %s", confirmed.timers.i, got.i)
				}
				x.expireAt(t, confirmed.timers.i.Add(-time.Nanosecond))
				requireTransactionIndexHit(t, e, x.initial.Key, TransactionConfirmed)
				x.expireAt(t, confirmed.timers.i)
			}
			x.requireRetired(t, TransactionConfirmed, 486, nil)
			peer.quiet()
		})
	}
}

func TestInviteServerConfiguredTimerHThroughEndpointScheduler(t *testing.T) {
	profile := inviteClientTestProfile()
	profile.TD = 150 * time.Millisecond
	e, requests := nonInviteServerTestEndpoint(t, profile)
	peer := newInviteServerTestPeer(t, e, true)
	const callID = "scheduled-invite-h"
	peer.write(peer.request("INVITE", "z9hG4bK-scheduled-h", "", callID, "", 27))
	server := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
		InviteServerOptions{EarlyResponseGuaranteed: true, UseConfiguredTimeouts: true})
	server.send(t, peer, TransactionTrying, TransactionCompleted, 486, "")
	server.requireRetired(t, TransactionCompleted, 408, ErrTransactionTimeout)
	peer.quiet()
}

func TestInviteServerAcceptedAbsorbsRepeatsAndKeepsOriginalL(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reliable bool
	}{
		{name: "udp"},
		{name: "tcp", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e, requests := nonInviteServerTestEndpoint(t, profile)
			peer := newInviteServerTestPeer(t, e, tc.reliable)
			const (
				callID = "invite-server-accepted"
				branch = "z9hG4bK-invite-server-accepted"
			)
			request := peer.request("INVITE", branch, "", callID, "", 27)
			peer.write(request)
			x := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", callID),
				InviteServerOptions{EarlyResponseGuaranteed: true, UseConfiguredTimeouts: true})

			start := time.Now()
			success, first, event := x.send(t, peer, TransactionTrying, TransactionAccepted, 200, "")
			initial := x.timers()
			requireInviteClientDeadline(t, initial.l, start, event.at, 64*profile.T1)
			if !initial.g.IsZero() || !initial.h.IsZero() || !initial.i.IsZero() {
				t.Fatalf("Accepted armed an additional timer: %+v", initial)
			}
			tag := preparedTag(t, success, sip.HeaderTo)
			peer.write(request)
			peer.barrier(t, requests)
			x.expireAt(t, initial.l.Add(-time.Nanosecond))
			x.requireNoEvent(t)
			peer.quiet()
			requireTransactionIndexHit(t, e, x.initial.Key, TransactionAccepted)

			const reason = "Owner supplied success"
			repeated, replay, _ := x.send(t, peer, TransactionAccepted, TransactionAccepted, 200, reason)
			if string(repeated.ReasonPhrase()) != reason || bytes.Equal(first, replay) {
				t.Fatal("wire success did not carry the new owner-supplied response")
			}
			checkACK := func() {
				t.Helper()
				ack := endpointAwait(t, x.events)
				if ack.kind != TransactionReceive || ack.previous != TransactionAccepted || ack.info.State != TransactionAccepted ||
					ack.info.Key != x.initial.Key || ack.info.StatusCode != 200 || !ack.matched ||
					ack.method != "ACK" || ack.callID != callID || ack.toTag != tag || ack.err != nil {
					t.Fatalf("accepted ACK = %+v; want one ACK for the original transaction and state", ack)
				}
			}
			peer.write(peer.request("ACK", branch, "", callID, tag, 27))
			checkACK()
			const dialogBranch = "z9hG4bK-success-new-branch"
			peer.write(peer.request("ACK", dialogBranch, "", callID, tag, 28))
			wrong := requireInviteServerCoreRequest(t, requests, "ACK", callID)
			if err := x.tx.FeedRequest(wrong); !errors.Is(err, ErrInvalidTransaction) {
				wrong.Release()
				t.Fatalf("feed ACK for the wrong CSeq = %v", err)
			}
			wrong.Release()
			x.requireNoEvent(t)
			peer.write(peer.request("ACK", dialogBranch, "", callID, tag, 27))
			matched := requireInviteServerCoreRequest(t, requests, "ACK", callID)
			err := x.tx.FeedRequest(matched)
			matched.Release()
			if err != nil {
				t.Fatalf("feed core-associated success ACK = %v", err)
			}
			checkACK()

			if timers := x.timers(); timers != initial {
				t.Fatalf("Accepted inputs moved timers from %+v to %+v", initial, timers)
			}
			x.expireAt(t, initial.l)
			x.requireRetired(t, TransactionAccepted, 200, nil)
			peer.quiet()
		})
	}
}
