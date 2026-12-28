package endpoint

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestReplacesActivationAndMalformedRequestDiagnostics(t *testing.T) {
	e, logs := newLoggingIntegrationEndpoint(t, "replacement-admission")
	if err := e.EnableReplaces(); err != nil {
		t.Fatal(err)
	}
	if err := e.EnableReplaces(); err == nil {
		t.Fatal("duplicate Replaces registration succeeded")
	}
	activation := loggingOperation("transfer", "enable")
	var activations int
	for _, record := range logs.snapshot() {
		if activation(record) {
			activations++
			if record.level != LogInfo {
				t.Fatalf("Replaces activation level = %v", record.level)
			}
		}
	}
	if activations != 1 {
		t.Fatalf("Replaces activation records = %d, want 1", activations)
	}

	const uriUser, originalCall, originalTag = "replacement-user-canary", "replacement-call-canary", "replacement-tag-canary"
	out, err := e.NewRequest(RequestSpec{
		Method:     preparationMethod(t, []byte("INVITE")),
		TargetText: []byte("sip:" + uriUser + "@example.test?Replaces=" + originalCall + "%3Bto-tag%3D" + originalTag),
		FromText:   []byte("<sip:sender@example.test>"),
		ToText:     []byte("<sip:receiver@example.test>"),
	})
	if out != nil {
		out.Release()
		t.Fatal("malformed URI Replaces produced a draft")
	}
	if !errors.Is(err, ErrInvalidReplacementRequest) {
		t.Fatalf("malformed URI error = %v", err)
	}
	rejection := logs.await(t, "malformed Replaces URI", loggingOperation("transfer", "prepare"))
	if rejection.level != LogDebug || rejection.text("error") != "invalid_replacement" {
		t.Fatalf("malformed URI diagnostic = %+v", rejection)
	}

	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer transport.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const wireBranch = "replacement-wire-branch-canary"
	wire := replacesFixtureWire("INVITE", udpEndpointTestAddr(peer).String(), wireBranch,
		"Replaces: "+originalCall+"@example.test;to-tag="+originalTag+"\r\n")
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), wire)
	requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 400, sip.MethodInvite, 37)
	terminal := logs.await(t, "native structural 400", func(record loggingTestRecord) bool {
		status, _ := record.integer("status_code")
		return loggingOperation("transaction", "complete")(record) && status == 400
	})
	if terminal.level != LogDebug || terminal.has("trace_id") {
		t.Fatalf("native structural refusal diagnostic = %+v", terminal)
	}
	requireLogExcludesCanaries(t, logs.snapshot(), uriUser, originalCall, originalTag, wireBranch)
}
