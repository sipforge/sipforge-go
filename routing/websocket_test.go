package routing_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestWebSocketTransportMetadata(t *testing.T) {
	tests := []struct {
		kind     transport.Type
		protocol string
		port     uint16
		family   transport.AddressFamily
		secure   bool
	}{
		{transport.WS, "WS", 80, transport.AddressFamilyIPv4, false},
		{transport.WS6, "WS", 80, transport.AddressFamilyIPv6, false},
		{transport.WSS, "WSS", 443, transport.AddressFamilyIPv4, true},
		{transport.WSS6, "WSS", 443, transport.AddressFamilyIPv6, true},
	}
	for _, tt := range tests {
		want := transport.Info{
			Type: tt.kind, Protocol: tt.protocol, DefaultPort: tt.port,
			Family: tt.family, Reliable: true, Secure: tt.secure,
		}
		if got := tt.kind.Info(); got != want || !tt.kind.IsWebSocket() {
			t.Errorf("transport %d metadata = %+v, want %+v and WebSocket", tt.kind, got, want)
		}
	}
	names := map[string]transport.Type{"wS": transport.WS, "WsS": transport.WSS, "WS6": 0, "WSS6": 0, "x-ws": 0}
	for name, want := range names {
		if got := transport.LookupType(name); got != want {
			t.Errorf("LookupType(%q) = %v, want %v", name, got, want)
		}
	}
	for id, kind := range []transport.Type{
		transport.Unspecified, transport.UDP, transport.UDP6, transport.TCP, transport.TCP6,
		transport.TLS, transport.TLS6, transport.Loop, transport.LoopDatagram,
	} {
		if int(kind) != id || kind.IsWebSocket() {
			t.Errorf("existing transport %v has changed ID or WebSocket classification, want ID %d", kind, id)
		}
	}
}

func TestWebSocketURITransportPolicy(t *testing.T) {
	for _, tt := range []struct {
		uri       string
		preferred transport.Type
		requested transport.Type
		selected  transport.Type
		reject    bool
	}{
		{"sip:edge.example;transport=Ws", transport.WS, transport.WS, transport.WSS, false},
		{"sips:[2001:db8::1];transport=ws", transport.WSS6, transport.WS, transport.WSS, false},
		{"sips:edge.example;transport=ws", transport.WSS, transport.WS, transport.WS, true},
		{"sip:edge.example", transport.Unspecified, transport.Unspecified, transport.WS, false},
		{"sips:edge.example", transport.TLS, transport.Unspecified, transport.WSS, false},
		{"sips:edge.example;transport=tcp", transport.TLS, transport.TCP, transport.WSS, true},
		{"sip:edge.example;transport=QuIc", transport.Unspecified, transport.Unspecified, transport.WSS, false},
	} {
		t.Run(tt.uri, func(t *testing.T) {
			uri := destinationTestURI(t, []byte(tt.uri))
			target, requested, err := routing.DestinationForURIWithTransport(uri)
			if err != nil || target.Transport.Type != tt.preferred || requested != tt.requested || target.Port != 0 {
				t.Fatalf("destination = (%+v, %v, %v), want preferred %v and explicit %v", target, requested, err, tt.preferred, tt.requested)
			}
			got, err := routing.ValidateSelectedTransport(target, tt.selected, requested, false)
			if tt.reject {
				if !errors.Is(err, routing.ErrUnsuitableTransport) {
					t.Fatalf("explicit transport error = %v, want unsuitable transport", err)
				}
				return
			}
			target.Transport = tt.selected.Info()
			if err != nil || got != target {
				t.Fatalf("explicit transport target = (%+v, %v), want %+v", got, err, target)
			}
		})
	}
	for _, uri := range []string{"sip:edge.example;transport=wss", "sips:edge.example;transport=W%73s"} {
		if _, err := routing.DestinationForURI(destinationTestURI(t, []byte(uri))); !errors.Is(err, routing.ErrInvalidRoute) {
			t.Errorf("invalid %s returned %v, want ErrInvalidRoute", uri, err)
		}
	}
}

func TestWebSocketRequestRoutePreparation(t *testing.T) {
	const secureTarget = "sips:callee.example"
	for _, tt := range []struct {
		name       string
		target     string
		route      string
		preference transport.Type
		requested  transport.Type
		strict     bool
		hide       bool
		invalid    bool
	}{
		{name: "loose route wins", target: "sip:callee.example;transport=udp", route: "<sip:edge.example:8080;transport=ws;lr>", preference: transport.WS, requested: transport.WS},
		{name: "strict secure route", target: secureTarget, route: "<sip:edge.example;transport=ws>", preference: transport.WSS, requested: transport.WS, strict: true},
		{name: "hidden secure route", target: secureTarget, route: "<sip:edge.example;transport=ws;hide>", preference: transport.WSS, requested: transport.WS, hide: true},
		{name: "plain strict secure route", target: secureTarget, route: "<sips:edge.example>", preference: transport.TLS, strict: true},
		{name: "explicit strict TCP", target: secureTarget, route: "<sips:edge.example;transport=tcp>", preference: transport.TLS, requested: transport.TCP, strict: true},
		{name: "reject unsupported strict transport", target: secureTarget, route: "<sip:edge.example;transport=wss>", invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			message, err := sip.Parse([]byte(fmt.Sprintf(
				"OPTIONS %s SIP/2.0\r\nRoute: %s\r\nContent-Length: 0\r\n\r\n", tt.target, tt.route,
			)))
			if err != nil {
				t.Fatal(err)
			}
			before := preparationWire(t, message)
			var prep routing.RequestPreparation
			opts := routing.RequestOptions{EnableHiddenRoutes: tt.hide}
			check := func(target routing.Target, ttl bool, requested transport.Type) (routing.Target, error) {
				t.Helper()
				if ttl || target.Transport.Type != tt.preference || requested != tt.requested {
					t.Fatalf("prepare selected (%+v, %t, %v), want %v and explicit %v", target, ttl, requested, tt.preference, tt.requested)
				}
				return target, nil
			}
			got, applied, err := prep.PrepareWithTransport(message, opts, check)
			if tt.invalid {
				if !errors.Is(err, routing.ErrInvalidRoute) || applied || !bytes.Equal(before, preparationWire(t, message)) {
					t.Fatalf("invalid route preparation = (%+v, %t, %v), original message was %q", got, applied, err, before)
				}
				return
			}
			if err != nil || applied != tt.strict || got.ReferenceHost != "edge.example" {
				t.Fatalf("prepare = (%+v, %t, %v), want edge.example and strict rewrite %t", got, applied, err, tt.strict)
			}
			if !tt.strict {
				return
			}
			projected := preparationWire(t, message)
			_, applied, err = prep.PrepareWithTransport(message, opts, func(hop routing.Target, ttl bool, requested transport.Type) (routing.Target, error) {
				if _, err := check(hop, ttl, requested); err != nil {
					return routing.Target{}, err
				}
				return routing.ValidateSelectedTransport(hop, transport.WSS, requested, ttl)
			})
			var wantErr error
			if tt.requested == transport.TCP {
				wantErr = routing.ErrUnsuitableTransport
			}
			if !errors.Is(err, wantErr) || applied || !bytes.Equal(projected, preparationWire(t, message)) {
				t.Fatalf("repeat with explicit WSS = (%t, %v) or edited projected message", applied, err)
			}
		})
	}
}

func TestWebSocketSecureRouteWithAutomaticPreferenceDisabled(t *testing.T) {
	message, err := sip.Parse([]byte(
		"OPTIONS sips:callee.example SIP/2.0\r\nRoute: <sip:edge.example;transport=ws;lr>\r\nContent-Length: 0\r\n\r\n",
	))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := routing.PlanRequest(message, routing.RequestOptions{DisableAutomaticTLS: true})
	if err != nil || !plan.Target.RequireSecure || plan.Target.Transport.Type != transport.WS {
		t.Fatalf("route without automatic preference = (%+v, %v)", plan, err)
	}
	for _, kind := range []transport.Type{transport.WS, transport.TLS} {
		if _, err := routing.ValidateSelectedTransport(plan.Target, kind, transport.WS, false); !errors.Is(err, routing.ErrUnsuitableTransport) {
			t.Errorf("selected %v on secure WS route = %v, want unsuitable transport", kind, err)
		}
	}
	if target, err := routing.ValidateSelectedTransport(plan.Target, transport.WSS, transport.WS, false); err != nil ||
		target.Transport.Type != transport.WSS || !target.RequireSecure {
		t.Fatalf("selected WSS on secure WS route = (%+v, %v)", target, err)
	}
}

func TestWebSocketViaResponseTargetWithoutReceived(t *testing.T) {
	const from = "anonymous.invalid"
	for _, kind := range []transport.Type{transport.WS, transport.WSS6} {
		info := kind.Info()
		wire := []byte(fmt.Sprintf("SIP/2.0/%s %s;branch=z9hG4bK-connection;rport", info.Protocol, from))
		row, consumed, err := sip.ParseHeaderValue([]byte("Via"), wire)
		if err != nil || consumed != len(wire) {
			t.Fatalf("parse Via = (%d, %v)", consumed, err)
		}
		via, ok := row.Via()
		if !ok {
			t.Fatal("expected a typed Via")
		}
		got, err := routing.ResponseTarget(via, kind)
		want := routing.Target{Host: from, ReferenceHost: from, Port: info.DefaultPort, Transport: info, RequireSecure: info.Secure}
		if err != nil || got != want {
			t.Errorf("response target = (%+v, %v), want %+v", got, err, want)
		}
	}
}

func TestWebSocketResolveLiteralsAndSecureUpgrade(t *testing.T) {
	for _, tt := range []struct {
		host   string
		input  transport.Type
		want   transport.Type
		port   uint16
		secure bool
	}{
		{"192.0.2.1", transport.WS, transport.WS, 80, false},
		{"2001:db8::4", transport.WS6, transport.WSS6, 443, true},
		{"192.0.2.1", transport.Unspecified, transport.UDP, 5060, false},
		{"192.0.2.1", transport.Unspecified, transport.TLS, 5061, true},
	} {
		t.Run(tt.want.Info().Protocol, func(t *testing.T) {
			target := routing.Target{Host: tt.host, Transport: tt.input.Info(), RequireSecure: tt.secure}
			got, err := routing.ResolvePlatform(t.Context(), target, 1, func(context.Context, string, string) ([]netip.Addr, error) {
				t.Fatal("literal must bypass platform lookup")
				return nil, nil
			})
			want := []routing.Candidate{{Name: tt.host, Address: netip.AddrPortFrom(netip.MustParseAddr(tt.host), tt.port), Transport: tt.want}}
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("ResolvePlatform = (%+v, %v), want %+v", got, err, want)
			}
		})
	}
}

func TestWebSocketServiceLocationPreservesProtocolAndPorts(t *testing.T) {
	const service = "edge.example"
	const advertised = "socket.example"
	addr := netip.MustParseAddr("2001:db8::1")
	for _, tt := range []struct {
		name        string
		kind        transport.Type
		wantKind    transport.Type
		owner       string
		defaultPort uint16
		port        uint16
		advertise   bool
		serviceErr  error
	}{
		{"advertised WS", transport.WS6, transport.WS6, "_sip._ws.", 80, 8080, true, nil},
		{"advertised WSS", transport.WSS6, transport.WSS6, "_sips._ws.", 443, 8443, true, nil},
		{"WS fallback", transport.WS6, transport.WS6, "_sip._ws.", 80, 80, false, dns.ErrNoService},
		{"WSS fallback", transport.WSS6, transport.WSS6, "_sips._ws.", 443, 443, false, dns.ErrNoService},
		{"explicit port", transport.WSS6, transport.WSS6, "", 443, 8443, false, nil},
		{"sole root", transport.WS6, transport.WS6, "_sip._ws.", 80, 0, false, dns.ErrServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var serviceChecks, addressChecks, fallbacks, completions int
			want := routing.Candidate{Name: service, Address: netip.AddrPortFrom(addr, tt.port), Transport: tt.wantKind}
			if tt.advertise {
				want.Name, want.Priority, want.Weight = advertised, 15, 23
			}
			resolver := locationResolverStub{
				service: func(_ context.Context, prefix, host string, port uint16, opts dns.ServiceOptions, done func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
					serviceChecks++
					if prefix != tt.owner || host != service || port != tt.defaultPort ||
						opts != (dns.ServiceOptions{Family: dns.ServiceIPv6, Fallback: dns.ServiceFallbackNone}) {
						t.Fatalf("service query = (%q, %q, %d, %+v)", prefix, host, port, opts)
					}
					if tt.advertise {
						done(dns.ServiceResult{Endpoints: []dns.ServiceEndpoint{{
							Target: advertised, Port: tt.port, Priority: 15, Weight: 23, Addresses: []netip.Addr{addr},
						}}})
					} else {
						done(dns.ServiceResult{Err: tt.serviceErr})
					}
					return nil, nil
				},
				address: func(_ context.Context, host string, family dns.ServiceFamily, done func([]netip.Addr, error)) error {
					addressChecks++
					if host != service || family != dns.ServiceIPv6 {
						t.Fatalf("address query = (%q, %v)", host, family)
					}
					done([]netip.Addr{addr}, nil)
					return nil
				},
			}
			target := routing.Target{Host: service, Transport: tt.kind.Info()}
			if tt.owner == "" {
				target.Port = tt.port
			}
			err := routing.ResolveDNS(t.Context(), resolver, target, 2, func(got []routing.Candidate, err error) {
				completions++
				if tt.port == 0 {
					if len(got) != 0 || !errors.Is(err, tt.serviceErr) {
						t.Fatalf("terminal lookup returned (%+v, %v), want %v", got, err, tt.serviceErr)
					}
					return
				}
				if err != nil || !slices.Equal(got, []routing.Candidate{want}) {
					t.Fatalf("candidates = (%+v, %v), want %+v", got, err, want)
				}
			}, func(error) { fallbacks++ })
			if err != nil || completions != 1 || (serviceChecks == 1) != (tt.owner != "") ||
				(addressChecks == 1) != (!tt.advertise && tt.port != 0) || (fallbacks == 1) != errors.Is(tt.serviceErr, dns.ErrNoService) {
				t.Fatalf("lookup = %v, completions = %d, service = %d, address = %d, fallbacks = %d",
					err, completions, serviceChecks, addressChecks, fallbacks)
			}
		})
	}
}

func TestWebSocketLocationProviderPreservesRequestedProtocol(t *testing.T) {
	for _, tt := range []struct {
		kind transport.Type
		fail bool
	}{
		{transport.WSS6, false},
		{transport.WS6, true},
		{transport.TLS6, true},
	} {
		t.Run(tt.kind.Info().Protocol, func(t *testing.T) {
			locator := newLocatorFixture().locator
			target := routing.Target{Host: "edge.example", Transport: transport.WS.Info(), RequireSecure: true}
			chosen := routing.Candidate{Name: "other.example", Address: netip.MustParseAddrPort("[2001:db8::1]:8443"), Transport: tt.kind}
			if err := locator.SetProvider(func(_ context.Context, got routing.Target, complete func([]routing.Candidate, error)) {
				if got != target {
					t.Fatalf("provider target = %+v, want %+v", got, target)
				}
				complete([]routing.Candidate{chosen}, nil)
			}); err != nil {
				t.Fatal(err)
			}
			completions := 0
			if err := locator.Locate(t.Context(), target, func(result []routing.Candidate, err error) {
				completions++
				if tt.fail {
					if len(result) != 0 || !errors.Is(err, routing.ErrInvalidLocation) {
						t.Fatalf("incompatible chosen candidate resulted in (%+v, %v)", result, err)
					}
				} else if err != nil || !slices.Equal(result, []routing.Candidate{chosen}) {
					t.Fatalf("location returned (%+v, %v), want %+v", result, err, chosen)
				}
			}, routing.LocateOptions{}); err != nil || completions != 1 {
				t.Fatalf("location admission = %v, completions = %d", err, completions)
			}
		})
	}
}
