package sip_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

// Header views are read-only. Compare their addresses without mutating them
// to verify that owned copies have disjoint name/value spans and no shared
// bytes with another owned copy or the borrowed source.
func requireDisjointHeaderSpans(t *testing.T, headers ...sip.Header) {
	t.Helper()
	seen := make(map[*byte]string)
	for i, h := range headers {
		for _, span := range []struct {
			label string
			data  []byte
		}{{"wire name", h.WireName()}, {"value", h.Value()}} {
			if cap(span.data) != len(span.data) {
				t.Fatalf("header %d %s capacity %d exceeds length %d", i, span.label, cap(span.data), len(span.data))
			}
			for j := range span.data {
				address := &span.data[j]
				if prior, exists := seen[address]; exists {
					t.Fatalf("header %d %s byte %d aliases %s", i, span.label, j, prior)
				}
				seen[address] = fmt.Sprintf("header %d %s byte %d", i, span.label, j)
			}
		}
	}
}

func allocationResponse(t *testing.T) *sip.Message {
	t.Helper()
	m, err := sip.NewResponse(200, []byte("OK"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMessageAllocationOwnedCopiesFromOverlappingHeaderSpans(t *testing.T) {
	// Both spans contain valid generic header bytes and deliberately overlap.
	input := []byte("X-Overlap-extra")
	name, value := input[:len("X-Overlap")], input[len("X-"):]
	borrowed, err := sip.BorrowGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := sip.NewGenericHeader(name, value)
	if err != nil {
		t.Fatal(err)
	}
	cloned := borrowed.Clone()
	m := allocationResponse(t)
	if err := m.AppendHeader(borrowed); err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(owned); err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceHeader(1, borrowed); err != nil {
		t.Fatal(err)
	}
	messageClone, err := m.Clone()
	if err != nil {
		t.Fatal(err)
	}
	clear(input)
	all := []sip.Header{owned, cloned}
	for _, message := range []*sip.Message{m, messageClone} {
		for i := range message.HeaderCount() {
			h, _ := message.HeaderAt(i)
			all = append(all, h)
		}
	}
	for _, h := range all {
		if h.Type() != sip.HeaderGeneric || string(h.Name()) != "X-Overlap" || string(h.WireName()) != "X-Overlap" || string(h.Value()) != "Overlap-extra" {
			t.Fatalf("owned overlapping row = %q: %q, type %v", h.WireName(), h.Value(), h.Type())
		}
	}
	requireDisjointHeaderSpans(t, all...)
	// The copied bytes cannot overlap the released source buffer either.
	for _, h := range all {
		for _, view := range [][]byte{h.WireName(), h.Value()} {
			for i := range view {
				for j := range input {
					if &view[i] == &input[j] {
						t.Fatal("owned header refers to released input storage")
					}
				}
			}
		}
	}
	const wire = "SIP/2.0 200 OK\r\nX-Overlap: Overlap-extra\r\nX-Overlap: Overlap-extra\r\nContent-Length: 0\r\n\r\n"
	requireMessageWire(t, m, wire)
	requireMessageWire(t, messageClone, wire)
}

func TestMessageAllocationPreservesNilAndEmptyHeaderValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value []byte
	}{{"nil", nil}, {"non-nil empty", make([]byte, 0, 8)}} {
		t.Run(tc.name, func(t *testing.T) {
			name := []byte("X-Empty")
			borrowed, err := sip.BorrowGenericHeader(name, tc.value)
			if err != nil {
				t.Fatal(err)
			}
			owned, err := sip.NewGenericHeader(name, tc.value)
			if err != nil {
				t.Fatal(err)
			}
			cloned := borrowed.Clone()
			m := allocationResponse(t)
			if err := m.AppendHeader(borrowed); err != nil {
				t.Fatal(err)
			}
			if err := m.AppendHeader(owned); err != nil {
				t.Fatal(err)
			}
			if err := m.ReplaceHeader(1, borrowed); err != nil {
				t.Fatal(err)
			}
			copy, err := m.Clone()
			if err != nil {
				t.Fatal(err)
			}
			clear(name)
			headers := []sip.Header{owned, cloned}
			for _, message := range []*sip.Message{m, copy} {
				for i := range message.HeaderCount() {
					h, _ := message.HeaderAt(i)
					headers = append(headers, h)
				}
				requireMessageWire(t, message, "SIP/2.0 200 OK\r\nX-Empty: \r\nX-Empty: \r\nContent-Length: 0\r\n\r\n")
			}
			for _, h := range headers {
				value := h.Value()
				if (value == nil) != (tc.value == nil) || len(value) != 0 || cap(value) != 0 || h.Type() != sip.HeaderGeneric || string(h.WireName()) != "X-Empty" {
					t.Fatalf("copied header %q has value %#v, capacity %d; want %s", h.WireName(), value, cap(value), tc.name)
				}
			}
			requireDisjointHeaderSpans(t, headers...)
		})
	}
}

func TestMessageAllocationConstructedRowsGrowAndPreserveOrder(t *testing.T) {
	m := allocationResponse(t)
	const count = 40
	var rows []string
	name := []byte("X-Sequence")
	value := make([]byte, 0, 32)
	for i := range count {
		if i%2 == 0 {
			copy(name, "X-Sequence")
		} else {
			copy(name, "x-sequence")
		}
		value = fmt.Appendf(value[:0], "item-%02d, counted", i)
		h, err := sip.BorrowGenericHeader(name, value)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, string(name)+": "+string(value)+"\r\n")
		if err := m.AppendHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	clear(name)
	clear(value)
	wire := func(rows []string) string {
		return "SIP/2.0 200 OK\r\n" + strings.Join(rows, "") + "Content-Length: 0\r\n\r\n"
	}
	if m.HeaderCount() != count {
		t.Fatalf("constructed message has %d rows; want %d", m.HeaderCount(), count)
	}
	for i, row := range rows {
		index, h, found := m.FindHeaderByName([]byte("X-SEQUENCE"), nil, i)
		if !found || index != i || h.Type() != sip.HeaderGeneric || string(h.WireName())+": "+string(h.Value())+"\r\n" != row {
			t.Fatalf("ordered row %d = %d, %q: %q; want %q", i, index, h.WireName(), h.Value(), row)
		}
	}
	copy, err := m.Clone()
	if err != nil {
		t.Fatal(err)
	}
	original := wire(rows)
	requireMessageWire(t, m, original)
	if err := m.ReplaceHeader(19, routingHeader(t, "X-New", "replacement")); err != nil {
		t.Fatal(err)
	}
	rows[19] = "X-New: replacement\r\n"
	if removed, found, err := m.RemoveHeaderByType(sip.HeaderGeneric, count-1); err != nil || !found || string(removed.Value()) != "item-39, counted" {
		t.Fatalf("remove last row = %q, %t, %v", removed.Value(), found, err)
	}
	rows = rows[:count-1]
	requireMessageWire(t, m, wire(rows))
	requireMessageWire(t, copy, original)
}

func TestMessageAllocationTypedCopiesSurviveScratchAndInputReuse(t *testing.T) {
	const input = "SIP/2.0 200 OK\r\n" +
		"v: SIP/2.0/TCP alpha.example.net:5090;branch=z9hG4bK-typed,\r\n\tSIP/2.0/UDP beta.example.net;rport=5091\r\n" +
		"m: <sip:alice@example.net>;q=0.25;expires=60\r\n" +
		"CSeq: 99 OPTIONS\r\nk: timer, 100rel\r\n" +
		"rEtRy-AfTeR: 15 (busy);duration=30\r\n" +
		"WWW-Authenticate: Digest realm=\"example.net\", nonce=\"fixture-nonce\", algorithm=SHA-256\r\n" +
		"Proxy-Authenticate: Bearer realm=\"proxy.example.net\", scope=\"sip:voice\"\r\n" +
		"X-Trace: first,\r\n\tsecond\r\n\r\n"
	source := []byte(input)
	var parser sip.Parser
	var scratch sip.Scratch
	parsed, err := parser.Parse(source, &scratch)
	if err != nil {
		t.Fatal(err)
	}
	expected := []struct {
		kind                   sip.HeaderType
		name, canonical, value string
	}{
		{sip.HeaderVia, "v", "Via", "SIP/2.0/TCP alpha.example.net:5090;branch=z9hG4bK-typed"},
		{sip.HeaderVia, "v", "Via", "SIP/2.0/UDP beta.example.net;rport=5091"},
		{sip.HeaderContact, "m", "Contact", "<sip:alice@example.net>;q=0.25;expires=60"},
		{sip.HeaderCSeq, "CSeq", "CSeq", "99 OPTIONS"},
		{sip.HeaderSupported, "k", "Supported", "timer, 100rel"},
		{sip.HeaderRetryAfter, "rEtRy-AfTeR", "Retry-After", "15 (busy);duration=30"},
		{sip.HeaderWWWAuthenticate, "WWW-Authenticate", "WWW-Authenticate", `Digest realm="example.net", nonce="fixture-nonce", algorithm=SHA-256`},
		{sip.HeaderProxyAuthenticate, "Proxy-Authenticate", "Proxy-Authenticate", `Bearer realm="proxy.example.net", scope="sip:voice"`},
		{sip.HeaderGeneric, "X-Trace", "X-Trace", "first, second"},
	}
	if parsed.HeaderCount() != len(expected) {
		t.Fatalf("parsed %d rows; want %d", parsed.HeaderCount(), len(expected))
	}
	messageCopy, err := parsed.Clone()
	if err != nil {
		t.Fatal(err)
	}
	appended, replaced := allocationResponse(t), allocationResponse(t)
	placeholder := routingHeader(t, "X-Placeholder", "remove")
	var headers []sip.Header
	for i := range parsed.HeaderCount() {
		h, _ := parsed.HeaderAt(i)
		headers = append(headers, h.Clone())
		if err := appended.AppendHeader(h); err != nil {
			t.Fatal(err)
		}
		if err := replaced.AppendHeader(placeholder); err != nil {
			t.Fatal(err)
		}
		if err := replaced.ReplaceHeader(i, h); err != nil {
			t.Fatal(err)
		}
	}
	later := strings.ReplaceAll(input, "example.net", "changed.net")
	clear(source)
	copy(source, later)
	if _, err := parser.Parse(source, &scratch); err != nil {
		t.Fatal(err)
	}
	clear(source)
	var wire strings.Builder
	wire.WriteString("SIP/2.0 200 OK\r\n")
	for _, want := range expected {
		fmt.Fprintf(&wire, "%s: %s\r\n", want.canonical, want.value)
	}
	wire.WriteString("Content-Length: 0\r\n\r\n")
	for _, message := range []*sip.Message{messageCopy, appended, replaced} {
		requireMessageWire(t, message, wire.String())
		for i := range message.HeaderCount() {
			h, _ := message.HeaderAt(i)
			headers = append(headers, h)
		}
	}
	for i, h := range headers {
		want := expected[i%len(expected)]
		if h.Type() != want.kind || string(h.WireName()) != want.name || string(h.Value()) != want.value {
			t.Fatalf("copied row %d = %q: %q, type %v; want %+v", i, h.WireName(), h.Value(), h.Type(), want)
		}
		requireRoutingWire(t, h, want.canonical+": "+want.value)
		switch h.Type() {
		case sip.HeaderVia:
			via := routingVia(t, h)
			if strings.Contains(want.value, "alpha") {
				branch, hasBranch := via.Branch()
				port, hasPort := via.SentByPort()
				if string(via.SentByHost()) != "alpha.example.net" || !hasBranch || string(branch) != "z9hG4bK-typed" || !hasPort || port != 5090 {
					t.Fatal("copied Via lost branch or sent-by")
				}
			} else if state, port := via.RPort(); string(via.SentByHost()) != "beta.example.net" || state != sip.ViaRPortNumbered || port != 5091 {
				t.Fatal("copied second Via lost sent-by or rport")
			}
		case sip.HeaderContact:
			a := routingAddress(t, h)
			q, hasQ := a.Preference()
			expires, hasExpires := a.Expires()
			if !hasQ || q != 250 || !hasExpires || expires != 60 || string(routingSIPURI(t, a).Components().User) != "alice" {
				t.Fatal("copied Contact lost nested metadata")
			}
		case sip.HeaderCSeq:
			n, method, ok := h.CSeq()
			if !ok || n != 99 || method.Kind() != sip.MethodOptions || string(method.Token()) != "OPTIONS" {
				t.Fatal("copied CSeq lost method or sequence")
			}
		case sip.HeaderSupported:
			items, ok := h.ListValues()
			if !ok || len(items) != 2 || string(items[0]) != "timer" || string(items[1]) != "100rel" {
				t.Fatalf("copied Supported = %q", items)
			}
		case sip.HeaderRetryAfter:
			retry, ok := h.RetryAfter()
			if !ok || retry.Delay != 15 || string(retry.Comment) != "busy" || len(retry.Parameters) != 1 || string(retry.Parameters[0].Name) != "duration" || string(retry.Parameters[0].Value) != "30" {
				t.Fatalf("copied Retry-After = %+v", retry)
			}
		case sip.HeaderWWWAuthenticate:
			digest := requireDigestField(t, h, sip.HeaderWWWAuthenticate)
			requireDigestParameter(t, digest, "nonce", "fixture-nonce")
			requireDigestParameter(t, digest, "realm", "example.net")
		case sip.HeaderProxyAuthenticate:
			requireBearerField(t, h, sip.HeaderProxyAuthenticate, sip.BearerField{Realm: "proxy.example.net"})
		}
	}
	requireDisjointHeaderSpans(t, headers...)
}
