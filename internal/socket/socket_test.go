package socket_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
)

const socketTestTimeout = 3 * time.Second

func udpPort(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func listenUDP(t *testing.T, network string, addr netip.AddrPort) *net.UDPConn {
	t.Helper()
	c, err := socket.ListenUDP(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	return c
}

func writeDatagram(t *testing.T, c *net.UDPConn, payload []byte, peer netip.AddrPort) {
	t.Helper()
	n, err := socket.WriteDatagram(c, payload, peer)
	if err != nil || n != len(payload) {
		t.Fatalf("WriteDatagram = %d, %v; want %d", n, err, len(payload))
	}
}

func expectDatagram(t *testing.T, c *net.UDPConn, storage []byte, limit int, wantPayload []byte, peer netip.AddrPort) {
	t.Helper()
	wantCount := min(limit, len(wantPayload))
	got, err := socket.ReadDatagram(c, storage, limit)
	if err != nil || got.Count != wantCount || got.Size != len(wantPayload) ||
		got.Peer != peer || got.Truncated() != (wantCount < len(wantPayload)) {
		t.Fatalf("ReadDatagram = %+v, %v; want count %d size %d peer %s", got, err, wantCount, len(wantPayload), peer)
	}
	if !bytes.Equal(storage[:got.Count], wantPayload[:wantCount]) {
		t.Fatalf("read payload %q, want %q", storage[:got.Count], wantPayload[:wantCount])
	}
}

func expectSocketTimeout(t *testing.T, err error) {
	t.Helper()
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("socket error = %v; want a deadline timeout", err)
	}
}

func TestUDPBindExclusiveAndReopen(t *testing.T) {
	request := netip.MustParseAddrPort("127.0.0.1:0")
	initial := listenUDP(t, "udp4", request)
	actual := udpPort(initial)
	if actual.Addr() != request.Addr() || actual.Port() == 0 {
		t.Fatalf("bound UDP endpoint = %s; want loopback and a selected port", actual)
	}
	if conflict, err := socket.ListenUDP("udp4", actual); conflict != nil || err == nil {
		if conflict != nil {
			_ = conflict.Close()
		}
		t.Fatalf("conflicting bind = %v, %v", conflict, err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := listenUDP(t, "udp4", actual)
	if udpPort(reopened) != actual {
		t.Fatalf("reopened endpoint = %s; want %s", udpPort(reopened), actual)
	}
	for _, req := range []struct {
		network string
		addr    netip.AddrPort
	}{
		{"tcp4", request},
		{"udp4", netip.AddrPort{}},
		{"udp4", netip.MustParseAddrPort("[::1]:0")},
		{"udp4", netip.MustParseAddrPort("[::]:0")},
		{"udp6", request},
		{"udp6", netip.MustParseAddrPort("0.0.0.0:0")},
		{"udp6", netip.MustParseAddrPort("[::ffff:127.0.0.1]:0")},
	} {
		c, err := socket.ListenUDP(req.network, req.addr)
		if c != nil || err == nil {
			if c != nil {
				_ = c.Close()
			}
			t.Errorf("ListenUDP(%q, %s) = %v, %v; want no handle", req.network, req.addr, c, err)
		}
	}
}

func TestUDPDatagramTruncationExactFitAndEmptyPackets(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	receiver := listenUDP(t, "udp4", loopback)
	sender := listenUDP(t, "udp4", loopback)
	peer, destination := udpPort(sender), udpPort(receiver)
	if peer == destination {
		t.Fatal("sender and receiver unexpectedly share a bound endpoint")
	}
	const guard = 0xb7
	backing := bytes.Repeat([]byte{guard}, socket.DatagramBufferSize+2)
	// Extra capacity is deliberate. Neither neighboring byte belongs to the socket's receive storage.
	storage := backing[1:]
	for _, tt := range []struct {
		name, payload string
		limit         int
	}{
		{"exact fit", "A\x00B", 3},
		{"truncated", "first suffix", 5},
		{"next unrelated packet", "NEXT", 16},
		{"empty packet", "", 4},
		{"nonempty packet at zero limit", "discarded", 0},
		{"empty packet at zero limit", "", 0},
		{"post-zero subsequent packet at maximum valid limit", "last", socket.MaxDatagramPayload},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := []byte(tt.payload)
			writeDatagram(t, sender, payload, destination)
			expectDatagram(t, receiver, storage, tt.limit, payload, peer)
			if backing[0] != guard || backing[len(backing)-1] != guard {
				t.Fatal("receive changed bytes outside its fixed-size staging buffer")
			}
		})
	}
	if err := receiver.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := socket.ReadDatagram(receiver, storage, 16)
	expectSocketTimeout(t, err)
	if got != (socket.Datagram{}) {
		t.Fatalf("empty receive queue returned packet metadata %+v", got)
	}
}

func TestUDPRejectsReceiveArgumentsBeforeDequeuing(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	receiver := listenUDP(t, "udp4", loopback)
	sender := listenUDP(t, "udp4", loopback)
	data := []byte("queued")
	const guard = 0x91
	storage := bytes.Repeat([]byte{guard}, socket.DatagramBufferSize)
	writeDatagram(t, sender, data, udpPort(receiver))
	for _, tt := range []struct {
		storage []byte
		limit   int
	}{
		{storage[:len(storage)-1], 12},
		{storage, -1},
		{storage, socket.MaxDatagramPayload + 1},
		{storage, socket.DatagramBufferSize},
	} {
		got, err := socket.ReadDatagram(receiver, tt.storage, tt.limit)
		if err == nil || got != (socket.Datagram{}) {
			t.Fatalf("invalid buffer length %d limit %d returned %+v, %v", len(tt.storage), tt.limit, got, err)
		}
	}
	if !bytes.Equal(storage, bytes.Repeat([]byte{guard}, len(storage))) {
		t.Fatal("rejected receive mutated storage")
	}
	expectDatagram(t, receiver, storage, len(data), data, udpPort(sender))
}

func unavailableSocketFamily(err error) bool {
	return errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT) ||
		errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.ENOPROTOOPT)
}

func TestUDPPeerPreservesIPv6AndMappedIdentity(t *testing.T) {
	t.Run("native IPv6", func(t *testing.T) {
		loopback := netip.MustParseAddrPort("[::1]:0")
		probe, err := net.ListenUDP("udp6", net.UDPAddrFromAddrPort(loopback))
		if unavailableSocketFamily(err) {
			t.Skipf("net.ListenUDP udp6 loopback unavailable: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := probe.Close(); err != nil {
			t.Fatal(err)
		}
		receiver := listenUDP(t, "udp6", loopback)
		sender := listenUDP(t, "udp6", loopback)
		peer, destination := udpPort(sender), udpPort(receiver)
		if peer.Addr() != loopback.Addr() || destination.Addr() != loopback.Addr() || peer.Port() == 0 || destination.Port() == 0 {
			t.Fatalf("unexpected IPv6 endpoints: sender %s receiver %s", peer, destination)
		}
		data := []byte("IPv6")
		writeDatagram(t, sender, data, destination)
		expectDatagram(t, receiver, make([]byte, socket.DatagramBufferSize), len(data), data, peer)
	})
	t.Run("mapped dual-stack", func(t *testing.T) {
		wildcard := netip.MustParseAddrPort("[::]:0")
		loopback := netip.MustParseAddrPort("127.0.0.1:0")
		sender := listenUDP(t, "udp4", loopback)

		// Check the Go socket profile independently. Operating systems may expose a
		// native IPv4 endpoint instead of the IPv4-mapped representation.
		probe, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(wildcard))
		if unavailableSocketFamily(err) {
			t.Skipf("net.ListenUDP dual-stack unavailable: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer probe.Close()
		if err := probe.SetReadDeadline(time.Now().Add(socketTestTimeout)); err != nil {
			t.Fatal(err)
		}
		data := []byte("mapped")
		probeDestination := netip.AddrPortFrom(loopback.Addr(), udpPort(probe).Port())
		if n, err := sender.WriteToUDPAddrPort(data, probeDestination); err != nil || n != len(data) {
			t.Fatalf("dual-stack capability probe write = %d, %v", n, err)
		}
		probeBuffer := make([]byte, 32)
		n, actual, err := probe.ReadFromUDPAddrPort(probeBuffer)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Skipf("standard Go wildcard UDP receiver did not receive a dual-stack loopback packet: %v", err)
		}
		if err != nil || n != len(data) || !bytes.Equal(probeBuffer[:n], data) {
			t.Fatalf("dual-stack capability probe receive = %d, %s, %v", n, actual, err)
		}
		if !actual.Addr().Is4In6() {
			t.Skipf("standard Go UDP receiver does not expose a mapped IPv4 endpoint: %s", actual)
		}
		if actual.Port() != udpPort(sender).Port() || actual.Addr().Unmap() != loopback.Addr() {
			t.Fatalf("unexpected mapped peer from reference receive: %s", actual)
		}
		receiver := listenUDP(t, "udp", wildcard)
		destination := netip.AddrPortFrom(loopback.Addr(), udpPort(receiver).Port())
		writeDatagram(t, sender, data, destination)
		expectDatagram(t, receiver, make([]byte, socket.DatagramBufferSize), len(data), data, actual)
	})
}

func TestUDPBoundMappedIPv4UsesIPv4Socket(t *testing.T) {
	mapped := netip.MustParseAddrPort("[::ffff:127.0.0.1]:0")
	c := listenUDP(t, "udp4", mapped)
	addr := udpPort(c)
	if addr.Addr() != mapped.Addr().Unmap() || addr.Port() == 0 {
		t.Fatalf("mapped IPv4 bind produced %s; want native IPv4 socket with a selected port", addr)
	}

	sender := listenUDP(t, "udp4", netip.MustParseAddrPort("127.0.0.1:0"))
	payload := []byte("native socket")
	writeDatagram(t, sender, payload, addr)
	expectDatagram(t, c, make([]byte, socket.DatagramBufferSize), len(payload), payload, udpPort(sender))
}

func TestUDPRejectsOversizeSendWithoutDequeuingAnything(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	receiver := listenUDP(t, "udp4", loopback)
	sender := listenUDP(t, "udp4", loopback)
	oversize := make([]byte, socket.MaxDatagramPayload+1)
	n, err := socket.WriteDatagram(sender, oversize, udpPort(receiver))
	if err == nil || n != 0 {
		t.Fatalf("oversized WriteDatagram = %d, %v; want a rejection", n, err)
	}
	writeDatagram(t, sender, []byte("valid"), udpPort(receiver))
	expectDatagram(t, receiver, make([]byte, socket.DatagramBufferSize), 5, []byte("valid"), udpPort(sender))
}

func TestUDPDeadlineClearAndCloseInterruptRead(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	receiver := listenUDP(t, "udp4", loopback)
	sender := listenUDP(t, "udp4", loopback)
	storage := make([]byte, socket.DatagramBufferSize)
	if err := receiver.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := socket.ReadDatagram(receiver, storage, 16)
	expectSocketTimeout(t, err)
	if got != (socket.Datagram{}) {
		t.Fatalf("timed-out packet has metadata %+v", got)
	}
	if err := receiver.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := receiver.SetReadDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	writeDatagram(t, sender, []byte("resumed"), udpPort(receiver))
	expectDatagram(t, receiver, storage, 16, []byte("resumed"), udpPort(sender))
	if err := receiver.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	type result struct {
		packet socket.Datagram
		err    error
	}
	started := make(chan struct{})
	done := make(chan result, 1)
	go func() {
		close(started)
		packet, err := socket.ReadDatagram(receiver, storage, 16)
		done <- result{packet: packet, err: err}
	}()
	waitStarted(t, started)
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if !errors.Is(got.err, net.ErrClosed) || got.packet != (socket.Datagram{}) {
			t.Fatalf("receive after close = %+v, %v", got.packet, got.err)
		}
	case <-time.After(socketTestTimeout):
		t.Fatal("close did not interrupt UDP receive")
	}
}

func waitStarted(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(socketTestTimeout):
		t.Fatal("socket operation did not start")
	}
}

func tcpListenerPort(l *net.TCPListener) netip.AddrPort {
	return l.Addr().(*net.TCPAddr).AddrPort()
}

func tcpLocalPort(c *net.TCPConn) netip.AddrPort {
	return c.LocalAddr().(*net.TCPAddr).AddrPort()
}

func tcpRemotePort(c *net.TCPConn) netip.AddrPort {
	return c.RemoteAddr().(*net.TCPAddr).AddrPort()
}

func listenTCP(t *testing.T, addr netip.AddrPort) *net.TCPListener {
	t.Helper()
	l, err := socket.ListenTCP(true, "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if err := l.SetDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	return l
}

func dialTCP(t *testing.T, remote, local netip.AddrPort) *net.TCPConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), socketTestTimeout)
	defer cancel()
	c, err := socket.DialTCP(ctx, true, "tcp4", remote, local)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	return c
}

func acceptTCP(t *testing.T, l *net.TCPListener) *net.TCPConn {
	t.Helper()
	c, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	return c
}

func writeTCP(t *testing.T, c *net.TCPConn, payload string) {
	t.Helper()
	if n, err := io.WriteString(c, payload); err != nil || n != len(payload) {
		t.Fatalf("TCP write = %d, %v; want %d", n, err, len(payload))
	}
}

func expectTCPStreamPrefixAndSuffix(t *testing.T, c *net.TCPConn, payload string) {
	t.Helper()
	dst := []byte{0xab, 0xab, 0xab, 0xab}
	n, err := c.Read(dst[1:3:3])
	if err != nil || n < 1 || n > 2 || string(dst[1:1+n]) != payload[:n] || dst[0] != 0xab || dst[3] != 0xab {
		t.Fatalf("bounded stream prefix = %d, %v, payload %q; want first 1 or 2 bytes of %q", n, err, dst, payload)
	}
	suffix := make([]byte, len(payload)-n)
	if n, err := io.ReadFull(c, suffix); err != nil || n != len(suffix) || string(suffix) != payload[len(payload)-len(suffix):] {
		t.Fatalf("stream suffix = %q with count %d, %v", suffix, n, err)
	}
}

func TestTCPDistinctAcceptsAndIndependentConnections(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	listener := listenTCP(t, netip.MustParseAddrPort("[::ffff:127.0.0.1]:0"))
	serverAddress := tcpListenerPort(listener)
	if serverAddress.Addr() != loopback.Addr() || serverAddress.Port() == 0 {
		t.Fatalf("listener endpoint = %s; want native IPv4 loopback with a selected port", serverAddress)
	}
	clients := []*net.TCPConn{
		dialTCP(t, serverAddress, loopback),
		dialTCP(t, netip.AddrPortFrom(netip.MustParseAddr("::ffff:127.0.0.1"), serverAddress.Port()), netip.AddrPort{}),
	}
	if first, second := tcpLocalPort(clients[0]), tcpLocalPort(clients[1]); first == second || first.Port() == 0 || second.Port() == 0 {
		t.Fatalf("two client local endpoints = %s and %s", first, second)
	}
	servers := make(map[netip.AddrPort]*net.TCPConn, len(clients))
	for range clients {
		c := acceptTCP(t, listener)
		peer := tcpRemotePort(c)
		if servers[peer] != nil || tcpLocalPort(c) != serverAddress {
			t.Fatalf("accepted non-distinct connection or wrong local address: %s to %s", tcpLocalPort(c), peer)
		}
		servers[peer] = c
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	for i, client := range clients {
		server := servers[tcpLocalPort(client)]
		if server == nil || tcpRemotePort(client) != tcpLocalPort(server) || tcpRemotePort(server) != tcpLocalPort(client) {
			t.Fatalf("client %d endpoint relation broken: client %s -> %s, server %v", i, tcpLocalPort(client), tcpRemotePort(client), server)
		}

		// Two writes are a stream of four ordered bytes regardless of receive boundaries.
		writeTCP(t, client, "A\x00")
		writeTCP(t, client, "BC")
		expectTCPStreamPrefixAndSuffix(t, server, "A\x00BC")
		writeTCP(t, server, "reply")
		reply := make([]byte, 5)
		if _, err := io.ReadFull(client, reply); err != nil || string(reply) != "reply" {
			t.Fatalf("client %d could not receive after listener closed: %q, %v", i, reply, err)
		}
		if err := client.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		var scratch [1]byte
		if n, err := server.Read(scratch[:]); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("client %d half-close read = %d, %v; want EOF", i, n, err)
		}
		// Closing the first pair before exercising the next confirms distinct ownership.
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTCPDisabledAndCanceledDialAcquireNoSocket(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	listener := listenTCP(t, loopback)
	remote := tcpListenerPort(listener)
	if l, err := socket.ListenTCP(false, "tcp4", loopback); l != nil || !errors.Is(err, socket.ErrTCPDisabled) {
		if l != nil {
			_ = l.Close()
		}
		t.Fatalf("disabled ListenTCP = %v, %v", l, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), socketTestTimeout)
	defer cancel()
	if c, err := socket.DialTCP(ctx, false, "tcp4", remote, netip.AddrPort{}); c != nil || !errors.Is(err, socket.ErrTCPDisabled) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("disabled DialTCP = %v, %v", c, err)
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if c, err := socket.DialTCP(canceled, true, "tcp4", remote, netip.AddrPort{}); c != nil || !errors.Is(err, context.Canceled) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("precanceled DialTCP = %v, %v", c, err)
	}
	// Give the listener a chance to observe any connection an erroneous
	// disabled or pre-canceled dial left queued.
	if err := listener.SetDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	c, err := listener.AcceptTCP()
	if c != nil {
		_ = c.Close()
		t.Fatal("disabled or canceled dial reached listener")
	}
	expectSocketTimeout(t, err)
}

func TestTCPRejectsWrongFamilyBeforeBindingOrDialing(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	mapped := netip.MustParseAddrPort("[::ffff:127.0.0.1]:0")
	ipv6 := netip.MustParseAddrPort("[::1]:0")
	wild4 := netip.MustParseAddrPort("0.0.0.0:0")
	wild6 := netip.MustParseAddrPort("[::]:0")
	for _, tt := range []struct {
		network string
		local   netip.AddrPort
	}{
		{"udp4", loopback},
		{"tcp4", ipv6},
		{"tcp4", wild6},
		{"tcp6", loopback},
		{"tcp6", wild4},
		{"tcp6", mapped},
	} {
		l, err := socket.ListenTCP(true, tt.network, tt.local)
		if l != nil || err == nil {
			if l != nil {
				_ = l.Close()
			}
			t.Errorf("ListenTCP(%q, %s) = %v, %v; want no listener", tt.network, tt.local, l, err)
		}
	}
	listener := listenTCP(t, loopback)
	remote := tcpListenerPort(listener)
	ctx, cancel := context.WithTimeout(context.Background(), socketTestTimeout)
	defer cancel()
	for _, tt := range []struct {
		network       string
		remote, local netip.AddrPort
	}{
		{"tcp6", remote, netip.AddrPort{}},
		{"tcp4", remote, wild6},
		{"tcp4", remote, ipv6},
		{"udp4", remote, netip.AddrPort{}},
	} {
		c, err := socket.DialTCP(ctx, true, tt.network, tt.remote, tt.local)
		if c != nil || err == nil {
			if c != nil {
				_ = c.Close()
			}
			t.Errorf("DialTCP(%q, %s, %s) = %v, %v; want no connection", tt.network, tt.remote, tt.local, c, err)
		}
	}
}

func TestTCPDeadlineClearAndCloseInterruptSocketOperations(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	listener := listenTCP(t, loopback)
	if err := listener.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	c, err := listener.AcceptTCP()
	if c != nil {
		_ = c.Close()
		t.Fatal("timed-out accept returned a connection")
	}
	expectSocketTimeout(t, err)
	if err := listener.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := listener.SetDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	client := dialTCP(t, tcpListenerPort(listener), netip.MustParseAddrPort("[::ffff:127.0.0.1]:0"))
	server := acceptTCP(t, listener)
	if tcpLocalPort(client).Addr() != loopback.Addr() || tcpRemotePort(server) != tcpLocalPort(client) {
		t.Fatal("accept after deadline clear lost the mapped local bind or peer")
	}

	if err := server.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	input := make([]byte, len("data"))
	if n, err := server.Read(input); n != 0 {
		t.Fatalf("timed-out TCP read returned %d bytes", n)
	} else {
		expectSocketTimeout(t, err)
	}
	if err := server.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := server.SetReadDeadline(time.Now().Add(socketTestTimeout)); err != nil {
		t.Fatal(err)
	}
	writeTCP(t, client, "data")
	if n, err := io.ReadFull(server, input); n != len(input) || err != nil || string(input) != "data" {
		t.Fatalf("TCP did not resume after deadline clear: %q, %d, %v", input, n, err)
	}

	if err := server.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := listener.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	type receiveResult struct {
		n   int
		err error
	}
	type acceptResult struct {
		c   *net.TCPConn
		err error
	}
	readStarted, acceptStarted := make(chan struct{}), make(chan struct{})
	readDone := make(chan receiveResult, 1)
	acceptDone := make(chan acceptResult, 1)
	go func() {
		close(readStarted)
		n, err := server.Read(input)
		readDone <- receiveResult{n: n, err: err}
	}()
	go func() {
		close(acceptStarted)
		c, err := listener.AcceptTCP()
		acceptDone <- acceptResult{c: c, err: err}
	}()
	waitStarted(t, readStarted)
	waitStarted(t, acceptStarted)
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-readDone:
		if got.n != 0 || !errors.Is(got.err, net.ErrClosed) {
			t.Fatalf("read after close = %d, %v", got.n, got.err)
		}
	case <-time.After(socketTestTimeout):
		t.Fatal("close did not interrupt TCP read")
	}
	select {
	case got := <-acceptDone:
		if got.c != nil || !errors.Is(got.err, net.ErrClosed) {
			if got.c != nil {
				_ = got.c.Close()
			}
			t.Fatalf("accept after close = %v, %v", got.c, got.err)
		}
	case <-time.After(socketTestTimeout):
		t.Fatal("close did not interrupt TCP accept")
	}
}
