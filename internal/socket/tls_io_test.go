package socket

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tlsReadEvent struct {
	stream       *TLSStream
	data         []byte
	err          error
	usedSupplied bool
	capacity     int
}

type tlsSendEvent struct {
	stream   *TLSStream
	op       *Operation
	result   IOResult
	opActive bool
}

func tlsSendNotify(events chan<- tlsSendEvent) TLSSendCompletion {
	return func(stream *TLSStream, op *Operation, result IOResult) {
		events <- tlsSendEvent{stream, op, result, op.Pending()}
	}
}

func tlsEvent[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	event, ok := realAwait(t, events)
	if !ok {
		t.Fatal("TLS callback channel closed before result")
	}
	return event
}

func tlsNoEvent[T any](t *testing.T, events <-chan T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected TLS callback: %+v", event)
	default:
	}
}

func tlsAwaitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	if _, ok := realAwait(t, done); ok {
		t.Fatal("TLS completion signal delivered a value instead of closing")
	}
}

func tlsInlineSend(t *testing.T, ctx context.Context, stream *TLSStream, payload []byte, completion TLSSendCompletion) {
	t.Helper()
	var op Operation
	result, pending, err := stream.Send(ctx, &op, IOInline, payload, completion)
	if pending || err != nil || result.Err != nil || result.Count != len(payload) || op.Pending() {
		t.Fatalf("inline TLS send = %+v, %t, %v, operation active %t", result, pending, err, op.Pending())
	}
}

func tlsReadStart(t *testing.T, ctx context.Context, stream *TLSStream, storage []byte, capacity int, receive TLSReceive) <-chan struct{} {
	t.Helper()
	done, err := stream.StartRead(ctx, storage, capacity, receive)
	if done == nil || err != nil {
		t.Fatalf("TLS StartRead(%d) = %v, %v", capacity, done, err)
	}
	return done
}

func tlsManagedPeers(t *testing.T, manager *TLSHandshakes) (*TLSListener, *TLSStream, *TLSStream) {
	t.Helper()
	ca := newHandshakeCA(t, "TLS I/O root")
	options := tls12HandshakeOptions()
	serverCert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "TLS I/O server", []string{handshakeReference}, nil)
	listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: serverCert})
	policy := handshakeClient(t, TLSClientOptions{TLSOptions: options, ExpectedIdentity: handshakeReference, Roots: ca.roots()})
	ctx := handshakeContext(t)
	server, accepts := handshakeAccept(t, listener, ctx)
	client, dials := handshakeDial(t, manager, policy, listener.Addr(), ctx)
	return listener, handshakeRequireSuccess(t, handshakeOutcome(t, client, dials)), handshakeRequireSuccess(t, handshakeOutcome(t, server, accepts))
}

func TestTLSIOAfterListenerCloseAndReadRemainder(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	listener, client, server := tlsManagedPeers(t, manager)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	tlsAwaitDone(t, listener.Done())
	ctx := handshakeContext(t)
	storage := []byte{0, 0, 0, 0, 0x7f}
	reads := make(chan tlsReadEvent, 4)
	prefixSeen := make(chan struct{}, 1)
	continued := false
	serverDone := tlsReadStart(t, ctx, server, storage, 4, func(stream *TLSStream, data []byte, err error) (int, bool) {
		if err == nil && len(data) < 2 {
			return len(data), true
		}
		usesStorage := len(data) > 0 && &data[0] == &storage[0]
		reads <- tlsReadEvent{stream, bytes.Clone(data), err, usesStorage, cap(data)}
		if !continued && err == nil && bytes.Equal(data, []byte("xa")) {
			copy(data, data[1:])
			continued = true
			prefixSeen <- struct{}{}
			return 1, true
		}
		return 0, false
	})
	inlineCallbacks := make(chan tlsSendEvent, 4)
	tlsInlineSend(t, ctx, client, []byte("xa"), tlsSendNotify(inlineCallbacks))
	first := tlsEvent(t, reads)
	if first.stream != server || first.err != nil || !bytes.Equal(first.data, []byte("xa")) || !first.usedSupplied || first.capacity != len(first.data) {
		t.Fatalf("first caller-buffer read = %+v", first)
	}
	tlsEvent(t, prefixSeen)
	tlsInlineSend(t, ctx, client, []byte("b"), tlsSendNotify(inlineCallbacks))
	second := tlsEvent(t, reads)
	if second.stream != server || second.err != nil || !bytes.Equal(second.data, []byte("ab")) || !second.usedSupplied || second.capacity != len(second.data) {
		t.Fatalf("suffix continuation read = %+v", second)
	}
	tlsAwaitDone(t, serverDone)
	if storage[4] != 0x7f {
		t.Fatal("TLS read wrote past selected storage capacity")
	}
	tlsInlineSend(t, ctx, client, []byte("c"), tlsSendNotify(inlineCallbacks))
	later := make(chan tlsReadEvent, 1)
	newRead := tlsReadStart(t, ctx, server, nil, 1, func(stream *TLSStream, data []byte, err error) (int, bool) {
		later <- tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err, capacity: cap(data)}
		return 0, false
	})
	next := tlsEvent(t, later)
	if next.stream != server || next.err != nil || !bytes.Equal(next.data, []byte("c")) || next.capacity != 1 {
		t.Fatalf("restarted allocated-buffer read = %+v", next)
	}
	tlsAwaitDone(t, newRead)
	tlsNoEvent(t, reads)
	tlsNoEvent(t, inlineCallbacks)

	reverse := make(chan tlsReadEvent, 1)
	payload := []byte{'d', 0, 'e'}
	var received []byte
	clientDone := tlsReadStart(t, ctx, client, nil, 3, func(stream *TLSStream, data []byte, err error) (int, bool) {
		received = append(received, data...)
		if err != nil || len(received) >= len(payload) {
			reverse <- tlsReadEvent{stream: stream, data: received, err: err}
			return 0, false
		}
		return 0, true
	})
	var op Operation
	sends := make(chan tlsSendEvent, 2)
	result, pending, err := server.Send(ctx, &op, IOAsync, payload, tlsSendNotify(sends))
	if !pending || err != nil || result.Count != 0 || result.Err != nil {
		t.Fatalf("async TLS send = %+v, %t, %v", result, pending, err)
	}
	event := tlsEvent(t, sends)
	if event.stream != server || event.op != &op || !event.opActive || event.result.Err != nil || event.result.Count != len(payload) {
		t.Fatalf("async TLS send event = %+v", event)
	}
	read := tlsEvent(t, reverse)
	if read.stream != client || read.err != nil || !bytes.Equal(read.data, payload) {
		t.Fatalf("reverse plaintext read = %+v", read)
	}
	tlsAwaitDone(t, clientDone)
	waitHandshakeCondition(t, "TLS send operation remained charged after callback", func() bool { return !op.Pending() })
	tlsNoEvent(t, sends)
}

func TestTLSIOAdmissionPreservesBudgetAndOperation(t *testing.T) {
	svc, manager := handshakeManagerWithLimits(t, IOLimits{Registrations: 8, Operations: 8, Bytes: 16}, 1)
	_, client, server := tlsManagedPeers(t, manager)
	ctx := handshakeContext(t)
	unexpectedRead := make(chan tlsReadEvent, 4)
	receive := func(stream *TLSStream, data []byte, err error) (int, bool) {
		unexpectedRead <- tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err}
		return 0, false
	}
	for _, tc := range []struct {
		name     string
		storage  []byte
		capacity int
	}{
		{"zero", nil, 0},
		{"negative", nil, -1},
		{"supplied buffer too short", make([]byte, 3), 4},
		{"allocated buffer over budget", nil, 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if read, err := client.StartRead(ctx, tc.storage, tc.capacity, receive); read != nil || err == nil {
				t.Fatalf("refused TLS read = %v, %v", read, err)
			}
		})
	}
	if read, err := client.StartRead(ctx, nil, 1, nil); read != nil || err == nil {
		t.Fatalf("TLS read without callback = %v, %v", read, err)
	}
	var op Operation
	unexpectedSend := make(chan tlsSendEvent, 4)
	if result, pending, err := client.Send(ctx, &op, IOAsync, make([]byte, 17), tlsSendNotify(unexpectedSend)); pending || err == nil || result.Count != 0 || op.Pending() {
		t.Fatalf("over-budget TLS send took ownership: %+v, %t, %v", result, pending, err)
	}
	if result, pending, err := client.Send(ctx, &op, IOAsync, []byte("x"), nil); pending || err == nil || result.Count != 0 || op.Pending() {
		t.Fatalf("TLS async without callback took ownership: %+v, %t, %v", result, pending, err)
	}
	if result, pending, err := client.Send(ctx, nil, IOInline, []byte("x"), tlsSendNotify(unexpectedSend)); pending || err == nil || result.Count != 0 {
		t.Fatalf("TLS inline without operation = %+v, %t, %v", result, pending, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if result, pending, err := client.Send(canceled, &op, IOInline, []byte("x"), tlsSendNotify(unexpectedSend)); pending || err != nil || result.Count != 0 || !errors.Is(result.Err, context.Canceled) || op.Pending() {
		t.Fatalf("TLS send canceled before the write = %+v, %t, %v", result, pending, err)
	}

	blocked := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(blocked) })
	defer unblock()
	sends := make(chan tlsSendEvent, 1)
	ack := tlsSendNotify(sends)
	payload := []byte("12345")
	result, pending, err := client.Send(ctx, &op, IOAsync, payload, func(stream *TLSStream, operation *Operation, result IOResult) {
		ack(stream, operation, result)
		<-blocked
	})
	if err != nil || !pending || result.Err != nil || result.Count != 0 {
		t.Fatalf("retry after TLS admission rejection = %+v, %t, %v", result, pending, err)
	}
	event := tlsEvent(t, sends)
	if event.stream != client || event.op != &op || !event.opActive || event.result.Err != nil || event.result.Count != len(payload) {
		t.Fatalf("retried TLS send = %+v", event)
	}
	svc.mu.Lock()
	charged := svc.bytes
	svc.mu.Unlock()
	if charged != len(payload) || !op.Pending() {
		t.Fatalf("TLS callback did not retain the complete charge or operation: %d bytes, op %t", charged, op.Pending())
	}
	if read, err := client.StartRead(ctx, nil, 12, receive); read != nil || err == nil {
		t.Fatalf("read admitted above aggregate budget during TLS callback: %v, %v", read, err)
	}
	if result, pending, err := client.Send(ctx, &op, IOAsync, []byte("x"), tlsSendNotify(unexpectedSend)); pending || err == nil || result.Count != 0 || !op.Pending() {
		t.Fatalf("TLS write reused an operation before its callback returned: %+v, %t, %v", result, pending, err)
	}
	unblock()
	waitHandshakeCondition(t, "TLS callback did not release its transfer budget", func() bool { return !op.Pending() })

	received := make(chan tlsReadEvent, 1)
	var assembled []byte
	done := tlsReadStart(t, ctx, server, nil, 16, func(stream *TLSStream, data []byte, err error) (int, bool) {
		assembled = append(assembled, data...)
		if err != nil || len(assembled) >= len(payload) {
			received <- tlsReadEvent{stream: stream, data: assembled, err: err}
			return 0, false
		}
		return 0, true
	})
	read := tlsEvent(t, received)
	if read.stream != server || read.err != nil || !bytes.Equal(read.data, payload) {
		t.Fatalf("rejected sends changed TLS data: %+v", read)
	}
	tlsAwaitDone(t, done)
	tlsNoEvent(t, unexpectedRead)
	tlsNoEvent(t, unexpectedSend)
}

func TestTLSIOPeerEOFDiscardsRetainedDataAndPermitsCloseInCallback(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	_, client, server := tlsManagedPeers(t, manager)
	ctx := handshakeContext(t)
	type terminalEvent struct {
		read     tlsReadEvent
		dataNil  bool
		closeErr error
	}
	first := make(chan tlsReadEvent, 1)
	terminal := make(chan terminalEvent, 2)
	done := tlsReadStart(t, ctx, server, make([]byte, 4), 4, func(stream *TLSStream, data []byte, err error) (int, bool) {
		event := tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err}
		if err == nil {
			first <- event
			return len(data), true
		}
		terminal <- terminalEvent{event, data == nil, stream.Close()}
		return 0, false
	})
	tlsInlineSend(t, ctx, client, []byte{'a'}, nil)
	if event := tlsEvent(t, first); event.stream != server || string(event.data) != "a" || event.err != nil {
		t.Fatalf("retained read before peer close = %+v", event)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	event := tlsEvent(t, terminal)
	if event.read.stream != server || !errors.Is(event.read.err, io.EOF) || !event.dataNil || event.closeErr != nil {
		t.Fatalf("terminal TLS receive after peer close = %+v", event)
	}
	tlsAwaitDone(t, done)
	tlsAwaitDone(t, server.Done())
	tlsNoEvent(t, terminal)
	tlsNoEvent(t, first)
}

type tlsObservedTransport struct {
	net.Conn
	terminal atomic.Bool
}

func (c *tlsObservedTransport) Read(dst []byte) (int, error) {
	n, err := c.Conn.Read(dst)
	var transient net.Error
	if err != nil && (!errors.As(err, &transient) || !transient.Timeout()) {
		c.terminal.Store(true)
	}
	return n, err
}

func tlsStandardPeer(t *testing.T, manager *TLSHandshakes) (*TLSStream, *tls.Conn, *net.TCPConn, *tlsObservedTransport) {
	t.Helper()
	return tlsStandardPeerAtVersion(t, manager, tls.VersionTLS12)
}

func tlsStandardPeerAtVersion(t *testing.T, manager *TLSHandshakes, version uint16) (*TLSStream, *tls.Conn, *net.TCPConn, *tlsObservedTransport) {
	t.Helper()
	ca := newHandshakeCA(t, "standard TLS peer root")
	options := TLSOptions{MinVersion: version, MaxVersion: version}
	if version == tls.VersionTLS12 {
		options.CipherSuites = []uint16{handshakeCipher}
	}
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "local managed server", []string{handshakeReference}, nil)
	listener := handshakeServer(t, manager, TLSServerOptions{TLSOptions: options, Certificate: cert})
	ctx := handshakeContext(t)
	attempt, accepts := handshakeAccept(t, listener, ctx)
	raw, err := DialTCP(ctx, true, "tcp4", listener.Addr(), handshakeLoopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	observed := &tlsObservedTransport{Conn: raw}
	peer := tls.Client(observed, &tls.Config{
		MinVersion: version, MaxVersion: version,
		CipherSuites: options.CipherSuites, RootCAs: ca.roots(), ServerName: handshakeReference,
	})
	if err := peer.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	// The I/O service owns cleanup, including tests deliberately exercising a
	// potentially blocked stream Close path.
	accepted := tlsEvent(t, accepts)
	if accepted.attempt != attempt || attempt.Info().AttemptID == 0 || attempt.Cancel() {
		t.Fatalf("standard TLS peer accept = %+v, want completed attempt %p", accepted, attempt)
	}
	stream := handshakeRequireSuccess(t, accepted.result)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	tlsAwaitDone(t, listener.Done())
	return stream, peer, raw, observed
}

func TestTLSIOOrderlyCloseAlertPrecedesTransportTermination(t *testing.T) {
	for _, tc := range []struct {
		name    string
		orderly bool
	}{
		{"orderly alert", true},
		{"forced transport close", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 1)
			stream, peer, raw, observer := tlsStandardPeer(t, manager)
			ctx := handshakeContext(t)
			if tc.orderly {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				if err := stream.CloseGracefully(canceled); !errors.Is(err, context.Canceled) {
					t.Fatalf("pre-canceled orderly close = %v", err)
				}
			}
			payload := []byte("last application bytes")
			tlsInlineSend(t, ctx, stream, payload, nil)
			if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(payload))
			if n, err := io.ReadFull(peer, got); n != len(payload) || err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("standard peer application data = %d, %q, %v", n, got, err)
			}
			var closeErr error
			if tc.orderly {
				closeErr = stream.CloseGracefully(ctx)
			} else {
				closeErr = stream.Close()
			}
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			tlsAwaitDone(t, stream.Done())
			var dst [1]byte
			if n, err := peer.Read(dst[:]); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("standard peer end-of-stream = %d, %v", n, err)
			}
			if transportEnded := observer.terminal.Load(); transportEnded == tc.orderly {
				t.Fatalf("orderly close %t, TLS peer observed transport termination before application EOF %t", tc.orderly, transportEnded)
			}
			var op Operation
			if _, pending, err := stream.Send(ctx, &op, IOInline, []byte("later"), nil); pending || !errors.Is(err, net.ErrClosed) || op.Pending() {
				t.Fatalf("send after retirement = %t, %v", pending, err)
			}
		})
	}
}

func TestTLSIORespondsToTLS12OrderlyPeerClose(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeer(t, manager)
	ctx := handshakeContext(t)
	type peerEOF struct {
		stream *TLSStream
		nilBuf bool
		err    error
	}
	ended := make(chan peerEOF, 2)
	done := tlsReadStart(t, ctx, stream, nil, 8, func(stream *TLSStream, data []byte, err error) (int, bool) {
		ended <- peerEOF{stream, data == nil, err}
		return 0, false
	})
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	event := tlsEvent(t, ended)
	if event.stream != stream || !event.nilBuf || !errors.Is(event.err, io.EOF) {
		t.Fatalf("managed TLS read did not see peer close alert as terminal EOF: %+v", event)
	}
	tlsAwaitDone(t, done)
	var one [1]byte
	if n, err := peer.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) || observer.terminal.Load() {
		t.Fatalf("standard TLS peer did not receive an alert before transport close: %d, %v, transport ended %t", n, err, observer.terminal.Load())
	}
	tlsNoEvent(t, ended)
}

func TestTLSIOPreservesTLS13WriteAfterPeerCloseAlert(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeerAtVersion(t, manager, tls.VersionTLS13)
	if stream.Info().Version != tls.VersionTLS13 || peer.ConnectionState().Version != tls.VersionTLS13 {
		t.Fatal("half-close fixture did not negotiate TLS 1.3")
	}
	ctx := handshakeContext(t)
	type readEnd struct {
		stream *TLSStream
		nilBuf bool
		err    error
	}
	ended := make(chan readEnd, 2)
	done := tlsReadStart(t, ctx, stream, nil, 8, func(stream *TLSStream, data []byte, err error) (int, bool) {
		ended <- readEnd{stream, data == nil, err}
		return 0, false
	})
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	event := tlsEvent(t, ended)
	if event.stream != stream || !event.nilBuf || !errors.Is(event.err, io.EOF) {
		t.Fatalf("TLS 1.3 receive side did not end with nil data and EOF: %+v", event)
	}
	tlsAwaitDone(t, done)
	select {
	case <-stream.Done():
		t.Fatal("peer TLS 1.3 close alert prematurely retired the local write side")
	default:
	}
	payload := []byte{'r', 0, 'p'}
	tlsInlineSend(t, ctx, stream, payload, nil)
	got := make([]byte, len(payload))
	if n, err := io.ReadFull(peer, got); n != len(payload) || err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("standard TLS 1.3 peer read after half-close = %d, %q, %v", n, got, err)
	}
	if err := stream.CloseGracefully(ctx); err != nil {
		t.Fatal(err)
	}
	tlsAwaitDone(t, stream.Done())
	var dst [1]byte
	if n, err := peer.Read(dst[:]); n != 0 || !errors.Is(err, io.EOF) || observer.terminal.Load() {
		t.Fatalf("standard TLS 1.3 peer did not receive an alert before transport close: %d, %v, transport ended %t", n, err, observer.terminal.Load())
	}
	tlsNoEvent(t, ended)
}

func TestTLSIOBackpressureCloseAndWriteCancellation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		force bool
	}{
		{"force close", true},
		{"write context cancellation", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const size = 8 << 20
			_, manager := handshakeManagerWithLimits(t, IOLimits{Registrations: 8, Operations: 8, Bytes: size + 9}, 1)
			stream, peer, raw, _ := tlsStandardPeer(t, manager)
			if err := raw.SetReadBuffer(4096); err != nil {
				t.Fatal(err)
			}
			if err := stream.active.reg.tcpConnection().SetWriteBuffer(4096); err != nil {
				t.Fatal(err)
			}
			if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
				t.Fatal(err)
			}
			ctx := handshakeContext(t)
			reads := make(chan tlsReadEvent, 2)
			startedRead := tlsReadStart(t, ctx, stream, make([]byte, 8), 8, func(stream *TLSStream, data []byte, err error) (int, bool) {
				reads <- tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err}
				return 0, false
			})
			writeCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			payload := bytes.Repeat([]byte{0x79}, size)
			var op Operation
			sends := make(chan tlsSendEvent, 2)
			claimComplete := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(claimComplete) })
			defer unblock()
			result, pending, err := stream.Send(writeCtx, &op, IOAsync, payload, func(stream *TLSStream, operation *Operation, result IOResult) {
				sends <- tlsSendEvent{stream, operation, result, operation.Pending()}
				<-claimComplete
			})
			if !pending || err != nil || result.Err != nil || result.Count != 0 {
				t.Fatalf("backpressured TLS send submission = %+v, %t, %v", result, pending, err)
			}
			var initial [1]byte
			if n, err := io.ReadFull(peer, initial[:]); n != 1 || err != nil || initial[0] != payload[0] {
				t.Fatalf("standard peer did not see prefix before block: %d, %v, %v", n, initial, err)
			}
			tlsNoEvent(t, sends)
			tlsNoEvent(t, reads)
			if !op.Pending() {
				t.Fatal("send retired while peer had stopped draining TCP")
			}
			var overlapping Operation
			if result, pending, err := stream.Send(ctx, &overlapping, IOAsync, []byte("x"), tlsSendNotify(sends)); pending || err == nil || result.Count != 0 || overlapping.Pending() {
				t.Fatalf("overlapping backend TLS write admitted: %+v, %t, %v", result, pending, err)
			}

			closed := make(chan error, 1)
			if tc.force {
				if err := stream.CloseGracefully(ctx); err == nil {
					t.Fatal("orderly close admitted while the write lane was occupied")
				}
				select {
				case <-stream.Done():
					t.Fatal("rejected orderly close retired the stream")
				default:
				}
				tlsNoEvent(t, sends)
				go func() { closed <- stream.Close() }()
			} else {
				cancel()
			}
			event := tlsEvent(t, sends)
			cause := context.Canceled
			if tc.force {
				cause = net.ErrClosed
			}
			if event.stream != stream || event.op != &op || !event.opActive || !errors.Is(event.result.Err, cause) ||
				event.result.Count <= 0 || event.result.Count >= len(payload) {
				t.Fatalf("TLS write failed without the actual progress, cause or identity: %+v", event)
			}
			tlsNoEvent(t, closed)
			unblock()
			if tc.force {
				if err := tlsEvent(t, closed); err != nil {
					t.Fatal(err)
				}
			}
			tlsAwaitDone(t, startedRead)
			tlsAwaitDone(t, stream.Done())
			tlsNoEvent(t, reads)
			tlsNoEvent(t, sends)
			if op.Pending() {
				t.Fatal("TLS operation remained owned after retirement")
			}
			if _, pending, err := stream.Send(ctx, &op, IOInline, []byte("later"), nil); pending || !errors.Is(err, net.ErrClosed) {
				t.Fatalf("failed TLS write allowed reuse of the retired stream: %t, %v", pending, err)
			}
		})
	}
}

func TestTLSIOReportsSimultaneousPlaintextBeforeEOF(t *testing.T) {
	for _, tc := range []struct {
		name  string
		again bool
	}{
		{"continues to terminal callback", true},
		{"data callback stops", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager := handshakeManager(t, 1)
			stream, _, _, _ := tlsStandardPeer(t, manager)
			var events []tlsReadEvent
			var readCount int
			stream.receiveTLS(handshakeContext(t), make([]byte, 4), func(dst []byte) (IOResult, bool) {
				readCount++
				n := copy(dst, "data")
				return IOResult{Count: n, Err: io.EOF}, false
			}, func(stream *TLSStream, data []byte, err error) (int, bool) {
				events = append(events, tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err})
				return len(data), tc.again
			})
			wantEvents := 1
			if tc.again {
				wantEvents++
			}
			if readCount != 1 || len(events) != wantEvents || events[0].stream != stream || events[0].err != nil || string(events[0].data) != "data" {
				t.Fatalf("simultaneous TLS read result = %d reads, %+v events", readCount, events)
			}
			if tc.again && (events[1].stream != stream || events[1].data != nil || !errors.Is(events[1].err, io.EOF)) {
				t.Fatalf("simultaneous terminal callback = %+v", events[1])
			}
		})
	}
}

func TestTLSIOWriteFailureContextStopCanCloseStream(t *testing.T) {
	svc, err := NewIOService(IOLimits{Registrations: 4, Operations: 4, Bytes: 4096}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closed := make(chan error, 1)
		go func() { closed <- svc.Close() }()
		if err := tlsEvent(t, closed); err != nil {
			t.Error(err)
		}
		tlsAwaitDone(t, svc.Done())
	})
	manager, err := NewTLSHandshakes(svc, 1)
	if err != nil {
		t.Fatal(err)
	}
	stream, peer, raw, observer := tlsStandardPeer(t, manager)
	if err := stream.conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var dst [1]byte
	if n, err := peer.Read(dst[:]); n != 0 || !errors.Is(err, io.EOF) || observer.terminal.Load() {
		t.Fatalf("failed-write fixture did not close the TLS write side independently: %d, %v", n, err)
	}
	payload := []byte("write after TLS shutdown")
	n, backendErr := stream.conn.Write(payload)
	if n != 0 || backendErr == nil {
		t.Fatalf("backend accepted payload after CloseWrite: %d, %v", n, backendErr)
	}
	stopped := make(chan error, 1)
	parent := activeReentrantStopContext{
		Context: context.Background(), done: make(chan struct{}),
		stop: func() bool {
			stopped <- stream.Close()
			return true
		},
	}
	var op Operation
	sends := make(chan tlsSendEvent, 2)
	result, pending, err := stream.Send(parent, &op, IOAsync, payload, tlsSendNotify(sends))
	if !pending || err != nil || result.Count != 0 || result.Err != nil {
		t.Fatalf("TLS failed-write submission = %+v, %t, %v", result, pending, err)
	}
	completed := tlsEvent(t, sends)
	if completed.stream != stream || completed.op != &op || !completed.opActive || completed.result.Count != 0 ||
		!errors.Is(completed.result.Err, backendErr) || !errors.Is(completed.result.Err, net.ErrClosed) {
		t.Fatalf("TLS failed-write completion lost operation or backend error: %+v, want %v", completed, backendErr)
	}
	if err := tlsEvent(t, stopped); err != nil {
		t.Fatal(err)
	}
	tlsAwaitDone(t, stream.Done())
	if op.Pending() {
		t.Fatal("send operation stayed live after reentrant stream close")
	}
	tlsNoEvent(t, sends)
}

func TestTLSIOObservedTLS12CloseAlertSurvivesReadCancellation(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeer(t, manager)
	ctx, cancel := context.WithCancel(handshakeContext(t))
	defer cancel()
	deadline := time.Now().Add(asyncTestTimeout)
	if err := stream.conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := raw.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var backend IOResult
	var terminalErr error
	var terminalNil bool
	stream.receiveTLS(ctx, make([]byte, 8), func(dst []byte) (IOResult, bool) {
		backend.Count, backend.Err = stream.conn.Read(dst)
		cancel() // Cancel between the wire alert and delivery of its read result.
		return backend, stream.observeTLS12EOF(backend.Err)
	}, func(_ *TLSStream, data []byte, err error) (int, bool) {
		terminalErr, terminalNil = err, data == nil
		return 0, false
	})
	if backend.Count != 0 || !errors.Is(backend.Err, io.EOF) || !terminalNil || !errors.Is(terminalErr, context.Canceled) {
		t.Fatalf("TLS alert and cancellation produced backend %+v, callback nil-buffer %t error %v", backend, terminalNil, terminalErr)
	}
	var op Operation
	result, pending, err := stream.Send(handshakeContext(t), &op, IOInline, []byte("must not write"), nil)
	if pending || !errors.Is(err, net.ErrClosed) || result.Count != 0 || op.Pending() {
		t.Fatalf("send after observed TLS 1.2 alert = %+v, %t, %v", result, pending, err)
	}
	var dst [1]byte
	if n, err := peer.Read(dst[:]); n != 0 || !errors.Is(err, io.EOF) || observer.terminal.Load() {
		t.Fatalf("read cancellation prevented authenticated TLS 1.2 reply: peer read %d, %v and transport ended %t", n, err, observer.terminal.Load())
	}
	tlsAwaitDone(t, stream.Done())
}

func TestTLSIOReadCancellationWithEOFCauseDoesNotCloseStream(t *testing.T) {
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeer(t, manager)
	ctx := handshakeContext(t)
	readContext, cancelRead := context.WithCancelCause(ctx)
	cancelRead(io.EOF)
	ended := make(chan tlsReadEvent, 2)
	done := tlsReadStart(t, readContext, stream, nil, 8, func(stream *TLSStream, data []byte, err error) (int, bool) {
		ended <- tlsReadEvent{stream: stream, data: bytes.Clone(data), err: err}
		return 0, false
	})
	event := tlsEvent(t, ended)
	if event.stream != stream || event.data != nil || !errors.Is(event.err, io.EOF) {
		t.Fatalf("pre-canceled read = %+v, want the caller's EOF cause with nil data", event)
	}
	tlsAwaitDone(t, done)
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	payload := []byte("still writable through TLS")
	tlsInlineSend(t, ctx, stream, payload, nil)
	got := make([]byte, len(payload))
	if n, err := io.ReadFull(peer, got); n != len(payload) || err != nil || !bytes.Equal(got, payload) || observer.terminal.Load() {
		t.Fatalf("standard peer after caller EOF cancellation = %d, %q, %v, transport ended %t", n, got, err, observer.terminal.Load())
	}
	tlsNoEvent(t, ended)
}
