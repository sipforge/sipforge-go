package routing_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestPlanRequestKeepsSIPSSecurityWithoutEditingMessage(t *testing.T) {
	const wire = "OPTIONS sips:service.example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/TLS client.example.test;branch=z9hG4bK-standalone-route\r\n" +
		"Route: <sip:strict.example.test:5071;transport=tcp;maddr=[2001:db8::23]>\r\n" +
		"Route: <sip:loose.example.test;lr>\r\n" +
		"From: <sip:caller@example.test>;tag=client\r\n" +
		"To: <sips:service.example.test>\r\n" +
		"Call-ID: standalone-route@example.test\r\n" +
		"CSeq: 1 OPTIONS\r\nContent-Length: 0\r\n\r\n"
	message, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	before := encodeRouteMessage(t, message)

	for _, tc := range []struct {
		name      string
		disable   bool
		transport transport.Type
	}{
		{name: "automatic TLS", transport: transport.TLS6},
		{name: "explicit transport preference", disable: true, transport: transport.TCP6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := routing.PlanRequest(message, routing.RequestOptions{DisableAutomaticTLS: tc.disable})
			if err != nil {
				t.Fatal(err)
			}
			want := routing.Target{
				Host: "2001:db8::23", ReferenceHost: "strict.example.test", Port: 5071,
				Transport: tc.transport.Info(), RequireSecure: true,
			}
			if plan.Target != want || !plan.RewriteStrict || plan.HideFirst || plan.TTL {
				t.Fatalf("plan = %+v, want strict plan with target %+v", plan, want)
			}
			if after := encodeRouteMessage(t, message); !bytes.Equal(after, before) {
				t.Fatalf("planning changed the request wire to %q", after)
			}
		})
	}
}

func TestResponseTargetUsesViaPrecedenceForIncomingTransport(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport transport.Type
		sentBy    string
		host      string
		port      uint16
		secure    bool
	}{
		{
			name: "UDP prefers maddr over received and rport", transport: transport.UDP,
			sentBy: "advertised.example.test:5071", host: "239.1.2.3", port: 5071,
		},
		{
			name: "TCP prefers received", transport: transport.TCP,
			sentBy: "advertised.example.test:5071", host: "192.0.2.7", port: 5071,
		},
		{
			name: "TLS uses its default port", transport: transport.TLS,
			sentBy: "advertised.example.test", host: "192.0.2.7", port: 5061, secure: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := tc.transport.Info()
			value := []byte("SIP/2.0/" + info.Protocol + " " + tc.sentBy +
				";branch=z9hG4bK-standalone-response;received=192.0.2.7;maddr=239.1.2.3;rport=5090")
			row, consumed, err := sip.ParseHeaderValue([]byte("Via"), value)
			if err != nil || consumed != len(value) {
				t.Fatalf("Via parse = %d bytes, %v", consumed, err)
			}
			via, ok := row.Via()
			if !ok {
				t.Fatal("expected a typed Via")
			}
			got, err := routing.ResponseTarget(via, tc.transport)
			want := routing.Target{
				Host: tc.host, ReferenceHost: "advertised.example.test", Port: tc.port,
				Transport: info, RequireSecure: tc.secure,
			}
			if err != nil || got != want {
				t.Fatalf("response target = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestResponseTargetRejectsUninitializedVia(t *testing.T) {
	if _, err := routing.ResponseTarget(&sip.ViaHeader{}, transport.UDP); !errors.Is(err, routing.ErrInvalidRoute) {
		t.Fatalf("zero Via error = %v, want routing.ErrInvalidRoute", err)
	}
}

func encodeRouteMessage(t *testing.T, message *sip.Message) []byte {
	t.Helper()
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, size)
	n, err := message.WriteToBuffer(buffer)
	if err != nil {
		t.Fatal(err)
	}
	return buffer[:n]
}

func destinationTestURI(t *testing.T, src []byte) *sip.URI {
	t.Helper()
	uri, err := sip.ParseURI(src, sip.URIParseOptions{})
	if uri == nil || err != nil {
		t.Fatalf("ParseURI(%q) = %v, %v", src, uri, err)
	}
	return uri
}

func TestRouteDestinationForURI(t *testing.T) {
	for _, tc := range []struct {
		uri, host, reference string
		port                 uint16
		transport            transport.Type
		secure               bool
	}{
		{uri: "sip:alice@example.test", host: "example.test", reference: "example.test"},
		{uri: "sip:alice@example.test:5075;transport=QuIc", host: "example.test", reference: "example.test", port: 5075},
		{uri: "sip:alice@192.0.2.1;transport=tCp", host: "192.0.2.1", reference: "192.0.2.1", transport: transport.TCP},
		{uri: "sip:alice@[2001:db8::1];transport=uDp", host: "2001:db8::1", reference: "2001:db8::1", transport: transport.UDP6},
		{uri: "sip:alice@service.example.test:5071;transport=TcP;maddr=[2001:db8::16]", host: "2001:db8::16", reference: "service.example.test", port: 5071, transport: transport.TCP6},
		{uri: "sip:alice@[2001:db8::2];transport=TlS;maddr=relay.example.test", host: "relay.example.test", reference: "2001:db8::2", transport: transport.TLS},
		{uri: "sips:alice@service.example.test;transport=tcp;maddr=[2001:db8::3]", host: "2001:db8::3", reference: "service.example.test", transport: transport.TLS6, secure: true},
	} {
		t.Run(tc.uri, func(t *testing.T) {
			input := []byte(tc.uri)
			uri := destinationTestURI(t, input)
			got, err := routing.DestinationForURI(uri)
			if err != nil {
				t.Fatal(err)
			}
			original, _ := uri.AsSIPURI()
			changed, _ := destinationTestURI(t, []byte("sip:changed.invalid")).AsSIPURI()
			if err := original.AssignFrom(changed); err != nil {
				t.Fatal(err)
			}
			clear(input)
			want := routing.Target{Host: tc.host, ReferenceHost: tc.reference, Port: tc.port, Transport: tc.transport.Info(), RequireSecure: tc.secure}
			if got != want {
				t.Fatalf("owned URI destination = %+v; want %+v", got, want)
			}
		})
	}
	for _, src := range []string{"tel:+12125551212", "<sip:wrapped.example.test>", "urn:example:destination"} {
		t.Run(src, func(t *testing.T) {
			if _, err := routing.DestinationForURI(destinationTestURI(t, []byte(src))); !errors.Is(err, routing.ErrInvalidRoute) {
				t.Fatalf("unsupported candidate error = %v", err)
			}
		})
	}
}
