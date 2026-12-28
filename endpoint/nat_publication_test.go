package endpoint

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

type natPublicationTestFamily struct {
	name        string
	network     string
	bind        netip.AddrPort
	family      AddressFamily
	initial     PublishedAddress
	replacement PublishedAddress
	contact     string
	observation netip.Addr
}

func natPublicationTestFamilies() []natPublicationTestFamily {
	return []natPublicationTestFamily{
		{
			name: "IPv4", network: "udp4", bind: udpEndpointTestBind, family: AddressFamilyIPv4,
			initial:     PublishedAddress{Host: "198.51.100.40", Port: 5081},
			replacement: PublishedAddress{Host: "198.51.100.41", Port: 5082},
			contact:     "sip:device@203.0.113.91:5097",
			observation: netip.MustParseAddr("192.0.2.99"),
		},
		{
			name: "IPv6", network: "udp6", bind: netip.MustParseAddrPort("[::1]:0"), family: AddressFamilyIPv6,
			initial:     PublishedAddress{Host: "2001:db8:10::40", Port: 5081},
			replacement: PublishedAddress{Host: "2001:db8:10::41", Port: 5082},
			contact:     "sip:device@[2001:db8:20::91]:5097",
			observation: netip.MustParseAddr("2001:db8:30::99"),
		},
	}
}

func attachNATPublicationTestSocket(t *testing.T, e *Endpoint, f natPublicationTestFamily) (*net.UDPConn, *Transport, netip.AddrPort) {
	t.Helper()
	raw, err := net.ListenUDP(f.network, net.UDPAddrFromAddrPort(f.bind))
	if err != nil {
		if f.network == "udp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT)) {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if addr := raw.RemoteAddr(); addr != nil {
		_ = raw.Close()
		t.Fatalf("caller socket was connected to %v", addr)
	}
	bound := udpEndpointTestAddr(raw)
	transport, err := e.AttachUDP(raw, UDPOptions{Family: f.family, Published: f.initial})
	if err != nil {
		_ = raw.Close()
		t.Fatalf("attach caller's bound UDP socket: %v", err)
	}
	if transport.LocalAddr() != bound || transport.PublishedAddr() != f.initial {
		t.Fatalf("attached local = %v, published = %+v, want %v and %+v",
			transport.LocalAddr(), transport.PublishedAddr(), bound, f.initial)
	}
	return raw, transport, bound
}

func TestNATPublicationSymmetricResponseUsesActualSourceAndBoundSocket(t *testing.T) {
	for _, family := range natPublicationTestFamilies() {
		t.Run(family.name, func(t *testing.T) {
			e, received := nonInviteServerTestEndpoint(t, TransactionTimers{T1: 150 * time.Millisecond})
			_, tr, bound := attachNATPublicationTestSocket(t, e, family)
			peer := udpEndpointTestSocket(t, family.network, family.bind)
			sentBySocket := udpEndpointTestSocket(t, family.network, family.bind)
			// A decoy listener on the actual loopback interface catches any
			// use of the Via port. The distinct loopback sent-by IP also
			// distinguishes the observed IP from the value in the request.
			sentByIP := netip.MustParseAddr("127.0.0.2")
			if family.family == AddressFamilyIPv6 {
				sentByIP = netip.MustParseAddr("::ffff:127.0.0.1")
			}
			sentBy := netip.AddrPortFrom(sentByIP, udpEndpointTestAddr(sentBySocket).Port())
			actualPeer := udpEndpointTestAddr(peer)
			const branch = "z9hG4bK-nat-publication-rport"
			const callID = "nat-publication-rport@example.test"
			writeEndpointUDPTest(t, peer, bound, statefulResponseTestRequest(sentBy.String(), branch, callID, true))
			in := statefulResponseTestReceive(t, received)
			if observed, ok := in.Peer(); !ok || observed != actualPeer {
				t.Fatalf("ingress peer = %v, present %t, want %v", observed, ok, actualPeer)
			}
			result, pending, err := e.RespondStateful(t.Context(), in, 200, "OK", nil, nil, StatefulResponseOptions{})
			if err != nil || !pending && result.Err != nil {
				t.Fatalf("stateful symmetric response = %+v, pending %t, err %v", result, pending, err)
			}
			_, response := statefulResponseTestRead(t, e, peer, tr, callID, 200, "OK", nil)
			via, typed := preparedHeader(t, response, sip.HeaderVia).Via()
			rport, port := via.RPort()
			hostPort, hasPort := via.SentByPort()
			token, _ := via.Branch()
			if !typed || rport != sip.ViaRPortNumbered || port != actualPeer.Port() ||
				string(via.Received()) != actualPeer.Addr().String() || len(via.MAddr()) != 0 ||
				string(via.SentByHost()) != sentBy.Addr().String() || !hasPort || hostPort != sentBy.Port() || string(token) != branch {
				t.Fatalf("symmetric response Via = %q, want original sent-by %v, branch %s, and received/rport %v",
					preparedHeader(t, response, sip.HeaderVia).Value(), sentBy, branch, actualPeer)
			}
			if tr.LocalAddr() != bound || tr.PublishedAddr() != family.initial {
				t.Fatal("symmetric response changed bound address or publication")
			}
			requireEndpointUDPQuiet(t, sentBySocket)
		})
	}
}
