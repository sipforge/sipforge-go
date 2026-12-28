package invite

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestReliableProvisionalFields(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		fields   string
		seq      uint32
		reliable bool
		invalid  bool
	}{
		{"ordinary with RSeq", 183, "RSeq: 300\r\n", 0, false, false},
		{"Trying", 100, "Require: 100rel\r\nRSeq: 300\r\n", 0, false, false},
		{"maximum", 183, "Require: 100REL, timer\r\nRSeq: 4294967295\r\n", 4294967295, true, false},
		{"overflow", 183, "Require: 100rel\r\nRSeq: 4294967296\r\n", 0, true, true},
		{"zero", 183, "Require: 100rel\r\nRSeq: 0\r\n", 0, true, true},
		{"missing sequence", 183, "Require: 100rel\r\n", 0, true, true},
		{"repeated sequence", 183, "Require: 100rel\r\nRSeq: 1\r\nrseq: 1\r\n", 0, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := fmt.Appendf(nil, "SIP/2.0 %d Progress\r\n%sContent-Length: 0\r\n\r\n", tt.status, tt.fields)
			message, err := sip.Parse(wire)
			if err != nil {
				t.Fatal(err)
			}
			seq, reliable, err := parseReliableProvisional(message)
			if seq != tt.seq || reliable != tt.reliable || (err != nil) != tt.invalid {
				t.Fatalf("reliability fields = %d, %t, %v", seq, reliable, err)
			}
		})
	}
}

func TestReliablePRACKTupleFields(t *testing.T) {
	tests := []struct {
		fields  string
		method  string
		invalid bool
	}{
		{"RAck: 300\t314  INVITE\r\n", "INVITE", false},
		{"rack: 300 314 invite\r\n", "invite", false},
		{"RAck: 0 314 INVITE\r\n", "", true},
		{"RAck: 300 2147483648 INVITE\r\n", "", true},
		{"RAck: 300 314 INVITE BYE\r\n", "", true},
		{"RAck: 300 314 INVITE\r\nRAck: 300 314 INVITE\r\n", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		wire := "PRACK sip:uas@example.test SIP/2.0\r\n" + tt.fields + "Content-Length: 0\r\n\r\n"
		message, err := sip.Parse([]byte(wire))
		if err != nil {
			t.Fatal(err)
		}
		rseq, cseq, method, err := parseRAck(message)
		if (err != nil) != tt.invalid || !tt.invalid && (rseq != 300 || cseq != 314 || string(method.Token()) != tt.method) {
			t.Errorf("RAck %q = %d, %d, %s, %v", tt.fields, rseq, cseq, method.Token(), err)
		}
	}
}
