package socket

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestTLSStreamReadCountsPlaintextBeforeCloseNotify(t *testing.T) {
	t.Run("TLS 1.2", func(t *testing.T) { testTLSStreamReadCloseNotify(t, tls.VersionTLS12) })
	t.Run("TLS 1.3", func(t *testing.T) { testTLSStreamReadCloseNotify(t, tls.VersionTLS13) })
}

func testTLSStreamReadCloseNotify(t *testing.T, version uint16) {
	t.Helper()
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeerAtVersion(t, manager, version)
	ctx := handshakeContext(t)
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	const payload = "final plaintext\x00bytes"
	if n, err := io.WriteString(peer, payload); n != len(payload) || err != nil {
		t.Fatalf("peer write = %d, %v", n, err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var dst [len(payload) + 1]byte
	var count int
	for {
		read := stream.ReadStream(ctx, dst[count:])
		count += read.Count
		if count > len(payload) || (read.Count == 0 && read.Err == nil) {
			t.Fatalf("plaintext read = %+v after %d bytes", read, count)
		}
		if read.Err != nil {
			if !errors.Is(read.Err, io.EOF) || errors.Is(read.Err, net.ErrClosed) {
				t.Fatalf("TLS alert read returned %v, want io.EOF", read.Err)
			}
			break
		}
	}
	if string(dst[:count]) != payload || dst[len(payload)] != 0 {
		t.Fatalf("counted plaintext = %q in %d bytes", dst[:count], count)
	}
	if !stream.ReceivedCloseNotify() {
		t.Fatal("authenticated peer closure alert was not recorded")
	}
	if version == tls.VersionTLS13 {
		const response = "local write side remains open"
		if write := stream.WriteStream(ctx, []byte(response)); write.Err != nil || write.Count != len(response) {
			t.Fatalf("TLS 1.3 write after peer alert = %+v", write)
		}
		var wrote [len(response)]byte
		if n, err := io.ReadFull(peer, wrote[:]); n != len(response) || err != nil || string(wrote[:]) != response {
			t.Fatalf("TLS 1.3 peer read after half-close = %d, %q, %v", n, wrote, err)
		}
		if err := stream.CloseGracefully(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := peer.Read(dst[:1]); n != 0 || !errors.Is(err, io.EOF) || observer.terminal.Load() {
		t.Fatalf("peer received %d, %v, transport ended %t; want TLS alert before TCP close", n, err, observer.terminal.Load())
	}
	tlsAwaitDone(t, stream.Done())
	if !stream.ReceivedCloseNotify() {
		t.Fatal("stream retirement lost the peer closure alert")
	}
}

func TestTLSStreamReadEOFCauseAndTransportEOFDoNotReply(t *testing.T) {
	t.Run("TLS 1.2", func(t *testing.T) { testTLSStreamReadWithoutCloseNotify(t, tls.VersionTLS12) })
	t.Run("TLS 1.3", func(t *testing.T) { testTLSStreamReadWithoutCloseNotify(t, tls.VersionTLS13) })
}

func testTLSStreamReadWithoutCloseNotify(t *testing.T, version uint16) {
	t.Helper()
	_, manager := handshakeManager(t, 1)
	stream, peer, raw, observer := tlsStandardPeerAtVersion(t, manager, version)
	ctx := handshakeContext(t)
	canceled, cancel := context.WithCancelCause(ctx)
	cause := errors.Join(context.Canceled, io.EOF)
	cancel(cause)
	var dst [1]byte
	if read := stream.ReadStream(canceled, dst[:]); read.Count != 0 || read.Err != cause { //nolint:errorlint // The read must return the original caller cause.
		t.Fatalf("canceled read = %+v, want original caller cause", read)
	}
	if stream.ReceivedCloseNotify() {
		t.Fatal("caller EOF cause was recorded as a TLS closure alert")
	}
	if err := raw.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if read := stream.ReadStream(ctx, dst[:]); read.Count != 0 || !errors.Is(read.Err, io.EOF) {
		t.Fatalf("read after raw half-close = %+v, want EOF", read)
	}
	if stream.ReceivedCloseNotify() {
		t.Fatal("transport EOF was recorded as a TLS closure alert")
	}
	if err := raw.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	payload := []byte{0x42, 0, 0x43}
	if result := stream.WriteStream(canceled, payload); result.Count != 0 || result.Err != cause { //nolint:errorlint // The write must return the original caller cause.
		t.Fatalf("canceled write = %+v, want original caller cause", result)
	}
	if result := stream.WriteStream(ctx, payload); result.Count != len(payload) || result.Err != nil {
		t.Fatalf("write after raw half-close = %+v, want full plaintext progress", result)
	}
	got := make([]byte, len(payload))
	if n, err := io.ReadFull(peer, got); n != len(payload) || err != nil || !bytes.Equal(got, payload) || observer.terminal.Load() {
		t.Fatalf("peer after cancellation and raw half-close = %d, %q, %v, transport ended %t", n, got, err, observer.terminal.Load())
	}
}

func TestTLSStreamWriteCancellationPreservesProgressAndRetirement(t *testing.T) {
	const size = 8 << 20
	_, manager := handshakeManagerWithLimits(t, IOLimits{Registrations: 8, Operations: 8, Bytes: size}, 1)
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
	ctx, cancel := context.WithCancelCause(handshakeContext(t))
	defer cancel(nil)
	stopWrite := errors.New("test stopped a backpressured TLS writer")
	payload := bytes.Repeat([]byte{0x79}, size)
	results := make(chan IOResult, 1)
	go func() { results <- stream.WriteStream(ctx, payload) }()
	var first [1]byte
	if n, err := io.ReadFull(peer, first[:]); n != 1 || err != nil || first[0] != payload[0] {
		t.Fatalf("TLS peer plaintext prefix = %d, %v, %v", n, first, err)
	}
	cancel(stopWrite)
	result := tlsEvent(t, results)
	if result.Count <= 0 || result.Count >= len(payload) || !errors.Is(result.Err, stopWrite) || !errors.Is(result.Err, net.ErrClosed) {
		t.Fatalf("canceled TLS write = %+v, want counted progress and both cancellation and retirement causes", result)
	}
	tlsAwaitDone(t, stream.Done())
}
