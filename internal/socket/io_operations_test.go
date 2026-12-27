package socket

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"syscall"
	"testing"
	"time"
)

const asyncTestTimeout = 3 * time.Second

var asyncTestLoopback = netip.MustParseAddrPort("127.0.0.1:0")

func realService(t *testing.T, limits IOLimits) *IOService {
	t.Helper()
	s, err := NewIOService(limits, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("service cleanup: %v", err)
		}
		if _, ok := realAwait(t, s.Done()); ok {
			t.Error("service Done delivered a value instead of closing")
		}
	})
	return s
}

func realAwait[T any](t *testing.T, ch <-chan T) (T, bool) {
	t.Helper()
	select {
	case value, ok := <-ch:
		return value, ok
	case <-time.After(asyncTestTimeout):
		t.Fatal("timed out waiting for local socket result")
		var zero T
		return zero, false
	}
}

func realEvent(t *testing.T, events <-chan seamCompletion) seamCompletion {
	t.Helper()
	ev, ok := realAwait(t, events)
	if !ok {
		t.Fatal("completion queue closed before delivering a result")
	}
	return ev
}

func realNoEvent(t *testing.T, events <-chan seamCompletion) {
	t.Helper()
	select {
	case event := <-events:
		if event.result.Conn != nil {
			_ = event.result.Conn.Close()
		}
		t.Fatalf("unexpected async notification: %+v", event)
	default:
	}
}

func asyncContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), asyncTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

func asyncUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := ListenUDP("udp4", asyncTestLoopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func asyncUDPAddr(c *net.UDPConn) netip.AddrPort {
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}

func asyncTCP(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := ListenTCP(true, "tcp4", asyncTestLoopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func asyncTCPAddr(l *net.TCPListener) netip.AddrPort {
	return l.Addr().(*net.TCPAddr).AddrPort()
}

func registerUDPForTest(t *testing.T, s *IOService, c *net.UDPConn) *Registration {
	t.Helper()
	r, err := s.RegisterUDP(c)
	if err != nil || r == nil {
		t.Fatalf("RegisterUDP = %v, %v", r, err)
	}
	return r
}

func registerTCPForTest(t *testing.T, s *IOService, c *net.TCPConn) *Registration {
	t.Helper()
	r, err := s.RegisterTCP(c)
	if err != nil || r == nil {
		t.Fatalf("RegisterTCP = %v, %v", r, err)
	}
	return r
}

func registerListenerForTest(t *testing.T, s *IOService, l *net.TCPListener) *Registration {
	t.Helper()
	r, err := s.RegisterListener(l)
	if err != nil || r == nil {
		t.Fatalf("RegisterListener = %v, %v", r, err)
	}
	return r
}

func realPending(t *testing.T, result IOResult, pending bool, err error) {
	t.Helper()
	if err != nil || !pending || result != (IOResult{}) {
		t.Fatalf("async result = %+v, pending %t, admission error %v", result, pending, err)
	}
}

func realInline(t *testing.T, result IOResult, pending bool, err error) {
	t.Helper()
	if err != nil || pending || result.Err != nil {
		t.Fatalf("inline result = %+v, pending %t, admission error %v", result, pending, err)
	}
}

func realRetired(t *testing.T, s *IOService) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := realAwait(t, s.Done()); ok {
		t.Fatal("service Done was not closed")
	}
}

func TestIOServiceSocketRegistrationOwnership(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 2, Operations: 2, Bytes: DatagramBufferSize})
	candidate, kept, rejected := asyncUDP(t), asyncUDP(t), asyncUDP(t)
	first := registerUDPForTest(t, s, candidate)
	if duplicate, err := s.RegisterUDP(candidate); duplicate != nil || err == nil {
		t.Fatalf("duplicate socket attachment = %v, %v", duplicate, err)
	}
	registerUDPForTest(t, s, kept)
	if r, err := s.RegisterUDP(rejected); r != nil || err == nil {
		t.Fatalf("registration over limit = %v, %v", r, err)
	}
	if err := rejected.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatalf("rejected socket ownership transferred: %v", err)
	}
	peer := asyncUDP(t)
	want := []byte("owner retained")
	if n, err := WriteDatagram(peer, want, asyncUDPAddr(rejected)); err != nil || n != len(want) {
		t.Fatalf("send to rejected socket = %d, %v", n, err)
	}
	dst := make([]byte, DatagramBufferSize)
	got, err := ReadDatagram(rejected, dst, len(want))
	if err != nil || got.Count != len(want) || !bytes.Equal(dst[:got.Count], want) {
		t.Fatalf("rejected socket unusable by app after rejection: %+v, %v", got, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := realAwait(t, first.Done()); ok {
		t.Fatal("registration Done was not closed")
	}
	if err := candidate.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("retired owner socket was not closed: %v", err)
	}
	registerUDPForTest(t, s, rejected)
	realRetired(t, s)
	if err := kept.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("service did not close registered socket: %v", err)
	}
}

func TestIOUDPInlineSendQueuedReadyReceiveAndEmptyPacket(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 2, Operations: 4, Bytes: 2 * DatagramBufferSize})
	ctx := asyncContext(t)
	receiver, sender := asyncUDP(t), asyncUDP(t)
	dest, peer := asyncUDPAddr(receiver), asyncUDPAddr(sender)
	rx, tx := registerUDPForTest(t, s, receiver), registerUDPForTest(t, s, sender)
	events := make(chan seamCompletion, 8)
	callback := seamRecord(events)
	want := []byte("A\x00B")
	var send1, send2, receive1, receive2, rejected Operation

	sent, pending, err := tx.WriteUDP(ctx, &send1, IOInline, want, dest, callback)
	realInline(t, sent, pending, err)
	if sent.Count != len(want) || send1.Pending() {
		t.Fatalf("inline UDP result %+v, token still pending %t", sent, send1.Pending())
	}
	dst := make([]byte, DatagramBufferSize)
	syncResult, pending, err := rx.ReadUDP(ctx, &rejected, IOAsync, dst[:len(dst)-1], 3, callback)
	if err == nil || pending || syncResult != (IOResult{}) || rejected.Pending() {
		t.Fatalf("malformed receive buffer was admitted: %+v, pending %t, %v", syncResult, pending, err)
	}
	syncResult, pending, err = rx.ReadUDP(ctx, &receive1, IOAsync, dst, len(want), callback)
	realPending(t, syncResult, pending, err)
	first := realEvent(t, events)
	seamCheckCompletion(t, first, rx, &receive1, len(want), nil)
	if first.result.Datagram != (Datagram{Count: 3, Size: 3, Peer: peer}) || !bytes.Equal(dst[:3], want) {
		t.Fatalf("ready datagram identity/count/payload lost: %+v, %q", first.result.Datagram, dst[:3])
	}

	secondStorage := make([]byte, DatagramBufferSize)
	syncResult, pending, err = rx.ReadUDP(ctx, &receive2, IOAsync, secondStorage, 8, callback)
	realPending(t, syncResult, pending, err)
	realNoEvent(t, events)
	sent, pending, err = tx.WriteUDP(ctx, &send2, IOInline, nil, dest, callback)
	realInline(t, sent, pending, err)
	if sent.Count != 0 {
		t.Fatalf("empty inline send count = %d", sent.Count)
	}
	second := realEvent(t, events)
	seamCheckCompletion(t, second, rx, &receive2, 0, nil)
	if second.result.Datagram != (Datagram{Peer: peer}) {
		t.Fatalf("empty datagram lost successful peer metadata: %+v", second.result.Datagram)
	}
	realRetired(t, s)
	realNoEvent(t, events)
	if send1.Pending() || send2.Pending() || receive1.Pending() || receive2.Pending() {
		t.Fatal("post-delivery operation remains pending")
	}
}

func TestIOUDPConnectedDestinationAndTruncation(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 2, Operations: 3, Bytes: DatagramBufferSize + 16})
	ctx := asyncContext(t)
	receiver := asyncUDP(t)
	sender, err := DialUDP(ctx, "udp4", asyncUDPAddr(receiver), asyncTestLoopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Close() })
	peer := asyncUDPAddr(sender)
	tx, rx := registerUDPForTest(t, s, sender), registerUDPForTest(t, s, receiver)
	events := make(chan seamCompletion, 4)
	callback := seamRecord(events)
	var send, recv Operation
	sent, pending, err := tx.WriteUDP(ctx, &send, IOInline, []byte("prefix"), netip.AddrPort{}, callback)
	realInline(t, sent, pending, err)
	if sent.Count != 6 {
		t.Fatalf("destination-free UDP result = %+v", sent)
	}
	dst := make([]byte, DatagramBufferSize)
	result, pending, err := rx.ReadUDP(ctx, &recv, IOAsync, dst, 2, callback)
	realPending(t, result, pending, err)
	ev := realEvent(t, events)
	seamCheckCompletion(t, ev, rx, &recv, 2, nil)
	dgram := ev.result.Datagram
	if dgram.Count != 2 || dgram.Size != 6 || !dgram.Truncated() || dgram.Peer != peer || string(dst[:2]) != "pr" {
		t.Fatalf("truncated connected datagram = %+v, bytes %q", dgram, dst[:2])
	}
	realRetired(t, s)
	realNoEvent(t, events)
}

func TestIOUDPReadCancellationDeadlineResetAndRetirement(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 1, Operations: 4, Bytes: 4 * DatagramBufferSize})
	ctx := asyncContext(t)
	receiver, sender := asyncUDP(t), asyncUDP(t)
	dest, from := asyncUDPAddr(receiver), asyncUDPAddr(sender)
	rx := registerUDPForTest(t, s, receiver)
	events := make(chan seamCompletion, 8)
	callback := seamRecord(events)
	var canceled, expired, resumed, retired Operation

	result, pending, err := rx.ReadUDP(ctx, &canceled, IOAsync, make([]byte, DatagramBufferSize), 8, callback)
	realPending(t, result, pending, err)
	if !canceled.Pending() || !canceled.Cancel() || canceled.Cancel() {
		t.Fatal("blocked operation cannot be exclusively canceled")
	}
	seamCheckCompletion(t, realEvent(t, events), rx, &canceled, 0, context.Canceled)

	deadline, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	result, pending, err = rx.ReadUDP(deadline, &expired, IOAsync, make([]byte, DatagramBufferSize), 8, callback)
	realPending(t, result, pending, err)
	seamCheckCompletion(t, realEvent(t, events), rx, &expired, 0, context.DeadlineExceeded)

	data := []byte("next")
	if n, err := WriteDatagram(sender, data, dest); err != nil || n != len(data) {
		t.Fatalf("post-cancellation packet send = %d, %v", n, err)
	}
	dst := make([]byte, DatagramBufferSize)
	result, pending, err = rx.ReadUDP(ctx, &resumed, IOAsync, dst, len(data), callback)
	realPending(t, result, pending, err)
	ev := realEvent(t, events)
	seamCheckCompletion(t, ev, rx, &resumed, len(data), nil)
	if ev.result.Datagram.Peer != from || string(dst[:len(data)]) != "next" {
		t.Fatal("deadline or cancellation affected the next receive")
	}

	result, pending, err = rx.ReadUDP(ctx, &retired, IOAsync, make([]byte, DatagramBufferSize), 8, callback)
	realPending(t, result, pending, err)
	if err := rx.Close(); err != nil {
		t.Fatal(err)
	}
	seamCheckCompletion(t, realEvent(t, events), rx, &retired, 0, net.ErrClosed)
	realAwait(t, rx.Done())
	realRetired(t, s)
	realNoEvent(t, events)
}

func TestIOTCPAcceptConnectAndStreamTransfer(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 4, Operations: 6, Bytes: 2 * DatagramBufferSize})
	ctx := asyncContext(t)
	listener := asyncTCP(t)
	address := asyncTCPAddr(listener)
	rx := registerListenerForTest(t, s, listener)
	connector := seamRegister(t, s)
	events := make(chan seamCompletion, 12)
	callback := seamRecord(events)
	var accept1, accept2, acceptRetired, read1, write1, readEOF Operation

	direct, err := DialTCP(ctx, true, "tcp4", address, netip.AddrPort{})
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	first, pending, err := rx.AcceptTCP(ctx, &accept1, IOInline, callback)
	realInline(t, first, pending, err)
	if first.Conn == nil || accept1.Pending() {
		t.Fatalf("inline accept = %+v, pending token %t", first, accept1.Pending())
	}
	defer first.Conn.Close()
	if first.Conn.RemoteAddr().String() != direct.LocalAddr().String() ||
		direct.RemoteAddr().String() != first.Conn.LocalAddr().String() {
		t.Fatal("inline accept endpoints do not correspond to the initiating connection")
	}
	realNoEvent(t, events)

	pendingResult, pending, err := rx.AcceptTCP(ctx, &accept2, IOAsync, callback)
	realPending(t, pendingResult, pending, err)
	pendingResult, pending, err = connector.ConnectTCP(ctx, IOAsync, true, "tcp4", address, netip.AddrPort{}, callback)
	realPending(t, pendingResult, pending, err)
	var accepted, connected *net.TCPConn
	for range 2 {
		ev := realEvent(t, events)
		switch ev.reg {
		case rx:
			seamCheckCompletion(t, ev, rx, &accept2, 0, nil)
			accepted = ev.result.Conn
		case connector:
			seamCheckCompletion(t, ev, connector, nil, 0, nil)
			connected = ev.result.Conn
		default:
			t.Fatalf("unexpected connect/accept identity: %+v", ev)
		}
		if ev.result.Conn != nil {
			t.Cleanup(func() { _ = ev.result.Conn.Close() })
		}
	}
	if accepted == nil || connected == nil || accepted == first.Conn ||
		accepted.RemoteAddr().String() != connected.LocalAddr().String() ||
		accepted.LocalAddr().String() != connected.RemoteAddr().String() {
		t.Fatalf("async accept/dial did not transfer independent peer connections: %v %v", accepted, connected)
	}
	remote := registerTCPForTest(t, s, accepted)
	pendingResult, pending, err = rx.AcceptTCP(ctx, &acceptRetired, IOAsync, callback)
	realPending(t, pendingResult, pending, err)
	if err := rx.Close(); err != nil {
		t.Fatal(err)
	}
	retired := realEvent(t, events)
	seamCheckCompletion(t, retired, rx, &acceptRetired, 0, net.ErrClosed)
	if retired.result.Conn != nil {
		t.Fatal("retired accept transferred a connection")
	}
	realAwait(t, rx.Done())

	if err := connected.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	// The accepted stream remains usable after the listener registration closes.
	const input = "ABCD"
	if n, err := io.WriteString(connected, input); err != nil || n != len(input) {
		t.Fatalf("write into accepted stream = %d, %v", n, err)
	}
	var stream [len(input)]byte
	remaining := stream[:]
	for len(remaining) != 0 {
		limit := min(2, len(remaining))
		progress, pending, err := remote.ReadTCP(ctx, &read1, IOInline, remaining[:limit], callback)
		realInline(t, progress, pending, err)
		if progress.Count < 1 || progress.Count > limit || read1.Pending() {
			t.Fatalf("read stream prefix = %+v, limit %d", progress, limit)
		}
		remaining = remaining[progress.Count:]
	}
	if string(stream[:]) != input {
		t.Fatalf("read stream reordered bytes: %q", stream)
	}

	const response = "reply"
	pendingResult, pending, err = remote.WriteTCP(ctx, &write1, IOAsync, []byte(response), callback)
	realPending(t, pendingResult, pending, err)
	seamCheckCompletion(t, realEvent(t, events), remote, &write1, len(response), nil)
	var reply [len(response)]byte
	if n, err := io.ReadFull(connected, reply[:]); err != nil || n != len(reply) || string(reply[:]) != response {
		t.Fatalf("connected side received %q, count %d, error %v", reply, n, err)
	}
	pendingResult, pending, err = remote.ReadTCP(ctx, &readEOF, IOAsync, make([]byte, 2), callback)
	realPending(t, pendingResult, pending, err)
	if err := connected.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	eof := realEvent(t, events)
	seamCheckCompletion(t, eof, remote, &readEOF, 0, io.EOF)
	if eof.result.Datagram != (Datagram{}) {
		t.Fatal("stream EOF returned datagram metadata")
	}
	realRetired(t, s)
	realNoEvent(t, events)
	if accept1.Pending() || accept2.Pending() || acceptRetired.Pending() || read1.Pending() || write1.Pending() || readEOF.Pending() {
		t.Fatal("service retirement left an operation token pending")
	}
}

func TestIOTCPKeylessConnectRefusalAndCancellation(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 2, Operations: 2, Bytes: 1})
	ctx := asyncContext(t)
	events := make(chan seamCompletion, 4)
	callback := seamRecord(events)
	connector := seamRegister(t, s)
	second := seamRegister(t, s)
	// Reserve and release a local port, matching the handoff's refusal scenario.
	releasedListener := asyncTCP(t)
	refused := asyncTCPAddr(releasedListener)
	if err := releasedListener.Close(); err != nil {
		t.Fatal(err)
	}
	result, pending, err := connector.ConnectTCP(ctx, IOAsync, true, "tcp4", refused, netip.AddrPort{}, callback)
	realPending(t, result, pending, err)
	ev := realEvent(t, events)
	if ev.result.Conn != nil {
		_ = ev.result.Conn.Close()
		t.Fatal("refusal returned an owned connection")
	}
	var opError *net.OpError
	if ev.reg != connector || ev.op != nil || ev.result.Count != 0 ||
		!errors.As(ev.result.Err, &opError) || opError.Op != "dial" || opError.Net != "tcp4" ||
		opError.Timeout() || errors.Is(ev.result.Err, context.Canceled) || errors.Is(ev.result.Err, context.DeadlineExceeded) {
		t.Fatalf("refused connect completion = %+v; want a dial error for the original registration", ev)
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		if !errors.Is(ev.result.Err, syscall.ECONNREFUSED) {
			t.Fatalf("refused connect error = %v; want connection refused", ev.result.Err)
		}
	}

	// A live listener ensures a cancellation bug can't pass as an ordinary refusal.
	live := asyncTCP(t)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	result, pending, err = second.ConnectTCP(stopped, IOAsync, true, "tcp4", asyncTCPAddr(live), netip.AddrPort{}, callback)
	realPending(t, result, pending, err)
	ev = realEvent(t, events)
	seamCheckCompletion(t, ev, second, nil, 0, context.Canceled)
	if ev.result.Conn != nil {
		_ = ev.result.Conn.Close()
		t.Fatal("canceled keyless establishment transferred a connection")
	}
	realRetired(t, s)
	realNoEvent(t, events)
}

func TestIOCanceledLateConnectionIsClosedWithoutTransfer(t *testing.T) {
	for _, tt := range []struct {
		name   string
		retire bool
		cause  error
	}{
		{name: "caller cancellation", cause: context.Canceled},
		{name: "registration retirement", retire: true, cause: net.ErrClosed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			verifyIOLateConnectionDisposal(t, tt.retire, tt.cause)
		})
	}
}

func verifyIOLateConnectionDisposal(t *testing.T, retire bool, cause error) {
	t.Helper()
	s := realService(t, IOLimits{Registrations: 1, Operations: 1, Bytes: 1})
	ctx := asyncContext(t)
	l := asyncTCP(t)
	if err := l.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	peer, err := DialTCP(ctx, true, "tcp4", asyncTCPAddr(l), netip.AddrPort{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	late, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	r := seamRegister(t, s)
	operationContext, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	abandon := make(chan struct{})
	defer close(abandon)
	events := make(chan seamCompletion, 2)
	result, pending, err := r.submit(operationContext, nil, IOAsync, ioRead, 0, seamRecord(events), func(ctx context.Context) IOResult {
		close(started)
		<-ctx.Done()
		select {
		case <-release:
		case <-abandon:
		}
		// Model an establishment that succeeds while cancellation wins.
		return IOResult{Conn: late}
	})
	realPending(t, result, pending, err)
	realAwait(t, started)
	if retire {
		closed := make(chan error, 1)
		go func() { closed <- r.Close() }()
		if err, ok := realAwait(t, closed); !ok || err != nil {
			t.Fatalf("registration Close did not complete successfully while connect was pending: %v", err)
		}
		select {
		case <-r.Done():
			t.Fatal("registration reported retirement before the pending connect returned")
		default:
		}
	} else {
		cancel()
	}
	realNoEvent(t, events)
	close(release)
	ev := realEvent(t, events)
	seamCheckCompletion(t, ev, r, nil, 0, cause)
	if ev.result.Conn != nil {
		t.Fatal("connection whose publication lost to cancellation transferred to the callback")
	}
	if err := late.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("late establishment was not closed by the operation: %v", err)
	}
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if n, err := peer.Read(reply[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("peer did not observe closure of the late connection: %d, %v", n, err)
	}
	if retire {
		if _, ok := realAwait(t, r.Done()); ok {
			t.Fatal("retirement notification did not close")
		}
	}
	realRetired(t, s)
	realNoEvent(t, events)
}
