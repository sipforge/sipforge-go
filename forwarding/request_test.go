package forwarding_test

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

const (
	forwardOriginVia = "SIP/2.0/UDP local.example.test:5075;branch=z9hG4bK-origin"
	forwardPriorVia  = "SIP/2.0/TCP prior.example.test;branch=z9hG4bK-prior;ext=value"
	forwardFields    = "From: <sip:caller@example.test>;tag=caller\r\n" +
		"To: <sip:service@example.test>\r\n" +
		"Call-ID: fixture@example.test\r\nCSeq: 37 OPTIONS\r\n"
)

func TestRequestPlanProjectsIndependentRequestAndViaOrder(t *testing.T) {
	const originalTarget = "sip:service.example.test"
	const replacement = "sip:replacement.example.test;transport=tcp"
	const branch = "z9hG4bK-projected"
	wire := requestWire(originalTarget, "v: "+forwardOriginVia+", "+forwardPriorVia+"\r\n",
		"Max-Forwards: 7\r\nRoute: <sip:one.example.test;lr>, <sip:two.example.test;lr>\r\nContent-Type: application/octet-stream\r\n",
		"v\x00\x00")
	source := parseForwardMessage(t, wire)
	before := writeForwardMessage(t, source)
	targetText := []byte(replacement)
	target, err := sip.ParseURI(targetText, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := forwarding.PlanRequest(source, target)
	if err != nil || plan.OriginalScheme() != "sip" {
		t.Fatalf("plan = (%q scheme, %v)", plan.OriginalScheme(), err)
	}
	fields := plan.Fields()
	if fields.Sequence != 37 || string(fields.CallID) != "fixture@example.test" || fields.Via == nil || string(fields.Via.SentByHost()) != "local.example.test" {
		t.Fatalf("plan fields = %+v", fields)
	}

	branchText := []byte(branch)
	out, err := plan.Project(branchText)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(writeForwardMessage(t, source), before) {
		t.Fatal("projection changed the source request")
	}
	clear(wire)
	clear(targetText)
	clear(branchText)
	requireForwardTarget(t, out, replacement)
	requireForwardValues(t, out, "Via", "v", ";branch="+branch, forwardOriginVia, forwardPriorVia)
	requireForwardValues(t, out, "Route", "", "<sip:one.example.test;lr>", "<sip:two.example.test;lr>")
	requireForwardValues(t, out, "Max-Forwards", "", "6")
	if !bytes.Equal(out.Body().Bytes(), []byte{'v', 0, 0}) {
		t.Fatalf("projected body = %q", out.Body().Bytes())
	}
	if err := forwarding.ValidateBranch(out, "wrong"); err == nil {
		t.Fatal("changed expected branch was accepted")
	}
	// The draft carries a branch-only Via. A transmit operation would supply
	// the local transport and sent-by before the final wire validation.
	via, err := sip.ParseHeaderList(nil, []byte("Via: SIP/2.0/TCP forward.example.test;branch="+branch+"\r\n"), sip.HeaderListOptions{StopOnError: true})
	if err != nil || len(via) != 1 {
		t.Fatalf("parse test Via = (%v, %v)", via, err)
	}
	if err := out.ReplaceTopVia(via[0]); err != nil {
		t.Fatal(err)
	}
	if err := forwarding.ValidateBranch(out, branch); err != nil {
		t.Fatalf("correct outgoing branch refused: %v", err)
	}
	requireForwardValues(t, out, "Via", "v", "SIP/2.0/TCP forward.example.test;branch="+branch, forwardOriginVia, forwardPriorVia)
}

func TestRequestPlanHopLimitAndSchemeValidation(t *testing.T) {
	for _, tc := range []struct {
		name, original, replacement, hops string
		wantHops                          string
		wantErr                           error
	}{
		{name: "default hop limit", original: "sip:service.example.test", wantHops: "70"},
		{name: "last permissible hop", original: "sip:service.example.test", hops: "Max-Forwards: 1\r\n", wantHops: "0"},
		{name: "exhausted hop limit", original: "sip:service.example.test", hops: "Max-Forwards: 0\r\n", wantErr: forwarding.ErrHopLimit},
		{name: "secure replacement", original: "sips:service.example.test", replacement: "sips:edge.example.test", wantHops: "70"},
		{name: "reject secure downgrade", original: "sips:service.example.test", replacement: "sip:edge.example.test;transport=tls", wantErr: routing.ErrInvalidRoute},
		{name: "reject insecure scheme change", original: "sip:service.example.test", replacement: "sips:edge.example.test", wantErr: routing.ErrInvalidRoute},
		{name: "TLS selection retains SIP scheme", original: "sip:service.example.test", replacement: "sip:edge.example.test;transport=tls", wantHops: "70"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := parseForwardMessage(t, requestWire(tc.original, "Via: "+forwardOriginVia+"\r\n", tc.hops, ""))
			before := writeForwardMessage(t, source)
			var replacement *sip.URI
			if tc.replacement != "" {
				var err error
				replacement, err = sip.ParseURI([]byte(tc.replacement), sip.URIParseOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			plan, err := forwarding.PlanRequest(source, replacement)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("plan = %v, want %v", err, tc.wantErr)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				out, err := plan.Project([]byte("z9hG4bK-limit"))
				if err != nil {
					t.Fatal(err)
				}
				want := tc.original
				if tc.replacement != "" {
					want = tc.replacement
				}
				requireForwardTarget(t, out, want)
				requireForwardValues(t, out, "Max-Forwards", "", tc.wantHops)
			}
			if !bytes.Equal(writeForwardMessage(t, source), before) {
				t.Fatal("planning or projecting changed the input request")
			}
		})
	}
}

func TestDeriveBranchFollowsCookieAndLegacyMatching(t *testing.T) {
	const key = "test forwarding key"
	derive := func(target, via, sequence string) []byte {
		t.Helper()
		wire := requestWire(target, "Via: "+via+"\r\n", "", "")
		wire = bytes.Replace(wire, []byte("37 OPTIONS"), []byte(sequence+" OPTIONS"), 1)
		request := parseForwardMessage(t, wire)
		fields, err := forwarding.ReadRequestFields(request)
		if err != nil {
			t.Fatal(err)
		}
		branch, err := forwarding.DeriveBranch([]byte(key), request, fields)
		if err != nil || !bytes.HasPrefix(branch, []byte(transaction.BranchCookie)) {
			t.Fatalf("derived branch = (%q, %v)", branch, err)
		}
		return branch
	}
	const a = "sip:service.example.test"
	const b = "sip:second.example.test"
	cookie := derive(a, forwardOriginVia, "37")
	if equivalent := derive(b, forwardOriginVia+";received=198.51.100.1;rport=5091", "38"); !bytes.Equal(equivalent, cookie) {
		t.Fatal("cookie-based branch changed for the same incoming branch")
	}
	if different := derive(a, strings.Replace(forwardOriginVia, "-origin", "-other", 1), "37"); bytes.Equal(different, cookie) {
		t.Fatal("distinct cookie branches did not select distinct outgoing branches")
	}

	legacy := "SIP/2.0/UDP Local.Example.test:5075;branch=legacy;ext=carry"
	first := derive(a, legacy+";rport", "37")
	if equivalent := derive(a, strings.Replace(legacy, "Local.Example", "local.example", 1)+";received=198.51.100.1;rport=5091", "37"); !bytes.Equal(equivalent, first) {
		t.Fatal("legacy branch changed with sent-by casing and receive annotations")
	}
	if different := derive(b, legacy, "37"); bytes.Equal(different, first) {
		t.Fatal("legacy branch failed to distinguish different targets")
	}
	if different := derive(a, legacy, "38"); bytes.Equal(different, first) {
		t.Fatal("legacy branch failed to distinguish different CSeq numbers")
	}
}

func requestWire(target, vias, headers, body string) []byte {
	return []byte("OPTIONS " + target + " SIP/2.0\r\n" + vias + forwardFields + headers + "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)
}

func parseForwardMessage(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	m, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func writeForwardMessage(t *testing.T, m *sip.Message) []byte {
	t.Helper()
	n, err := m.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, n)
	n, err = m.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	return wire[:n]
}

func requireForwardTarget(t *testing.T, m *sip.Message, want string) {
	t.Helper()
	got, err := m.RequestTargetText()
	if err != nil || string(got) != want {
		t.Fatalf("target = (%q, %v), want %q", got, err, want)
	}
}

func requireForwardValues(t *testing.T, m *sip.Message, name, compact string, want ...string) {
	t.Helper()
	var got []string
	var index int
	for {
		next, header, found := m.FindHeaderByName([]byte(name), []byte(compact), index)
		if !found {
			break
		}
		got = append(got, string(header.Value()))
		index = next + 1
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", name, got, want)
	}
}
