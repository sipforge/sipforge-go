package endpoint

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func preparationMethod(tb testing.TB, token []byte) sip.Method {
	tb.Helper()
	method, err := sip.BorrowMethod(token)
	if err != nil {
		tb.Fatal(err)
	}
	return method
}

func preparationHeader(tb testing.TB, name string, value []byte) sip.Header {
	tb.Helper()
	header, n, err := sip.ParseHeaderValue([]byte(name), value)
	if err != nil || n != len(value) {
		tb.Fatalf("parse %s = %d, %v", name, n, err)
	}
	return header
}

func preparationRequest(tb testing.TB) RequestSpec {
	return RequestSpec{
		Method:     preparationMethod(tb, []byte("OPTIONS")),
		TargetText: []byte("sip:phone@example.net"),
		FromText:   []byte("Alice <sip:alice@example.net>"),
		ToText:     []byte("<sip:phone@example.net>"),
	}
}

func preparationSend(tb testing.TB, e *Endpoint, spec RequestSpec) *SendContext {
	tb.Helper()
	out, err := e.NewRequest(spec)
	if err != nil || out == nil || out.Message() == nil {
		tb.Fatalf("NewRequest = %v, %v", out, err)
	}
	return out
}

func preparedHeader(t *testing.T, m *sip.Message, kind sip.HeaderType) sip.Header {
	t.Helper()
	_, h, ok := m.FindHeaderByType(kind, 0)
	if !ok {
		t.Fatalf("prepared message missing header type %d", kind)
	}
	return h
}

func preparedTag(t *testing.T, m *sip.Message, kind sip.HeaderType) string {
	t.Helper()
	h := preparedHeader(t, m, kind)
	addr, ok := h.Address()
	if !ok {
		t.Fatalf("header %q lacks an address", h.Name())
	}
	tag, has := addr.Tag()
	if has && len(tag) == 0 {
		t.Fatalf("header %q contains an empty tag", h.Name())
	}
	return string(tag)
}

func preparedCSeq(t *testing.T, m *sip.Message) uint32 {
	t.Helper()
	h := preparedHeader(t, m, sip.HeaderCSeq)
	n, method, ok := h.CSeq()
	if !ok || !m.Method().Equal(method) {
		t.Fatalf("prepared CSeq = %d %q; request method %q", n, method.Token(), m.Method().Token())
	}
	return n
}

func encodePrepared(t *testing.T, m *sip.Message) []byte {
	t.Helper()
	capacity, err := m.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, capacity)
	n, err := m.WriteToBuffer(dst)
	if err != nil {
		t.Fatal(err)
	}
	return dst[:n:n]
}

func TestEndpointPrepareRequestCountedText(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	method := []byte("OPTIONS")
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, method)
	spec.CallIDText = []byte("manual-11@example.net")
	spec.ContactText = []byte("<sip:alice@192.0.2.10:5070>;q=0.25;expires=720")
	spec.TextBody = []byte{'a', 0, 'b'}
	spec.CSeq, spec.HasCSeq = 0, true
	out := preparationSend(t, e, spec)
	defer out.Release()
	for _, input := range [][]byte{method, spec.TargetText, spec.FromText, spec.ToText, spec.CallIDText, spec.ContactText, spec.TextBody} {
		clear(input)
	}

	m := out.Message()
	if !m.IsRequest() || string(m.Method().Token()) != "OPTIONS" || preparedCSeq(t, m) != 0 {
		t.Fatalf("request line or CSeq changed: %q", m.Method().Token())
	}
	from := preparedHeader(t, m, sip.HeaderFrom)
	fromAddr, ok := from.Address()
	if !ok || string(fromAddr.DisplayName()) != "Alice" || preparedTag(t, m, sip.HeaderFrom) == "" || preparedTag(t, m, sip.HeaderTo) != "" {
		t.Fatalf("prepared addresses From %q, To %q", from.Value(), preparedHeader(t, m, sip.HeaderTo).Value())
	}
	id, ok := preparedHeader(t, m, sip.HeaderCallID).CallID()
	if !ok || string(id) != "manual-11@example.net" {
		t.Fatalf("prepared Call-ID = %q, %t", id, ok)
	}
	contact, ok := preparedHeader(t, m, sip.HeaderContact).Address()
	if !ok {
		t.Fatal("prepared Contact is not an address")
	}
	q, hasQ := contact.Preference()
	expires, hasExpires := contact.Expires()
	if !hasQ || q != 250 || !hasExpires || expires != 720 {
		t.Fatalf("prepared Contact = q %d (%t), expires %d (%t)", q, hasQ, expires, hasExpires)
	}
	if hops, ok := preparedHeader(t, m, sip.HeaderMaxForwards).NumericValue(); !ok || hops != 70 {
		t.Fatalf("prepared Max-Forwards = %d, %t", hops, ok)
	}
	index, blank, ok := m.FindHeaderByName([]byte("Via"), nil, 0)
	if !ok || blank.Type() != sip.HeaderGeneric || len(blank.Value()) != 0 {
		t.Fatalf("prepared Via placeholder = %q: %q, type %v, %t", blank.Name(), blank.Value(), blank.Type(), ok)
	}
	if n, err := m.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
		t.Fatalf("unfilled Via was serializable: %d, %v", n, err)
	}
	if err := m.ReplaceHeader(index, preparationHeader(t, "Via", []byte("SIP/2.0/UDP 192.0.2.10:5070;branch=z9hG4bK-a"))); err != nil {
		t.Fatal(err)
	}
	body := m.Body()
	if body == nil || !bytes.Equal(body.Bytes(), []byte{'a', 0, 'b'}) || cap(body.Bytes()) != 3 ||
		string(body.MediaType().Type) != "text" || string(body.MediaType().Subtype) != "plain" {
		t.Fatalf("prepared counted body = %q, %+v", body.Bytes(), body.MediaType())
	}
	wire := encodePrepared(t, m)
	if !bytes.HasPrefix(wire, []byte("OPTIONS sip:phone@example.net SIP/2.0\r\n")) || !bytes.HasSuffix(wire, []byte("\r\n\r\na\x00b")) ||
		!bytes.Contains(wire, []byte("\r\nContent-Type: text/plain\r\n")) || !bytes.Contains(wire, []byte("\r\nContent-Length: 3\r\n")) {
		t.Fatalf("prepared wire = %q", wire)
	}
}

func TestEndpointPrepareTypedRequestAndAutomaticIdentity(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	targetBytes := []byte("tel:+12125551212")
	target, err := sip.ParseURI(targetBytes, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	from := []byte("<sip:alice@example.net>;tag=caller")
	to := []byte("<sip:phone@example.net>;tag=callee")
	id := []byte("explicit-typed@example.net")
	contact := []byte("<sip:alice@example.net>;expires=50")
	typed := preparationSend(t, e, RequestSpec{
		Method:   preparationMethod(t, []byte("OPTIONS")),
		Target:   target,
		From:     preparationHeader(t, "f", from),
		To:       preparationHeader(t, "t", to),
		CallID:   preparationHeader(t, "i", id),
		Contact:  preparationHeader(t, "m", contact),
		CSeq:     1<<31 - 1,
		HasCSeq:  true,
		TextBody: []byte{},
	})
	defer typed.Release()
	for _, b := range [][]byte{targetBytes, from, to, id, contact} {
		clear(b)
	}
	m := typed.Message()
	idValue, _ := preparedHeader(t, m, sip.HeaderCallID).CallID()
	num, ok := m.RequestURI().TelephoneComponents()
	if !ok || string(num.Number) != "+12125551212" || preparedTag(t, m, sip.HeaderFrom) != "caller" ||
		preparedTag(t, m, sip.HeaderTo) != "callee" || string(idValue) != "explicit-typed@example.net" || preparedCSeq(t, m) != 1<<31-1 {
		t.Fatalf("typed request lost identity after input reuse: target %+v, Call-ID %q", num, idValue)
	}
	addr, _ := preparedHeader(t, m, sip.HeaderContact).Address()
	if expires, ok := addr.Expires(); !ok || expires != 50 {
		t.Fatalf("typed Contact lost expires: %d, %t", expires, ok)
	}
	if body := m.Body(); body == nil || len(body.Bytes()) != 0 || string(body.MediaType().Subtype) != "plain" {
		t.Fatalf("explicit empty text did not establish a body: %v", body)
	}

	var previous uint32
	var firstID, firstTag string
	for i := range 2 {
		out := preparationSend(t, e, preparationRequest(t))
		defer out.Release()
		m := out.Message()
		n, tag := preparedCSeq(t, m), preparedTag(t, m, sip.HeaderFrom)
		value, ok := preparedHeader(t, m, sip.HeaderCallID).CallID()
		if !ok || len(value) == 0 || tag == "" || preparedTag(t, m, sip.HeaderTo) != "" {
			t.Fatalf("incomplete generated identity: CSeq %d, tag %q, Call-ID %q", n, tag, value)
		}
		if i == 0 {
			previous, firstID, firstTag = n, string(value), tag
		} else if n <= previous || string(value) == firstID || tag == firstTag {
			t.Fatalf("second generated identity reused or decreased: CSeq %d, tag %q, Call-ID %q", n, tag, value)
		}
		if _, _, ok := m.FindHeaderByType(sip.HeaderContact, 0); ok || m.Body() != nil {
			t.Fatal("omitted Contact or body appeared in the request")
		}
	}
}

func TestEndpointPrepareRequestRejectsInvalidInputs(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, tc := range []struct {
		name   string
		change func(*RequestSpec)
		cause  error
	}{
		{"missing target", func(s *RequestSpec) { s.TargetText = nil }, ErrInvalidRequestTarget},
		{"invalid target", func(s *RequestSpec) { s.TargetText = []byte("not a URI") }, ErrInvalidRequestTarget},
		{"wrapped target", func(s *RequestSpec) { s.TargetText = []byte("Alice <sip:alice@example.net>") }, ErrInvalidRequestTarget},
		{"invalid From", func(s *RequestSpec) { s.FromText = []byte("<sip:>") }, ErrInvalidRequestHeader},
		{"missing To", func(s *RequestSpec) { s.ToText = nil }, ErrInvalidRequestHeader},
		{"header injection", func(s *RequestSpec) { s.ToText = []byte("<sip:phone@example.net>\r\nX-Injected: yes") }, ErrInvalidRequestHeader},
		{"invalid Contact parameters", func(s *RequestSpec) { s.ContactText = []byte("<sip:a@example.net>;expires=no") }, ErrInvalidRequestHeader},
		{"empty supplied Contact", func(s *RequestSpec) { s.ContactText = []byte{} }, ErrInvalidRequestHeader},
		{"wrong typed header", func(s *RequestSpec) {
			s.FromText = nil
			s.From = preparationHeader(t, "To", []byte("<sip:b@example.net>"))
		}, ErrInvalidRequestHeader},
		{"both header forms", func(s *RequestSpec) { s.From = preparationHeader(t, "From", []byte("<sip:b@example.net>")) }, ErrInvalidRequestHeader},
		{"invalid method", func(s *RequestSpec) { s.Method = sip.Method{} }, nil},
		{"CSeq overflow", func(s *RequestSpec) { s.CSeq, s.HasCSeq = 1<<31, true }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := preparationRequest(t)
			tc.change(&spec)
			out, err := e.NewRequest(spec)
			if out != nil {
				out.Release()
			}
			if out != nil || err == nil || tc.cause != nil && !errors.Is(err, tc.cause) ||
				tc.cause == nil && (errors.Is(err, ErrInvalidRequestTarget) || errors.Is(err, ErrInvalidRequestHeader)) {
				t.Fatalf("NewRequest = %v, %v; want classification %v and no context", out, err, tc.cause)
			}
		})
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := e.NewRequest(preparationRequest(t)); out != nil || !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("closed endpoint request preparation = %v, %v", out, err)
	}
}

func TestEndpointPrepareRequestRejectsDuplicateAddressParameters(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, tc := range []struct {
		header, label, value string
		uriParameters        bool
	}{
		{"From", "tag", "<sip:alice@example.net>;tag=first;TaG=second", false},
		{"Contact", "expires", "<sip:alice@example.net>;expires=4;EXpIreS=9", false},
		{"From", "URI parameters", "<sip:a@example.net;x=one;X=two>", true},
		{"Contact", "URI parameters", "<sip:a@example.net;x=one;X=two>", true},
	} {
		t.Run(tc.header+"/"+tc.label, func(t *testing.T) {
			value := []byte(tc.value)
			header := preparationHeader(t, tc.header, value)
			address, ok := header.Address()
			if !ok {
				t.Fatalf("standalone structural header did not parse the address: %q", header.Value())
			}
			if tc.uriParameters {
				uri, ok := address.URI().AsSIPURI()
				if !ok || len(uri.Components().Parameters) != 2 {
					t.Fatalf("standalone structural header did not preserve both URI parameters: %q", header.Value())
				}
			} else if len(address.Parameters()) != 2 {
				t.Fatalf("standalone structural header did not preserve both field parameters: %q", header.Value())
			}
			for _, form := range []string{"text", "typed"} {
				t.Run(form, func(t *testing.T) {
					spec := preparationRequest(t)
					text, typed := value, sip.Header{}
					if form == "typed" {
						text, typed = nil, header
					}
					if tc.header == "From" {
						spec.FromText, spec.From = text, typed
					} else {
						spec.ContactText, spec.Contact = text, typed
					}
					out, err := e.NewRequest(spec)
					if out != nil {
						out.Release()
					}
					if out != nil || !errors.Is(err, ErrInvalidRequestHeader) {
						t.Fatalf("NewRequest with duplicate %s parameter = %v, %v", tc.header, out, err)
					}
				})
			}
		})
	}
}

func TestEndpointPrepareRequestRegistrationContact(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, []byte("REGISTER"))
	spec.TargetText = []byte("sip:registrar.example.net")
	spec.ContactText = []byte("<sip:alice@192.0.2.10;transport=udp;maddr=239.1.2.3;ttl=10?subject=registration>;expires=30")
	out := preparationSend(t, e, spec)
	defer out.Release()
	m := out.Message()
	index, _, ok := m.FindHeaderByName([]byte("Via"), nil, 0)
	if !ok {
		t.Fatal("prepared registration is missing the Via placeholder")
	}
	if err := m.ReplaceHeader(index, preparationHeader(t, "Via", []byte("SIP/2.0/UDP 192.0.2.10;branch=z9hG4bK-register"))); err != nil {
		t.Fatal(err)
	}
	if wire := encodePrepared(t, m); !bytes.Contains(wire, []byte("\r\nContact: "+string(spec.ContactText)+"\r\n")) {
		t.Fatalf("prepared REGISTER Contact was changed: %q", wire)
	}
}

func TestEndpointPrepareRequestSequenceExhaustion(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	// Start just below the maximum to test contention at exhaustion.
	e.requestSequence.Store(1<<31 - 2)
	spec := preparationRequest(t)
	type result struct {
		out *SendContext
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			out, err := e.NewRequest(spec)
			results <- result{out, err}
		}()
	}
	close(start)
	accepted, refused := 0, 0
	for range 2 {
		got := endpointAwait(t, results)
		if got.out != nil {
			defer got.out.Release()
			accepted++
			if got.err != nil || preparedCSeq(t, got.out.Message()) != 1<<31-1 {
				t.Fatalf("last automatic CSeq was not the largest supported number: %v", got.err)
			}
		} else if got.err != nil && !errors.Is(got.err, ErrInvalidRequestTarget) && !errors.Is(got.err, ErrInvalidRequestHeader) {
			refused++
		} else {
			t.Fatalf("automatic sequence exhaustion returned %v", got.err)
		}
	}
	if accepted != 1 || refused != 1 {
		t.Fatalf("exhaustion accepted %d and refused %d; want one of each", accepted, refused)
	}
	spec.HasCSeq = true
	manual := preparationSend(t, e, spec)
	defer manual.Release()
	if got := preparedCSeq(t, manual.Message()); got != 0 {
		t.Fatalf("explicit zero CSeq after automatic exhaustion = %d", got)
	}
}

const preparationReceivedRequest = "INVITE sip:callee@example.net SIP/2.0\r\n" +
	"v: SIP/2.0/UDP 192.0.2.8:5070;branch=z9hG4bK-one;rport, " +
	"SIP/2.0/TCP 192.0.2.9;branch=z9hG4bK-two\r\n" +
	"From: Caller <sip:caller@example.net>;tag=source\r\n" +
	"To: <sip:callee@example.net>\r\n" +
	"i: response-test@example.net\r\n" +
	"CSeq: 46 INVITE\r\n" +
	"Record-Route: <sip:192.0.2.8;lr>\r\n" +
	"Record-Route: <sip:192.0.2.9;lr>\r\n" +
	"Contact: <sip:caller@192.0.2.11>\r\n" +
	"tIMEsTAMP: 54.123\r\n" +
	"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\nx\x00y"

func parsePreparationRequest(t *testing.T, e *Endpoint, frame []byte, scratch *sip.Scratch) *ReceiveContext {
	t.Helper()
	in, err := e.parseReceiveContext(frame, scratch)
	if err != nil || in == nil || in.Message() == nil {
		t.Fatalf("parseReceiveContext = %v, %v", in, err)
	}
	return in
}

func prepareResponse(t *testing.T, e *Endpoint, in *ReceiveContext, code int, reason string) *SendContext {
	t.Helper()
	out, err := e.NewResponse(in, code, reason)
	if err != nil || out == nil || out.Message() == nil {
		t.Fatalf("NewResponse(%d, %q) = %v, %v", code, reason, out, err)
	}
	return out
}

func preparedValues(m *sip.Message, kind sip.HeaderType) []string {
	var values []string
	for i := range m.HeaderCount() {
		h, _ := m.HeaderAt(i)
		if h.Type() == kind {
			values = append(values, string(h.Value()))
		}
	}
	return values
}

func TestEndpointPrepareResponseOwnsOrderedFields(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	input := []byte(preparationReceivedRequest)
	var scratch sip.Scratch
	in := parsePreparationRequest(t, e, input, &scratch)
	out := prepareResponse(t, e, in, 183, "Early Media")
	defer out.Release()
	clear(input)
	const later = "OPTIONS sip:changed@example.net SIP/2.0\r\nX-Unrelated: reused input\r\n\r\n"
	copy(input, later)
	if _, err := e.Parser().Parse(input[:len(later):len(later)], &scratch); err != nil {
		t.Fatal(err)
	}

	m := out.Message()
	if m.IsRequest() || m.StatusCode() != 183 || string(m.ReasonPhrase()) != "Early Media" || m.Body() != nil {
		t.Fatalf("prepared response start or body = %d %q, %v", m.StatusCode(), m.ReasonPhrase(), m.Body())
	}
	if _, _, ok := m.FindHeaderByType(sip.HeaderContact, 0); ok {
		t.Fatal("prepared response copied request Contact")
	}
	if got := preparedValues(m, sip.HeaderVia); !slices.Equal(got, []string{
		"SIP/2.0/UDP 192.0.2.8:5070;branch=z9hG4bK-one;rport", "SIP/2.0/TCP 192.0.2.9;branch=z9hG4bK-two",
	}) {
		t.Fatalf("prepared Via order and values = %q", got)
	}
	if got := preparedValues(m, sip.HeaderRecordRoute); !slices.Equal(got, []string{"<sip:192.0.2.8;lr>", "<sip:192.0.2.9;lr>"}) {
		t.Fatalf("prepared Record-Route order and values = %q", got)
	}
	id, _ := preparedHeader(t, m, sip.HeaderCallID).CallID()
	n, method, ok := preparedHeader(t, m, sip.HeaderCSeq).CSeq()
	if !ok || n != 46 || string(method.Token()) != "INVITE" || string(id) != "response-test@example.net" ||
		preparedTag(t, m, sip.HeaderFrom) != "source" || preparedTag(t, m, sip.HeaderTo) == "" {
		t.Fatalf("prepared response lost request identity: CSeq %d %q, Call-ID %q", n, method.Token(), id)
	}
	wire := encodePrepared(t, m)
	if !bytes.HasPrefix(wire, []byte("SIP/2.0 183 Early Media\r\n")) || !bytes.HasSuffix(wire, []byte("\r\nContent-Length: 0\r\n\r\n")) {
		t.Fatalf("prepared response wire = %q", wire)
	}
}

func TestEndpointPrepareResponseTagSelection(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	in := parsePreparationRequest(t, e, []byte(preparationReceivedRequest), nil)
	trying := prepareResponse(t, e, in, 100, "")
	defer trying.Release()
	if preparedTag(t, trying.Message(), sip.HeaderTo) != "" || string(trying.Message().ReasonPhrase()) != "Trying" {
		t.Fatalf("100 response unexpectedly tagged or wrong reason: %q, %q", preparedTag(t, trying.Message(), sip.HeaderTo), trying.Message().ReasonPhrase())
	}
	if _, timestamp, found := trying.Message().FindHeaderByName([]byte("Timestamp"), nil, 0); !found || string(timestamp.Value()) != "54.123" {
		t.Fatalf("100 response Timestamp = %q, %t", timestamp.Value(), found)
	}
	busy := prepareResponse(t, e, in, 486, "")
	defer busy.Release()
	wantTag := preparedTag(t, busy.Message(), sip.HeaderTo)
	if wantTag == "" || string(busy.Message().ReasonPhrase()) != "Busy Here" || preparedTag(t, trying.Message(), sip.HeaderTo) != "" {
		t.Fatalf("486 response tag or default reason = %q, %q", wantTag, busy.Message().ReasonPhrase())
	}
	if _, _, found := busy.Message().FindHeaderByName([]byte("Timestamp"), nil, 0); found {
		t.Fatal("486 response unexpectedly copied the request Timestamp")
	}
	retx := strings.Replace(preparationReceivedRequest, "Contact: <sip:caller@192.0.2.11>", "Contact: <sip:caller@192.0.2.12>", 1)
	retransmission := parsePreparationRequest(t, e, []byte(retx), nil)
	for _, code := range []int{180, 200, 486} {
		out := prepareResponse(t, e, retransmission, code, "")
		defer out.Release()
		if got := preparedTag(t, out.Message(), sip.HeaderTo); got != wantTag {
			t.Fatalf("equivalent request status %d generated tag %q; want %q", code, got, wantTag)
		}
	}
	changed := strings.Replace(preparationReceivedRequest, "z9hG4bK-one", "z9hG4bK-other", 1)
	different := prepareResponse(t, e, parsePreparationRequest(t, e, []byte(changed), nil), 486, "")
	defer different.Release()
	if got := preparedTag(t, different.Message(), sip.HeaderTo); got == "" || got == wantTag {
		t.Fatalf("request with different Via branch unexpectedly yielded tag %q", got)
	}

	tagged := strings.Replace(preparationReceivedRequest, "To: <sip:callee@example.net>", "To: <sip:callee@example.net>;tag=original", 1)
	for _, code := range []int{100, 486} {
		out := prepareResponse(t, e, parsePreparationRequest(t, e, []byte(tagged), nil), code, "")
		defer out.Release()
		if got := preparedTag(t, out.Message(), sip.HeaderTo); got != "original" {
			t.Fatalf("status %d replaced existing To tag with %q", code, got)
		}
	}
}

func TestEndpointPrepareResponseRejectsInvalidInputs(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, tc := range []struct{ name, old, replacement string }{
		{"received response", "INVITE sip:callee@example.net SIP/2.0", "SIP/2.0 486 Busy Here"},
		{"required To missing", "To: <sip:callee@example.net>\r\n", ""},
		{"duplicate Call-ID", "i: response-test@example.net", "i: response-test@example.net\r\nCall-ID: duplicate"},
		{"mismatched CSeq method", "CSeq: 46 INVITE", "CSeq: 46 BYE"},
		{"ACK", "INVITE", "ACK"},
		{"malformed Via", "v: SIP/2.0/UDP 192.0.2.8:5070;branch=z9hG4bK-one;rport, SIP/2.0/TCP 192.0.2.9;branch=z9hG4bK-two", "Via: no usable hop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := strings.ReplaceAll(preparationReceivedRequest, tc.old, tc.replacement)
			in := parsePreparationRequest(t, e, []byte(frame), nil)
			if out, err := e.NewResponse(in, 200, ""); out != nil || err == nil {
				if out != nil {
					out.Release()
				}
				t.Fatalf("invalid receive context produced %v, %v", out, err)
			}
		})
	}
	for _, tc := range []struct {
		code   int
		reason string
	}{{99, ""}, {700, ""}, {200, "OK\r\nInjected: yes"}} {
		in := parsePreparationRequest(t, e, []byte(preparationReceivedRequest), nil)
		if out, err := e.NewResponse(in, tc.code, tc.reason); out != nil || err == nil {
			if out != nil {
				out.Release()
			}
			t.Fatalf("invalid response status or reason produced %v, %v", out, err)
		}
	}
}

func TestEndpointReceivedConcreteMessageRejectsEdits(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	var scratch sip.Scratch
	input := []byte(preparationReceivedRequest)
	in := parsePreparationRequest(t, e, input, &scratch)
	view := in.Message()
	if !view.IsRequest() || view.StatusCode() != 0 || string(view.Method().Token()) != "INVITE" || view.HeaderCount() == 0 {
		t.Fatalf("unexpected received view: %v", view)
	}
	if row, ok := view.HeaderAt(0); !ok || row.Type() != sip.HeaderVia {
		t.Fatalf("unexpected received first header: %q, %t", row.Name(), ok)
	}
	message, ok := view.(*sip.Message)
	if !ok {
		t.Fatal("receive view did not expose the specified underlying SIP representation")
	}
	added := preparationHeader(t, "X-Extra", []byte("kept on clone"))
	if err := message.AppendHeader(added); err == nil {
		t.Error("received message allowed AppendHeader")
	}
	if err := message.ReplaceHeader(0, added); err == nil {
		t.Error("received message allowed ReplaceHeader")
	}
	if _, _, err := message.RemoveHeaderByType(sip.HeaderVia, 0); err == nil {
		t.Error("received message allowed RemoveHeaderByType")
	}
	if err := message.SetBody(nil); err == nil {
		t.Error("received message allowed SetBody")
	}
	if message.Body() == nil || !bytes.Equal(message.Body().Bytes(), []byte{'x', 0, 'y'}) || string(input) != preparationReceivedRequest {
		t.Fatal("rejected edits changed the borrowed message or frame")
	}
	copied, err := view.Clone()
	if err != nil || copied.AppendHeader(added) != nil {
		t.Fatalf("clone failed or is still read-only: %v", err)
	}
	clear(input)
	const next = "OPTIONS sip:changed@example.net SIP/2.0\r\n\r\n"
	copy(input, next)
	live, err := e.Parser().Parse(input[:len(next):len(next)], &scratch)
	if err != nil || live.AppendHeader(added) != nil {
		t.Fatalf("regular parse failed or reused read-only state: %v", err)
	}
	if string(copied.Method().Token()) != "INVITE" || preparedTag(t, copied, sip.HeaderFrom) != "source" ||
		copied.Body() == nil || !bytes.Equal(copied.Body().Bytes(), []byte{'x', 0, 'y'}) {
		t.Fatal("editable clone did not survive reuse of the source frame and scratch")
	}
}
