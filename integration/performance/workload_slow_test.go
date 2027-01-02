package performance_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

type workloadSlowPeer struct {
	conn   *net.TCPConn
	writer chan struct{}
}

func newWorkloadSlowPeer(ctx context.Context, peer netip.AddrPort) (*workloadSlowPeer, error) {
	if peer.Addr() != workloadBind.Addr() || peer.Port() == 0 {
		return nil, errors.New("invalid slow reader address")
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp4", peer.String())
	if err != nil {
		return nil, err
	}
	tcp := conn.(*net.TCPConn)
	if err := tcp.SetReadBuffer(1024); err != nil {
		_ = tcp.Close()
		return nil, err
	}
	return &workloadSlowPeer{conn: tcp, writer: make(chan struct{}, 1)}, nil
}

func (s *workloadSlowPeer) send(ctx context.Context, id int, c *workloadCounters) outcome {
	select {
	case s.writer <- struct{}{}:
	case <-ctx.Done():
		return workloadFailure(ctx.Err(), false)
	}
	defer func() { <-s.writer }()
	if err := ctx.Err(); err != nil {
		return workloadFailure(err, false)
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := s.conn.SetWriteDeadline(deadline); err != nil {
		c.slowWriteFailures.Add(1)
		return outcomeFailed
	}
	wire := fmt.Appendf(nil, "OPTIONS sip:load@%s;transport=tcp SIP/2.0\r\nVia: SIP/2.0/TCP %s;branch=z9hG4bK-slow-%d;rport\r\nFrom: <sip:slow@127.0.0.1>;tag=slow\r\nTo: <sip:load@%s>\r\nCall-ID: slow-%d@performance.test\r\nCSeq: 1 OPTIONS\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n", s.conn.RemoteAddr(), s.conn.LocalAddr(), id, s.conn.RemoteAddr(), id)
	n, err := s.conn.Write(wire)
	if err != nil || n != len(wire) {
		c.slowWriteFailures.Add(1)
		// A partial frame must never be followed by another SIP message.
		_ = s.conn.Close()
		return outcomeFailed
	}
	c.slowWrites.Add(1)
	// The fault fixture intentionally does not read. No final result is
	// observed for this arrival, so it remains unresolved.
	return outcomeUnresolved
}

func (c *workloadClient) ReleaseSlowPeers() error {
	var err error
	for _, w := range c.routes {
		if w.slow != nil {
			closeErr := w.slow.conn.Close()
			if !errors.Is(closeErr, net.ErrClosed) {
				err = errors.Join(err, closeErr)
			}
		}
	}
	return err
}
