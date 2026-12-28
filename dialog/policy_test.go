package dialog_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestKeyFromMessagePreservesInboundIdentity(t *testing.T) {
	const remote = "<sip:caller@example.test>;tag=Caller-A"
	const local = "<sip:callee@example.test>;tag=Callee-B"
	const untagged = "<sip:callee@example.test>"
	const callID = "Case-Sensitive@Caller.Example.test"
	for _, tc := range []struct {
		name            string
		to              string
		extra           string
		allowUntaggedTo bool
		want            dialog.Key
	}{
		{
			name: "compact fields preserve exact identity", to: local,
			want: dialog.Key{CallID: callID, LocalTag: "Callee-B", RemoteTag: "Caller-A"},
		},
		{
			name: "initial request permits an absent local tag", to: untagged, allowUntaggedTo: true,
			want: dialog.Key{CallID: callID, RemoteTag: "Caller-A"},
		},
		{name: "required local tag is absent", to: untagged},
		{name: "repeated Call-ID", to: local, extra: "Call-ID: " + callID + "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := []byte("INVITE sip:callee@example.test SIP/2.0\r\n" +
				"f: " + remote + "\r\nt: " + tc.to + "\r\ni: " + callID + "\r\n" +
				tc.extra + "CSeq: 19 INVITE\r\nContent-Length: 0\r\n\r\n")
			message := parsePolicyMessage(t, wire)
			got, err := dialog.KeyFromMessage(message, tc.allowUntaggedTo)
			if tc.want == (dialog.Key{}) {
				if !errors.Is(err, dialog.ErrInvalid) || got != tc.want {
					t.Fatalf("invalid dialog identity = %+v, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			clear(wire)
			if got != tc.want {
				t.Fatalf("owned dialog key = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRecordRoutesOwnRowsAndPreserveRoleOrder(t *testing.T) {
	const first = "<sip:proxy-a.example.test;lr>;edge=alpha"
	const second = "<sips:proxy-b.example.test;lr>;edge=beta"
	wire := []byte("SIP/2.0 200 OK\r\n" +
		"From: <sip:caller@example.test>;tag=Caller-A\r\n" +
		"To: <sip:callee@example.test>;tag=Callee-B\r\n" +
		"Call-ID: record-route@caller.example.test\r\n" +
		"CSeq: 19 INVITE\r\n" +
		"Record-Route: " + first + "\r\n" +
		"Contact: <sip:callee@target.example.test:5075>\r\n" +
		"Record-Route: " + second + "\r\n" +
		"Content-Length: 0\r\n\r\n")
	message := parsePolicyMessage(t, wire)
	originals, serverRoutes, err := dialog.RecordRoutes(message)
	if err != nil {
		t.Fatal(err)
	}
	target, clientRoutes, err := dialog.ClientRouteSet(message)
	if err != nil {
		t.Fatal(err)
	}
	if got := policyURIText(t, target); got != "sip:callee@target.example.test:5075" {
		t.Fatalf("client target = %q", got)
	}
	clear(wire)
	checkPolicyRows(t, originals, sip.HeaderRecordRoute, first, second)
	checkPolicyRows(t, serverRoutes, sip.HeaderRoute, first, second)
	checkPolicyRows(t, clientRoutes, sip.HeaderRoute, second, first)
	for i, want := range []string{"sips:proxy-b.example.test;lr", "sip:proxy-a.example.test;lr"} {
		if got := policyURIText(t, policyAddressURI(t, clientRoutes[i])); got != want {
			t.Fatalf("client route %d URI = %q, want %q", i, got, want)
		}
	}
}

func TestDialogInfoCloneOwnsSnapshotStorage(t *testing.T) {
	const to = "<sip:callee@example.test>;tag=Callee-B"
	const from = "<sip:caller@example.test>;tag=Caller-A"
	const contact = "<sip:caller@edge.example.test:5081>"
	const route = "<sip:proxy.example.test;lr>"
	wire := []byte("INVITE sip:callee@example.test SIP/2.0\r\n" +
		"From: " + from + "\r\nTo: " + to + "\r\n" +
		"Contact: " + contact + "\r\nRoute: " + route + "\r\n" +
		"Call-ID: snapshot@caller.example.test\r\n" +
		"CSeq: 19 INVITE\r\nContent-Length: 0\r\n\r\n")
	message := parsePolicyMessage(t, wire)
	local := policyHeader(t, message, sip.HeaderTo)
	remote := policyHeader(t, message, sip.HeaderFrom)
	binding := policyHeader(t, message, sip.HeaderContact)
	target := policyAddressURI(t, binding)
	info := dialog.Info{
		Key:  dialog.Key{CallID: "snapshot@caller.example.test", LocalTag: "Callee-B", RemoteTag: "Caller-A"},
		Role: transaction.ServerRole, State: dialog.Confirmed, Local: local, Remote: remote,
		Contact: binding, Target: target, Routes: []sip.Header{policyHeader(t, message, sip.HeaderRoute)},
		NextLocalCSeq: 37, RemoteCSeq: 19, HasRemoteCSeq: true,
	}

	snapshot := info.Clone()
	info.Routes[0] = sip.Header{}
	sipTarget, ok := target.AsSIPURI()
	if !ok {
		t.Fatal("fixture target is not a bare SIP URI")
	}
	if err := sipTarget.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	clear(wire)

	if snapshot.Key != info.Key || snapshot.Role != info.Role || snapshot.State != info.State ||
		snapshot.NextLocalCSeq != 37 || snapshot.RemoteCSeq != 19 || !snapshot.HasRemoteCSeq {
		t.Fatalf("copied dialog scalar fields = %+v", snapshot)
	}
	checkPolicyRows(t, []sip.Header{snapshot.Local}, sip.HeaderTo, to)
	checkPolicyRows(t, []sip.Header{snapshot.Remote}, sip.HeaderFrom, from)
	checkPolicyRows(t, []sip.Header{snapshot.Contact}, sip.HeaderContact, contact)
	checkPolicyRows(t, snapshot.Routes, sip.HeaderRoute, route)
	if got := policyURIText(t, snapshot.Target); got != "sip:caller@edge.example.test:5081" {
		t.Fatalf("copied dialog target = %q", got)
	}
	if got := policyURIText(t, policyAddressURI(t, snapshot.Routes[0])); got != "sip:proxy.example.test;lr" {
		t.Fatalf("copied dialog route URI = %q", got)
	}
}

func parsePolicyMessage(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func policyHeader(t *testing.T, message *sip.Message, kind sip.HeaderType) sip.Header {
	t.Helper()
	_, row, ok := message.FindHeaderByType(kind, 0)
	if !ok {
		t.Fatalf("fixture missing header type %v", kind)
	}
	return row
}

func policyAddressURI(t *testing.T, row sip.Header) *sip.URI {
	t.Helper()
	address, ok := row.Address()
	if !ok {
		t.Fatalf("row %q has no typed address", row.Name())
	}
	return address.URI()
}

func checkPolicyRows(t *testing.T, rows []sip.Header, kind sip.HeaderType, want ...string) {
	t.Helper()
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d", len(rows), len(want))
	}
	for i, expected := range want {
		if got := string(rows[i].Value()); rows[i].Type() != kind || got != expected {
			t.Fatalf("row %d kind %v value %q, want kind %v value %q", i, rows[i].Type(), got, kind, expected)
		}
	}
}

func policyURIText(t *testing.T, uri *sip.URI) string {
	t.Helper()
	var dst [512]byte
	n, err := uri.WriteToBuffer(dst[:], sip.SIPURIWriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return string(dst[:n])
}
