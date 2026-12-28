package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/transport"
)

func observeRestartUDP(t *testing.T, e *Endpoint) <-chan udpIngressObservation {
	t.Helper()
	observed := make(chan udpIngressObservation, 4)
	registerEndpointDispatchTest(t, e, Module{Name: "UDP-restart-observer", ReceiveRequest: func(in *ReceiveContext) bool {
		observed <- inspectEndpointUDPIngress(in)
		return true
	}})
	return observed
}

func attachRestartUDP(t *testing.T, e *Endpoint, raw *net.UDPConn, published PublishedAddress) *Transport {
	t.Helper()
	tr, err := e.AttachUDP(raw, UDPOptions{Family: AddressFamilyIPv4, Published: published})
	if tr == nil || err != nil {
		t.Fatalf("AttachUDP for restart fixture = %v, %v", tr, err)
	}
	return tr
}

func requireRestartUDPIngress(t *testing.T, received <-chan udpIngressObservation, tr *Transport, peer *net.UDPConn, id string) {
	t.Helper()
	wire := udpIngressFixture(id)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	got := endpointAwait(t, received)
	if got.id != id || got.transport != tr || !got.hasPeer || got.peer != udpEndpointTestAddr(peer) || !bytes.Equal(got.frame, wire) {
		t.Fatalf("UDP %q ingress after restart = %+v", id, got)
	}
}

func requireRestartUDPSend(t *testing.T, tr *Transport, peer *net.UDPConn, out *SendContext) {
	t.Helper()
	wire := encodePrepared(t, out.Message())
	result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
	requireLoopInline(t, result, pending, err, wire)
	got, from := readEndpointUDPTest(t, peer)
	if from != tr.LocalAddr() || !bytes.Equal(got, wire) || out.Message() != nil {
		t.Fatalf("UDP send after restart = %q from %v, caller live %t; want %q from %v", got, from, out.Message() != nil, wire, tr.LocalAddr())
	}
}

func refuseRestartUDPAccess(t *testing.T, tr *Transport) {
	t.Helper()
	called := false
	if err := tr.WithPausedUDP(func(*net.UDPConn) error { called = true; return nil }); err == nil || called {
		t.Fatalf("unavailable paused UDP access = %v, called %t", err, called)
	}
}

func restartUDPGeneration(transport *Transport) uint64 {
	state := transport.state
	state.endpoint.mu.Lock()
	defer state.endpoint.mu.Unlock()
	return state.datagram.Generation()
}

func TestEndpointUDPRetainedPauseDirectDatagramsAndResume(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
	defer e.Close()
	observed := observeRestartUDP(t, e)
	raw := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	bound := udpEndpointTestAddr(raw)
	publication := PublishedAddress{Host: "retained-loopback.example.test", Port: 5099}
	tr := attachRestartUDP(t, e, raw, publication)
	generation := restartUDPGeneration(tr)
	refuseRestartUDPAccess(t, tr)
	if err := tr.RestartUDP(UDPRestartOptions{}); err == nil {
		t.Fatal("active UDP transport allowed restart before pause")
	}
	if err := tr.PauseUDP(UDPPauseMode(255)); err == nil {
		t.Fatal("active UDP transport accepted an unknown pause mode")
	}
	requireRestartUDPIngress(t, observed, tr, peer, "before-pause")

	if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := tr.PauseUDP(UDPPauseCloseSocket); err == nil {
		t.Fatal("a second pause changed the already selected retention mode")
	}
	if tr.LocalAddr() != bound || tr.PublishedAddr() != publication {
		t.Fatalf("retained pause changed addresses: local %v, published %+v", tr.LocalAddr(), tr.PublishedAddr())
	}
	out := filledLoopRequest(t, e)
	original := out.Message()
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	completed := make(chan TransportSendResult, 1)
	result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), func(_ *SendContext, result TransportSendResult) { completed <- result })
	requireLoopRejected(t, out, original, result, pending, err, ErrTransportUnavailable)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, completed)

	packet := udpIngressFixture("paused-raw-only")
	writeEndpointUDPTest(t, peer, bound, packet)
	response := []byte{'r', 0, 'w'}
	if err := tr.WithPausedUDP(func(conn *net.UDPConn) error {
		if conn != raw || udpEndpointTestAddr(conn) != bound {
			return fmt.Errorf("paused UDP borrow returned socket %p at %v instead of %p at %v", conn, udpEndpointTestAddr(conn), raw, bound)
		}
		if err := conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
			return err
		}
		buf := make([]byte, len(packet)+1)
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil || from != udpEndpointTestAddr(peer) || !bytes.Equal(buf[:n], packet) {
			return errors.Join(fmt.Errorf("paused raw read = %q from %v", buf[:n], from), err)
		}
		if n, err := conn.WriteToUDPAddrPort(response, from); err != nil || n != len(response) {
			return errors.Join(fmt.Errorf("paused raw write = %d", n), err)
		}
		return conn.SetDeadline(time.Now().Add(-time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	if rawPacket, from := readEndpointUDPTest(t, peer); from != bound || !bytes.Equal(rawPacket, response) {
		t.Fatalf("paused raw peer got %q from %v", rawPacket, from)
	}
	endpointQuiet(t, observed)
	endpointQuiet(t, completed)
	for _, invalid := range []UDPRestartOptions{
		{Local: netip.AddrPortFrom(netip.Addr{}, 5060)},
		{Socket: raw},
	} {
		if err := tr.RestartUDP(invalid); err == nil {
			t.Fatalf("restart accepted invalid local request or its own retained socket: %+v", invalid)
		}
	}

	// The paused socket is detached, so another transport can occupy the
	// endpoint's only registration. The failed restart leaves this pause intact.
	occupant := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	destroyed := make(chan struct{}, 1)
	if err := occupant.SetStateHandler(func(_ *Transport, state TransportStateEvent) {
		if state == TransportStateDestroyed {
			destroyed <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := tr.RestartUDP(UDPRestartOptions{}); !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("restart while sole socket reservation was occupied = %v", err)
	}
	if err := tr.WithPausedUDP(func(conn *net.UDPConn) error {
		if conn != raw {
			return errors.New("failed restart replaced the retained socket")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := occupant.PauseUDP(UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	if err := occupant.Shutdown(); err != nil {
		t.Fatal(err)
	}
	endpointAwait(t, destroyed)
	if err := tr.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := restartUDPGeneration(tr); got != generation {
		t.Fatalf("retained restart generation = %d, want %d", got, generation)
	}
	if tr.LocalAddr() != bound || tr.PublishedAddr() != publication || tr.Info() != TransportUDP.Info() {
		t.Fatalf("retained restart changed UDP profile: local %v, published %+v, info %+v", tr.LocalAddr(), tr.PublishedAddr(), tr.Info())
	}
	refuseRestartUDPAccess(t, tr)
	requireRestartUDPIngress(t, observed, tr, peer, "retained-restart")
	requireRestartUDPSend(t, tr, peer, out)
	endpointQuiet(t, completed)
}

func TestEndpointUDPClosedPauseCanRestartOnFreshEphemeralBind(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
	defer e.Close()
	observed := observeRestartUDP(t, e)
	raw := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	old := udpEndpointTestAddr(raw)
	advertised := PublishedAddress{Host: "old-publication.example.test", Port: 5099}
	tr := attachRestartUDP(t, e, raw, advertised)
	if err := tr.PauseUDP(UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	if err := raw.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("close-mode pause left old socket open: %v", err)
	}
	if tr.LocalAddr().IsValid() || tr.PublishedAddr() != advertised {
		t.Fatalf("closed pause published a live bind or changed the old publication: %v, %+v", tr.LocalAddr(), tr.PublishedAddr())
	}
	refuseRestartUDPAccess(t, tr)
	if err := tr.RestartUDP(UDPRestartOptions{}); err == nil {
		t.Fatal("retained restart succeeded after closing the old socket")
	}
	out := filledLoopRequest(t, e)
	owner := out.Message()
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
	requireLoopRejected(t, out, owner, result, pending, err, ErrTransportUnavailable)
	requireEndpointUDPQuiet(t, peer)

	// Hold the old address independently so the next ephemeral bind cannot
	// choose its port and an explicit occupied replacement fails transactionally.
	blocker := udpEndpointTestSocket(t, "udp4", old)
	if err := tr.RestartUDP(UDPRestartOptions{Local: udpEndpointTestAddr(blocker)}); err == nil {
		t.Fatal("restart bound an occupied local endpoint")
	}
	if tr.LocalAddr().IsValid() || tr.PublishedAddr() != advertised {
		t.Fatalf("failed fresh bind published options: local %v, publication %+v", tr.LocalAddr(), tr.PublishedAddr())
	}
	if err := tr.RestartUDP(UDPRestartOptions{Local: udpEndpointTestBind}); err != nil {
		t.Fatal(err)
	}
	local := tr.LocalAddr()
	wantPublished := PublishedAddress{Host: local.Addr().String(), Port: local.Port()}
	if local.Addr() != udpEndpointTestBind.Addr() || local.Port() == 0 || local == old || tr.PublishedAddr() != wantPublished {
		t.Fatalf("fresh bind metadata = local %v, published %+v", local, tr.PublishedAddr())
	}
	refuseRestartUDPAccess(t, tr)
	requireRestartUDPIngress(t, observed, tr, peer, "fresh-bind")
	requireRestartUDPSend(t, tr, peer, out)
}

func TestEndpointUDPAdoptReplacementOnlyAfterSuccessfulRestart(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
	defer e.Close()
	observed := observeRestartUDP(t, e)
	first := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	before, next := udpEndpointTestAddr(first), udpEndpointTestAddr(replacement)
	publication := PublishedAddress{Host: "previous.example.test", Port: 5077}
	tr := attachRestartUDP(t, e, first, publication)
	if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	badPublication := PublishedAddress{Host: "invalid UDP publication", Port: 5089}
	for _, tc := range []struct {
		name string
		opts UDPRestartOptions
	}{
		{"ambiguous replacement", UDPRestartOptions{Local: udpEndpointTestBind, Socket: replacement}},
		{"invalid published host", UDPRestartOptions{Socket: replacement, Published: &badPublication}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tr.RestartUDP(tc.opts); err == nil {
				t.Fatal("invalid replacement succeeded")
			}
			if tr.LocalAddr() != before || tr.PublishedAddr() != publication {
				t.Fatalf("invalid replacement changed paused snapshot: %v, %+v", tr.LocalAddr(), tr.PublishedAddr())
			}
			if err := tr.WithPausedUDP(func(conn *net.UDPConn) error {
				if conn != first {
					return errors.New("invalid replacement detached existing paused socket")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			marker := []byte(tc.name)
			writeEndpointUDPTest(t, replacement, udpEndpointTestAddr(peer), marker)
			if got, from := readEndpointUDPTest(t, peer); from != next || !bytes.Equal(got, marker) {
				t.Fatalf("caller lost rejected replacement: %q from %v", got, from)
			}
		})
	}
	advertised := PublishedAddress{Host: "replacement.example.test", Port: 5098}
	if err := tr.RestartUDP(UDPRestartOptions{Socket: replacement, Published: &advertised}); err != nil {
		t.Fatal(err)
	}
	if tr.LocalAddr() != next || tr.PublishedAddr() != advertised {
		t.Fatalf("supplied replacement snapshot = %v, %+v", tr.LocalAddr(), tr.PublishedAddr())
	}
	if err := first.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("previous retained socket was not closed after replacement: %v", err)
	}
	requireRestartUDPIngress(t, observed, tr, peer, "adopted-replacement")
	requireRestartUDPSend(t, tr, peer, filledLoopRequest(t, e))
	destroyed := make(chan struct{}, 1)
	if err := tr.SetStateHandler(func(_ *Transport, state TransportStateEvent) {
		if state == TransportStateDestroyed {
			destroyed <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := tr.Shutdown(); err != nil {
		t.Fatal(err)
	}
	endpointAwait(t, destroyed)
	if err := replacement.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("adopted replacement did not close at final release: %v", err)
	}
}

func awaitUDPTransition(t *testing.T, e *Endpoint, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for {
		e.mu.Lock()
		ok := ready()
		e.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("UDP transport did not enter the expected transition")
		default:
			runtime.Gosched()
		}
	}
}

func TestEndpointUDPPauseDrainsClaimedReadBeforeRestart(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
	defer e.Close()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{ReadOperations: 2})
	entered := make(chan udpIngressObservation, 3)
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	registerEndpointDispatchTest(t, e, Module{Name: "UDP-read-across-pause", ReceiveRequest: func(in *ReceiveContext) bool {
		got := inspectEndpointUDPIngress(in)
		entered <- got
		if got.id == "claimed-before-pause" {
			<-allow
		}
		return true
	}})
	requireRestartUDPIngress(t, entered, tr, peer, "claimed-before-pause")
	type transitionResult struct {
		pause   error
		restart error
	}
	transition := make(chan transitionResult, 1)
	go func() {
		pause := tr.PauseUDP(UDPPauseRetainSocket)
		if pause != nil {
			transition <- transitionResult{pause: pause}
			return
		}
		transition <- transitionResult{restart: tr.RestartUDP(UDPRestartOptions{})}
	}()
	awaitUDPTransition(t, e, func() bool { return tr.state.datagram.Phase() == transport.UDPPausing })
	endpointQuiet(t, transition)
	out := filledLoopRequest(t, e)
	owner := out.Message()
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
	requireLoopRejected(t, out, owner, result, pending, err, ErrTransportUnavailable)
	unblock()
	if got := endpointAwait(t, transition); got.pause != nil || got.restart != nil {
		t.Fatalf("pause/restart after receive callback returned = %+v", got)
	}
	requireRestartUDPIngress(t, entered, tr, peer, "after-claim-retired")
	requireRestartUDPSend(t, tr, peer, out)
	endpointQuiet(t, entered)
}

func TestEndpointUDPRestartWaitsForPausedSocketBorrow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shutdown bool
	}{
		{"restart after borrow returns", false},
		{"endpoint close interrupts read and rejects replacement", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
			closed := make(chan struct{})
			var closeErr error
			startClose := sync.OnceFunc(func() {
				go func() {
					closeErr = e.Close()
					close(closed)
				}()
			})
			t.Cleanup(func() {
				startClose()
				select {
				case <-closed:
					if closeErr != nil {
						t.Error(closeErr)
					}
				case <-time.After(endpointTestWait):
					t.Error("endpoint cleanup could not drain UDP paused access")
				}
			})
			observed := observeRestartUDP(t, e)
			// A successful attachment owns raw through the retained restart.
			raw, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(udpEndpointTestBind))
			if err != nil {
				t.Fatal(err)
			}
			old := udpEndpointTestAddr(raw)
			tr, err := e.AttachUDP(raw, UDPOptions{Family: AddressFamilyIPv4, Published: PublishedAddress{Host: "waiting.example.test", Port: 5099}})
			if err != nil {
				_ = raw.Close()
				t.Fatal(err)
			}
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
				t.Fatal(err)
			}
			allow := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(allow) })
			defer unblock()
			borrowReady := make(chan struct{}, 1)
			type directReadResult struct {
				wire []byte
				from netip.AddrPort
				err  error
			}
			readResult := make(chan directReadResult, 1)
			borrowDone := make(chan error, 1)
			go func() {
				borrowDone <- tr.WithPausedUDP(func(conn *net.UDPConn) error {
					if conn != raw {
						return errors.New("paused borrow did not receive the retained socket")
					}
					if err := conn.SetReadDeadline(time.Now().Add(2 * endpointTestWait)); err != nil {
						return err
					}
					borrowReady <- struct{}{}
					var data [16]byte
					n, from, err := conn.ReadFromUDPAddrPort(data[:])
					readResult <- directReadResult{bytes.Clone(data[:n]), from, err}
					<-allow
					return err
				})
			}()
			endpointAwait(t, borrowReady)

			var candidate *net.UDPConn
			if tc.shutdown {
				candidate = udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			}
			restarted := make(chan error, 1)
			go func() { restarted <- tr.RestartUDP(UDPRestartOptions{Socket: candidate}) }()
			awaitUDPTransition(t, e, func() bool {
				return tr.state.datagram.Phase() == transport.UDPRestarting && tr.state.datagram.Borrowed()
			})
			endpointQuiet(t, restarted)
			endpointQuiet(t, borrowDone)
			refuseRestartUDPAccess(t, tr)
			if !tc.shutdown {
				marker := []byte{'r', 0, 'd'}
				writeEndpointUDPTest(t, peer, old, marker)
				got := endpointAwait(t, readResult)
				if got.err != nil || got.from != udpEndpointTestAddr(peer) || !bytes.Equal(got.wire, marker) {
					t.Fatalf("read overlapping restart = %+v", got)
				}
				endpointQuiet(t, restarted)
				unblock()
				if err := endpointAwait(t, borrowDone); err != nil {
					t.Fatal(err)
				}
				if err := endpointAwait(t, restarted); err != nil {
					t.Fatal(err)
				}
				if tr.LocalAddr() != old {
					t.Fatalf("restart changed the retained endpoint from %v to %v", old, tr.LocalAddr())
				}
				requireRestartUDPIngress(t, observed, tr, peer, "after-direct-borrow")
				return
			}

			startClose()
			interrupted := endpointAwait(t, readResult)
			if !errors.Is(interrupted.err, net.ErrClosed) || len(interrupted.wire) != 0 {
				t.Fatalf("endpoint close did not interrupt paused read: %+v", interrupted)
			}
			endpointQuiet(t, closed)
			endpointQuiet(t, restarted)
			unblock()
			if err := endpointAwait(t, borrowDone); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("interrupted borrow returned %v", err)
			}
			if err := endpointAwait(t, restarted); !errors.Is(err, ErrEndpointClosed) {
				t.Fatalf("replacement restart did not observe endpoint close: %v", err)
			}
			endpointAwait(t, closed)
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			if err := raw.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("endpoint close did not retire the detached socket: %v", err)
			}
			marker := []byte("still caller-owned")
			writeEndpointUDPTest(t, candidate, udpEndpointTestAddr(peer), marker)
			if got, from := readEndpointUDPTest(t, peer); from != udpEndpointTestAddr(candidate) || !bytes.Equal(got, marker) {
				t.Fatalf("endpoint close stole rejected replacement: %q from %v", got, from)
			}
			endpointQuiet(t, observed)
		})
	}
}

func TestEndpointUDPPreparedSendCannotCrossSocketReplacement(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketRegistrations: 1}})
	defer e.Close()
	old := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	fresh := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	freshAddr := udpEndpointTestAddr(fresh)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := attachRestartUDP(t, e, old, PublishedAddress{})
	generation := restartUDPGeneration(tr)
	entered := make(chan struct{}, 1)
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	first := true
	registerEndpointDispatchTest(t, e, Module{Name: "UDP-old-send-gate", TransmitRequest: func(*SendContext) error {
		if first {
			first = false
			entered <- struct{}{}
			<-allow
		}
		return nil
	}})
	out := filledLoopRequest(t, e)
	message := out.Message()
	type sendResult struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	sends := make(chan sendResult, 1)
	completions := make(chan TransportSendResult, 1)
	destination := udpEndpointTestAddr(peer)
	go func() {
		result, pending, err := tr.Send(t.Context(), out, destination, func(_ *SendContext, result TransportSendResult) { completions <- result })
		sends <- sendResult{result, pending, err}
	}()
	endpointAwait(t, entered)
	transitions := make(chan error, 1)
	go func() {
		if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
			transitions <- err
			return
		}
		transitions <- tr.RestartUDP(UDPRestartOptions{Socket: fresh})
	}()
	if err := endpointAwait(t, transitions); err != nil {
		t.Fatal(err)
	}
	if got, want := restartUDPGeneration(tr), generation+1; got != want {
		t.Fatalf("socket replacement generation = %d, want %d", got, want)
	}
	if tr.LocalAddr() != freshAddr {
		t.Fatalf("replacement bind was not published before releasing pre-send hook: %v", tr.LocalAddr())
	}
	unblock()
	stale := endpointAwait(t, sends)
	requireLoopRejected(t, out, message, stale.result, stale.pending, stale.err, ErrTransportUnavailable)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, completions)
	requireRestartUDPSend(t, tr, peer, out)
}

func TestEndpointUDPDestroyWaitsForDetachedPausedSocketClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{})
		defer e.Close()
		raw := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
		tr := attachRestartUDP(t, e, raw, PublishedAddress{})
		hold := tr.Retain()
		if hold == nil {
			t.Fatal("could not retain UDP transport before graceful withdrawal")
		}
		drop := sync.OnceFunc(hold.Release)
		defer drop()
		type stateObservation struct {
			state     TransportStateEvent
			owner     *Transport
			socketErr error
		}
		events := make(chan stateObservation, 3)
		if err := tr.SetStateHandler(func(owner *Transport, state TransportStateEvent) {
			var socketErr error
			if state == TransportStateDestroyed {
				socketErr = raw.SetReadDeadline(time.Now())
			}
			events <- stateObservation{state, owner, socketErr}
		}); err != nil {
			t.Fatal(err)
		}
		if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
			t.Fatal(err)
		}
		if err := tr.Shutdown(); err != nil {
			t.Fatal(err)
		}
		if shutdown := endpointAwait(t, events); shutdown.owner != tr || shutdown.state != TransportStateShutdown {
			t.Fatalf("graceful withdrawal = %+v", shutdown)
		}

		// Use the two halves of Endpoint.Close separately. The endpoint now
		// owns the socket closure, but has not closed the socket yet.
		e.mu.Lock()
		detached := e.detachPausedUDPLocked()
		e.mu.Unlock()
		var closeErr error
		finishSocketClose := sync.OnceFunc(func() { closeErr = transport.ClosePausedUDP(detached) })
		defer finishSocketClose()
		if len(detached) != 1 || detached[0].Socket() != raw {
			t.Fatalf("endpoint did not claim the retained UDP socket: %+v", detached)
		}
		releaseDone := make(chan struct{})
		go func() {
			drop()
			close(releaseDone)
		}()
		synctest.Wait() // No raw reads remain after PauseUDP drained the registration.
		e.mu.Lock()
		retired := tr.state.retired
		e.mu.Unlock()
		if !retired {
			t.Fatal("final reference did not claim destruction while socket close was delayed")
		}
		if err := raw.SetReadDeadline(time.Now()); err != nil {
			t.Fatalf("detached owner unexpectedly closed socket before its explicit close step: %v", err)
		}
		endpointQuiet(t, events)
		endpointQuiet(t, releaseDone)
		finishSocketClose()
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		destroyed := endpointAwait(t, events)
		if destroyed.owner != tr || destroyed.state != TransportStateDestroyed || !errors.Is(destroyed.socketErr, net.ErrClosed) {
			t.Fatalf("destroy handler did not observe the socket already closed: %+v", destroyed)
		}
		endpointAwait(t, releaseDone)
		endpointQuiet(t, events)
	})
}
