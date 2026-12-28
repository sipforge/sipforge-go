package endpoint

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestEndpointUDPTransmitHookCannotIntroduceAnInsecureSIPSRoute(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	route := preparationHeader(t, "Route", []byte("<sips:proxy.example.test;lr>"))
	encoded := make(chan struct{}, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "secure-route-selection",
		TransmitRequest: func(out *SendContext) error {
			return out.Message().AppendHeader(route)
		},
		EncodedRequest: func(*SendContext) error {
			encoded <- struct{}{}
			return nil
		},
	})
	out := filledLoopRequest(t, e)
	original := out.Message()
	defer out.Release()
	result, pending, err := transport.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
	requireLoopRejected(t, out, original, result, pending, err, ErrUnsuitableTransport)
	endpointQuiet(t, encoded)
	requireEndpointUDPQuiet(t, peer)
}

func TestRoutePreparationRejectsUDPWhenEmittedFirstRouteRequiresSIPS(t *testing.T) {
	for _, profile := range []struct {
		name, parameter string
		hide            bool
	}{
		{name: "local hide", parameter: ";hide", hide: true},
		{name: "strict promotion"},
	} {
		t.Run(profile.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			out := routeTestRequest(t, e, "sip:target.example.test")
			m := out.Message()
			row, err := sip.NewGenericHeader([]byte("Route"), []byte("<sip:local.example.test"+profile.parameter+">, <sips:proxy.example.test;lr>"))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.AppendHeader(row); err != nil {
				t.Fatal(err)
			}
			original := encodePrepared(t, m)
			options := RequestRouteOptions{EnableHiddenRoutes: profile.hide, Transport: tr}
			if target, err := out.PrepareRequestRoute(options); !errors.Is(err, ErrUnsuitableTransport) {
				t.Fatalf("UDP preparation = %+v, %v", target, err)
			}
			if after := encodePrepared(t, m); !bytes.Equal(after, original) {
				t.Fatalf("rejected preparation changed wire from %q to %q", original, after)
			}

			options.Transport = nil
			target, err := out.PrepareRequestRoute(options)
			if err != nil || target.Host != "local.example.test" || !target.RequireSecure || target.Transport.Type != TransportTLS {
				t.Fatalf("TLS-preferred preparation = %+v, %v", target, err)
			}
			result, pending, sendErr := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
			requireLoopRejected(t, out, m, result, pending, sendErr, ErrUnsuitableTransport)
		})
	}
}

func TestRouteStrictPreparationKeepsSecurityOfNewLogicalFirstRoute(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	out := routeTestRequest(t, e, "sip:target.example.test")
	m := out.Message()
	headers := []sip.Header{
		preparationHeader(t, "X-Before", []byte("marker")),
		preparationHeader(t, "Route", []byte("<sips:previous.example.test;hide>")),
		preparationHeader(t, "Route", []byte("<sip:visible.example.test;lr>")),
	}
	for _, row := range headers {
		if err := m.AppendHeader(row); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := out.PrepareRequestRoute(RequestRouteOptions{EnableHiddenRoutes: true}); err != nil {
		t.Fatal(err)
	}
	pos, _, found := m.FindHeaderByName([]byte("X-Before"), nil, 0)
	if !found {
		t.Fatal("missing row before the hidden Route")
	}
	if err := m.ReplaceHeader(pos, preparationHeader(t, "Route", []byte("<sip:strict.example.test>"))); err != nil {
		t.Fatal(err)
	}
	original := encodePrepared(t, m)
	if m.RequiresSecureRoute() {
		t.Fatal("current visible and logical routes already require TLS")
	}
	if target, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: tr}); !errors.Is(err, ErrUnsuitableTransport) {
		t.Fatalf("strict UDP preparation = %+v, %v", target, err)
	}
	if after := encodePrepared(t, m); !bytes.Equal(after, original) {
		t.Fatalf("rejected release of first logical Route changed wire from %q to %q", original, after)
	}
	target, err := out.PrepareRequestRoute(RequestRouteOptions{})
	if err != nil || !target.RequireSecure || target.Transport.Type != TransportTLS || !m.RequiresSecureRoute() {
		t.Fatalf("strict preparation = %+v, %v; prepared message secure %t", target, err, m.RequiresSecureRoute())
	}
}

func TestRoutePreparationUsesEffectiveMappedSocketFamily(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	ipv4 := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	ipv6 := startEndpointUDPTest(t, e, netip.MustParseAddrPort("[::1]:0"), UDPOptions{})
	out := routeTestRequest(t, e, "sip:[::ffff:192.0.2.1];transport=udp")
	inspected, err := out.InspectRequestRoute(RequestRouteOptions{})
	if err != nil || inspected.Transport != TransportUDP6.Info() {
		t.Fatalf("mapped URI inspection = %+v, %v", inspected, err)
	}
	if got, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: ipv4}); err != nil || got.Transport != TransportUDP.Info() {
		t.Fatalf("mapped URI with UDP4 = %+v, %v", got, err)
	}
	if got, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: ipv6}); !errors.Is(err, ErrUnsuitableTransport) {
		t.Fatalf("mapped URI on UDP6 = %+v, %v", got, err)
	}
}

func TestRoutePreparationKeepsMulticastTTLOnUDP(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	udp := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	listener := tcpEndpointRawListener(t, "tcp4", udpEndpointTestBind)
	defer listener.Close()
	if _, err := e.StartTCP(udpEndpointTestBind, TCPListenerOptions{}); err != nil {
		t.Fatal(err)
	}
	tcp, err := e.AcquireTCP(listener.Addr().(*net.TCPAddr).AddrPort(), TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Release()

	const multicast = "sip:relay.example.test;maddr=239.1.2.3;ttl=0"
	t.Run("direct", func(t *testing.T) {
		out := routeTestRequest(t, e, multicast)
		if got, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: tcp}); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("TTL with TCP = %+v, %v", got, err)
		}
		if got, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: udp}); err != nil || got.Transport != TransportUDP.Info() {
			t.Fatalf("TTL with UDP = %+v, %v", got, err)
		}
	})
	t.Run("strict and repeated", func(t *testing.T) {
		out := routeTestRequest(t, e, "sip:target.example.test", "<"+multicast+">")
		options := RequestRouteOptions{Transport: tcp}
		if got, err := out.PrepareRequestRoute(options); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("strict TTL with TCP = %+v, %v", got, err)
		}
		requireRequestRouteShape(t, out.Message(), "sip:target.example.test", "<"+multicast+">")
		if got, err := out.PrepareRequestRoute(RequestRouteOptions{Transport: udp}); err != nil || got.Host != "239.1.2.3" {
			t.Fatalf("strict TTL with UDP = %+v, %v", got, err)
		}
		if got, err := out.PrepareRequestRoute(options); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("repeated strict TTL with TCP = %+v, %v", got, err)
		}
		requireRequestRouteShape(t, out.Message(), multicast, "<sip:target.example.test>")
	})
}
