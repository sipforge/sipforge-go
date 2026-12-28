package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func newInviteServerTransportFixture(t *testing.T) (*Endpoint, <-chan *ReceiveContext) {
	t.Helper()
	e := newEndpointTest(t, Config{
		EnableTransactions: true,
		TransactionTimers:  TransactionTimers{T1: 5 * time.Second, T2: 5 * time.Second},
	})
	requests := make(chan *ReceiveContext, 16)
	registerEndpointDispatchTest(t, e, Module{
		Name: "invite-server-transport-fixture", Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			owned, _ := in.Clone()
			requests <- owned
			return true
		},
	})
	t.Cleanup(func() {
		_ = e.Close()
		close(requests)
		for in := range requests {
			if in != nil {
				in.Release()
			}
		}
	})
	return e, requests
}

func inviteServerTransportReceive(t *testing.T, requests <-chan *ReceiveContext) *ReceiveContext {
	t.Helper()
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone received request")
	}
	t.Cleanup(in.Release)
	return in
}

func inviteServerTransportRequest(network, method, branch, sentBy, callID, toTag string) []byte {
	wire := transactionIndexRequest(method, branch, sentBy, "invite-transport-tag", toTag, callID, 27)
	if network == "TCP" {
		wire = bytes.Replace(wire, []byte("SIP/2.0/UDP"), []byte("SIP/2.0/TCP"), 1)
	}
	return wire
}

func inviteServerTransportRegister(t *testing.T, e *Endpoint, in *ReceiveContext, opts InviteServerOptions, owner TransactionHandler) *Transaction {
	t.Helper()
	tx, err := e.NewInviteServerTransaction(in, opts, owner)
	if err != nil || tx == nil {
		t.Fatalf("register INVITE server = %v, %v", tx, err)
	}
	t.Cleanup(tx.Release)
	if info := tx.Info(); info.State != TransactionNull || info.Role != TransactionServer || info.Method.Kind() != sip.MethodInvite {
		t.Fatalf("registered INVITE server = %+v; want a Null server", info)
	}
	return tx
}

func inviteServerTransportEvent(t *testing.T, tx *Transaction, events <-chan transactionIndexEvent, kind TransactionEventKind, before, state TransactionState, status int) transactionIndexEvent {
	t.Helper()
	got := endpointAwait(t, events)
	requireTransactionIndexEvent(t, got, tx.Info().Key, kind, before, state, status)
	if kind != TransactionTransportFailure && got.event.Err != nil {
		t.Fatalf("unexpected transaction event error %v", got.event.Err)
	}
	return got
}

func inviteServerTransportWire(t *testing.T, wire []byte, code int, reason, callID string, body []byte) *sip.Message {
	t.Helper()
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse INVITE response: %v", err)
	}
	if message.StatusCode() != code || string(message.ReasonPhrase()) != reason {
		t.Fatalf("response status = %d %q; want %d %q", message.StatusCode(), message.ReasonPhrase(), code, reason)
	}
	gotID, _ := preparedHeader(t, message, sip.HeaderCallID).CallID()
	number, method, ok := preparedHeader(t, message, sip.HeaderCSeq).CSeq()
	if string(gotID) != callID || !ok || method.Kind() != sip.MethodInvite || number != 27 {
		t.Fatalf("response identity = %q, %d %s; want %q and 27 INVITE", gotID, number, method.Token(), callID)
	}
	_, gotBody, delimited := bytes.Cut(wire, []byte("\r\n\r\n"))
	if !delimited || !bytes.Equal(gotBody, body) {
		t.Fatalf("response body = %q; want %q", gotBody, body)
	}
	return message
}

func readInviteServerTransportUDP(t *testing.T, peer *net.UDPConn, tr *Transport) []byte {
	t.Helper()
	wire, source := readEndpointUDPTest(t, peer)
	if source != tr.LocalAddr() {
		t.Fatalf("response source = %v; want %v", source, tr.LocalAddr())
	}
	return wire
}

func inviteServerTransportUDPBarrier(t *testing.T, peer *net.UDPConn, tr *Transport, requests <-chan *ReceiveContext) {
	t.Helper()
	const callID = "invite-server-udp-barrier"
	wire := inviteServerTransportRequest("UDP", "OPTIONS", "z9hG4bK-server-barrier", udpEndpointTestAddr(peer).String(), callID, "")
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := inviteServerTransportReceive(t, requests)
	if got := transactionIndexCallID(in); got != callID || in.Message().Method().Kind() != sip.MethodOptions {
		t.Fatalf("unexpected request reached ordinary dispatch before the barrier: %q, %q", got, in.Message().Method().Token())
	}
}

type inviteServerTransportSubmission struct {
	result  TransportSendResult
	pending bool
	owned   bool
	err     error
}

func TestInviteServerTransportDefaultTryingAndBoundedEarlyQueue(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "invite-auto-trying-queue"
	wire := inviteServerTransportRequest("UDP", "INVITE", "z9hG4bK-trying-queue", udpEndpointTestAddr(peer).String(), callID, "")
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := inviteServerTransportReceive(t, requests)
	provisional := nonInviteServerTestResponse(t, e, in, 183, "Queued Progress")
	second := nonInviteServerTestResponse(t, e, in, 180, "Extra Early Response")
	originalSecond := second.Message()

	events := make(chan transactionIndexEvent, 16)
	owner := transactionIndexOwner(events)
	submitted := make(chan [2]inviteServerTransportSubmission, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{}, func(tx *Transaction, event TransactionEvent) {
		owner(tx, event)
		if event.Kind != TransactionReceive || event.Previous != TransactionNull {
			return
		}
		result, pending, err := tx.SendInviteResponse(t.Context(), provisional)
		first := inviteServerTransportSubmission{result, pending, provisional.Message() != nil, err}
		result, pending, err = tx.SendInviteResponse(t.Context(), second)
		next := inviteServerTransportSubmission{result, pending, second.Message() != nil, err}
		submitted <- [2]inviteServerTransportSubmission{first, next}
		<-release
	})
	feedDone := make(chan struct{})
	var feedErr error
	go func() {
		defer close(feedDone)
		feedErr = tx.FeedRequest(in)
	}()
	t.Cleanup(func() {
		unblock()
		endpointAwait(t, feedDone)
	})

	got := inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if !got.associated || got.callID != callID {
		t.Fatalf("Trying event lacks the scoped request association: %+v", got)
	}
	submissions := endpointAwait(t, submitted)
	if first := submissions[0]; first.err != nil || !first.pending || first.owned || first.result != (TransportSendResult{}) {
		t.Fatalf("first response submitted in Trying = %+v; want accepted pending ownership transfer", first)
	}
	if next := submissions[1]; !errors.Is(next.err, ErrTransactionState) || next.pending || !next.owned ||
		next.result != (TransportSendResult{}) || second.Message() != originalSecond {
		t.Fatalf("second response submitted in Trying = %+v; want refusal with ownership intact", next)
	}

	// The initial 100 reaches the peer even though FeedRequest still owns the
	// callback lane. Neither its settlement nor the queued send can overtake it.
	inviteServerTransportWire(t, readInviteServerTransportUDP(t, peer, tr), 100, "Trying", callID, nil)
	select {
	case <-feedDone:
		t.Fatal("FeedRequest returned while the Trying handler was blocked")
	case extra := <-events:
		t.Fatalf("automatic settlement overtook the Trying callback: %+v", extra)
	default:
	}
	requireEndpointUDPQuiet(t, peer)
	unblock()
	endpointAwait(t, feedDone)
	if feedErr != nil {
		t.Fatal(feedErr)
	}
	inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionProceeding, 100)
	inviteServerTransportWire(t, readInviteServerTransportUDP(t, peer, tr), 183, "Queued Progress", callID, nil)
	inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionProceeding, TransactionProceeding, 183)
}

func TestInviteServerTransportCanceledQueueReopensWhileAutomaticTryingIsPending(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	var firstLocation atomic.Bool
	waiting := make(chan func(), 1)
	candidate := LocationCandidate{Address: udpEndpointTestAddr(peer), Transport: TransportUDP}
	if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		finish := func() { complete([]LocationCandidate{candidate}, nil) }
		if !firstLocation.Swap(true) {
			waiting <- finish
			return
		}
		finish()
	}); err != nil {
		t.Fatal(err)
	}

	const callID = "invite-auto-canceled-queue"
	wire := inviteServerTransportRequest("UDP", "INVITE", "z9hG4bK-canceled-queue", udpEndpointTestAddr(peer).String(), callID, "")
	// Without rport the automatic response uses the controlled location
	// provider, which lets the Trying callback return before any packet.
	wire = bytes.Replace(wire, []byte(";rport\r\n"), []byte("\r\n"), 1)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := inviteServerTransportReceive(t, requests)
	events := make(chan transactionIndexEvent, 16)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{}, transactionIndexOwner(events))
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	completeAutomatic := endpointAwait(t, waiting)
	inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := nonInviteServerTestResponse(t, e, in, 183, "Canceled Progress")
	result, pending, err := tx.SendInviteResponse(ctx, canceled)
	if err != nil || !pending || result != (TransportSendResult{}) || canceled.Message() != nil {
		t.Fatalf("queue cancellable provisional = %+v, pending %t, %v", result, pending, err)
	}
	cancel()
	failure := inviteServerTransportEvent(t, tx, events, TransactionTransportFailure, TransactionTrying, TransactionTrying, 0)
	if !errors.Is(failure.event.Err, context.Canceled) || failure.event.AttemptedStatusCode != 183 {
		t.Fatalf("canceled provisional reported status %d, %v; want attempted 183 and context cancellation", failure.event.AttemptedStatusCode, failure.event.Err)
	}

	replacement := nonInviteServerTestResponse(t, e, in, 180, "Replacement Progress")
	result, pending, err = tx.SendInviteResponse(t.Context(), replacement)
	if err != nil || !pending || result != (TransportSendResult{}) || replacement.Message() != nil {
		t.Fatalf("queue replacement during automatic Trying = %+v, pending %t, %v", result, pending, err)
	}
	completeAutomatic()
	inviteServerTransportWire(t, readInviteServerTransportUDP(t, peer, tr), 100, "Trying", callID, nil)
	inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionProceeding, 100)
	inviteServerTransportWire(t, readInviteServerTransportUDP(t, peer, tr), 180, "Replacement Progress", callID, nil)
	inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionProceeding, TransactionProceeding, 180)
}

func TestInviteServerTransportUDPReplaysLatestSentBytes(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "invite-udp-exact-replay"
	wire := inviteServerTransportRequest("UDP", "INVITE", "z9hG4bK-exact-replay", udpEndpointTestAddr(peer).String(), callID, "")
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := inviteServerTransportReceive(t, requests)
	events := make(chan transactionIndexEvent, 16)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(events))
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)

	before := TransactionTrying
	for _, response := range []struct {
		code   int
		reason string
		state  TransactionState
	}{
		{183, "Guaranteed Progress", TransactionProceeding},
		{180, "Latest Ringing", TransactionProceeding},
		{486, "Final Busy", TransactionCompleted},
	} {
		out := nonInviteServerTestResponse(t, e, in, response.code, response.reason)
		body := fmt.Appendf(nil, "%d\x00fixture", response.code)
		content, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, body)
		if err != nil {
			t.Fatal(err)
		}
		if err := out.Message().SetBody(content); err != nil {
			t.Fatal(err)
		}
		if _, _, err := tx.SendInviteResponse(t.Context(), out); err != nil || out.Message() != nil {
			t.Fatalf("send %d = %v, caller owns message %t", response.code, err, out.Message() != nil)
		}
		sent := readInviteServerTransportUDP(t, peer, tr)
		inviteServerTransportWire(t, sent, response.code, response.reason, callID, body)
		inviteServerTransportEvent(t, tx, events, TransactionTransmit, before, response.state, response.code)
		before = response.state

		writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
		if replay := readInviteServerTransportUDP(t, peer, tr); !bytes.Equal(sent, replay) {
			t.Fatalf("INVITE repeat received %q; want exact latest %d: %q", replay, response.code, sent)
		}
		inviteServerTransportUDPBarrier(t, peer, tr, requests)
		endpointQuiet(t, events)
		endpointQuiet(t, requests)
	}
}

func TestInviteServerTransportTCPUsesInboundFlowAndHandlesImmediateACK(t *testing.T) {
	for _, status := range []int{486, 408, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
			advertised := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
			peer := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
			const callID, branch = "invite-tcp-same-flow", "z9hG4bK-invite-tcp"
			sentBy := advertised.Addr().String()
			invite := inviteServerTransportRequest("TCP", "INVITE", branch, sentBy, callID, "")
			tcpEndpointRawWrite(t, peer, invite)
			in := inviteServerTransportReceive(t, requests)
			events := make(chan transactionIndexEvent, 16)
			tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(events))
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)
			send := func(code int, reason string) (*sip.Message, []byte) {
				t.Helper()
				out := nonInviteServerTestResponse(t, e, in, code, reason)
				if code == 200 {
					addInviteServerTransportContact(t, out)
				}
				result, pending, err := tx.SendInviteResponse(t.Context(), out)
				if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
					t.Fatalf("TCP send %d = %+v, pending %t, %v, caller owns message %t", code, result, pending, err, out.Message() != nil)
				}
				wire := readNonInviteClientStreamMessage(t, peer)
				return inviteServerTransportWire(t, wire, code, reason, callID, nil), wire
			}
			replay := func(expected []byte) {
				t.Helper()
				const barrierID = "invite-tcp-replay-barrier"
				barrier := inviteServerTransportRequest("TCP", "OPTIONS", "z9hG4bK-tcp-replay-barrier", sentBy, barrierID, "")
				tcpEndpointRawWrite(t, peer, append(bytes.Clone(invite), barrier...))
				if got := readNonInviteClientStreamMessage(t, peer); !bytes.Equal(got, expected) {
					t.Fatalf("repeated TCP INVITE got %q; want the last sent response %q", got, expected)
				}
				if got := transactionIndexCallID(inviteServerTransportReceive(t, requests)); got != barrierID {
					t.Fatalf("repeated TCP INVITE reached ordinary request delivery as %q", got)
				}
				endpointQuiet(t, events)
			}
			_, provisional := send(183, "Early TCP Progress")
			inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionProceeding, 183)
			if status != 408 {
				replay(provisional)
			}

			name := sip.DefaultReasonPhrase(status)
			final, finalWire := send(status, name)
			toTag := preparedTag(t, final, sip.HeaderTo)
			if toTag == "" {
				t.Fatal("final response has no To tag")
			}
			ack := func() {
				tcpEndpointRawWrite(t, peer, inviteServerTransportRequest("TCP", "ACK", branch, sentBy, callID, toTag))
			}
			if status >= 300 {
				inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionProceeding, TransactionCompleted, status)
				deadline := inviteServerTransportDeadline(tx)
				e.mu.Lock()
				periodic := tx.record.inviteServer.GDeadline
				e.mu.Unlock()
				if deadline.IsZero() || !periodic.IsZero() {
					t.Fatalf("TCP failure armed H=%v, G=%v; want only H", deadline, periodic)
				}
				if status == 486 {
					replay(finalWire)
					if got := inviteServerTransportDeadline(tx); !got.Equal(deadline) {
						t.Fatalf("repeated TCP INVITE changed Timer H from %v to %v", deadline, got)
					}
				}
				ack()
				confirmed := inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionCompleted, TransactionConfirmed, status)
				if !confirmed.associated || confirmed.callID != callID {
					t.Fatalf("confirmation lacks the associated ACK: %+v", confirmed)
				}
				inviteServerTransportEvent(t, tx, events, TransactionProtocolTimer, TransactionConfirmed, TransactionTerminated, status)
				inviteServerTransportEvent(t, tx, events, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, status)
				requireTransactionIndexMiss(t, e, tx.Info().Key)
			} else {
				// A peer can ACK a readable first success before its local
				// write settlement event on this same TCP connection.
				ack()
				inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionProceeding, TransactionAccepted, status)
				observed := endpointAwait(t, events)
				if observed.event.Kind != TransactionReceive || observed.event.Previous != TransactionAccepted ||
					observed.event.State != TransactionAccepted || observed.event.StatusCode != 0 || observed.event.Err != nil ||
					observed.info.State != TransactionAccepted || observed.info.StatusCode != status ||
					observed.info.Key != tx.Info().Key || !observed.associated || observed.callID != callID {
					t.Fatalf("Accepted owner did not receive the associated ACK: %+v", observed)
				}
				deadline := inviteServerTransportDeadline(tx)
				send(200, "Owner TCP Success")
				inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionAccepted, TransactionAccepted, status)
				if got := inviteServerTransportDeadline(tx); deadline.IsZero() || !got.Equal(deadline) {
					t.Fatalf("successful repeat changed L from %v to %v", deadline, got)
				}
			}
			endpointQuiet(t, requests)
		})
	}
}

func inviteServerTransportDeadline(tx *Transaction) time.Time {
	deadline, _ := tx.record.protocolTimer.Deadline()
	return deadline
}

func TestInviteServerTransportAdmittedTCPReplaySurvivesFailureACK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true})
		t.Cleanup(func() { _ = e.Close() })
		peer := netip.MustParseAddrPort("127.0.0.1:5090")
		// Reuse the gated test backend with a TCP transport. The real stream
		// writer and send queue still own admission, cancellation and writes.
		writer := &gatedSecureWriter{
			calls: make(chan []byte, 4), release: make(chan struct{}, 1), closed: make(chan struct{}),
		}
		state := &transportState{
			endpoint: e, info: TransportTCP.Info(),
			stream: &streamState{
				StreamLifecycle: connectedTestStream(peer, StreamInbound),
				backend:         writer,
				terminalDone:    make(chan struct{}), options: TCPListenerOptions{WriteTimeout: 10 * time.Second},
			},
		}
		e.mu.Lock()
		e.publishTransportLocked(state)

		transport := state.retainTransportLocked()
		state.startStreamWorkerLocked("stream writer", state.runStreamSends)
		e.mu.Unlock()
		t.Cleanup(transport.Release)

		const callID, branch = "invite-admitted-tcp-replay", "z9hG4bK-admitted-tcp-replay"
		request := func(method, toTag string) *ReceiveContext {
			in := transactionIndexReceived(t, e, inviteServerTransportRequest("TCP", method, branch, peer.String(), callID, toTag))
			in.transport, in.meta.peer = transport, peer
			return in
		}
		in := request("INVITE", "")
		events := make(chan transactionIndexEvent, 16)
		tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(events))
		if err := tx.FeedRequest(in); err != nil {
			t.Fatal(err)
		}
		inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)
		final := nonInviteServerTestResponse(t, e, in, 486, "Frozen Failure")
		result, pending, err := tx.SendInviteResponse(t.Context(), final)
		requireLoopPending(t, result, pending, err)
		finalWire := endpointAwait(t, writer.calls)
		reply := inviteServerTransportWire(t, finalWire, 486, "Frozen Failure", callID, nil)
		toTag := preparedTag(t, reply, sip.HeaderTo)
		writer.release <- struct{}{}
		inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionCompleted, 486)
		synctest.Wait()

		sendProbe := func(id string) ([]byte, <-chan TransportSendResult) {
			t.Helper()
			out := preparedEndpointTCP(t, e, id)
			expected := encodePrepared(t, out.Message())
			complete := make(chan TransportSendResult, 1)
			result, pending, err := transport.Send(t.Context(), out, peer, func(_ *SendContext, result TransportSendResult) {
				complete <- result
			})
			if err != nil {
				out.Release()
			}
			requireLoopPending(t, result, pending, err)
			return expected, complete
		}
		blocker, blocked := sendProbe("block-invite-replay-writer")
		if got := endpointAwait(t, writer.calls); !bytes.Equal(got, blocker) {
			t.Fatalf("blocking write = %q; want %q", got, blocker)
		}
		if !e.receiveTransaction(request("INVITE", "")) {
			t.Fatal("duplicate INVITE did not reach the transaction")
		}
		e.mu.Lock()
		queued := state.stream.sends.Len()
		e.mu.Unlock()
		if queued != 1 {
			t.Fatalf("duplicate INVITE admitted %d pending writes; want exactly one replay", queued)
		}
		if !e.receiveTransaction(request("ACK", toTag)) {
			t.Fatal("failure ACK did not reach the transaction")
		}
		inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionCompleted, TransactionConfirmed, 486)
		inviteServerTransportEvent(t, tx, events, TransactionProtocolTimer, TransactionConfirmed, TransactionTerminated, 486)
		inviteServerTransportEvent(t, tx, events, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 486)
		requireTransactionIndexMiss(t, e, tx.Info().Key)
		synctest.Wait()

		writer.release <- struct{}{}
		if got := endpointAwait(t, blocked); got.Count != len(blocker) || got.Err != nil {
			t.Fatalf("blocking write settled as %+v", got)
		}
		if got := endpointAwait(t, writer.calls); !bytes.Equal(got, finalWire) {
			t.Fatalf("admitted replay after ACK = %q; want the exact 486 %q", got, finalWire)
		}
		writer.release <- struct{}{}

		probe, completed := sendProbe("reuse-flow-after-invite-replay")
		if got := endpointAwait(t, writer.calls); !bytes.Equal(got, probe) {
			t.Fatalf("follow-up write = %q; want %q on the same writer", got, probe)
		}
		writer.release <- struct{}{}
		if got := endpointAwait(t, completed); got.Count != len(probe) || got.Err != nil {
			t.Fatalf("follow-up write settled as %+v", got)
		}
	})
}

func addInviteServerTransportContact(t *testing.T, out *SendContext) {
	t.Helper()
	contact := preparationHeader(t, "Contact", []byte("<sip:server@127.0.0.1>"))
	if err := out.Message().AppendHeader(contact); err != nil {
		t.Fatal(err)
	}
}

func TestInviteServerTransportAcceptedFailurePreservesL(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "invite-accepted-local-failure"
	wire := inviteServerTransportRequest("UDP", "INVITE", "z9hG4bK-accepted-local-failure", udpEndpointTestAddr(peer).String(), callID, "")
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := inviteServerTransportReceive(t, requests)
	initial := nonInviteServerTestResponse(t, e, in, 200, "First Success")
	repeat := nonInviteServerTestResponse(t, e, in, 200, "Blocked Success")
	addInviteServerTransportContact(t, initial)
	addInviteServerTransportContact(t, repeat)
	events := make(chan transactionIndexEvent, 16)
	owner := transactionIndexOwner(events)
	queued := make(chan inviteServerTransportSubmission, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(tx *Transaction, event TransactionEvent) {
		owner(tx, event)
		if event.Kind != TransactionTransmit || event.Previous != TransactionTrying || event.State != TransactionAccepted {
			return
		}
		result, pending, err := tx.SendInviteResponse(t.Context(), repeat)
		queued <- inviteServerTransportSubmission{result, pending, repeat.Message() != nil, err}
		<-release
	})
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)

	finished := make(chan struct{})
	var initialErr error
	go func() {
		defer close(finished)
		_, _, initialErr = tx.SendInviteResponse(t.Context(), initial)
	}()
	t.Cleanup(func() {
		unblock()
		endpointAwait(t, finished)
	})
	inviteServerTransportWire(t, readInviteServerTransportUDP(t, peer, tr), 200, "First Success", callID, nil)
	inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionAccepted, 200)
	if got := endpointAwait(t, queued); got.err != nil || !got.pending || got.owned || got.result != (TransportSendResult{}) {
		t.Fatalf("queue Accepted retransmission = %+v; want owned pending operation", got)
	}
	deadline := inviteServerTransportDeadline(tx)
	if deadline.IsZero() {
		t.Fatal("first success did not arm Timer L")
	}
	if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatalf("make the original flow unavailable: %v", err)
	}
	unblock()
	endpointAwait(t, finished)
	if initialErr != nil || initial.Message() != nil {
		t.Fatalf("first success returned %v, caller owns message %t", initialErr, initial.Message() != nil)
	}
	failure := inviteServerTransportEvent(t, tx, events, TransactionTransportFailure, TransactionAccepted, TransactionAccepted, 200)
	if failure.event.Err == nil {
		t.Fatal("admitted retransmission on the paused flow did not report a local error")
	}
	if got := inviteServerTransportDeadline(tx); !got.Equal(deadline) {
		t.Fatalf("failed retransmission changed L from %v to %v", deadline, got)
	}
	requireTransactionIndexHit(t, e, tx.Info().Key, TransactionAccepted)
	requireEndpointUDPQuiet(t, peer)
	if err := tr.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	// The surviving transaction still absorbs the matching request after
	// the original socket resumes, without generating a 2xx on its own.
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	inviteServerTransportUDPBarrier(t, peer, tr, requests)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, requests)
	endpointQuiet(t, events)
}

func connectedTestStream(peer netip.AddrPort, direction StreamDirection) transport.StreamLifecycle {
	stream := transport.NewStreamLifecycle(peer, direction)
	stream.BeginConnected(time.Time{})
	stream.EndAnnouncement(true)
	return stream
}
