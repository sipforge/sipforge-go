package endpoint

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func requireDialogRemoteCapability(t *testing.T, d *Dialog, kind sip.HeaderType, value string, want CapabilitySupport) {
	t.Helper()
	if got := d.RemoteCapability(kind, []byte(value)); got != want {
		t.Fatalf("remote capability %v %q = %v; want %v", kind, value, got, want)
	}
}

func TestDialogUsageRemoteCapabilityMembershipAndUpdates(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	if err := e.AddCapabilities(sip.HeaderSupported, []byte("endpoint-only")); err != nil {
		t.Fatal(err)
	}
	accept := []byte("application/sdp")
	allow := []byte("OPTIONS")
	for _, field := range []sip.Header{
		preparationHeader(t, "Accept", accept), preparationHeader(t, "Allow", allow),
	} {
		if err := d.SetRemoteCapability(field); err != nil {
			t.Fatal(err)
		}
	}
	clear(accept)
	clear(allow)
	requireDialogRemoteCapability(t, d, sip.HeaderAccept, "Application/SDP", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAccept, "application / sdp", CapabilityUnsupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAllow, "options", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "endpoint-only", CapabilityUnknown)

	if err := d.SetRemoteCapability(preparationHeader(t, "Supported", []byte("discard-me"))); err != nil {
		t.Fatal(err)
	}
	tokenRow := func(prefix string) string {
		tokens := make([]string, 24)
		for index := range tokens {
			tokens[index] = fmt.Sprintf("%s-%02d", prefix, index)
		}
		return strings.Join(tokens, ", ")
	}
	capabilityMessage := func() []byte {
		return []byte("SIP/2.0 200 OK\r\nSupported: " + tokenRow("first") + "\r\nk: " + tokenRow("second") + "\r\nContent-Length: 0\r\n\r\n")
	}
	update := func(wire []byte, strict bool) {
		t.Helper()
		message := parseInviteACKFixture(t, wire)
		if err := d.UpdateRemoteCapabilities(message, strict); err != nil {
			t.Fatal(err)
		}
		clear(wire)
	}

	update(capabilityMessage(), false)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "first-00", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "SECOND-23", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "discard-me", CapabilityUnsupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAccept, "application/sdp", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAllow, "OPTIONS", CapabilitySupported)

	update(capabilityMessage(), true)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "second-23", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAllow, "OPTIONS", CapabilityUnknown)
	requireDialogRemoteCapability(t, d, sip.HeaderAccept, "application/sdp", CapabilityUnknown)
	update([]byte("SIP/2.0 200 OK\r\nSupported:\r\nContent-Length: 0\r\n\r\n"), false)
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "first-00", CapabilityUnsupported)
	if err := d.ClearRemoteCapability(sip.HeaderSupported); err != nil {
		t.Fatal(err)
	}
	requireDialogRemoteCapability(t, d, sip.HeaderSupported, "first-00", CapabilityUnknown)
	if !e.HasCapability(sip.HeaderSupported, []byte("endpoint-only")) {
		t.Fatal("dialog updates affected the endpoint capability list")
	}
}

func TestDialogUsageServerCopiesInitialRemoteCapabilities(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	wire := fmt.Appendf(nil, "INVITE sip:service@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-usage-capability;rport\r\n"+
		"From: <sip:caller@example.test>;tag=capability-peer\r\nTo: <sip:service@example.test>\r\nCall-ID: usage-caps@example.test\r\nCSeq: 37 INVITE\r\n"+
		"Contact: <sip:caller@device.example.test>\r\nSupported: timer\r\nk: 100rel\r\nSupported: path\r\nAccept: application/sdp\r\nContent-Length: 0\r\n\r\n",
		udpEndpointTestAddr(peer))
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := endpointAwait(t, requests)
	if in == nil {
		t.Fatal("could not retain initial server request")
	}
	defer func() {
		if in.Message() != nil {
			in.Release()
		}
	}()
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{}, nil)
	d, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil || d == nil {
		t.Fatalf("create server dialog: %v, %v", d, err)
	}
	t.Cleanup(d.Release)
	in.Release()
	for _, token := range []string{"timer", "100rel", "PATH"} {
		requireDialogRemoteCapability(t, d, sip.HeaderSupported, token, CapabilitySupported)
	}
	requireDialogRemoteCapability(t, d, sip.HeaderAccept, "application/sdp", CapabilitySupported)
	requireDialogRemoteCapability(t, d, sip.HeaderAllow, "INVITE", CapabilityUnknown)
}
