package socket

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// DialUDP associates a UDP socket with remote. An invalid local endpoint
// leaves the local bind to the system. The caller owns the returned socket,
// whose lifetime is independent of ctx once dialing succeeds.
func DialUDP(ctx context.Context, network string, remote, local netip.AddrPort) (*net.UDPConn, error) {
	if err := validateUDPEndpoint(network, remote); err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	var dialer net.Dialer
	if local.IsValid() {
		if err := validateUDPEndpoint(network, local); err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		dialer.LocalAddr = net.UDPAddrFromAddrPort(local)
	}
	if ctx == nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("missing UDP dial context")}
	}
	if err := ctx.Err(); err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	conn, err := dialer.DialContext(ctx, network, remote.String())
	if err != nil {
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

// ReadUDP consumes one datagram. Keep the DatagramBufferSize-byte workspace
// exclusively available to the operation through its inline result or callback.
// Only the admitted prefix reported by the result belongs to the datagram view.
func (r *Registration) ReadUDP(ctx context.Context, op *Operation, mode IOMode, storage []byte, limit int, done Completion) (IOResult, bool, error) {
	if r == nil || r.udp == nil {
		return IOResult{}, false, errors.New("UDP read requires a UDP registration")
	}
	if err := validateDatagramStorage(storage, limit); err != nil {
		return IOResult{}, false, err
	}
	storage = storage[:DatagramBufferSize:DatagramBufferSize]
	return r.submit(ctx, op, mode, ioRead, DatagramBufferSize, done, func(ctx context.Context) IOResult {
		return r.readUDP(ctx, storage, limit)
	})
}

func (r *Registration) readUDP(ctx context.Context, storage []byte, limit int) IOResult {
	return r.withIODeadline(ctx, r.udp.SetReadDeadline, func() IOResult {
		datagram, err := ReadDatagram(r.udp, storage, limit)
		return IOResult{Count: datagram.Count, Datagram: datagram, Err: err}
	})
}

// WriteUDP submits one datagram. A bound socket requires an explicit peer.
// A connected socket permits an omitted peer or its exact selected endpoint.
// Keep payload stable through the inline result or callback.
func (r *Registration) WriteUDP(ctx context.Context, op *Operation, mode IOMode, payload []byte, peer netip.AddrPort, done Completion) (IOResult, bool, error) {
	if r == nil || r.udp == nil {
		return IOResult{}, false, errors.New("UDP write requires a UDP registration")
	}
	connected, err := validateUDPWrite(r.udp, payload, peer)
	if err != nil {
		return IOResult{}, false, err
	}
	return r.submit(ctx, op, mode, ioWrite, len(payload), done, func(ctx context.Context) IOResult {
		return r.writeUDP(ctx, payload, peer, connected)
	})
}

// WriteUDPPrepared reserves an operation and its byte charge, waiting for the
// exclusive UDP write lane behind another prepared write if necessary.
// The internal commit function runs outside the service lock. Cancellation
// during the wait or a commit error rejects the operation. After a successful
// commit, the returned result reports the admitted socket outcome, including
// any subsequent error with its count.
func (r *Registration) WriteUDPPrepared(ctx context.Context, payload []byte, peer netip.AddrPort, commit func() error) (IOResult, error) {
	if r == nil || r.udp == nil || commit == nil {
		return IOResult{}, errors.New("prepared UDP write requires a UDP registration and commit function")
	}
	connected, err := validateUDPWrite(r.udp, payload, peer)
	if err != nil {
		return IOResult{}, err
	}
	occ, err := r.reservePreparedUDP(ctx, len(payload))
	if err != nil {
		return IOResult{}, err
	}
	var committed bool
	defer func() {
		if !committed {
			occ.cancel(nil)
			occ.release()
		}
	}()
	// The lane owner's last socket-side admission check precedes the commit.
	// The endpoint commit checks its own generation and caller cancellation.
	if err := occ.preparedWriteError(); err != nil {
		return IOResult{}, err
	}
	if err := commit(); err != nil {
		return IOResult{}, err
	}
	committed = true
	return occ.execute(func(ctx context.Context) IOResult {
		return r.writeUDP(ctx, payload, peer, connected)
	}, nil), nil
}

func validateUDPWrite(conn *net.UDPConn, payload []byte, peer netip.AddrPort) (connected bool, err error) {
	if err := validateDatagramPayload(payload); err != nil {
		return false, err
	}
	selected, _ := conn.RemoteAddr().(*net.UDPAddr)
	if selected != nil {
		if peer.IsValid() && peer != selected.AddrPort() {
			return false, &net.AddrError{Err: "destination differs from the connected UDP peer", Addr: peer.String()}
		}
		return true, nil
	}
	return false, validateDatagramPeer(peer)
}

func (r *Registration) writeUDP(ctx context.Context, payload []byte, peer netip.AddrPort, connected bool) IOResult {
	return r.withIODeadline(ctx, r.udp.SetWriteDeadline, func() IOResult {
		if connected {
			n, err := r.udp.Write(payload)
			return IOResult{Count: n, Err: err}
		}
		n, err := WriteDatagram(r.udp, payload, peer)
		return IOResult{Count: n, Err: err}
	})
}

// ReadTCP reads one stream prefix. Keep dst exclusively available to the
// operation through its inline result or callback. A result may contain both
// progress and an error, including io.EOF.
func (r *Registration) ReadTCP(ctx context.Context, op *Operation, mode IOMode, dst []byte, done Completion) (IOResult, bool, error) {
	if r == nil || r.tcp == nil {
		return IOResult{}, false, errors.New("TCP read requires a TCP connection registration")
	}
	return r.submit(ctx, op, mode, ioRead, len(dst), done, func(ctx context.Context) IOResult {
		return r.readTCP(ctx, r.tcp, dst)
	})
}

func (r *Registration) readTCP(ctx context.Context, conn *net.TCPConn, dst []byte) IOResult {
	return r.withIODeadline(ctx, conn.SetReadDeadline, func() IOResult {
		n, err := conn.Read(dst)
		return IOResult{Count: n, Err: err}
	})
}

// WriteTCP calls the stream socket's Write once and reports actual progress.
// Keep src stable through the inline result or callback.
func (r *Registration) WriteTCP(ctx context.Context, op *Operation, mode IOMode, src []byte, done Completion) (IOResult, bool, error) {
	if r == nil || r.tcp == nil {
		return IOResult{}, false, errors.New("TCP write requires a TCP connection registration")
	}
	return r.submit(ctx, op, mode, ioWrite, len(src), done, func(ctx context.Context) IOResult {
		return r.writeTCP(ctx, r.tcp, src)
	})
}

func (r *Registration) writeTCP(ctx context.Context, conn *net.TCPConn, src []byte) IOResult {
	return r.withIODeadline(ctx, conn.SetWriteDeadline, func() IOResult {
		n, err := conn.Write(src)
		return IOResult{Count: n, Err: err}
	})
}

// AcceptTCP transfers an accepted connection to the successful result recipient.
func (r *Registration) AcceptTCP(ctx context.Context, op *Operation, mode IOMode, done Completion) (IOResult, bool, error) {
	if r == nil || r.listener == nil {
		return IOResult{}, false, errors.New("TCP accept requires a listener registration")
	}
	return r.submit(ctx, op, mode, ioRead, 0, done, func(ctx context.Context) IOResult {
		return r.acceptTCP(ctx)
	})
}

func (r *Registration) acceptTCP(ctx context.Context) IOResult {
	return r.withIODeadline(ctx, r.listener.SetDeadline, func() IOResult {
		conn, err := r.listener.AcceptTCP()
		return IOResult{Conn: conn, Err: err}
	})
}

// ConnectTCP dials without an operation token. It transfers the connection to
// the successful result recipient. Cancel the context or close the registration
// to cancel establishment.
func (r *Registration) ConnectTCP(ctx context.Context, mode IOMode, enabled bool, network string, remote, local netip.AddrPort, done Completion) (IOResult, bool, error) {
	if r == nil || !r.connect {
		return IOResult{}, false, errors.New("TCP connect requires a connect registration")
	}
	if !enabled {
		return IOResult{}, false, ErrTCPDisabled
	}
	if err := validateTCPEndpoint(network, remote); err != nil {
		return IOResult{}, false, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	if local.IsValid() {
		if err := validateTCPEndpoint(network, local); err != nil {
			return IOResult{}, false, &net.OpError{Op: "dial", Net: network, Err: err}
		}
	}
	return r.submit(ctx, nil, mode, ioRead, 0, done, func(ctx context.Context) IOResult {
		conn, err := DialTCP(ctx, enabled, network, remote, local)
		return IOResult{Conn: conn, Err: err}
	})
}

// withIODeadline owns one directional deadline while the lane remains in use.
func (r *Registration) withIODeadline(ctx context.Context, set func(time.Time) error, run func() IOResult) IOResult {
	return withIODeadline(ctx, set, run, r.Close)
}

func withIODeadline(ctx context.Context, set func(time.Time) error, run func() IOResult, retire func() error) (result IOResult) {
	if err := context.Cause(ctx); err != nil {
		return IOResult{Err: err}
	}
	// Start with an unbounded deadline, including on an attached socket that
	// carried a deadline from its former owner.
	if err := set(time.Time{}); err != nil {
		_ = retire()
		return IOResult{Err: err}
	}
	done := make(chan struct{})
	var deadlineErr error
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		if err := set(time.Now()); err != nil {
			deadlineErr = err
			_ = retire()
		}
	})
	defer func() {
		if stop() {
			return
		}
		// A running wake must finish before resetting the deadline. Otherwise
		// it could set an expired deadline for the next operation in the lane.
		<-done
		if deadlineErr == nil {
			deadlineErr = set(time.Time{})
			if deadlineErr != nil {
				_ = retire()
			}
		}
		if deadlineErr == nil {
			return
		}
		if result.Conn != nil {
			_ = result.Conn.Close()
			result.Conn = nil
		}
		if result.Err != nil {
			result.Err = errors.Join(result.Err, deadlineErr)
		} else {
			result.Err = deadlineErr
		}
	}()
	return run()
}
