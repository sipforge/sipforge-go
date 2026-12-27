package socket

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// TCPAddresses reports the local and observed peer addresses of an accepted
// or established TCP connection. A pending connector reports zero addresses.
func (a *Active) TCPAddresses() (local, peer netip.AddrPort) {
	if a == nil || a.reg == nil {
		return local, peer
	}
	conn := a.reg.tcpConnection()
	if conn == nil {
		return local, peer
	}
	return conn.LocalAddr().(*net.TCPAddr).AddrPort(), conn.RemoteAddr().(*net.TCPAddr).AddrPort()
}

// ConnectTCP establishes a stream on a connector. On success it attaches
// the stream to this active socket before returning or invoking complete.
// A successful asynchronous submission reports pending. Inline
// establishment never invokes complete.
func (a *Active) ConnectTCP(ctx context.Context, mode IOMode, enabled bool, network string, remote, local netip.AddrPort, complete func(*Active, error)) (pending bool, err error) {
	if a == nil || a.reg == nil || !a.reg.connect {
		return false, errors.New("active TCP connect requires a connector")
	}
	if !enabled {
		return false, ErrTCPDisabled
	}
	if mode != IOInline && (mode != IOAsync || complete == nil) {
		return false, errors.New("invalid active connect mode or completion")
	}
	if err := validateTCPEndpoint(network, remote); err != nil {
		return false, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	if local.IsValid() {
		if err := validateTCPEndpoint(network, local); err != nil {
			return false, &net.OpError{Op: "dial", Net: network, Err: err}
		}
	}
	occ, err := a.reserveConnect(ctx)
	if err != nil {
		return false, err
	}
	run := func(ctx context.Context) IOResult {
		conn, err := DialTCP(ctx, enabled, network, remote, local)
		return IOResult{Conn: conn, Err: err}
	}
	if mode == IOInline {
		// The internal completion keeps the reservation through promotion.
		// The inline path never calls application code.
		occ.execute(run, func(_ *Registration, _ *Operation, result IOResult) {
			err = a.finishConnect(result, true)
		})
		return false, err
	}
	go occ.execute(run, func(_ *Registration, _ *Operation, result IOResult) {
		if !a.dispatch(false, func(_ bool) {
			complete(a, a.finishConnect(result, true))
		}) {
			_ = a.finishConnect(result, false)
		}
	})
	return true, nil
}

func (a *Active) reserveConnect(ctx context.Context) (*ioOccurrence, error) {
	occ, err := a.reg.prepareOccurrence(ctx, nil, ioRead, 0)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	switch {
	case a.closing || a.reg.retiring():
		err = net.ErrClosed
	case a.connecting || a.reg.tcpConnection() != nil:
		err = errors.New("active connector is already connecting or connected")
	default:
		if err = a.reg.admit(occ, true); err == nil {
			a.connecting = true
		}
	}
	a.mu.Unlock()
	if err != nil {
		occ.cancel(nil)
		return nil, err
	}
	return occ, nil
}

func (a *Active) finishConnect(result IOResult, deliver bool) error {
	var adopted bool
	err := result.Err
	a.mu.Lock()
	a.connecting = false
	if err == nil {
		switch {
		case !deliver || a.closing:
			err = net.ErrClosed
		case result.Conn == nil:
			err = errors.New("active TCP connect returned no stream")
		default:
			err = a.reg.promoteTCP(result.Conn)
			adopted = err == nil
		}
	}
	a.mu.Unlock()
	if !adopted && result.Conn != nil {
		_ = result.Conn.Close()
	}
	return err
}
