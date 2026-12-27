package socket

import (
	"context"
	"errors"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"
)

func discardUDPRestartTestPacket(int) UDPReadCallback {
	return func([]byte, Datagram, time.Time) bool { return true }
}

func TestUDPQuiesceCancelsAdmittedPreparedWrite(t *testing.T) {
	conn, peer := asyncUDP(t), asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 2, Bytes: DatagramBufferSize + 64})
	r, err := s.RegisterUDPReaders(conn, 1, MaxDatagramPayload, discardUDPRestartTestPacket)
	if err != nil {
		t.Fatal(err)
	}
	entered, allowReturn := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(allowReturn) })
	defer resume()
	type outcome struct {
		result IOResult
		err    error
	}
	completed := make(chan outcome, 1)
	go func() {
		result, err := r.WriteUDPPrepared(t.Context(), []byte("pending"), asyncUDPAddr(peer), func() error {
			close(entered)
			<-allowReturn
			return nil
		})
		completed <- outcome{result, err}
	}()
	realAwait(t, entered)
	s.mu.Lock()
	writeCanceled := r.lanes[ioWrite].ctx.Done()
	s.mu.Unlock()
	quiesced := make(chan error, 1)
	go func() { quiesced <- r.QuiesceUDP() }()
	realAwait(t, writeCanceled)
	if _, err := r.DetachQuiescedUDP(); err == nil {
		t.Fatal("detached while the write reservation remained active")
	}
	select {
	case err := <-quiesced:
		t.Fatalf("quiescence returned while the write reservation remained active: %v", err)
	default:
	}
	resume()
	got, _ := realAwait(t, completed)
	if got.err != nil || got.result.Count != 0 || !errors.Is(got.result.Err, context.Canceled) {
		t.Fatalf("admitted write outcome = %+v", got)
	}
	if err, _ := realAwait(t, quiesced); err != nil {
		t.Fatal(err)
	}
	detached, err := r.DetachQuiescedUDP()
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte("after-quiesce")
	if n, err := WriteDatagram(detached, marker, asyncUDPAddr(peer)); n != len(marker) || err != nil {
		t.Fatalf("write control datagram = %d, %v", n, err)
	}
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var packet [32]byte
	n, sender, err := peer.ReadFromUDPAddrPort(packet[:])
	if err != nil || string(packet[:n]) != string(marker) || sender != asyncUDPAddr(conn) {
		t.Fatalf("first datagram after cancellation = %q from %v, %v", packet[:n], sender, err)
	}
}

func TestUDPDetachReleasesRegistrationAfterQuiesceReturnsReaderCredits(t *testing.T) {
	conn := asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 2, Bytes: 2 * DatagramBufferSize})
	r, err := s.RegisterUDPReaders(conn, 2, MaxDatagramPayload, discardUDPRestartTestPacket)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.QuiesceUDP(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	operations, charged, registrations := s.operations, s.bytes, len(s.registrations)
	s.mu.Unlock()
	if operations != 0 || charged != 0 || registrations != 1 {
		t.Fatalf("quiesced service has %d operations, %d charged bytes and %d registrations", operations, charged, registrations)
	}
	select {
	case <-r.Done():
		t.Fatal("quiescence retired the socket registration")
	default:
	}
	if detached, err := r.DetachQuiescedUDP(); err != nil || detached != conn {
		t.Fatalf("detach = %p, %v; want original socket %p", detached, err, conn)
	}
	select {
	case <-r.Done():
	default:
		t.Fatal("detach returned before retiring the old registration")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterUDPReaders(conn, 2, MaxDatagramPayload, discardUDPRestartTestPacket); err != nil {
		t.Fatalf("re-admission after detach and old registration Close: %v", err)
	}
}

func TestUDPServiceCloseWinsDetachWhileReceiveCallbackIsClaimed(t *testing.T) {
	conn, peer := asyncUDP(t), asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 1, Bytes: DatagramBufferSize})
	entered, allowReturn := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(allowReturn) })
	defer resume()
	r, err := s.RegisterUDPReaders(conn, 1, MaxDatagramPayload, func(int) UDPReadCallback {
		return func([]byte, Datagram, time.Time) bool {
			close(entered)
			<-allowReturn
			return true
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteDatagram(peer, []byte("claim receive"), asyncUDPAddr(conn)); err != nil {
		t.Fatal(err)
	}
	realAwait(t, entered)
	quiesced := make(chan error, 1)
	go func() { quiesced <- r.QuiesceUDP() }()
	deadline := time.Now().Add(asyncTestTimeout)
	for !r.retiring() {
		if time.Now().After(deadline) {
			t.Fatal("registration did not start quiescing")
		}
		runtime.Gosched()
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if detached, err := r.DetachQuiescedUDP(); detached != nil || !errors.Is(err, net.ErrClosed) {
		t.Fatalf("detach after service Close = %v, %v", detached, err)
	}
	resume()
	if err, _ := realAwait(t, quiesced); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("quiesce against service Close = %v", err)
	}
	realAwait(t, s.Done())
	if err := conn.SetDeadline(time.Time{}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("service Close left the registered UDP socket open: %v", err)
	}
}
