package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func statelessRequestFixture(t *testing.T, e *Endpoint, requestURI string, body []byte) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.TargetText = []byte(requestURI)
	spec.FromText = []byte("<sip:sender@example.test>;tag=stateless-origin")
	spec.ToText = []byte("<sip:receiver@example.test>")
	spec.CallIDText = []byte("stateless@example.test")
	spec.CSeq, spec.HasCSeq = 37, true
	spec.TextBody = body
	out := preparationSend(t, e, spec)
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	return out
}

type statelessTestCompletion struct {
	token       string
	message     *sip.Message
	result      StatelessResult
	transport   TransportInfo
	destination netip.AddrPort
}

func captureStatelessCompletion(view *SendContext, result StatelessResult, token string) statelessTestCompletion {
	snapshot := statelessTestCompletion{token: token, result: result}
	snapshot.message = view.Message()
	snapshot.destination, _ = view.Destination()
	if tr := view.Transport(); tr != nil {
		snapshot.transport = tr.Info()
	}
	return snapshot
}

func statelessInlineValue[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	default:
		t.Fatal("completion did not run before submission returned")
		var zero T
		return zero
	}
}

func requireStatelessPositiveCount(t *testing.T, result TransportSendResult, wire []byte) {
	t.Helper()
	if result.Err != nil || result.Count != len(wire) || result.Count <= 0 {
		t.Fatalf("local result = %+v; received %d bytes", result, len(wire))
	}
}

func statelessWireVia(t *testing.T, wire []byte, expectedProtocol, expectedHost string, expectedPort uint16, rport sip.ViaRPortState) string {
	t.Helper()
	_, remainder, ok := bytes.Cut(wire, []byte("\r\n"))
	if !ok {
		t.Fatalf("SIP packet first line missing from %q", wire)
	}
	topLine, _, ok := bytes.Cut(remainder, []byte("\r\n"))
	value, okVia := bytes.CutPrefix(topLine, []byte("Via: "))
	if !ok || !okVia {
		t.Fatalf("SIP packet top Via missing from %q", wire)
	}
	h := preparationHeader(t, "Via", value)
	via, typed := h.Via()
	branch, branded := via.Branch()
	port, hasPort := via.SentByPort()
	state, _ := via.RPort()
	if !typed || !branded || !bytes.HasPrefix(branch, []byte("z9hG4bK")) || len(branch) <= len("z9hG4bK") ||
		string(via.Transport()) != expectedProtocol || string(via.SentByHost()) != expectedHost || !hasPort || port != expectedPort || state != rport {
		t.Fatalf("top Via = %q; want %s %s:%d with generated branch and rport state %d", value, expectedProtocol, expectedHost, expectedPort, rport)
	}
	return string(branch)
}

func TestStatelessRequestInlineUDPWireAndOwnership(t *testing.T) {
	e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 16}})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	pub := PublishedAddress{Host: "published.example.test", Port: 5098}
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: pub})
	encoded := make(chan []byte, 1)
	registerEndpointDispatchTest(t, e, Module{Name: "inline-stateless-encoded", EncodedRequest: func(view *SendContext) error {
		encoded <- bytes.Clone(view.EncodedBytes())
		return nil
	}})
	requestURI := "sip:" + peerAddr.String() + ";transport=udp"
	input := []byte{'x', 0, 'y'}
	out := statelessRequestFixture(t, e, requestURI, input)
	clear(input)
	_, blank, found := out.Message().FindHeaderByName([]byte("Via"), nil, 0)
	if !found || blank.Type() != sip.HeaderGeneric || len(blank.Value()) != 0 {
		t.Fatalf("initial Via = %q, type %v, present %t", blank.Value(), blank.Type(), found)
	}
	held := out.Retain()
	if held == nil {
		t.Fatal("could not retain request independently")
	}
	defer held.Release()
	original := out.Message()
	results := make(chan statelessTestCompletion, 2)
	token := "original-request-token"
	consumedInCallback := false
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
		consumedInCallback = out.Message() == nil
		results <- captureStatelessCompletion(view, result, token)
		return false
	})
	if err != nil || pending || out.Message() != nil || held.Message() != original {
		t.Fatalf("UDP admission = %+v, pending %t, %v; submitted owned %t retained identity %t",
			result, pending, err, out.Message() != nil, held.Message() == original)
	}
	got := statelessInlineValue(t, results)
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, result, wire)
	if from != tr.LocalAddr() || got.token != token || !consumedInCallback || got.message != original || got.transport != TransportUDP.Info() ||
		got.destination != peerAddr || got.result.TransportSendResult != result || got.result.CanContinue || got.result.Candidate.Address != peerAddr {
		t.Fatalf("UDP callback = %+v from %v, transfer before callback %t", got, from, consumedInCallback)
	}
	branch := statelessWireVia(t, wire, "UDP", pub.Host, pub.Port, sip.ViaRPortBare)
	want := "OPTIONS " + requestURI + " SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP " + pub.Host + ":5098;branch=" + branch + ";rport\r\n" +
		"Max-Forwards: 70\r\nFrom: <sip:sender@example.test>;tag=stateless-origin\r\n" +
		"To: <sip:receiver@example.test>\r\nCall-ID: stateless@example.test\r\n" +
		"CSeq: 37 OPTIONS\r\nContent-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y"
	postHookWire := statelessInlineValue(t, encoded)
	if string(wire) != want || !bytes.Equal(postHookWire, wire) {
		t.Fatalf("UDP wire = %q, encoded hook wire %q; want %q", wire, postHookWire, want)
	}
	endpointQuiet(t, results)
}

func TestStatelessRequestDeferredLocationAndTELRejection(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	calls := locationTestDeferred(t, e, 2)
	results := make(chan statelessTestCompletion, 3)
	tel := statelessRequestFixture(t, e, "tel:+12125551212", nil)
	telMessage := tel.Message()
	telResult, pending, err := e.SendRequest(t.Context(), tel, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, "rejected-tel")
		return true
	})
	if !errors.Is(err, ErrMissingRouteSet) || pending || telResult != (TransportSendResult{}) || tel.Message() != telMessage {
		t.Fatalf("TEL rejection = %+v, pending %t, %v; original retained %t", telResult, pending, err, tel.Message() == telMessage)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, results)

	for _, providerFails := range []bool{false, true} {
		t.Run(strconv.FormatBool(providerFails), func(t *testing.T) {
			const namedURI = "sip:route.example.test:5091;transport=udp"
			out := statelessRequestFixture(t, e, namedURI, nil)
			original := out.Message()
			token := "deferred-" + strconv.FormatBool(providerFails)
			result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
				results <- captureStatelessCompletion(view, result, token)
				return true
			})
			if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
				t.Fatalf("deferred request admission = %+v, pending %t, %v; original consumed %t", result, pending, err, out.Message() == nil)
			}
			endpointQuiet(t, results)
			call := endpointAwait(t, calls)
			wantTarget := RouteTarget{Host: "route.example.test", ReferenceHost: "route.example.test", Port: 5091, Transport: TransportUDP.Info()}
			if call.target != wantTarget {
				t.Fatalf("requested resolution = %+v; want %+v", call.target, wantTarget)
			}
			cause := errors.New("deferred provider could not find a SIP hop")
			if providerFails {
				call.complete(nil, cause)
			} else {
				call.complete([]LocationCandidate{{Name: "route.example.test", Address: peerAddr, Transport: TransportUDP}}, nil)
			}
			got := endpointAwait(t, results)
			if got.token != token || got.message != original || got.result.CanContinue {
				t.Fatalf("deferred callback = %+v; want original message, token %q and terminal result", got, token)
			}
			if providerFails {
				if !errors.Is(got.result.Err, cause) || got.result.Count != 0 {
					t.Fatalf("accepted resolver error completion = %+v; want %v", got.result, cause)
				}
				requireEndpointUDPQuiet(t, peer)
			} else {
				wire, from := readEndpointUDPTest(t, peer)
				requireStatelessPositiveCount(t, got.result.TransportSendResult, wire)
				if from != tr.LocalAddr() || !bytes.HasPrefix(wire, []byte("OPTIONS "+namedURI+" SIP/2.0\r\n")) {
					t.Fatalf("deferred request wire = %q from %v", wire, from)
				}
			}
			call.complete(nil, errors.New("duplicate location"))
			endpointQuiet(t, results)
		})
	}
}

func TestStatelessRequestCandidateContinuation(t *testing.T) {
	for _, mode := range []string{"allow", "veto", "no-callback"} {
		t.Run(mode, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			addr := udpEndpointTestAddr(peer)
			first := LocationCandidate{Name: "unavailable-tcp", Address: addr, Transport: TransportTCP}
			second := LocationCandidate{Name: "usable-udp", Address: addr, Transport: TransportUDP}
			if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
				complete([]LocationCandidate{first, second}, nil)
			}); err != nil {
				t.Fatal(err)
			}
			out := statelessRequestFixture(t, e, "sip:route.example.test", nil)
			message := out.Message()
			callbacks := make(chan statelessTestCompletion, 3)
			var callback StatelessCompletion
			if mode != "no-callback" {
				callback = func(view *SendContext, result StatelessResult) bool {
					callbacks <- captureStatelessCompletion(view, result, mode)
					return mode == "allow"
				}
			}
			result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, callback)
			if err != nil || pending || out.Message() != nil {
				t.Fatalf("candidate submission = %+v, pending %t, %v; original consumed %t", result, pending, err, out.Message() == nil)
			}
			if mode != "no-callback" {
				gotFirst := statelessInlineValue(t, callbacks)
				if gotFirst.message != message || gotFirst.token != mode || gotFirst.result.Candidate != first ||
					gotFirst.result.Err == nil || gotFirst.result.Count != 0 || !gotFirst.result.CanContinue {
					t.Fatalf("first candidate callback = %+v", gotFirst)
				}
			}
			if mode == "allow" {
				gotSecond := statelessInlineValue(t, callbacks)
				wire, from := readEndpointUDPTest(t, peer)
				requireStatelessPositiveCount(t, result, wire)
				if gotSecond.message != message || gotSecond.token != mode || gotSecond.result.Candidate != second ||
					gotSecond.result.TransportSendResult != result || gotSecond.result.CanContinue || from != tr.LocalAddr() {
					t.Fatalf("alternate result = %+v from %v", gotSecond, from)
				}
			} else {
				if result.Err == nil || result.Count != 0 {
					t.Fatalf("candidate failure without permission = %+v", result)
				}
				requireEndpointUDPQuiet(t, peer)
			}
			endpointQuiet(t, callbacks)
		})
	}
}

func statelessReceiveFixture(t *testing.T, e *Endpoint) <-chan *ReceiveContext {
	t.Helper()
	captured := make(chan *ReceiveContext, 1)
	registerEndpointDispatchTest(t, e, Module{Name: "stateless-receive", ReceiveRequest: func(in *ReceiveContext) bool {
		clone, _ := in.Clone()
		captured <- clone
		return true
	}})
	return captured
}

func statelessReceivedRequest(t *testing.T, captured <-chan *ReceiveContext, ingress *Transport, origin *net.UDPConn, advertised uint16, symmetric bool) *ReceiveContext {
	t.Helper()
	top := "SIP/2.0/UDP advertised.example.test:" + strconv.Itoa(int(advertised))
	if symmetric {
		top += ";rport"
	}
	wire := bytes.Replace(routeTestObservedRequest(top), []byte("<sip:server@example.test>\r\n"), []byte("<sip:server@example.test>;tag=stateless-dst\r\n"), 1)
	writeEndpointUDPTest(t, origin, ingress.LocalAddr(), wire)
	in := endpointAwait(t, captured)
	if in == nil {
		t.Fatal("received request could not be cloned")
	}
	t.Cleanup(in.Release)
	return in
}

func TestStatelessResponseUDPObservedAndAdvertisedPorts(t *testing.T) {
	for _, symmetric := range []bool{false, true} {
		t.Run(strconv.FormatBool(symmetric), func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			captured := statelessReceiveFixture(t, e)
			egress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			observedPeer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			advertisedPeer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			advertisedAddr := udpEndpointTestAddr(advertisedPeer)
			actualAddr := udpEndpointTestAddr(observedPeer)
			in := statelessReceivedRequest(t, captured, ingress, observedPeer, advertisedAddr.Port(), symmetric)
			var options ResponseSendOptions
			destination, quietPeer, outbound := advertisedPeer, observedPeer, egress
			if symmetric {
				route, err := in.ResponseRoute()
				if err != nil || route.ImmediatePeer != actualAddr || route.Target.Port != advertisedAddr.Port() {
					t.Fatalf("prepared response route = %+v, %v", route, err)
				}
				options.Route = &route
				destination, quietPeer, outbound = observedPeer, advertisedPeer, ingress
			}
			out := prepareResponse(t, e, in, 486, "Busy Here")
			defer func() {
				if out.Message() != nil {
					out.Release()
				}
			}()
			original := out.Message()
			held := out.Retain()
			if held == nil {
				t.Fatal("could not retain response")
			}
			defer held.Release()
			want := encodePrepared(t, original)
			viaRows := preparedValues(original, sip.HeaderVia)
			if len(viaRows) != 2 || !strings.Contains(viaRows[0], ";received=127.0.0.1") || viaRows[1] != routeTestLowerVia {
				t.Fatalf("prepared Via rows = %q", viaRows)
			}
			if symmetric && !strings.Contains(viaRows[0], ";rport="+strconv.Itoa(int(actualAddr.Port()))) {
				t.Fatalf("prepared response Via lacked actual peer port: %q", viaRows[0])
			}
			results := make(chan statelessTestCompletion, 2)
			token := "response-" + strconv.FormatBool(symmetric)
			consumed := false
			result, pending, err := e.SendResponse(t.Context(), out, in, options, func(view *SendContext, result StatelessResult) bool {
				consumed = out.Message() == nil
				results <- captureStatelessCompletion(view, result, token)
				return false
			})
			if err != nil || pending || out.Message() != nil || held.Message() != original {
				t.Fatalf("response submission = %+v, pending %t, %v; submitted owned %t retained identity %t",
					result, pending, err, out.Message() != nil, held.Message() == original)
			}
			got := statelessInlineValue(t, results)
			wire, from := readEndpointUDPTest(t, destination)
			requireStatelessPositiveCount(t, result, wire)
			if !bytes.Equal(wire, want) || from != outbound.LocalAddr() || got.token != token || !consumed ||
				got.message != original || got.transport != TransportUDP.Info() || got.destination != udpEndpointTestAddr(destination) ||
				got.result.TransportSendResult != result || got.result.CanContinue {
				t.Fatalf("response packet from %v = %q, callback %+v; want source %v and packet %q", from, wire, got, outbound.LocalAddr(), want)
			}
			requireEndpointUDPQuiet(t, quietPeer)
			endpointQuiet(t, results)
		})
	}
}

func TestStatelessRespondOwnsExtraFieldsAndCountedBody(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	addr := udpEndpointTestAddr(peer)
	captured := statelessReceiveFixture(t, e)
	in := statelessReceivedRequest(t, captured, ingress, peer, addr.Port(), false)
	calls := locationTestDeferred(t, e, 1)

	name := []byte("X-Extra")
	value := []byte("source field")
	h, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	extra := []sip.Header{h}
	bodyBytes := udpIngressFixture("source-body")
	source, err := e.Parser().Parse(bodyBytes, nil)
	if err != nil || source == nil || source.Body() == nil {
		t.Fatalf("borrowed source body parse = %v, %v", source, err)
	}
	results := make(chan statelessTestCompletion, 2)
	result, pending, err := e.Respond(t.Context(), in, 202, "Queued for test", extra, source.Body(), ResponseSendOptions{}, func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, "combined")
		return false
	})
	if err != nil || !pending || result != (TransportSendResult{}) {
		t.Fatalf("combined response submission = %+v, pending %t, %v", result, pending, err)
	}
	if len(extra) != 1 || string(extra[0].Name()) != "X-Extra" || string(extra[0].Value()) != "source field" {
		t.Fatalf("combined response altered caller header list: %v", extra)
	}
	if got := source.Body().Bytes(); !bytes.Equal(got, []byte{'x', 0, 'y'}) {
		t.Fatalf("combined response altered source body: %q", got)
	}
	clear(extra)
	clear(name)
	clear(value)
	clear(bodyBytes)
	endpointQuiet(t, results)
	call := endpointAwait(t, calls)
	if call.target.Host != "127.0.0.1" || call.target.Port != addr.Port() {
		t.Fatalf("combined response location target = %+v", call.target)
	}
	call.complete([]LocationCandidate{{Name: "127.0.0.1", Address: addr, Transport: TransportUDP}}, nil)
	got := endpointAwait(t, results)
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, got.result.TransportSendResult, wire)
	wantStatus := []byte("SIP/2.0 202 Queued for test\r\n")
	wantTail := []byte("X-Extra: source field\r\nContent-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y")
	if !bytes.HasPrefix(wire, wantStatus) || !bytes.HasSuffix(wire, wantTail) ||
		from != ingress.LocalAddr() || got.token != "combined" || got.destination != addr {
		t.Fatalf("combined response packet from %v = %q, callback %+v", from, wire, got)
	}
	endpointQuiet(t, results)
}

type statelessRawCompletion struct {
	token  string
	result TransportSendResult
}

func TestStatelessRawExplicitUDPAndPendingTCP(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	udp := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
	udpPeer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tcpPeer := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	hookCalls := make(chan struct{}, 4)
	hook := func(*SendContext) error {
		hookCalls <- struct{}{}
		return errors.New("raw bytes must bypass SIP hooks")
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "no-structured-raw-hooks", TransmitRequest: hook, TransmitResponse: hook,
		EncodedRequest: hook, EncodedResponse: hook,
	})
	completions := make(chan statelessRawCompletion, 2)
	payload := []byte{'r', 'a', 'w', 0, 'x', '\r', '\n', 0}
	destination := udpEndpointTestAddr(udpPeer)
	immediate, pending, err := e.SendRaw(t.Context(), payload, destination, RawSendOptions{}, func(result TransportSendResult) {
		completions <- statelessRawCompletion{"immediate-udp", result}
	})
	if err != nil || pending {
		t.Fatalf("explicit UDP raw = %+v, pending %t, %v", immediate, pending, err)
	}
	wire, from := readEndpointUDPTest(t, udpPeer)
	requireStatelessPositiveCount(t, immediate, wire)
	if from != udp.LocalAddr() || !bytes.Equal(wire, payload) {
		t.Fatalf("explicit UDP raw bytes = %q from %v; want %q from %v", wire, from, payload, udp.LocalAddr())
	}
	endpointQuiet(t, completions)

	tcpAddr := tcpPeer.Addr().(*net.TCPAddr).AddrPort()
	token := "original-tcp-token"
	immediate, pending, err = e.SendRaw(t.Context(), payload, tcpAddr, RawSendOptions{Type: TransportTCP}, func(result TransportSendResult) {
		completions <- statelessRawCompletion{token, result}
	})
	if err != nil || !pending || immediate != (TransportSendResult{}) {
		t.Fatalf("explicit TCP raw = %+v, pending %t, %v", immediate, pending, err)
	}
	accepted := tcpEndpointRawAccept(t, tcpPeer)
	requireEndpointTCPWire(t, accepted, payload)
	got := endpointAwait(t, completions)
	requireStatelessPositiveCount(t, got.result, payload)
	if got.token != token {
		t.Fatalf("pending TCP callback token = %q; want %q", got.token, token)
	}
	endpointQuiet(t, completions)
	endpointQuiet(t, hookCalls)
}

func TestStatelessRawURILiteralDeferredAndFailure(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	addr := udpEndpointTestAddr(peer)
	results := make(chan statelessRawCompletion, 4)
	record := func(token string) func(TransportSendResult) {
		return func(result TransportSendResult) { results <- statelessRawCompletion{token, result} }
	}
	input := []byte{'u', 0, 'r', 'i', 0}
	want := bytes.Clone(input)
	uri := routeTestURI(t, []byte("sip:"+addr.String()+";transport=udp"))
	result, pending, err := e.SendRawURI(t.Context(), input, uri, RawSendOptions{}, record("inline"))
	if err != nil || pending {
		t.Fatalf("inline raw URI = %+v, pending %t, %v", result, pending, err)
	}
	inline := statelessInlineValue(t, results)
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, result, wire)
	if inline.token != "inline" || inline.result != result || from != tr.LocalAddr() || !bytes.Equal(wire, want) {
		t.Fatalf("inline raw URI callback %+v, packet %q from %v", inline, wire, from)
	}
	tel := routeTestURI(t, []byte("tel:+12125551212"))
	result, pending, err = e.SendRawURI(t.Context(), input, tel, RawSendOptions{}, record("rejected"))
	if !errors.Is(err, ErrMissingRouteSet) || pending || result != (TransportSendResult{}) {
		t.Fatalf("TEL raw URI = %+v, pending %t, %v", result, pending, err)
	}
	endpointQuiet(t, results)

	calls := locationTestDeferred(t, e, 2)
	for _, failure := range []bool{false, true} {
		t.Run(strconv.FormatBool(failure), func(t *testing.T) {
			payload := bytes.Clone(want)
			const target = "sip:raw-provider.example.test:5091;transport=udp"
			uri := routeTestURI(t, []byte(target))
			token := "raw-" + strconv.FormatBool(failure)
			result, pending, err := e.SendRawURI(t.Context(), payload, uri, RawSendOptions{}, record(token))
			if err != nil || !pending || result != (TransportSendResult{}) {
				t.Fatalf("deferred raw URI = %+v, pending %t, %v", result, pending, err)
			}
			clear(payload)
			endpointQuiet(t, results)
			call := endpointAwait(t, calls)
			expectedTarget := RouteTarget{Host: "raw-provider.example.test", ReferenceHost: "raw-provider.example.test", Port: 5091, Transport: TransportUDP.Info()}
			if call.target != expectedTarget {
				t.Fatalf("raw requested location = %+v; want %+v", call.target, expectedTarget)
			}
			cause := errors.New("raw URI location failed")
			if failure {
				call.complete(nil, cause)
			} else {
				call.complete([]LocationCandidate{{Name: "raw-provider.example.test", Address: addr, Transport: TransportUDP}}, nil)
			}
			got := endpointAwait(t, results)
			if got.token != token {
				t.Fatalf("deferred raw callback token = %q; want %q", got.token, token)
			}
			if failure {
				if got.result.Count != 0 || !errors.Is(got.result.Err, cause) {
					t.Fatalf("deferred raw failure = %+v; want %v", got.result, cause)
				}
				requireEndpointUDPQuiet(t, peer)
			} else {
				wire, from := readEndpointUDPTest(t, peer)
				requireStatelessPositiveCount(t, got.result, wire)
				if from != tr.LocalAddr() || !bytes.Equal(wire, want) {
					t.Fatalf("detached deferred raw URI payload = %q from %v; want %q from %v", wire, from, want, tr.LocalAddr())
				}
			}
			call.complete(nil, errors.New("late raw provider result"))
			endpointQuiet(t, results)
		})
	}
}

func TestStatelessSecureRequestRejectsDowngrade(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	udp := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	if err := e.SetLocationProvider(func(_ context.Context, target RouteTarget, complete func([]LocationCandidate, error)) {
		if !target.RequireSecure || target.Transport.Type != TransportTLS {
			t.Errorf("SIPS route location lost secure requirement: %+v", target)
		}
		complete([]LocationCandidate{{Name: target.Host, Address: peerAddr, Transport: TransportUDP}}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	out := statelessRequestFixture(t, e, "sips:secure-origin.example.test", nil)
	header := preparationHeader(t, "Route", []byte("<sip:preferred-hop.example.test;transport=tcp>"))
	if err := out.Message().AppendHeader(header); err != nil {
		t.Fatal(err)
	}
	message := out.Message()
	results := make(chan statelessTestCompletion, 2)
	complete := func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, "secure")
		return true
	}
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: udp}, complete)
	if !errors.Is(err, ErrUnsuitableTransport) || pending || result != (TransportSendResult{}) || out.Message() != message {
		t.Fatalf("explicit insecure transport = %+v, pending %t, %v; prepared reference retained %t", result, pending, err, out.Message() == message)
	}
	requireRequestRouteShape(t, message, "sips:secure-origin.example.test", "<sip:preferred-hop.example.test;transport=tcp>")
	endpointQuiet(t, results)
	result, pending, err = e.SendRequest(t.Context(), out, StatelessOptions{}, complete)
	if err != nil || pending || out.Message() != nil || !errors.Is(result.Err, ErrInvalidLocation) || result.Count != 0 {
		t.Fatalf("insecure resolved SIPS candidate = %+v, pending %t, admission error %v; submitted owned %t", result, pending, err, out.Message() != nil)
	}
	got := statelessInlineValue(t, results)
	if got.message != message || !errors.Is(got.result.Err, ErrInvalidLocation) || got.result.CanContinue {
		t.Fatalf("insecure candidate completion = %+v", got)
	}
	endpointQuiet(t, results)
	requireEndpointUDPQuiet(t, peer)
}

func TestStatelessRequestPromotesPostHookLargeUDPToTCP(t *testing.T) {
	t.Run("buffer", func(t *testing.T) { testStatelessLargeRequestPromotion(t, false) })
	t.Run("single-use-application-body", func(t *testing.T) { testStatelessLargeRequestPromotion(t, true) })
}

func testStatelessLargeRequestPromotion(t *testing.T, application bool) {
	t.Helper()
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	pub := PublishedAddress{Host: "published-stream.example.test", Port: 5099}
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{Published: pub})
	peerTCP := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peerAddr := peerTCP.Addr().(*net.TCPAddr).AddrPort()
	peerUDP := udpEndpointTestSocket(t, "udp4", peerAddr)
	bodyBytes := bytes.Repeat([]byte{'a', 0, 'b'}, 475)
	media := sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}
	var body *sip.Body
	var writerCalls atomic.Int32
	var err error
	if application {
		body, err = sip.NewApplicationBody(media, sip.ApplicationBody{
			MaxBytes:    len(bodyBytes),
			HasMaxBytes: true,
			Write: func(dst []byte) (int, error) {
				if writerCalls.Add(1) != 1 {
					return 0, errors.New("single-use application body was written again")
				}
				if len(dst) < len(bodyBytes) {
					return 0, io.ErrShortBuffer
				}
				return copy(dst, bodyBytes), nil
			},
		})
	} else {
		body, err = sip.NewBody(media, bodyBytes)
	}
	if err != nil {
		t.Fatal(err)
	}
	type viaVisit struct {
		transport TransportType
		branch    string
	}
	visits := make(chan viaVisit, 4)
	encoded := make(chan []byte, 4)
	registerEndpointDispatchTest(t, e, Module{
		Name: "post-hook-size-limit",
		TransmitRequest: func(view *SendContext) error {
			_, header, _ := view.Message().FindHeaderByType(sip.HeaderVia, 0)
			via, _ := header.Via()
			branch, _ := via.Branch()
			visits <- viaVisit{transport: view.Transport().Info().Type, branch: string(branch)}
			return view.Message().SetBody(body)
		},
		EncodedRequest: func(view *SendContext) error {
			if view.Transport().Info().Type == TransportTCP {
				encoded <- bytes.Clone(view.EncodedBytes())
			}
			return nil
		},
	})
	requestURI := "sip:" + peerAddr.String()
	out := statelessRequestFixture(t, e, requestURI, nil)
	results := make(chan statelessTestCompletion, 3)
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, "promoted")
		return false
	})
	if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
		t.Fatalf("large request submission = %+v, pending %t, %v", result, pending, err)
	}
	accepted := tcpEndpointRawAccept(t, peerTCP)
	got := endpointAwait(t, results)
	want := endpointAwait(t, encoded)
	requireStatelessPositiveCount(t, got.result.TransportSendResult, want)
	if got.token != "promoted" || got.result.CanContinue || got.transport.Type != TransportTCP || got.destination != peerAddr {
		t.Fatalf("promoted completion = %+v", got)
	}
	if len(want) <= 1300 || !bytes.HasSuffix(want, append([]byte("\r\n\r\n"), bodyBytes...)) ||
		!bytes.Contains(want, []byte(fmt.Sprintf("\r\nContent-Length: %d\r\n", len(bodyBytes)))) {
		t.Fatalf("promoted counted wire has %d bytes; missing expected %d-byte entity", len(want), len(bodyBytes))
	}
	finalBranch := statelessWireVia(t, want, "TCP", pub.Host, pub.Port, sip.ViaRPortAbsent)
	requireEndpointTCPWire(t, accepted, want)
	if application && writerCalls.Load() != 1 {
		t.Fatalf("single-use application writer invoked %d times", writerCalls.Load())
	}
	initialVia, promotedVia := statelessInlineValue(t, visits), statelessInlineValue(t, visits)
	if initialVia.transport != TransportUDP || !strings.HasPrefix(initialVia.branch, "z9hG4bK") ||
		promotedVia.transport != TransportTCP || promotedVia.branch != finalBranch || finalBranch == initialVia.branch {
		t.Fatalf("generated Via branches before and after promotion = %+v and %+v; on-wire TCP branch %q", initialVia, promotedVia, finalBranch)
	}
	endpointQuiet(t, visits)
	requireEndpointUDPQuiet(t, peerUDP)
	endpointQuiet(t, results)
}

func TestStatelessCloseSettlesSharedCapacityAndJoinsCompletion(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{StatelessOperations: 1}})
	t.Cleanup(func() {
		done := make(chan error, 1)
		go func() { done <- e.Close() }()
		if err := endpointAwait(t, done); err != nil {
			t.Error(err)
		}
	})
	stop := make(chan struct{}, 1)
	registerEndpointDispatchTest(t, e, Module{Name: "stateless-close", Stop: func(*Endpoint) error {
		stop <- struct{}{}
		return nil
	}})
	calls := locationTestDeferred(t, e, 2)
	target := routeTestURI(t, []byte("sip:raw-provider.example.test;transport=udp"))
	payload := []byte{'r', 0, 'w'}
	results := make(chan TransportSendResult, 2)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	queued, pending, err := e.SendRawURI(t.Context(), payload, target, RawSendOptions{}, func(result TransportSendResult) {
		results <- result
		<-unblock
	})
	if err != nil || !pending || queued != (TransportSendResult{}) {
		t.Fatalf("raw stateless flow admission = %+v, pending %t, %v", queued, pending, err)
	}
	location := endpointAwait(t, calls)
	out := statelessRequestFixture(t, e, "sip:other.example.test", nil)
	original := out.Message()
	structured := make(chan StatelessResult, 1)
	fail, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(_ *SendContext, result StatelessResult) bool {
		structured <- result
		return true
	})
	if !errors.Is(err, ErrEndpointCapacity) || pending || fail != (TransportSendResult{}) || out.Message() != original {
		t.Fatalf("structured admission with raw flow in slot = %+v, pending %t, %v, caller owns %t", fail, pending, err, out.Message() == original)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, structured)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	got := endpointAwait(t, results)
	if !errors.Is(got.Err, ErrEndpointClosed) || got.Count != 0 {
		t.Fatalf("raw stateless shutdown completion = %+v; want endpoint closure", got)
	}
	endpointQuiet(t, stop)
	endpointQuiet(t, closed)
	release()
	endpointAwait(t, stop)
	if err := endpointAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	location.complete(nil, errors.New("late callback after endpoint closure"))
	endpointQuiet(t, results)
	endpointQuiet(t, structured)
}

func TestStatelessResponseRejectsReplacedSymmetricSocket(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	captured := statelessReceiveFixture(t, e)
	ingress := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	originalLocal := ingress.LocalAddr()
	peerAddr := udpEndpointTestAddr(peer)
	in := statelessReceivedRequest(t, captured, ingress, peer, peerAddr.Port(), true)
	route, err := in.ResponseRoute()
	if err != nil || route.ImmediatePeer != peerAddr {
		t.Fatalf("original symmetric response route = %+v, %v", route, err)
	}
	if err := ingress.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := ingress.RestartUDP(UDPRestartOptions{Socket: replacement}); err != nil {
		t.Fatal(err)
	}
	if newLocal := ingress.LocalAddr(); newLocal == originalLocal || newLocal != udpEndpointTestAddr(replacement) {
		t.Fatalf("replacement ingress local address = %v; original %v", newLocal, originalLocal)
	}
	out := prepareResponse(t, e, in, 200, "")
	original := out.Message()
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	responses := make(chan StatelessResult, 2)
	for _, options := range []ResponseSendOptions{{Route: &route}, {}} {
		result, pending, err := e.SendResponse(t.Context(), out, in, options, func(_ *SendContext, result StatelessResult) bool {
			responses <- result
			return false
		})
		if !errors.Is(err, ErrTransportUnavailable) || pending || result != (TransportSendResult{}) || out.Message() != original {
			t.Fatalf("response after socket replacement = %+v, pending %t, %v; message retained %t", result, pending, err, out.Message() == original)
		}
	}
	endpointQuiet(t, responses)
	requireEndpointUDPQuiet(t, peer)
}

type statelessTestCallerContext struct {
	context.Context
	observe func(string)
}

func (c *statelessTestCallerContext) Done() <-chan struct{} {
	c.observe("Done")
	return c.Context.Done()
}

func (c *statelessTestCallerContext) Deadline() (time.Time, bool) {
	c.observe("Deadline")
	return c.Context.Deadline()
}

func (c *statelessTestCallerContext) Value(key any) any {
	c.observe("Value")
	return c.Context.Value(key)
}

func TestStatelessInlineRawDoesNotConsultActiveCallerContext(t *testing.T) {
	e := newEndpointTest(t, Config{})
	closeEndpoint := func() <-chan error {
		done := make(chan error, 1)
		go func() { done <- e.Close() }()
		return done
	}
	t.Cleanup(func() {
		if err := endpointAwait(t, closeEndpoint()); err != nil {
			t.Error(err)
		}
	})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	target := routeTestURI(t, []byte("sip:"+udpEndpointTestAddr(peer).String()+";transport=udp"))
	payload := []byte{'s', 0, 'r'}
	parent, cancel := context.WithTimeout(t.Context(), 2*endpointTestWait)
	defer cancel()
	activeMethod := make(chan string, 1)
	unblockOnFailure := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblockOnFailure) })
	defer release()
	var reentered atomic.Bool
	ctx := &statelessTestCallerContext{Context: parent, observe: func(method string) {
		e.mu.Lock()
		pending := e.statelessOperations
		e.mu.Unlock()
		if pending == 0 || !reentered.CompareAndSwap(false, true) {
			return
		}
		closed := closeEndpoint()
		activeMethod <- method
		select {
		case <-closed:
		case <-unblockOnFailure:
		}
	}}
	type submitted struct {
		result   TransportSendResult
		pending  bool
		err      error
		callback TransportSendResult
		inline   bool
	}
	done := make(chan submitted, 1)
	go func() {
		callbacks := make(chan TransportSendResult, 1)
		result, pending, err := e.SendRawURI(ctx, payload, target, RawSendOptions{}, func(result TransportSendResult) { callbacks <- result })
		select {
		case callback := <-callbacks:
			done <- submitted{result: result, pending: pending, err: err, callback: callback, inline: true}
		default:
			done <- submitted{result: result, pending: pending, err: err}
		}
	}()
	var got submitted
	select {
	case method := <-activeMethod:
		release()
		endpointAwait(t, done)
		t.Fatalf("stateless raw URI called the application context's %s method while its slot was active", method)
	case got = <-done:
	case <-time.After(endpointTestWait):
		t.Fatal("inline stateless raw URI did not return")
	}
	if got.err != nil || got.pending || !got.inline || got.callback != got.result {
		t.Fatalf("inline stateless raw URI = %+v", got)
	}
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, got.result, wire)
	if from != tr.LocalAddr() || !bytes.Equal(wire, payload) {
		t.Fatalf("stateless raw URI bytes = %q from %v; want %q from %v", wire, from, payload, tr.LocalAddr())
	}
	endpointQuiet(t, activeMethod)
	if err := endpointAwait(t, closeEndpoint()); err != nil {
		t.Fatal(err)
	}
}

func TestStatelessDeferredLocationPreservesCallerValuesAndCause(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	calls := locationTestDeferred(t, e, 1)
	type correlationKey struct{}
	const token = "deferred-caller-token"
	ctx, cancel := context.WithCancelCause(context.WithValue(t.Context(), correlationKey{}, token))
	defer cancel(nil)
	out := statelessRequestFixture(t, e, "sip:cancel.example.test;transport=udp", nil)
	original := out.Message()
	results := make(chan statelessTestCompletion, 2)
	result, pending, err := e.SendRequest(ctx, out, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, token)
		return true
	})
	if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
		t.Fatalf("deferred cancellation fixture admission = %+v, pending %t, %v; original consumed %t", result, pending, err, out.Message() == nil)
	}
	call := endpointAwait(t, calls)
	if value := call.ctx.Value(correlationKey{}); value != token {
		t.Fatalf("provider context value = %v; want %q", value, token)
	}
	endpointQuiet(t, results)
	cause := errors.New("caller abandoned deferred stateless request")
	cancel(cause)
	endpointAwait(t, call.ctx.Done())
	got := endpointAwait(t, results)
	if got.token != token || got.message != original || !errors.Is(got.result.Err, cause) || !errors.Is(context.Cause(call.ctx), cause) ||
		got.result.CanContinue || got.result.Count != 0 {
		t.Fatalf("deferred stateless cancellation = %+v; provider context cause %v", got, context.Cause(call.ctx))
	}
	call.complete([]LocationCandidate{{Name: "late.example.test", Address: peerAddr, Transport: TransportUDP}}, nil)
	endpointQuiet(t, results)
	requireEndpointUDPQuiet(t, peer)
}

func TestStatelessCancelBeforeDeferredProviderAnswer(t *testing.T) {
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	calls := locationTestDeferred(t, e, 1)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	payload := []byte{'x', 0, 'y'}
	uri := routeTestURI(t, []byte("sip:deferred-cancel.example.test;transport=udp"))
	results := make(chan TransportSendResult, 2)
	result, pending, err := e.SendRawURI(ctx, payload, uri, RawSendOptions{}, func(result TransportSendResult) { results <- result })
	if err != nil || !pending || result != (TransportSendResult{}) {
		t.Fatalf("deferred raw admission = %+v, pending %t, %v", result, pending, err)
	}
	call := endpointAwait(t, calls)
	endpointQuiet(t, results)
	cause := errors.New("caller canceled before the provider answered")
	cancel(cause)
	// Complete on this same goroutine before waiting for a mirrored
	// cancellation or permitting any further endpoint progress.
	call.complete([]LocationCandidate{{
		Name: "late-provider-answer", Address: udpEndpointTestAddr(peer), Transport: TransportUDP,
	}}, nil)
	got := endpointAwait(t, results)
	if got.Count != 0 || !errors.Is(got.Err, cause) {
		t.Errorf("deferred provider completed after caller cancellation = %+v; want %v", got, cause)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, results)
}

func TestStatelessCancelInContinuationCallbackStopsAlternateUDP(t *testing.T) {
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	first := LocationCandidate{Name: "unavailable-tcp", Address: peerAddr, Transport: TransportTCP}
	alternate := LocationCandidate{Name: "alternate-udp", Address: peerAddr, Transport: TransportUDP}
	if err := e.SetLocationProvider(func(_ context.Context, _ RouteTarget, complete func([]LocationCandidate, error)) {
		complete([]LocationCandidate{first, alternate}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("caller canceled while considering continuation")
	out := statelessRequestFixture(t, e, "sip:cancel-continuation.example.test", nil)
	original := out.Message()
	results := make(chan statelessTestCompletion, 3)
	result, pending, err := e.SendRequest(ctx, out, StatelessOptions{}, func(view *SendContext, result StatelessResult) bool {
		results <- captureStatelessCompletion(view, result, "cancel-in-attempt")
		cancel(cause)
		return true
	})
	if err != nil || pending || result.Err == nil || result.Count != 0 || out.Message() != nil {
		t.Errorf("canceled continuation submission = %+v, pending %t, %v; submitted owned %t", result, pending, err, out.Message() != nil)
	}
	got := statelessInlineValue(t, results)
	if got.result.Candidate != first || !got.result.CanContinue || got.result.Err == nil ||
		got.result.Count != 0 || got.message != original {
		t.Fatalf("initial unsuccessful candidate result = %+v; want failed TCP attempt with continuation opportunity", got)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, results)
}

func TestStatelessNamedZeroTTLRejectsBeforeLocation(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	calls := locationTestDeferred(t, e, 2)
	const target = "sip:named-ttl.example.test;transport=udp;ttl=0"
	uri := routeTestURI(t, []byte(target))
	sipURI, _ := uri.AsSIPURI()
	if ttl, present := sipURI.TTL(); ttl != 0 || !present {
		t.Fatal("fixture did not preserve the explicit zero TTL")
	}

	const originalTarget = "sip:ordinary-request.example.test"
	out := statelessRequestFixture(t, e, originalTarget, nil)
	row := "<" + target + ";lr>"
	if err := out.Message().AppendHeader(preparationHeader(t, "Route", []byte(row))); err != nil {
		t.Fatal(err)
	}
	original := out.Message()
	structured := make(chan StatelessResult, 1)
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(_ *SendContext, result StatelessResult) bool {
		structured <- result
		return true
	})
	if !errors.Is(err, ErrUnsuitableTransport) || pending || result != (TransportSendResult{}) || out.Message() != original {
		t.Errorf("structured submission of named TTL request = %+v, pending %t, %v; caller owns original %t", result, pending, err, out.Message() == original)
	} else {
		requireRequestRouteShape(t, original, originalTarget, row)
	}

	raw := make(chan TransportSendResult, 1)
	result, pending, err = e.SendRawURI(t.Context(), []byte{'x', 0}, uri, RawSendOptions{}, func(result TransportSendResult) { raw <- result })
	if !errors.Is(err, ErrUnsuitableTransport) || pending || result != (TransportSendResult{}) {
		t.Errorf("raw submission of named TTL URI = %+v, pending %t, %v", result, pending, err)
	}
	endpointQuiet(t, calls)
	endpointQuiet(t, structured)
	endpointQuiet(t, raw)
}

type statelessTestHookError struct {
	isCalls atomic.Int32
}

func (*statelessTestHookError) Error() string { return "application rejected transmit" }

func (e *statelessTestHookError) Is(error) bool {
	e.isCalls.Add(1)
	return false
}

func TestStatelessUDPTransmitHookErrorIsNotInspectedDuringSettlement(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const moduleName = "veto-UDP-with-application-error"
	veto := new(statelessTestHookError)
	registerEndpointDispatchTest(t, e, Module{
		Name: moduleName, TransmitRequest: func(*SendContext) error { return veto },
	})
	out := statelessRequestFixture(t, e, "sip:"+udpEndpointTestAddr(peer).String()+";transport=udp", nil)
	completions := make(chan StatelessResult, 2)
	result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{}, func(_ *SendContext, result StatelessResult) bool {
		completions <- result
		return false
	})
	got := statelessInlineValue(t, completions)
	if calls := veto.isCalls.Load(); calls != 0 {
		t.Errorf("settling the UDP attempt called the application's Is method %d times", calls)
	}
	if err != nil || pending || result.Count != 0 || out.Message() != nil ||
		got.TransportSendResult != result || got.CanContinue {
		t.Fatalf("UDP veto admission = %+v, pending %t, %v; submitted owned %t; callback %+v",
			result, pending, err, out.Message() != nil, got)
	}
	var wrapped *EndpointError
	if !errors.As(result.Err, &wrapped) || wrapped.Module != moduleName || wrapped.Unwrap() != veto { //nolint:errorlint // The wrapper must retain the original module veto.
		t.Fatalf("UDP veto lost its module and original error: %v", result.Err)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, completions)
}
