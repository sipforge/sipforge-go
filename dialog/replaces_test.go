package dialog_test

import (
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReplacesRequestFieldCountsRecoveredRows(t *testing.T) {
	const start = "INVITE sip:local@replaces.example.test SIP/2.0\r\n"
	const replaces = "Replaces: Call-A;to-tag=Near;from-tag=Remote\r\n"
	const end = "Content-Length: 0\r\n\r\n"
	for _, candidate := range []struct {
		name, rows string
		valid      bool
	}{
		{"singleton", replaces, true},
		{"recovered malformed duplicate", replaces + "rEpLaCeS: bad\x00\r\n", false},
		{"recovered malformed singleton", "Replaces: bad\x00\r\n", false},
		{"recovered missing separator", "Replaces missing-separator\r\n", false},
		{"recovered contradictory Join", replaces + "Join: bad\x00\r\n", false},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			frame := []byte(start + candidate.rows + end)
			message, err := sip.Parse(frame)
			if err != nil {
				t.Fatal(err)
			}
			value, present, err := dialog.ReplacesField(message, frame)
			if !present || (err == nil) != candidate.valid {
				t.Fatalf("ReplacesField = %+v, %t, %v", value, present, err)
			}
		})
	}
}
