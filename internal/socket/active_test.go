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
	"testing/synctest"
	"time"
)

type activeUDPEvent struct {
	owner   *Active
	packet  []byte
	result  Datagram
	cause   error
	borrow  bool
	context string
}

type activeReadEvent struct {
	owner *Active
	data  string
	cause error
}

type activeAcceptEvent struct {
	owner *Active
	conn  *net.TCPConn
	peer  netip.AddrPort
	cause error
}

type activeConnectEvent struct {
	owner *Active
	cause error
}

type activeSendEvent struct {
	owner  *Active
	op     *Operation
	result IOResult
}

func testActivate(t *testing.T, r *Registration, options ActiveOptions) *Active {
	t.Helper()
	a, err := Activate(r, options)
	if err != nil || a == nil {
		t.Fatalf("Activate = %v, %v", a, err)
	}
	return a
}

func realTestActivate(t *testing.T, r *Registration, options ActiveOptions) *Active {
	t.Helper()
	a := testActivate(t, r, options)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Errorf("active socket cleanup: %v", err)
		}
		waitActiveDone(t, a.Done())
	})
	return a
}

func realActiveTestService(t *testing.T) *IOService {
	t.Helper()
	return realService(t, IOLimits{Registrations: 8, Operations: 12, Bytes: 4 * DatagramBufferSize})
}

func waitActiveDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	if _, ok := realAwait(t, done); ok {
		t.Fatal("completion channel sent rather than closed")
	}
}

func expectActiveQuiet[T any](t *testing.T, events <-chan T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected extra active callback: %+v", event)
	default:
	}
}

func sendToActiveUDP(t *testing.T, sender *net.UDPConn, dest netip.AddrPort, value []byte) {
	t.Helper()
	if n, err := WriteDatagram(sender, value, dest); err != nil || n != len(value) {
		t.Fatalf("loopback datagram write = %d, %v; want %d", n, err, len(value))
	}
}

func TestActiveUDPBindReceiveContinuationAndTruncation(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	a, local, err := BindActiveUDP(s, "udp4", asyncTestLoopback, ActiveOptions{})
	if err != nil || a == nil || local.Addr() != asyncTestLoopback.Addr() || local.Port() == 0 {
		t.Fatalf("BindActiveUDP = %v, %s, %v; want a live bound loopback socket", a, local, err)
	}
	sender := asyncUDP(t)
	peer := asyncUDPAddr(sender)
	storage := make([]byte, DatagramBufferSize)
	events := make(chan activeUDPEvent, 8)
	const applicationState = "local receiver context"
	count := 0
	chain, err := a.StartUDP(ctx, storage, 3, func(owner *Active, packet []byte, result Datagram, cause error) bool {
		count++
		events <- activeUDPEvent{
			owner: owner, packet: bytes.Clone(packet), result: result, cause: cause,
			borrow: len(packet) != 0 && &packet[0] == &storage[0], context: applicationState,
		}
		return count < 3
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, payload := range [][]byte{[]byte("A\x00B"), []byte("truncated"), nil} {
		sendToActiveUDP(t, sender, local, payload)
		event, ok := realAwait(t, events)
		if !ok || event.owner != a || event.context != applicationState {
			t.Fatalf("active UDP callback = %+v, present %t", event, ok)
		}
		switch i {
		case 1:
			if event.cause == nil || event.packet != nil || event.result.Count != 0 {
				t.Fatalf("truncation exposed admitted bytes or no error: %+v", event)
			}
		default:
			if event.cause != nil || event.result != (Datagram{Count: len(payload), Size: len(payload), Peer: peer}) ||
				!bytes.Equal(event.packet, payload) || len(payload) != 0 && !event.borrow {
				t.Fatalf("complete UDP callback = %+v; want %q from %s", event, payload, peer)
			}
		}
	}
	waitActiveDone(t, chain)
	sendToActiveUDP(t, sender, local, []byte("end"))
	expectActiveQuiet(t, events)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	expectActiveQuiet(t, events)
}

func TestActiveUDPReceiveCallbackRetainsByteBudget(t *testing.T) {
	s := realService(t, IOLimits{Registrations: 1, Operations: 2, Bytes: DatagramBufferSize})
	ctx := asyncContext(t)
	a, local, err := BindActiveUDP(s, "udp4", asyncTestLoopback, ActiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	peer := asyncUDP(t)
	peerAddr := asyncUDPAddr(peer)
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	entered := make(chan activeUDPEvent, 1)
	release, abort := make(chan struct{}), make(chan struct{})
	defer close(abort)
	chain, err := a.StartUDP(ctx, make([]byte, DatagramBufferSize), 8, func(owner *Active, data []byte, result Datagram, cause error) bool {
		entered <- activeUDPEvent{owner: owner, packet: bytes.Clone(data), result: result, cause: cause}
		select {
		case <-release:
		case <-abort:
		}
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	sendToActiveUDP(t, peer, local, []byte("start"))
	event, ok := realAwait(t, entered)
	if !ok || event.owner != a || event.cause != nil || string(event.packet) != "start" || event.result.Peer != peerAddr {
		t.Fatalf("holding receive callback got %+v, present %t", event, ok)
	}
	var op Operation
	rejected := make(chan activeSendEvent, 2)
	result, pending, err := a.SendUDP(ctx, &op, IOAsync, []byte("x"), peerAddr, func(owner *Active, op *Operation, result IOResult) {
		rejected <- activeSendEvent{owner, op, result}
	})
	if err == nil || pending || result != (IOResult{}) || op.Pending() {
		t.Fatalf("send exceeded receive workspace budget: %+v, pending %t, %v, token pending %t", result, pending, err, op.Pending())
	}
	expectActiveQuiet(t, rejected)
	close(release)
	waitActiveDone(t, chain)

	accepted := make(chan activeSendEvent, 2)
	result, pending, err = a.SendUDP(ctx, &op, IOAsync, []byte("y"), peerAddr, func(owner *Active, op *Operation, result IOResult) {
		accepted <- activeSendEvent{owner, op, result}
	})
	realPending(t, result, pending, err)
	completed, ok := realAwait(t, accepted)
	if !ok || completed.owner != a || completed.op != &op || completed.result.Count != 1 || completed.result.Err != nil {
		t.Fatalf("resubmitting the rejected token after the receive released its budget = %+v, present %t", completed, ok)
	}
	dst := make([]byte, DatagramBufferSize)
	got, err := ReadDatagram(peer, dst, 1)
	if err != nil || got != (Datagram{Count: 1, Size: 1, Peer: local}) || dst[0] != 'y' {
		t.Fatalf("actual datagram after budget release = %+v, byte %q, error %v", got, dst[0], err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	if op.Pending() {
		t.Fatal("resubmitted token did not retire")
	}
	expectActiveQuiet(t, rejected)
	expectActiveQuiet(t, accepted)
}

func TestActiveAttachmentAndCloseInsideUDPReceive(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	receiver, sender := asyncUDP(t), asyncUDP(t)
	local := asyncUDPAddr(receiver)
	reg := registerUDPForTest(t, s, receiver)
	a := realTestActivate(t, reg, ActiveOptions{})
	if duplicate, err := Activate(reg, ActiveOptions{}); duplicate != nil || err == nil {
		t.Fatalf("second attachment = %v, %v", duplicate, err)
	}
	var rawOp Operation
	rawEvents := make(chan seamCompletion, 1)
	if result, pending, err := reg.ReadUDP(ctx, &rawOp, IOAsync, make([]byte, DatagramBufferSize), 8, seamRecord(rawEvents)); err == nil || pending || result != (IOResult{}) || rawOp.Pending() {
		t.Fatalf("raw read admitted after ownership transferred: %+v, pending %t, %v", result, pending, err)
	}
	type result struct {
		event activeUDPEvent
		close error
	}
	seen := make(chan result, 4)
	chain, err := a.StartUDP(ctx, make([]byte, DatagramBufferSize), 8, func(owner *Active, payload []byte, d Datagram, cause error) bool {
		seen <- result{
			event: activeUDPEvent{owner: owner, packet: bytes.Clone(payload), result: d, cause: cause},
			close: owner.Close(),
		}
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	sendToActiveUDP(t, sender, local, []byte("close"))
	got, ok := realAwait(t, seen)
	if !ok || got.close != nil || got.event.owner != a || string(got.event.packet) != "close" || got.event.cause != nil {
		t.Fatalf("callback-initiated close = %+v, present %t", got, ok)
	}
	waitActiveDone(t, chain)
	waitActiveDone(t, a.Done())
	if err := receiver.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("underlying UDP socket survived active close: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	expectActiveQuiet(t, seen)
	realNoEvent(t, rawEvents)
}

func activeTCPPair(t *testing.T, ctx context.Context) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	l := asyncTCP(t)
	if err := l.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	peer, err := DialTCP(ctx, true, "tcp4", asyncTCPAddr(l), netip.AddrPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	c, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	return c, peer
}

func TestActiveTCPReadyReadRemainderAndEOF(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	c, peer := activeTCPPair(t, ctx)
	a := realTestActivate(t, registerTCPForTest(t, s, c), ActiveOptions{})
	events := make(chan activeReadEvent, 8)
	firstRelease, abort := make(chan struct{}), make(chan struct{})
	defer close(abort)
	calls := 0
	callback := func(owner *Active, received []byte, cause error) (int, bool) {
		calls++
		events <- activeReadEvent{owner, string(received), cause}
		switch calls {
		case 1:
			select {
			case <-firstRelease:
			case <-abort:
				return 0, false
			}
			return len(received), true
		case 2:
			copy(received, received[1:])
			return len(received) - 1, true
		default:
			return 0, false
		}
	}
	if n, err := io.WriteString(peer, "A"); n != 1 || err != nil {
		t.Fatalf("preloaded stream write = %d, %v", n, err)
	}
	type startResult struct {
		done <-chan struct{}
		err  error
	}
	started := make(chan startResult, 1)
	go func() {
		done, err := a.StartTCP(ctx, make([]byte, 8), callback)
		started <- startResult{done, err}
	}()
	first, _ := realAwait(t, events)
	start, _ := realAwait(t, started)
	if start.err != nil || start.done == nil || first.owner != a || first.data != "A" || first.cause != nil {
		t.Fatalf("start with ready TCP data = %+v, callback %+v", start, first)
	}
	close(firstRelease)
	if n, err := io.WriteString(peer, "B"); n != 1 || err != nil {
		t.Fatalf("stream continuation write = %d, %v", n, err)
	}
	second, _ := realAwait(t, events)
	if second.owner != a || second.data != "AB" || second.cause != nil {
		t.Fatalf("read did not prepend saved bytes: %+v", second)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	eof, _ := realAwait(t, events)
	if eof.owner != a || eof.data != "B" || !errors.Is(eof.cause, io.EOF) {
		t.Fatalf("terminal read did not retain saved suffix: %+v", eof)
	}
	waitActiveDone(t, start.done)
	expectActiveQuiet(t, events)
}

func TestActiveAcceptContinuesAndTransferredConnectionsOutliveListener(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	listener := asyncTCP(t)
	local := asyncTCPAddr(listener)
	a := realTestActivate(t, registerListenerForTest(t, s, listener), ActiveOptions{})
	events := make(chan activeAcceptEvent, 8)
	calls := 0
	chain, err := a.StartAccept(ctx, func(owner *Active, conn *net.TCPConn, peer netip.AddrPort, cause error) bool {
		calls++
		events <- activeAcceptEvent{owner, conn, peer, cause}
		return calls == 1
	})
	if err != nil {
		t.Fatal(err)
	}
	dial := func() *net.TCPConn {
		t.Helper()
		c, err := DialTCP(ctx, true, "tcp4", local, netip.AddrPort{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if err := c.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
			t.Fatal(err)
		}
		return c
	}
	var clients, accepted []*net.TCPConn
	for range 2 {
		client := dial()
		event, ok := realAwait(t, events)
		if event.conn != nil {
			t.Cleanup(func() { _ = event.conn.Close() })
		}
		if !ok || event.owner != a || event.conn == nil || event.cause != nil ||
			event.peer != client.LocalAddr().(*net.TCPAddr).AddrPort() ||
			event.conn.RemoteAddr().String() != client.LocalAddr().String() ||
			event.conn.LocalAddr().String() != client.RemoteAddr().String() {
			t.Fatalf("wrong active accept result %+v for %s", event, client.LocalAddr())
		}
		clients = append(clients, client)
		accepted = append(accepted, event.conn)
	}
	if accepted[0] == accepted[1] {
		t.Fatal("two accepted connections share an identity")
	}
	waitActiveDone(t, chain)
	dial() // A third client can queue on the live listener but cannot restart the chain.
	expectActiveQuiet(t, events)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	for i, server := range accepted {
		if err := server.SetWriteDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
			t.Fatal(err)
		}
		want := []byte{byte('a' + i)}
		if n, err := server.Write(want); n != 1 || err != nil {
			t.Fatalf("accepted connection stopped after listener close: %d, %v", n, err)
		}
		var got [1]byte
		if n, err := io.ReadFull(clients[i], got[:]); n != 1 || err != nil || !bytes.Equal(got[:], want) {
			t.Fatalf("accepted connection %d correlated wrong client: %d, %v, %q", i, n, err, got)
		}
	}
	expectActiveQuiet(t, events)
}

func TestActiveAcceptReportsTerminalErrorWithoutConnection(t *testing.T) {
	s := realActiveTestService(t)
	listener := asyncTCP(t)
	a := realTestActivate(t, registerListenerForTest(t, s, listener), ActiveOptions{})
	ctx, cancel := context.WithTimeout(asyncContext(t), 40*time.Millisecond)
	defer cancel()
	events := make(chan activeAcceptEvent, 4)
	chain, err := a.StartAccept(ctx, func(owner *Active, conn *net.TCPConn, peer netip.AddrPort, cause error) bool {
		events <- activeAcceptEvent{owner, conn, peer, cause}
		return true // A terminal error nevertheless ends an accept chain.
	})
	if err != nil {
		t.Fatal(err)
	}
	event, ok := realAwait(t, events)
	if event.conn != nil {
		_ = event.conn.Close()
	}
	if !ok || event.owner != a || event.conn != nil || event.peer.IsValid() || !errors.Is(event.cause, context.DeadlineExceeded) {
		t.Fatalf("failed active accept = %+v, present %t", event, ok)
	}
	waitActiveDone(t, chain)
	expectActiveQuiet(t, events)
}

func TestActiveReadStreamUsesPromotedConnection(t *testing.T) {
	s := realActiveTestService(t)
	listener := asyncTCP(t)
	ctx := asyncContext(t)
	a := realTestActivate(t, seamRegister(t, s), ActiveOptions{})
	if local, peer := a.TCPAddresses(); local.IsValid() || peer.IsValid() {
		t.Fatalf("pending connector addresses = %v, %v", local, peer)
	}
	if pending, err := a.ConnectTCP(ctx, IOInline, true, "tcp4", asyncTCPAddr(listener), netip.AddrPort{}, nil); pending || err != nil {
		t.Fatalf("inline active connect = %t, %v", pending, err)
	}
	if err := listener.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	peer, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	localAddr, peerAddr := a.TCPAddresses()
	if localAddr != peer.RemoteAddr().(*net.TCPAddr).AddrPort() || peerAddr != asyncTCPAddr(listener) {
		t.Fatalf("promoted connector addresses = %v, %v", localAddr, peerAddr)
	}
	var storage [2]byte
	canceled, cancel := context.WithCancelCause(ctx)
	cause := errors.New("stream read canceled")
	cancel(cause)
	if result := a.ReadStream(canceled, storage[:]); result.Count != 0 || !errors.Is(result.Err, cause) {
		t.Fatalf("canceled read = %+v", result)
	}
	if err := peer.SetWriteDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte{'a', 0}); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for {
		result := a.ReadStream(ctx, storage[:])
		got = append(got, storage[:result.Count]...)
		if result.Err != nil {
			if !errors.Is(result.Err, io.EOF) {
				t.Fatal(result.Err)
			}
			break
		}
	}
	if !bytes.Equal(got, []byte{'a', 0}) {
		t.Fatalf("read promoted stream %q", got)
	}
}

func TestActivePendingConnectRefusalAndPromotion(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	a := realTestActivate(t, seamRegister(t, s), ActiveOptions{})
	events := make(chan activeConnectEvent, 8)
	report := func(owner *Active, err error) { events <- activeConnectEvent{owner, err} }
	released := asyncTCP(t)
	refusedAddr := asyncTCPAddr(released)
	if err := released.Close(); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.ConnectTCP(ctx, IOAsync, true, "tcp4", refusedAddr, netip.AddrPort{}, report); !pending || err != nil {
		t.Fatalf("refused active connect returned pending %t, %v", pending, err)
	}
	refused, ok := realAwait(t, events)
	var dialError *net.OpError
	if !ok || refused.owner != a || !errors.As(refused.cause, &dialError) || dialError.Op != "dial" || dialError.Net != "tcp4" ||
		dialError.Timeout() || errors.Is(refused.cause, context.Canceled) {
		t.Fatalf("refusal callback = %+v, present %t", refused, ok)
	}
	if (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && !errors.Is(refused.cause, syscall.ECONNREFUSED) {
		t.Fatalf("dial error = %v; want connection refused", refused.cause)
	}

	listener := asyncTCP(t)
	if err := listener.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.ConnectTCP(ctx, IOAsync, true, "tcp4", asyncTCPAddr(listener), netip.AddrPort{}, report); !pending || err != nil {
		t.Fatalf("retry active connect returned pending %t, %v", pending, err)
	}
	connected, ok := realAwait(t, events)
	if !ok || connected.owner != a || connected.cause != nil {
		t.Fatalf("successful promotion callback = %+v, present %t", connected, ok)
	}
	peer, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	sendEvents := make(chan activeSendEvent, 4)
	var op Operation
	const payload = "same active"
	result, pending, err := a.SendTCP(ctx, &op, IOInline, []byte(payload), func(owner *Active, operation *Operation, result IOResult) {
		sendEvents <- activeSendEvent{owner, operation, result}
	})
	realInline(t, result, pending, err)
	if result.Count != len(payload) || op.Pending() {
		t.Fatalf("promoted stream inline send = %+v, token pending %t", result, op.Pending())
	}
	dst := make([]byte, len(payload))
	if n, err := io.ReadFull(peer, dst); n != len(payload) || err != nil || string(dst) != payload {
		t.Fatalf("promoted peer received %q, count %d, error %v", dst, n, err)
	}
	var queued Operation
	const next = "async data\x00"
	pendingResult, pending, err := a.SendTCP(ctx, &queued, IOAsync, []byte(next), func(owner *Active, operation *Operation, result IOResult) {
		sendEvents <- activeSendEvent{owner, operation, result}
	})
	realPending(t, pendingResult, pending, err)
	done, ok := realAwait(t, sendEvents)
	if !ok || done.owner != a || done.op != &queued || done.result.Count != len(next) || done.result.Err != nil {
		t.Fatalf("promoted stream async send = %+v, present %t", done, ok)
	}
	dst = make([]byte, len(next))
	if n, err := io.ReadFull(peer, dst); n != len(next) || err != nil || string(dst) != next {
		t.Fatalf("promoted peer received %q, count %d, error %v", dst, n, err)
	}
	if pending, err := a.ConnectTCP(ctx, IOAsync, true, "tcp4", asyncTCPAddr(listener), netip.AddrPort{}, report); pending || err == nil {
		t.Fatalf("a second connect was admitted after promotion: pending %t, %v", pending, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	if n, err := peer.Read(dst); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("promoted socket not closed with its original active owner: %d, %v", n, err)
	}
	expectActiveQuiet(t, events)
	expectActiveQuiet(t, sendEvents)
}

func TestActiveInlineUDPReportsCountWithoutSendCallback(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	a, local, err := BindActiveUDP(s, "udp4", asyncTestLoopback, ActiveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	peer := asyncUDP(t)
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	events := make(chan activeSendEvent, 4)
	var op Operation
	want := []byte("A\x00B")
	result, pending, err := a.SendUDP(ctx, &op, IOInline, want, asyncUDPAddr(peer), func(owner *Active, operation *Operation, result IOResult) {
		events <- activeSendEvent{owner, operation, result}
	})
	realInline(t, result, pending, err)
	if result.Count != len(want) || op.Pending() {
		t.Fatalf("inline UDP result %+v, pending token %t", result, op.Pending())
	}
	dst := make([]byte, DatagramBufferSize)
	got, err := ReadDatagram(peer, dst, len(want))
	if err != nil || got != (Datagram{Count: len(want), Size: len(want), Peer: local}) || !bytes.Equal(dst[:got.Count], want) {
		t.Fatalf("inline active UDP packet %+v, %v", got, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	expectActiveQuiet(t, events)
}

func TestActiveInlineTCPConnectReturnsOutcomeWithoutCallback(t *testing.T) {
	s := realActiveTestService(t)
	ctx := asyncContext(t)
	a := realTestActivate(t, seamRegister(t, s), ActiveOptions{})
	events := make(chan activeConnectEvent, 4)
	report := func(owner *Active, err error) { events <- activeConnectEvent{owner, err} }

	released := asyncTCP(t)
	refused := asyncTCPAddr(released)
	if err := released.Close(); err != nil {
		t.Fatal(err)
	}
	pending, err := a.ConnectTCP(ctx, IOInline, true, "tcp4", refused, netip.AddrPort{}, report)
	var dialError *net.OpError
	if pending || !errors.As(err, &dialError) || dialError.Op != "dial" || dialError.Net != "tcp4" || dialError.Timeout() {
		t.Fatalf("inline refused connect returned pending %t, %v", pending, err)
	}
	expectActiveQuiet(t, events)

	listener := asyncTCP(t)
	if err := listener.SetDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.ConnectTCP(ctx, IOInline, true, "tcp4", asyncTCPAddr(listener), netip.AddrPort{}, report); pending || err != nil {
		t.Fatalf("inline successful connect returned pending %t, %v", pending, err)
	}
	server, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	waitActiveDone(t, a.Done())
	if err := server.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var dst [1]byte
	if n, err := server.Read(dst[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("inline promoted socket did not retire with its active owner: %d, %v", n, err)
	}
	expectActiveQuiet(t, events)
}

func TestActiveReadDeliversBytesBeforeSimultaneousTerminalError(t *testing.T) {
	for _, terminal := range []error{io.EOF, io.ErrUnexpectedEOF} {
		t.Run(terminal.Error(), func(t *testing.T) {
			var reads int
			var events []activeReadEvent
			receiveTCP(context.Background(), make([]byte, 8), func(dst []byte) IOResult {
				reads++
				if reads != 1 {
					t.Fatal("terminal error prompted another underlying read")
				}
				return IOResult{Count: copy(dst, "ABC"), Err: terminal}
			}, func(data []byte, cause error) (int, bool) {
				events = append(events, activeReadEvent{data: string(data), cause: cause})
				if cause == nil {
					copy(data, data[1:])
					return len(data) - 1, true
				}
				return 0, true // A terminal result stops regardless of the requested continuation.
			})
			if reads != 1 || len(events) != 2 || events[0].data != "ABC" || events[0].cause != nil ||
				events[1].data != "BC" || !errors.Is(events[1].cause, terminal) {
				t.Fatalf("read count %d and events %+v", reads, events)
			}
		})
	}
	t.Run("entire buffer retained at EOF", func(t *testing.T) {
		const payload = "ABC"
		var reads int
		var events []activeReadEvent
		receiveTCP(context.Background(), make([]byte, len(payload)), func(dst []byte) IOResult {
			reads++
			return IOResult{Count: copy(dst, payload), Err: io.EOF}
		}, func(data []byte, cause error) (int, bool) {
			events = append(events, activeReadEvent{data: string(data), cause: cause})
			if cause == nil {
				return len(data), true
			}
			return 0, false
		})
		if reads != 1 || len(events) != 2 || events[0].data != payload || events[0].cause != nil ||
			events[1].data != payload || !errors.Is(events[1].cause, io.EOF) {
			t.Fatalf("full retained buffer with EOF lost bytes: reads %d, results %+v", reads, events)
		}
	})
}

func TestActiveWholeWriteProgressAndFailure(t *testing.T) {
	partFailure := errors.New("stream write failed after progress")
	for _, tt := range []struct {
		name      string
		writes    []IOResult
		remaining []string
		count     int
		want      error
	}{
		{
			name:      "complete after short writes",
			writes:    []IOResult{{Count: 1}, {Count: 2}, {Count: 1}},
			remaining: []string{"ABCD", "BCD", "D"},
			count:     4,
		},
		{
			name:      "error includes prior and current progress",
			writes:    []IOResult{{Count: 1}, {Count: 1, Err: partFailure}},
			remaining: []string{"ABCD", "BCD"},
			count:     2,
			want:      partFailure,
		},
		{
			name:      "zero progress ends the send",
			writes:    []IOResult{{Count: 1}, {}},
			remaining: []string{"ABCD", "BCD"},
			count:     1,
			want:      io.ErrNoProgress,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			result := writeWholeTCP([]byte("ABCD"), func(remaining []byte) (int, error) {
				if calls >= len(tt.writes) || string(remaining) != tt.remaining[calls] {
					t.Fatalf("write %d remaining = %q", calls, remaining)
				}
				outcome := tt.writes[calls]
				calls++
				return outcome.Count, outcome.Err
			})
			if calls != len(tt.writes) || result.Count != tt.count || !errors.Is(result.Err, tt.want) {
				t.Fatalf("whole write = %+v after %d calls", result, calls)
			}
		})
	}
}

func TestActiveCallbackPolicyAndUnrelatedRegistration(t *testing.T) {
	for _, tt := range []struct {
		name       string
		serviceYes bool
		options    ActiveOptions
		overlaps   bool
	}{
		{name: "inherits concurrent for partial", serviceYes: true, options: ActiveOptions{PartialWrites: true}, overlaps: true},
		{name: "forces serial for partial", serviceYes: true, options: ActiveOptions{PartialWrites: true, CallbackPolicy: SerialActiveCallbacks}},
		{name: "forces concurrency for partial", options: ActiveOptions{PartialWrites: true, CallbackPolicy: ConcurrentActiveCallbacks}, overlaps: true},
		{name: "whole stream forces serialization", serviceYes: true, options: ActiveOptions{CallbackPolicy: ConcurrentActiveCallbacks}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := seamService(t, IOLimits{Registrations: 2, Operations: 4, Bytes: 16}, tt.serviceYes)
				defer s.Close()
				a := testActivate(t, seamRegister(t, s), tt.options)
				unrelated := testActivate(t, seamRegister(t, s), ActiveOptions{})
				entered := make(chan struct{})
				release, abort := make(chan struct{}), make(chan struct{})
				defer close(abort)
				firstClaim, secondClaim, otherClaim := make(chan bool, 1), make(chan bool, 1), make(chan bool, 1)
				go func() {
					firstClaim <- a.dispatch(false, func(bool) {
						close(entered)
						select {
						case <-release:
						case <-abort:
						}
					})
				}()
				seamTake(t, entered)
				go func() {
					secondClaim <- a.dispatch(false, func(closing bool) {
						if closing {
							t.Error("active callback invoked in retirement")
						}
					})
				}()
				go func() { otherClaim <- unrelated.dispatch(false, func(bool) {}) }()
				if !seamTake(t, otherClaim) {
					t.Fatal("unrelated registration could not claim a callback while first was active")
				}
				if tt.overlaps {
					if !seamTake(t, secondClaim) {
						t.Fatal("configured concurrent callback could not proceed")
					}
				} else {
					seamQuiet(t, secondClaim)
				}
				close(release)
				if !seamTake(t, firstClaim) {
					t.Fatal("first callback claim was suppressed")
				}
				if !tt.overlaps && !seamTake(t, secondClaim) {
					t.Fatal("serialized callback never resumed")
				}
			})
		})
	}
}

func TestActiveCloseSuppressesQueuedNonterminalClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := seamService(t, IOLimits{Registrations: 1, Operations: 2, Bytes: 16}, false)
		defer s.Close()
		a := testActivate(t, seamRegister(t, s), ActiveOptions{})
		entered, release, abort := make(chan struct{}), make(chan struct{}), make(chan struct{})
		defer close(abort)
		first, queued := make(chan bool, 1), make(chan bool, 1)
		invoked := make(chan struct{}, 1)
		go func() {
			first <- a.dispatch(false, func(bool) {
				close(entered)
				select {
				case <-release:
				case <-abort:
				}
			})
		}()
		seamTake(t, entered)
		go func() { queued <- a.dispatch(false, func(bool) { invoked <- struct{}{} }) }()
		seamQuiet(t, queued)
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		close(release)
		if !seamTake(t, first) || seamTake(t, queued) {
			t.Fatal("retirement did not suppress the queued receive without canceling the claimed callback")
		}
		seamQuiet(t, invoked)
		seamTake(t, a.Done())
	})
}

func TestActiveCloseJoinsOutstandingSendAndPreservesProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := seamService(t, IOLimits{Registrations: 1, Operations: 2, Bytes: 16}, false)
		defer s.Close()
		a := testActivate(t, seamRegister(t, s), ActiveOptions{})
		var op Operation
		started, ioCanceled := make(chan struct{}), make(chan struct{})
		release, callbackRelease, abort := make(chan struct{}), make(chan struct{}), make(chan struct{})
		defer close(abort)
		events := make(chan activeSendEvent, 4)
		result, pending, err := a.submitSend(context.Background(), &op, IOAsync, 3,
			func(owner *Active, operation *Operation, result IOResult) {
				events <- activeSendEvent{owner, operation, result}
				select {
				case <-callbackRelease:
				case <-abort:
				}
			},
			func(ctx context.Context) IOResult {
				close(started)
				<-ctx.Done()
				close(ioCanceled)
				select {
				case <-release:
				case <-abort:
				}
				return IOResult{Count: 1}
			})
		realPending(t, result, pending, err)
		seamTake(t, started)
		closed := make(chan error, 1)
		go func() { closed <- a.Close() }()
		seamTake(t, ioCanceled)
		seamQuiet(t, closed)
		seamQuiet(t, events)
		close(release)
		event := seamTake(t, events)
		if event.owner != a || event.op != &op || event.result.Count != 1 || !errors.Is(event.result.Err, net.ErrClosed) {
			t.Fatalf("terminal active send = %+v", event)
		}
		if !op.Pending() || op.Cancel() {
			t.Fatal("send token was not retained through the terminal callback")
		}
		seamQuiet(t, closed)
		close(callbackRelease)
		if err := seamTake(t, closed); err != nil {
			t.Fatal(err)
		}
		seamTake(t, a.Done())
		if op.Pending() || op.Cancel() {
			t.Fatal("send token did not retire after Close and Done")
		}
		seamQuiet(t, events)
	})
}

type activeReentrantStopContext struct {
	context.Context
	done <-chan struct{}
	stop func() bool
}

func (c activeReentrantStopContext) Done() <-chan struct{} { return c.done }

func (c activeReentrantStopContext) AfterFunc(func()) func() bool { return c.stop }

func TestActiveSendContextStopCanCloseOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := seamService(t, IOLimits{Registrations: 1, Operations: 1, Bytes: 4}, false)
		defer s.Close()
		a := testActivate(t, seamRegister(t, s), ActiveOptions{})
		stopped := make(chan error, 1)
		parent := activeReentrantStopContext{
			Context: context.Background(),
			done:    make(chan struct{}),
			stop: func() bool {
				stopped <- a.Close()
				return true
			},
		}
		var op Operation
		events := make(chan activeSendEvent, 2)
		result, pending, err := a.submitSend(parent, &op, IOAsync, 3,
			func(owner *Active, operation *Operation, result IOResult) {
				events <- activeSendEvent{owner, operation, result}
			}, func(context.Context) IOResult { return IOResult{Count: 3} })
		realPending(t, result, pending, err)
		event := seamTake(t, events)
		if event.owner != a || event.op != &op || event.result.Count != 3 || event.result.Err != nil {
			t.Fatalf("successful active send = %+v", event)
		}
		if err := seamTake(t, stopped); err != nil {
			t.Fatal(err)
		}
		seamTake(t, a.Done())
		if op.Pending() {
			t.Fatal("context cleanup left the send token pending")
		}
		seamQuiet(t, events)
		seamQuiet(t, stopped)
	})
}
