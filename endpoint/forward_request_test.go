package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

const forwardFixtureIdentity = "From: Caller <sip:caller@example.test>;tag=caller\r\n" +
	"To: Service <sip:service@example.test>\r\n" +
	"Call-ID: forward@example.test\r\nCSeq: 37 OPTIONS\r\n"

func forwardRequestFixture(target, vias, hop string, carried bool) []byte {
	wire := fmt.Appendf(nil, "OPTIONS %s SIP/2.0\r\n%s%s", target, vias, forwardFixtureIdentity)
	if hop != "" {
		wire = fmt.Appendf(wire, "Max-Forwards: %s\r\n", hop)
	}
	if !carried {
		return append(wire, "Content-Length: 0\r\n\r\n"...)
	}
	return append(wire, "Route: <sip:first.example.test;lr>, <sip:second.example.test;lr>\r\n"+
		"Record-Route: <sip:edge-a.example.test;lr>\r\nRecord-Route: <sip:edge-b.example.test;lr>\r\n"+
		"X-Forward-Trace: carry this\r\nContent-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y"...)
}

func newForwardCopyReceiver(t *testing.T) (*Endpoint, *Transport, <-chan *ReceiveContext) {
	t.Helper()
	e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 128}})
	received := make(chan *ReceiveContext, 12)
	observe := func(in *ReceiveContext) bool {
		owned, _ := in.Clone()
		received <- owned
		return true
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "forward-copy-receiver", Priority: 10, ReceiveRequest: observe, ReceiveResponse: observe,
	})
	t.Cleanup(func() {
		_ = e.Close()
		close(received)
		for in := range received {
			if in != nil {
				in.Release()
			}
		}
	})
	return e, startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{}), received
}

func forwardReceiveFixture(t *testing.T, peer *net.UDPConn, tr *Transport, received <-chan *ReceiveContext, wire []byte) *ReceiveContext {
	t.Helper()
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	return statefulResponseTestReceive(t, received)
}

func requireForwardValues(t *testing.T, message MessageView, name string, want ...string) {
	t.Helper()
	if got := inviteACKValues(message, name); !slices.Equal(got, want) {
		t.Fatalf("%s values = %q; want %q", name, got, want)
	}
}

func releaseForwardDraft(t *testing.T, out *SendContext) {
	t.Helper()
	if out == nil {
		t.Fatal("expected prepared forwarding context")
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
}

func TestForwardRequestCopyOwnsTargetBranchAndMessage(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const target = "sip:service@example.test"
	top := "SIP/2.0/UDP " + udpEndpointTestAddr(peer).String() + ";branch=z9hG4bK-request"
	const lower = "SIP/2.0/TCP prior.example.test:5091;branch=z9hG4bK-prior;received=192.0.2.7;rport=5092;ext=carry"
	wire := forwardRequestFixture(target, "v: "+top+", "+lower+"\r\n", "7", true)
	in := forwardReceiveFixture(t, peer, tr, received, wire)
	top += ";received=127.0.0.1"
	originalVias := inviteACKValues(in.Message(), "Via")
	if !slices.Equal(originalVias, []string{top, lower}) {
		t.Fatalf("incoming Via values = %q", originalVias)
	}

	const replacement = "sip:other@replacement.example.test;transport=udp"
	targetBytes := []byte(replacement)
	uri, err := sip.ParseURI(targetBytes, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const branch = "z9hG4bK-forward-selected"
	branchBytes := []byte(branch)
	out, err := e.PrepareForwardRequest(in, ForwardRequestOptions{Target: uri, Branch: branchBytes})
	if err != nil {
		t.Fatal(err)
	}
	releaseForwardDraft(t, out)
	defaultTarget, err := e.PrepareForwardRequest(in, ForwardRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	releaseForwardDraft(t, defaultTarget)
	requireDialogIdentityURI(t, defaultTarget.Message().RequestURI(), target)
	source, err := in.Message().Clone()
	if err != nil {
		t.Fatal(err)
	}
	requireDialogIdentityURI(t, source.RequestURI(), target)
	requireForwardValues(t, in.Message(), "Via", top, lower)
	requireForwardValues(t, in.Message(), "Max-Forwards", "7")
	in.Release()
	clear(targetBytes)
	clear(branchBytes)

	m := out.Message()
	requireDialogIdentityURI(t, m.RequestURI(), replacement)
	if m.Method().Kind() != sip.MethodOptions || preparedCSeq(t, m) != 37 || !bytes.Equal(m.Body().Bytes(), []byte{'x', 0, 'y'}) {
		t.Fatalf("copied request method %s, CSeq %d, body %q", m.Method().Token(), preparedCSeq(t, m), m.Body().Bytes())
	}
	requireForwardValues(t, m, "From", "Caller <sip:caller@example.test>;tag=caller")
	requireForwardValues(t, m, "To", "Service <sip:service@example.test>")
	requireForwardValues(t, m, "Call-ID", "forward@example.test")
	requireForwardValues(t, m, "Route", "<sip:first.example.test;lr>", "<sip:second.example.test;lr>")
	requireForwardValues(t, m, "Record-Route", "<sip:edge-a.example.test;lr>", "<sip:edge-b.example.test;lr>")
	requireForwardValues(t, m, "X-Forward-Trace", "carry this")
	requireForwardValues(t, m, "Max-Forwards", "6")
	_, first, found := m.FindHeaderByType(sip.HeaderVia, 0)
	via, typed := first.Via()
	if !found || !typed {
		t.Fatalf("forwarded request has no staged typed Via: %q", first.Value())
	}
	got, present := via.Branch()
	_, hasPort := via.SentByPort()
	if !present || string(got) != branch || hasPort || len(via.SentByHost()) != 0 || len(via.Transport()) != 0 {
		t.Fatalf("staged Via = %q; want only branch %q", first.Value(), branch)
	}
	requireForwardValues(t, m, "Via", ";branch="+branch, top, lower)
	requireEndpointUDPQuiet(t, peer)
}

func TestForwardRequestBranchStableAndPreservedOnWire(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	target := "sip:" + udpEndpointTestAddr(destination).String()
	makeIncoming := func(branch string) *ReceiveContext {
		via := fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:5094;branch=%s;rport\r\n", branch)
		return forwardReceiveFixture(t, source, tr, received, forwardRequestFixture(target, via, "", false))
	}
	first := makeIncoming("z9hG4bK-origin-first")
	second := makeIncoming("z9hG4bK-origin-first")
	third := makeIncoming("z9hG4bK-origin-distinct")
	firstBranch, err := e.ForwardBranch(first)
	if err != nil {
		t.Fatal(err)
	}
	secondBranch, err := e.ForwardBranch(second)
	if err != nil {
		t.Fatal(err)
	}
	thirdBranch, err := e.ForwardBranch(third)
	if err != nil {
		t.Fatal(err)
	}
	if tail, cookie := strings.CutPrefix(string(firstBranch), "z9hG4bK"); !cookie || tail == "" ||
		!bytes.Equal(firstBranch, secondBranch) || bytes.Equal(firstBranch, thirdBranch) {
		t.Fatalf("branches for the same and distinct requests = %q, %q, %q", firstBranch, secondBranch, thirdBranch)
	}
	for i, tc := range []struct {
		in   *ReceiveContext
		opts ForwardRequestOptions
		want string
	}{
		{first, ForwardRequestOptions{}, string(firstBranch)},
		{second, ForwardRequestOptions{}, string(firstBranch)},
		{third, ForwardRequestOptions{Branch: []byte("z9hG4bK-other-leg")}, "z9hG4bK-other-leg"},
	} {
		incomingVias := inviteACKValues(tc.in.Message(), "Via")
		out, err := e.PrepareForwardRequest(tc.in, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		releaseForwardDraft(t, out)
		tc.in.Release()
		result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: tr}, nil)
		if err != nil || pending || out.Message() != nil {
			t.Fatalf("forwarded attempt %d = %+v, pending %t, %v, owned %t", i, result, pending, err, out.Message() != nil)
		}
		wire, from := readEndpointUDPTest(t, destination)
		requireStatelessPositiveCount(t, result, wire)
		pub := tr.PublishedAddr()
		if got := statelessWireVia(t, wire, "UDP", pub.Host, pub.Port, sip.ViaRPortBare); got != tc.want || from != tr.LocalAddr() {
			t.Fatalf("attempt %d uses branch %q and source %v; want %q and %v", i, got, from, tc.want, tr.LocalAddr())
		}
		sent := parseInviteACKFixture(t, wire)
		if vias := inviteACKValues(sent, "Via"); len(vias) != len(incomingVias)+1 || !slices.Equal(vias[1:], incomingVias) {
			t.Fatalf("attempt %d Via ordering = %q; want new top then %q", i, vias, incomingVias)
		}
		requireForwardValues(t, sent, "Max-Forwards", "70")
	}
}

func TestForwardRequestLegacyBranchIgnoresReceiveAnnotations(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	first := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	second := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	const via = "Via: SIP/2.0/UDP legacy.example.test:5094;rport\r\n"
	const original = "sip:original@example.test"
	inA := forwardReceiveFixture(t, first, tr, received, forwardRequestFixture(original, via, "", false))
	inB := forwardReceiveFixture(t, second, tr, received, forwardRequestFixture(original, via, "", false))
	inC := forwardReceiveFixture(t, second, tr, received, forwardRequestFixture("sip:changed@example.test", via, "", false))
	if a, b := inviteACKValues(inA.Message(), "Via"), inviteACKValues(inB.Message(), "Via"); slices.Equal(a, b) {
		t.Fatalf("legacy probes did not carry distinct observed Via values: %q, %q", a, b)
	}
	var branches []string
	for _, in := range []*ReceiveContext{inA, inB, inC} {
		branch, err := e.ForwardBranch(in)
		if err != nil {
			t.Fatal(err)
		}
		branches = append(branches, string(branch))
	}
	if tail, cookie := strings.CutPrefix(branches[0], "z9hG4bK"); !cookie || tail == "" ||
		branches[0] != branches[1] || branches[1] == branches[2] {
		t.Fatalf("legacy branches with changed annotations or target = %q", branches)
	}
}

func TestForwardRequestHopLimitAndLocal483(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	target := "sip:" + udpEndpointTestAddr(destination).String()
	via := fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bK-hop-limit;rport\r\n", udpEndpointTestAddr(source))
	for _, tc := range []struct{ name, incoming, expected string }{
		{"default", "", "70"}, {"last hop", "1", "0"}, {"exhausted", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := forwardReceiveFixture(t, source, tr, received, forwardRequestFixture(target, via, tc.incoming, false))
			out, err := e.PrepareForwardRequest(in, ForwardRequestOptions{})
			if tc.expected != "" {
				if err != nil {
					t.Fatal(err)
				}
				releaseForwardDraft(t, out)
				requireForwardValues(t, out.Message(), "Max-Forwards", tc.expected)
			} else {
				if out != nil || !errors.Is(err, ErrForwardHopLimit) {
					if out != nil {
						out.Release()
					}
					t.Fatalf("exhausted request preparation = %v, %v; want ErrForwardHopLimit", out, err)
				}
				result, pending, err := e.Respond(t.Context(), in, 483, "", nil, nil, ResponseSendOptions{}, nil)
				if err != nil || pending {
					t.Fatalf("local hop refusal = %+v, pending %t, %v", result, pending, err)
				}
				wire, from := readEndpointUDPTest(t, source)
				requireStatelessPositiveCount(t, result, wire)
				if got := parseInviteACKFixture(t, wire); got.StatusCode() != 483 || from != tr.LocalAddr() {
					t.Fatalf("hop refusal = %d from %v; want 483 from %v", got.StatusCode(), from, tr.LocalAddr())
				}
			}
			var want []string
			if tc.incoming != "" {
				want = []string{tc.incoming}
			}
			requireForwardValues(t, in.Message(), "Max-Forwards", want...)
		})
	}
	requireEndpointUDPQuiet(t, destination)
}

func TestForwardStatelessRequestRejectsTransmitBranchEdits(t *testing.T) {
	e, tr, received := newForwardCopyReceiver(t)
	source := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	target := "sip:" + udpEndpointTestAddr(destination).String()
	via := fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bK-branch-hook;rport\r\n", udpEndpointTestAddr(source))
	in := forwardReceiveFixture(t, source, tr, received, forwardRequestFixture(target, via, "4", false))
	const branch = "z9hG4bK-forward-branch-hook"
	var edit func(*sip.Message) error
	registerEndpointDispatchTest(t, e, Module{
		Name: "change-forwarded-branch", TransmitRequest: func(out *SendContext) error {
			if edit != nil {
				return edit(out.Message())
			}
			return nil
		},
	})
	for _, tc := range []struct {
		name string
		edit func(*sip.Message) error
	}{
		{"replace branch", func(message *sip.Message) error { return message.SetTopViaBranch([]byte("z9hG4bK-changed")) }},
		{"remove branch", (*sip.Message).ClearTopViaBranch},
		{"retain branch", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edit = tc.edit
			out, err := e.PrepareForwardRequest(in, ForwardRequestOptions{Branch: []byte(branch)})
			if err != nil {
				t.Fatal(err)
			}
			releaseForwardDraft(t, out)
			completions := make(chan StatelessResult, 2)
			result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: tr}, func(_ *SendContext, result StatelessResult) bool {
				completions <- result
				return false
			})
			if err != nil || pending || out.Message() != nil {
				t.Fatalf("stateless submission = %+v, pending %t, %v, caller owns %t", result, pending, err, out.Message() != nil)
			}
			completed := endpointAwait(t, completions)
			endpointQuiet(t, completions)
			if tc.edit != nil {
				if !errors.Is(result.Err, ErrInvalidTransaction) || !errors.Is(completed.Err, ErrInvalidTransaction) ||
					result.Count != 0 || completed.Count != 0 {
					t.Fatalf("edited branch local result = %+v and completion %+v; want refusal before writing", result, completed)
				}
				requireEndpointUDPQuiet(t, destination)
				return
			}
			wire, from := readEndpointUDPTest(t, destination)
			requireStatelessPositiveCount(t, result, wire)
			requireStatelessPositiveCount(t, completed.TransportSendResult, wire)
			pub := tr.PublishedAddr()
			if got := statelessWireVia(t, wire, "UDP", pub.Host, pub.Port, sip.ViaRPortBare); got != branch || from != tr.LocalAddr() {
				t.Fatalf("unchanged branch = %q from %v; want %q from %v", got, from, branch, tr.LocalAddr())
			}
		})
	}
}
