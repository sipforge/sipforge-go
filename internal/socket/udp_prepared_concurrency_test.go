package socket

import (
	"context"
	"errors"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type preparedUDPTestResult struct {
	result IOResult
	err    error
}

type preparedUDPTestWrite struct {
	commits atomic.Int32
	done    chan preparedUDPTestResult
}

func startPreparedUDPTestWrite(r *Registration, ctx context.Context, payload string, peer *net.UDPConn, commit func() error) *preparedUDPTestWrite {
	w := &preparedUDPTestWrite{done: make(chan preparedUDPTestResult, 1)}
	go func() {
		result, err := r.WriteUDPPrepared(ctx, []byte(payload), asyncUDPAddr(peer), func() error {
			w.commits.Add(1)
			if commit != nil {
				return commit()
			}
			return nil
		})
		w.done <- preparedUDPTestResult{result, err}
	}()
	return w
}

func holdPreparedUDPTestWrite(t *testing.T, r *Registration, ctx context.Context, payload string, peer *net.UDPConn) (*preparedUDPTestWrite, func()) {
	t.Helper()
	entered, allowReturn := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(allowReturn) })
	t.Cleanup(resume)
	w := startPreparedUDPTestWrite(r, ctx, payload, peer, func() error {
		close(entered)
		<-allowReturn
		return nil
	})
	realAwait(t, entered)
	return w, resume
}

// A waiter has reached admission when its operation and byte credits are
// visible under the service lock. Until then, it could simply be unscheduled.
func awaitPreparedUDPCredits(t *testing.T, r *Registration, operations, bytes int, waiting *preparedUDPTestWrite) {
	t.Helper()
	s := r.service
	deadline := time.Now().Add(asyncTestTimeout)
	for {
		s.mu.Lock()
		gotOperations, gotBytes, regOperations := s.operations, s.bytes, r.operations
		s.mu.Unlock()
		if gotOperations == operations && gotBytes == bytes && regOperations == operations {
			return
		}
		select {
		case result := <-waiting.done:
			t.Fatalf("prepared send completed before reserving credits: %+v", result)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("service operations/bytes, registration operations = %d/%d, %d; want %d/%d, %d", gotOperations, gotBytes, regOperations, operations, bytes, operations)
		}
		runtime.Gosched()
	}
}

func requirePreparedUDPCredits(t *testing.T, r *Registration, operations, bytes int) {
	t.Helper()
	s := r.service
	s.mu.Lock()
	gotOperations, gotBytes, regOperations := s.operations, s.bytes, r.operations
	s.mu.Unlock()
	if gotOperations != operations || gotBytes != bytes || regOperations != operations {
		t.Fatalf("service operations/bytes, registration operations = %d/%d, %d; want %d/%d, %d", gotOperations, gotBytes, regOperations, operations, bytes, operations)
	}
}

func requirePreparedUDPPending(t *testing.T, w *preparedUDPTestWrite) {
	t.Helper()
	if got := w.commits.Load(); got != 0 {
		t.Fatalf("waiting send committed %d times with the write slot occupied", got)
	}
	select {
	case result := <-w.done:
		t.Fatalf("waiting send returned with the write slot occupied: %+v", result)
	default:
	}
}

func requirePreparedUDPResult(t *testing.T, w *preparedUDPTestWrite, commits int32, count int, admissionErr, resultErr error) {
	t.Helper()
	got, _ := realAwait(t, w.done)
	if w.commits.Load() != commits || got.result.Count != count || !errors.Is(got.err, admissionErr) || !errors.Is(got.result.Err, resultErr) {
		t.Fatalf("prepared write = %+v after %d commit calls; want count %d, admission error %v, result error %v after %d commit calls", got, w.commits.Load(), count, admissionErr, resultErr, commits)
	}
}

func requirePreparedUDPWire(t *testing.T, peer, sender *net.UDPConn, want ...string) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var packet [64]byte
	for _, payload := range want {
		n, from, err := peer.ReadFromUDPAddrPort(packet[:])
		if err != nil || string(packet[:n]) != payload || from != asyncUDPAddr(sender) {
			t.Fatalf("received %q from %v, %v; want %q from %v", packet[:n], from, err, payload, asyncUDPAddr(sender))
		}
	}
	// All accepted writes have returned. Observe the receiver for any
	// unexpected datagram from rejected work.
	if err := peer.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := peer.ReadFromUDPAddrPort(packet[:]); err == nil {
		t.Fatalf("unexpected datagram %q after accepted writes", packet[:n])
	} else if timeout, ok := errors.AsType[net.Error](err); !ok || !timeout.Timeout() {
		t.Fatalf("peer read after accepted writes: %v", err)
	}
}

func TestPreparedUDPConcurrentWritesChargeWaitingWork(t *testing.T) {
	for _, tc := range []struct {
		name       string
		operations int
		bytes      int
	}{
		{name: "operation limit", operations: 2, bytes: 32},
		{name: "byte limit", operations: 4, bytes: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, peer := asyncUDP(t), asyncUDP(t)
			s := realService(t, IOLimits{Registrations: 1, Operations: tc.operations, Bytes: tc.bytes})
			r := registerUDPForTest(t, s, conn)
			first, resume := holdPreparedUDPTestWrite(t, r, t.Context(), "first", peer)
			defer resume()
			second := startPreparedUDPTestWrite(r, t.Context(), "next", peer, nil)
			awaitPreparedUDPCredits(t, r, 2, 9, second)
			requirePreparedUDPPending(t, second)
			// The third datagram would fit immediately after the first or
			// second returned, but it does not fit the current reservation.
			rejected := startPreparedUDPTestWrite(r, t.Context(), "x", peer, nil)
			requirePreparedUDPResult(t, rejected, 0, 0, ErrIOCapacity, nil)
			requirePreparedUDPCredits(t, r, 2, 9)
			requirePreparedUDPPending(t, second)
			resume()
			requirePreparedUDPResult(t, first, 1, len("first"), nil, nil)
			requirePreparedUDPResult(t, second, 1, len("next"), nil, nil)
			requirePreparedUDPCredits(t, r, 0, 0)

			reuse := startPreparedUDPTestWrite(r, t.Context(), "reuse", peer, nil)
			requirePreparedUDPResult(t, reuse, 1, len("reuse"), nil, nil)
			requirePreparedUDPCredits(t, r, 0, 0)
			requirePreparedUDPWire(t, peer, conn, "first", "next", "reuse")
		})
	}
}

func TestPreparedUDPCommitFailureReleasesWaitingReservation(t *testing.T) {
	conn, peer := asyncUDP(t), asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 3, Bytes: 24})
	r := registerUDPForTest(t, s, conn)
	first, resume := holdPreparedUDPTestWrite(t, r, t.Context(), "first", peer)
	defer resume()
	veto := errors.New("test admission veto")
	rejected := startPreparedUDPTestWrite(r, t.Context(), "veto", peer, func() error { return veto })
	awaitPreparedUDPCredits(t, r, 2, 9, rejected)
	next := startPreparedUDPTestWrite(r, t.Context(), "next", peer, nil)
	awaitPreparedUDPCredits(t, r, 3, 13, next)
	requirePreparedUDPPending(t, rejected)
	requirePreparedUDPPending(t, next)
	resume()
	requirePreparedUDPResult(t, first, 1, len("first"), nil, nil)
	requirePreparedUDPResult(t, rejected, 1, 0, veto, nil)
	requirePreparedUDPResult(t, next, 1, len("next"), nil, nil)
	requirePreparedUDPCredits(t, r, 0, 0)
	requirePreparedUDPWire(t, peer, conn, "first", "next")
}

func TestPreparedUDPQueuedCancellationAndDeadlineIsolation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "caller cancellation"
		if deadline {
			name = "caller deadline"
		}
		t.Run(name, func(t *testing.T) {
			conn, peer := asyncUDP(t), asyncUDP(t)
			s := realService(t, IOLimits{Registrations: 1, Operations: 3, Bytes: 32})
			r := registerUDPForTest(t, s, conn)
			activeCtx, cancelActive := context.WithCancel(t.Context())
			defer cancelActive()
			first, resume := holdPreparedUDPTestWrite(t, r, activeCtx, "active", peer)
			defer resume()
			var queuedCtx context.Context
			var cancelQueued context.CancelFunc
			wantErr := context.Canceled
			if deadline {
				queuedCtx, cancelQueued = context.WithTimeout(t.Context(), time.Second)
				wantErr = context.DeadlineExceeded
			} else {
				queuedCtx, cancelQueued = context.WithCancel(t.Context())
			}
			defer cancelQueued()
			queued := startPreparedUDPTestWrite(r, queuedCtx, "cancel", peer, nil)
			awaitPreparedUDPCredits(t, r, 2, 12, queued)
			survivor := startPreparedUDPTestWrite(r, t.Context(), "survive", peer, nil)
			awaitPreparedUDPCredits(t, r, 3, 19, survivor)
			requirePreparedUDPPending(t, queued)
			requirePreparedUDPPending(t, survivor)
			if !deadline {
				cancelQueued()
			}
			requirePreparedUDPResult(t, queued, 0, 0, wantErr, nil)
			requirePreparedUDPCredits(t, r, 2, 13)
			requirePreparedUDPPending(t, survivor)

			// The earlier cancellation must not have canceled the active
			// caller. Also test cancellation during the active commit:
			// the next write has independent context and deadline.
			if err := activeCtx.Err(); err != nil {
				t.Fatalf("active caller unexpectedly canceled: %v", err)
			}
			if !deadline {
				cancelActive()
			}
			resume()
			if deadline {
				requirePreparedUDPResult(t, first, 1, len("active"), nil, nil)
			} else {
				requirePreparedUDPResult(t, first, 1, 0, nil, context.Canceled)
			}
			requirePreparedUDPResult(t, survivor, 1, len("survive"), nil, nil)
			requirePreparedUDPCredits(t, r, 0, 0)
			if deadline {
				requirePreparedUDPWire(t, peer, conn, "active", "survive")
			} else {
				requirePreparedUDPWire(t, peer, conn, "survive")
			}
		})
	}
}

func TestPreparedUDPQueuedRetirementPreventsTransfer(t *testing.T) {
	for _, mode := range []string{"quiesce", "registration close", "service close"} {
		t.Run(mode, func(t *testing.T) {
			conn, peer := asyncUDP(t), asyncUDP(t)
			s := realService(t, IOLimits{Registrations: 1, Operations: 3, Bytes: DatagramBufferSize + 64})
			r, err := s.RegisterUDPReaders(conn, 1, MaxDatagramPayload, discardUDPRestartTestPacket)
			if err != nil {
				t.Fatal(err)
			}
			first, resume := holdPreparedUDPTestWrite(t, r, t.Context(), "active", peer)
			defer resume()
			queued := startPreparedUDPTestWrite(r, t.Context(), "queued", peer, nil)
			awaitPreparedUDPCredits(t, r, 3, DatagramBufferSize+12, queued)
			requirePreparedUDPPending(t, queued)
			s.mu.Lock()
			activeCanceled := r.lanes[ioWrite].ctx.Done()
			s.mu.Unlock()
			retired := make(chan error, 1)
			go func() {
				switch mode {
				case "quiesce":
					retired <- r.QuiesceUDP()
				case "registration close":
					retired <- r.Close()
				case "service close":
					retired <- s.Close()
				}
			}()
			requirePreparedUDPResult(t, queued, 0, 0, net.ErrClosed, nil)
			late := startPreparedUDPTestWrite(r, t.Context(), "late", peer, nil)
			requirePreparedUDPResult(t, late, 0, 0, net.ErrClosed, nil)
			if mode == "quiesce" {
				select {
				case err := <-retired:
					t.Fatalf("quiescence returned before an admitted write retired: %v", err)
				default:
				}
			} else {
				select {
				case <-r.Done():
					t.Fatal("registration retired before an admitted write returned")
				default:
				}
			}
			// A queued rejection can precede cancellation of the already
			// claimed commit. Wait for the active cancellation separately
			// before letting that commit return to the write path.
			realAwait(t, activeCanceled)
			resume()
			wantErr := net.ErrClosed
			if mode == "quiesce" {
				wantErr = context.Canceled
			}
			requirePreparedUDPResult(t, first, 1, 0, nil, wantErr)
			if err, _ := realAwait(t, retired); err != nil {
				t.Fatal(err)
			}
			if mode == "quiesce" {
				requirePreparedUDPCredits(t, r, 0, 0)
				// asyncUDP registered cleanup for conn; detachment returns
				// that same open socket to the test owner.
				if detached, err := r.DetachQuiescedUDP(); detached != conn || err != nil {
					t.Fatalf("detach after all prepared writes retired = %p, %v; want %p", detached, err, conn)
				}
			} else {
				realAwait(t, r.Done())
				requirePreparedUDPCredits(t, r, 0, 0)
			}
			requirePreparedUDPWire(t, peer, conn)
		})
	}
}

func TestPreparedUDPRejectsGenericWriteInSerializedReadCallback(t *testing.T) {
	conn, peer := asyncUDP(t), asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 4, Bytes: DatagramBufferSize + 64})
	r := registerUDPForTest(t, s, conn)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var read, write Operation
	storage := make([]byte, DatagramBufferSize)
	readCompleted, writeCompleted := make(chan seamCompletion, 1), make(chan seamCompletion, 1)
	type admission struct {
		result  IOResult
		pending bool
		err     error
	}
	writeAdmitted := make(chan admission, 1)
	tryPrepared, returnRead := make(chan struct{}), make(chan struct{})
	beginPrepared := sync.OnceFunc(func() { close(tryPrepared) })
	finishRead := sync.OnceFunc(func() { close(returnRead) })
	defer beginPrepared()
	defer finishRead()
	prepared := &preparedUDPTestWrite{done: make(chan preparedUDPTestResult, 1)}
	result, pending, err := r.ReadUDP(ctx, &read, IOAsync, storage, MaxDatagramPayload, func(reg *Registration, op *Operation, received IOResult) {
		readCompleted <- seamCompletion{reg, op, received}
		result, pending, err := reg.WriteUDP(ctx, &write, IOAsync, []byte("generic"), asyncUDPAddr(peer), seamRecord(writeCompleted))
		writeAdmitted <- admission{result, pending, err}
		<-tryPrepared
		// The generic write cannot claim its completion while this
		// serialized read callback is running. Waiting for its lane
		// here would prevent both callbacks from completing.
		result, err = reg.WriteUDPPrepared(ctx, []byte("prepared"), asyncUDPAddr(peer), func() error {
			prepared.commits.Add(1)
			return nil
		})
		prepared.done <- preparedUDPTestResult{result, err}
		<-returnRead
	})
	realPending(t, result, pending, err)
	if n, err := WriteDatagram(peer, []byte("read"), asyncUDPAddr(conn)); err != nil || n != len("read") {
		t.Fatalf("trigger read callback = %d, %v", n, err)
	}
	seamCheckCompletion(t, realEvent(t, readCompleted), r, &read, len("read"), nil)
	admitted, _ := realAwait(t, writeAdmitted)
	realPending(t, admitted.result, admitted.pending, admitted.err)
	// Observe the actual generic write before attempting the prepared send.
	// The write completed its syscall but its callback still cannot run.
	if err := peer.SetReadDeadline(time.Now().Add(asyncTestTimeout)); err != nil {
		t.Fatal(err)
	}
	var packet [64]byte
	n, from, err := peer.ReadFromUDPAddrPort(packet[:])
	if err != nil || string(packet[:n]) != "generic" || from != asyncUDPAddr(conn) {
		t.Fatalf("generic datagram = %q from %v, %v", packet[:n], from, err)
	}
	if !read.Pending() || !write.Pending() {
		t.Fatal("serialized callbacks did not retain both operation identities")
	}
	realNoEvent(t, writeCompleted)
	requirePreparedUDPCredits(t, r, 2, DatagramBufferSize+len("generic"))
	beginPrepared()
	requirePreparedUDPResult(t, prepared, 0, 0, ErrIOCapacity, nil)
	requirePreparedUDPCredits(t, r, 2, DatagramBufferSize+len("generic"))
	realNoEvent(t, writeCompleted)
	finishRead()
	seamCheckCompletion(t, realEvent(t, writeCompleted), r, &write, len("generic"), nil)

	reuse := startPreparedUDPTestWrite(r, ctx, "reuse", peer, nil)
	requirePreparedUDPResult(t, reuse, 1, len("reuse"), nil, nil)
	requirePreparedUDPWire(t, peer, conn, "reuse")
	realRetired(t, s)
	requirePreparedUDPCredits(t, r, 0, 0)
	if read.Pending() || write.Pending() {
		t.Fatal("serialized operation identities retained after retirement")
	}
	realNoEvent(t, writeCompleted)
}

func TestPreparedUDPWaitersCommitInAdmissionOrder(t *testing.T) {
	conn, peer := asyncUDP(t), asyncUDP(t)
	s := realService(t, IOLimits{Registrations: 1, Operations: 3, Bytes: 24})
	r := registerUDPForTest(t, s, conn)
	first, resume := holdPreparedUDPTestWrite(t, r, t.Context(), "first", peer)
	defer resume()
	committed := make(chan string, 2)
	second := startPreparedUDPTestWrite(r, t.Context(), "second", peer, func() error {
		committed <- "second"
		return nil
	})
	awaitPreparedUDPCredits(t, r, 2, len("firstsecond"), second)
	third := startPreparedUDPTestWrite(r, t.Context(), "third", peer, func() error {
		committed <- "third"
		return nil
	})
	awaitPreparedUDPCredits(t, r, 3, len("firstsecondthird"), third)
	requirePreparedUDPPending(t, second)
	requirePreparedUDPPending(t, third)
	resume()
	requirePreparedUDPResult(t, first, 1, len("first"), nil, nil)
	requirePreparedUDPResult(t, second, 1, len("second"), nil, nil)
	requirePreparedUDPResult(t, third, 1, len("third"), nil, nil)
	for _, want := range []string{"second", "third"} {
		if got, _ := realAwait(t, committed); got != want {
			t.Fatalf("waiting commit order = %q; want %q", got, want)
		}
	}
	requirePreparedUDPCredits(t, r, 0, 0)
	requirePreparedUDPWire(t, peer, conn, "first", "second", "third")
}
