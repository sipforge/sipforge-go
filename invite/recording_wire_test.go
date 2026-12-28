package invite

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestRecordingACKHasNoMetadataOrWrongContactRole(t *testing.T) {
	tests := []struct {
		name, headers, body string
		valid               bool
	}{
		{name: "ACK without Contact", valid: true},
		{name: "sender's role", headers: "Contact: <sip:recorder@example.test>;+sip.srs\r\n", valid: true},
		{name: "opposing role", headers: "Contact: <sip:recorder@example.test>;+sip.src\r\n"},
		{name: "current metadata", headers: "Content-Type: application/rs-metadata+xml\r\nContent-Disposition: recording-session\r\n", body: "<recording/>"},
		{name: "legacy metadata", headers: "Content-Type: application/rs-metadata\r\nContent-Disposition: recording-session\r\n", body: "<recording/>"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			wire := fmt.Sprintf("ACK sip:recorder@example.test SIP/2.0\r\n%sContent-Length: %d\r\n\r\n%s", test.headers, len(test.body), test.body)
			message, err := sip.Parse([]byte(wire))
			if err != nil {
				t.Fatal(err)
			}
			if err := checkRecordingACKWire(RecordingSRS, message); (err == nil) != test.valid {
				t.Fatalf("recording ACK validity = %v, want valid %t", err, test.valid)
			}
			if err := checkRecordingACKWire(0, message); err != nil {
				t.Fatalf("ordinary ACK unexpectedly checked for a recording profile: %v", err)
			}
		})
	}
}
