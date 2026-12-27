package endpoint

import (
	"errors"
	"net/netip"
	"testing"
)

func TestAcquireUDPSelectsActiveRegistration(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	for _, tc := range []struct {
		kind  TransportType
		cause error
	}{
		{TransportUnspecified, ErrUnsuitableTransport},
		{TransportLoopDatagram, ErrUnsuitableTransport},
		{TransportTCP, ErrUnsuitableTransport},
		{TransportUDP, ErrTransportUnavailable},
		{TransportUDP6, ErrTransportUnavailable},
	} {
		if transport, err := e.AcquireUDP(tc.kind); transport != nil || !errors.Is(err, tc.cause) {
			transport.Release()
			t.Fatalf("AcquireUDP(%v) = %v, %v, want %v", tc.kind, transport, err, tc.cause)
		}
	}

	address := netip.MustParseAddrPort("127.0.0.1:0")
	first := startEndpointUDPTest(t, e, address, UDPOptions{})
	defer first.Release()
	second := startEndpointUDPTest(t, e, address, UDPOptions{})
	defer second.Release()
	acquire := func(expected *Transport) *Transport {
		t.Helper()
		held, err := e.AcquireUDP(TransportUDP)
		if err != nil {
			t.Fatal(err)
		}
		if held.LocalAddr() != expected.LocalAddr() {
			actual := held.LocalAddr()
			held.Release()
			t.Fatalf("selected UDP registration is bound to %v, want %v", actual, expected.LocalAddr())
		}
		return held
	}
	original := acquire(first)
	defer original.Release()
	if err := first.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	acquire(second).Release()
	if err := first.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, hold, err := original.reserveUDPWork(); !errors.Is(err, ErrTransportUnavailable) {
		if err == nil {
			original.state.finishUDPWork(hold)
		}
		t.Fatalf("original acquisition after restart = %v, want unavailable", err)
	}
	acquire(first).Release()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if transport, err := e.AcquireUDP(TransportUDP); transport != nil || !errors.Is(err, ErrEndpointClosed) {
		transport.Release()
		t.Fatalf("AcquireUDP after endpoint close = %v, %v", transport, err)
	}
}
