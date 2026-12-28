package endpoint

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func routeTestURI(t *testing.T, src []byte) *sip.URI {
	t.Helper()
	uri, err := sip.ParseURI(src, sip.URIParseOptions{})
	if uri == nil || err != nil {
		t.Fatalf("ParseURI(%q) = %v, %v", src, uri, err)
	}
	return uri
}

func routeTestRequest(t *testing.T, e *Endpoint, target string, rows ...string) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.TargetText = []byte(target)
	out := preparationSend(t, e, spec)
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	fillLoopRequestVia(t, out)
	for _, row := range rows {
		headers, err := sip.ParseHeaderList(nil, []byte("Route: "+row+"\r\n"), sip.HeaderListOptions{StopOnError: true})
		if err != nil || len(headers) == 0 {
			t.Fatalf("parse test Route %q = %v, %v", row, headers, err)
		}
		for _, header := range headers {
			if err := out.Message().AppendHeader(header); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

func routeTestRequestLine(t *testing.T, m *sip.Message) string {
	t.Helper()
	var dst [1024]byte
	n, err := m.RequestURI().WriteToBuffer(dst[:], sip.SIPURIWriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return string(dst[:n])
}

func requireRequestRouteShape(t *testing.T, m *sip.Message, target string, rows ...string) {
	t.Helper()
	if got := routeTestRequestLine(t, m); got != target {
		t.Errorf("Request-URI = %q; want %q", got, target)
	}
	if got := preparedValues(m, sip.HeaderRoute); !slices.Equal(got, rows) {
		t.Errorf("ordered Route values = %q; want %q", got, rows)
	}
}

func TestRouteStrictGroupedPreparationRestoresOnce(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		target  = "sip:callee.example.test;transport=udp"
		first   = "<sip:strict.example.test:5071;transport=tcp;maddr=relay.example.test>;lr;extension=one"
		next    = "<sip:next.example.test;lr;transport=udp>"
		spare   = "<sip:spare.example.test;lr>"
		newURI  = "sip:strict.example.test:5071;transport=tcp;maddr=relay.example.test"
		oldTail = "<" + target + ">"
	)
	out := routeTestRequest(t, e, target, first+", "+next, spare)
	m := out.Message()
	options := RequestRouteOptions{}
	want := RouteTarget{Host: "relay.example.test", ReferenceHost: "strict.example.test", Port: 5071, Transport: TransportTCP.Info()}

	before := bytes.Clone(encodePrepared(t, m))
	if got, err := out.InspectRequestRoute(options); err != nil || got != want {
		t.Fatalf("inspect original = %+v, %v; want %+v", got, err, want)
	}
	requireRequestRouteShape(t, m, target, first, next, spare)
	if wire := encodePrepared(t, m); !bytes.Equal(wire, before) {
		t.Fatalf("inspection changed request wire: %q", wire)
	}
	if got, err := out.PrepareRequestRoute(options); err != nil || got != want {
		t.Fatalf("prepare strict = %+v, %v; want %+v", got, err, want)
	}
	requireRequestRouteShape(t, m, newURI, next, spare, oldTail)
	if got, err := out.InspectRequestRoute(options); err != nil || got.Host != "next.example.test" || got.Transport != TransportUDP.Info() {
		t.Fatalf("inspect changed Route set = %+v, %v", got, err)
	}
	retained := out.Retain()
	if retained == nil {
		t.Fatal("strict request retain failed")
	}
	defer retained.Release()
	if got, err := retained.PrepareRequestRoute(options); err != nil || got != want {
		t.Fatalf("repeat prepare via retained handle = %+v, %v; want %+v", got, err, want)
	}
	requireRequestRouteShape(t, m, newURI, next, spare, oldTail)
	x, err := sip.NewGenericHeader([]byte("X-Route-Test"), []byte("survives restore"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(x); err != nil {
		t.Fatal(err)
	}
	if restored, err := retained.RestoreRequestRoute(); !restored || err != nil {
		t.Fatalf("restore across retained handle = %t, %v", restored, err)
	}
	requireRequestRouteShape(t, m, target, first, next, spare)
	if _, h, ok := m.FindHeaderByName([]byte("X-Route-Test"), nil, 0); !ok || string(h.Value()) != "survives restore" {
		t.Fatalf("unrelated field after restore = %q, present %t", h.Value(), ok)
	}
	if restored, err := out.RestoreRequestRoute(); restored || err != nil {
		t.Fatalf("second restore = %t, %v", restored, err)
	}
	requireRequestRouteShape(t, m, target, first, next, spare)
}

func TestRouteStrictEqualURIsAndCallerEdit(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		target = "sip:equal.example.test"
		first  = "<" + target + ">;position=first"
		next   = "<sip:next.example.test;lr>"
		edited = "<sip:caller-edited.example.test;lr>"
	)
	out := routeTestRequest(t, e, target, first, next)
	m := out.Message()
	options := RequestRouteOptions{}
	if dest, err := out.PrepareRequestRoute(options); err != nil || dest.Host != "equal.example.test" {
		t.Fatalf("strict prepare for equal URI = %+v, %v", dest, err)
	}
	requireRequestRouteShape(t, m, target, next, "<"+target+">")
	index, _, ok := m.FindHeaderByType(sip.HeaderRoute, 0)
	if !ok {
		t.Fatal("first remaining Route is missing")
	}
	if err := m.ReplaceHeader(index, preparationHeader(t, "Route", []byte(edited))); err != nil {
		t.Fatal(err)
	}
	if restored, err := out.RestoreRequestRoute(); restored || !errors.Is(err, ErrRouteChanged) {
		t.Fatalf("stale restore = %t, %v", restored, err)
	}
	requireRequestRouteShape(t, m, target, edited, "<"+target+">")
	if got, err := out.InspectRequestRoute(options); err != nil || got.Host != "caller-edited.example.test" {
		t.Fatalf("inspection after caller edit = %+v, %v", got, err)
	}
}

func TestRouteLooseNoRouteAndUnsupportedForms(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		sipTarget  = "sip:original.example.test;transport=udp"
		telTarget  = "tel:+12125551212"
		looseRoute = "<sip:loose.example.test;lr>"
	)
	for _, tc := range []struct {
		name, target, host string
		rows               []string
		transport          TransportType
		err                error
	}{
		{name: "no-route", target: sipTarget, host: "original.example.test", transport: TransportUDP},
		{name: "loose", target: sipTarget, host: "loose.example.test", rows: []string{looseRoute}},
		{name: "telephone-no-route", target: telTarget, err: ErrMissingRouteSet},
		{name: "telephone-via-loose", target: telTarget, host: "loose.example.test", rows: []string{looseRoute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := routeTestRequest(t, e, tc.target, tc.rows...)
			wire := encodePrepared(t, out.Message())
			for _, operation := range []struct {
				name string
				run  func(RequestRouteOptions) (RouteTarget, error)
			}{
				{"inspect", out.InspectRequestRoute},
				{"prepare", out.PrepareRequestRoute},
			} {
				got, err := operation.run(RequestRouteOptions{})
				if !errors.Is(err, tc.err) || got.Host != tc.host || got.Transport != tc.transport.Info() {
					t.Fatalf("%s = %+v, %v; want host %q, transport %v and error %v", operation.name, got, err, tc.host, tc.transport, tc.err)
				}
			}
			requireRequestRouteShape(t, out.Message(), tc.target, tc.rows...)
			if got := encodePrepared(t, out.Message()); !bytes.Equal(got, wire) {
				t.Fatalf("route operations changed original wire: %q", got)
			}
			if restored, err := out.RestoreRequestRoute(); restored || err != nil {
				t.Fatalf("restore without strict rewrite = %t, %v", restored, err)
			}
		})
	}
	t.Run("unsupported-first-does-not-skip", func(t *testing.T) {
		out := routeTestRequest(t, e, sipTarget)
		m := out.Message()
		first, err := sip.NewGenericHeader([]byte("Route"), []byte("<tel:+12125551212>"))
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range []sip.Header{first, preparationHeader(t, "Route", []byte(looseRoute))} {
			if err := m.AppendHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		for _, run := range []func(RequestRouteOptions) (RouteTarget, error){out.InspectRequestRoute, out.PrepareRequestRoute} {
			if _, err := run(RequestRouteOptions{}); !errors.Is(err, ErrInvalidRoute) {
				t.Fatalf("first TEL Route = %v", err)
			}
		}
		last := m.HeaderCount() - 2
		got, ok := m.HeaderAt(last)
		if !ok || string(got.Value()) != "<tel:+12125551212>" {
			t.Fatalf("failed preparation rewrote first Route: %q, present %t", got.Value(), ok)
		}
		requireRequestRouteShape(t, m, sipTarget, looseRoute)
	})
}

func TestRouteHiddenProfilePreservesInMemoryAndClone(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	const (
		target  = "sip:origin.example.test"
		first   = "<sip:hidden.example.test;HiDe>"
		second  = "<sip:visible.example.test;lr;hide>"
		nextHop = "sip:hidden.example.test;HiDe"
	)
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			out := routeTestRequest(t, e, target, first+", "+second)
			m := out.Message()
			if wire := encodePrepared(t, m); !bytes.Contains(wire, []byte(first)) {
				t.Fatalf("ordinary encoding omitted first Route: %q", wire)
			}
			options := RequestRouteOptions{EnableHiddenRoutes: enabled}
			if got, err := out.PrepareRequestRoute(options); err != nil || got.Host != "hidden.example.test" {
				t.Fatalf("hidden candidate = %+v, %v", got, err)
			}
			if enabled {
				requireRequestRouteShape(t, m, target, first, second)
			} else {
				requireRequestRouteShape(t, m, nextHop, second, "<"+target+">")
			}
			clone, err := m.Clone()
			if err != nil {
				t.Fatal(err)
			}
			for _, message := range []*sip.Message{m, clone} {
				wire := encodePrepared(t, message)
				if !bytes.Contains(wire, []byte(second)) || bytes.Contains(wire, []byte(first)) {
					t.Fatalf("hidden preparation wire = %q", wire)
				}
				if enabled && bytes.Contains(wire, []byte("hidden.example.test")) {
					t.Fatalf("locally omitted item leaked onto wire: %q", wire)
				}
			}
		})
	}
}

func TestRouteAttachedTransportValidation(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	loop := startTestLoop(t, e, nil)
	held := loop.Retain()
	if held == nil {
		t.Fatal("Retain local loop failed")
	}
	defer held.Release()
	options := RequestRouteOptions{Transport: held}

	out := routeTestRequest(t, e, "sip:example.test")
	before := routeTestRefCount(loop)
	if got, err := out.InspectRequestRoute(options); err != nil || got.Host != "example.test" || got.Transport != TransportUnspecified.Info() {
		t.Fatalf("inspection with selected loop = %+v, %v", got, err)
	}
	if got, err := out.PrepareRequestRoute(options); err != nil || got.Host != "example.test" || got.Transport != loop.Info() {
		t.Fatalf("preparation with selected loop = %+v, %v; want loop %+v", got, err, loop.Info())
	}
	if after := routeTestRefCount(loop); after != before {
		t.Fatalf("selected preparation changed loop holds from %d to %d", before, after)
	}
	requireRequestRouteShape(t, out.Message(), "sip:example.test")

	for _, row := range []string{"<sip:hop.example.test;transport=tcp>", "<sip:hop.example.test;lr;transport=tcp>"} {
		t.Run("protocol-mismatch/"+row, func(t *testing.T) {
			const target = "sip:target.example.test"
			out := routeTestRequest(t, e, target, row)
			if got, err := out.InspectRequestRoute(options); err != nil || got.Transport != TransportTCP.Info() {
				t.Fatalf("current hop inspection with mismatched selected loop = %+v, %v", got, err)
			}
			if _, err := out.PrepareRequestRoute(options); !errors.Is(err, ErrUnsuitableTransport) {
				t.Fatalf("preparing route with mismatched transport = %v", err)
			}
			requireRequestRouteShape(t, out.Message(), target, row)
		})
	}
	t.Run("numeric-family-mismatch", func(t *testing.T) {
		tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
		const target = "sip:target.example.test"
		const strict = "<sip:[2001:db8::1]>"
		out := routeTestRequest(t, e, target, strict)
		if _, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: tr}); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("preparing IPv6 strict route on IPv4 UDP = %v", err)
		}
		requireRequestRouteShape(t, out.Message(), target, strict)
	})
}

func TestRouteSecurePreferenceAndSendAdmission(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tc := range []struct {
		name, target, route, host string
		disable                   bool
		want                      TransportType
	}{
		{name: "default-SIPS", target: "sips:callee.example.test", host: "callee.example.test", want: TransportTLS},
		{name: "selected-SIPS", target: "sip:callee.example.test", route: "<sips:hop.example.test;lr>", host: "hop.example.test", want: TransportTLS},
		{name: "selected-SIPS-disabling-helper", target: "sip:callee.example.test", route: "<sips:hop.example.test;lr>", host: "hop.example.test", disable: true, want: TransportTLS},
		{name: "original-SIPS-for-SIP-hop", target: "sips:callee.example.test", route: "<sip:hop.example.test;transport=tcp>", host: "hop.example.test", want: TransportTLS},
		{name: "original-SIPS-disabling-helper", target: "sips:callee.example.test", route: "<sip:hop.example.test;transport=tcp>", host: "hop.example.test", disable: true, want: TransportTCP},
		{name: "disabled-helper-without-URI-preference", target: "sips:callee.example.test", route: "<sip:hop.example.test;lr>", host: "hop.example.test", disable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var routes []string
			if tc.route != "" {
				routes = []string{tc.route}
			}
			out := routeTestRequest(t, e, tc.target, routes...)
			options := RequestRouteOptions{DisableAutomaticTLS: tc.disable}
			for _, run := range []func(RequestRouteOptions) (RouteTarget, error){out.InspectRequestRoute, out.PrepareRequestRoute} {
				if got, err := run(options); err != nil || got.Host != tc.host || got.Transport != tc.want.Info() || !got.RequireSecure {
					t.Fatalf("secure route = %+v, %v; want %q via %v and secure constraint", got, err, tc.host, tc.want)
				}
			}
		})
	}
	t.Run("original-security-survives-strict-rewrite", func(t *testing.T) {
		tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
		peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
		const orig = "sips:callee.example.test"
		const strict = "<sip:strict.example.test;transport=udp>"
		out := routeTestRequest(t, e, orig, strict)
		options := RequestRouteOptions{DisableAutomaticTLS: true}
		if _, err := out.PrepareRequestRoute(RequestRouteOptions{DisableAutomaticTLS: true, Transport: tr}); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("secure route preparation with UDP selection = %v", err)
		}
		requireRequestRouteShape(t, out.Message(), orig, strict)
		if got, err := out.PrepareRequestRoute(options); err != nil || got.Transport != TransportUDP.Info() || !got.RequireSecure {
			t.Fatalf("secure strict URI with preference disabled = %+v, %v", got, err)
		}
		m := out.Message()
		requireRequestRouteShape(t, m, "sip:strict.example.test;transport=udp", "<"+orig+">")
		clone, err := m.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if !m.RequiresSecureRoute() || !clone.RequiresSecureRoute() {
			t.Fatal("strict rewrite lost original secure target in the message or its clone")
		}
		done := make(chan TransportSendResult, 1)
		result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), func(_ *SendContext, result TransportSendResult) { done <- result })
		if !errors.Is(err, ErrUnsuitableTransport) || pending || result != (TransportSendResult{}) || out.Message() != m {
			t.Fatalf("explicit UDP admission = %+v, pending %t, %v; message retained %t", result, pending, err, out.Message() == m)
		}
		endpointQuiet(t, done)
		requireEndpointUDPQuiet(t, peer)
	})
}

const routeTestLowerVia = "SIP/2.0/UDP lower.example.test:5090;branch=z9hG4bK-lower;received=198.51.100.77;rport=5095"

func routeTestObservedRequest(top string) []byte {
	return []byte("OPTIONS sip:server@example.test SIP/2.0\r\n" +
		"Via: " + top + ";branch=z9hG4bK-top\r\nVia: " + routeTestLowerVia + "\r\n" +
		"From: <sip:client@example.test>;tag=route-source\r\n" +
		"To: <sip:server@example.test>\r\n" +
		"Call-ID: route-test@example.test\r\nCSeq: 37 OPTIONS\r\nContent-Length: 0\r\n\r\n")
}

func routeTestVia(in *ReceiveContext) []sip.Header {
	var vias []sip.Header
	msg := in.Message()
	for i := range msg.HeaderCount() {
		h, _ := msg.HeaderAt(i)
		if h.Type() == sip.HeaderVia {
			vias = append(vias, h)
		}
	}
	return vias
}

func routeTestRefCount(tr *Transport) int {
	r := &tr.state.resource
	return r.RefCount()
}

type routeTestObservation struct {
	target        ResponseRoute
	routeErr      error
	transport     *Transport
	selected      *Transport
	transportInfo TransportInfo
	peer          netip.AddrPort
	scopeErr      error
	before        int
	during        int
	after         int
	received      string
	rportState    sip.ViaRPortState
	rportValue    uint16
	lower         string
	topBefore     string
	topAfter      string
	held          *FrameRef
	holdErr       error
	clone         *ReceiveContext
	cloneErr      error
}

var errRouteTestCallbackResult = errors.New("response flow callback result")

func observeResponseRoute(in *ReceiveContext, retain bool) routeTestObservation {
	var out routeTestObservation
	out.transport = in.Transport()
	out.transportInfo = out.transport.Info()
	vias := routeTestVia(in)
	if len(vias) == 2 {
		out.topBefore = string(vias[0].Value())
		out.lower = string(vias[1].Value())
		if via, ok := vias[0].Via(); ok {
			out.received = string(via.Received())
			out.rportState, out.rportValue = via.RPort()
		}
	}
	out.before = routeTestRefCount(out.transport)
	out.target, out.routeErr = in.ResponseRoute()
	out.scopeErr = in.WithResponseTransport(func(tr *Transport, peer netip.AddrPort) error {
		out.selected, out.peer = tr, peer
		out.during = routeTestRefCount(tr)
		return errRouteTestCallbackResult
	})
	out.after = routeTestRefCount(out.transport)
	if vias = routeTestVia(in); len(vias) == 2 {
		out.topAfter = string(vias[0].Value())
	}
	out.held, out.holdErr = in.HoldFrame()
	if retain {
		out.clone, out.cloneErr = in.Clone()
	}
	return out
}

func requireObservedResponseRoute(t *testing.T, got routeTestObservation, transport *Transport, wire []byte, target RouteTarget, immediate netip.AddrPort, received string, rportState sip.ViaRPortState, rportValue uint16) {
	t.Helper()
	if got.transport == nil || (transport != nil && got.transport != transport) || got.transportInfo != target.Transport {
		t.Errorf("receiving transport = %p %+v; expected %p %+v", got.transport, got.transportInfo, transport, target.Transport)
	}
	if got.routeErr != nil || got.target.Target != target || got.target.ImmediatePeer != immediate {
		t.Errorf("response route = %+v, %v; want target %+v and immediate %v", got.target, got.routeErr, target, immediate)
	}
	if got.received != received || got.rportState != rportState || got.rportValue != rportValue || got.lower != routeTestLowerVia {
		t.Errorf("observed Via = received %q, rport %v/%d, lower %q; want %q, %v/%d, %q", got.received, got.rportState, got.rportValue, got.lower, received, rportState, rportValue, routeTestLowerVia)
	}
	if got.topBefore == "" || got.topAfter != got.topBefore {
		t.Errorf("response route calculation changed logical Via %q to %q", got.topBefore, got.topAfter)
	}
	if got.before != got.after {
		t.Errorf("response borrow changed reference count from %d to %d", got.before, got.after)
	}
	if immediate.IsValid() {
		if got.selected != got.transport || got.peer != immediate || got.before != got.during || !errors.Is(got.scopeErr, errRouteTestCallbackResult) {
			t.Errorf("immediate callback = %p, %v, refs %d, err %v; want %p, %v, refs %d and callback result", got.selected, got.peer, got.during, got.scopeErr, got.transport, immediate, got.before)
		}
	} else if got.selected != nil || got.peer.IsValid() || !errors.Is(got.scopeErr, ErrTransportUnavailable) {
		t.Errorf("callback without immediate route = %p, %v, %v", got.selected, got.peer, got.scopeErr)
	}
	if got.held == nil || got.holdErr != nil {
		t.Fatalf("receive frame hold = %v, %v", got.held, got.holdErr)
	}
	frame := got.held.FrameBytes()
	if !bytes.Equal(frame, wire) || cap(frame) != len(wire) {
		t.Errorf("original held frame = %q with cap %d; expected original %q", frame, cap(frame), wire)
	}
}

func TestRouteObservedUDPViaAndResponsePrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, network, top, targetHost, reference string
		port, rport                               uint16
		rportState                                sip.ViaRPortState
		immediate, clone                          bool
	}{
		{name: "bare-rport", network: "udp4", top: "SIP/2.0/UDP advertised.example.test:5071;rport", reference: "advertised.example.test", port: 5071, rportState: sip.ViaRPortNumbered, immediate: true, clone: true},
		{name: "matching-numeric-without-rport", network: "udp4", top: "SIP/2.0/UDP 127.0.0.1", reference: "127.0.0.1", port: 5060},
		{name: "advertised-port-without-rport", network: "udp4", top: "SIP/2.0/UDP named.example.test:5071", reference: "named.example.test", port: 5071},
		{name: "numbered-rport", network: "udp4", top: "SIP/2.0/UDP named.example.test:5071;rport=5072", reference: "named.example.test", port: 5071, rportState: sip.ViaRPortNumbered, rport: 5072, immediate: true},
		{name: "maddr-before-rport", network: "udp4", top: "SIP/2.0/UDP named.example.test:5071;maddr=239.1.2.3;rport", targetHost: "239.1.2.3", reference: "named.example.test", port: 5071, rportState: sip.ViaRPortNumbered},
		{name: "ipv6", network: "udp6", top: "SIP/2.0/UDP [2001:db8::1]:5071;received=2001:db8::2;rport", reference: "2001:db8::1", port: 5071, rportState: sip.ViaRPortNumbered, immediate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bind, typ := udpEndpointTestBind, TransportUDP
			if tc.network == "udp6" {
				bind, typ = netip.MustParseAddrPort("[::1]:0"), TransportUDP6
			}
			peer := udpEndpointTestSocket(t, tc.network, bind)
			peerAddr := udpEndpointTestAddr(peer)
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			observations := make(chan routeTestObservation, 1)
			registerEndpointDispatchTest(t, e, Module{Name: "response-route", ReceiveRequest: func(in *ReceiveContext) bool {
				observations <- observeResponseRoute(in, tc.clone)
				return true
			}})
			tr := startEndpointUDPTest(t, e, bind, UDPOptions{})
			wire := routeTestObservedRequest(tc.top)
			writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
			got := endpointAwait(t, observations)
			if got.held != nil {
				defer got.held.Release()
			}
			if got.clone != nil {
				defer got.clone.Release()
			}
			host := tc.targetHost
			if host == "" {
				host = peerAddr.Addr().String()
			}
			target := RouteTarget{Host: host, ReferenceHost: tc.reference, Port: tc.port, Transport: typ.Info()}
			var immediate netip.AddrPort
			if tc.immediate {
				immediate = peerAddr
			}
			rport := tc.rport
			if tc.rportState == sip.ViaRPortNumbered && rport == 0 {
				rport = peerAddr.Port()
			}
			requireObservedResponseRoute(t, got, tr, wire, target, immediate, peerAddr.Addr().String(), tc.rportState, rport)
			if tc.clone {
				if got.clone == nil || got.cloneErr != nil {
					t.Fatalf("retaining response scope = %v, %v", got.clone, got.cloneErr)
				}
				if cloned, err := got.clone.ResponseRoute(); err != nil || cloned != got.target {
					t.Fatalf("owned response scope route = %+v, %v; want %+v", cloned, err, got.target)
				}
				if err := got.clone.WithResponseTransport(func(selected *Transport, to netip.AddrPort) error {
					if selected.state != tr.state || to != immediate {
						t.Errorf("owned response scope did not borrow the incoming flow for %v", immediate)
					}
					return errRouteTestCallbackResult
				}); !errors.Is(err, errRouteTestCallbackResult) {
					t.Fatalf("owned response scope callback error = %v", err)
				}
				// Drain the originating receive hold before counting only
				// the references that the withdrawn response scope can use.
				if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
					t.Fatal(err)
				}
				if err := tr.RestartUDP(UDPRestartOptions{}); err != nil {
					t.Fatal(err)
				}
				if err := tr.Shutdown(); err != nil {
					t.Fatal(err)
				}
				refs := routeTestRefCount(tr)
				if err := got.clone.WithResponseTransport(func(selected *Transport, to netip.AddrPort) error {
					if selected == tr || selected.state != tr.state || to != immediate || routeTestRefCount(selected) != refs {
						t.Errorf("withdrawn response flow received %p, peer %v with %d references; want scoped incoming flow, %v and %d references",
							selected, to, routeTestRefCount(selected), immediate, refs)
					}
					return errRouteTestCallbackResult
				}); !errors.Is(err, errRouteTestCallbackResult) {
					t.Fatalf("response scope failed using the withdrawn flow it keeps live: %v", err)
				}
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if got.target.Target != target || got.target.ImmediatePeer != immediate || !bytes.Equal(got.held.FrameBytes(), wire) {
				t.Fatal("owned route and frame should survive endpoint close")
			}
		})
	}
}

func TestRouteObservedReliableResponsePrecedesUDPParameters(t *testing.T) {
	for _, tc := range []struct {
		name      string
		typ       TransportType
		viaPrefix string
		port      uint16
		rport     uint16
		bare      bool
	}{
		{name: "tcp-bare-rport", typ: TransportTCP, viaPrefix: "SIP/2.0/TCP", port: 5071, bare: true},
		{name: "tcp-default-port", typ: TransportTCP, viaPrefix: "SIP/2.0/TCP", port: 5060, bare: true},
		{name: "tls-default-port", typ: TransportTLS, viaPrefix: "SIP/2.0/TLS", port: 5061, rport: 5072},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			t.Cleanup(func() { _ = e.Close() })
			observations := make(chan routeTestObservation, 1)
			registerEndpointDispatchTest(t, e, Module{Name: "reliable-response-route", ReceiveRequest: func(in *ReceiveContext) bool {
				observations <- observeResponseRoute(in, false)
				return true
			}})
			const host = "stream-sent-by.example.test"
			sentBy := host
			if tc.port == 5071 {
				sentBy += ":5071"
			}
			top := tc.viaPrefix + " " + sentBy + ";maddr=239.1.2.3;rport"
			if !tc.bare {
				top += "=" + strconv.Itoa(int(tc.rport))
			}
			wire := routeTestObservedRequest(top)
			var raw *net.TCPConn
			if tc.typ == TransportTCP {
				listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
				raw = tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
				tcpEndpointRawWrite(t, raw, wire)
			} else {
				ca := newSIPTLSAuthority(t, "Response route CA")
				cert := ca.issue(t, 42, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
				listener := startEndpointTLSTest(t, e, tcpEndpointTestBind, TLSListenerOptions{
					Server: TLSServerOptions{Certificate: cert},
				})
				raw = tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
				if err := raw.SetDeadline(time.Now().Add(endpointTestWait)); err != nil {
					t.Fatal(err)
				}
				secure := tls.Client(raw, &tls.Config{RootCAs: ca.trust(), ServerName: sipTLSIdentity, MinVersion: tls.VersionTLS12})
				if n, err := secure.Write(wire); n != len(wire) || err != nil {
					t.Fatalf("standard TLS peer write = %d, %v; want %d", n, err, len(wire))
				}
			}
			peerAddr := raw.LocalAddr().(*net.TCPAddr).AddrPort()
			got := endpointAwait(t, observations)
			if got.held != nil {
				defer got.held.Release()
			}
			want := RouteTarget{Host: peerAddr.Addr().String(), ReferenceHost: host, Port: tc.port, Transport: tc.typ.Info(), RequireSecure: tc.typ == TransportTLS}
			rport := tc.rport
			if tc.bare {
				rport = peerAddr.Port()
			}
			requireObservedResponseRoute(t, got, nil, wire, want, peerAddr, peerAddr.Addr().String(), sip.ViaRPortNumbered, rport)
		})
	}
}

func TestRouteResponseFlowTracksUDPSocketAcrossRestart(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	clones := make(chan *ReceiveContext, 1)
	registerEndpointDispatchTest(t, e, Module{Name: "restart-response-flow", ReceiveRequest: func(in *ReceiveContext) bool {
		clone, _ := in.Clone()
		clones <- clone
		return true
	}})
	originalPublication := PublishedAddress{Host: "old-publication.example.test", Port: 5093}
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: originalPublication})
	original := tr.LocalAddr()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	nextLocal := udpEndpointTestAddr(replacement)
	nextPublication := PublishedAddress{Host: "new-publication.example.test", Port: 5094}
	peerAddr := udpEndpointTestAddr(peer)
	wire := routeTestObservedRequest("SIP/2.0/UDP sender.example.test:5071;rport")
	writeEndpointUDPTest(t, peer, original, wire)
	in := endpointAwait(t, clones)
	if in == nil {
		t.Fatal("original receive scope was not cloned")
	}
	defer in.Release()
	before, err := in.ResponseRoute()
	if err != nil || before.ImmediatePeer != peerAddr {
		t.Fatalf("original response route = %+v, %v; want peer %v", before, err, peerAddr)
	}

	if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := tr.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if tr.LocalAddr() != original || tr.PublishedAddr() != originalPublication {
		t.Fatalf("retained restart local %v, publication %+v; want %v, %+v", tr.LocalAddr(), tr.PublishedAddr(), original, originalPublication)
	}
	if got, err := in.ResponseRoute(); err != nil || got != before {
		t.Fatalf("retained restart response route = %+v, %v; want %+v", got, err, before)
	}
	sendResponse := func(in *ReceiveContext, wantPeer *net.UDPConn, wantSource netip.AddrPort) {
		t.Helper()
		out := prepareResponse(t, e, in, 200, "OK")
		defer func() {
			if out.Message() != nil {
				out.Release()
			}
		}()
		want := encodePrepared(t, out.Message())
		err := in.WithResponseTransport(func(selected *Transport, destination netip.AddrPort) error {
			if selected.state != tr.state || destination != udpEndpointTestAddr(wantPeer) {
				t.Errorf("response scope did not borrow the incoming flow for %v", udpEndpointTestAddr(wantPeer))
			}
			result, pending, err := selected.Send(t.Context(), out, destination, nil)
			if pending || result.Err != nil || result.Count != len(want) || out.Message() != nil {
				t.Errorf("response send = %+v, pending %t, %v; message retained %t", result, pending, err, out.Message() != nil)
			}
			return err
		})
		if err != nil {
			t.Fatalf("response transport send = %v", err)
		}
		got, from := readEndpointUDPTest(t, wantPeer)
		if from != wantSource || !bytes.Equal(got, want) {
			t.Fatalf("response packet from %v = %q; want from %v = %q", from, got, wantSource, want)
		}
	}
	sendResponse(in, peer, original)

	out := prepareResponse(t, e, in, 200, "OK")
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	message := out.Message()
	request := routeTestRequest(t, e, "sip:target.example.test", "<sip:strict.example.test>")
	type staleAttempt struct {
		result      TransportSendResult
		pending     bool
		err         error
		preparation error
	}
	entered := make(chan netip.AddrPort, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	finished := make(chan staleAttempt, 1)
	joined := make(chan struct{})
	defer func() {
		release()
		endpointAwait(t, joined)
	}()
	go func() {
		defer close(joined)
		var attempt staleAttempt
		attempt.err = in.WithResponseTransport(func(selected *Transport, to netip.AddrPort) error {
			entered <- to
			<-resume
			_, attempt.preparation = request.PrepareRequestRoute(RequestRouteOptions{Transport: selected})
			var err error
			attempt.result, attempt.pending, err = selected.Send(t.Context(), out, to, nil)
			return err
		})
		finished <- attempt
	}()
	if to := endpointAwait(t, entered); to != peerAddr {
		t.Fatalf("original in-progress borrow destination = %v; want %v", to, peerAddr)
	}
	restarted := make(chan error, 1)
	go func() {
		if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
			restarted <- err
			return
		}
		restarted <- tr.RestartUDP(UDPRestartOptions{Socket: replacement, Published: &nextPublication})
	}()
	if err := endpointAwait(t, restarted); err != nil {
		t.Fatal(err)
	}
	release()
	attempt := endpointAwait(t, finished)
	if !errors.Is(attempt.err, ErrTransportUnavailable) || attempt.result != (TransportSendResult{}) || attempt.pending || out.Message() != message {
		t.Fatalf("stale send after replacement = %+v; message retained %t", attempt, out.Message() == message)
	}
	if !errors.Is(attempt.preparation, ErrUnsuitableTransport) || !errors.Is(attempt.preparation, ErrTransportUnavailable) {
		t.Fatalf("stale preparation after replacement = %v", attempt.preparation)
	}
	requireRequestRouteShape(t, request.Message(), "sip:target.example.test", "<sip:strict.example.test>")
	if tr.LocalAddr() != nextLocal || tr.PublishedAddr() != nextPublication || nextLocal == original {
		t.Fatalf("replacement local %v, publication %+v; want %v, %+v and different from %v", tr.LocalAddr(), tr.PublishedAddr(), nextLocal, nextPublication, original)
	}
	if got, err := in.ResponseRoute(); err != nil || got.Target != before.Target || got.ImmediatePeer.IsValid() {
		t.Fatalf("old response route after replacement = %+v, %v; want host candidate %+v", got, err, before.Target)
	}
	if err := in.WithResponseTransport(func(*Transport, netip.AddrPort) error {
		t.Error("old scope admitted an immediate response after socket replacement")
		return nil
	}); !errors.Is(err, ErrTransportUnavailable) {
		t.Fatalf("old scope response transport after replacement = %v", err)
	}
	requireEndpointUDPQuiet(t, peer)

	nextPeer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	writeEndpointUDPTest(t, nextPeer, nextLocal, wire)
	next := endpointAwait(t, clones)
	if next == nil {
		t.Fatal("replacement receive scope was not cloned")
	}
	defer next.Release()
	if got, err := next.ResponseRoute(); err != nil || got.Target != before.Target || got.ImmediatePeer != udpEndpointTestAddr(nextPeer) {
		t.Fatalf("new socket response route = %+v, %v; want %+v with peer %v", got, err, before.Target, udpEndpointTestAddr(nextPeer))
	}
	sendResponse(next, nextPeer, nextLocal)
}

func TestRoutePreparedDescriptorDoesNotAnnotateVia(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	var scratch sip.Scratch
	const sentBy = "descriptor.example.test"
	want := RouteTarget{Host: sentBy, ReferenceHost: sentBy, Port: 5071, Transport: TransportUDP.Info()}
	peer := netip.MustParseAddrPort("127.0.0.1:5081")
	for _, tc := range []struct {
		name, parameter string
		state           sip.ViaRPortState
		rport           uint16
		immediate       netip.AddrPort
		callbackErr     error
	}{
		{name: "without-rport", state: sip.ViaRPortAbsent, callbackErr: ErrTransportUnavailable},
		{name: "numbered-rport", parameter: ";rport=5071", state: sip.ViaRPortNumbered, rport: 5071, immediate: peer, callbackErr: errRouteTestCallbackResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := routeTestObservedRequest("SIP/2.0/UDP " + sentBy + ":5071" + tc.parameter)
			in, err := e.parseReceiveContext(source, &scratch)
			if in == nil || err != nil {
				t.Fatalf("prepare receive descriptor = %v, %v", in, err)
			}
			in.transport = tr
			in.meta.peer = peer
			got, err := in.ResponseRoute()
			if err != nil || got.Target != want || got.ImmediatePeer != tc.immediate {
				t.Fatalf("descriptor response route = %+v, %v; want %+v and immediate peer %v", got, err, want, tc.immediate)
			}
			vias := routeTestVia(in)
			if len(vias) != 2 {
				t.Fatalf("prepared descriptor Via count = %d", len(vias))
			}
			via, ok := vias[0].Via()
			state, port := via.RPort()
			if !ok || via.Received() != nil || state != tc.state || port != tc.rport ||
				!strings.Contains(string(vias[0].Value()), sentBy+":5071") || string(vias[1].Value()) != routeTestLowerVia {
				t.Fatalf("descriptor Via after calculation = %q and %q", vias[0].Value(), vias[1].Value())
			}
			if err := in.WithResponseTransport(func(selected *Transport, to netip.AddrPort) error {
				if selected.state != tr.state || to != tc.immediate {
					t.Errorf("descriptor borrowed unexpected response flow for peer %v; want %v", to, tc.immediate)
				}
				return errRouteTestCallbackResult
			}); !errors.Is(err, tc.callbackErr) {
				t.Fatalf("descriptor immediate transport = %v; want %v", err, tc.callbackErr)
			}
			clear(source)
			if _, err := e.parseReceiveContext(routeTestObservedRequest("SIP/2.0/UDP scratch-reused.example.test:5098"), &scratch); err != nil {
				t.Fatal(err)
			}
			if got.Target != want {
				t.Fatalf("prepared response host snapshot changed after scratch reuse = %+v; want %+v", got.Target, want)
			}
		})
	}
}
