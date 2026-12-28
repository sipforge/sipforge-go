package endpoint

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestEndpointTCPPartialSendCancellationRetiresStream(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	states := make(chan tcpStateObservation, 8)
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(states)})
	rawListener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	peer := tcpEndpointRawDial(t, "tcp4", rawListener.Addr().(*net.TCPAddr).AddrPort())
	accepted := tcpEndpointRawAccept(t, rawListener)
	// Give the acceptance callback a real socket with a small send buffer.
	// The peer only reads one byte, so a large write cannot finish before cancel.
	if err := accepted.SetWriteBuffer(4 << 10); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetReadBuffer(4 << 10); err != nil {
		t.Fatal(err)
	}
	destination := accepted.RemoteAddr().(*net.TCPAddr).AddrPort()
	var factory *tcpFactory
	e.mu.Lock()
	for _, candidate := range e.tcpListeners {
		if candidate.listener == listener {
			factory = candidate
			break
		}
	}
	e.mu.Unlock()
	if factory == nil || !factory.accept(nil, accepted, destination, nil) {
		t.Fatal("listener did not admit the controlled TCP socket")
	}
	connected := requireTCPState(t, states, TransportStateConnected, StreamInbound)
	transport := connected.transport.Retain()
	if transport == nil {
		t.Fatal("could not retain the connected transport")
	}
	defer transport.Release()

	out := preparedEndpointTCP(t, e, "canceled-partial-write")
	const bodyBytes = 2 << 20
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, make([]byte, bodyBytes))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	wire := encodePrepared(t, out.Message())
	caller, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	type observation struct {
		result TransportSendResult
		at     time.Time
	}
	completions := make(chan observation, 3)
	complete := func(_ *SendContext, result TransportSendResult) {
		completions <- observation{result, time.Now()}
	}
	result, pending, err := transport.Send(caller, out, destination, complete)
	requireLoopPending(t, result, pending, err)
	following := preparedEndpointTCP(t, e, "after-canceled-partial-write")
	result, pending, err = transport.Send(t.Context(), following, destination, complete)
	requireLoopPending(t, result, pending, err)
	if err := peer.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	var first [1]byte
	if n, err := io.ReadFull(peer, first[:]); err != nil || n != 1 || first[0] != wire[0] {
		t.Fatalf("read first SIP byte = %q, %d, %v; want %q", first[0], n, err, wire[0])
	}
	endpointQuiet(t, completions)
	cause := errors.New("cancel incomplete SIP frame")
	cancel(cause)
	terminal := requireTCPState(t, states, TransportStateDisconnected, StreamInbound)
	if !errors.Is(terminal.info.Err, cause) {
		t.Fatalf("terminal cause = %v; want %v", terminal.info.Err, cause)
	}
	shutdown := requireTCPState(t, states, TransportStateShutdown, StreamInbound)
	partial, queued := endpointAwait(t, completions), endpointAwait(t, completions)
	if r := partial.result; r.Count <= 0 || r.Count >= len(wire) || !errors.Is(r.Err, cause) {
		t.Fatalf("partial result = %+v; want a nonzero SIP prefix and %v", r, cause)
	}
	if r := queued.result; r.Count != 0 || !errors.Is(r.Err, cause) {
		t.Fatalf("queued result = %+v; want zero bytes and %v", r, cause)
	}
	if partial.at.Before(shutdown.at) || queued.at.Before(partial.at) {
		t.Fatalf("TCP completion order = shutdown %v, partial %v, queued %v", shutdown.at, partial.at, queued.at)
	}
	endpointQuiet(t, completions)
}

func TestEndpointTCPWriteDoesNotAttachCallerContextAfterFunc(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() {
		closed := make(chan error, 1)
		go func() { closed <- e.Close() }()
		if err := endpointAwait(t, closed); err != nil {
			t.Fatal(err)
		}
	})
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
	rawListener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	destination := rawListener.Addr().(*net.TCPAddr).AddrPort()
	transport, err := e.AcquireTCP(destination, TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Release()
	peer := tcpEndpointRawAccept(t, rawListener)
	out := preparedEndpointTCP(t, e, "reentrant-caller-context")
	wire := encodePrepared(t, out.Message())
	caller := &loopReentrantStopContext{Context: context.Background(), done: make(chan struct{}), endpoint: e}
	completions := make(chan TransportSendResult, 2)
	result, pending, err := transport.Send(caller, out, destination, func(_ *SendContext, result TransportSendResult) {
		completions <- result
	})
	requireLoopPending(t, result, pending, err)
	requireEndpointTCPWire(t, peer, wire)
	if result := endpointAwait(t, completions); result.Count != len(wire) || result.Err != nil {
		t.Fatalf("send result = %+v; want %d bytes", result, len(wire))
	}
	if installed, stopped := caller.installed.Load(), caller.stopped.Load(); installed != 0 || stopped != 0 {
		t.Fatalf("used caller AfterFunc: installed %d, stopped %d", installed, stopped)
	}
	endpointQuiet(t, completions)
}
