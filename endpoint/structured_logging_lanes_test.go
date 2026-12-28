package endpoint

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

type blockedLocationLogSink struct {
	loggingTestSink
	entered chan loggingTestRecord
	release chan struct{}
}

func (s *blockedLocationLogSink) Log(level LogLevel, message string, fields ...LogField) {
	record := loggingTestRecord{level, message, fields}
	if loggingOperation("routing", "locate")(record) && message == "SIP location completed" {
		s.entered <- loggingTestRecord{level, message, append([]LogField(nil), fields...)}
		<-s.release
	}
	s.loggingTestSink.Log(level, message, fields...)
}

func TestStructuredLoggingStatefulLocationKeepsTraceAndReleasesTransactionLane(t *testing.T) {
	sink := &blockedLocationLogSink{
		entered: make(chan loggingTestRecord, 1),
		release: make(chan struct{}),
	}
	e := newEndpointTest(t, Config{
		EnableTransactions: true,
		Logging:            LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(func() {
		unblock()
		_ = e.Close()
	})
	defer unblock()
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	locate := make(chan func([]LocationCandidate, error), 1)
	if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		locate <- complete
	}); err != nil {
		t.Fatal(err)
	}
	child := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	next := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "00", Valid: true}
	var trace atomic.Pointer[LogTraceContext]
	trace.Store(&child)
	ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, &trace)
	out := statelessRequestFixture(t, e, "sip:lane-fixture.invalid;transport=udp", nil)
	tx, err := e.SendStatefulRequest(ctx, out, StatefulRequestOptions{
		StatelessOptions: StatelessOptions{Transport: transport}, ReturnTransaction: true,
	}, nil)
	if err != nil || tx == nil {
		t.Fatalf("admit pending stateful lookup = %v, %v", tx, err)
	}
	t.Cleanup(tx.Release)
	finish := endpointAwait(t, locate)
	trace.Store(&next)
	delivered := make(chan struct{})
	go func() {
		finish([]LocationCandidate{{Address: udpEndpointTestAddr(peer), Transport: TransportUDP}}, nil)
		close(delivered)
	}()
	defer func() {
		unblock()
		endpointAwait(t, delivered)
	}()
	record := endpointAwait(t, sink.entered)
	requireLoggingTrace(t, record, child)
	terminated := make(chan error, 1)
	terminationDone := make(chan struct{})
	go func() {
		defer close(terminationDone)
		terminated <- tx.Terminate(503)
	}()
	defer func() {
		unblock()
		endpointAwait(t, terminationDone)
	}()
	if err := endpointAwait(t, terminated); err != nil {
		t.Fatalf("terminate transaction while its diagnostic writer is blocked: %v", err)
	}
	if got := tx.Info().State; got != TransactionDestroyed {
		t.Fatalf("transaction state after termination = %v", got)
	}
}

func TestStructuredLoggingStatelessLocationCapacityHasOneDiagnosticOwner(t *testing.T) {
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	e := newEndpointTest(t, Config{
		Limits:  EndpointLimits{LocationRequests: 1},
		Logging: LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	t.Cleanup(func() { _ = e.Close() })
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	locate := make(chan func([]LocationCandidate, error), 2)
	if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		locate <- complete
	}); err != nil {
		t.Fatal(err)
	}
	first := statelessRequestFixture(t, e, "sip:hold-fixture.invalid;transport=udp", nil)
	firstResult := make(chan StatelessResult, 1)
	if _, pending, err := e.SendRequest(t.Context(), first, StatelessOptions{Transport: transport},
		func(_ *SendContext, result StatelessResult) bool { firstResult <- result; return false }); err != nil || !pending {
		t.Fatalf("first lookup should occupy the only slot: pending = %t, %v", pending, err)
	}
	finish := endpointAwait(t, locate)
	second := statelessRequestFixture(t, e, "sip:capacity-fixture.invalid;transport=udp", nil)
	secondResult := make(chan StatelessResult, 1)
	_, _, err := e.SendRequest(t.Context(), second, StatelessOptions{Transport: transport},
		func(_ *SendContext, result StatelessResult) bool { secondResult <- result; return false })
	if err != nil {
		t.Fatal(err)
	}
	if result := endpointAwait(t, secondResult); !errors.Is(result.Err, ErrEndpointCapacity) {
		t.Fatalf("second lookup result = %+v, want location admission capacity failure", result)
	}
	finish([]LocationCandidate{{Address: udpEndpointTestAddr(peer), Transport: TransportUDP}}, nil)
	if result := endpointAwait(t, firstResult); result.Err != nil || result.Count == 0 {
		t.Fatalf("first lookup failed to continue independently: %+v", result)
	}
	records := sink.snapshot()
	var elevated []loggingTestRecord
	for _, record := range records {
		if record.level >= LogWarn {
			elevated = append(elevated, record)
		}
	}
	if len(elevated) != 1 || elevated[0].level != LogWarn ||
		!loggingOperation("stateless", "complete")(elevated[0]) || elevated[0].text("error") == "" {
		t.Fatalf("location capacity failure produced %+v, want one categorized stateless Warning", elevated)
	}
}

func TestStructuredLoggingNativeCancelUsesItsOwnSpan(t *testing.T) {
	e, sink := newLoggingIntegrationEndpoint(t, "logging-native-cancel")
	peer := newInviteClientTestPeer(t, e, false)
	invite := newInviteClientTestTransaction(t, e, "logging-native-cancel")
	parent := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "01", Valid: true}
	child := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	inviteCtx := context.WithValue(t.Context(), loggingTestTraceKey{}, parent)
	cancelCtx := context.WithValue(inviteCtx, loggingTestTraceKey{}, child)
	result, pending, err := invite.tx.SendInvite(inviteCtx, invite.out, peer.transport, peer.address, invite.options)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send local INVITE = %+v, %t, %v", result, pending, err)
	}
	request, err := sip.Parse(peer.read())
	if err != nil {
		t.Fatal(err)
	}
	invite.requireState(t, endpointAwait(t, invite.events), TransactionTransmit, TransactionNull, TransactionCalling, 0)
	const tag = "logging-cancel-target"
	inviteClientTestReply(t, peer, request, 180, tag)
	invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, tag)
	out := inviteCancelPrepared(t, invite.tx)
	defer releaseUnsentDialogUsageDraft(out)
	events := make(chan TransactionEvent, 8)
	cancel, err := invite.tx.StartCancel(cancelCtx, out, TransactionClientOptions{}, func(_ *Transaction, event TransactionEvent) {
		events <- event
	})
	if err != nil || cancel == nil {
		t.Fatalf("send local CANCEL = %v, %v", cancel, err)
	}
	defer cancel.Release()
	cancelWire, err := sip.Parse(peer.read())
	if err != nil || cancelWire.Method().Kind() != sip.MethodCancel {
		t.Fatalf("wire CANCEL = %v, %v", cancelWire, err)
	}
	if event := endpointAwait(t, events); event.Kind != TransactionTransmit {
		t.Fatalf("first CANCEL event = %+v", event)
	}
	inviteClientTestReply(t, peer, cancelWire, 200, tag)
	if event := endpointAwait(t, events); event.Kind != TransactionReceive || event.StatusCode != 200 {
		t.Fatalf("CANCEL final event = %+v", event)
	}
	inviteLog := sink.await(t, "parent INVITE transmission trace", func(record loggingTestRecord) bool {
		return record.text("component") == "transaction" && record.text("method") == "INVITE" &&
			record.text("operation") == "transition"
	})
	requireLoggingTrace(t, inviteLog, parent)
	cancelLog := sink.await(t, "CANCEL final outcome trace", func(record loggingTestRecord) bool {
		return loggingOperation("transaction", "complete")(record) && record.text("method") == "CANCEL" &&
			record.message == "SIP transaction completed"
	})
	requireLoggingTrace(t, cancelLog, child)
}

type loggingApplicationErrorProbe struct {
	errorCalls  atomic.Int32
	isCalls     atomic.Int32
	asCalls     atomic.Int32
	unwrapCalls atomic.Int32
}

const loggingApplicationErrorCanary = "logging-opaque-application-error-canary"

func (e *loggingApplicationErrorProbe) Error() string {
	e.errorCalls.Add(1)
	return loggingApplicationErrorCanary
}

func (e *loggingApplicationErrorProbe) Is(error) bool {
	e.isCalls.Add(1)
	return false
}

func (e *loggingApplicationErrorProbe) As(any) bool {
	e.asCalls.Add(1)
	return false
}

func (e *loggingApplicationErrorProbe) Unwrap() error {
	e.unwrapCalls.Add(1)
	return nil
}

func TestStructuredLoggingOpaqueApplicationErrorsAreNeverTraversed(t *testing.T) {
	e, sink := newLoggingIntegrationEndpoint(t, "logging-opaque-error")
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	addr := udpEndpointTestAddr(peer)
	probe := new(loggingApplicationErrorProbe)
	registerEndpointDispatchTest(t, e, Module{
		Name: "logging-opaque-application-rejection", TransmitRequest: func(*SendContext) error { return probe },
	})

	// Inspect stable categories and the original error pointer before invoking
	// any format or wrapping helper on the intentionally opaque error.
	out := statelessRequestFixture(t, e, "sip:"+addr.String()+";transport=udp", nil)
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: transport}, nil)
	stateless, statelessOK := result.Err.(*EndpointError)                //nolint:errorlint // Check the outer wrapper without invoking error hooks.
	if err != nil || pending || !statelessOK || stateless.Err != probe { //nolint:errorlint // The wrapper must retain the original application error.
		t.Fatal("local stateless failure did not preserve the application error")
	}
	stateful := make(chan TransactionEvent, 1)
	out = statelessRequestFixture(t, e, "sip:"+addr.String()+";transport=udp", nil)
	tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{StatelessOptions: StatelessOptions{Transport: transport}},
		func(_ *Transaction, event TransactionEvent) { stateful <- event })
	if err != nil || tx != nil {
		t.Fatal("stateful send did not admit its terminal local failure")
	}
	event := endpointAwait(t, stateful)
	cause, ok := event.Err.(*EndpointError)                                     //nolint:errorlint // Check the outer wrapper without invoking error hooks.
	if event.Kind != TransactionTransportFailure || !ok || cause.Err != probe { //nolint:errorlint // The wrapper must retain the original application error.
		t.Fatal("local stateful failure did not preserve the application error")
	}
	for _, spec := range [][2]string{{"stateless", "stateless send failed"}, {"transaction", "SIP transaction failed"}} {
		record := sink.await(t, spec[1], func(record loggingTestRecord) bool {
			return loggingOperation(spec[0], "complete")(record) && record.message == spec[1]
		})
		if record.level != LogError || record.text("error") != "local_failure" {
			t.Errorf("%s emitted unexpected severity or category: %+v", spec[0], record)
		}
	}
	if errorCalls, isCalls, asCalls, unwrapCalls := probe.errorCalls.Load(), probe.isCalls.Load(), probe.asCalls.Load(), probe.unwrapCalls.Load(); errorCalls+isCalls+asCalls+unwrapCalls != 0 {
		t.Fatalf("caller error methods invoked during settlement: Error=%d Is=%d As=%d Unwrap=%d",
			errorCalls, isCalls, asCalls, unwrapCalls)
	}
	requireLogExcludesCanaries(t, sink.snapshot(), loggingApplicationErrorCanary)
}
