package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

var udpEndpointTestBind = netip.MustParseAddrPort("127.0.0.1:0")

func udpEndpointTestSocket(t *testing.T, network string, bind netip.AddrPort) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(bind))
	if err != nil {
		if network == "udp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT)) {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func udpEndpointTestAddr(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func startEndpointUDPTest(t *testing.T, e *Endpoint, bind netip.AddrPort, options UDPOptions) *Transport {
	t.Helper()
	tr, err := e.StartUDP(bind, options)
	if err != nil || tr == nil {
		t.Fatalf("StartUDP(%v) = %v, %v", bind, tr, err)
	}
	return tr
}

func writeEndpointUDPTest(t *testing.T, peer *net.UDPConn, dst netip.AddrPort, wire []byte) {
	t.Helper()
	if n, err := peer.WriteToUDPAddrPort(wire, dst); err != nil || n != len(wire) {
		t.Fatalf("loopback UDP write to %v = %d, %v; want %d bytes", dst, n, err, len(wire))
	}
}

func readEndpointUDPTest(t *testing.T, peer *net.UDPConn) ([]byte, netip.AddrPort) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, 65536)
	n, from, err := peer.ReadFromUDPAddrPort(dst)
	if err != nil {
		t.Fatalf("local UDP peer did not receive its datagram: %v", err)
	}
	return dst[:n:n], from
}

func requireEndpointUDPQuiet(t *testing.T, peer *net.UDPConn) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var bytes [64]byte
	n, from, err := peer.ReadFromUDPAddrPort(bytes[:])
	var timeout net.Error
	if n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unintended datagram: %d bytes from %v, error %v, data %q", n, from, err, bytes[:n])
	}
}

func udpIngressFixture(id string) []byte {
	return []byte("OPTIONS sip:server@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 192.0.2.9:5070;branch=z9hG4bK-udp\r\n" +
		"From: <sip:client@example.test>;tag=udp-source\r\n" +
		"To: <sip:server@example.test>\r\n" +
		"Call-ID: " + id + "\r\n" +
		"CSeq: 27 OPTIONS\r\nContent-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y")
}

type udpIngressObservation struct {
	transport *Transport
	peer      netip.AddrPort
	hasPeer   bool
	packet    int
	received  time.Time
	id        string
	body      []byte
	bodyCap   int
	frame     []byte
	frameCap  int
}

func inspectEndpointUDPIngress(in *ReceiveContext) udpIngressObservation {
	peer, hasPeer := in.Peer()
	frame := in.FrameBytes()
	out := udpIngressObservation{transport: in.Transport(), peer: peer, hasPeer: hasPeer, packet: in.DatagramSize(), received: in.ReceivedAt(), frame: bytes.Clone(frame), frameCap: cap(frame)}
	if message, ok := in.Message().(*sip.Message); ok {
		if _, header, found := message.FindHeaderByType(sip.HeaderCallID, 0); found {
			id, _ := header.CallID()
			out.id = string(id)
		}
		if body := message.Body(); body != nil {
			out.body, out.bodyCap = bytes.Clone(body.Bytes()), cap(body.Bytes())
		}
	}
	return out
}

func TestEndpointUDPBindPublicationAndExclusivePort(t *testing.T) {
	for _, tc := range []struct {
		name, network string
		bind          netip.AddrPort
		family        AddressFamily
		kind          TransportType
	}{
		{"IPv4", "udp4", udpEndpointTestBind, AddressFamilyIPv4, TransportUDP},
		{"IPv6", "udp6", netip.MustParseAddrPort("[::1]:0"), AddressFamilyIPv6, TransportUDP6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := udpEndpointTestSocket(t, tc.network, tc.bind)
			e := newEndpointTest(t, Config{})
			defer e.Close()
			implicit := startEndpointUDPTest(t, e, tc.bind, UDPOptions{})
			local := implicit.LocalAddr()
			if local.Addr() != tc.bind.Addr() || local.Port() == 0 || implicit.Info() != tc.kind.Info() ||
				implicit.PublishedAddr() != (PublishedAddress{Host: local.Addr().String(), Port: local.Port()}) {
				t.Fatalf("implicit bind and publication = %v, %+v, %+v", local, implicit.PublishedAddr(), implicit.Info())
			}
			if tr, err := e.StartUDP(local, UDPOptions{Family: tc.family}); tr != nil || err == nil {
				t.Fatalf("exclusive occupied bind succeeded: %v, %v", tr, err)
			}
			published := PublishedAddress{Host: "advertised.example.test", Port: 5098}
			explicit := startEndpointUDPTest(t, e, tc.bind, UDPOptions{Family: tc.family, Published: published})
			if explicit.LocalAddr().Addr() != tc.bind.Addr() || explicit.LocalAddr().Port() == 0 || explicit.LocalAddr() == local || explicit.PublishedAddr() != published {
				t.Fatalf("explicit bind and publication = %v, %+v", explicit.LocalAddr(), explicit.PublishedAddr())
			}
			out := filledLoopRequest(t, e)
			expected := encodePrepared(t, out.Message())
			result, pending, err := explicit.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
			requireLoopInline(t, result, pending, err, expected)
			wire, from := readEndpointUDPTest(t, peer)
			if from != explicit.LocalAddr() || !bytes.Equal(wire, expected) || out.Message() != nil {
				t.Fatalf("UDP wire source %v, bytes %q, caller owns %t; want %v, %q and transferred ownership", from, wire, out.Message() != nil, explicit.LocalAddr(), expected)
			}
		})
	}
}

func TestEndpointUDPRejectsAttachmentWithoutTransferringSocket(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketOperations: 1}})
	defer e.Close()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	candidate := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	for _, tc := range []struct {
		name    string
		options UDPOptions
	}{
		{"wrong family", UDPOptions{Family: AddressFamilyIPv6}},
		{"reader budget", UDPOptions{Family: AddressFamilyIPv4, ReadOperations: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tr, err := e.AttachUDP(candidate, tc.options); tr != nil || err == nil {
				t.Fatalf("AttachUDP returned %v, %v", tr, err)
			}
			marker := []byte(tc.name)
			writeEndpointUDPTest(t, candidate, udpEndpointTestAddr(peer), marker)
			got, from := readEndpointUDPTest(t, peer)
			if from != udpEndpointTestAddr(candidate) || !bytes.Equal(got, marker) {
				t.Fatalf("caller socket stopped working after failed attachment: %v %q", from, got)
			}
		})
	}
	connected, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(udpEndpointTestBind), net.UDPAddrFromAddrPort(udpEndpointTestAddr(peer)))
	if err != nil {
		t.Fatal(err)
	}
	defer connected.Close()
	if tr, err := e.AttachUDP(connected, UDPOptions{}); tr != nil || err == nil {
		t.Fatalf("connected socket attachment = %v, %v", tr, err)
	}
	marker := []byte("still caller-owned")
	if n, err := connected.Write(marker); err != nil || n != len(marker) {
		t.Fatalf("rejected connected socket write = %d, %v", n, err)
	}
	if got, from := readEndpointUDPTest(t, peer); from != udpEndpointTestAddr(connected) || !bytes.Equal(got, marker) {
		t.Fatalf("connected caller socket peer read = %q from %v", got, from)
	}
	if tr, err := e.AttachUDP(candidate, UDPOptions{Family: AddressFamilyIPv4}); tr == nil || err != nil {
		t.Fatalf("valid attachment after refusals = %v, %v", tr, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := candidate.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("endpoint did not close the accepted socket: %v", err)
	}
	after := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	if tr, err := e.AttachUDP(after, UDPOptions{}); tr != nil || !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("attachment on closed endpoint = %v, %v", tr, err)
	}
	marker = []byte("still caller-owned after endpoint close")
	writeEndpointUDPTest(t, after, udpEndpointTestAddr(peer), marker)
	if got, from := readEndpointUDPTest(t, peer); from != udpEndpointTestAddr(after) || !bytes.Equal(got, marker) {
		t.Fatalf("closed endpoint took ownership of rejected socket: %q from %v", got, from)
	}
}

func TestEndpointUDPDatagramIsolationAndMetadata(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	observations := make(chan udpIngressObservation, 4)
	if _, err := e.RegisterModule(Module{Name: "datagram-observer", ReceiveRequest: func(in *ReceiveContext) bool {
		observations <- inspectEndpointUDPIngress(in)
		return true
	}}); err != nil {
		t.Fatal(err)
	}
	const receiveLimit = 1024
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{MaxDatagramBytes: receiveLimit})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	short := udpIngressFixture("short")
	short = short[:len(short)-2]
	// The excess datagram begins with a complete SIP extent. A layer that
	// ignores kernel/receive truncation could incorrectly deliver this prefix.
	oversize := append(udpIngressFixture("oversize"), bytes.Repeat([]byte{'p'}, receiveLimit)...)
	selected := udpIngressFixture("valid")
	valid := append(bytes.Clone(selected), []byte("surplus datagram octets")...)
	if len(oversize) <= receiveLimit || len(valid) >= receiveLimit {
		t.Fatal("datagram fixtures do not straddle the configured receive limit")
	}
	before := time.Now()
	for _, wire := range [][]byte{short, oversize, valid} {
		writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	}
	observed := endpointAwait(t, observations)
	after := time.Now()
	if observed.id != "valid" || observed.transport != tr || !observed.hasPeer || observed.peer != udpEndpointTestAddr(peer) ||
		observed.packet != len(valid) || observed.received.Before(before) || observed.received.After(after) ||
		!bytes.Equal(observed.body, []byte{'x', 0, 'y'}) || observed.bodyCap != len(observed.body) ||
		!bytes.Equal(observed.frame, selected) || observed.frameCap != len(selected) {
		t.Fatalf("expected only following valid datagram and full metadata: %+v", observed)
	}
	// A second independent valid frame also verifies progress after selection
	// of a datagram whose actual size exceeded its declared SIP extent.
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("after"))
	if observed := endpointAwait(t, observations); observed.id != "after" {
		t.Fatalf("datagrams leaked into subsequent SIP receive: %+v", observed)
	}
	endpointQuiet(t, observations)
}

func TestEndpointUDPReceiveWorkersCanDispatchIndependently(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	arrived := make(chan udpIngressObservation, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	if _, err := e.RegisterModule(Module{Name: "hold-receive", ReceiveRequest: func(in *ReceiveContext) bool {
		arrived <- inspectEndpointUDPIngress(in)
		<-release
		return true
	}}); err != nil {
		t.Fatal(err)
	}
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{ReadOperations: 2})
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("first"))
	if first := endpointAwait(t, arrived); first.id != "first" || first.transport != tr {
		t.Fatalf("first independent receive = %+v", first)
	}
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("second"))
	if second := endpointAwait(t, arrived); second.id != "second" || second.transport != tr {
		t.Fatalf("second receive did not progress with first callback held: %+v", second)
	}
	unblock()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, arrived)
}

func TestEndpointUDPGracefulWithdrawalKeepsAttachedSocketUntilFinalRelease(t *testing.T) {
	for _, tc := range []struct {
		name, network string
		bind          netip.AddrPort
		family        AddressFamily
	}{
		{"IPv4", "udp4", udpEndpointTestBind, AddressFamilyIPv4},
		{"IPv6", "udp6", netip.MustParseAddrPort("[::1]:0"), AddressFamilyIPv6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			received := make(chan udpIngressObservation, 3)
			if _, err := e.RegisterModule(Module{Name: "graceful-observer", ReceiveRequest: func(in *ReceiveContext) bool {
				received <- inspectEndpointUDPIngress(in)
				return true
			}}); err != nil {
				t.Fatal(err)
			}
			attached := udpEndpointTestSocket(t, tc.network, tc.bind)
			peer := udpEndpointTestSocket(t, tc.network, tc.bind)
			bound := udpEndpointTestAddr(attached)
			tr, err := e.AttachUDP(attached, UDPOptions{Family: tc.family})
			if tr == nil || err != nil || tr.LocalAddr() != bound {
				t.Fatalf("AttachUDP(%v) = %v, %v", bound, tr, err)
			}
			hold := tr.Retain()
			if hold == nil {
				t.Fatal("active attached transport could not be retained")
			}
			drop := sync.OnceFunc(hold.Release)
			defer drop()
			type stateObservation struct {
				owner  *Transport
				state  TransportStateEvent
				local  netip.AddrPort
				closed bool
			}
			states := make(chan stateObservation, 4)
			if err := tr.SetStateHandler(func(owner *Transport, event TransportStateEvent) {
				closed := false
				if event == TransportStateDestroyed {
					closed = errors.Is(attached.SetReadDeadline(time.Now()), net.ErrClosed)
				}
				states <- stateObservation{owner, event, owner.LocalAddr(), closed}
			}); err != nil {
				t.Fatal(err)
			}
			if err := tr.Shutdown(); err != nil {
				t.Fatal(err)
			}
			shutdown := endpointAwait(t, states)
			if shutdown.owner != tr || shutdown.state != TransportStateShutdown || shutdown.local != bound || tr.Retain() != nil || hold.Retain() != nil {
				t.Fatalf("graceful shutdown did not withdraw canonical acquisition: %+v", shutdown)
			}
			if err := hold.Shutdown(); err != nil {
				t.Fatal(err)
			}
			endpointQuiet(t, states)
			out := filledLoopRequest(t, e)
			want := encodePrepared(t, out.Message())
			result, pending, err := hold.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
			requireLoopInline(t, result, pending, err, want)
			if wire, from := readEndpointUDPTest(t, peer); from != bound || !bytes.Equal(wire, want) {
				t.Fatalf("held UDP after withdrawal = %q from %v", wire, from)
			}
			writeEndpointUDPTest(t, peer, bound, udpIngressFixture("withdrawn"))
			if got := endpointAwait(t, received); got.transport != tr || got.id != "withdrawn" || got.peer != udpEndpointTestAddr(peer) {
				t.Fatalf("held UDP receive after withdrawal = %+v", got)
			}
			endpointQuiet(t, states)
			drop()
			destroyed := endpointAwait(t, states)
			if destroyed.owner != tr || destroyed.state != TransportStateDestroyed || destroyed.local != bound || !destroyed.closed {
				t.Fatalf("final release did not close the attached socket before destruction: %+v", destroyed)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			endpointQuiet(t, states)
		})
	}
}

func TestEndpointUDPUnhandledIngressStaysSilentWithCapabilities(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	if err := e.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS")); err != nil {
		t.Fatal(err)
	}
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	observed := make(chan bool, 2)
	if _, err := e.RegisterModule(Module{Name: "observe-without-handling",
		ReceiveRequest:  func(in *ReceiveContext) bool { observed <- in.Message().IsRequest(); return false },
		ReceiveResponse: func(in *ReceiveContext) bool { observed <- in.Message().IsRequest(); return false },
	}); err != nil {
		t.Fatal(err)
	}
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	request := bytes.Replace(udpIngressFixture("unhandled"), []byte("192.0.2.9:5070"), []byte(udpEndpointTestAddr(peer).String()), 1)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), request)
	if !endpointAwait(t, observed) {
		t.Fatal("unhandled request did not reach observer")
	}
	response := bytes.Replace(request, []byte("OPTIONS sip:server@example.test SIP/2.0"), []byte("SIP/2.0 200 OK"), 1)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), response)
	if endpointAwait(t, observed) {
		t.Fatal("unhandled response did not reach its direction hook")
	}
	requireEndpointUDPQuiet(t, peer)
}

func TestEndpointUDPDoesNotAttachCallerContextAfterFunc(t *testing.T) {
	e := newEndpointTest(t, Config{})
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
		case <-time.After(endpointTestWait):
			t.Error("endpoint cleanup waited on a caller context stop hook")
		}
	})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	caller := &loopReentrantStopContext{Context: context.Background(), done: make(chan struct{}), endpoint: e}
	out := filledLoopRequest(t, e)
	want := encodePrepared(t, out.Message())
	type outcome struct {
		result  TransportSendResult
		pending bool
		err     error
	}
	finished := make(chan outcome, 1)
	completions := make(chan TransportSendResult, 1)
	destination := udpEndpointTestAddr(peer)
	go func() {
		result, pending, err := tr.Send(caller, out, destination, func(_ *SendContext, result TransportSendResult) { completions <- result })
		finished <- outcome{result, pending, err}
	}()
	got := endpointAwait(t, finished)
	requireLoopInline(t, got.result, got.pending, got.err, want)
	if wire, from := readEndpointUDPTest(t, peer); from != tr.LocalAddr() || !bytes.Equal(wire, want) {
		t.Fatalf("UDP send with custom context = %q from %v", wire, from)
	}
	startClose()
	endpointAwait(t, closed)
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if installed, stopped := caller.installed.Load(), caller.stopped.Load(); installed != 0 || stopped != 0 {
		t.Fatalf("UDP send attached caller's AfterFunc %d times and its stop hook %d times", installed, stopped)
	}
	endpointQuiet(t, completions)
}

func TestEndpointUDPWriteLaneCapacityPreservesCallerMessage(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{SocketOperations: 1}})
	defer e.Close()
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	out := filledLoopRequest(t, e)
	message := out.Message()
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	completions := make(chan TransportSendResult, 1)
	result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), func(_ *SendContext, result TransportSendResult) {
		completions <- result
	})
	requireLoopRejected(t, out, message, result, pending, err, ErrEndpointCapacity)
	if out.Transport() != nil || out.EncodedBytes() != nil {
		t.Fatal("UDP capacity rejection retained write-only context state")
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, completions)
}

func TestEndpointUDPActiveIngressIsNotExternalHoldAfterShutdown(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	attached := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	arrived := make(chan udpIngressObservation, 3)
	allow := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(allow) })
	defer unblock()
	registerEndpointDispatchTest(t, e, Module{Name: "blocked-UDP-ingress", ReceiveRequest: func(in *ReceiveContext) bool {
		got := inspectEndpointUDPIngress(in)
		arrived <- got
		if got.id == "first" {
			<-allow
		}
		return true
	}})
	tr, err := e.AttachUDP(attached, UDPOptions{ReadOperations: 2})
	if tr == nil || err != nil {
		t.Fatalf("AttachUDP for two readers = %v, %v", tr, err)
	}
	states := make(chan TransportStateEvent, 3)
	if err := tr.SetStateHandler(func(_ *Transport, state TransportStateEvent) { states <- state }); err != nil {
		t.Fatal(err)
	}
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("first"))
	if got := endpointAwait(t, arrived); got.id != "first" || got.transport != tr {
		t.Fatalf("initial UDP ingress = %+v", got)
	}
	if err := tr.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if event := endpointAwait(t, states); event != TransportStateShutdown {
		t.Fatalf("shutdown state event = %v", event)
	}
	endpointQuiet(t, states)

	// Supply an already-received datagram at the second reader's delivery
	// boundary. The first hook remains active and must not keep admission open.
	second := udpIngressFixture("second")
	packet := socket.Datagram{Count: len(second), Size: len(second), Peer: udpEndpointTestAddr(peer)}
	var scratch sip.Scratch
	tr.state.receiveUDP(e.Parser(), second, &scratch, packet, time.Now())
	endpointQuiet(t, arrived)
	unblock()
	if event := endpointAwait(t, states); event != TransportStateDestroyed {
		t.Fatalf("last admitted ingress did not retire the transport: %v", event)
	}
	if err := attached.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("transport did not close the attached socket before destruction: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	endpointQuiet(t, states)
	endpointQuiet(t, arrived)
}
