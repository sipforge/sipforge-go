package transport_test

import (
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/transport"
)

func TestUDPRestartPreparationRetainsPublication(t *testing.T) {
	retained := listenPolicyUDP(t)
	local := policySocketAddress(retained)
	published := transport.PublishedAddress{Host: "edge.example.test", Port: 5097}
	plan, err := transport.PlanUDPRestart(transport.UDPRestartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := plan.Prepare(transport.AddressFamilyIPv4, retained, published)
	if err != nil {
		t.Fatal(err)
	}
	if !prepared.ReusesSocket() || prepared.Socket != retained || prepared.Local != local || prepared.Published != published {
		t.Fatalf("retained preparation = %+v, want the retained socket at %v and publication %+v", prepared, local, published)
	}
	refused := errors.New("registration refused")
	if err := prepared.Abort(refused); !errors.Is(err, refused) {
		t.Fatalf("abort = %v, want %v", err, refused)
	}
	checkPolicyUDPUsable(t, retained)
}

func TestUDPRestartPreparationSnapshotsReplacementPublication(t *testing.T) {
	retained := listenPolicyUDP(t)
	replacement := listenPolicyUDP(t)
	local := policySocketAddress(replacement)
	published := transport.PublishedAddress{Host: "replacement.example.test"}
	plan, err := transport.PlanUDPRestart(transport.UDPRestartOptions{Socket: replacement, Published: &published})
	if err != nil {
		t.Fatal(err)
	}
	published = transport.PublishedAddress{Host: "changed.example.test", Port: 5077}
	prepared, err := plan.Prepare(transport.AddressFamilyIPv4, retained, transport.PublishedAddress{Host: "old.example.test", Port: 5089})
	if err != nil {
		t.Fatal(err)
	}
	want := transport.PublishedAddress{Host: "replacement.example.test", Port: local.Port()}
	if prepared.ReusesSocket() || prepared.Socket != replacement || prepared.Local != local || prepared.Published != want {
		t.Fatalf("supplied preparation = %+v, want replacement at %v and publication %+v", prepared, local, want)
	}
	if err := prepared.Abort(nil); err != nil {
		t.Fatalf("abort supplied socket = %v", err)
	}
	checkPolicyUDPUsable(t, retained)
	checkPolicyUDPUsable(t, replacement)
}

func TestUDPRestartPreparationAbortClosesFreshSocket(t *testing.T) {
	retained := listenPolicyUDP(t)
	bind := netip.MustParseAddrPort("127.0.0.1:0")
	plan, err := transport.PlanUDPRestart(transport.UDPRestartOptions{Local: bind})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := plan.Prepare(transport.AddressFamilyIPv4, retained, transport.PublishedAddress{Host: "old.example.test", Port: 5089})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prepared.Socket.Close() })
	local := prepared.Local
	want := transport.PublishedAddress{Host: bind.Addr().String(), Port: local.Port()}
	if prepared.ReusesSocket() || prepared.Socket == retained || local.Addr() != bind.Addr() || local.Port() == 0 || prepared.Published != want {
		t.Fatalf("fresh preparation = %+v, want fresh socket on %v and publication %+v", prepared, bind.Addr(), want)
	}
	refused := errors.New("registration refused")
	if err := prepared.Abort(refused); !errors.Is(err, refused) {
		t.Fatalf("abort = %v, want %v", err, refused)
	}
	peer := listenPolicyUDP(t)
	if _, err := prepared.Socket.WriteToUDPAddrPort([]byte("retired"), policySocketAddress(peer)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write after abort = %v, want %v", err, net.ErrClosed)
	}
	checkPolicyUDPUsable(t, retained)
}

func TestUDPRestartPreparationRejectsWrongFamilyWithoutTakingSocket(t *testing.T) {
	retained := listenPolicyUDP(t)
	replacement := listenPolicyUDP(t)
	plan, err := transport.PlanUDPRestart(transport.UDPRestartOptions{Socket: replacement})
	if err != nil {
		t.Fatal(err)
	}
	if prepared, err := plan.Prepare(transport.AddressFamilyIPv6, retained, transport.PublishedAddress{}); err == nil || prepared.Socket != nil {
		t.Fatalf("wrong-family preparation = %+v, %v, want rejection without a candidate", prepared, err)
	}
	checkPolicyUDPUsable(t, retained)
	checkPolicyUDPUsable(t, replacement)
}

func TestStreamOptionsDefaultsAndIdlePolicy(t *testing.T) {
	options, err := (transport.StreamOptions{}).Normalize()
	if err != nil {
		t.Fatal(err)
	}
	want := transport.StreamOptions{
		ConnectTimeout:     10 * time.Second,
		InitialIdleTimeout: 30 * time.Second,
		IdleTimeout:        time.Minute,
		FrameTimeout:       30 * time.Second,
		WriteTimeout:       10 * time.Second,
	}
	if options != want {
		t.Fatalf("default stream options = %+v, want %+v", options, want)
	}
	since := time.Unix(1, 0)
	for _, tt := range []struct {
		name      string
		direction transport.StreamDirection
		used      bool
		want      time.Duration
	}{
		{name: "initial inbound", direction: transport.StreamInbound, want: 30 * time.Second},
		{name: "used inbound", direction: transport.StreamInbound, used: true, want: time.Minute},
		{name: "outbound", direction: transport.StreamOutbound, want: time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := options.IdleDeadline(since, tt.direction, tt.used); !got.Equal(since.Add(tt.want)) {
				t.Fatalf("idle interval = %v, want %v", got.Sub(since), tt.want)
			}
		})
	}
}

func listenPolicyUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	local := netip.MustParseAddrPort("127.0.0.1:0")
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(local))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	return socket
}

func policySocketAddress(socket *net.UDPConn) netip.AddrPort {
	return socket.LocalAddr().(*net.UDPAddr).AddrPort()
}

func checkPolicyUDPUsable(t *testing.T, socket *net.UDPConn) {
	t.Helper()
	peer := listenPolicyUDP(t)
	deadline := time.Now().Add(2 * time.Second)
	if err := socket.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	const payload = "UDP ownership probe"
	if n, err := socket.WriteToUDPAddrPort([]byte(payload), policySocketAddress(peer)); n != len(payload) || err != nil {
		t.Fatalf("write using preserved socket = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	var data [64]byte
	n, source, err := peer.ReadFromUDPAddrPort(data[:])
	if err != nil {
		t.Fatal(err)
	}
	wantSource := policySocketAddress(socket)
	if string(data[:n]) != payload || source.Port() != wantSource.Port() || source.Addr().Unmap() != wantSource.Addr().Unmap() {
		t.Fatalf("received %q from %v, want %q from %v", data[:n], source, payload, wantSource)
	}
}
