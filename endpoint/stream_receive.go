package endpoint

import (
	"context"
	"errors"
	"net"
	"time"

	framehold "github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportreader"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

type incompleteStreamFrameError = transport.IncompleteFrameError

func (state *transportState) readSIPStream() error {
	reader := state.stream.backend.(interface {
		ReadStream(context.Context, []byte) socket.IOResult
	})
	return state.readFramedStream(reader.ReadStream)
}

func (state *transportState) readFramedStream(read func(context.Context, []byte) socket.IOResult) error {
	e := state.endpoint
	stream := state.stream
	return transportreader.Read(transportreader.Options[*framehold.Storage]{
		Framing: stream.options.Framing, MaxBufferBytes: e.limits.StreamReadBytes,
		FrameTimeout: stream.options.FrameTimeout, BudgetError: ErrEndpointCapacity,
		Reserve: e.reserveStreamStorage, Release: e.releaseStreamStorage,
		Pinned: (*framehold.Storage).Pinned,
		Deliver: func(frame []byte, scratch *sip.Scratch, storage *framehold.Storage, receivedAt time.Time, streamBytes int) (bool, error) {
			meta := receiveMetadata{peer: stream.Peer(), receivedAt: receivedAt, streamBytes: streamBytes}
			return state.deliverStreamFrame(frame, scratch, meta, storage)
		},
		Activity:  state.streamReadActivity,
		ReadError: streamIOError,
		ReportFrameFailure: func(err error) {
			if !e.logger.Enabled(LogDebug) {
				return
			}
			if errors.Is(err, ErrEndpointCapacity) {
				// The terminal stream owner reports the budget failure
				// after releasing its readiness gate.
				return
			}
			e.logger.LogUntraced(LogDebug, "sip", "frame", "SIP frame rejected",
				LogErrorCategory("error", diagnosticErrorCategory(err)))
		},
	}, read)
}

func (e *Endpoint) reserveStreamStorage(size int) (*framehold.Storage, error) {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	if size > e.limits.StreamReadBytes-e.streamReadBytes {
		e.mu.Unlock()
		return nil, ErrEndpointCapacity
	}
	e.streamReadBytes += size
	e.mu.Unlock()
	return e.frameQuota.NewStorage(size), nil
}

func (e *Endpoint) releaseStreamStorage(storage *framehold.Storage) {
	e.mu.Lock()
	e.streamReadBytes -= storage.Capacity()
	e.mu.Unlock()
}

func (state *transportState) deliverStreamFrame(frame []byte, scratch *sip.Scratch, meta receiveMetadata, storage *framehold.Storage) (bool, error) {
	release, ok := state.claimStreamReceive()
	if !ok {
		return true, net.ErrClosed
	}
	defer release()
	return state.endpoint.receiveStreamFrame(state.stream.parser, frame, scratch, state.borrowed, meta, storage), nil
}
