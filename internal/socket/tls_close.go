package socket

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"
)

const tlsCloseAlertTimeout = 5 * time.Second

// Go reports io.EOF both for a closure alert and for a transport EOF at a
// record boundary. Record the latter below the TLS layer.
type tlsTransportConn struct {
	*net.TCPConn
	readEOF     atomic.Bool
	closeNotify atomic.Bool
}

func (c *tlsTransportConn) Read(dst []byte) (int, error) {
	n, err := c.TCPConn.Read(dst)
	if errors.Is(err, io.EOF) {
		c.readEOF.Store(true)
	}
	return n, err
}

// Close aborts the stream and stops admitting plaintext operations. When
// no application callback is running, it waits for pending send completions.
// A callback may call Close and then return.
func (s *TLSStream) Close() error {
	if s == nil || s.active == nil {
		return net.ErrClosed
	}
	return s.active.Close()
}

// Done closes after the stream and its admitted operations retire.
// Wait for it outside callbacks of this stream.
func (s *TLSStream) Done() <-chan struct{} { return s.active.Done() }

// CloseGracefully claims an idle write lane, stops plaintext admission,
// sends a TLS closure alert, and retires the stream. If admission fails,
// the caller may still use Close to force retirement. Once admitted, context
// cancellation interrupts the alert write by closing the transport.
func (s *TLSStream) CloseGracefully(ctx context.Context) error {
	if s == nil || s.active == nil || s.conn == nil {
		return net.ErrClosed
	}
	if ctx == nil {
		return errors.New("orderly TLS close requires a context")
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	occ, err := reserveTLSClose(s.active, ctx)
	if err != nil {
		return err
	}
	var alertErr error
	result := occ.execute(func(ctx context.Context) IOResult {
		alertErr = s.writeTLSCloseAlert(ctx)
		return IOResult{Err: alertErr}
	}, nil)
	return errors.Join(tlsOutcomeError(result.Err, alertErr), s.Close())
}

// ReceivedCloseNotify reports whether an authenticated read has observed a
// peer closure alert. A transport EOF or caller cancellation alone does not
// set it. It remains available after the stream retires.
func (s *TLSStream) ReceivedCloseNotify() bool {
	if s == nil || s.conn == nil {
		return false
	}
	raw, ok := s.conn.NetConn().(*tlsTransportConn)
	return ok && raw.closeNotify.Load()
}

// Record a closure alert for either version and report whether it requires
// the immediate TLS 1.2 reply.
func (s *TLSStream) observeTLS12EOF(err error) bool {
	if !errors.Is(err, io.EOF) {
		return false
	}
	raw, ok := s.conn.NetConn().(*tlsTransportConn)
	if !ok || raw.readEOF.Load() {
		return false
	}
	raw.closeNotify.Store(true)
	return s.info.Version == tls.VersionTLS12
}

func (s *TLSStream) peerClosedTLS12() bool {
	return s.info.Version == tls.VersionTLS12 && s.ReceivedCloseNotify()
}

// The active read reservation already accounts for this TLS 1.2 response.
// Take the write direction only while idle. An outstanding TLS write must
// be aborted when it prevents a valid alert from being sent.
func (s *TLSStream) replyTLS12Close() {
	if claimed, canReply := s.beginTLS12CloseReply(); claimed {
		s.finishTLS12CloseReply(canReply)
	}
}

func (s *TLSStream) beginTLS12CloseReply() (claimed, canReply bool) {
	if !s.peerClosedTLS12() {
		return false, false
	}
	a := s.active
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return false, false
	}
	a.closing = true
	a.ready.Broadcast()
	reg := a.reg
	reg.service.mu.Lock()
	canReply = reg.lanes[ioWrite] == nil && !reg.closing && !reg.service.closing
	reg.service.mu.Unlock()
	a.mu.Unlock()
	return true, canReply
}

func (s *TLSStream) finishTLS12CloseReply(canReply bool) {
	if canReply {
		// Once the peer alert arrives, its reply belongs to the stream
		// rather than the canceled read. Forced retirement still closes
		// the socket and interrupts the bounded alert write.
		_ = s.writeTLSCloseAlert(context.Background())
	}
	_ = s.active.reg.Close()
}

func (s *TLSStream) writeTLSCloseAlert(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, tlsCloseAlertTimeout)
	defer cancel()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	// CloseWrite applies its own write deadline. Close the transport to
	// enforce an earlier cancellation or deadline from this occurrence.
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = s.active.reg.Close()
		close(interrupted)
	})
	err := s.conn.CloseWrite()
	if !stop() {
		<-interrupted
	}
	if cause := context.Cause(ctx); cause != nil {
		return errors.Join(cause, err)
	}
	return err
}

func reserveTLSClose(active *Active, ctx context.Context) (*ioOccurrence, error) {
	occ, err := active.reg.prepareOccurrence(ctx, new(Operation), ioWrite, 0)
	if err != nil {
		return nil, err
	}
	active.mu.Lock()
	switch {
	case active.closing:
		err = net.ErrClosed
	case active.sends != 0:
		err = errors.New("orderly TLS close requires completed sends")
	default:
		if err = active.reg.admit(occ, true); err == nil {
			active.closing = true
			active.ready.Broadcast()
		}
	}
	active.mu.Unlock()
	if err != nil {
		occ.cancel(nil)
		return nil, err
	}
	return occ, nil
}
