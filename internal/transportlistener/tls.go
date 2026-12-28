package transportlistener

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// TLS owns a serial authenticated accept loop. Established streams have
// independent lifetimes. Use the listener by pointer.
type TLS struct {
	raw                  *socket.TLSListener
	local                netip.AddrPort
	published            transportpolicy.PublishedAddress
	hooks                Hooks
	publish              func(*socket.TLSStream, socket.TLSInfo) error
	onNegotiationFailure func(socket.TLSInfo, socket.TLSResult)
	onPublicationFailure func(socket.TLSInfo, error)
	cancel               context.CancelFunc
	done                 chan struct{}
}

// NewTLS adopts a bound listener pending endpoint admission. The owner
// runs the returned accept loop once after publication or calls AbortTLS
// if admission fails. Publish takes ownership of an accepted stream on
// success. The listener closes a rejected stream before reporting it.
func NewTLS(
	raw *socket.TLSListener,
	published transportpolicy.PublishedAddress,
	hooks Hooks,
	publish func(*socket.TLSStream, socket.TLSInfo) error,
	onNegotiationFailure func(socket.TLSInfo, socket.TLSResult),
	onPublicationFailure func(socket.TLSInfo, error),
) (*TLS, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	listener := &TLS{
		raw: raw, local: raw.Addr(), published: published, hooks: hooks,
		publish: publish, onNegotiationFailure: onNegotiationFailure,
		onPublicationFailure: onPublicationFailure,
		cancel:               cancel, done: make(chan struct{}),
	}
	return listener, func() { listener.run(ctx) }
}

// LocalAddr returns the listener's bound address and assigned port.
func (l *TLS) LocalAddr() netip.AddrPort {
	if l == nil {
		return netip.AddrPort{}
	}
	return l.local
}

// PublishedAddr returns the listener's advertised SIP host and port.
func (l *TLS) PublishedAddr() transportpolicy.PublishedAddress {
	if l == nil {
		return transportpolicy.PublishedAddress{}
	}
	return l.published
}

// Close withdraws the TLS factory, cancels incoming negotiation and joins its
// accept loop. Established streams remain independent. Do not call Close from
// this listener's AcceptFailed callback.
func (l *TLS) Close() error {
	if l == nil || l.raw == nil {
		return transportpolicy.ErrClosed
	}
	l.hooks.Withdraw()
	l.cancel()
	err := l.raw.Close()
	<-l.done
	return l.hooks.WrapClose(err)
}

// AbortTLS retires a listener that was rejected before starting its accept loop.
func AbortTLS(l *TLS) error {
	l.cancel()
	return l.raw.Close()
}

func (l *TLS) run(ctx context.Context) {
	defer l.hooks.Done()
	defer close(l.done)
	defer func() {
		l.hooks.Withdraw()
		l.cancel()
		_ = l.raw.Close()
		<-l.raw.Done()
		l.hooks.Closed()
	}()
	const capacityRetry = 10 * time.Millisecond
	var retry *time.Timer
	for ctx.Err() == nil {
		attempt, result, _, err := l.raw.Accept(ctx, socket.IOInline, nil)
		if errors.Is(err, socket.ErrIOCapacity) {
			if retry == nil {
				retry = time.NewTimer(capacityRetry)
				defer retry.Stop()
			} else {
				retry.Reset(capacityRetry)
			}
			select {
			case <-retry.C:
				continue
			case <-ctx.Done():
				return
			case <-l.raw.Done():
				return
			}
		}
		if err != nil {
			return
		}
		info := attempt.Info()
		if result.Err != nil {
			// A listener retirement has no accepted peer to report.
			if !info.Peer.IsValid() {
				return
			}
			l.onNegotiationFailure(info, result)
			continue
		}
		if err := l.publish(result.Stream, info); err != nil {
			_ = result.Stream.Close()
			l.onPublicationFailure(info, err)
		}
	}
}
