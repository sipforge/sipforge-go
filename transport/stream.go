package transport

import (
	"errors"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

// StreamDirection identifies how a connection was established.
type StreamDirection uint8

const (
	// StreamInbound identifies an accepted connection.
	StreamInbound StreamDirection = iota + 1
	// StreamOutbound identifies a locally initiated connection.
	StreamOutbound
)

// StreamState describes the lifetime of a stream.
type StreamState uint8

const (
	// StreamConnecting indicates admitted establishment in progress.
	StreamConnecting StreamState = iota + 1
	// StreamConnected indicates a live connection.
	StreamConnected
	// StreamDisconnected indicates a terminal connection.
	StreamDisconnected
)

// StreamInfo snapshots the selected peer, direction and terminal error.
type StreamInfo struct {
	Peer      netip.AddrPort
	Direction StreamDirection
	State     StreamState
	Err       error
}

// StreamOptions configures framing, publication and timing for stream
// transports. Call Normalize to validate the options and apply defaults.
type StreamOptions struct {
	Published          PublishedAddress
	ConnectTimeout     time.Duration
	InitialIdleTimeout time.Duration
	IdleTimeout        time.Duration
	FrameTimeout       time.Duration
	WriteTimeout       time.Duration
	Framing            sip.Limits
}

// Normalize validates the stream limits and supplies the TCP defaults.
func (options StreamOptions) Normalize() (StreamOptions, error) {
	if options.ConnectTimeout < 0 || options.InitialIdleTimeout < 0 || options.IdleTimeout < 0 ||
		options.FrameTimeout < 0 || options.WriteTimeout < 0 {
		return StreamOptions{}, errors.New("negative TCP timeout")
	}
	if options.Framing.MaxHeaderBytes < 0 || options.Framing.MaxMessageBytes < 0 {
		return StreamOptions{}, errors.New("negative TCP framing limit")
	}
	if options.Published.Host != "" && !ValidPublishedHost(options.Published.Host) {
		return StreamOptions{}, errors.New("invalid published TCP host")
	}
	if options.ConnectTimeout == 0 {
		options.ConnectTimeout = 10 * time.Second
	}
	if options.InitialIdleTimeout == 0 {
		options.InitialIdleTimeout = 30 * time.Second
	}
	if options.IdleTimeout == 0 {
		options.IdleTimeout = time.Minute
	}
	if options.FrameTimeout == 0 {
		options.FrameTimeout = 30 * time.Second
	}
	if options.WriteTimeout == 0 {
		options.WriteTimeout = 10 * time.Second
	}
	return options, nil
}

// IdleDeadline selects the initial idle interval on an unused inbound stream
// and the regular idle interval after use or on an outbound stream.
func (options StreamOptions) IdleDeadline(since time.Time, direction StreamDirection, used bool) time.Time {
	timeout := options.InitialIdleTimeout
	if used || direction == StreamOutbound {
		timeout = options.IdleTimeout
	}
	return since.Add(timeout)
}
