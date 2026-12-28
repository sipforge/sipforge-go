package sip_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestForwardingRemoveTopViaFromConstructedGroup(t *testing.T) {
	const first = "SIP/2.0/UDP proxy.example.test:5070;branch=z9hG4bK-ours"
	const second = "SIP/2.0/TCP upstream.example.test:5081;branch=z9hG4bK-upstream;received=192.0.2.3;rport=5091"
	const third = "SIP/2.0/UDP caller.example.test:5090;branch=z9hG4bK-caller;ext=leave"
	for _, groupName := range []string{"Via", "v"} {
		t.Run(groupName, func(t *testing.T) {
			m, err := sip.NewResponse(202, []byte("Accepted"))
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range []struct{ name, value string }{
				{"X-Before", "track"},
				{groupName, first + ", " + second},
				{"X-After", "keep"},
				{"Via", third},
			} {
				field, err := sip.NewGenericHeader([]byte(row.name), []byte(row.value))
				if err != nil {
					t.Fatal(err)
				}
				if err := m.AppendHeader(field); err != nil {
					t.Fatal(err)
				}
			}
			if h, _ := m.HeaderAt(1); h.Type() != sip.HeaderGeneric {
				t.Fatal("fixture did not include a grouped generic Via row")
			}
			removed, found, err := m.RemoveTopVia()
			typed, ok := removed.Via()
			if err != nil || !found || !ok || string(removed.Value()) != first {
				t.Fatalf("removed first hop = %q, found %t, %v", removed.Value(), found, err)
			}
			if branch, _ := typed.Branch(); string(branch) != "z9hG4bK-ours" {
				t.Fatalf("removed Via branch = %q", branch)
			}
			var rows []string
			for i := range m.HeaderCount() {
				field, _ := m.HeaderAt(i)
				rows = append(rows, string(field.Value()))
			}
			if want := []string{"track", second, "keep", third}; !slices.Equal(rows, want) {
				t.Fatalf("rows after removing one logical Via = %q; want %q", rows, want)
			}
		})
	}
}

func TestForwardingMalformedViaGroupLeavesMessageIntact(t *testing.T) {
	const via = "SIP/2.0/UDP proxy.example.test;branch=z9hG4bK-ours, malformed"
	m, err := sip.NewResponse(200, []byte("OK"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := sip.NewGenericHeader([]byte("v"), []byte(via))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(h); err != nil {
		t.Fatal(err)
	}
	if _, found, err := m.RemoveTopVia(); err == nil || found {
		t.Fatalf("removing malformed group returned found %t, %v", found, err)
	}
	remaining, present := m.HeaderAt(0)
	if !present || m.HeaderCount() != 1 || !strings.EqualFold(string(remaining.WireName()), "v") || string(remaining.Value()) != via {
		t.Fatalf("malformed original changed to %q %q", remaining.WireName(), remaining.Value())
	}
}
