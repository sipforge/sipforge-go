package registration

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type natPublicationTestFamily struct {
	name        string
	network     string
	bind        netip.AddrPort
	family      sipforge.AddressFamily
	initial     sipforge.PublishedAddress
	replacement sipforge.PublishedAddress
	contact     string
	observation netip.Addr
}

func natPublicationTestFamilies() []natPublicationTestFamily {
	return []natPublicationTestFamily{
		{
			name: "IPv4", network: "udp4", bind: udpEndpointTestBind, family: sipforge.AddressFamilyIPv4,
			initial:     sipforge.PublishedAddress{Host: "198.51.100.40", Port: 5081},
			replacement: sipforge.PublishedAddress{Host: "198.51.100.41", Port: 5082},
			contact:     "sip:device@203.0.113.91:5097",
			observation: netip.MustParseAddr("192.0.2.99"),
		},
		{
			name: "IPv6", network: "udp6", bind: netip.MustParseAddrPort("[::1]:0"), family: sipforge.AddressFamilyIPv6,
			initial:     sipforge.PublishedAddress{Host: "2001:db8:10::40", Port: 5081},
			replacement: sipforge.PublishedAddress{Host: "2001:db8:10::41", Port: 5082},
			contact:     "sip:device@[2001:db8:20::91]:5097",
			observation: netip.MustParseAddr("2001:db8:30::99"),
		},
	}
}

func attachNATPublicationTestSocket(t *testing.T, e *sipforge.Endpoint, f natPublicationTestFamily) (*net.UDPConn, *sipforge.Transport, netip.AddrPort) {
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
	transport, err := e.AttachUDP(raw, sipforge.UDPOptions{Family: f.family, Published: f.initial})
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

func natPublicationRegistrationReply(t *testing.T, f statefulRequestFixture, req registrationWireRequest, viaParams string) {
	t.Helper()
	original := string(preparedHeader(t, req.message, sip.HeaderVia).Value())
	sentBy, found := strings.CutSuffix(original, ";rport")
	if !found {
		t.Fatalf("REGISTER Via omitted requested rport: %q", original)
	}
	// The second Via deliberately reports different values. Only the matched
	// top Via describes the registrar's observation for this client hop.
	const lower = "Via: SIP/2.0/UDP 192.0.2.77:5070;branch=z9hG4bK-other-hop;received=192.0.2.78;rport=5093\r\n"
	wire := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s%s\r\n%sFrom: %s\r\nTo: %s;tag=registrar\r\nCall-ID: %s\r\nCSeq: %d REGISTER\r\nContent-Length: 0\r\n\r\n",
		sentBy, viaParams, lower,
		preparedHeader(t, req.message, sip.HeaderFrom).Value(),
		preparedHeader(t, req.message, sip.HeaderTo).Value(), req.callID, req.cseq)
	writeEndpointUDPTest(t, f.first, f.transport.LocalAddr(), wire)
}

func TestNATPublicationREGISTERPreservesCallerSocketContactAndObservedMapping(t *testing.T) {
	for _, family := range natPublicationTestFamilies() {
		t.Run(family.name, func(t *testing.T) {
			e := newEndpointTest(t, sipforge.Config{EnableTransactions: true, TransactionTimers: sipforge.TransactionTimers{
				T1: 160 * time.Millisecond, T2: 250 * time.Millisecond, TD: 2 * time.Second,
			}})
			t.Cleanup(func() { _ = e.Close() })
			raw, tr, bound := attachNATPublicationTestSocket(t, e, family)
			peer := udpEndpointTestSocket(t, family.network, family.bind)
			f := statefulRequestFixture{endpoint: e, transport: tr, first: peer}
			options := registrationTestOptions(t, "sip:"+udpEndpointTestAddr(peer).String()+";transport=udp")
			options.Contacts = registrationTestContacts(t, "<"+family.contact+">;expires=73;q=0.7")
			client := registrationTestNew(t, e, options)
			if err := client.SetUDPTransport(tr); err != nil {
				t.Fatal(err)
			}

			const observedPort uint16 = 6110
			override := sipforge.PublishedAddress{Host: "application-via.example.test", Port: 5083}
			var first Result
			var previous registrationWireRequest
			for i, step := range []struct {
				name        string
				publication sipforge.PublishedAddress
				via         sipforge.PublishedAddress
				viaParams   string
				received    netip.Addr
				rport       uint16
				restart     bool
				override    bool
			}{
				{
					name: "default external publication", publication: family.initial, via: family.initial,
					viaParams: fmt.Sprintf(";received=%s;rport=%d", family.observation, observedPort),
					received:  family.observation, rport: observedPort,
				},
				{
					name: "next REGISTER ignores prior observation", publication: family.initial, via: family.initial,
					viaParams: ";rport",
				},
				{
					name: "retained restart replaces only publication", publication: family.replacement, via: family.replacement,
					viaParams: ";received=" + family.observation.String(), received: family.observation, restart: true,
				},
				{
					name: "selected transport uses explicit Via", publication: family.replacement, via: override,
					viaParams: fmt.Sprintf(";rport=%d", observedPort), rport: observedPort, override: true,
				},
			} {
				if step.restart {
					if err := tr.PauseUDP(sipforge.UDPPauseRetainSocket); err != nil {
						t.Fatal(err)
					}
					if err := tr.WithPausedUDP(func(socket *net.UDPConn) error {
						if socket != raw || udpEndpointTestAddr(socket) != bound {
							return errors.New("retained pause did not preserve the caller's original socket")
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
					if err := tr.RestartUDP(sipforge.UDPRestartOptions{Published: &step.publication}); err != nil {
						t.Fatal(err)
					}
				}
				send, events := registrationTestCompletion(t)
				if step.override {
					if err := client.SetViaSentBy(tr, step.via); err != nil {
						t.Fatal(err)
					}
					send.Transport = tr
				}
				if tr.LocalAddr() != bound || tr.PublishedAddr() != step.publication {
					t.Fatalf("%s changed the bound socket or publication: local %v, publication %+v",
						step.name, tr.LocalAddr(), tr.PublishedAddr())
				}

				registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
				request := registrationTestRead(t, f)
				statelessWireVia(t, request.wire, "UDP", step.via.Host, step.via.Port, sip.ViaRPortBare)
				if i != 0 {
					registrationTestNewAttempt(t, previous, request)
				}
				previous = request
				bindings := registrationTestBindings(t, request.message)
				want := registrationTestBinding{target: family.contact, expires: Expiry{Seconds: 73, Present: true}, q: 700, qPresent: true}
				if len(bindings) != 1 || bindings[0] != want {
					t.Fatalf("%s REGISTER Contact = %+v, want %+v", step.name, bindings, want)
				}

				natPublicationRegistrationReply(t, f, request, step.viaParams)
				event := endpointAwait(t, events)
				result := event.result
				if !event.terminal || event.responseCode != 200 || result.Code != 200 || result.Err != nil || result.CSeq != request.cseq ||
					result.ViaReceived != step.received || result.ViaRPort != step.rport {
					t.Fatalf("%s result = %+v, want 200 with observed Via %v/%d", step.name, event, step.received, step.rport)
				}
				report, ok := client.LastTransport()
				if !ok || report.Local != bound || report.Published != step.publication || tr.PublishedAddr() != step.publication {
					t.Fatalf("%s registrar altered publication policy: last transport %+v, published %+v", step.name, report, tr.PublishedAddr())
				}
				if i == 0 {
					first = result
				}
			}
			client.ReleaseLastTransport()
			if first.Response != nil || first.ViaReceived != family.observation || first.ViaRPort != observedPort {
				t.Fatalf("owned observation after later responses and report release = %+v", first)
			}
		})
	}
}

func TestNATPublicationLocalRegistrationTimeoutDoesNotReuseObservation(t *testing.T) {
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, TD: 140 * time.Millisecond,
	})
	f.installCandidates(t, f.first)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	send, results := registrationTestCompletion(t)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	first := registrationTestRead(t, f)
	natPublicationRegistrationReply(t, f, first, ";received=192.0.2.90;rport=6111")
	reported := endpointAwait(t, results)
	if reported.result.Code != 200 || reported.result.ViaReceived != netip.MustParseAddr("192.0.2.90") || reported.result.ViaRPort != 6111 {
		t.Fatalf("registrar observation = %+v", reported)
	}

	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	pending := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, pending)
	unreported := endpointAwait(t, results)
	if unreported.result.Code != 408 || unreported.responseCode != 0 || unreported.result.CSeq != pending.cseq ||
		unreported.result.ViaReceived.IsValid() || unreported.result.ViaRPort != 0 {
		t.Fatalf("local timeout reused registrar observation: %+v", unreported)
	}
}
