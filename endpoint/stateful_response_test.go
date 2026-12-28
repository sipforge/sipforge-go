package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

const statefulResponseTestCSeq = 42107

func statefulResponseTestRequest(sentBy, branch, callID string, symmetric bool) []byte {
	var rport string
	if symmetric {
		rport = ";rport"
	}
	return fmt.Appendf(nil, "OPTIONS sip:server@example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=%s%s\r\n"+
		"From: <sip:caller@example.test>;tag=stateful-caller\r\n"+
		"To: <sip:server@example.test>\r\nCall-ID: %s\r\nCSeq: %d OPTIONS\r\n"+
		"Content-Length: 0\r\n\r\n", sentBy, branch, rport, callID, statefulResponseTestCSeq)
}

func statefulResponseTestReceive(t *testing.T, incoming <-chan *ReceiveContext) *ReceiveContext {
	t.Helper()
	in := endpointAwait(t, incoming)
	if in == nil {
		t.Fatal("could not clone stateful response request")
	}
	t.Cleanup(func() {
		if in.Message() != nil {
			in.Release()
		}
	})
	return in
}

func statefulResponseTestRead(t *testing.T, e *Endpoint, peer *net.UDPConn, tr *Transport, callID string, status int, reason string, body []byte) ([]byte, *sip.Message) {
	t.Helper()
	wire, sender := readEndpointUDPTest(t, peer)
	if sender != tr.LocalAddr() {
		t.Fatalf("response source = %v; want ingress socket %v", sender, tr.LocalAddr())
	}
	m, err := e.Parser().ParseReadOnly(wire, nil)
	if err != nil {
		t.Fatalf("parse response wire %q: %v", wire, err)
	}
	_, call, _ := m.FindHeaderByType(sip.HeaderCallID, 0)
	id, _ := call.CallID()
	_, seq, _ := m.FindHeaderByType(sip.HeaderCSeq, 0)
	cseq, method, _ := seq.CSeq()
	if m.StatusCode() != status || string(m.ReasonPhrase()) != reason || string(id) != callID ||
		cseq != statefulResponseTestCSeq || string(method.Token()) != "OPTIONS" || !bytes.Equal(m.Body().Bytes(), body) {
		t.Fatalf("response wire = %q; want %d %q, Call-ID %q, CSeq %d OPTIONS and counted body %q",
			wire, status, reason, callID, statefulResponseTestCSeq, body)
	}
	return wire, m
}

type statefulResponseScopeObservation struct {
	identity string
	index    transactionIndexEvent
	scoped   bool
	tracked  bool
}

func TestRespondStatefulScopedUDPFinalOwnsInputsAndReplays(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{TD: 500 * time.Millisecond})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const callID = "stateful-composite@example.test"
	request := statefulResponseTestRequest(udpEndpointTestAddr(peer).String(), "z9hG4bK-composite", callID, true)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	originalHeaders := in.Message().HeaderCount()
	alternate := nonInviteServerTestResponse(t, e, in, 486, "From Trying callback")

	name, value := []byte("X-Stateful-Source"), []byte("caller header")
	header, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	extra := []sip.Header{header, preparationHeader(t, "X-Stateful-Next", []byte("second header"))}
	sourceWire := udpIngressFixture("stateful-source-body")
	source, err := e.Parser().Parse(sourceWire, nil)
	if err != nil {
		t.Fatal(err)
	}
	const reason = "Statefully queued, body preserved"
	body := []byte{'x', 0, 'y'}
	observed := make(chan statefulResponseScopeObservation, 8)
	finalized := make(chan struct{}, 2)
	alternateSubmission := make(chan error, 1)
	options := StatefulResponseOptions{
		OnEvent: func(tx *Transaction, event TransactionEvent) {
			in := event.Receive
			event.Receive = nil
			observed <- statefulResponseScopeObservation{
				identity: fmt.Sprintf("%p", tx),
				index: transactionIndexEvent{
					event: event, info: tx.Info(), associated: in != nil && in.Transaction() == tx,
					callID: transactionIndexCallID(in),
				},
			}
			if event.Kind == TransactionReceive {
				message := alternate.Message()
				result, pending, err := tx.SendResponse(t.Context(), alternate)
				if !errors.Is(err, ErrTransactionState) || pending || result != (TransportSendResult{}) || alternate.Message() != message {
					alternateSubmission <- errors.Join(fmt.Errorf("Trying owner alternate final = %+v, pending %t, owns message %t", result, pending, alternate.Message() == message), err)
				} else {
					alternateSubmission <- nil
				}
			}
		},
		WithTransaction: func(tx *Transaction) {
			var tracked bool
			if tx != nil && tx.record != nil {
				_, tracked = tx.record.resource.AddCleanup(func() { finalized <- struct{}{} })
			}
			observed <- statefulResponseScopeObservation{
				identity: fmt.Sprintf("%p", tx), index: transactionIndexEvent{info: tx.Info()}, scoped: true, tracked: tracked,
			}
		},
	}
	sent, pending, err := e.RespondStateful(t.Context(), in, 202, reason, extra, source.Body(), options)
	if err != nil || pending {
		t.Fatalf("immediate stateful response = %+v, pending %t, %v", sent, pending, err)
	}
	if err := statelessInlineValue(t, alternateSubmission); err != nil {
		t.Fatal(err)
	}
	trying, completed, scoped := statelessInlineValue(t, observed), statelessInlineValue(t, observed), statelessInlineValue(t, observed)
	key := trying.index.info.Key
	requireTransactionIndexEvent(t, trying.index, key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	requireTransactionIndexEvent(t, completed.index, key, TransactionTransmit, TransactionTrying, TransactionCompleted, 202)
	if trying.scoped || completed.scoped || completed.index.event.Err != nil || !trying.index.associated || trying.index.callID != callID ||
		!scoped.scoped || !scoped.tracked || scoped.identity != trying.identity || scoped.identity != completed.identity ||
		scoped.index.info.Key != key || scoped.index.info.State != TransactionCompleted || scoped.index.info.StatusCode != 202 {
		t.Fatalf("inline owner and protected transaction observations = %+v, %+v, %+v", trying, completed, scoped)
	}
	if in.Message().HeaderCount() != originalHeaders || in.Transaction() != nil || transactionIndexCallID(in) != callID {
		t.Fatal("composite response changed the incoming request or left a transaction borrow attached")
	}
	if len(extra) != 2 || string(extra[0].Name()) != "X-Stateful-Source" || string(extra[0].Value()) != "caller header" ||
		string(extra[1].Name()) != "X-Stateful-Next" || string(extra[1].Value()) != "second header" ||
		!bytes.Equal(source.Body().Bytes(), body) {
		t.Fatal("composite response modified caller-supplied headers or body")
	}
	in.Release()
	clear(extra)
	clear(name)
	clear(value)
	clear(sourceWire)

	original, response := statefulResponseTestRead(t, e, peer, tr, callID, 202, reason, body)
	first, firstHeader, firstOK := response.FindHeaderByName([]byte("X-Stateful-Source"), nil, 0)
	second, secondHeader, secondOK := response.FindHeaderByName([]byte("X-Stateful-Next"), nil, 0)
	media := response.Body().MediaType()
	if !firstOK || !secondOK || first >= second || string(firstHeader.Value()) != "caller header" ||
		string(secondHeader.Value()) != "second header" || string(media.Type) != "text" || string(media.Subtype) != "plain" {
		t.Fatalf("composite response lost copied fields or source media type: %q", original)
	}
	requireStatelessPositiveCount(t, sent, original)
	requireTransactionIndexHit(t, e, key, TransactionCompleted)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	replay, _ := statefulResponseTestRead(t, e, peer, tr, callID, 202, reason, body)
	if !bytes.Equal(replay, original) {
		t.Fatalf("replayed response = %q; want original counted wire extent %q", replay, original)
	}
	endpointQuiet(t, incoming)
	terminated, destroyed := endpointAwait(t, observed), endpointAwait(t, observed)
	requireTransactionIndexEvent(t, terminated.index, key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 202)
	requireTransactionIndexEvent(t, destroyed.index, key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 202)
	if terminated.scoped || destroyed.scoped || terminated.identity != scoped.identity || destroyed.identity != scoped.identity {
		t.Fatalf("terminal events did not identify the same transaction: %+v, %+v", terminated, destroyed)
	}
	requireTransactionIndexMiss(t, e, key)
	endpointAwait(t, finalized)
	endpointQuiet(t, observed)
	requireEndpointUDPQuiet(t, peer)
}

func TestRespondStatefulRejectsInvalidAndDuplicateFinalWithoutChangingInputs(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{TD: 350 * time.Millisecond})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const callID = "stateful-rejected@example.test"
	request := statefulResponseTestRequest(udpEndpointTestAddr(peer).String(), "z9hG4bK-rejected", callID, true)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	original := in.Message()
	extra := []sip.Header{preparationHeader(t, "X-Rejected-Probe", []byte("caller-owned"))}
	payload := []byte{'a', 0, 'z'}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, payload)
	if err != nil {
		t.Fatal(err)
	}
	key, err := in.TransactionKey(TransactionServer, preparationMethod(t, []byte("OPTIONS")))
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan TransactionEventKind, 4)
	scopes := make(chan bool, 4)
	options := StatefulResponseOptions{
		OnEvent:         func(_ *Transaction, event TransactionEvent) { events <- event.Kind },
		WithTransaction: func(*Transaction) { scopes <- true },
	}
	reject := func(ctx context.Context, status int, expected error) {
		t.Helper()
		result, pending, err := e.RespondStateful(ctx, in, status, "Rejected test", extra, body, options)
		if !errors.Is(err, expected) || pending || result != (TransportSendResult{}) {
			t.Fatalf("rejected stateful response %d = %+v, pending %t, %v; want error %v", status, result, pending, err, expected)
		}
		if in.Message() != original || in.Transaction() != nil ||
			string(extra[0].Value()) != "caller-owned" || !bytes.Equal(body.Bytes(), payload) {
			t.Fatal("rejected stateful response changed caller inputs")
		}
		endpointQuiet(t, events)
		endpointQuiet(t, scopes)
	}
	for _, status := range []int{100, 408} {
		reject(t.Context(), status, ErrInvalidTransaction)
		requireTransactionIndexMiss(t, e, key)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	reject(canceled, 200, context.Canceled)
	requireTransactionIndexMiss(t, e, key)
	sent, pending, err := e.RespondStateful(t.Context(), in, 200, "", nil, nil, StatefulResponseOptions{})
	if err != nil || pending {
		t.Fatalf("valid retry after rejection = %+v, pending %t, %v", sent, pending, err)
	}
	originalWire, _ := statefulResponseTestRead(t, e, peer, tr, callID, 200, "OK", nil)
	requireStatelessPositiveCount(t, sent, originalWire)
	reject(t.Context(), 486, ErrTransactionExists)
	requireTransactionIndexHit(t, e, key, TransactionCompleted)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	replayed, _ := statefulResponseTestRead(t, e, peer, tr, callID, 200, "OK", nil)
	if !bytes.Equal(replayed, originalWire) {
		t.Fatalf("rejected duplicate changed the response: %q; want %q", replayed, originalWire)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, incoming)
	endpointQuiet(t, events)
	endpointQuiet(t, scopes)
}

func TestRespondStatefulOwnsInputsWhileResponseRouteIsPending(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	origin := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	advertised := udpEndpointTestAddr(destination)
	location := locationTestDeferred(t, e, 1)
	const callID = "stateful-deferred@example.test"
	request := statefulResponseTestRequest(advertised.String(), "z9hG4bK-deferred-reply", callID, false)
	writeEndpointUDPTest(t, origin, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	name, value := []byte("X-Stateful-Copied"), []byte("before location")
	header, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	extra := []sip.Header{header}
	sourceWire := udpIngressFixture("stateful-deferred-body")
	source, err := e.Parser().Parse(sourceWire, nil)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan transactionIndexEvent, 8)
	options := StatefulResponseOptions{OnEvent: transactionIndexOwner(events)}
	const reason = "Statefully pending location"
	result, pending, err := e.RespondStateful(t.Context(), in, 200, reason, extra, source.Body(), options)
	if err != nil || !pending || result != (TransportSendResult{}) {
		t.Fatalf("deferred stateful response = %+v, pending %t, %v", result, pending, err)
	}
	trying := statelessInlineValue(t, events)
	key := trying.info.Key
	requireTransactionIndexEvent(t, trying, key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	endpointQuiet(t, events)
	in.Release()
	clear(extra)
	clear(name)
	clear(value)
	clear(sourceWire)

	call := endpointAwait(t, location)
	if call.target.Host != advertised.Addr().String() || call.target.Port != advertised.Port() {
		t.Fatalf("deferred stateful response location = %+v; want %v", call.target, advertised)
	}
	call.complete([]LocationCandidate{{Name: advertised.Addr().String(), Address: advertised, Transport: TransportUDP}}, nil)
	wire, response := statefulResponseTestRead(t, e, destination, tr, callID, 200, reason, []byte{'x', 0, 'y'})
	_, row, found := response.FindHeaderByName([]byte("X-Stateful-Copied"), nil, 0)
	if !found || string(row.Value()) != "before location" {
		t.Fatalf("deferred wire lost the borrowed header: %q", wire)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
	requireEndpointUDPQuiet(t, origin)
}

func TestRespondStatefulReportsAcceptedTransmitFailure(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	rejected := errors.New("stateful response rejected by transmit hook")
	registerEndpointDispatchTest(t, e, Module{
		Name: "reject-stateful-final",
		TransmitResponse: func(view *SendContext) error {
			if view.Message().StatusCode() == 200 {
				return rejected
			}
			return nil
		},
	})
	request := statefulResponseTestRequest(udpEndpointTestAddr(peer).String(), "z9hG4bK-hook-veto", "stateful-hook-veto@example.test", true)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	observed := make(chan statefulResponseScopeObservation, 8)
	options := StatefulResponseOptions{
		OnEvent: func(tx *Transaction, event TransactionEvent) {
			event.Receive = nil
			observed <- statefulResponseScopeObservation{
				identity: fmt.Sprintf("%p", tx), index: transactionIndexEvent{event: event, info: tx.Info()},
			}
		},
		WithTransaction: func(tx *Transaction) {
			observed <- statefulResponseScopeObservation{
				identity: fmt.Sprintf("%p", tx), index: transactionIndexEvent{info: tx.Info()}, scoped: true,
			}
		},
	}
	result, pending, err := e.RespondStateful(t.Context(), in, 200, "", nil, nil, options)
	if err != nil || pending || result.Count != 0 || !errors.Is(result.Err, rejected) {
		t.Fatalf("admitted response with transmit failure = %+v, pending %t, %v", result, pending, err)
	}
	trying, failure, scoped := statelessInlineValue(t, observed), statelessInlineValue(t, observed), statelessInlineValue(t, observed)
	key := trying.index.info.Key
	requireTransactionIndexEvent(t, trying.index, key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	requireTransactionIndexEvent(t, failure.index, key, TransactionTransportFailure, TransactionTrying, TransactionTrying, 0)
	if !errors.Is(failure.index.event.Err, rejected) || !scoped.scoped || scoped.identity != trying.identity ||
		scoped.identity != failure.identity || scoped.index.info.State != TransactionTrying || scoped.index.info.Key != key {
		t.Fatalf("transmit-failure observations = %+v, %+v, %+v", trying, failure, scoped)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, observed)
}

func TestRespondStatefulKeepsScopedHandleLiveThroughTimerJ(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{TD: 180 * time.Millisecond})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const callID = "stateful-scoped-cleanup@example.test"
	request := statefulResponseTestRequest(udpEndpointTestAddr(peer).String(), "z9hG4bK-scoped-j", callID, true)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	events := make(chan transactionIndexEvent, 8)
	finalized := make(chan struct{}, 1)
	scope := make(chan TransactionInfo, 1)
	after := make(chan TransactionInfo, 1)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	type outcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	sent := make(chan outcome, 1)
	options := StatefulResponseOptions{
		OnEvent: transactionIndexOwner(events),
		WithTransaction: func(tx *Transaction) {
			_, _ = tx.record.resource.AddCleanup(func() { finalized <- struct{}{} })
			scope <- tx.Info()
			<-release
			hold := tx.Retain()
			after <- hold.Info()
			if hold != nil {
				hold.Release()
			}
		},
	}
	go func() {
		result, pending, err := e.RespondStateful(t.Context(), in, 200, "", nil, nil, options)
		sent <- outcome{result, pending, err}
		close(sent)
	}()
	done := false
	t.Cleanup(func() {
		resume()
		if !done {
			endpointAwait(t, sent)
		}
	})
	borrowed := endpointAwait(t, scope)
	key := borrowed.Key
	if borrowed.State != TransactionCompleted {
		t.Fatalf("borrow at callback entry = %+v; want Completed", borrowed)
	}
	original, _ := statefulResponseTestRead(t, e, peer, tr, callID, 200, "OK", nil)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 200)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 200)
	requireTransactionIndexMiss(t, e, key)
	endpointQuiet(t, finalized)
	endpointQuiet(t, sent)
	resume()
	if retained := endpointAwait(t, after); retained.Key != key || retained.State != TransactionDestroyed || retained.StatusCode != 200 {
		t.Fatalf("retaining from the live callback after Timer J = %+v; want the same Destroyed transaction", retained)
	}
	got := endpointAwait(t, sent)
	done = true
	if got.err != nil || got.pending {
		t.Fatalf("stateful response after scoped callback = %+v", got)
	}
	requireStatelessPositiveCount(t, got.result, original)
	endpointAwait(t, finalized)
}

type statefulResponseParentGate struct {
	context.Context
	entered atomic.Bool
	reached chan struct{}
	resume  <-chan struct{}
}

func (g *statefulResponseParentGate) Done() <-chan struct{} {
	if g.entered.CompareAndSwap(false, true) {
		close(g.reached)
		<-g.resume
	}
	return g.Context.Done()
}

func TestRespondStatefulReservesFinalBeforePublishingResponseRoute(t *testing.T) {
	e, incoming := nonInviteServerTestEndpoint(t, TransactionTimers{})
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	gate := &statefulResponseParentGate{
		Context: e.statelessContext,
		reached: make(chan struct{}),
		resume:  release,
	}
	e.statelessContext = gate
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const callID = "stateful-reserved-final@example.test"
	request := statefulResponseTestRequest(udpEndpointTestAddr(peer).String(), "z9hG4bK-reserved-final", callID, true)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	in := statefulResponseTestReceive(t, incoming)
	key, err := in.TransactionKey(TransactionServer, preparationMethod(t, []byte("OPTIONS")))
	if err != nil {
		t.Fatal(err)
	}
	alternate := nonInviteServerTestResponse(t, e, in, 486, "Competing direct response")
	original := alternate.Message()
	events := make(chan transactionIndexEvent, 8)
	type outcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	sent := make(chan outcome, 1)
	go func() {
		defer close(sent)
		result, pending, err := e.RespondStateful(t.Context(), in, 200, "Reserved composite final", nil, nil, StatefulResponseOptions{
			OnEvent: transactionIndexOwner(events),
		})
		sent <- outcome{result, pending, err}
	}()
	done := false
	t.Cleanup(func() {
		resume()
		if !done {
			endpointAwait(t, sent)
		}
	})
	// Creating the owned send context calls the parent after the route has
	// been published and before the composite send starts.
	endpointAwait(t, gate.reached)
	tx := e.FindTransaction(key)
	if tx == nil {
		t.Fatal("composite transaction was not published before creating its send context")
	}
	defer tx.Release()
	e.mu.Lock()
	ready := tx.record.server.ready
	e.mu.Unlock()
	if !ready || tx.Info().State != TransactionTrying {
		t.Fatalf("expected a registered Trying transaction with a captured route, got %+v ready=%t", tx.Info(), ready)
	}
	result, pending, err := tx.SendResponse(t.Context(), alternate)
	if !errors.Is(err, ErrTransactionState) || pending || result != (TransportSendResult{}) || alternate.Message() != original {
		t.Fatalf("overlapping direct response = %+v, pending %t, %v, owns message %t", result, pending, err, alternate.Message() == original)
	}
	endpointQuiet(t, sent)
	resume()
	out := endpointAwait(t, sent)
	done = true
	if out.err != nil || out.pending {
		t.Fatalf("reserved composite response = %+v", out)
	}
	wire, _ := statefulResponseTestRead(t, e, peer, tr, callID, 200, "Reserved composite final", nil)
	requireStatelessPositiveCount(t, out.result, wire)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, events)
}
