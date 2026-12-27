package transport

import (
	"net/netip"
	"time"
)

// StreamLifecycle owns the state and notification gates for one TCP or TLS
// connection. Construct it with NewStreamLifecycle and serialize all access
// with the operations that publish connection and terminal events.
type StreamLifecycle struct {
	info          StreamInfo
	ready         bool
	terminalReady bool
	orderly       bool
	announcing    bool
	idleSince     time.Time
	used          bool
}

// NewStreamLifecycle records the peer and direction of an admitted connection.
// The connection starts in StreamConnecting.
func NewStreamLifecycle(peer netip.AddrPort, direction StreamDirection) StreamLifecycle {
	return StreamLifecycle{info: StreamInfo{Peer: peer, Direction: direction, State: StreamConnecting}}
}

// Info returns a snapshot of the connection and any terminal error.
func (s *StreamLifecycle) Info() StreamInfo { return s.info }

// Phase returns the current connection state.
func (s *StreamLifecycle) Phase() StreamState { return s.info.State }

// Peer returns the selected remote endpoint.
func (s *StreamLifecycle) Peer() netip.AddrPort { return s.info.Peer }

// Direction returns how the connection was initiated.
func (s *StreamLifecycle) Direction() StreamDirection { return s.info.Direction }

// Err returns the original terminal cause.
func (s *StreamLifecycle) Err() error { return s.info.Err }

// Ready reports whether the connected announcement has finished and the
// stream can deliver receives and send queued work.
func (s *StreamLifecycle) Ready() bool { return s.ready }

// TerminalReady reports whether terminal notification has finished so queued
// sends can complete with the terminal cause.
func (s *StreamLifecycle) TerminalReady() bool { return s.terminalReady }

// OrderlyClosing reports whether terminal work is waiting for an orderly close.
func (s *StreamLifecycle) OrderlyClosing() bool { return s.orderly }

// Announcing reports whether a connection or withdrawal announcement is active.
func (s *StreamLifecycle) Announcing() bool { return s.announcing }

// BeginConnected records the start of the connected announcement and idle
// period. The caller has claimed the connecting stream for publication.
func (s *StreamLifecycle) BeginConnected(now time.Time) {
	s.info.State = StreamConnected
	s.announcing = true
	s.idleSince = now
}

// BeginWithdrawal marks a withdrawal announcement as active. The caller
// serializes it with any existing announcement.
func (s *StreamLifecycle) BeginWithdrawal() { s.announcing = true }

// EndAnnouncement ends the current notification. A completed connected
// notification opens the readiness gate only while the stream is connected.
func (s *StreamLifecycle) EndAnnouncement(connected bool) {
	s.announcing = false
	if connected && s.info.State == StreamConnected {
		s.ready = true
	}
}

// Disconnect records a claimed terminal transition, closes the readiness gate
// to new work and records whether the I/O owner should attempt orderly close.
func (s *StreamLifecycle) Disconnect(cause error, orderly bool) {
	s.info.State = StreamDisconnected
	s.info.Err = cause
	s.ready = false
	s.orderly = orderly
}

// PublishTerminal allows queued sends to complete with the terminal result.
func (s *StreamLifecycle) PublishTerminal() {
	s.orderly = false
	s.terminalReady = true
}

// AbortOrderlyClose clears the orderly close gate after a forced close or
// fatal write supersedes it.
func (s *StreamLifecycle) AbortOrderlyClose() { s.orderly = false }

// Activity records read or write activity and reports the first use of the
// connected stream. First use switches an inbound stream to general idle.
func (s *StreamLifecycle) Activity(now time.Time) (first bool) {
	first = !s.used
	s.used = true
	s.idleSince = now
	return first
}

// IdleDeadline returns the deadline selected by the current idle profile.
func (s *StreamLifecycle) IdleDeadline(options StreamOptions) time.Time {
	return options.IdleDeadline(s.idleSince, s.info.Direction, s.used)
}
