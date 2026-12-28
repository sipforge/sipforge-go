package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go/internal/text"
)

const exchangeWriteTimeout = time.Second

type exchangeSpec struct {
	wire          []byte
	question      Question
	servers       []netip.AddrPort
	retryDelay    time.Duration
	transmissions int
}

type exchangeCallbacks struct {
	result   func(QueryResult)
	sample   func(netip.AddrPort, time.Duration)
	retry    func(attempt int)
	rejected func()
	active   func() bool
}

type exchangePeer struct {
	address   netip.AddrPort
	conn      net.Conn
	buffer    []byte
	firstSend time.Time
	failed    bool
}

// runExchange owns every socket and shuts down all read and write work before
// returning. Only the exchange goroutine invokes its callbacks.
func runExchange(ctx context.Context, spec exchangeSpec, cb exchangeCallbacks) {
	// The resolver supplies validated numeric peers and immutable query bytes.
	dialer := net.Dialer{Timeout: exchangeWriteTimeout}
	peers := make([]*exchangePeer, 0, len(spec.servers))
	var localErr error
	for _, server := range spec.servers {
		if ctx.Err() != nil {
			break
		}
		conn, err := dialer.DialContext(ctx, "udp", server.String())
		if err != nil {
			localErr = exchangeNetworkError("connect", err)
			continue
		}
		peers = append(peers, &exchangePeer{address: server, conn: conn, buffer: make([]byte, maxPacketSize+1)})
	}
	// Connected UDP pins both endpoints. Cancellation interrupts each active
	// read and write immediately without moving deadlines between attempts.
	closePeers := func() {
		for _, peer := range peers {
			_ = peer.conn.Close()
		}
	}
	closed := make(chan struct{})
	stopClose := context.AfterFunc(ctx, func() {
		closePeers()
		close(closed)
	})
	defer func() {
		if stopClose() {
			closePeers()
		} else {
			<-closed
		}
	}()
	if ctx.Err() != nil || cb.active != nil && !cb.active() {
		return
	}
	if len(peers) == 0 {
		if localErr == nil {
			localErr = ErrQueryNetwork
		}
		cb.result(QueryResult{Err: localErr})
		return
	}
	id := binary.BigEndian.Uint16(spec.wire[:2])
	for attempt := 1; attempt <= spec.transmissions; attempt++ {
		if ctx.Err() != nil {
			return
		}
		if attempt > 1 && cb.retry != nil {
			cb.retry(attempt)
		}
		won, survivors, err := runExchangeRound(ctx, spec, id, peers, cb)
		if won || ctx.Err() != nil || cb.active != nil && !cb.active() {
			return
		}
		if err != nil {
			localErr = err
		}
		if survivors == 0 {
			cb.result(QueryResult{Err: localErr})
			return
		}
	}
	if ctx.Err() == nil {
		cb.result(QueryResult{Err: ErrQueryTimeout})
	}
}

type exchangePeerResult struct {
	peer    *exchangePeer
	packet  *Packet
	latency time.Duration
	err     error
}

func runExchangeRound(ctx context.Context, spec exchangeSpec, id uint16, peers []*exchangePeer, cb exchangeCallbacks) (won bool, survivors int, localErr error) {
	replies := make(chan exchangePeerResult, len(peers))
	var rejected chan struct{}
	if cb.rejected != nil {
		rejected = make(chan struct{}, 1)
	}
	var workers sync.WaitGroup
	for _, peer := range peers {
		if peer.failed {
			continue
		}
		survivors++
		workers.Go(func() {
			packet, latency, err := peer.attempt(ctx, spec, id, rejected)
			replies <- exchangePeerResult{peer: peer, packet: packet, latency: latency, err: err}
		})
	}
	for pending := survivors; pending > 0; {
		select {
		case outcome := <-replies:
			pending--
			if ctx.Err() != nil {
				continue
			}
			if outcome.err != nil {
				localErr = outcome.err
				outcome.peer.failed = true
				survivors--
			}
			if outcome.packet == nil {
				continue
			}
			result := packetOutcome(outcome.packet)
			if cb.sample != nil && (result.Err == nil || errors.Is(result.Err, RCodeNameError)) {
				cb.sample(outcome.peer.address, outcome.latency)
			}
			if !won && ctx.Err() == nil {
				won = true
				cb.result(result)
			}
		case <-rejected:
			if cb.rejected != nil && ctx.Err() == nil {
				cb.rejected()
			}
		}
	}
	workers.Wait()
	select {
	case <-rejected:
		if cb.rejected != nil && ctx.Err() == nil {
			cb.rejected()
		}
	default:
	}
	return won, survivors, localErr
}

func (p *exchangePeer) attempt(ctx context.Context, spec exchangeSpec, id uint16, rejected chan<- struct{}) (*Packet, time.Duration, error) {
	if ctx.Err() != nil {
		return nil, 0, nil
	}
	if err := p.conn.SetWriteDeadline(time.Now().Add(exchangeWriteTimeout)); err != nil {
		return nil, 0, exchangeNetworkError("set write deadline", err)
	}
	send := time.Now()
	if p.firstSend.IsZero() {
		p.firstSend = send
	}
	n, err := p.conn.Write(spec.wire)
	if err != nil {
		return nil, 0, exchangeNetworkError("write", err)
	}
	if n != len(spec.wire) {
		return nil, 0, exchangeNetworkError("write", io.ErrShortWrite)
	}
	deadline := time.Now().Add(spec.retryDelay)
	if err := p.conn.SetReadDeadline(deadline); err != nil {
		return nil, 0, exchangeNetworkError("set read deadline", err)
	}
	for ctx.Err() == nil && time.Now().Before(deadline) {
		n, err := p.conn.Read(p.buffer)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
		if err != nil {
			return nil, 0, exchangeNetworkError("read", err)
		}
		received := time.Now()
		if packet := exchangeReply(p.buffer[:n], id, spec.question); packet != nil {
			// A delayed reply may correspond to the first send. Measure from
			// that send so retries cannot make a slow peer look faster.
			return packet, received.Sub(p.firstSend), nil
		}
		// Coalesce pending diagnostics under load without blocking reads.
		select {
		case rejected <- struct{}{}:
		default:
		}
	}
	return nil, 0, nil
}

func exchangeReply(wire []byte, id uint16, expected Question) *Packet {
	if len(wire) < packetHeaderSize || binary.BigEndian.Uint16(wire[:2]) != id {
		return nil
	}
	const opcodeMask uint16 = 0x7800
	if binary.BigEndian.Uint16(wire[2:4])&(FlagResponse|opcodeMask) != FlagResponse ||
		binary.BigEndian.Uint16(wire[4:6]) != 1 {
		return nil
	}
	packet, err := ParsePacket(wire)
	if err != nil {
		return nil
	}
	question := packet.Questions[0]
	if question.Class != ClassIN || question.Class != expected.Class || question.Type != expected.Type ||
		text.CompareFold([]byte(question.Name), []byte(expected.Name)) != 0 {
		return nil
	}
	return packet
}

func exchangeNetworkError(op string, err error) error {
	return fmt.Errorf("%w: UDP %s: %w", ErrQueryNetwork, op, err)
}
