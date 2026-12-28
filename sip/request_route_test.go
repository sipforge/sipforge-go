package sip_test

import (
	"bytes"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func addRouteTestGeneric(t *testing.T, m *sip.Message, name, value string) {
	t.Helper()
	row, err := sip.NewGenericHeader([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(row); err != nil {
		t.Fatal(err)
	}
}

func TestRequestRouteGenericGroupRewriteRestoresAroundUnrelatedEdits(t *testing.T) {
	const group = "<sip:strict.example.test>;opaque=value, <sip:loose.example.test;lr>"
	m, err := sip.Parse([]byte("OPTIONS sips:target.example.test SIP/2.0\r\nX-Before: present\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	addRouteTestGeneric(t, m, "rOuTe", group)
	addRouteTestGeneric(t, m, "X-After", "preserved")
	first, ok, err := m.FirstRoute()
	if err != nil || !ok || first.Type() != sip.HeaderRoute || string(first.Value()) != "<sip:strict.example.test>;opaque=value" {
		t.Fatalf("first generic Route projected as %q, present %t, error %v", first.Value(), ok, err)
	}
	original := m.RequestURI()
	rewrite, err := m.RewriteStrictRoute()
	if err != nil || !rewrite.Intact() || m.RequestURI().Scheme() != "sip" || !m.RequiresSecureRoute() {
		t.Fatalf("strict rewrite = %v, target = %v, secure = %t", err, m.RequestURI().Scheme(), m.RequiresSecureRoute())
	}
	clone, err := m.Clone()
	if err != nil || !clone.RequiresSecureRoute() {
		t.Fatalf("clone of rewritten target lost secure routing, error %v", err)
	}
	first, ok, err = m.FirstRoute()
	if err != nil || !ok || string(first.Value()) != "<sip:loose.example.test;lr>" {
		t.Fatalf("remaining first Route = %q, present %t, error %v", first.Value(), ok, err)
	}
	tail, _ := m.HeaderAt(m.HeaderCount() - 1)
	address, ok := tail.Address()
	if !ok || !address.URI().Match(original, sip.SIPURIMatchOptions{}) {
		t.Fatalf("trailing Route does not preserve old target: %q", tail.Value())
	}
	if _, removed, err := m.RemoveHeaderByType(sip.HeaderGeneric, 0); err != nil || !removed || !rewrite.Intact() {
		t.Fatalf("unrelated header removal = %t, %v, intact %t", removed, err, rewrite.Intact())
	}
	addRouteTestGeneric(t, m, "X-Later", "new")
	if restored, err := rewrite.Restore(); err != nil || !restored || !m.RequestURI().Match(original, sip.SIPURIMatchOptions{}) {
		t.Fatalf("route restoration = %t, %v", restored, err)
	}
	row, _ := m.HeaderAt(0)
	if row.Type() != sip.HeaderGeneric || string(row.WireName()) != "rOuTe" || string(row.Value()) != group || m.HeaderCount() != 3 {
		t.Fatalf("restored generic Route = %q: %q (headers %d)", row.WireName(), row.Value(), m.HeaderCount())
	}
	if _, _, ok := m.FindHeaderByName([]byte("X-Later"), nil, 0); !ok {
		t.Fatal("restoration dropped unrelated appended header")
	}
	if restored, err := rewrite.Restore(); err != nil || restored || rewrite.Intact() {
		t.Fatalf("second restoration = %t, %v", restored, err)
	}
}

func TestRequestRouteGenericMalformedRemainderKeepsFirstSecureAndRewriteAtomic(t *testing.T) {
	for _, rest := range []string{"", "malformed"} {
		t.Run("suffix="+rest, func(t *testing.T) {
			m, err := sip.Parse([]byte("OPTIONS sip:target.example.test SIP/2.0\r\n\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			value := "<sips:strict.example.test>, " + rest
			addRouteTestGeneric(t, m, "Route", value)
			if !m.RequiresSecureRoute() {
				t.Fatal("a malformed later value concealed the first SIPS Route")
			}
			if rewrite, err := m.RewriteStrictRoute(); err == nil || rewrite != nil {
				t.Fatalf("malformed group rewrite = %v, %v", rewrite, err)
			}
			row, _ := m.HeaderAt(0)
			if m.HeaderCount() != 1 || string(row.Value()) != value || m.RequestURI().Scheme() != "sip" {
				t.Fatal("failed rewrite changed original request")
			}
		})
	}
}

func TestRequestRouteHiddenGenericGroupIsOnlyOmittedInOwnedMessageWire(t *testing.T) {
	m, err := sip.Parse([]byte("OPTIONS sip:target.example.test SIP/2.0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	const group = "<sip:hidden.example.test;HiDe>, <sips:visible.example.test;lr>"
	addRouteTestGeneric(t, m, "Route", group)
	if m.RequiresSecureRoute() || !m.RequiresSecureRouteAfterFirstRouteOmitted(false) {
		t.Fatal("projection did not require a secure hop for the first emitted Route")
	}
	write := func(m *sip.Message) []byte {
		t.Helper()
		n, err := m.RequiredCapacity()
		if err != nil {
			t.Fatal(err)
		}
		wire := make([]byte, n)
		if written, err := m.WriteToBuffer(wire); err != nil || written != n {
			t.Fatalf("writer returned %d, %v for capacity %d", written, err, n)
		}
		return wire
	}
	before := write(m)
	if err := m.HideFirstRoute(); err != nil {
		t.Fatal(err)
	}
	after := write(m)
	if !bytes.Contains(before, []byte("hidden.example.test")) || bytes.Contains(after, []byte("hidden.example.test")) ||
		!bytes.Contains(after, []byte("Route: <sips:visible.example.test;lr>\r\n")) || !m.RequiresSecureRoute() {
		t.Fatalf("wire hiding before = %q, after = %q", before, after)
	}
	row, _ := m.HeaderAt(0)
	if string(row.Value()) != group {
		t.Fatalf("hidden mark changed visible Route values: %q", row.Value())
	}
	clone, err := m.Clone()
	if err != nil || !bytes.Equal(write(clone), after) {
		t.Fatalf("clone lost local hidden mark, error %v", err)
	}
	parsed, err := sip.Parse(after)
	if err != nil {
		t.Fatal(err)
	}
	if err := parsed.AppendHeader(row); err != nil || !bytes.Contains(write(parsed), []byte("hidden.example.test")) {
		t.Fatalf("borrowed header transferred a message-local mark, error %v", err)
	}
}

func TestRequestRouteRequiresSecureAfterMultipleTypedOmissions(t *testing.T) {
	wire := "OPTIONS sip:target.example.test SIP/2.0\r\nX-Before: present\r\n" +
		"Route: <sip:hidden-old.example.test;hide>, <sips:visible.example.test;lr>\r\n\r\n"
	m, err := sip.Parse([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.HideFirstRoute(); err != nil {
		t.Fatal(err)
	}
	row, _, err := sip.ParseHeaderValue([]byte("Route"), []byte("<sip:hidden-new.example.test;hide>"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceHeader(0, row); err != nil {
		t.Fatal(err)
	}
	if m.RequiresSecureRoute() || !m.RequiresSecureRouteAfterFirstRouteOmitted(false) {
		t.Fatal("projected omission did not skip the previously hidden Route")
	}
	if err := m.HideFirstRoute(); err != nil {
		t.Fatal(err)
	}
	if !m.RequiresSecureRoute() {
		t.Fatal("both local omissions concealed the first emitted SIPS Route")
	}
}

func TestRequestRouteScratchReuseInvalidatesRewrite(t *testing.T) {
	var parser sip.Parser
	var scratch sip.Scratch
	input := []byte("OPTIONS sip:target.example.test SIP/2.0\r\nRoute: <sip:strict.example.test>\r\n\r\n")
	m, err := parser.Parse(input, &scratch)
	if err != nil {
		t.Fatal(err)
	}
	rewrite, err := m.RewriteStrictRoute()
	if err != nil {
		t.Fatal(err)
	}
	view, err := parser.Parse(input, &scratch)
	if err != nil || m != view || rewrite.Intact() {
		t.Fatalf("scratch reuse kept old rewrite, parser returned %v", err)
	}
	if restored, err := rewrite.Restore(); restored || err == nil {
		t.Fatalf("stale restoration = %t, %v", restored, err)
	}
}
