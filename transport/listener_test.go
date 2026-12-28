package transport_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestTCPListenerClosePreservesAcceptedStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	endpoint, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Errorf("close endpoint: %v", err)
		}
	})

	type receivedFrame struct {
		method sip.MethodKind
		wire   string
		peer   netip.AddrPort
	}
	received := make(chan receivedFrame, 1)
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name: "transport-listener-test",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			peer, _ := in.Peer()
			// Copy the borrowed frame before leaving the callback.
			select {
			case received <- receivedFrame{in.Message().Method().Kind(), string(in.FrameBytes()), peer}:
			default:
			}
			return true
		},
	}); err != nil {
		t.Fatal(err)
	}

	connected := make(chan struct{}, 1)
	var listener *transport.TCPListener
	listener, err = endpoint.StartTCP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.TCPListenerOptions{
		StateHandler: func(_ *sipforge.Transport, event transport.StateEvent) {
			if event == transport.StateConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	listenAddr := listener.LocalAddr()
	dialer := net.Dialer{}
	peer, err := dialer.DialContext(ctx, "tcp4", listenAddr.String())
	if err != nil {
		t.Fatalf("dial listener: %v", err)
	}
	defer peer.Close()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatalf("wait for inbound transport: %v", ctx.Err())
	}

	closed := make(chan error, 1)
	go func() { closed <- listener.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close listener: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("join listener: %v", ctx.Err())
	}

	unexpected, err := dialer.DialContext(ctx, "tcp4", listenAddr.String())
	if err == nil {
		if err := unexpected.Close(); err != nil {
			t.Errorf("close unexpected connection: %v", err)
		}
		t.Fatal("closed listener accepted another connection")
	}
	var timeout net.Error
	if ctx.Err() != nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("dial closed listener timed out: %v", err)
	}

	const wire = "OPTIONS sip:server@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/TCP 192.0.2.1:5070;branch=z9hG4bK-transport-listener\r\n" +
		"From: <sip:client@example.test>;tag=client\r\n" +
		"To: <sip:server@example.test>\r\n" +
		"Call-ID: transport-listener@example.test\r\n" +
		"CSeq: 1 OPTIONS\r\n" +
		"Content-Length: 0\r\n\r\n"
	deadline, _ := ctx.Deadline()
	if err := peer.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(peer, strings.NewReader(wire)); err != nil {
		t.Fatalf("write through established connection after listener closure: %v", err)
	}
	select {
	case got := <-received:
		want := receivedFrame{sip.MethodOptions, wire, peer.LocalAddr().(*net.TCPAddr).AddrPort()}
		if got != want {
			t.Fatalf("received frame = %+v, want %+v", got, want)
		}
	case <-ctx.Done():
		t.Fatalf("dispatch through established connection after listener closure: %v", ctx.Err())
	}
}
