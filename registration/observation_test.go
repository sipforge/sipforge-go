package registration

import (
	"fmt"
	"net/netip"
	"testing"

	"github.com/sipforge/sipforge-go"
)

func TestRegistrationResultSnapshotsFirstViaObservation(t *testing.T) {
	for _, tc := range []struct {
		name, parameters string
		wantIP           netip.Addr
		wantPort         uint16
	}{
		{name: "both", parameters: ";received=192.0.2.77;rport=42003", wantIP: netip.MustParseAddr("192.0.2.77"), wantPort: 42003},
		{name: "bare rport", parameters: ";received=2001:db8::17;rport", wantIP: netip.MustParseAddr("2001:db8::17")},
		{name: "mapped spelling", parameters: ";received=::ffff:192.0.2.77", wantIP: netip.MustParseAddr("::ffff:192.0.2.77")},
		{name: "only port", parameters: ";rport=65535", wantPort: 65535},
		{name: "neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := fmt.Appendf(nil, "SIP/2.0 403 Forbidden\r\n"+
				"v: SIP/2.0/UDP publisher.example.test:5090;branch=z9hG4bK-top%s\r\n"+
				"Via: SIP/2.0/UDP other.example.test:5091;branch=z9hG4bK-next;received=198.51.100.91;rport=42008\r\n"+
				"CSeq: 37 REGISTER\r\nContent-Length: 0\r\n\r\n", tc.parameters)
			result := registrationIngress(t, wire, func(in *sipforge.ReceiveContext) Result {
				got := registrationAttemptResult(&registrationAttempt{cseq: 37}, &registrationDraft{}, sipforge.TransactionEvent{
					Kind: sipforge.TransactionReceive, StatusCode: 403, Receive: in,
				}, nil)
				got.Response = nil
				return got
			})
			clear(wire)
			if result.ViaReceived != tc.wantIP || result.ViaRPort != tc.wantPort {
				t.Fatalf("registrar observation = %v port %d, want %v port %d", result.ViaReceived, result.ViaRPort, tc.wantIP, tc.wantPort)
			}
		})
	}
}

func TestRegistrationResultWithoutResponseHasNoViaObservation(t *testing.T) {
	result := registrationAttemptResult(&registrationAttempt{cseq: 37}, &registrationDraft{}, sipforge.TransactionEvent{
		Kind: sipforge.TransactionProtocolTimer, StatusCode: 408, Err: sipforge.ErrTransactionTimeout,
	}, nil)
	if result.Response != nil || result.ViaReceived.IsValid() || result.ViaRPort != 0 {
		t.Fatalf("local result has registrar observations: %+v", result)
	}
}
