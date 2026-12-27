package socket

import (
	"context"
	"errors"
	"io"
	"net/netip"
)

// SendUDP submits one datagram with the bound or connected socket's peer
// rules. Keep payload stable through the inline result or callback.
func (a *Active) SendUDP(ctx context.Context, op *Operation, mode IOMode, payload []byte, peer netip.AddrPort, done ActiveSendCompletion) (IOResult, bool, error) {
	if a == nil || a.reg == nil || a.reg.udp == nil {
		return IOResult{}, false, errors.New("active UDP send requires a UDP socket")
	}
	connected, err := validateUDPWrite(a.reg.udp, payload, peer)
	if err != nil {
		return IOResult{}, false, err
	}
	return a.submitSend(ctx, op, mode, len(payload), done, func(ctx context.Context) IOResult {
		return a.reg.writeUDP(ctx, payload, peer, connected)
	})
}

// SendTCP writes a whole payload unless partial writes were selected at
// activation. A failure retains the actual count accepted locally. Keep
// payload stable through the inline result or callback.
func (a *Active) SendTCP(ctx context.Context, op *Operation, mode IOMode, payload []byte, done ActiveSendCompletion) (IOResult, bool, error) {
	if a == nil || a.reg == nil {
		return IOResult{}, false, errors.New("active TCP send requires a TCP connection")
	}
	conn := a.reg.tcpConnection()
	if conn == nil {
		return IOResult{}, false, errors.New("active TCP send requires a TCP connection")
	}
	return a.submitSend(ctx, op, mode, len(payload), done, func(ctx context.Context) IOResult {
		if a.partialWrites {
			return a.reg.writeTCP(ctx, conn, payload)
		}
		return a.reg.withIODeadline(ctx, conn.SetWriteDeadline, func() IOResult {
			return writeWholeTCP(payload, conn.Write)
		})
	})
}

// WriteStream writes payload on an active TCP connection using its configured
// write mode. Keep payload stable until the call returns. Count reports actual
// progress even when Err is non-nil.
func (a *Active) WriteStream(ctx context.Context, payload []byte) IOResult {
	result, _, err := a.SendTCP(ctx, new(Operation), IOInline, payload, nil)
	if err != nil {
		return IOResult{Err: err}
	}
	return result
}

func writeWholeTCP(payload []byte, write func([]byte) (int, error)) IOResult {
	var written int
	for written < len(payload) {
		n, err := write(payload[written:])
		written += n
		if err != nil {
			return IOResult{Count: written, Err: err}
		}
		if n == 0 {
			return IOResult{Count: written, Err: io.ErrNoProgress}
		}
	}
	return IOResult{Count: written}
}
