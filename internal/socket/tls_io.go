package socket

import (
	"context"
	"errors"
	"net"
)

// TLSReceive receives borrowed plaintext valid for the call. Move any saved
// suffix to the beginning of the slice and return its length to keep it for
// the next read. A terminal error arrives with nil data.
type TLSReceive func(*TLSStream, []byte, error) (remainder int, again bool)

// TLSSendCompletion receives an asynchronous plaintext send result. The
// submitted payload and operation must remain valid through the callback.
type TLSSendCompletion func(*TLSStream, *Operation, IOResult)

// StartRead runs one continuing plaintext receive chain. A nil storage
// allocates capacity bytes after admission. Otherwise storage must provide
// at least capacity writable bytes and stays in use until the returned
// channel closes. Return false to stop receiving.
func (s *TLSStream) StartRead(ctx context.Context, storage []byte, capacity int, receive TLSReceive) (<-chan struct{}, error) {
	if s == nil || s.active == nil || s.conn == nil || receive == nil {
		return nil, errors.New("TLS read requires an established stream and callback")
	}
	if capacity <= 0 || (storage != nil && len(storage) < capacity) {
		return nil, errors.New("TLS read requires a positive capacity and sufficient writable storage")
	}
	a := s.active
	return a.startRead(ctx, capacity, func(ctx context.Context) {
		if storage == nil {
			storage = make([]byte, capacity)
		} else {
			storage = storage[:capacity:capacity]
		}
		s.receiveTLS(ctx, storage, func(dst []byte) (IOResult, bool) {
			return s.readTLS(ctx, dst)
		}, receive)
	})
}

// ReadStream reads one plaintext prefix into dst from an established TLS
// connection. Keep dst exclusively available until the method returns. A
// result can contain both bytes and a terminal error.
func (s *TLSStream) ReadStream(ctx context.Context, dst []byte) IOResult {
	if s == nil || s.active == nil || s.conn == nil || len(dst) == 0 {
		return IOResult{Err: errors.New("TLS stream read requires an established stream and storage")}
	}
	occ, err := s.active.reserveRead(ctx, len(dst))
	if err != nil {
		return IOResult{Err: err}
	}
	var result IOResult
	var replyClaimed, canReply bool
	occ.executeInline(func(ctx context.Context) IOResult {
		read, replyTLS12 := s.readTLS(ctx, dst)
		if replyTLS12 {
			replyClaimed, canReply = s.beginTLS12CloseReply()
		}
		return read
	}, func(read IOResult) {
		result = read
		if replyClaimed {
			// Claim the result before the reply retires the registration. The
			// read still owns its operation charge while we send the reply.
			s.finishTLS12CloseReply(canReply)
		}
	})
	return result
}

func (s *TLSStream) readTLS(ctx context.Context, dst []byte) (IOResult, bool) {
	var replyTLS12 bool
	result := s.active.reg.withIODeadline(ctx, s.conn.SetReadDeadline, func() IOResult {
		n, err := s.conn.Read(dst)
		replyTLS12 = s.observeTLS12EOF(err)
		return IOResult{Count: n, Err: err}
	})
	return result, replyTLS12
}

func (s *TLSStream) receiveTLS(ctx context.Context, storage []byte, read func([]byte) (IOResult, bool), receive TLSReceive) {
	var peerAlert bool
	replyIfNeeded := func() {
		if peerAlert {
			peerAlert = false
			s.replyTLS12Close()
		}
	}
	// A data callback can stop a chain before its simultaneous EOF would
	// have been delivered. The TLS peer still needs the required reply.
	defer replyIfNeeded()
	receiveTCP(ctx, storage, func(dst []byte) IOResult {
		result, sawPeerAlert := read(dst)
		peerAlert = peerAlert || sawPeerAlert
		return result
	}, func(data []byte, err error) (remainder int, again bool) {
		s.active.dispatch(false, func(bool) {
			if err != nil {
				data = nil
				replyIfNeeded()
			}
			remainder, again = receive(s, data, err)
		})
		return remainder, again
	})
}

// Send transfers plaintext in the configured whole or partial write mode.
// The result retains local plaintext progress on failure. Keep payload
// stable and op live through the inline result or asynchronous completion.
func (s *TLSStream) Send(ctx context.Context, op *Operation, mode IOMode, payload []byte, done TLSSendCompletion) (IOResult, bool, error) {
	if s == nil || s.active == nil || s.conn == nil {
		return IOResult{}, false, errors.New("TLS send requires an established stream")
	}
	if s.peerClosedTLS12() {
		return IOResult{}, false, net.ErrClosed
	}
	a := s.active
	var observedErr error
	var pendingWake [ioLaneCount]ioCancellation
	retire := a.reg.Close
	if mode == IOAsync {
		retire = func() error {
			// Close the socket now so pending I/O wakes. Canceling a context
			// can invoke its parent's stop hook, which may call Close and
			// must do so under this send's terminal callback claim.
			cancellations, err := a.reg.closeSocketForRetirement()
			for lane, cancellation := range cancellations {
				if cancellation.cancel != nil {
					pendingWake[lane] = cancellation
				}
			}
			return err
		}
	}
	run := func(ctx context.Context) IOResult {
		var backendErr error
		write := func(data []byte) (int, error) {
			if cause := context.Cause(ctx); cause != nil {
				return 0, cause
			}
			if s.peerClosedTLS12() {
				return 0, net.ErrClosed
			}
			n, err := s.conn.Write(data)
			backendErr = err
			return n, err
		}
		result := withIODeadline(ctx, s.conn.SetWriteDeadline, func() IOResult {
			if a.partialWrites {
				n, err := write(payload)
				return IOResult{Count: n, Err: err}
			}
			return writeWholeTCP(payload, write)
		}, retire)
		if backendErr != nil {
			// A failed TLS write can leave a partly emitted record. Retire
			// the TCP owner without joining this send or its completion.
			if err := retire(); err != nil {
				result.Err = errors.Join(result.Err, err)
			}
		}
		// Retirement can win the completion claim. Keep the underlying
		// failure available even when the owner selects a cancellation.
		observedErr = result.Err
		return result
	}
	var complete ActiveSendCompletion
	if done != nil {
		complete = func(_ *Active, original *Operation, result IOResult) {
			for _, cancellation := range pendingWake {
				cancellation.wake()
			}
			result.Err = tlsOutcomeError(result.Err, observedErr)
			done(s, original, result)
		}
	}
	result, pending, err := a.submitSend(ctx, op, mode, len(payload), complete, run)
	if mode == IOInline && err == nil {
		result.Err = tlsOutcomeError(result.Err, observedErr)
	}
	return result, pending, err
}

// WriteStream writes plaintext on an established TLS connection using its
// configured write mode. Keep payload stable until the call returns. Count
// measures plaintext progress, and Err also reports net.ErrClosed if an
// unsuccessful write retired the stream.
func (s *TLSStream) WriteStream(ctx context.Context, payload []byte) IOResult {
	result, _, err := s.Send(ctx, new(Operation), IOInline, payload, nil)
	if err != nil {
		return IOResult{Err: err}
	}
	if result.Err != nil && !errors.Is(result.Err, net.ErrClosed) && s.active.reg.retiring() {
		// A failed TLS record write can retire the connection even when no
		// complete plaintext bytes were counted.
		result.Err = errors.Join(result.Err, net.ErrClosed)
	}
	return result
}
