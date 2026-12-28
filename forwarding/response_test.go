package forwarding_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/transaction"
)

const forwardProxyVia = "SIP/2.0/TLS proxy.example.test;branch=z9hG4bK-forward"

func TestPrepareResponseRemovesOneLogicalVia(t *testing.T) {
	for _, tc := range []struct {
		name, vias string
		want       []string
	}{
		{name: "grouped compact Via", vias: "v: " + forwardProxyVia + ", " + forwardOriginVia + "\r\nVia: " + forwardPriorVia + "\r\n", want: []string{forwardOriginVia, forwardPriorVia}},
		{name: "local response", vias: "Via: " + forwardProxyVia + "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := responseWire(tc.vias, forwardFields)
			source := parseForwardMessage(t, wire)
			before := writeForwardMessage(t, source)
			m, next, err := forwarding.PrepareResponse(source)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(writeForwardMessage(t, source), before) {
				t.Fatal("response preparation edited source")
			}
			clear(wire)
			requireForwardValues(t, m, "Via", "v", tc.want...)
			if m.StatusCode() != 202 || string(m.ReasonPhrase()) != "Queued" || !bytes.Equal(m.Body().Bytes(), []byte{'r', 0, 'x'}) {
				t.Fatalf("prepared response lost status, reason, or body: %d %q %q", m.StatusCode(), m.ReasonPhrase(), m.Body().Bytes())
			}
			if len(tc.want) == 0 {
				if next != nil {
					t.Fatalf("local response unexpectedly has an upstream Via: %+v", next)
				}
				return
			}
			if next == nil {
				t.Fatal("prepared response lost its upstream Via")
			}
			if _, found, err := m.RemoveTopVia(); !found || err != nil {
				t.Fatalf("remove surviving Via = (%t, %v)", found, err)
			}
			if branch, _ := next.Branch(); string(branch) != "z9hG4bK-origin" || string(next.SentByHost()) != "local.example.test" {
				t.Fatalf("independent next Via changed after editing the copy: %+v", next)
			}
		})
	}
	source := parseForwardMessage(t, responseWire("", forwardFields))
	if out, next, err := forwarding.PrepareResponse(source); out != nil || next != nil || !errors.Is(err, routing.ErrInvalidRoute) {
		t.Fatalf("response without Via returned (%v, %v, %v)", out, next, err)
	}
}

func TestCaptureResponseMatchesBothLegsAndCanonicalWireIdentity(t *testing.T) {
	const branch = "z9hG4bK-forward"
	upstreamRequest := requestWire("sip:service.example.test", "Via: "+forwardOriginVia+"\r\n", "", "")
	upstream, err := forwarding.WireIdentity(parseForwardMessage(t, upstreamRequest))
	if err != nil {
		t.Fatal(err)
	}
	vias := "v: " + forwardProxyVia + ", " + forwardOriginVia + "\r\n"
	wire := requestWire("sip:service.example.test", vias, "", "")
	captured, err := forwarding.CaptureResponse(wire, branch, upstream)
	if err != nil {
		t.Fatal(err)
	}
	const annotatedProxy = "SIP/2.0/TLS PROXY.EXAMPLE.TEST:5061;received=198.51.100.27;rport=5091;branch=" + branch
	response := parseForwardMessage(t, responseWire("Via: "+annotatedProxy+"\r\nVia: "+forwardOriginVia+"\r\n", forwardFields))
	responseIdentity, err := forwarding.WireIdentity(response)
	if err != nil || responseIdentity != captured {
		t.Fatalf("response correlation changed with Via casing, default port spelling, or receive annotations: %v", err)
	}
	prepared, _, err := forwarding.PrepareResponse(response)
	if err != nil {
		t.Fatal(err)
	}
	preparedIdentity, err := forwarding.WireIdentity(prepared)
	if err != nil || preparedIdentity != upstream {
		t.Fatalf("preparing response did not restore upstream correlation: %v", err)
	}

	for _, tc := range []struct {
		name, via, fields string
	}{
		{name: "branch", via: strings.Replace(annotatedProxy, branch, branch+"-changed", 1), fields: forwardFields},
		{name: "sent-by", via: strings.Replace(annotatedProxy, "PROXY", "OTHER", 1), fields: forwardFields},
		{name: "port", via: strings.Replace(annotatedProxy, ":5061", ":5062", 1), fields: forwardFields},
		{name: "transport", via: strings.Replace(annotatedProxy, "/TLS", "/TCP", 1), fields: forwardFields},
		{name: "Call-ID", via: annotatedProxy, fields: strings.Replace(forwardFields, "fixture@", "altered@", 1)},
		{name: "CSeq number", via: annotatedProxy, fields: strings.Replace(forwardFields, "37 OPTIONS", "38 OPTIONS", 1)},
		{name: "CSeq method", via: annotatedProxy, fields: strings.Replace(forwardFields, "37 OPTIONS", "37 INVITE", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := parseForwardMessage(t, responseWire("Via: "+tc.via+"\r\n", tc.fields))
			if got, err := forwarding.WireIdentity(msg); err != nil || got == captured {
				t.Fatalf("changed %s did not invalidate correlation: %v", tc.name, err)
			}
		})
	}
	badUpstream := strings.Replace(vias, "local.example.test", "other.example.test", 1)
	for _, tc := range []struct {
		name, branch string
		wire         []byte
	}{
		{name: "wrong outgoing branch", wire: wire, branch: branch + "-changed"},
		{name: "wrong upstream Via", wire: requestWire("sip:service.example.test", badUpstream, "", ""), branch: branch},
		{name: "missing upstream Via", wire: requestWire("sip:service.example.test", "Via: "+forwardProxyVia+"\r\n", "", ""), branch: branch},
		{name: "invalid wire", wire: []byte("invalid\r\n\r\n"), branch: branch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := forwarding.CaptureResponse(tc.wire, tc.branch, upstream); !errors.Is(err, transaction.ErrInvalid) {
				t.Fatalf("mismatched capture returned %v", err)
			}
		})
	}
}

func responseWire(vias, fields string) []byte {
	return []byte("SIP/2.0 202 Queued\r\n" + vias + fields + "Content-Type: application/octet-stream\r\nContent-Length: 3\r\n\r\nr\x00x")
}
