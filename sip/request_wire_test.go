package sip_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func readRequestWireForTest(t *testing.T, message *sip.Message) []byte {
	t.Helper()
	capacity, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, capacity)
	n, err := message.WriteToBuffer(wire)
	if err != nil || n != capacity {
		t.Fatalf("write = %d, %v with capacity %d", n, err, capacity)
	}
	return wire[:n]
}

func TestStatelessRequestSIPSWireProjectionPreservesStrictRestore(t *testing.T) {
	m, err := sip.Parse([]byte("OPTIONS sips:target.example.test SIP/2.0\r\n" +
		"Route: <sip:strict.example.test>;first=value\r\n" +
		"Route: <sip:later.example.test;lr>;last=value\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	rewrite, err := m.RewriteStrictRoute()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EnableSIPSRouteWire(); err != nil {
		t.Fatal(err)
	}
	via, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/TLS via.example.test:5061;branch=z9hG4bKnew"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceTopVia(via); err != nil {
		t.Fatal(err)
	}
	if m.RequestURI().Scheme() != "sip" || !rewrite.Intact() || !m.RequiresSecureRoute() {
		t.Fatal("wire profile changed structural rewrite or lost security")
	}
	wire := readRequestWireForTest(t, m)
	for _, expected := range []string{
		"OPTIONS sips:strict.example.test SIP/2.0\r\n",
		"Route: <sips:later.example.test;lr>;last=value\r\n",
		"Route: <sips:target.example.test>\r\n",
	} {
		if !bytes.Contains(wire, []byte(expected)) {
			t.Fatalf("wire missing %q in %q", expected, wire)
		}
	}
	clone, err := m.Clone()
	if err != nil || !bytes.Equal(readRequestWireForTest(t, clone), wire) {
		t.Fatalf("clone lost the wire profile, error %v", err)
	}
	if ok, err := rewrite.Restore(); err != nil || !ok {
		t.Fatalf("restore = %t, %v", ok, err)
	}
	wire = readRequestWireForTest(t, m)
	want := "OPTIONS sips:target.example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/TLS via.example.test:5061;branch=z9hG4bKnew\r\n" +
		"Route: <sip:strict.example.test>;first=value\r\n" +
		"Route: <sip:later.example.test;lr>;last=value\r\nContent-Length: 0\r\n\r\n"
	if string(wire) != want {
		t.Fatalf("restore wire = %q; want %q", wire, want)
	}
}

func TestStatelessRequestReplaceTopViaPreservesGenericGroupAndLowerRows(t *testing.T) {
	m, err := sip.Parse([]byte("OPTIONS sip:target.example.test SIP/2.0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	addRouteTestGeneric(t, m, "v", "SIP/2.0/UDP old.example.test;branch=old, SIP/2.0/UDP lower.example.test;branch=keep;x=\"a,b\"")
	addRouteTestGeneric(t, m, "Via", "SIP/2.0/TCP last.example.test;branch=last")
	newVia, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/TCP new.example.test:5060;branch=z9hG4bKnew"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.ReplaceTopVia(newVia); err != nil {
			t.Fatal(err)
		}
	}
	wire := readRequestWireForTest(t, m)
	want := "OPTIONS sip:target.example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/TCP new.example.test:5060;branch=z9hG4bKnew\r\n" +
		"Via: SIP/2.0/UDP lower.example.test;branch=keep;x=\"a,b\"\r\n" +
		"Via: SIP/2.0/TCP last.example.test;branch=last\r\nContent-Length: 0\r\n\r\n"
	if string(wire) != want {
		t.Fatalf("wire Via sequence = %q; want %q", wire, want)
	}
}

func TestStatelessRequestFinalWireSIPSPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, target, headers, extraName, extraValue, failure string
		hide, strict                                          bool
	}{
		{
			name: "incompatible Contact for SIPS target", target: "sips:target.example.test",
			extraName: "Contact", extraValue: "<sip:plain.example.test>", failure: "requires SIPS Contact",
		},
		{
			name: "incompatible grouped Contact for loose SIPS route", target: "sip:target.example.test",
			headers: "Route: <sips:proxy.example.test;lr>\r\n", extraName: "m",
			extraValue: "<sips:good.example.test>, <sip:plain.example.test>", failure: "requires SIPS Contact",
		},
		{
			name: "strict SIPS route becomes target", target: "sip:target.example.test", strict: true,
			headers: "Route: <sips:proxy.example.test>\r\n", extraName: "Contact",
			extraValue: "<sip:plain.example.test>", failure: "requires SIPS Contact",
		},
		{
			name: "hidden first route exposes SIPS route", target: "sip:target.example.test", hide: true,
			headers:   "Route: <sip:hidden.example.test;hide>, <sips:proxy.example.test;lr>\r\n",
			extraName: "Contact", extraValue: "<sip:plain.example.test>", failure: "requires SIPS Contact",
		},
		{
			name: "TLS Via and later SIPS route allow SIP Contact", target: "sip:target.example.test",
			headers: "Via: SIP/2.0/TLS via.example.test;branch=z9hG4bKform\r\n" +
				"Route: <sip:proxy.example.test;lr>, <sips:later.example.test;lr>\r\n",
			extraName: "Contact", extraValue: "<sip:plain.example.test>",
		},
		{name: "OPTIONS without Contact", target: "sips:target.example.test"},
		{
			name: "SIPS Contact for loose SIPS route", target: "sip:target.example.test",
			headers: "Route: <sips:proxy.example.test;lr>\r\n", extraName: "Contact",
			extraValue: "<sips:contact.example.test>",
		},
		{
			name: "Request-URI transport parameter", target: "sip:target.example.test;transport=TlS",
			failure: "cannot use transport=tls",
		},
		{
			name: "escaped TLS transport in Contact", target: "sip:target.example.test",
			extraName: "Contact", extraValue: "<sip:plain.example.test;transport=%74ls>", failure: "cannot use transport=tls",
		},
		{
			name: "TLS transport in grouped Route suffix", target: "sip:target.example.test",
			extraName: "Route", extraValue: "<sip:proxy.example.test;lr>, <sip:later.example.test;transport=tls>",
			failure: "cannot use transport=tls",
		},
		{
			name: "TEL route cannot project to SIPS", target: "sips:target.example.test",
			extraName: "Route", extraValue: "<tel:+12025550123>", failure: "requires SIP or SIPS Route",
		},
		{
			name: "opaque route cannot project to SIPS", target: "sips:target.example.test",
			extraName: "Route", extraValue: "<urn:example:route>", failure: "requires SIP or SIPS Route",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := sip.Parse([]byte("OPTIONS " + tc.target + " SIP/2.0\r\n" + tc.headers + "\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.hide {
				if err := m.HideFirstRoute(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.strict {
				if _, err := m.RewriteStrictRoute(); err != nil {
					t.Fatal(err)
				}
			}
			ordinary, err := m.Clone()
			if err != nil {
				t.Fatal(err)
			}
			if err := m.EnableSIPSRouteWire(); err != nil {
				t.Fatal(err)
			}
			if tc.extraName != "" {
				// These rows are supplied after preparation, as a pre-encoding
				// hook may add or replace fields.
				addRouteTestGeneric(t, m, tc.extraName, tc.extraValue)
				addRouteTestGeneric(t, ordinary, tc.extraName, tc.extraValue)
			}
			readRequestWireForTest(t, ordinary)
			if tc.failure == "" {
				readRequestWireForTest(t, m)
				return
			}
			if n, err := m.RequiredCapacity(); err == nil || !strings.Contains(err.Error(), tc.failure) || n != 0 {
				t.Fatalf("stateless capacity = %d, %v; want %q", n, err, tc.failure)
			}
			if n, err := m.WriteToBuffer(make([]byte, 4096)); err == nil || !strings.Contains(err.Error(), tc.failure) || n != 0 {
				t.Fatalf("stateless write = %d, %v; want %q", n, err, tc.failure)
			}
		})
	}
}
func TestStatelessSIPSWildcardContactRequiresRegisterRemoval(t *testing.T) {
	for _, test := range []struct {
		name, method, expires string
		valid                 bool
	}{
		{name: "registration removal", method: "REGISTER", expires: "Expires: 0\r\n", valid: true},
		{name: "missing expiry", method: "REGISTER"},
		{name: "positive expiry", method: "REGISTER", expires: "Expires: 1\r\n"},
		{name: "other method", method: "OPTIONS", expires: "Expires: 0\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := test.method + " sips:registrar.example.test SIP/2.0\r\nContact: *\r\n" + test.expires + "\r\n"
			message, err := sip.Parse([]byte(wire))
			if err != nil {
				t.Fatal(err)
			}
			if err := message.EnableSIPSRouteWire(); err != nil {
				t.Fatal(err)
			}
			if test.valid {
				readRequestWireForTest(t, message)
				return
			}
			if n, err := message.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil || !strings.Contains(err.Error(), "wildcard Contact requires REGISTER with Expires 0") {
				t.Fatalf("write = %d, %v", n, err)
			}
		})
	}
}
