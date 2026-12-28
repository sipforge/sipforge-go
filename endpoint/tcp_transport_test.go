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
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

var tcpEndpointTestBind = netip.MustParseAddrPort("127.0.0.1:0")

type tcpStateObservation struct {
	transport *Transport
	event     TransportStateEvent
	info      StreamInfo
	known     bool
	at        time.Time
}

func tcpStateObserver(events chan<- tcpStateObservation) func(*Transport, TransportStateEvent) {
	return func(tr *Transport, event TransportStateEvent) {
		info, known := tr.StreamInfo()
		events <- tcpStateObservation{tr, event, info, known, time.Now()}
	}
}

func requireTCPState(t *testing.T, events <-chan tcpStateObservation, event TransportStateEvent, direction StreamDirection) tcpStateObservation {
	t.Helper()
	got := endpointAwait(t, events)
	if got.transport == nil || !got.known || got.event != event || got.info.Direction != direction {
		t.Fatalf("TCP state event = %+v; want state event %v and direction %v", got, event, direction)
	}
	return got
}

func startEndpointTCPTest(t *testing.T, e *Endpoint, bind netip.AddrPort, options TCPListenerOptions) *TCPListener {
	t.Helper()
	l, err := e.StartTCP(bind, options)
	if l == nil || err != nil {
		t.Fatalf("StartTCP(%v) = %v, %v", bind, l, err)
	}
	return l
}

func tcpEndpointRawListener(t *testing.T, network string, bind netip.AddrPort) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(bind))
	if err != nil {
		if network == "tcp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT)) {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func tcpEndpointRawAccept(t *testing.T, l *net.TCPListener) *net.TCPConn {
	t.Helper()
	if err := l.SetDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func tcpEndpointRawDial(t *testing.T, network string, peer netip.AddrPort) *net.TCPConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), endpointTestWait)
	defer cancel()
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, network, peer.String())
	if err != nil {
		t.Fatal(err)
	}
	raw := conn.(*net.TCPConn)
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

func tcpEndpointRawWrite(t *testing.T, conn *net.TCPConn, wire []byte) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(conn, bytes.NewReader(wire)); int(n) != len(wire) || err != nil {
		t.Fatalf("loopback TCP write = %d, %v; want %d bytes", n, err, len(wire))
	}
}

func requireEndpointTCPWire(t *testing.T, conn *net.TCPConn, expected []byte) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	actual := make([]byte, len(expected))
	if n, err := io.ReadFull(conn, actual); n != len(expected) || err != nil || !bytes.Equal(actual, expected) {
		t.Fatalf("loopback TCP read = %d, %q, %v; want %q", n, actual, err, expected)
	}
}

func requireEndpointTCPClosed(t *testing.T, conn *net.TCPConn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	n, err := conn.Read(one[:])
	var timeout net.Error
	if n != 0 || err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("TCP peer did not observe transport closure: %d bytes, %v", n, err)
	}
}

func tcpEndpointWire(id string, body []byte) []byte {
	wire := fmt.Appendf(nil, "OPTIONS sip:server@example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/TCP 192.0.2.9:5070;branch=z9hG4bK-tcp\r\n"+
		"From: <sip:client@example.test>;tag=stream-source\r\n"+
		"To: <sip:server@example.test>\r\nCall-ID: %s\r\n"+
		"CSeq: 27 OPTIONS\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n", id, len(body))
	return append(wire, body...)
}

func preparedEndpointTCP(t *testing.T, e *Endpoint, id string) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.FromText = []byte("Client <sip:client@example.test>;tag=tcp-source")
	spec.CallIDText = []byte(id)
	spec.CSeq, spec.HasCSeq = 51, true
	spec.TextBody = []byte{'s', 0, 'p', 0}
	out := preparationSend(t, e, spec)
	m := out.Message()
	index, blank, found := m.FindHeaderByName([]byte("Via"), nil, 0)
	if !found || blank.Type() != sip.HeaderGeneric || len(blank.Value()) != 0 {
		t.Fatal("prepared request lacks a blank transport Via")
	}
	via := preparationHeader(t, "Via", []byte("SIP/2.0/TCP 192.0.2.9:5070;branch=z9hG4bK-send"))
	if err := m.ReplaceHeader(index, via); err != nil {
		t.Fatal(err)
	}
	return out
}

func dialTCPWithPublicationGate(t *testing.T, e *Endpoint, peer netip.AddrPort) (*Transport, <-chan error, func()) {
	t.Helper()
	result := make(chan error, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	tr, err := e.acquireTCP(peer, TCPAcquireOptions{}, true, func(ctx context.Context, active *socket.Active, network string, remote, local netip.AddrPort, finish func(error)) error {
		pending, err := active.ConnectTCP(ctx, socket.IOAsync, true, network, remote, local, func(_ *socket.Active, err error) {
			result <- err
			<-release
			finish(err)
		})
		if err == nil && !pending {
			return errors.New("test TCP connector did not start asynchronously")
		}
		return err
	})
	if err != nil || tr == nil {
		unblock()
		t.Fatalf("acquireTCP while holding publication = %v, %v", tr, err)
	}
	return tr, result, unblock
}

func TestEndpointTCPListenerBindPublicationAndInboundIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, network string
		bind          netip.AddrPort
		kind          TransportType
	}{
		{"IPv4", "tcp4", tcpEndpointTestBind, TransportTCP},
		{"IPv6", "tcp6", netip.MustParseAddrPort("[::1]:0"), TransportTCP6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use a real same-family peer as the platform capability probe.
			probe := tcpEndpointRawListener(t, tc.network, tc.bind)
			defer probe.Close()
			e := newEndpointTest(t, Config{})
			defer e.Close()
			unserved := probe.Addr().(*net.TCPAddr).AddrPort()
			if tr, err := e.AcquireTCP(unserved, TCPAcquireOptions{}); tr != nil || !errors.Is(err, ErrTransportUnavailable) {
				t.Fatalf("AcquireTCP without a factory = %v, %v", tr, err)
			}
			var invalid TCPListenerOptions
			invalid.ConnectTimeout = -time.Second
			if l, err := e.StartTCP(tc.bind, invalid); l != nil || err == nil {
				t.Fatalf("negative TCP timeout produced listener %v, %v", l, err)
			}
			implicit := startEndpointTCPTest(t, e, tc.bind, TCPListenerOptions{})
			local := implicit.LocalAddr()
			if local.Addr() != tc.bind.Addr() || local.Port() == 0 || implicit.PublishedAddr() != (PublishedAddress{Host: local.Addr().String(), Port: local.Port()}) {
				t.Fatalf("implicit TCP metadata = local %v, published %+v", local, implicit.PublishedAddr())
			}
			if l, err := e.StartTCP(local, TCPListenerOptions{}); l != nil || err == nil {
				t.Fatalf("exclusive TCP listener bind returned %v, %v", l, err)
			}
			events := make(chan tcpStateObservation, 8)
			pub := PublishedAddress{Host: "tcp-publication.example.test", Port: 5081}
			listener := startEndpointTCPTest(t, e, tc.bind, TCPListenerOptions{Published: pub, StateHandler: tcpStateObserver(events)})
			if listener.PublishedAddr() != pub || listener.LocalAddr().Addr() != tc.bind.Addr() || listener.LocalAddr().Port() == 0 || listener.LocalAddr() == local {
				t.Fatalf("explicit TCP bind and publication = %v, %+v", listener.LocalAddr(), listener.PublishedAddr())
			}
			peer := tcpEndpointRawDial(t, tc.network, listener.LocalAddr())
			connected := requireTCPState(t, events, TransportStateConnected, StreamInbound)
			observedPeer := peer.LocalAddr().(*net.TCPAddr).AddrPort()
			if connected.info.Peer != observedPeer || connected.info.State != StreamConnected || connected.info.Err != nil ||
				connected.transport.LocalAddr() != listener.LocalAddr() || connected.transport.PublishedAddr() != pub || connected.transport.Info() != tc.kind.Info() {
				t.Fatalf("accepted TCP identity = %+v, peer %v", connected, observedPeer)
			}
			held, err := e.AcquireTCP(observedPeer, TCPAcquireOptions{})
			if held == nil || err != nil || held == connected.transport || held.state != connected.transport.state {
				t.Fatalf("observed peer did not reuse accepted TCP transport: %v, %v", held, err)
			}
			defer held.Release()
			if err := implicit.Close(); err != nil {
				t.Fatal(err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			selected, err := e.AcquireTCP(observedPeer, TCPAcquireOptions{Selected: held, DisableReuse: true})
			if selected == nil || err != nil || selected.state != held.state {
				t.Fatalf("selected held stream no longer eligible after listener closure: %v, %v", selected, err)
			}
			defer selected.Release()
			if tr, err := e.AcquireTCP(unserved, TCPAcquireOptions{}); tr != nil || !errors.Is(err, ErrTransportUnavailable) {
				t.Fatalf("closed factories admitted a new unrelated outbound transport: %v, %v", tr, err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			requireEndpointTCPClosed(t, peer)
		})
	}
}

func requireTCPSendObservation(t *testing.T, got loopSendObservation, caller *SendContext, tr *Transport, destination netip.AddrPort, wire []byte, token int, want int, cause error) {
	t.Helper()
	if got.token != token || got.borrowed == nil || got.borrowed == caller || got.retained == nil || got.originalOwn ||
		got.transport != tr || !got.hasPeer || got.destination != destination || got.result.Count != want ||
		!errors.Is(got.result.Err, cause) || !bytes.Equal(got.wire, wire) || got.wireCap != len(wire) {
		t.Fatalf("TCP completion = %+v, want token %d, peer %v, count %d and error %v", got, token, destination, want, cause)
	}
}

func TestEndpointTCPPendingReuseQueueAndCallerCancellation(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{TransportOperations: 2}})
	defer e.Close()
	states := make(chan tcpStateObservation, 12)
	publication := PublishedAddress{Host: "TCP-factory.example.test", Port: 5082}
	factory := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{Published: publication, StateHandler: tcpStateObserver(states)})
	rawListener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := rawListener.Addr().(*net.TCPAddr).AddrPort()
	first, dialed, publish := dialTCPWithPublicationGate(t, e, peer)
	defer first.Release()
	defer publish()
	backendErr := endpointAwait(t, dialed)
	if backendErr != nil {
		t.Fatal(backendErr)
	}
	raw := tcpEndpointRawAccept(t, rawListener)
	if info, ok := first.StreamInfo(); !ok || info.State != StreamConnecting || info.Peer != peer || info.Direction != StreamOutbound ||
		first.LocalAddr().IsValid() || first.PublishedAddr() != publication {
		t.Fatalf("pending TCP info = %+v, present %t, pending local %v, published %+v", info, ok, first.LocalAddr(), first.PublishedAddr())
	}
	reused, err := e.AcquireTCP(peer, TCPAcquireOptions{})
	if reused == nil || err != nil || reused == first || reused.state != first.state {
		t.Fatalf("pending reuse did not acquire separate ownership of the same stream: %v, %v", reused, err)
	}
	defer reused.Release()
	canonical := first.state.borrowed
	completions := make(chan loopSendObservation, 5)
	one := preparedEndpointTCP(t, e, "queued-first")
	wireOne := encodePrepared(t, one.Message())
	result, pending, err := first.Send(t.Context(), one, netip.AddrPort{}, captureLoopCompletion(completions, one, 1))
	requireLoopPending(t, result, pending, err)
	canceled := preparedEndpointTCP(t, e, "queued-cancel")
	canceledWire := encodePrepared(t, canceled.Message())
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	result, pending, err = reused.Send(ctx, canceled, peer, captureLoopCompletion(completions, canceled, 2))
	requireLoopPending(t, result, pending, err)
	endpointQuiet(t, completions)
	if one.Message() != nil || canceled.Message() != nil {
		t.Fatal("queued TCP admissions did not consume their submitter references")
	}
	last := preparedEndpointTCP(t, e, "queued-last")
	lastOwner := last.Message()
	lastWire := encodePrepared(t, lastOwner)
	mappedPeer := netip.AddrPortFrom(netip.AddrFrom16(peer.Addr().As16()), peer.Port())
	defer func() {
		if last.Message() != nil {
			last.Release()
		}
	}()
	otherPeer := netip.AddrPortFrom(peer.Addr(), factory.LocalAddr().Port())
	result, pending, err = first.Send(t.Context(), last, otherPeer, nil)
	requireLoopRejected(t, last, lastOwner, result, pending, err, nil)
	result, pending, err = first.Send(t.Context(), last, peer, nil)
	requireLoopRejected(t, last, lastOwner, result, pending, err, ErrEndpointCapacity)

	cause := errors.New("queued TCP send canceled by fixture")
	cancel(cause)
	stopped := endpointAwait(t, completions)
	requireTCPSendObservation(t, stopped, canceled, canonical, peer, canceledWire, 2, 0, cause)
	defer stopped.retained.Release()
	if info, _ := first.StreamInfo(); info.State != StreamConnecting {
		t.Fatalf("queued cancellation incorrectly changed pending connection: %+v", info)
	}
	endpointQuiet(t, states)

	// The canceled operation's budget is charged until its callback returns.
	// Retry only a capacity rejection while settling the preceding callback.
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for {
		result, pending, err = first.Send(t.Context(), last, mappedPeer, captureLoopCompletion(completions, last, 3))
		if !errors.Is(err, ErrEndpointCapacity) {
			break
		}
		requireLoopRejected(t, last, lastOwner, result, pending, err, ErrEndpointCapacity)
		select {
		case <-deadline.C:
			t.Fatal("canceled TCP send did not release its operation charge")
		default:
			runtime.Gosched()
		}
	}
	requireLoopPending(t, result, pending, err)
	publish()
	connected := requireTCPState(t, states, TransportStateConnected, StreamOutbound)
	if connected.transport != canonical || connected.info.State != StreamConnected || connected.info.Err != nil ||
		first.LocalAddr() != raw.RemoteAddr().(*net.TCPAddr).AddrPort() || first.PublishedAddr() != publication {
		t.Fatalf("TCP publication gate produced wrong connected identity: %+v, local %v", connected, first.LocalAddr())
	}
	joined := append(bytes.Clone(wireOne), lastWire...)
	requireEndpointTCPWire(t, raw, joined)
	oneDone, lastDone := endpointAwait(t, completions), endpointAwait(t, completions)
	requireTCPSendObservation(t, oneDone, one, canonical, peer, wireOne, 1, len(wireOne), nil)
	requireTCPSendObservation(t, lastDone, last, canonical, peer, lastWire, 3, len(lastWire), nil)
	defer oneDone.retained.Release()
	defer lastDone.retained.Release()
	if oneDone.at.Before(connected.at) || lastDone.at.Before(oneDone.at) {
		t.Fatalf("TCP events out of order: connect %v, first %v, last %v", connected.at, oneDone.at, lastDone.at)
	}
	live, err := e.AcquireTCP(peer, TCPAcquireOptions{})
	if live == nil || err != nil || live == first || live.state != first.state {
		t.Fatalf("connected TCP reuse = %v, %v", live, err)
	}
	defer live.Release()
	explicit, err := e.AcquireTCP(peer, TCPAcquireOptions{Selected: first, DisableReuse: true})
	if explicit == nil || err != nil || explicit.state != first.state {
		t.Fatalf("explicit TCP selection with reuse disabled = %v, %v", explicit, err)
	}
	defer explicit.Release()
	endpointQuiet(t, completions)
}

func TestEndpointTCPRefusalSettlesPreviouslyQueuedSendOnce(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan tcpStateObservation, 8)
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	unused := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := unused.Addr().(*net.TCPAddr).AddrPort()
	if err := unused.Close(); err != nil {
		t.Fatal(err)
	}
	outbound, dialed, publish := dialTCPWithPublicationGate(t, e, peer)
	drop := sync.OnceFunc(outbound.Release)
	defer drop()
	defer publish()
	backendErr := endpointAwait(t, dialed)
	var refusal *net.OpError
	if !errors.As(backendErr, &refusal) || refusal.Op != "dial" || refusal.Timeout() {
		t.Fatalf("closed loopback peer did not refuse TCP: %v", backendErr)
	}
	out := preparedEndpointTCP(t, e, "queued-refusal")
	wire := encodePrepared(t, out.Message())
	completions := make(chan loopSendObservation, 2)
	result, pending, err := outbound.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(completions, out, 9))
	requireLoopPending(t, result, pending, err)
	endpointQuiet(t, completions)
	publish()
	failed := requireTCPState(t, states, TransportStateDisconnected, StreamOutbound)
	if failed.transport != outbound.state.borrowed || failed.info.State != StreamDisconnected || failed.info.Peer != peer || !errors.Is(failed.info.Err, backendErr) {
		t.Fatalf("refusal was not reported on original TCP transport: %+v", failed)
	}
	shutdown := requireTCPState(t, states, TransportStateShutdown, StreamOutbound)
	completed := endpointAwait(t, completions)
	requireTCPSendObservation(t, completed, out, outbound.state.borrowed, peer, wire, 9, 0, backendErr)
	completionHold := sync.OnceFunc(completed.retained.Release)
	defer completionHold()
	if shutdown.transport != failed.transport || shutdown.at.Before(failed.at) || completed.at.Before(shutdown.at) {
		t.Fatalf("TCP refusal order = disconnected %v, shutdown %v, completion %v", failed.at, shutdown.at, completed.at)
	}
	endpointQuiet(t, states)
	completionHold()
	drop()
	if event := requireTCPState(t, states, TransportStateDestroyed, StreamOutbound); event.transport != failed.transport {
		t.Fatalf("destroyed event did not identify refused transport: %+v", event)
	}
	endpointQuiet(t, completions)
	endpointQuiet(t, states)
}

type tcpFrameObservation struct {
	transport *Transport
	info      StreamInfo
	known     bool
	peer      netip.AddrPort
	hasPeer   bool
	frame     []byte
	capacity  int
	body      []byte
	available int
	datagram  int
	at        time.Time
	id        string
	hold      *FrameRef
	holdErr   error
}

func inspectTCPFrame(in *ReceiveContext) tcpFrameObservation {
	tr := in.Transport()
	info, known := tr.StreamInfo()
	peer, hasPeer := in.Peer()
	frame := in.FrameBytes()
	out := tcpFrameObservation{transport: tr, info: info, known: known, peer: peer, hasPeer: hasPeer,
		frame: bytes.Clone(frame), capacity: cap(frame), available: in.StreamBytes(), datagram: in.DatagramSize(), at: in.ReceivedAt()}
	if message, ok := in.Message().(*sip.Message); ok {
		out.id, _ = dispatchHeaderValue(message, "Call-ID")
		if body := message.Body(); body != nil {
			out.body = bytes.Clone(body.Bytes())
		}
	}
	return out
}

func requireTCPFrame(t *testing.T, got tcpFrameObservation, tr *Transport, direction StreamDirection, peer netip.AddrPort, wire, body []byte, id string) {
	t.Helper()
	if got.transport != tr || !got.known || got.info.State != StreamConnected || got.info.Direction != direction ||
		got.info.Peer != peer || !got.hasPeer || got.peer != peer || got.datagram != 0 || got.capacity != len(wire) || got.available < len(wire) ||
		got.at.IsZero() || got.id != id || !bytes.Equal(got.frame, wire) || !bytes.Equal(got.body, body) {
		t.Fatalf("TCP frame metadata or counted bytes differ: transport %p, peer %v, direction %v, id %q, frame %d, capacity %d, available %d, datagram %d, body %d",
			got.transport, got.peer, got.info.Direction, got.id, len(got.frame), got.capacity, got.available, got.datagram, len(got.body))
	}
}

func TestEndpointTCPFramingAndSharedRetainedSegments(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{FrameHolds: 3, FrameRetentionBytes: 4096, StreamReadBytes: 64 << 10}})
	defer e.Close()
	frames := make(chan tcpFrameObservation, 4)
	states := make(chan tcpStateObservation, 8)
	registerEndpointDispatchTest(t, e, Module{Name: "keep-TCP-windows", ReceiveRequest: func(in *ReceiveContext) bool {
		got := inspectTCPFrame(in)
		got.hold, got.holdErr = in.HoldFrame()
		frames <- got
		return true
	}})
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	raw := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	connected := requireTCPState(t, states, TransportStateConnected, StreamInbound)
	tr, peer := connected.transport, raw.LocalAddr().(*net.TCPAddr).AddrPort()
	firstBody, secondBody := []byte{'a', 0, 'b'}, []byte{'c', 0, 'd', 0, 'e'}
	firstWire, secondWire := tcpEndpointWire("first-segment", firstBody), tcpEndpointWire("second-segment", secondBody)
	initialPrefix := append([]byte("\r\n\r\n"), firstWire[:len(firstWire)-2]...)
	initialPrefix = append([]byte("malformed start line\r\nContent-Length: 0\r\n\r\n"), initialPrefix...)
	tcpEndpointRawWrite(t, raw, initialPrefix)
	endpointQuiet(t, frames)
	rest := append(bytes.Clone(firstWire[len(firstWire)-2:]), secondWire...)
	tcpEndpointRawWrite(t, raw, rest)
	first, second := endpointAwait(t, frames), endpointAwait(t, frames)
	for _, got := range []tcpFrameObservation{first, second} {
		if got.hold != nil {
			defer got.hold.Release()
		}
	}
	requireTCPFrame(t, first, tr, StreamInbound, peer, firstWire, firstBody, "first-segment")
	requireTCPFrame(t, second, tr, StreamInbound, peer, secondWire, secondBody, "second-segment")
	if first.available > len(firstWire)+len(secondWire) || second.available != len(secondWire) {
		t.Fatalf("TCP decoder leaked bytes across frame windows: available counts %d and %d", first.available, second.available)
	}
	if first.hold == nil || second.hold == nil || first.holdErr != nil || second.holdErr != nil {
		t.Fatalf("holds of two windows in one segment exceeded one backing quota: first %v, second %v", first.holdErr, second.holdErr)
	}
	chargedBytes, chargedHolds := e.frameQuota.Usage()
	if chargedBytes != 4096 || chargedHolds != 2 {
		t.Fatalf("shared TCP segment charged %d bytes and %d frame holds", chargedBytes, chargedHolds)
	}
	t.Logf("shared TCP segment charged %d bytes for %d holds", chargedBytes, chargedHolds)
	if first.hold.Message() == second.hold.Message() {
		t.Fatal("different frames shared reusable parsed message metadata")
	}
	growthBody := bytes.Repeat([]byte{0x5a}, 12<<10)
	growthBody[len(growthBody)-1] = 0
	growthWire := tcpEndpointWire("grown-segment", growthBody)
	tcpEndpointRawWrite(t, raw, growthWire)
	large := endpointAwait(t, frames)
	requireTCPFrame(t, large, tr, StreamInbound, peer, growthWire, growthBody, "grown-segment")
	if large.hold != nil || !errors.Is(large.holdErr, ErrEndpointCapacity) {
		t.Fatalf("new backing did not observe the separate frame retention quota: %v, %v", large.hold, large.holdErr)
	}
	for _, tt := range []struct {
		hold *FrameRef
		wire []byte
		id   string
		body []byte
	}{
		{first.hold, firstWire, "first-segment", firstBody},
		{second.hold, secondWire, "second-segment", secondBody},
	} {
		m, ok := tt.hold.Message().(*sip.Message)
		if !ok || !bytes.Equal(tt.hold.FrameBytes(), tt.wire) || m.SetBody(nil) == nil || !bytes.Equal(m.Body().Bytes(), tt.body) {
			t.Fatalf("retained frame %q changed after segment replacement", tt.id)
		}
		if id, found := dispatchHeaderValue(m, "Call-ID"); !found || id != tt.id {
			t.Fatalf("retained frame parsed identity = %q, present %t; want %q", id, found, tt.id)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	requireEndpointTCPClosed(t, raw)
	if !bytes.Equal(first.hold.FrameBytes(), firstWire) || !bytes.Equal(second.hold.FrameBytes(), secondWire) {
		t.Fatal("TCP frame holding unexpectedly depended on endpoint and connection lifetime")
	}
}

func TestEndpointTCPBidirectionalDeliveryPreservesObservedPeer(t *testing.T) {
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	serverFrames, clientFrames := make(chan tcpFrameObservation, 3), make(chan tcpFrameObservation, 3)
	serverStates, clientStates := make(chan tcpStateObservation, 8), make(chan tcpStateObservation, 8)
	for _, side := range []struct {
		e      *Endpoint
		frames chan<- tcpFrameObservation
	}{{server, serverFrames}, {client, clientFrames}} {
		registerEndpointDispatchTest(t, side.e, Module{Name: "TCP-bidirectional-receive", ReceiveRequest: func(in *ReceiveContext) bool {
			side.frames <- inspectTCPFrame(in)
			return true
		}})
	}
	serverListener := startEndpointTCPTest(t, server, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(serverStates)})
	clientFactory := startEndpointTCPTest(t, client, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(clientStates)})
	outbound, err := client.AcquireTCP(serverListener.LocalAddr(), TCPAcquireOptions{})
	if err != nil || outbound == nil {
		t.Fatalf("AcquireTCP to local endpoint = %v, %v", outbound, err)
	}
	defer outbound.Release()
	remote := requireTCPState(t, clientStates, TransportStateConnected, StreamOutbound)
	local := requireTCPState(t, serverStates, TransportStateConnected, StreamInbound)
	if remote.transport.state != outbound.state || local.info.Peer != outbound.LocalAddr() || remote.info.Peer != serverListener.LocalAddr() {
		t.Fatalf("two TCP endpoints do not agree on observed peer endpoints: %+v, %+v", remote, local)
	}
	accepted, err := server.AcquireTCP(local.info.Peer, TCPAcquireOptions{})
	if err != nil || accepted == nil || accepted.state != local.transport.state {
		t.Fatalf("accepted-source reuse failed: %v, %v", accepted, err)
	}
	defer accepted.Release()
	for _, l := range []*TCPListener{serverListener, clientFactory} {
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, side := range []struct {
		sender      *Endpoint
		from, to    *Transport
		frames      <-chan tcpFrameObservation
		id          string
		toDirection StreamDirection
	}{
		{client, outbound, local.transport, serverFrames, "outgoing-to-incoming", StreamInbound},
		{server, accepted, remote.transport, clientFrames, "incoming-to-outgoing", StreamOutbound},
	} {
		message := preparedEndpointTCP(t, side.sender, side.id)
		wire := encodePrepared(t, message.Message())
		completions := make(chan loopSendObservation, 1)
		result, pending, err := side.from.Send(t.Context(), message, netip.AddrPort{}, captureLoopCompletion(completions, message, 7))
		requireLoopPending(t, result, pending, err)
		completed := endpointAwait(t, completions)
		fromInfo, _ := side.from.StreamInfo()
		requireTCPSendObservation(t, completed, message, side.from.state.borrowed, fromInfo.Peer, wire, 7, len(wire), nil)
		defer completed.retained.Release()
		got := endpointAwait(t, side.frames)
		requireTCPFrame(t, got, side.to, side.toDirection, side.from.LocalAddr(), wire, []byte{'s', 0, 'p', 0}, side.id)
		endpointQuiet(t, completions)
	}
}

func TestEndpointTCPDisableReuseAndGracefulHeldTransport(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan tcpStateObservation, 16)
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	l := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := l.Addr().(*net.TCPAddr).AddrPort()
	first, err := e.AcquireTCP(peer, TCPAcquireOptions{})
	if first == nil || err != nil {
		t.Fatalf("initial AcquireTCP = %v, %v", first, err)
	}
	drop := sync.OnceFunc(first.Release)
	defer drop()
	raw := tcpEndpointRawAccept(t, l)
	up := requireTCPState(t, states, TransportStateConnected, StreamOutbound)
	if up.transport.state != first.state {
		t.Fatalf("initial TCP connected callback = %+v", up)
	}
	second, err := e.AcquireTCP(peer, TCPAcquireOptions{DisableReuse: true})
	if second == nil || err != nil || second.state == first.state {
		t.Fatalf("disabled ordinary reuse did not initiate a distinct connection: %v, %v", second, err)
	}
	defer second.Release()
	anotherRaw := tcpEndpointRawAccept(t, l)
	otherUp := requireTCPState(t, states, TransportStateConnected, StreamOutbound)
	if otherUp.transport.state != second.state || anotherRaw.RemoteAddr().String() == raw.RemoteAddr().String() {
		t.Fatalf("disabled ordinary reuse connected unexpected endpoint: %+v", otherUp)
	}
	earlier, err := e.AcquireTCP(peer, TCPAcquireOptions{})
	if earlier == nil || err != nil || earlier.state != first.state {
		t.Fatalf("ordinary reuse did not honor publication order: %v, %v", earlier, err)
	}
	earlier.Release()

	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if event := requireTCPState(t, states, TransportStateShutdown, StreamOutbound); event.transport != up.transport || event.info.State != StreamConnected {
		t.Fatalf("graceful withdrawal disconnected held stream: %+v", event)
	}
	normal, err := e.AcquireTCP(peer, TCPAcquireOptions{})
	if normal == nil || err != nil || normal.state != second.state {
		t.Fatalf("ordinary acquisition after withdrawal = %v, %v; want second connection", normal, err)
	}
	defer normal.Release()
	explicit, err := e.AcquireTCP(peer, TCPAcquireOptions{Selected: first, DisableReuse: true})
	if explicit == nil || err != nil || explicit.state != first.state {
		t.Fatalf("selected held stream lost eligibility after withdrawal: %v, %v", explicit, err)
	}
	dropExplicit := sync.OnceFunc(explicit.Release)
	defer dropExplicit()
	out := preparedEndpointTCP(t, e, "gracefully-withdrawn-held")
	wire := encodePrepared(t, out.Message())
	sends := make(chan loopSendObservation, 2)
	result, pending, err := explicit.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(sends, out, 14))
	requireLoopPending(t, result, pending, err)
	requireEndpointTCPWire(t, raw, wire)
	completed := endpointAwait(t, sends)
	requireTCPSendObservation(t, completed, out, up.transport, peer, wire, 14, len(wire), nil)
	completed.retained.Release()
	if err := first.ForceShutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case terminal := <-states:
		if terminal.event != TransportStateDisconnected || terminal.transport != up.transport || terminal.info.State != StreamDisconnected {
			t.Fatalf("forced TCP terminal event = %+v", terminal)
		}
	default:
		t.Fatal("ForceShutdown returned before publishing disconnection")
	}
	requireEndpointTCPClosed(t, raw)
	if got, err := e.AcquireTCP(peer, TCPAcquireOptions{Selected: explicit, DisableReuse: true}); got != nil || err == nil {
		t.Fatalf("invalid explicit TCP selector fell back to the other live connection: %v, %v", got, err)
	}
	rejected := preparedEndpointTCP(t, e, "forced-no-send")
	original := rejected.Message()
	defer rejected.Release()
	result, pending, err = explicit.Send(t.Context(), rejected, peer, nil)
	requireLoopRejected(t, rejected, original, result, pending, err, ErrTransportUnavailable)
	endpointQuiet(t, states)
	dropExplicit()
	drop()
	if destroyed := requireTCPState(t, states, TransportStateDestroyed, StreamOutbound); destroyed.transport != up.transport {
		t.Fatalf("last force-retired reference destroyed wrong transport: %+v", destroyed)
	}
	endpointQuiet(t, sends)
	endpointQuiet(t, states)
}

func TestEndpointTCPPeerEOFAndFramingTerminalOutcomes(t *testing.T) {
	complete := tcpEndpointWire("complete", []byte{'a', 0, 'b'})
	for _, tc := range []struct {
		name  string
		data  []byte
		kind  sip.FrameErrorKind
		half  bool
		valid bool
	}{
		{"clean EOF after complete frame", complete, 0, true, true},
		{"incomplete EOF", complete[:len(complete)-1], sip.FrameTruncated, true, false},
		{"missing Content-Length", bytes.Replace(complete, []byte("Content-Length: 3\r\n"), nil, 1), sip.FrameMissingLength, false, false},
		{"duplicate Content-Length", bytes.Replace(complete, []byte("Content-Length: 3\r\n"), []byte("Content-Length: 3\r\nl: 3\r\n"), 1), sip.FrameInvalidLength, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			frames := make(chan tcpFrameObservation, 3)
			states := make(chan tcpStateObservation, 8)
			registerEndpointDispatchTest(t, e, Module{Name: "TCP-terminal-fixture", ReceiveRequest: func(in *ReceiveContext) bool {
				frames <- inspectTCPFrame(in)
				return true
			}})
			listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
			raw := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
			up := requireTCPState(t, states, TransportStateConnected, StreamInbound)
			peer := raw.LocalAddr().(*net.TCPAddr).AddrPort()
			hold, err := e.AcquireTCP(peer, TCPAcquireOptions{})
			if hold == nil || err != nil || hold.state != up.transport.state {
				t.Fatalf("could not hold accepted connection before its terminal read: %v, %v", hold, err)
			}
			drop := sync.OnceFunc(hold.Release)
			defer drop()
			tcpEndpointRawWrite(t, raw, tc.data)
			if tc.half {
				if err := raw.CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			terminal := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
			if terminal.transport != up.transport || terminal.info.State != StreamDisconnected || terminal.info.Peer != peer {
				t.Fatalf("terminal TCP identity = %+v", terminal)
			}
			if tc.kind == 0 {
				if !errors.Is(terminal.info.Err, io.EOF) {
					t.Fatalf("clean EOF cause = %v", terminal.info.Err)
				}
			} else {
				var framing *sip.FrameError
				if !errors.As(terminal.info.Err, &framing) || framing.Kind != tc.kind {
					t.Fatalf("TCP framing error = %v; want kind %v", terminal.info.Err, tc.kind)
				}
			}
			if tc.valid {
				got := endpointAwait(t, frames)
				requireTCPFrame(t, got, up.transport, StreamInbound, peer, complete, []byte{'a', 0, 'b'}, "complete")
				if got.at.After(terminal.at) {
					t.Fatal("TCP reader reported EOF before its last complete frame")
				}
			}
			endpointQuiet(t, frames)
			if shutdown := requireTCPState(t, states, TransportStateShutdown, StreamInbound); shutdown.transport != up.transport {
				t.Fatalf("terminal TCP shutdown identified different transport: %+v", shutdown)
			}
			requireEndpointTCPClosed(t, raw)
			endpointQuiet(t, states)
			drop()
			if destroyed := requireTCPState(t, states, TransportStateDestroyed, StreamInbound); destroyed.transport != up.transport {
				t.Fatalf("destroyed event after TCP EOF identified different transport: %+v", destroyed)
			}
		})
	}
}

func TestEndpointTCPInitialAndGeneralIdleExpiry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		activity bool
		reuse    bool
	}{
		{"unused inbound", false, false},
		{"first inbound frame replaces initial idle with general idle", true, false},
		{"released active inbound can be reacquired", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			states := make(chan tcpStateObservation, 8)
			frames := make(chan tcpFrameObservation, 1)
			registerEndpointDispatchTest(t, e, Module{Name: "TCP-idle-activity", ReceiveRequest: func(in *ReceiveContext) bool {
				frames <- inspectTCPFrame(in)
				return true
			}})
			options := TCPListenerOptions{InitialIdleTimeout: 150 * time.Millisecond, StateHandler: tcpStateObserver(states)}
			if tc.activity {
				options.InitialIdleTimeout = time.Hour
				options.IdleTimeout = 250 * time.Millisecond
			}
			listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, options)
			raw := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
			up := requireTCPState(t, states, TransportStateConnected, StreamInbound)
			peer := raw.LocalAddr().(*net.TCPAddr).AddrPort()
			var hold *Transport
			if tc.reuse {
				var err error
				hold, err = e.AcquireTCP(peer, TCPAcquireOptions{})
				if hold == nil || err != nil || hold.state != up.transport.state {
					t.Fatalf("initial hold of active accepted TCP transport = %v, %v", hold, err)
				}
			}
			if tc.activity {
				body := []byte{0, 'i'}
				wire := tcpEndpointWire("idle-after-activity", body)
				tcpEndpointRawWrite(t, raw, wire)
				requireTCPFrame(t, endpointAwait(t, frames), up.transport, StreamInbound, peer, wire, body, "idle-after-activity")
			}
			if tc.reuse {
				hold.Release()
				reacquired, err := e.AcquireTCP(peer, TCPAcquireOptions{})
				if reacquired == nil || err != nil || reacquired == hold || reacquired.state != up.transport.state {
					t.Fatalf("active TCP did not survive last release for idle reuse: %v, %v", reacquired, err)
				}
				reacquired.Release()
			}
			ended := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
			if ended.transport != up.transport || ended.info.State != StreamDisconnected || !errors.Is(ended.info.Err, context.DeadlineExceeded) {
				t.Fatalf("automatic TCP idle expiry = %+v", ended)
			}
			if shut := requireTCPState(t, states, TransportStateShutdown, StreamInbound); shut.transport != up.transport {
				t.Fatalf("TCP idle shutdown identified wrong stream: %+v", shut)
			}
			if destroyed := requireTCPState(t, states, TransportStateDestroyed, StreamInbound); destroyed.transport != up.transport {
				t.Fatalf("TCP idle destroy identified wrong stream: %+v", destroyed)
			}
			requireEndpointTCPClosed(t, raw)
			endpointQuiet(t, frames)
			endpointQuiet(t, states)
		})
	}
}

func TestEndpointTCPBoundsPartialFrameAssemblyAndBacking(t *testing.T) {
	for _, tc := range []struct {
		name         string
		budget       int
		wantCapacity bool
	}{
		{"assembly timeout", 16384, false},
		{"growth denied by backing quota", 4096, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{Limits: EndpointLimits{StreamReadBytes: tc.budget}})
			defer e.Close()
			states := make(chan tcpStateObservation, 8)
			frames := make(chan tcpFrameObservation, 2)
			registerEndpointDispatchTest(t, e, Module{Name: "observe-incomplete-frame", ReceiveRequest: func(in *ReceiveContext) bool {
				frames <- inspectTCPFrame(in)
				return true
			}})
			l := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states), FrameTimeout: 150 * time.Millisecond})
			raw := tcpEndpointRawDial(t, "tcp4", l.LocalAddr())
			up := requireTCPState(t, states, TransportStateConnected, StreamInbound)
			wire := tcpEndpointWire("incomplete-bounds", bytes.Repeat([]byte{0x41}, 8192))
			prefix := 300
			if tc.wantCapacity {
				prefix = tc.budget
			}
			tcpEndpointRawWrite(t, raw, wire[:prefix])
			terminal := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
			if terminal.transport != up.transport || terminal.info.Err == nil {
				t.Fatalf("incomplete bounded frame did not retire stream: %+v", terminal)
			}
			if tc.wantCapacity {
				if !errors.Is(terminal.info.Err, ErrEndpointCapacity) {
					t.Fatalf("TCP segment growth failure = %v; want capacity cause", terminal.info.Err)
				}
			} else {
				var timeout net.Error
				if !errors.Is(terminal.info.Err, context.DeadlineExceeded) && (!errors.As(terminal.info.Err, &timeout) || !timeout.Timeout()) {
					t.Fatalf("TCP partial frame deadline cause = %v", terminal.info.Err)
				}
			}
			endpointQuiet(t, frames)
		})
	}
}

type tcpClosureCause struct {
	endpoint          *Endpoint
	inspectedWithLock atomic.Bool
}

func (*tcpClosureCause) Error() string { return "caller cancellation cause" }

func (cause *tcpClosureCause) Is(error) bool {
	if cause.endpoint.mu.TryLock() {
		cause.endpoint.mu.Unlock()
	} else {
		cause.inspectedWithLock.Store(true)
	}
	return false
}

func TestEndpointTCPTerminalClaimDoesNotInspectCallerErrorUnderLock(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan tcpStateObservation, 8)
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	raw := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	connected := requireTCPState(t, states, TransportStateConnected, StreamInbound)
	cause := &tcpClosureCause{endpoint: e}

	// Hold the shutdown admission state during the terminal claim, just as
	// a canceled write can observe it before endpoint close claims the stream.
	e.mu.Lock()
	e.closing = true
	terminal := connected.transport.state.claimStreamTerminationLocked(cause)
	e.closing = false
	e.mu.Unlock()
	if terminal.state == nil {
		t.Fatal("terminal claim did not retire the connected stream")
	}
	terminal.run()
	disconnected := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
	if cause.inspectedWithLock.Load() {
		t.Fatal("stream terminal claim called the caller's Is method under the endpoint lock")
	}
	if !errors.Is(disconnected.info.Err, ErrEndpointClosed) || !errors.Is(disconnected.info.Err, cause) {
		t.Fatalf("disconnection lost the endpoint or caller cause: %v", disconnected.info.Err)
	}
	requireEndpointTCPClosed(t, raw)
}
