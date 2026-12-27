package socket

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// ErrTCPDisabled indicates that the caller disabled TCP socket creation.
var ErrTCPDisabled = errors.New("TCP sockets are disabled")

// ListenTCP binds a TCP listener at a valid local endpoint. A zero port
// requests an ephemeral port. The caller owns the returned listener.
func ListenTCP(enabled bool, network string, local netip.AddrPort) (*net.TCPListener, error) {
	if !enabled {
		return nil, ErrTCPDisabled
	}
	if err := validateTCPEndpoint(network, local); err != nil {
		return nil, &net.OpError{Op: "listen", Net: network, Err: err}
	}
	return net.ListenTCP(network, net.TCPAddrFromAddrPort(local))
}

// DialTCP connects to remote using ctx. An invalid local endpoint leaves
// the local bind to the system. The caller owns the returned connection,
// which is independent of ctx once establishment succeeds.
func DialTCP(ctx context.Context, enabled bool, network string, remote, local netip.AddrPort) (*net.TCPConn, error) {
	if !enabled {
		return nil, ErrTCPDisabled
	}
	if err := validateTCPEndpoint(network, remote); err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	var dialer net.Dialer
	if local.IsValid() {
		if err := validateTCPEndpoint(network, local); err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		dialer.LocalAddr = net.TCPAddrFromAddrPort(local)
	}
	if ctx == nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("missing TCP dial context")}
	}
	if err := ctx.Err(); err != nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	conn, err := dialer.DialContext(ctx, network, remote.String())
	if err != nil {
		return nil, err
	}
	return conn.(*net.TCPConn), nil
}

func validateTCPEndpoint(network string, endpoint netip.AddrPort) error {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return net.UnknownNetworkError(network)
	}
	if !endpoint.IsValid() {
		return &net.AddrError{Err: "missing TCP endpoint"}
	}
	// Check explicit families before calling net, which can substitute an
	// opposite-family wildcard in some bind and dial paths.
	addr := endpoint.Addr()
	switch network {
	case "tcp4":
		if !addr.Is4() && !addr.Is4In6() {
			return &net.AddrError{Err: "address is incompatible with tcp4", Addr: endpoint.String()}
		}
	case "tcp6":
		if !addr.Is6() || addr.Is4In6() {
			return &net.AddrError{Err: "address is incompatible with tcp6", Addr: endpoint.String()}
		}
	}
	return nil
}
