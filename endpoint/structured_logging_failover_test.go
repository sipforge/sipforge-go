package endpoint

import (
	"context"
	"errors"
	"github.com/sipforge/sipforge-go/internal/logging"
	"io"
	"sync"
	"testing"
	"time"
)

type blockingFailoverLogSink struct {
	loggingTestSink
	entered chan struct{}
	release chan struct{}
}

func (s *blockingFailoverLogSink) Log(level LogLevel, message string, fields ...LogField) {
	record := loggingTestRecord{level, message, fields}
	if status, ok := record.integer("status_code"); ok && status == 503 && loggingOperation("transaction", "complete")(record) {
		close(s.entered)
		<-s.release
	}
	s.loggingTestSink.Log(level, message, fields...)
}

func TestStructuredLoggingFailoverSettlesAlternateBeforeFirstDiagnostic(t *testing.T) {
	sink := &blockingFailoverLogSink{entered: make(chan struct{}), release: make(chan struct{})}
	e := newEndpointTest(t, Config{
		EnableTransactions: true,
		TransactionTimers:  TransactionTimers{T1: time.Second, T2: 2 * time.Second, T4: 10 * time.Second, TD: 3 * time.Second},
		Limits:             EndpointLimits{PendingTimers: 1, TimerWorkers: 1},
		Logging:            LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(func() {
		unblock()
		_ = e.Close()
	})
	defer unblock()
	f := statefulRequestFixture{
		endpoint: e, transport: startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{}),
		first: udpEndpointTestSocket(t, "udp4", udpEndpointTestBind), next: udpEndpointTestSocket(t, "udp4", udpEndpointTestBind),
	}
	targets := f.installCandidates(t, f.first, f.next)
	body := []byte{'k', 0}
	out := statelessRequestFixture(t, e, statefulTestURI, body)
	results := make(chan statefulRequestOutcome, 1)
	tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, "logging-failover", nil))
	if err != nil || tx != nil || out.Message() != nil {
		t.Fatalf("admit stateful request: %v, %v", tx, err)
	}
	endpointAwait(t, targets)
	first := f.readRequest(t, f.first, body)
	f.sendResponse(t, f.first, first.wire, 503)
	second := f.readRequest(t, f.next, body)
	if second.branch == first.branch {
		t.Fatal("alternate reused the original transaction")
	}
	endpointAwait(t, sink.entered)
	got := endpointAwait(t, results)
	if event := got.observed.event; event.Kind != TransactionProtocolTimer || !errors.Is(event.Err, ErrEndpointCapacity) {
		t.Fatalf("alternate result while first writer remains blocked: %+v", event)
	}
}

func TestStructuredLoggingKnownJoinKeepsCapacityAndCancellation(t *testing.T) {
	probe := new(loggingApplicationErrorProbe)
	for _, entry := range []struct {
		primary error
		want    string
	}{{ErrEndpointCapacity, "capacity"}, {context.Canceled, "canceled"}, {context.DeadlineExceeded, "timeout"}} {
		err := &logging.OwnedError{Primary: entry.primary, Secondary: probe}
		if got := diagnosticErrorCategory(err); got != entry.want || !errors.Is(err, entry.primary) || err.Unwrap()[1] != probe { //nolint:errorlint // Check the original secondary cause without invoking its hooks.
			t.Fatalf("diagnostic category = %q, want %q and both original causes", got, entry.want)
		}
	}
	if probe.errorCalls.Load()+probe.isCalls.Load()+probe.asCalls.Load()+probe.unwrapCalls.Load() != 0 {
		t.Fatal("classifying a known joined error inspected its application cause")
	}
}
