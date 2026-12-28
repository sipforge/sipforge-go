package endpoint

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

const statefulTestCallID = "stateless@example.test"
const statefulTestURI = "sip:convenience.example.test;transport=udp"

type statefulRequestFixture struct {
	endpoint    *Endpoint
	transport   *Transport
	first, next *net.UDPConn
	barrier     <-chan string
}

func newStatefulRequestFixture(t *testing.T, timers TransactionTimers) statefulRequestFixture {
	t.Helper()
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: timers})
	t.Cleanup(func() { _ = e.Close() })
	first := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	next := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	barrier := make(chan string, 4)
	registerEndpointDispatchTest(t, e, Module{
		Name: "stateful-request-ingress-barrier", Priority: 10, ReceiveRequest: func(in *ReceiveContext) bool {
			barrier <- transactionIndexCallID(in)
			return true
		},
	})
	return statefulRequestFixture{endpoint: e, transport: tr, first: first, next: next, barrier: barrier}
}

func (f statefulRequestFixture) installCandidates(t *testing.T, ordered ...*net.UDPConn) <-chan RouteTarget {
	t.Helper()
	targets := make(chan RouteTarget, 5)
	candidates := make([]LocationCandidate, 0, len(ordered))
	for i, peer := range ordered {
		candidates = append(candidates, LocationCandidate{
			Name: "loopback-candidate-" + strconv.Itoa(i), Address: udpEndpointTestAddr(peer), Transport: TransportUDP,
		})
	}
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, target RouteTarget, complete func([]LocationCandidate, error)) {
		targets <- target
		complete(candidates, nil)
	}); err != nil {
		t.Fatal(err)
	}
	return targets
}

func (f statefulRequestFixture) sendResponse(t *testing.T, peer *net.UDPConn, request []byte, status int) {
	t.Helper()
	writeEndpointUDPTest(t, peer, f.transport.LocalAddr(), nonInviteClientResponseWire(status, request, statefulTestCallID))
}

func (f statefulRequestFixture) drainIngress(t *testing.T, peer *net.UDPConn) {
	t.Helper()
	const id = "barrier-after-stateful-response"
	writeEndpointUDPTest(t, peer, f.transport.LocalAddr(), transactionIndexRequest(
		"OPTIONS", "z9hG4bK-stateful-barrier", udpEndpointTestAddr(peer).String(), "stateful", "", id, 42))
	if got := endpointAwait(t, f.barrier); got != id {
		t.Fatalf("receive dispatch barrier = %q; want %q", got, id)
	}
}

type statefulWireRequest struct {
	wire    []byte
	message *sip.Message
	branch  string
}

func (f statefulRequestFixture) readRequest(t *testing.T, peer *net.UDPConn, body []byte) statefulWireRequest {
	t.Helper()
	wire, local := readEndpointUDPTest(t, peer)
	if local != f.transport.LocalAddr() {
		t.Fatalf("request packet source = %v; want %v", local, f.transport.LocalAddr())
	}
	if count, err := sip.FrameLength(wire, sip.FramingStream, sip.Limits{}); err != nil || count != len(wire) {
		t.Fatalf("request counted extent = %d bytes; frame length = %d, %v", len(wire), count, err)
	}
	message, err := f.endpoint.Parser().Parse(wire, nil)
	if err != nil || message == nil || !message.IsRequest() {
		t.Fatalf("request wire = %q; parse = %v, %v", wire, message, err)
	}
	if got := preparedCSeq(t, message); got != 37 || string(message.Method().Token()) != "OPTIONS" {
		t.Fatalf("wire identity = %q %d; want OPTIONS 37", message.Method().Token(), got)
	}
	h := preparedHeader(t, message, sip.HeaderCallID)
	id, _ := h.CallID()
	if string(id) != statefulTestCallID || !bytes.Equal(message.Body().Bytes(), body) {
		t.Fatalf("wire Call-ID %q, entity %q; want %q and %q", id, message.Body().Bytes(), statefulTestCallID, body)
	}
	pub := f.transport.PublishedAddr()
	branch := statelessWireVia(t, wire, "UDP", pub.Host, pub.Port, sip.ViaRPortBare)
	return statefulWireRequest{wire: wire, message: message, branch: branch}
}

type statefulRequestOutcome struct {
	token           string
	observed        nonInviteClientObservation
	reportAvailable bool
}

func statefulRequestCallback(outcomes chan<- statefulRequestOutcome, token string, report *PendingTransportReport) TransactionHandler {
	return func(tx *Transaction, event TransactionEvent) {
		got := nonInviteClientCapture(tx, event.Receive)
		got.event = event
		available := report != nil && report.WithTransport(func(*Transport) {})
		outcomes <- statefulRequestOutcome{token: token, observed: got, reportAvailable: available}
	}
}

func requireStatefulReceivedFinal(t *testing.T, got statefulRequestOutcome, token, branch string, status int) {
	t.Helper()
	obs := got.observed
	if got.token != token || got.reportAvailable || obs.event.Kind != TransactionReceive ||
		obs.event.State != TransactionCompleted || obs.event.StatusCode != status || obs.event.Err != nil ||
		obs.info.Branch != branch || obs.info.State != TransactionCompleted || obs.info.StatusCode != status ||
		obs.event.Receive == nil || !obs.associated || obs.status != status || obs.callID != statefulTestCallID {
		t.Fatalf("terminal convenience callback = %+v; want token %q, received status %d, transaction branch %q and cleared report", got, token, status, branch)
	}
}

func requireStatefulReportEmpty(t *testing.T, report *PendingTransportReport) {
	t.Helper()
	if report.WithTransport(func(*Transport) { t.Error("unexpected pending transport callback") }) {
		t.Fatal("pending transport report is unexpectedly active")
	}
}

func TestStatefulRequestOnlyDelayedFinalCompletesAndReportExpires(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: 80 * time.Millisecond, T2: 160 * time.Millisecond, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	targets := f.installCandidates(t, f.first)
	body := []byte{'d', 0, 'f'}
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, body)
	var report PendingTransportReport
	defer report.Release()
	requireStatefulReportEmpty(t, &report)
	results := make(chan statefulRequestOutcome, 4)
	token := "caller-delayed-final-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{PendingTransport: &report}, statefulRequestCallback(results, token, &report))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admit delayed final = tx %v, err %v, request consumed %t", tx, err, out.Message() == nil)
	}
	if got := endpointAwait(t, targets); got.Host != "convenience.example.test" || got.Transport != TransportUDP.Info() {
		t.Fatalf("initial location target = %+v", got)
	}
	first := f.readRequest(t, f.first, body)
	called := false
	if !report.WithTransport(func(tr *Transport) {
		called = true
		if tr.Info() != TransportUDP.Info() || tr.LocalAddr() != f.transport.LocalAddr() {
			t.Errorf("active pending report = %+v %v; want original UDP socket %v", tr.Info(), tr.LocalAddr(), f.transport.LocalAddr())
		}
	}) || !called {
		t.Fatal("active attempt could not be inspected with the pending report")
	}
	f.sendResponse(t, f.first, first.wire, 100)
	f.drainIngress(t, f.first)
	endpointQuiet(t, results)
	replay := f.readRequest(t, f.first, body)
	if !bytes.Equal(replay.wire, first.wire) {
		t.Fatalf("accepted provisional changed retransmitted request: %q and %q", first.wire, replay.wire)
	}
	endpointQuiet(t, results)
	f.sendResponse(t, f.first, first.wire, 200)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, first.branch, 200)
	requireStatefulReportEmpty(t, &report)
	f.sendResponse(t, f.first, first.wire, 200)
	f.drainIngress(t, f.first)
	endpointQuiet(t, results)
	endpointQuiet(t, targets)
}

func TestStatefulRequest503RetriesWithNewBranchAndSameStrictRoute(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: 2 * time.Second, T4: 350 * time.Millisecond, TD: 2 * time.Second,
	})
	targets := f.installCandidates(t, f.first, f.first, f.next)
	const initialURI = "sip:original.example.test"
	const strictRoute = "<sip:strict-next.example.test>;original-scope=field"
	const looseRoute = "<sip:remaining.example.test;lr>"
	body := []byte{'a', 0, 'b', 0}
	out := statelessRequestFixture(t, f.endpoint, initialURI, body)
	for _, field := range []string{strictRoute, looseRoute} {
		if err := out.Message().AppendHeader(preparationHeader(t, "Route", []byte(field))); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan statefulRequestOutcome, 4)
	const token = "failover-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("503 retry admission = tx %v, err %v, request consumed %t", tx, err, out.Message() == nil)
	}
	if target := endpointAwait(t, targets); target.Host != "strict-next.example.test" || target.ReferenceHost != "strict-next.example.test" {
		t.Fatalf("strict next-hop location requested %+v", target)
	}
	first := f.readRequest(t, f.first, body)
	requireRequestRouteShape(t, first.message, "sip:strict-next.example.test", looseRoute, "<"+initialURI+">")
	f.sendResponse(t, f.first, first.wire, 503)
	second := f.readRequest(t, f.next, body)
	requireRequestRouteShape(t, second.message, "sip:strict-next.example.test", looseRoute, "<"+initialURI+">")
	if first.branch == second.branch {
		t.Fatalf("alternate request kept first Via branch %q", first.branch)
	}
	withoutBranch := func(got statefulWireRequest) []byte {
		return bytes.Replace(got.wire, []byte(";branch="+got.branch), []byte(";branch=BRANCH"), 1)
	}
	if !bytes.Equal(withoutBranch(first), withoutBranch(second)) {
		t.Fatalf("retry changed counted request values beyond Via branch: first %q second %q", first.wire, second.wire)
	}
	endpointQuiet(t, results)
	requireEndpointUDPQuiet(t, f.first) // Duplicate candidate must not restart this destination.
	f.sendResponse(t, f.first, first.wire, 503)
	f.drainIngress(t, f.first)
	endpointQuiet(t, results)
	f.sendResponse(t, f.next, second.wire, 200)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, second.branch, 200)
	endpointQuiet(t, targets)
	endpointQuiet(t, results)
}

func TestStatefulRequestFailoverAfterSilenceButNotProvisional(t *testing.T) {
	for _, provisional := range []bool{false, true} {
		t.Run(strconv.FormatBool(provisional), func(t *testing.T) {
			f := newStatefulRequestFixture(t, TransactionTimers{
				T1: time.Second, T2: time.Second, T4: 300 * time.Millisecond, TD: 220 * time.Millisecond,
			})
			targets := f.installCandidates(t, f.first, f.next)
			body := []byte{'s', 0}
			out := statelessRequestFixture(t, f.endpoint, statefulTestURI, body)
			results := make(chan statefulRequestOutcome, 4)
			const token = "timeout-caller"
			tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
			if tx != nil || err != nil || out.Message() != nil {
				t.Fatalf("chain admission = tx %v, err %v, request consumed %t", tx, err, out.Message() == nil)
			}
			first := f.readRequest(t, f.first, body)
			endpointAwait(t, targets)
			if provisional {
				f.sendResponse(t, f.first, first.wire, 100)
				f.drainIngress(t, f.first)
				endpointQuiet(t, results)
				got := endpointAwait(t, results)
				if obs := got.observed; got.token != token || obs.event.Kind != TransactionProtocolTimer ||
					obs.event.Previous != TransactionProceeding || obs.event.State != TransactionTerminated ||
					obs.event.StatusCode != 408 || obs.event.Receive != nil || obs.info.Branch != first.branch {
					t.Fatalf("provisional-only timeout = %+v; want local timer 408 on the first attempt", got)
				}
				requireEndpointUDPQuiet(t, f.next)
			} else {
				second := f.readRequest(t, f.next, body)
				if first.branch == second.branch {
					t.Fatalf("silent attempt and alternate shared branch %q", first.branch)
				}
				endpointQuiet(t, results)
				f.sendResponse(t, f.next, second.wire, 200)
				requireStatefulReceivedFinal(t, endpointAwait(t, results), token, second.branch, 200)
			}
			endpointQuiet(t, targets)
			endpointQuiet(t, results)
		})
	}
}

func TestStatefulRequestSuppressesIneligibleAlternate(t *testing.T) {
	for _, test := range []struct {
		name      string
		retry     bool
		returnTx  bool
		singleUse bool
		final     int
	}{
		{name: "disabled", final: 503},
		{name: "return-owned-transaction", retry: true, returnTx: true, final: 503},
		{name: "other-final", retry: true, final: 486},
		{name: "nonreplayable-body", retry: true, singleUse: true, final: 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newStatefulRequestFixture(t, TransactionTimers{
				T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
			})
			targets := f.installCandidates(t, f.first, f.next)
			body := []byte{'u', 0, 'c'}
			out := statelessRequestFixture(t, f.endpoint, statefulTestURI, body)
			var writerCalls atomic.Int32
			if test.singleUse {
				application, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, sip.ApplicationBody{
					MaxBytes:    len(body),
					HasMaxBytes: true,
					Write: func(dst []byte) (int, error) {
						if writerCalls.Add(1) != 1 {
							return 0, errors.New("application body writer called again")
						}
						if len(dst) < len(body) {
							return 0, io.ErrShortBuffer
						}
						return copy(dst, body), nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				registerEndpointDispatchTest(t, f.endpoint, Module{Name: "stateful-post-hook-single-use-body", TransmitRequest: func(view *SendContext) error {
					return view.Message().SetBody(application)
				}})
			}
			results := make(chan statefulRequestOutcome, 4)
			tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: test.retry, ReturnTransaction: test.returnTx}, statefulRequestCallback(results, test.name, nil))
			if tx != nil {
				defer tx.Release()
			}
			if err != nil || (tx != nil) != test.returnTx || out.Message() != nil {
				t.Fatalf("suppress-retry admission = tx %v, err %v, request consumed %t", tx, err, out.Message() == nil)
			}
			first := f.readRequest(t, f.first, body)
			endpointAwait(t, targets)
			if test.returnTx && (tx.Info().Branch != first.branch || tx.Info().State != TransactionCalling) {
				t.Fatalf("owned client transaction = %+v; want active first attempt", tx.Info())
			}
			f.sendResponse(t, f.first, first.wire, test.final)
			requireStatefulReceivedFinal(t, endpointAwait(t, results), test.name, first.branch, test.final)
			if test.returnTx && (tx.Info().Branch != first.branch || tx.Info().State != TransactionCompleted || tx.Info().StatusCode != test.final) {
				t.Fatalf("retained first transaction after completion = %+v", tx.Info())
			}
			if test.singleUse && writerCalls.Load() != 1 {
				t.Fatalf("one-shot body writer invoked %d times", writerCalls.Load())
			}
			requireEndpointUDPQuiet(t, f.next)
			endpointQuiet(t, targets)
			endpointQuiet(t, results)
		})
	}
}

func TestStatefulRequestDeferredProviderAndOwnedHandle(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(strconv.FormatBool(failure), func(t *testing.T) {
			f := newStatefulRequestFixture(t, TransactionTimers{
				T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
			})
			calls := locationTestDeferred(t, f.endpoint, 1)
			results := make(chan statefulRequestOutcome, 4)
			var report PendingTransportReport
			defer report.Release()
			released := make(chan struct{}, 2)
			body := []byte{'p', 0, 'r'}
			out := statelessRequestFixture(t, f.endpoint, statefulTestURI, body)
			original := out.Message()
			held := out.Retain()
			if held == nil {
				t.Fatal("could not separately retain the prepared request")
			}
			releaseHeld := sync.OnceFunc(held.Release)
			defer releaseHeld()
			if _, ok := out.shared.resource.AddCleanup(func() { released <- struct{}{} }); !ok {
				t.Fatal("could not observe send reference retirement")
			}
			const token = "deferred-provider-token"
			tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{ReturnTransaction: true, PendingTransport: &report}, statefulRequestCallback(results, token, &report))
			if tx != nil {
				defer tx.Release()
			}
			if tx == nil || err != nil || out.Message() != nil {
				t.Fatalf("deferred stateful request admission = tx %v, %v, original consumed %t", tx, err, out.Message() == nil)
			}
			info := tx.Info()
			if info.State != TransactionNull || info.CSeq != 37 || info.Role != TransactionClient {
				t.Fatalf("returned transaction during resolution = %+v; want registered Null client", info)
			}
			requireTransactionIndexHit(t, f.endpoint, info.Key, TransactionNull)
			call := endpointAwait(t, calls)
			requireStatefulReportEmpty(t, &report)
			endpointQuiet(t, results)
			cause := errors.New("application resolver found no destination")
			if failure {
				call.complete(nil, cause)
				got := endpointAwait(t, results)
				if obs := got.observed; got.token != token || got.reportAvailable || obs.info.Key != info.Key ||
					obs.event.Kind != TransactionTransportFailure || obs.event.State != TransactionTerminated ||
					!errors.Is(obs.event.Err, cause) || obs.event.Receive != nil {
					t.Fatalf("accepted resolver error callback = %+v; want the original cause and transaction", got)
				}
				requireEndpointUDPQuiet(t, f.first)
			} else {
				call.complete([]LocationCandidate{{Name: "resolved", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP}}, nil)
				first := f.readRequest(t, f.first, body)
				if first.branch != info.Branch {
					t.Fatalf("resolved attempt used branch %q; pre-resolution owned handle has %q", first.branch, info.Branch)
				}
				f.sendResponse(t, f.first, first.wire, 200)
				requireStatefulReceivedFinal(t, endpointAwait(t, results), token, info.Branch, 200)
			}
			requireStatefulReportEmpty(t, &report)
			if held.Message() != original {
				t.Fatalf("independent retained request changed across terminal result: %p", held.Message())
			}
			endpointQuiet(t, released)
			releaseHeld()
			endpointAwait(t, released)
			endpointQuiet(t, released)
			call.complete(nil, errors.New("duplicate provider completion"))
			endpointQuiet(t, results)
		})
	}
}

func TestStatefulRequestReportReleaseInsideBorrowLeavesRequestActive(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	targets := f.installCandidates(t, f.first)
	var report PendingTransportReport
	defer report.Release()
	requireStatefulReportEmpty(t, &report)
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	results := make(chan statefulRequestOutcome, 4)
	const token = "release-report-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{PendingTransport: &report}, statefulRequestCallback(results, token, &report))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("opted-in request admission = tx %v, %v, request consumed %t", tx, err, out.Message() == nil)
	}
	endpointAwait(t, targets)
	first := f.readRequest(t, f.first, nil)

	type borrowObservation struct {
		before, after  netip.AddrPort
		stillPublished bool
	}
	entered := make(chan netip.AddrPort, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	done := make(chan bool, 1)
	borrowed := make(chan borrowObservation, 1)
	go func() {
		done <- report.WithTransport(func(tr *Transport) {
			firstLocal := tr.LocalAddr()
			entered <- firstLocal
			<-resume
			report.Release()
			report.Release()
			borrowed <- borrowObservation{
				before: firstLocal, after: tr.LocalAddr(),
				stillPublished: report.WithTransport(func(*Transport) {}),
			}
		})
	}()
	if addr := endpointAwait(t, entered); addr != f.transport.LocalAddr() {
		t.Fatalf("first protected borrow identified %v; want %v", addr, f.transport.LocalAddr())
	}
	second := make(chan netip.AddrPort, 1)
	go func() {
		var local netip.AddrPort
		report.WithTransport(func(other *Transport) { local = other.LocalAddr() })
		second <- local
	}()
	if local := endpointAwait(t, second); local != f.transport.LocalAddr() {
		t.Fatalf("overlapping borrow identified %v; want %v", local, f.transport.LocalAddr())
	}
	release()
	if got := endpointAwait(t, borrowed); got.stillPublished || got.before != got.after || got.after != f.transport.LocalAddr() {
		t.Fatalf("report release altered the held callback transport or left it published: %+v", got)
	}
	if !endpointAwait(t, done) {
		t.Fatal("original pending transport inspection lost its accepted borrow")
	}
	requireStatefulReportEmpty(t, &report)
	endpointQuiet(t, results)
	f.sendResponse(t, f.first, first.wire, 200)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, first.branch, 200)
	endpointQuiet(t, results)
}

func TestStatefulRequestRejectsBeforeAdmissionAndReportReuse(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{})
	calls := locationTestDeferred(t, f.endpoint, 3)
	results := make(chan statefulRequestOutcome, 5)
	var report PendingTransportReport
	defer report.Release()
	options := StatefulRequestOptions{PendingTransport: &report}
	tel := statelessRequestFixture(t, f.endpoint, "tel:+12125551212", nil)
	telMessage := tel.Message()
	if tx, err := f.endpoint.SendStatefulRequest(t.Context(), tel, options, statefulRequestCallback(results, "rejected-tel", &report)); tx != nil ||
		!errors.Is(err, ErrMissingRouteSet) || tel.Message() != telMessage {
		t.Fatalf("TEL request rejection = tx %v, %v, original prepared retained %t", tx, err, tel.Message() == telMessage)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, results)
	requireStatefulReportEmpty(t, &report)

	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	if tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, options, statefulRequestCallback(results, "accepted", &report)); tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("first valid opted-in request = tx %v, %v, submitted consumed %t", tx, err, out.Message() == nil)
	}
	call := endpointAwait(t, calls)
	duplicate := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	original := duplicate.Message()
	if tx, err := f.endpoint.SendStatefulRequest(t.Context(), duplicate, options, statefulRequestCallback(results, "rejected-duplicate", &report)); tx != nil ||
		!errors.Is(err, ErrTransactionState) || duplicate.Message() != original {
		t.Fatalf("reused pending transport report = tx %v, %v, caller retains prepared reference %t", tx, err, duplicate.Message() == original)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, results)
	cause := errors.New("stop fixture at the sole accepted resolver call")
	call.complete(nil, cause)
	if got := endpointAwait(t, results); got.token != "accepted" || !errors.Is(got.observed.event.Err, cause) || got.reportAvailable {
		t.Fatalf("terminal result for the sole admitted request = %+v", got)
	}
	endpointQuiet(t, results)
	requireStatefulReportEmpty(t, &report)
}

func TestStartClientTransactionReturnsOwnedHandleAndOrdinaryEvents(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 30 * time.Millisecond, TD: 2 * time.Second,
	})
	calls := locationTestDeferred(t, f.endpoint, 1)
	events := make(chan nonInviteClientObservation, 9)
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	tx, err := f.endpoint.StartClientTransaction(t.Context(), out, nonInviteClientOwner(events))
	if tx != nil {
		defer tx.Release()
	}
	if tx == nil || err != nil || out.Message() != nil || tx.Info().State != TransactionNull {
		t.Fatalf("StartClientTransaction = %v, %v, original consumed %t", tx, err, out.Message() == nil)
	}
	info := tx.Info()
	endpointQuiet(t, events)
	call := endpointAwait(t, calls)
	call.complete([]LocationCandidate{
		{Name: "first", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP},
		{Name: "alternative", Address: udpEndpointTestAddr(f.next), Transport: TransportUDP},
	}, nil)
	first := f.readRequest(t, f.first, nil)
	if first.branch != info.Branch {
		t.Fatalf("facade returned branch %q; wire used %q", info.Branch, first.branch)
	}
	requireNonInviteClientState(t, endpointAwait(t, events), info.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	f.sendResponse(t, f.first, first.wire, 100)
	provisional := endpointAwait(t, events)
	requireNonInviteClientState(t, provisional, info.Key, TransactionReceive, TransactionCalling, TransactionProceeding, 100)
	if !provisional.associated || provisional.event.Receive == nil {
		t.Fatalf("StartClientTransaction provisional lacks associated input: %+v", provisional)
	}
	f.sendResponse(t, f.first, first.wire, 503)
	final := endpointAwait(t, events)
	requireNonInviteClientState(t, final, info.Key, TransactionReceive, TransactionProceeding, TransactionCompleted, 503)
	if !final.associated || final.event.Receive == nil {
		t.Fatalf("StartClientTransaction final lacks associated input: %+v", final)
	}
	requireNonInviteClientState(t, endpointAwait(t, events), info.Key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 503)
	requireNonInviteClientState(t, endpointAwait(t, events), info.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 503)
	if got := tx.Info(); got.Key != info.Key || got.State != TransactionDestroyed || got.StatusCode != 503 {
		t.Fatalf("owned client transaction after completion = %+v", got)
	}
	requireTransactionIndexMiss(t, f.endpoint, info.Key)
	requireEndpointUDPQuiet(t, f.next)
	endpointQuiet(t, events)
}

func TestStatefulRequestPreservesReceived503WhenAlternateIsUnavailable(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		complete([]LocationCandidate{
			{Name: "first", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP},
			{Name: "unavailable-alternate", Address: netip.AddrPortFrom(netip.IPv6Loopback(), 5070), Transport: TransportUDP6},
		}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	results := make(chan statefulRequestOutcome, 4)
	const token = "preserve-503-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admission with unavailable alternate = %v, %v, request consumed %t", tx, err, out.Message() == nil)
	}
	first := f.readRequest(t, f.first, nil)
	f.sendResponse(t, f.first, first.wire, 503)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, first.branch, 503)
	endpointQuiet(t, results)
	requireEndpointUDPQuiet(t, f.first)
}

func TestStatefulRequestCancellationBeforeDeferredLocationAnswer(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{})
	calls := locationTestDeferred(t, f.endpoint, 1)
	results := make(chan statefulRequestOutcome, 3)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	const token = "stateful-cancel-token"
	tx, err := f.endpoint.SendStatefulRequest(ctx, out, StatefulRequestOptions{ReturnTransaction: true}, statefulRequestCallback(results, token, nil))
	if tx != nil {
		defer tx.Release()
	}
	if tx == nil || err != nil || out.Message() != nil {
		t.Fatalf("deferred cancellation fixture admission = %v, %v, request consumed %t", tx, err, out.Message() == nil)
	}
	info := tx.Info()
	call := endpointAwait(t, calls)
	cause := errors.New("caller canceled stateful request before deferred location answer")
	cancel(cause)
	call.complete([]LocationCandidate{{Name: "too-late", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP}}, nil)
	got := endpointAwait(t, results)
	if obs := got.observed; got.token != token || obs.info.Key != info.Key || obs.event.Kind == TransactionReceive ||
		obs.event.Receive != nil || !errors.Is(obs.event.Err, cause) {
		t.Fatalf("stateful cancellation outcome = %+v, error %v; want local completion for original transaction with %v", got, obs.event.Err, cause)
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, results)
}

func TestStatefulRequestDeferredLocationIgnoresAnswerAfterTermination(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{})
	calls := locationTestDeferred(t, f.endpoint, 1)
	results := make(chan statefulRequestOutcome, 3)
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, nil)
	const token = "terminate-deferred-stateful"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{ReturnTransaction: true}, statefulRequestCallback(results, token, nil))
	if tx != nil {
		defer tx.Release()
	}
	if tx == nil || err != nil || out.Message() != nil {
		t.Fatalf("deferred termination fixture admission = %v, %v, request consumed %t", tx, err, out.Message() == nil)
	}
	info := tx.Info()
	call := endpointAwait(t, calls)
	if info.State != TransactionNull || call.ctx.Err() != nil {
		t.Fatalf("deferred transaction and provider before termination = %+v, %v", info, call.ctx.Err())
	}
	peer := udpEndpointTestAddr(f.first)
	direct := statelessRequestFixture(t, f.endpoint, "sip:"+peer.String(), []byte{'d', 0})
	original := direct.Message()
	if result, pending, err := tx.SendRequest(t.Context(), direct, f.transport, peer, TransactionClientOptions{}); !errors.Is(err, ErrTransactionState) ||
		pending || result != (TransportSendResult{}) || direct.Message() != original || tx.Info().State != TransactionNull {
		t.Errorf("direct attempt on composed Null transaction = %+v, pending %t, %v; direct prepared reference retained %t, state %v",
			result, pending, err, direct.Message() == original, tx.Info().State)
		requireEndpointUDPQuiet(t, f.first)
		t.FailNow()
	}
	endpointQuiet(t, results)
	if err := tx.Terminate(487); err != nil {
		t.Fatal(err)
	}
	got := statelessInlineValue(t, results)
	if obs := got.observed; got.token != token || obs.info.Key != info.Key || obs.event.Kind != TransactionLocalTermination ||
		obs.event.Previous != TransactionNull || obs.event.State != TransactionTerminated || obs.event.StatusCode != 487 ||
		obs.event.Receive != nil || obs.event.Err != nil {
		t.Fatalf("deferred explicit termination outcome = %+v; want one Null to Terminated local 487", got)
	}
	endpointAwait(t, call.ctx.Done())
	call.complete([]LocationCandidate{{Name: "too-late", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP}}, nil)
	requireTransactionIndexMiss(t, f.endpoint, info.Key)
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, results)
}

func TestStatefulRequestSkipsUnavailableFirstTransport(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		complete([]LocationCandidate{
			{Name: "unavailable-first", Address: netip.AddrPortFrom(netip.IPv6Loopback(), 5070), Transport: TransportUDP6},
			{Name: "first-usable-alternate", Address: udpEndpointTestAddr(f.first), Transport: TransportUDP},
			{Name: "second-usable-alternate", Address: udpEndpointTestAddr(f.next), Transport: TransportUDP},
		}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, []byte{'a', 0})
	results := make(chan statefulRequestOutcome, 3)
	const token = "local-failure-alternate-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admission after unavailable initial transport = %v, %v, request consumed %t", tx, err, out.Message() == nil)
	}
	replacement := f.readRequest(t, f.first, []byte{'a', 0})
	endpointQuiet(t, results)
	f.sendResponse(t, f.first, replacement.wire, 200)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, replacement.branch, 200)
	requireEndpointUDPQuiet(t, f.next)
	endpointQuiet(t, results)
}

func TestStatefulRequestInitialTransmitVetoStopsFailover(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	targets := f.installCandidates(t, f.first, f.next)
	veto := errors.New("application vetoed the initial stateful request")
	var calls atomic.Int32
	destinations := make(chan netip.AddrPort, 3)
	registerEndpointDispatchTest(t, f.endpoint, Module{Name: "stateful-initial-veto", TransmitRequest: func(view *SendContext) error {
		peer, _ := view.Destination()
		destinations <- peer
		if calls.Add(1) == 1 {
			return veto
		}
		return nil
	}})
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, []byte{'v', 0})
	results := make(chan statefulRequestOutcome, 3)
	const token = "initial-veto-token"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admission with initial transmit veto = %v, %v; submitted owned %t", tx, err, out.Message() != nil)
	}
	endpointAwait(t, targets)
	if got, want := endpointAwait(t, destinations), udpEndpointTestAddr(f.first); got != want {
		t.Fatalf("initial transmit hook destination = %v; want first candidate %v", got, want)
	}
	requireEndpointUDPQuiet(t, f.first)
	requireEndpointUDPQuiet(t, f.next)
	got := endpointAwait(t, results)
	if obs := got.observed; got.token != token || obs.event.Kind != TransactionTransportFailure ||
		obs.event.Previous != TransactionNull || obs.event.State != TransactionTerminated || obs.event.Receive != nil ||
		!errors.Is(obs.event.Err, veto) {
		t.Fatalf("initial veto outcome = %+v, error %v; want one terminal local outcome preserving the veto", got, obs.event.Err)
	}
	if count := calls.Load(); count != 1 {
		t.Fatalf("initial transmit veto ran %d pre-encoding hooks; want one", count)
	}
	endpointQuiet(t, destinations)
	endpointQuiet(t, targets)
	endpointQuiet(t, results)
}

func TestStatefulRequestFailedSingleUseAlternateStopsBeforeThird(t *testing.T) {
	f := newStatefulRequestFixture(t, TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 250 * time.Millisecond, TD: 2 * time.Second,
	})
	thirdPeer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	targets := f.installCandidates(t, f.first, f.next, thirdPeer)
	writerErr := errors.New("single-use alternate writer failed before admission")
	var writes atomic.Int32
	application, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, sip.ApplicationBody{
		MaxBytes:    1,
		HasMaxBytes: true,
		Write: func(dst []byte) (int, error) {
			writes.Add(1)
			if len(dst) == 0 {
				return 0, io.ErrShortBuffer
			}
			dst[0] = '!'
			return 1, writerErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstPeer, secondPeer := udpEndpointTestAddr(f.first), udpEndpointTestAddr(f.next)
	destinations := make(chan netip.AddrPort, 4)
	registerEndpointDispatchTest(t, f.endpoint, Module{Name: "stateful-second-single-use-body", TransmitRequest: func(view *SendContext) error {
		peer, _ := view.Destination()
		destinations <- peer
		if peer == secondPeer {
			return view.Message().SetBody(application)
		}
		return nil
	}})
	body := []byte{'x', 0, 'y'}
	out := statelessRequestFixture(t, f.endpoint, statefulTestURI, body)
	results := make(chan statefulRequestOutcome, 3)
	const token = "alternate-single-use-writer"
	tx, err := f.endpoint.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{EnableFailover: true}, statefulRequestCallback(results, token, nil))
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admission with one-shot alternate writer = %v, %v; submitted owned %t", tx, err, out.Message() != nil)
	}
	endpointAwait(t, targets)
	first := f.readRequest(t, f.first, body)
	if got := endpointAwait(t, destinations); got != firstPeer {
		t.Fatalf("initial hook destination = %v; want %v", got, firstPeer)
	}
	endpointQuiet(t, results)
	f.sendResponse(t, f.first, first.wire, 503)
	f.drainIngress(t, f.first)
	if got := endpointAwait(t, destinations); got != secondPeer {
		t.Fatalf("first alternate hook destination = %v; want %v", got, secondPeer)
	}
	requireEndpointUDPQuiet(t, f.next)
	requireEndpointUDPQuiet(t, thirdPeer)
	requireStatefulReceivedFinal(t, endpointAwait(t, results), token, first.branch, 503)
	if count := writes.Load(); count != 1 {
		t.Fatalf("alternate failed body writer ran %d times; want one", count)
	}
	endpointQuiet(t, destinations)
	endpointQuiet(t, targets)
	endpointQuiet(t, results)
}

func TestStatefulRequestReportsCommittedAlternateTimerCapacityFailure(t *testing.T) {
	profile := TransactionTimers{
		T1: time.Second, T2: 2 * time.Second, T4: 10 * time.Second, TD: 3 * time.Second,
	}
	e := newEndpointTest(t, Config{
		EnableTransactions: true, TransactionTimers: profile,
		Limits: EndpointLimits{PendingTimers: 1, TimerWorkers: 1},
	})
	var firstBranch atomic.Pointer[Transaction]
	t.Cleanup(func() {
		// If completion is blocked in Terminate, closure wakes it before
		// releasing the handle that it has borrowed from the test.
		_ = e.Close()
		if first := firstBranch.Load(); first != nil {
			first.Release()
		}
	})
	f := statefulRequestFixture{
		endpoint: e, transport: startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{}),
		first: udpEndpointTestSocket(t, "udp4", udpEndpointTestBind), next: udpEndpointTestSocket(t, "udp4", udpEndpointTestBind),
	}
	third := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	targets := f.installCandidates(t, f.first, f.next, third)
	payload := []byte{'k', 0}
	out := statelessRequestFixture(t, e, statefulTestURI, payload)
	results := make(chan statefulRequestOutcome, 3)
	type firstRetirement struct {
		before TransactionInfo
		err    error
	}
	retirements := make(chan firstRetirement, 3)
	const token = "committed-alternate-timer-capacity"
	var report PendingTransportReport
	defer report.Release()
	options := StatefulRequestOptions{EnableFailover: true, PendingTransport: &report}
	complete := statefulRequestCallback(results, token, &report)
	tx, err := e.SendStatefulRequest(t.Context(), out, options, func(alternate *Transaction, event TransactionEvent) {
		if first := firstBranch.Load(); first != nil {
			before := first.Info()
			retirements <- firstRetirement{before, first.Terminate(487)}
		}
		complete(alternate, event)
	})
	if tx != nil || err != nil || out.Message() != nil {
		t.Fatalf("admission with one pending timer slot = %v, %v; submitted owned %t", tx, err, out.Message() != nil)
	}
	endpointAwait(t, targets)
	first := f.readRequest(t, f.first, payload)
	method := preparationMethod(t, []byte("OPTIONS"))
	response := nonInviteClientResponseWire(503, first.wire, statefulTestCallID)
	in := transactionIndexReceived(t, e, response)
	firstKey, err := in.TransactionKey(TransactionClient, method)
	if err != nil {
		t.Fatal(err)
	}
	firstHandle := e.FindTransaction(firstKey)
	if firstHandle == nil {
		t.Fatal("could not retain first transaction before sending its final response")
	}
	firstBranch.Store(firstHandle)
	endpointQuiet(t, results)
	f.sendResponse(t, f.first, first.wire, 503)

	// The first transaction's K occupies the timer slot. Its successor can
	// commit transport bytes but cannot arm its initial protocol timer.
	second := f.readRequest(t, f.next, payload)
	if second.branch == first.branch {
		t.Fatalf("committed alternate reused the first transaction branch %q", first.branch)
	}
	var got statefulRequestOutcome
	select {
	case got = <-results:
	case <-time.After(endpointTestWait):
		t.Fatal("alternate completion did not return after terminating the first transaction")
	}
	if obs := got.observed; got.token != token || got.reportAvailable || obs.info.Branch != second.branch ||
		obs.event.Kind != TransactionProtocolTimer || obs.event.Previous != TransactionCalling ||
		obs.event.State != TransactionTerminated || obs.event.StatusCode != 0 || obs.event.Receive != nil ||
		!errors.Is(obs.event.Err, ErrEndpointCapacity) {
		t.Fatalf("committed alternate outcome = %+v, error %v; want local timer capacity error for branch %q", got, obs.event.Err, second.branch)
	}
	retired := statelessInlineValue(t, retirements)
	if retired.before.Key != firstKey || retired.before.State != TransactionCompleted || retired.before.StatusCode != 503 || retired.err != nil {
		t.Fatalf("first transaction before synchronous retirement = %+v, error %v; want Completed 503 and successful retirement", retired.before, retired.err)
	}
	if info := firstHandle.Info(); info.State != TransactionDestroyed || info.StatusCode != 487 {
		t.Fatalf("retired first transaction = %+v; want Destroyed 487", info)
	}
	requireTransactionIndexMiss(t, e, firstKey)
	requireEndpointUDPQuiet(t, third)
	endpointQuiet(t, retirements)
	endpointQuiet(t, results)
	endpointQuiet(t, targets)
}
