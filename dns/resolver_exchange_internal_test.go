package dns

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

const exchangeTestWait = 3 * time.Second

func TestResolverExchangeKeepsInFlightProbeAfterFirstReply(t *testing.T) {
	first, second := exchangeTestPeer(t), exchangeTestPeer(t)
	spec := exchangeTestSpec(t, 2*time.Second, first, second)
	results := make(chan QueryResult, 2)
	samples := make(chan netip.AddrPort, 2)
	retries := make(chan int, 4)
	boundaries := make(chan struct{}, 4)
	_, done := startExchangeTest(t, spec, exchangeCallbacks{
		result: func(result QueryResult) { results <- result },
		sample: func(address netip.AddrPort, _ time.Duration) { samples <- address },
		retry:  func(attempt int) { retries <- attempt },
		active: func() bool {
			boundaries <- struct{}{}
			return true
		},
	})
	waitExchangeTest(t, boundaries)
	firstQuery, firstSource := readExchangeTestQuery(t, first, spec.wire)
	secondQuery, secondSource := readExchangeTestQuery(t, second, spec.wire)
	if firstSource.Port() == 0 || secondSource.Port() == 0 {
		t.Fatalf("a connected peer had no source port: %v or %v", firstSource, secondSource)
	}
	sendExchangeTestReply(t, first, firstSource, firstQuery, 0)
	if outcome := waitExchangeTest(t, results); outcome.Err != nil || outcome.Packet == nil {
		t.Fatalf("first peer's result = %+v", outcome)
	}
	if got := waitExchangeTest(t, samples); got != spec.servers[0] {
		t.Fatalf("winner sample = %v, want %v", got, spec.servers[0])
	}
	// Only reply to the second probe once the ordinary result is delivered.
	sendExchangeTestReply(t, second, secondSource, secondQuery, 0)
	if got := waitExchangeTest(t, samples); got != spec.servers[1] {
		t.Fatalf("later sample = %v, want %v", got, spec.servers[1])
	}
	waitExchangeTest(t, done)
	if len(results) != 0 || len(retries) != 0 || len(boundaries) != 0 {
		t.Fatal("winner allowed another result or retry boundary")
	}
}

func TestResolverExchangeSamplesOnlyUsableOutcomes(t *testing.T) {
	for _, test := range []struct {
		name    string
		flags   uint16
		err     error
		samples int
	}{
		{"NXDOMAIN", 3, RCodeNameError, 1},
		{"SERVFAIL", 2, ResponseCode(2), 0},
		{"truncated", FlagTruncated, ErrTruncatedResponse, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := exchangeTestPeer(t)
			spec := exchangeTestSpec(t, time.Second, peer)
			results := make(chan QueryResult, 2)
			samples := make(chan netip.AddrPort, 2)
			_, done := startExchangeTest(t, spec, exchangeCallbacks{
				result: func(result QueryResult) { results <- result },
				sample: func(address netip.AddrPort, _ time.Duration) { samples <- address },
			})
			query, source := readExchangeTestQuery(t, peer, spec.wire)
			sendExchangeTestReply(t, peer, source, query, test.flags)
			outcome := waitExchangeTest(t, results)
			if outcome.Packet == nil || outcome.Packet.Flags != FlagResponse|test.flags || !errors.Is(outcome.Err, test.err) {
				t.Fatalf("associated DNS outcome = %+v, want flags %04x and %v", outcome, FlagResponse|test.flags, test.err)
			}
			waitExchangeTest(t, done)
			if len(samples) != test.samples {
				t.Fatalf("received %d latency samples, want %d", len(samples), test.samples)
			}
		})
	}
}

func TestResolverExchangeStopsAtAbandonedRetryBoundary(t *testing.T) {
	peer := exchangeTestPeer(t)
	spec := exchangeTestSpec(t, 40*time.Millisecond, peer)
	results := make(chan QueryResult, 2)
	boundaries := make(chan struct{}, 4)
	retries := make(chan int, 4)
	activeChecks := 0
	_, done := startExchangeTest(t, spec, exchangeCallbacks{
		result: func(result QueryResult) { results <- result },
		retry:  func(attempt int) { retries <- attempt },
		active: func() bool {
			activeChecks++
			boundaries <- struct{}{}
			return activeChecks == 1
		},
	})
	waitExchangeTest(t, boundaries)
	readExchangeTestQuery(t, peer, spec.wire)
	waitExchangeTest(t, boundaries)
	waitExchangeTest(t, done)
	if len(retries) != 0 || len(results) != 0 || len(boundaries) != 0 {
		t.Fatal("an abandoned exchange retried, reported an outcome or checked a second boundary")
	}
}

func TestResolverExchangeSkipsInitialSendWithoutSubscription(t *testing.T) {
	peer := exchangeTestPeer(t)
	spec := exchangeTestSpec(t, time.Second, peer)
	results := make(chan QueryResult, 2)
	_, done := startExchangeTest(t, spec, exchangeCallbacks{
		result: func(result QueryResult) { results <- result },
		active: func() bool { return false },
	})
	waitExchangeTest(t, done)
	if len(results) != 0 {
		t.Fatal("unneeded exchange delivered an ordinary result")
	}
	if err := peer.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := peer.ReadFromUDPAddrPort(make([]byte, 512)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unneeded exchange sent its initial datagram: %v", err)
	}
}

func TestResolverExchangeCancellationInterruptsActiveRead(t *testing.T) {
	peer := exchangeTestPeer(t)
	spec := exchangeTestSpec(t, time.Minute, peer)
	results := make(chan QueryResult, 2)
	cancel, done := startExchangeTest(t, spec, exchangeCallbacks{
		result: func(result QueryResult) { results <- result },
	})
	readExchangeTestQuery(t, peer, spec.wire)
	cancel()
	waitExchangeTest(t, done)
	if len(results) != 0 {
		t.Fatal("canceled network work delivered an ordinary result")
	}
}

func exchangeTestPeer(t *testing.T) *net.UDPConn {
	t.Helper()
	address := net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0"))
	peer, err := net.ListenUDP("udp4", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

func exchangeTestSpec(t *testing.T, retryDelay time.Duration, peers ...*net.UDPConn) exchangeSpec {
	t.Helper()
	var storage [512]byte
	const name = "probe.example.test"
	n, err := WriteQuery(storage[:], 1851, name, TypeA)
	if err != nil {
		t.Fatal(err)
	}
	servers := make([]netip.AddrPort, 0, len(peers))
	for _, peer := range peers {
		servers = append(servers, peer.LocalAddr().(*net.UDPAddr).AddrPort())
	}
	return exchangeSpec{
		wire: storage[:n], question: Question{Name: name, Type: TypeA, Class: ClassIN},
		servers: servers, retryDelay: retryDelay, transmissions: 2,
	}
}

func startExchangeTest(t *testing.T, spec exchangeSpec, cb exchangeCallbacks) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runExchange(ctx, spec, cb)
	}()
	t.Cleanup(func() {
		cancel()
		waitExchangeTest(t, done)
	})
	return cancel, done
}

func readExchangeTestQuery(t *testing.T, peer *net.UDPConn, want []byte) ([]byte, netip.AddrPort) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(exchangeTestWait)); err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, 512)
	n, source, err := peer.ReadFromUDPAddrPort(wire)
	if err != nil || !bytes.Equal(wire[:n], want) {
		t.Fatalf("UDP query = %x, err = %v, want %x", wire[:n], err, want)
	}
	return wire[:n], source
}

func sendExchangeTestReply(t *testing.T, peer *net.UDPConn, addr netip.AddrPort, wire []byte, flags uint16) {
	t.Helper()
	binary.BigEndian.PutUint16(wire[2:4], FlagResponse|flags)
	if n, err := peer.WriteToUDPAddrPort(wire, addr); n != len(wire) || err != nil {
		t.Fatalf("UDP reply wrote %d of %d bytes: %v", n, len(wire), err)
	}
}

func waitExchangeTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(exchangeTestWait):
		t.Fatal("timed out waiting for exchange progress")
		var zero T
		return zero
	}
}
