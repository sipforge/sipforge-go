package logging_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestStructuredLoggingDeferredUDPAndProtocolOutcomeKeepSecretsPrivate(t *testing.T) {
	client, clientLogs := newLoggingIntegrationEndpoint(t, "logging-udp-client")
	server, serverLogs := newLoggingIntegrationEndpoint(t, "logging-udp-server")
	clientTransport := startLoggingUDP(t, client)
	serverTransport := startLoggingUDP(t, server)
	defer clientTransport.Release()
	defer serverTransport.Release()
	peer := serverTransport.LocalAddr()

	type incoming struct {
		wire []byte
		err  error
	}
	requests := make(chan incoming, 4)
	registerLoggingModule(t, server, sipforge.Module{Name: "logging-wire-test-receiver", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		wire := bytes.Clone(in.FrameBytes())
		result, _, err := server.RespondStateful(context.Background(), in, 486, "Busy Here", nil, nil, sipforge.StatefulResponseOptions{})
		requests <- incoming{wire, errors.Join(err, result.Err)}
		return true
	}})

	const (
		user      = "logging-uri-user-canary"
		auth      = "logging-auth-secret-canary"
		proxyAuth = "logging-proxy-auth-canary"
		body      = "logging-message-body-canary"
		tag       = "logging-dialog-tag-canary"
		call      = "logging-call-id-canary"
		veto      = "logging-application-error-canary"
	)
	makeRequest := func(host, suffix string) *sipforge.SendContext {
		t.Helper()
		method, err := sip.NewMethod([]byte("OPTIONS"))
		if err != nil {
			t.Fatal(err)
		}
		out, err := client.NewRequest(sipforge.RequestSpec{
			Method: method, TargetText: []byte("sip:" + user + "@" + host + ";transport=udp"),
			FromText:   []byte("<sip:sender@example.test>;tag=" + tag),
			ToText:     []byte("<sip:recipient@example.test>"),
			CallIDText: []byte(call + "-" + suffix + "@example.test"),
			TextBody:   []byte(body),
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if out.Message() != nil {
				out.Release()
			}
		})
		for _, header := range [][2]string{{"Authorization", auth}, {"Proxy-Authorization", proxyAuth}} {
			row, err := sip.NewGenericHeader([]byte(header[0]), []byte("Bearer "+header[1]))
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Message().AppendHeader(row); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	locate := make(chan func([]sipforge.LocationCandidate, error), 1)
	if err := client.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		locate <- complete
	}); err != nil {
		t.Fatal(err)
	}

	childTrace := sipforge.LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "01", Valid: true}
	nextTrace := sipforge.LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "00", Valid: true}
	var current atomic.Pointer[sipforge.LogTraceContext]
	current.Store(&childTrace)
	ctx := context.WithValue(t.Context(), loggingTestTraceKey{}, &current)
	out := makeRequest("logging-relative-peer.invalid", "stateless")
	results := make(chan sipforge.StatelessResult, 1)
	_, pending, err := client.SendRequest(ctx, out, sipforge.StatelessOptions{Transport: clientTransport},
		func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
			results <- result
			return false
		})
	if err != nil || !pending {
		t.Fatalf("deferred UDP admission pending=%t, err=%v", pending, err)
	}
	finish := awaitLoggingEvent(t, locate)
	current.Store(&nextTrace)
	finish([]sipforge.LocationCandidate{{Address: peer, Transport: transport.UDP}}, nil)
	sent := awaitLoggingEvent(t, results)
	if sent.Err != nil || sent.Count <= 0 {
		t.Fatalf("stateless send result = %+v", sent)
	}
	got := awaitLoggingEvent(t, requests)
	if got.err != nil {
		t.Fatal(got.err)
	}
	for _, canary := range []string{user, auth, proxyAuth, body, tag, call} {
		if !bytes.Contains(got.wire, []byte(canary)) {
			t.Errorf("canary %q absent from genuine UDP frame", canary)
		}
	}
	wire, err := sip.Parse(got.wire)
	if err != nil {
		t.Fatal(err)
	}
	_, row, found := wire.FindHeaderByType(sip.HeaderVia, 0)
	via, typed := row.Via()
	if !found || !typed {
		t.Fatal("UDP wire had no Via")
	}
	branch, found := via.Branch()
	if !found || len(branch) == 0 {
		t.Fatal("UDP wire had no Via branch")
	}
	clientLogs.await(t, "UDP listener lifecycle", func(record loggingTestRecord) bool {
		return record.level == sipforge.LogInfo && loggingOperation("transport", "start")(record) && record.text("transport") == "UDP"
	})
	clientLogs.await(t, "SIP route preparation", func(record loggingTestRecord) bool {
		return record.level == sipforge.LogDebug && loggingOperation("routing", "prepare")(record) && record.text("transport") == "UDP"
	})
	located := clientLogs.await(t, "location completion", loggingOperation("routing", "locate"))
	if candidates, ok := located.integer("candidates"); located.level != sipforge.LogDebug || !ok || candidates != 1 {
		t.Fatalf("location report = %+v, want one candidate", located)
	}
	completed := clientLogs.await(t, "stateless completion", func(record loggingTestRecord) bool {
		return loggingOperation("stateless", "complete")(record) && record.message == "stateless send completed"
	})
	requireLoggingTrace(t, completed, childTrace)
	if count, ok := completed.integer("bytes"); completed.level != sipforge.LogDebug || !ok || count != int64(sent.Count) {
		t.Fatalf("stateless report = %+v, want %d bytes", completed, sent.Count)
	}
	if err := client.SetLocationProvider(nil); err != nil {
		t.Fatal(err)
	}
	status := make(chan int, 1)
	tx, err := client.SendStatefulRequest(t.Context(), makeRequest(peer.String(), "stateful"),
		sipforge.StatefulRequestOptions{StatelessOptions: sipforge.StatelessOptions{Transport: clientTransport}},
		func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionReceive && event.StatusCode >= 200 {
				status <- event.StatusCode
			}
		})
	if tx != nil {
		defer tx.Release()
	}
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitLoggingEvent(t, requests); result.err != nil {
		t.Fatal(result.err)
	}
	if got := awaitLoggingEvent(t, status); got != 486 {
		t.Fatalf("local final status = %d, want 486", got)
	}
	clientLogs.await(t, "transaction outcome at Debug", func(record loggingTestRecord) bool {
		status, ok := record.integer("status_code")
		return record.level == sipforge.LogDebug && loggingOperation("transaction", "complete")(record) &&
			record.message == "SIP transaction completed" && ok && status == 486
	})
	for _, record := range clientLogs.snapshot() {
		if record.level >= sipforge.LogWarn && record.text("component") == "transaction" {
			t.Fatalf("ordinary SIP 486 produced an elevated transaction record %+v", record)
		}
	}

	vetoErr := errors.New(veto)
	registerLoggingModule(t, client, sipforge.Module{Name: "logging-request-veto", TransmitRequest: func(*sipforge.SendContext) error { return vetoErr }})
	result, _, err := client.SendRequest(t.Context(), makeRequest(peer.String(), "veto"), sipforge.StatelessOptions{Transport: clientTransport}, nil)
	if !errors.Is(err, vetoErr) && !errors.Is(result.Err, vetoErr) {
		t.Fatalf("transmit veto returned (%+v, %v)", result, err)
	}
	clientLogs.await(t, "stateless veto diagnostic", func(record loggingTestRecord) bool {
		return loggingOperation("stateless", "complete")(record) && record.message == "stateless send failed"
	})
	failed := make(chan sipforge.TransactionEvent, 1)
	failedTx, err := client.SendStatefulRequest(ctx, makeRequest(peer.String(), "stateful-veto"),
		sipforge.StatefulRequestOptions{StatelessOptions: sipforge.StatelessOptions{Transport: clientTransport}},
		func(_ *sipforge.Transaction, event sipforge.TransactionEvent) { failed <- event })
	if failedTx != nil {
		defer failedTx.Release()
	}
	if err != nil {
		t.Fatal(err)
	}
	if event := awaitLoggingEvent(t, failed); event.Kind != sipforge.TransactionTransportFailure || !errors.Is(event.Err, vetoErr) {
		t.Fatalf("stateful veto outcome = %+v, want the original transport failure", event)
	}
	failure := clientLogs.await(t, "classified stateful veto error", func(record loggingTestRecord) bool {
		return record.level == sipforge.LogError && loggingOperation("transaction", "complete")(record) &&
			record.message == "SIP transaction failed" && record.text("error") != ""
	})
	requireLoggingTrace(t, failure, nextTrace)
	for _, log := range []*loggingTestSink{clientLogs, serverLogs} {
		requireLogExcludesCanaries(t, log.snapshot(), user, auth, proxyAuth, body, tag, call, veto, string(branch))
	}
}

func TestStructuredLoggingLoopLifecycleAndUDPCodecRejection(t *testing.T) {
	e, logs := newLoggingIntegrationEndpoint(t, "logging-codec")
	if _, err := e.StartLoopTransport(nil); err != nil {
		t.Fatal(err)
	}
	logs.await(t, "loop transport lifecycle", func(record loggingTestRecord) bool {
		return record.level == sipforge.LogInfo && loggingOperation("transport", "start")(record) &&
			record.text("transport") == "LOOP-DGRAM"
	})
	listener := startLoggingUDP(t, e)
	defer listener.Release()
	peer := newLoggingUDPPeer(t)
	const bad = "logging-bad-parse-canary"
	if _, err := peer.WriteToUDPAddrPort([]byte("@"+bad+" sip:recipient@example.test SIP/2.0\r\nContent-Length: 0\r\n\r\n"),
		listener.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	logs.await(t, "UDP parser rejection", func(record loggingTestRecord) bool {
		return record.level == sipforge.LogDebug && loggingOperation("sip", "parse")(record) &&
			record.message == "SIP message rejected"
	})
	requireLogExcludesCanaries(t, logs.snapshot(), bad)
}
