package endpoint

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func nonInviteServerTestEndpoint(t *testing.T, timers TransactionTimers) (*Endpoint, <-chan *ReceiveContext) {
	t.Helper()
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: timers})
	requests := make(chan *ReceiveContext, 8)
	registerEndpointDispatchTest(t, e, Module{
		Name: "non-invite-server-request", Priority: 10,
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

func nonInviteServerTestRegister(t *testing.T, e *Endpoint, requests <-chan *ReceiveContext) (*Transaction, *ReceiveContext, <-chan transactionIndexEvent) {
	t.Helper()
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone the initial OPTIONS")
	}
	t.Cleanup(func() {
		if in.Message() != nil {
			in.Release()
		}
	})
	events := make(chan transactionIndexEvent, 16)
	tx, err := e.NewServerTransaction(in, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	first := endpointAwait(t, events)
	requireTransactionIndexEvent(t, first, tx.Info().Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if !first.associated || first.callID != transactionIndexCallID(in) {
		t.Fatalf("first request lacked its scoped association: %+v", first)
	}
	return tx, in, events
}

func nonInviteServerTestResponse(t *testing.T, e *Endpoint, in *ReceiveContext, status int, reason string) *SendContext {
	t.Helper()
	out, err := e.NewResponse(in, status, reason)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	return out
}

func requireNonInviteServerTransmit(t *testing.T, tx *Transaction, events <-chan transactionIndexEvent, before, state TransactionState, code int) {
	t.Helper()
	got := endpointAwait(t, events)
	requireTransactionIndexEvent(t, got, tx.Info().Key, TransactionTransmit, before, state, code)
	if got.event.Err != nil {
		t.Fatalf("transmit event reported %v", got.event.Err)
	}
}

func requireNonInviteServerRetirement(t *testing.T, tx *Transaction, events <-chan transactionIndexEvent, cause TransactionEventKind, before TransactionState, code int) {
	t.Helper()
	key := tx.Info().Key
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, cause, before, TransactionTerminated, code)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, cause, TransactionTerminated, TransactionDestroyed, code)
	requireTransactionIndexMiss(t, tx.record.endpoint, key)
	endpointQuiet(t, events)
}

func nonInviteServerTestDeadlines(tx *Transaction) (trying, completion time.Time) {
	r := tx.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	return r.server.TryingDeadline, r.server.JDeadline
}

func requireNonInviteServerUDPResponse(t *testing.T, peer *net.UDPConn, tr *Transport, callID, statusLine string, body []byte) []byte {
	t.Helper()
	wire, sender := readEndpointUDPTest(t, peer)
	headers, gotBody, delimited := bytes.Cut(wire, []byte("\r\n\r\n"))
	if sender != tr.LocalAddr() || !delimited ||
		!bytes.HasPrefix(headers, []byte("SIP/2.0 "+statusLine+"\r\n")) ||
		!bytes.Contains(wire, []byte("\r\nCall-ID: "+callID+"\r\n")) ||
		!bytes.Contains(wire, []byte("\r\nCSeq: 27 OPTIONS\r\n")) ||
		!bytes.Contains(wire, fmt.Appendf(nil, "\r\nContent-Length: %d\r\n", len(body))) ||
		!bytes.Equal(gotBody, body) {
		t.Fatalf("response from %v = %q; want %s from %v for %q with counted body %q", sender, wire, statusLine, tr.LocalAddr(), callID, body)
	}
	return wire
}

func requireNonInviteServerUDPQuietUntil(t *testing.T, peer *net.UDPConn, until time.Time) {
	t.Helper()
	if err := peer.SetReadDeadline(until); err != nil {
		t.Fatal(err)
	}
	var packet [256]byte
	n, _, err := peer.ReadFromUDPAddrPort(packet[:])
	var timeout net.Error
	if n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected UDP response %q, read error %v", packet[:n], err)
	}
}

func TestNonInviteServerUDPTryingSuppressesRepeatAndFinalSupersedesPending100(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{T1: 500 * time.Millisecond, T2: time.Second, TD: 220 * time.Millisecond})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "trying-to-final"
	sentBy := udpEndpointTestAddr(peer).String()
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-trying", sentBy, "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	tryingDeadline, _ := nonInviteServerTestDeadlines(tx)

	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	// A later unmatched request on the same socket marks that the repeated
	// request passed ingress. It must reach neither the core nor the owner.
	barrier := transactionIndexRequest("OPTIONS", "z9hG4bK-barrier", sentBy, "from-server-test", "", "after-repeat", 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), barrier)
	after := endpointAwait(t, requests)
	if after == nil {
		t.Fatal("could not clone barrier request")
	}
	id := transactionIndexCallID(after)
	after.Release()
	if id != "after-repeat" || tx.Info().State != TransactionTrying {
		t.Fatalf("repeat reached the core or changed transaction state: %q, %+v", id, tx.Info())
	}
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, peer)

	for _, status := range []int{180, 408} {
		out := nonInviteServerTestResponse(t, e, in, status, "")
		original := out.Message()
		result, pending, err := tx.SendResponse(t.Context(), out)
		if err == nil || pending || result != (TransportSendResult{}) || out.Message() != original {
			t.Fatalf("prohibited %d submission = %+v, pending %t, %v, owns message %t", status, result, pending, err, out.Message() == original)
		}
	}

	early := nonInviteServerTestResponse(t, e, in, 100, "Should be superseded")
	if result, pending, err := tx.SendResponse(t.Context(), early); err != nil || !pending || result != (TransportSendResult{}) || early.Message() != nil {
		t.Fatalf("deferred 100 = %+v, pending %t, %v, owns message %t", result, pending, err, early.Message() != nil)
	}
	endpointQuiet(t, events)

	final := nonInviteServerTestResponse(t, e, in, 200, "Ready directly")
	if _, _, err := tx.SendResponse(t.Context(), final); err != nil || final.Message() != nil {
		t.Fatalf("final response submission = %v, owns message %t", err, final.Message() != nil)
	}
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionCompleted, 200)
	original := requireNonInviteServerUDPResponse(t, peer, tr, callID, "200 Ready directly", nil)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	if replay := requireNonInviteServerUDPResponse(t, peer, tr, callID, "200 Ready directly", nil); !bytes.Equal(replay, original) {
		t.Fatalf("direct final replay = %q; want exact original %q", replay, original)
	}
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
	requireNonInviteServerUDPQuietUntil(t, peer, time.Now().Add(max(time.Until(tryingDeadline), 0)+20*time.Millisecond))
	endpointQuiet(t, requests)
}

func TestNonInviteServerUDPReplaysLatestCountedResponsesAndPreservesJ(t *testing.T) {
	profile := TransactionTimers{T1: 100 * time.Millisecond, T2: 400 * time.Millisecond, TD: 650 * time.Millisecond}
	e, requests := nonInviteServerTestEndpoint(t, profile)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	advertised := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "proceeding-to-final"
	request := transactionIndexRequest("OPTIONS", "z9hG4bK-latest", udpEndpointTestAddr(advertised).String(), "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	tryingDeadline, _ := nonInviteServerTestDeadlines(tx)

	first := nonInviteServerTestResponse(t, e, in, 100, "First progress")
	if _, pending, err := tx.SendResponse(t.Context(), first); err != nil || !pending || first.Message() != nil {
		t.Fatalf("early explicit 100: pending %t, %v, owns message %t", pending, err, first.Message() != nil)
	}
	requireNonInviteServerUDPQuietUntil(t, peer, tryingDeadline.Add(-10*time.Millisecond))
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 First progress", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionProceeding, 100)

	second := nonInviteServerTestResponse(t, e, in, 100, "Latest progress")
	if _, _, err := tx.SendResponse(t.Context(), second); err != nil || second.Message() != nil {
		t.Fatalf("later explicit 100 = %v, owns message %t", err, second.Message() != nil)
	}
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionProceeding, 100)
	latest := requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 Latest progress", nil)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	replay := requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 Latest progress", nil)
	if !bytes.Equal(replay, latest) {
		t.Fatalf("provisional replay = %q; want exact latest extent %q", replay, latest)
	}
	endpointQuiet(t, requests)
	endpointQuiet(t, events)
	requireNonInviteServerUDPQuietUntil(t, peer, time.Now().Add(profile.T1+20*time.Millisecond))

	final := nonInviteServerTestResponse(t, e, in, 486, "Busy with counted data")
	late := nonInviteServerTestResponse(t, e, in, 200, "Unexpected second final")
	in.Release()
	if err := e.SetTransactionTimers(TransactionTimers{TD: 2 * time.Second}); err != nil {
		t.Fatal(err)
	}
	payload := []byte{'x', 0, 'y', 0}
	var writes atomic.Int32
	body, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, sip.ApplicationBody{
		Write: func(dst []byte) (int, error) {
			if calls := writes.Add(1); calls != 1 {
				return 0, fmt.Errorf("body writer called %d times", calls)
			}
			if len(dst) < len(payload) {
				return 0, io.ErrShortBuffer
			}
			return copy(dst, payload), nil
		},
		HasMaxBytes: true,
		MaxBytes:    len(payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := final.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	if err := final.Message().AppendHeader(preparationHeader(t, "X-Server-Probe", []byte("original"))); err != nil {
		t.Fatal(err)
	}
	retained := final.Retain()
	if retained == nil {
		t.Fatal("could not retain the final response")
	}
	t.Cleanup(func() {
		if retained != nil {
			retained.Release()
		}
	})
	started := time.Now()
	result, pending, err := tx.SendResponse(t.Context(), final)
	if err != nil || final.Message() != nil {
		t.Fatalf("counted final submission = %+v, pending %t, %v, owns message %t", result, pending, err, final.Message() != nil)
	}
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionCompleted, 486)
	_, deadline := nonInviteServerTestDeadlines(tx)
	if deadline.Before(started.Add(profile.TD)) || deadline.After(time.Now().Add(profile.TD)) {
		t.Fatalf("Timer J = %v; want configured TD %v measured from the first final", deadline, profile.TD)
	}
	if m := retained.Message(); m == nil || m.StatusCode() != 486 || m.Body() == nil {
		t.Fatal("independent retained reference lost the final message")
	}
	retained.Release()
	retained = nil
	original := requireNonInviteServerUDPResponse(t, peer, tr, callID, "486 Busy with counted data", payload)
	if !pending {
		requireStatelessPositiveCount(t, result, original)
	}
	if !bytes.Contains(original, []byte("\r\nX-Server-Probe: original\r\n")) ||
		!bytes.Contains(original, []byte("\r\nContent-Type: application/octet-stream\r\n")) {
		t.Fatalf("counted response lacks the extension or content type: %q", original)
	}
	lateMessage := late.Message()
	if _, pending, err := tx.SendResponse(t.Context(), late); err == nil || pending || late.Message() != lateMessage {
		t.Fatalf("second final: pending %t, error %v, retained ownership %t", pending, err, late.Message() == lateMessage)
	}
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	replay = requireNonInviteServerUDPResponse(t, peer, tr, callID, "486 Busy with counted data", payload)
	if !bytes.Equal(replay, original) || writes.Load() != 1 {
		t.Fatalf("final replay = %q, body writes %d; want exact original %q and one write", replay, writes.Load(), original)
	}
	_, afterReplay := nonInviteServerTestDeadlines(tx)
	if !afterReplay.Equal(deadline) {
		t.Fatalf("replayed final changed Timer J from %v to %v", deadline, afterReplay)
	}
	requireTransactionIndexHit(t, e, tx.Info().Key, TransactionCompleted)
	endpointQuiet(t, requests)
	endpointQuiet(t, events)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 486)
	if time.Now().Before(deadline) {
		t.Fatal("UDP transaction retired before its original Timer J deadline")
	}
	requireEndpointUDPQuiet(t, peer)
	requireEndpointUDPQuiet(t, advertised)
}

func TestNonInviteServerUDPAutomaticTryingAndLocalTimeout(t *testing.T) {
	if delay := (transaction.Timers{T1: 500 * time.Millisecond, T2: 4 * time.Second}).TryingDelay(); delay != 3500*time.Millisecond {
		t.Fatalf("nominal default Trying threshold = %v; want 3.5s", delay)
	}
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{T1: 60 * time.Millisecond, T2: 170 * time.Millisecond})
	encoded := make(chan time.Time, 2)
	registerEndpointDispatchTest(t, e, Module{
		Name: "automatic-trying-clock",
		EncodedResponse: func(*SendContext) error {
			encoded <- time.Now()
			return nil
		},
	})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "automatic-trying"
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-auto", udpEndpointTestAddr(peer).String(), "from-server-test", "", callID, 27)
	before := time.Now()
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	tx, _, events := nonInviteServerTestRegister(t, e, requests)
	tryingDeadline, _ := nonInviteServerTestDeadlines(tx)
	// E runs after 60 ms and 120 ms before the next interval is capped at T2.
	const threshold = 180 * time.Millisecond
	if tryingDeadline.Before(before.Add(threshold)) || tryingDeadline.After(time.Now().Add(threshold)) {
		t.Fatalf("automatic Trying deadline = %v; want initial request time plus %v", tryingDeadline, threshold)
	}
	requireNonInviteServerUDPQuietUntil(t, peer, tryingDeadline.Add(-10*time.Millisecond))
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 Trying", nil)
	if at := endpointAwait(t, encoded); at.Before(tryingDeadline) {
		t.Fatalf("automatic Trying encoded %v before its threshold", tryingDeadline.Sub(at))
	}
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionProceeding, 100)
	if err := tx.Terminate(408); err != nil {
		t.Fatal(err)
	}
	requireNonInviteServerRetirement(t, tx, events, TransactionLocalTermination, TransactionProceeding, 408)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, requests)
}

func TestNonInviteServerCanceledEarlyProvisionalReservesAutomaticTryingBeforeCleanup(t *testing.T) {
	profile := TransactionTimers{T1: 200 * time.Millisecond, T2: 400 * time.Millisecond, TD: 220 * time.Millisecond}
	e := newEndpointTest(t, Config{
		EnableTransactions: true, TransactionTimers: profile,
		Limits: EndpointLimits{TimerWorkers: 1},
	})
	t.Cleanup(func() { _ = e.Close() })
	requests := statelessReceiveFixture(t, e)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "canceled-while-trying-busy"
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-trying-cancel", udpEndpointTestAddr(peer).String(), "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone the initial OPTIONS")
	}
	t.Cleanup(in.Release)
	out := nonInviteServerTestResponse(t, e, in, 100, "Canceled provisional")
	final := nonInviteServerTestResponse(t, e, in, 200, "After automatic Trying")
	discarding, discardReleased := make(chan struct{}), make(chan struct{})
	releaseDiscard := sync.OnceFunc(func() { close(discardReleased) })
	defer releaseDiscard()
	if _, ok := out.shared.resource.AddCleanup(func() {
		close(discarding)
		<-discardReleased
	}); !ok {
		t.Fatal("could not gate cleanup of the canceled provisional")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	early := make(chan error, 1)
	events := make(chan transactionIndexEvent, 16)
	owner := transactionIndexOwner(events)
	tx, err := e.NewServerTransaction(in, func(tx *Transaction, event TransactionEvent) {
		owner(tx, event)
		if event.Kind != TransactionReceive {
			return
		}
		result, pending, err := tx.SendResponse(ctx, out)
		if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
			err = errors.Join(fmt.Errorf("early 100 submission = %+v, pending %t, owns message %t", result, pending, out.Message() != nil), err)
		}
		early <- err
		<-release
	})
	if err != nil {
		t.Fatal(err)
	}
	var feedErr error
	fed := make(chan struct{})
	go func() {
		defer close(fed)
		feedErr = tx.FeedRequest(in)
	}()
	t.Cleanup(func() {
		resume()
		endpointAwait(t, fed)
		tx.Release()
	})
	if err := endpointAwait(t, early); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	tryingDeadline, _ := nonInviteServerTestDeadlines(tx)
	// With one worker, the next scheduler occurrence runs only after the
	// Trying timer hands its due work back to the blocked transaction.
	due := make(chan struct{})
	var marker scheduler.Entry
	if !e.timers.Schedule(&marker, max(time.Until(tryingDeadline), 0)+time.Millisecond, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
		close(due)
	}) {
		t.Fatal("could not schedule Trying timer marker")
	}
	endpointAwait(t, due)
	e.mu.Lock()
	waiting := tx.record.Lane.Active() && tx.record.Lane.TimerDue()
	e.mu.Unlock()
	if !waiting {
		t.Fatal("Trying timer was not handed back to the blocked owner")
	}
	cancel()
	resume()
	endpointAwait(t, discarding)
	// The timer must reserve automatic Trying before cleanup can block. An
	// overlapping final is rejected while the caller still owns it.
	original := final.Message()
	result, pending, err := tx.SendResponse(t.Context(), final)
	if !errors.Is(err, ErrTransactionState) || pending || result != (TransportSendResult{}) || final.Message() != original {
		t.Fatalf("final during canceled provisional cleanup = %+v, pending %t, %v, owns message %t", result, pending, err, final.Message() == original)
	}
	releaseDiscard()
	endpointAwait(t, fed)
	if feedErr != nil {
		t.Fatal(feedErr)
	}
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 Trying", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionProceeding, 100)
	if _, _, err := tx.SendResponse(t.Context(), final); err != nil || final.Message() != nil {
		t.Fatalf("retry after automatic Trying = %v, owns message %t", err, final.Message() != nil)
	}
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "200 After automatic Trying", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionCompleted, 200)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, events)
}

func TestNonInviteServerUDPFailedReplayKeepsOriginalFinalAndJ(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{TD: 800 * time.Millisecond})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	old := tr.LocalAddr()
	const callID = "replay-after-udp-restart"
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-replay-restart", udpEndpointTestAddr(peer).String(), "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, old, wire)
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	final := nonInviteServerTestResponse(t, e, in, 486, "Original final")
	if _, _, err := tx.SendResponse(t.Context(), final); err != nil {
		t.Fatal(err)
	}
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "486 Original final", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionCompleted, 486)
	_, deadline := nonInviteServerTestDeadlines(tx)
	e.mu.Lock()
	originalReplay := tx.record.server.replay
	e.mu.Unlock()
	if originalReplay == nil || deadline.IsZero() {
		t.Fatal("completed server did not retain the replay and its deadline")
	}

	if err := tr.PauseUDP(UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	_ = udpEndpointTestSocket(t, "udp4", old)
	if err := tr.RestartUDP(UDPRestartOptions{Local: udpEndpointTestBind}); err != nil {
		t.Fatal(err)
	}
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	failure := endpointAwait(t, events)
	requireTransactionIndexEvent(t, failure, tx.Info().Key, TransactionTransportFailure, TransactionCompleted, TransactionCompleted, 486)
	if !errors.Is(failure.event.Err, ErrTransportUnavailable) || failure.event.Receive != nil {
		t.Fatalf("replay failure = %+v; want old transport binding failure without request delivery", failure.event)
	}
	e.mu.Lock()
	savedReplay, savedDeadline := tx.record.server.replay, tx.record.server.JDeadline
	e.mu.Unlock()
	if savedReplay != originalReplay || !savedDeadline.Equal(deadline) {
		t.Fatalf("replay failure changed the saved response or Timer J from %v to %v", deadline, savedDeadline)
	}
	requireTransactionIndexHit(t, e, tx.Info().Key, TransactionCompleted)
	endpointQuiet(t, requests)
	requireEndpointUDPQuiet(t, peer)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 486)
}

func TestNonInviteServerTCPProvisionalAndImmediateFinalCleanup(t *testing.T) {
	t.Run("explicit before threshold", func(t *testing.T) {
		profile := TransactionTimers{T1: 2 * time.Second, T2: 4 * time.Second, TD: 6 * time.Second}
		testNonInviteServerTCPResponse(t, profile, true)
	})
	t.Run("automatic at threshold", func(t *testing.T) {
		profile := TransactionTimers{T1: 80 * time.Millisecond, T2: 160 * time.Millisecond, TD: 6 * time.Second}
		testNonInviteServerTCPResponse(t, profile, false)
	})
}

func testNonInviteServerTCPResponse(t *testing.T, profile TransactionTimers, explicit bool) {
	t.Helper()
	e, requests := nonInviteServerTestEndpoint(t, profile)
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
	advertised := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	reader := bufio.NewReader(peer)
	const callID = "reliable-server"
	request := bytes.Replace(tcpEndpointWire(callID, nil), []byte("192.0.2.9:5070"), []byte(advertised.Addr().String()), 1)
	tcpEndpointRawWrite(t, peer, request)
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	tryingDeadline, _ := nonInviteServerTestDeadlines(tx)
	if explicit {
		provisional := nonInviteServerTestResponse(t, e, in, 100, "Reliable progress")
		if _, _, err := tx.SendResponse(t.Context(), provisional); err != nil || provisional.Message() != nil {
			t.Fatalf("reliable 100 send = %v, owns message %t", err, provisional.Message() != nil)
		}
		requireNonInviteServerTCPResponse(t, peer, reader, callID, "100 Reliable progress")
	} else {
		requireNonInviteServerTCPResponse(t, peer, reader, callID, "100 Trying")
	}
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionProceeding, 100)
	at := time.Now()
	if explicit && !at.Before(tryingDeadline) {
		t.Fatal("explicit reliable 100 waited until the automatic Trying threshold")
	}
	if !explicit && at.Before(tryingDeadline) {
		t.Fatal("automatic reliable 100 was sent before the Trying threshold")
	}

	final := nonInviteServerTestResponse(t, e, in, 200, "Same connection")
	if _, _, err := tx.SendResponse(t.Context(), final); err != nil || final.Message() != nil {
		t.Fatalf("reliable final send = %v, owns message %t", err, final.Message() != nil)
	}
	requireNonInviteServerTCPResponse(t, peer, reader, callID, "200 Same connection")
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionCompleted, 200)
	if _, deadline := nonInviteServerTestDeadlines(tx); !deadline.IsZero() {
		t.Fatalf("reliable server armed a positive Timer J deadline: %v", deadline)
	}
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
	if err := peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if data, err := reader.Peek(1); len(data) != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected TCP output after final: %q, %v", data, err)
	}
}

func requireNonInviteServerTCPResponse(t *testing.T, peer *net.TCPConn, reader *bufio.Reader, callID, statusLine string) []byte {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	var wire []byte
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil || len(wire)+len(line) > 4096 {
			t.Fatalf("incomplete SIP response on incoming TCP connection: %q, %q, %v", wire, line, err)
		}
		wire = append(wire, line...)
		if bytes.Equal(line, []byte("\r\n")) {
			break
		}
	}
	parser := textproto.NewReader(bufio.NewReader(bytes.NewReader(wire)))
	line, err := parser.ReadLine()
	if line != "SIP/2.0 "+statusLine || err != nil {
		t.Fatalf("status on incoming TCP connection = %q, %v; want %q", line, err, statusLine)
	}
	headers, err := parser.ReadMIMEHeader()
	if err != nil || headers.Get("Call-ID") != callID || headers.Get("CSeq") != "27 OPTIONS" || headers.Get("Content-Length") != "0" {
		t.Fatalf("headers on incoming TCP connection = %v, %v", headers, err)
	}
	return wire
}

func TestNonInviteServerTCPReplaysLatestProvisionalOnIncomingConnection(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{})
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
	advertised := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	reader := bufio.NewReader(peer)
	const callID = "reliable-replay"
	request := bytes.Replace(tcpEndpointWire(callID, nil), []byte("192.0.2.9:5070"), []byte(advertised.Addr().String()), 1)
	tcpEndpointRawWrite(t, peer, request)
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	for i, reason := range []string{"First TCP provisional", "Latest TCP provisional"} {
		out := nonInviteServerTestResponse(t, e, in, 100, reason)
		if err := out.Message().AppendHeader(preparationHeader(t, "X-Replay-Test", []byte(reason))); err != nil {
			t.Fatal(err)
		}
		if _, _, err := tx.SendResponse(t.Context(), out); err != nil {
			t.Fatal(err)
		}
		before := TransactionTrying
		if i > 0 {
			before = TransactionProceeding
		}
		requireNonInviteServerTransmit(t, tx, events, before, TransactionProceeding, 100)
		original := requireNonInviteServerTCPResponse(t, peer, reader, callID, "100 "+reason)
		tcpEndpointRawWrite(t, peer, request)
		replayed := requireNonInviteServerTCPResponse(t, peer, reader, callID, "100 "+reason)
		if !bytes.Equal(replayed, original) {
			t.Fatalf("TCP retransmission received %q; want exact latest response %q", replayed, original)
		}
		endpointQuiet(t, requests)
		endpointQuiet(t, events)
	}
	final := nonInviteServerTestResponse(t, e, in, 200, "TCP final")
	if _, _, err := tx.SendResponse(t.Context(), final); err != nil {
		t.Fatal(err)
	}
	requireNonInviteServerTCPResponse(t, peer, reader, callID, "200 TCP final")
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionCompleted, 200)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
	if err := peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if data, err := reader.Peek(1); len(data) != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected TCP output after final: %q, %v", data, err)
	}
}

func TestNonInviteServerResponseSubmittedFromTryingOwner(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{T1: 300 * time.Millisecond, T2: 600 * time.Millisecond, TD: 180 * time.Millisecond})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "response-from-owner"
	request := transactionIndexRequest("OPTIONS", "z9hG4bK-reentrant", udpEndpointTestAddr(peer).String(), "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone the initial OPTIONS")
	}
	defer in.Release()
	final := nonInviteServerTestResponse(t, e, in, 200, "From owner")
	late := nonInviteServerTestResponse(t, e, in, 486, "While first is queued")
	type submission struct {
		result   TransportSendResult
		pending  bool
		ownsSend bool
		err      error
	}
	queued, rejected := make(chan submission, 1), make(chan submission, 1)
	events := make(chan transactionIndexEvent, 16)
	owner := transactionIndexOwner(events)
	tx, err := e.NewServerTransaction(in, func(tx *Transaction, event TransactionEvent) {
		owner(tx, event)
		if event.Kind != TransactionReceive {
			return
		}
		result, pending, err := tx.SendResponse(t.Context(), final)
		queued <- submission{result, pending, final.Message() != nil, err}
		result, pending, err = tx.SendResponse(t.Context(), late)
		rejected <- submission{result, pending, late.Message() != nil, err}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if got := endpointAwait(t, queued); !got.pending || got.err != nil || got.ownsSend || got.result != (TransportSendResult{}) {
		t.Fatalf("response submitted from Trying callback = %+v; want one pending owned send", got)
	}
	if got := endpointAwait(t, rejected); got.err == nil || got.pending || !got.ownsSend || got.result != (TransportSendResult{}) {
		t.Fatalf("second response submitted from Trying callback = %+v; want rejection with ownership intact", got)
	}
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "200 From owner", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionCompleted, 200)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
	requireEndpointUDPQuiet(t, peer)
}

func TestNonInviteServerDrainsOwnerSubmittedResponsesWithoutGrowingStack(t *testing.T) {
	const repeats = 64
	e, requests := nonInviteServerTestEndpoint(t, TransactionTimers{
		T1: 50 * time.Millisecond, T2: 100 * time.Millisecond, TD: 220 * time.Millisecond,
	})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	const callID = "many-owner-responses"
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-owner-chain", udpEndpointTestAddr(peer).String(), "from-server-test", "", callID, 27)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not clone the initial OPTIONS")
	}
	defer in.Release()
	reasons := make([]string, repeats)
	responses := make([]*SendContext, 0, repeats+1)
	for i := range repeats {
		reasons[i] = fmt.Sprintf("Owner provisional %d", i+1)
		responses = append(responses, nonInviteServerTestResponse(t, e, in, 100, reasons[i]))
	}
	responses = append(responses, nonInviteServerTestResponse(t, e, in, 200, "Owner finished"))
	events := make(chan transactionIndexEvent, repeats+5)
	depths := make(chan int, repeats+1)
	submissions := make(chan error, repeats+1)
	next := 0
	owner := transactionIndexOwner(events)
	tx, err := e.NewServerTransaction(in, func(tx *Transaction, event TransactionEvent) {
		owner(tx, event)
		if event.Kind != TransactionTransmit || event.StatusCode != 100 {
			return
		}
		var stack [256]uintptr
		depths <- runtime.Callers(0, stack[:])
		out := responses[next]
		next++
		result, pending, err := tx.SendResponse(t.Context(), out)
		if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
			err = errors.Join(fmt.Errorf("owner response %d submission = %+v, pending %t, owns message %t", next, result, pending, out.Message() != nil), err)
		}
		submissions <- err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 Trying", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionTrying, TransactionProceeding, 100)
	initialDepth := endpointAwait(t, depths)
	for _, reason := range reasons {
		if err := endpointAwait(t, submissions); err != nil {
			t.Fatal(err)
		}
		requireNonInviteServerUDPResponse(t, peer, tr, callID, "100 "+reason, nil)
		requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionProceeding, 100)
		if depth := endpointAwait(t, depths); depth > initialDepth+16 {
			t.Fatalf("draining nested owner responses grew the callback stack from %d to %d frames", initialDepth, depth)
		}
	}
	if err := endpointAwait(t, submissions); err != nil {
		t.Fatal(err)
	}
	requireNonInviteServerUDPResponse(t, peer, tr, callID, "200 Owner finished", nil)
	requireNonInviteServerTransmit(t, tx, events, TransactionProceeding, TransactionCompleted, 200)
	requireNonInviteServerRetirement(t, tx, events, TransactionProtocolTimer, TransactionCompleted, 200)
}
