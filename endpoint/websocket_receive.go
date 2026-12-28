package endpoint

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"time"
	"unicode/utf8"

	framehold "github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/framing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

type webSocketFrame struct {
	payload []byte
	storage *framehold.Storage
	time    time.Time
}

// publishWebSocketLocked transfers an upgraded connection to the endpoint.
func (e *Endpoint) publishWebSocketLocked(conn *transport.WebSocketConn, kind TransportType, direction StreamDirection, published PublishedAddress, options TCPListenerOptions, key webSocketKey, info TLSInfo) *transportState {
	state := &transportState{
		endpoint: e, info: kind.Info(), published: published, local: conn.LocalAddr(), handler: options.StateHandler,
		stream: &streamState{
			backend: conn, options: options, parser: e.parser,
			StreamLifecycle: transport.NewStreamLifecycle(conn.PeerAddr(), direction),
			terminalDone:    make(chan struct{}),
			ws:              &webSocketStream{conn: conn, key: key, tlsInfo: info},
		},
	}
	if direction == StreamOutbound {
		// The successful upgrade wins publication under Endpoint.mu.
		// Outbound acquisition has no listener state callback to announce.
		state.stream.BeginConnected(time.Now())
		state.stream.EndAnnouncement(true)
		state.stream.ws.established = true
	}
	e.publishTransportLocked(state)
	state.startStreamWorkerLocked("WebSocket writer", state.runStreamSends)
	state.startStreamWorkerLocked("WebSocket dispatcher", state.dispatchWebSocketFrames)
	state.startStreamWorkerLocked("WebSocket reader", func() {
		if direction == StreamInbound && !state.announceStreamConnected(conn.LocalAddr()) {
			state.finishTLSRead(net.ErrClosed, false)
			return
		}
		state.finishTLSRead(state.readWebSocket(), false)
	})
	return state
}

func (state *transportState) webSocketTLSInfo() TLSInfo {
	stream := state.stream
	info := stream.ws.tlsInfo
	state.endpoint.mu.Lock()
	info.Established = stream.ws.established
	state.endpoint.mu.Unlock()
	info.CipherSuites = slices.Clone(info.CipherSuites)
	info.LocalCertificate = cloneWebSocketCertificate(info.LocalCertificate)
	info.PeerCertificate = cloneWebSocketCertificate(info.PeerCertificate)
	return info
}

func cloneWebSocketCertificate(info *TLSCertificateInfo) *TLSCertificateInfo {
	if info == nil {
		return nil
	}
	copy := *info
	copy.DNSNames = slices.Clone(info.DNSNames)
	copy.IPAddresses = slices.Clone(info.IPAddresses)
	return &copy
}

func (state *transportState) readWebSocket() error {
	stream := state.stream
	limits := stream.options.Framing
	_, messageLimit, _ := framing.Limits(limits.MaxHeaderBytes, limits.MaxMessageBytes)
	messageLimit = min(messageLimit, state.endpoint.limits.StreamReadBytes)
	stream.ws.conn.SetReadLimit(int64(messageLimit))
	for {
		frame, binary, err := state.readWebSocketMessage(messageLimit)
		if err != nil {
			return err
		}
		if !binary && !utf8.Valid(frame.payload) {
			state.endpoint.releaseStreamStorage(frame.storage)
			return errors.New("SIP WebSocket text message is invalid UTF-8")
		}
		extent, err := sip.DatagramMessageLength(frame.payload, limits)
		if err != nil || extent != len(frame.payload) {
			state.endpoint.releaseStreamStorage(frame.storage)
			continue
		}
		if err := state.streamReadActivity(); err != nil {
			state.endpoint.releaseStreamStorage(frame.storage)
			return err
		}
		if err := state.queueWebSocketFrame(frame); err != nil {
			state.endpoint.releaseStreamStorage(frame.storage)
			return err
		}
	}
}

func (state *transportState) readWebSocketMessage(limit int) (webSocketFrame, bool, error) {
	stream := state.stream
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	binary, body, err := stream.ws.conn.Reader(ctx)
	if err != nil {
		return webSocketFrame{}, false, err
	}
	receivedAt := time.Now()
	timer := time.AfterFunc(stream.options.FrameTimeout, func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	data, storage, err := state.endpoint.readWebSocketPayload(body, limit)
	return webSocketFrame{payload: data, storage: storage, time: receivedAt}, binary, err
}

func (e *Endpoint) readWebSocketPayload(body io.Reader, limit int) (_ []byte, _ *framehold.Storage, err error) {
	var storage *framehold.Storage
	var payload []byte
	defer func() {
		if err != nil && storage != nil {
			e.releaseStreamStorage(storage)
		}
	}()
	for len(payload) < limit {
		var first [1]byte
		_, readErr := io.ReadFull(body, first[:])
		if readErr == io.EOF { // A message reader reports the complete boundary as io.EOF.
			if storage == nil {
				storage = e.frameQuota.NewStorage(0)
			}
			return payload, storage, nil
		}
		if readErr != nil {
			return nil, nil, readErr
		}
		size := min(limit, max(512, cap(payload)+cap(payload)/2))
		next, err := e.reserveStreamStorage(size)
		if err != nil {
			return nil, nil, err
		}
		buf := make([]byte, len(payload)+1, size)
		copy(buf, payload)
		buf[len(payload)] = first[0]
		if storage != nil {
			e.releaseStreamStorage(storage)
		}
		storage = next
		payload = buf
		for len(payload) < cap(payload) {
			n, readErr := body.Read(payload[len(payload):cap(payload)])
			payload = payload[:len(payload)+n]
			if readErr == io.EOF {
				return payload, storage, nil
			}
			if readErr != nil {
				return nil, nil, readErr
			}
		}
	}
	var extra [1]byte
	n, readErr := io.ReadFull(body, extra[:])
	if n != 0 {
		return nil, nil, ErrEndpointCapacity
	}
	if readErr != io.EOF {
		return nil, nil, readErr
	}
	return payload, storage, nil
}

func (state *transportState) queueWebSocketFrame(frame webSocketFrame) error {
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || !state.stream.Ready() {
		return net.ErrClosed
	}
	if e.transportOperationsFullLocked() {
		return ErrEndpointCapacity
	}
	e.webSocket.receives++
	ws := state.stream.ws
	ws.frames = append(ws.frames, frame)
	e.changed.Broadcast()
	return nil
}

func (state *transportState) dispatchWebSocketFrames() {
	var scratch *sip.Scratch
	for {
		frame, ok := state.nextWebSocketFrame()
		if !ok {
			return
		}
		if scratch == nil {
			scratch = new(sip.Scratch)
		}
		meta := receiveMetadata{peer: state.stream.Peer(), receivedAt: frame.time, streamBytes: len(frame.payload)}
		// The dispatcher owns a stream hold, including for complete messages
		// queued before a normal peer close.
		reuse := state.endpoint.receiveStreamFrame(state.stream.parser, frame.payload, scratch, state.borrowed, meta, frame.storage)
		if !reuse {
			scratch = nil
		}
		e := state.endpoint
		e.mu.Lock()
		e.webSocket.receives--
		e.streamReadBytes -= frame.storage.Capacity()
		e.mu.Unlock()
	}
}

func (state *transportState) nextWebSocketFrame() (webSocketFrame, bool) {
	e := state.endpoint
	stream := state.stream
	e.mu.Lock()
	defer e.mu.Unlock()
	ws := stream.ws
	for len(ws.frames) == 0 && !e.closing && stream.Phase() != StreamDisconnected {
		e.changed.Wait()
	}
	if e.closing {
		state.dropWebSocketFramesLocked()
		return webSocketFrame{}, false
	}
	if len(ws.frames) == 0 {
		return webSocketFrame{}, false
	}
	frame := ws.frames[0]
	ws.frames[0] = webSocketFrame{}
	ws.frames = ws.frames[1:]
	if len(ws.frames) == 0 {
		ws.frames = nil
	}
	return frame, true
}

func (state *transportState) dropWebSocketFramesLocked() {
	if ws := state.stream.ws; ws != nil {
		e := state.endpoint
		e.webSocket.receives -= len(ws.frames)
		for _, frame := range ws.frames {
			e.streamReadBytes -= frame.storage.Capacity()
		}
		ws.frames = nil
	}
}
