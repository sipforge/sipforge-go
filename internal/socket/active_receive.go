package socket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
)

// StartUDP receives complete datagrams into caller-owned storage. Retain the
// workspace exclusively until the returned channel closes. Callback slices
// are valid through the callback. Return false to stop receiving.
func (a *Active) StartUDP(ctx context.Context, storage []byte, limit int, receive func(*Active, []byte, Datagram, error) bool) (<-chan struct{}, error) {
	if a == nil || a.reg == nil || a.reg.udp == nil || receive == nil {
		return nil, errors.New("active UDP receive requires a UDP socket and callback")
	}
	if err := validateDatagramStorage(storage, limit); err != nil {
		return nil, err
	}
	storage = storage[:DatagramBufferSize:DatagramBufferSize]
	return a.startRead(ctx, DatagramBufferSize, func(ctx context.Context) {
		for {
			result := a.reg.readUDP(ctx, storage, limit)
			var again bool
			a.dispatch(false, func(bool) {
				err := activeReadError(ctx, result.Err)
				datagram := result.Datagram
				if err != nil {
					receive(a, nil, Datagram{}, err)
					return
				}
				if datagram.Truncated() {
					err := fmt.Errorf("UDP datagram of %d bytes exceeds the %d-byte receive limit", datagram.Size, limit)
					again = receive(a, nil, Datagram{}, err)
					return
				}
				payload := storage[:datagram.Count:datagram.Count]
				again = receive(a, payload, datagram, nil)
			})
			if !again {
				return
			}
		}
	})
}

// StartTCP receives stream bytes into caller-owned storage. A callback can
// move unconsumed bytes to the start and return their length to retain them.
// Retain the workspace exclusively until the returned channel closes. A
// callback slice is valid through that callback. Return false to stop receiving.
func (a *Active) StartTCP(ctx context.Context, storage []byte, receive func(*Active, []byte, error) (remainder int, again bool)) (<-chan struct{}, error) {
	if a == nil || a.reg == nil || len(storage) == 0 || receive == nil {
		return nil, errors.New("active TCP receive requires storage and a callback")
	}
	conn := a.reg.tcpConnection()
	if conn == nil {
		return nil, errors.New("active TCP receive requires a TCP connection")
	}
	storage = storage[:len(storage):len(storage)]
	return a.startRead(ctx, len(storage), func(ctx context.Context) {
		receiveTCP(ctx, storage, func(dst []byte) IOResult {
			return a.reg.readTCP(ctx, conn, dst)
		}, func(data []byte, err error) (remainder int, again bool) {
			a.dispatch(false, func(bool) { remainder, again = receive(a, data, err) })
			return remainder, again
		})
	})
}

// ReadStream reads one prefix from an active TCP connection into dst. The
// caller owns subsequent framing and retains exclusive use of dst until the
// method returns. A result can contain both bytes and a terminal error.
func (a *Active) ReadStream(ctx context.Context, dst []byte) IOResult {
	if a == nil || a.reg == nil || len(dst) == 0 {
		return IOResult{Err: errors.New("active stream read requires a TCP connection and storage")}
	}
	conn := a.reg.tcpConnection()
	if conn == nil {
		return IOResult{Err: errors.New("active stream read requires a connected socket")}
	}
	occ, err := a.reserveRead(ctx, len(dst))
	if err != nil {
		return IOResult{Err: err}
	}
	return occ.execute(func(ctx context.Context) IOResult {
		return a.reg.readTCP(ctx, conn, dst)
	}, nil)
}

func receiveTCP(ctx context.Context, storage []byte, read func([]byte) IOResult, receive func([]byte, error) (remainder int, again bool)) {
	var remainder int
	for {
		result := read(storage[remainder:])
		err := activeReadError(ctx, result.Err)
		if result.Count > 0 {
			available := remainder + result.Count
			kept, again := receive(storage[:available:available], nil)
			if !again {
				return
			}
			if kept < 0 || kept > available {
				receive(nil, fmt.Errorf("invalid TCP remainder %d for %d available bytes", kept, available))
				return
			}
			if kept == len(storage) && err == nil {
				receive(nil, fmt.Errorf("TCP remainder fills the %d-byte receive buffer", len(storage)))
				return
			}
			remainder = kept
		} else if err == nil {
			err = io.ErrNoProgress
		}
		if err != nil {
			var data []byte
			if remainder != 0 {
				data = storage[:remainder:remainder]
			}
			receive(data, err)
			return
		}
	}
}

// StartAccept transfers each accepted connection to the callback. The
// recipient owns a delivered connection even when it stops accepting. The
// returned channel closes after the chain stops and its admission is released.
func (a *Active) StartAccept(ctx context.Context, accept func(*Active, *net.TCPConn, netip.AddrPort, error) bool) (<-chan struct{}, error) {
	if a == nil || a.reg == nil || a.reg.listener == nil || accept == nil {
		return nil, errors.New("active TCP accept requires a listener and callback")
	}
	return a.startRead(ctx, 0, func(ctx context.Context) {
		for {
			result := a.reg.acceptTCP(ctx)
			conn := result.Conn
			var again bool
			claimed := a.dispatch(false, func(bool) {
				if err := activeReadError(ctx, result.Err); err != nil {
					if conn != nil {
						_ = conn.Close()
					}
					accept(a, nil, netip.AddrPort{}, err)
					return
				}
				peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort()
				again = accept(a, conn, peer, nil)
			})
			if !claimed && conn != nil {
				_ = conn.Close()
			}
			if !again {
				return
			}
		}
	})
}

func (a *Active) startRead(ctx context.Context, charge int, run func(context.Context)) (<-chan struct{}, error) {
	occ, err := a.reserveRead(ctx, charge)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		occ.executeChain(func(ctx context.Context) IOResult {
			run(ctx)
			return IOResult{}
		})
	}()
	return done, nil
}

func activeReadError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}
