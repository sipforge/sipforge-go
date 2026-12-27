package sip

import (
	"fmt"
	"strings"
	"testing"
)

func TestRoutingScratchDropsLargeParameterBackingsAtEveryPosition(t *testing.T) {
	const positions = 4
	var parser Parser
	var scratch Scratch
	for _, row := range []string{"Via: SIP/2.0/UDP proxy.example.net", "Contact: <sip:a@example.net>"} {
		for large := range positions {
			var wire strings.Builder
			wire.WriteString("OPTIONS sip:a@example.net SIP/2.0\r\n")
			for i := range positions {
				wire.WriteString(row)
				if i == large {
					for j := range 96 {
						fmt.Fprintf(&wire, ";x%d=one", j)
					}
				}
				wire.WriteString("\r\n")
			}
			wire.WriteString("\r\n")
			message, err := parser.Parse([]byte(wire.String()), &scratch)
			if err != nil || len(message.envelope.rows) != positions {
				t.Fatalf("parse = %v, %v", message, err)
			}
		}
	}
	if _, err := parser.Parse([]byte("OPTIONS sip:a@example.net SIP/2.0\r\n\r\n"), &scratch); err != nil {
		t.Fatal(err)
	}
	for i, slot := range scratch.message.envelope.routing.rows {
		if slot.address == nil || slot.via == nil {
			t.Fatalf("slot %d did not exercise both field kinds", i)
		}
		if cap(slot.address.parameters) > retainedRoutingParameters || cap(slot.via.params) > retainedRoutingParameters {
			t.Fatalf("slot %d retained large address or Via parameter backing", i)
		}
	}
}

func TestRoutingScratchReusesSlotsAfterRejectedGroups(t *testing.T) {
	const row = "Via: SIP/2.0/UDP proxy.example.net, invalid\r\n"
	wire := "OPTIONS sip:a@example.net SIP/2.0\r\n" + strings.Repeat(row, 32) + "\r\n"
	var parser Parser
	var scratch Scratch
	message, err := parser.Parse([]byte(wire), &scratch)
	if err != nil {
		t.Fatal(err)
	}
	if message.HeaderCount() != 0 || message.envelope.routing.used != 0 || len(message.envelope.routing.rows) > 2 {
		t.Fatalf("rejected groups left %d headers, %d active slots, %d retained slots",
			message.HeaderCount(), message.envelope.routing.used, len(message.envelope.routing.rows))
	}
}
