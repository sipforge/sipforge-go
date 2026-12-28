package transport_test

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/transport"
)

func TestStreamLifecyclePublishesReadinessAfterConnectionAnnouncement(t *testing.T) {
	peer := netip.MustParseAddrPort("[fe80::1%test]:5061")
	life := transport.NewStreamLifecycle(peer, transport.StreamOutbound)
	wantConnecting := transport.StreamInfo{Peer: peer, Direction: transport.StreamOutbound, State: transport.StreamConnecting}
	if got := life.Info(); got != wantConnecting || life.Peer() != peer || life.Direction() != transport.StreamOutbound ||
		life.Phase() != transport.StreamConnecting || life.Err() != nil ||
		life.Ready() || life.TerminalReady() || life.Announcing() || life.OrderlyClosing() {
		t.Fatalf("new connection = %+v, want %+v with inactive publication state", got, wantConnecting)
	}

	life.BeginWithdrawal()
	if !life.Announcing() || life.Ready() || life.Phase() != transport.StreamConnecting {
		t.Fatal("withdrawal announcement admitted work or changed the connecting phase")
	}
	life.EndAnnouncement(false)
	if life.Announcing() || life.Ready() {
		t.Fatal("withdrawal completion published connection readiness")
	}

	life.BeginConnected(time.Unix(100, 0))
	if life.Info().State != transport.StreamConnected || !life.Announcing() || life.Ready() || life.TerminalReady() {
		t.Fatal("successful connection became ready before its announcement finished")
	}
	life.EndAnnouncement(true)
	if life.Announcing() || !life.Ready() || life.TerminalReady() {
		t.Fatal("completed connection announcement failed to publish readiness")
	}
	life.BeginWithdrawal()
	if !life.Announcing() || !life.Ready() {
		t.Fatal("established stream lost readiness during withdrawal")
	}
	life.EndAnnouncement(false)
	if life.Announcing() || !life.Ready() {
		t.Fatal("withdrawal completion changed the established stream's readiness")
	}
}

func TestStreamLifecycleDisconnectDuringConnectionAnnouncement(t *testing.T) {
	peer := netip.MustParseAddrPort("192.0.2.1:5060")
	life := transport.NewStreamLifecycle(peer, transport.StreamInbound)
	life.BeginConnected(time.Unix(100, 0))

	cause := errors.New("peer ended connection")
	life.Disconnect(cause, false)
	want := transport.StreamInfo{Peer: peer, Direction: transport.StreamInbound, State: transport.StreamDisconnected, Err: cause}
	if got := life.Info(); got != want || life.Phase() != transport.StreamDisconnected || life.Err() != cause || //nolint:errorlint // The lifecycle must retain the original disconnect cause.
		life.Ready() || life.TerminalReady() || !life.Announcing() || life.OrderlyClosing() {
		t.Fatalf("disconnect during announcement = %+v, want %+v with the announcement still active", got, want)
	}
	life.EndAnnouncement(true)
	if life.Announcing() || life.Ready() || life.TerminalReady() {
		t.Fatal("late connection announcement changed the terminal publication state")
	}
	life.PublishTerminal()
	if !life.TerminalReady() || life.Ready() || life.Info() != want {
		t.Fatalf("terminal publication changed the disconnect result: %+v", life.Info())
	}
}

func TestStreamLifecycleOrderlyCloseAndAbort(t *testing.T) {
	for _, tc := range []struct {
		name  string
		abort bool
	}{
		{name: "publish orderly close"},
		{name: "abort before terminal publication", abort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			life := transport.NewStreamLifecycle(netip.MustParseAddrPort("192.0.2.1:5061"), transport.StreamInbound)
			life.BeginConnected(time.Unix(100, 0))
			life.EndAnnouncement(true)

			cause := errors.New("local transport closed")
			life.Disconnect(cause, true)
			if life.Phase() != transport.StreamDisconnected || !life.OrderlyClosing() ||
				life.Ready() || life.TerminalReady() || life.Err() != cause { //nolint:errorlint // The orderly close must retain its cause.
				t.Fatal("orderly close did not claim the disconnected state before publication")
			}
			if tc.abort {
				life.AbortOrderlyClose()
				if life.OrderlyClosing() || life.TerminalReady() || life.Err() != cause { //nolint:errorlint // Aborting close must retain the original cause.
					t.Fatal("aborting orderly close changed the terminal cause or published it early")
				}
			}
			life.PublishTerminal()
			if life.OrderlyClosing() || !life.TerminalReady() || life.Ready() || life.Err() != cause { //nolint:errorlint // Terminal publication must retain the original cause.
				t.Fatal("terminal publication failed to complete the disconnect with its original cause")
			}
		})
	}
}

func TestStreamLifecycleIdleDeadlineFollowsDirectionAndActivity(t *testing.T) {
	options := transport.StreamOptions{InitialIdleTimeout: 40 * time.Second, IdleTimeout: 15 * time.Second}
	start := time.Unix(100, 42)
	peer := netip.MustParseAddrPort("192.0.2.1:5060")
	for _, tc := range []struct {
		name      string
		direction transport.StreamDirection
		initial   time.Duration
	}{
		{name: "inbound", direction: transport.StreamInbound, initial: options.InitialIdleTimeout},
		{name: "outbound", direction: transport.StreamOutbound, initial: options.IdleTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			life := transport.NewStreamLifecycle(peer, tc.direction)
			life.BeginConnected(start)
			life.EndAnnouncement(true)
			if got, want := life.IdleDeadline(options), start.Add(tc.initial); !got.Equal(want) {
				t.Fatalf("initial idle deadline = %v, want %v", got, want)
			}
			first := start.Add(3 * time.Second)
			if !life.Activity(first) {
				t.Fatal("first activity did not report the switch to regular idle timing")
			}
			if got, want := life.IdleDeadline(options), first.Add(options.IdleTimeout); !got.Equal(want) {
				t.Fatalf("deadline after first activity = %v, want %v", got, want)
			}
			later := first.Add(5 * time.Second)
			if life.Activity(later) {
				t.Fatal("later activity reported a second transition")
			}
			if got, want := life.IdleDeadline(options), later.Add(options.IdleTimeout); !got.Equal(want) {
				t.Fatalf("deadline after later activity = %v, want %v", got, want)
			}
		})
	}
}
