package transportlistener

import (
	"context"
	"net"
	"net/netip"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// TCP owns a native accept chain and its advertised address. Use it by
// pointer. Closing the listener leaves established connections independent.
type TCP struct {
	active    *socket.Active
	local     netip.AddrPort
	published transportpolicy.PublishedAddress
	hooks     Hooks
	done      chan struct{}
}

// NewTCP activates a registered listener. If activation fails, the
// caller still owns the registration and must close it.
func NewTCP(reg *socket.Registration, local netip.AddrPort, published transportpolicy.PublishedAddress, hooks Hooks) (*TCP, error) {
	active, err := socket.Activate(reg, socket.ActiveOptions{})
	if err != nil {
		return nil, err
	}
	return &TCP{active: active, local: local, published: published, hooks: hooks, done: make(chan struct{})}, nil
}

// StartTCPAccept starts the native accept chain. On success, the owner must
// run the returned join function once after publishing its factory and work
// hold. On error, the owner calls AbortTCP before dropping the listener.
func StartTCPAccept(l *TCP, accept func(*socket.Active, *net.TCPConn, netip.AddrPort, error) bool) (func(), error) {
	accepted, err := l.active.StartAccept(context.Background(), accept)
	if err != nil {
		return nil, err
	}
	return func() {
		defer l.hooks.Done()
		defer close(l.done)
		<-accepted
		l.hooks.Withdraw()
		_ = l.active.Close()
		<-l.active.Done()
		l.hooks.Closed()
	}, nil
}

// AbortTCP closes an activated listener whose accept chain failed to start.
func AbortTCP(l *TCP) error {
	return l.active.Close()
}

// LocalAddr returns the listener's bound endpoint.
func (l *TCP) LocalAddr() netip.AddrPort {
	if l == nil {
		return netip.AddrPort{}
	}
	return l.local
}

// PublishedAddr returns the listener's advertised SIP host and port.
func (l *TCP) PublishedAddr() transportpolicy.PublishedAddress {
	if l == nil {
		return transportpolicy.PublishedAddress{}
	}
	return l.published
}

// Close withdraws the factory, closes the listener and joins its accept loop.
// Connection state hooks run independently and may close the listener.
func (l *TCP) Close() error {
	if l == nil || l.active == nil {
		return transportpolicy.ErrClosed
	}
	l.hooks.Withdraw()
	err := l.active.Close()
	<-l.done
	return l.hooks.WrapClose(err)
}
