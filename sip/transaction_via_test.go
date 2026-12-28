package sip_test

import (
	"bytes"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestTransactionViaStagedBranchRequiresSentByForWire(t *testing.T) {
	m, err := sip.Parse([]byte("OPTIONS sip:target.example.test SIP/2.0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	branch := []byte("z9hG4bKstaged")
	if err := m.SetTopViaBranch(branch); err != nil {
		t.Fatal(err)
	}
	clear(branch)
	row, _ := m.HeaderAt(0)
	via, ok := row.Via()
	got, present := via.Branch()
	if !ok || !present || string(got) != "z9hG4bKstaged" || len(via.SentByHost()) != 0 {
		t.Fatalf("staged Via branch = %q, has branch %t, sent-by %q", got, present, via.SentByHost())
	}
	if _, err := m.RequiredCapacity(); err == nil {
		t.Fatal("sizing accepted a staged Via without a sent-by")
	}
	if count, err := m.WriteToBuffer(make([]byte, 4096)); err == nil || count != 0 {
		t.Fatalf("write of staged Via = %d, %v", count, err)
	}
	filled, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/UDP via.example.test:5060;branch=z9hG4bKstaged"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceTopVia(filled); err != nil {
		t.Fatal(err)
	}
	if wire := readRequestWireForTest(t, m); !bytes.Contains(wire, []byte("Via: SIP/2.0/UDP via.example.test:5060;branch=z9hG4bKstaged\r\n")) {
		t.Fatalf("filled Via wire = %q", wire)
	}
}

func TestTransactionViaSetsOnlyTopBranchOfGenericGroup(t *testing.T) {
	m, err := sip.Parse([]byte("OPTIONS sip:target.example.test SIP/2.0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	addRouteTestGeneric(t, m, "v", "SIP/2.0/TCP via.example.test;rport, SIP/2.0/UDP lower.example.test;branch=keep")
	if err := m.SetTopViaBranch([]byte("z9hG4bKfirst")); err != nil {
		t.Fatal(err)
	}
	if err := m.SetTopViaBranch([]byte("z9hG4bKchanged")); err != nil {
		t.Fatal(err)
	}
	wire := readRequestWireForTest(t, m)
	want := "OPTIONS sip:target.example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/TCP via.example.test;rport;branch=z9hG4bKchanged\r\n" +
		"Via: SIP/2.0/UDP lower.example.test;branch=keep\r\nContent-Length: 0\r\n\r\n"
	if string(wire) != want {
		t.Fatalf("staged top Via wire = %q; want %q", wire, want)
	}
}
