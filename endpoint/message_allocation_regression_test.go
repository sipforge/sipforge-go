package endpoint

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

const allocationResponseRequest = "INVITE sip:callee@example.net SIP/2.0\r\n" +
	"v: SIP/2.0/UDP first.example.net:5090;branch=z9hG4bK-first;rport,\r\n\tSIP/2.0/TCP second.example.net;branch=z9hG4bK-second\r\n" +
	"X-Ignored: before To\r\n" +
	"rEcord-Route: <sip:one.example.net;lr>,\r\n\t<sip:two.example.net;lr>\r\n" +
	"f: <sip:caller@example.net>;tag=origin\r\n" +
	"tImEsTaMp: 42.125\r\n" +
	"Max-Forwards: 70\r\n" +
	"t: <sip:callee@example.net>%s\r\n" +
	"Contact: <sip:caller@first.example.net>\r\n" +
	"Via: SIP/2.0/UDP third.example.net;branch=z9hG4bK-third\r\n" +
	"i: ordered-response@example.net\r\n" +
	"Record-Route: <sip:three.example.net;lr>\r\n" +
	"CSeq: 46 INVITE\r\nContent-Type: text/plain\r\nContent-Length: 3\r\n\r\na\x00b"

func TestEndpointResponseAllocationPreservesExactOrderedRows(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, suppliedTag := range []string{"", "existing"} {
		name := "generated tag"
		tagParameter := ""
		if suppliedTag != "" {
			name = "supplied tag"
			tagParameter = ";tag=" + suppliedTag
		}
		t.Run(name, func(t *testing.T) {
			original := fmt.Sprintf(allocationResponseRequest, tagParameter)
			input := []byte(original)
			var scratch sip.Scratch
			in := parsePreparationRequest(t, e, input, &scratch)
			type preparedResponse struct {
				code   int
				reason string
				out    *SendContext
			}
			responses := []preparedResponse{{code: 100}, {code: 183, reason: "Progress"}, {code: 486}}
			for i := range responses {
				r := &responses[i]
				r.out = prepareResponse(t, e, in, r.code, r.reason)
				defer r.out.Release()
			}
			if string(input) != original || preparedTag(t, in.Message().(*sip.Message), sip.HeaderTo) != suppliedTag {
				t.Fatal("preparing responses modified the received request")
			}
			// Reuse both the caller's datagram storage and parsing scratch,
			// including folded list rows. All prepared responses must survive.
			later := strings.ReplaceAll(original, "example.net", "changed.net")
			clear(input)
			copy(input, later)
			if _, err := e.Parser().Parse(input[:len(later):len(later)], &scratch); err != nil {
				t.Fatal(err)
			}
			clear(input)

			generated := preparedTag(t, responses[1].out.Message(), sip.HeaderTo)
			if generated == "" || (suppliedTag != "" && generated != suppliedTag) {
				t.Fatalf("progress response To tag = %q; supplied tag %q", generated, suppliedTag)
			}
			for _, r := range responses {
				tag := generated
				if r.code == 100 {
					tag = suppliedTag
				}
				m := r.out.Message()
				if got := preparedTag(t, m, sip.HeaderTo); got != tag {
					t.Fatalf("status %d To tag = %q; want %q", r.code, got, tag)
				}
				to := "<sip:callee@example.net>"
				if tag != "" {
					to += ";tag=" + tag
				}
				type row struct {
					kind            sip.HeaderType
					wireName, value string
					canonical       string
				}
				rows := []row{
					{sip.HeaderVia, "v", "SIP/2.0/UDP first.example.net:5090;branch=z9hG4bK-first;rport", "Via"},
					{sip.HeaderVia, "v", "SIP/2.0/TCP second.example.net;branch=z9hG4bK-second", "Via"},
					{sip.HeaderRecordRoute, "rEcord-Route", "<sip:one.example.net;lr>", "Record-Route"},
					{sip.HeaderRecordRoute, "rEcord-Route", "<sip:two.example.net;lr>", "Record-Route"},
					{sip.HeaderFrom, "f", "<sip:caller@example.net>;tag=origin", "From"},
				}
				if r.code == 100 {
					rows = append(rows, row{sip.HeaderGeneric, "tImEsTaMp", "42.125", "tImEsTaMp"})
				}
				rows = append(rows,
					row{sip.HeaderTo, "t", to, "To"},
					row{sip.HeaderVia, "Via", "SIP/2.0/UDP third.example.net;branch=z9hG4bK-third", "Via"},
					row{sip.HeaderCallID, "i", "ordered-response@example.net", "Call-ID"},
					row{sip.HeaderRecordRoute, "Record-Route", "<sip:three.example.net;lr>", "Record-Route"},
					row{sip.HeaderCSeq, "CSeq", "46 INVITE", "CSeq"},
				)
				reason := r.reason
				switch r.code {
				case 100:
					reason = "Trying"
				case 486:
					reason = "Busy Here"
				}
				var want strings.Builder
				fmt.Fprintf(&want, "SIP/2.0 %d %s\r\n", r.code, reason)
				if m.Body() != nil || m.HeaderCount() != len(rows) {
					t.Fatalf("status %d: body %v, row count %d; want no body and %d rows", r.code, m.Body(), m.HeaderCount(), len(rows))
				}
				for i, expected := range rows {
					h, ok := m.HeaderAt(i)
					if !ok || h.Type() != expected.kind || string(h.WireName()) != expected.wireName || string(h.Value()) != expected.value || string(h.Name()) != expected.canonical {
						t.Fatalf("status %d, row %d = %q (%q): %q, type %v; want %+v", r.code, i, h.Name(), h.WireName(), h.Value(), h.Type(), expected)
					}
					fmt.Fprintf(&want, "%s: %s\r\n", expected.canonical, expected.value)
				}
				want.WriteString("Content-Length: 0\r\n\r\n")
				if got := string(encodePrepared(t, m)); got != want.String() {
					t.Fatalf("status %d response wire = %q; want %q", r.code, got, want.String())
				}
			}
		})
	}
}

func TestEndpointResponseAllocationPreservesValidationErrors(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, tc := range []struct{ name, old, replacement, cause string }{
		{"duplicate From before mismatched CSeq", "From: Caller <sip:caller@example.net>;tag=source", "f: <sip:caller@example.net>;tag=source\r\nFrom: <sip:other@example.net>;tag=other", "duplicate From"},
		{"duplicate To", "To: <sip:callee@example.net>", "t: <sip:callee@example.net>\r\nTo: <sip:other@example.net>", "duplicate To"},
		{"duplicate CSeq", "CSeq: 46 INVITE", "CSeq: 46 INVITE\r\nCSeq: 47 INVITE", "duplicate CSeq"},
		{"malformed From", "From: Caller <sip:caller@example.net>;tag=source", "f: <sip:caller@>", "requires From, To, Call-ID, CSeq and Via"},
		{"malformed To", "To: <sip:callee@example.net>", "t: <sip:callee@>", "requires From, To, Call-ID, CSeq and Via"},
		{"mismatched method", "CSeq: 46 INVITE", "CSeq: 46 OPTIONS", "CSeq does not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := strings.Replace(preparationReceivedRequest, tc.old, tc.replacement, 1)
			if tc.name == "duplicate From before mismatched CSeq" {
				wire = strings.Replace(wire, "CSeq: 46 INVITE", "CSeq: 46 BYE", 1)
			}
			in := parsePreparationRequest(t, e, []byte(wire), nil)
			for _, code := range []int{100, 486} {
				out, err := e.NewResponse(in, code, "")
				if out != nil {
					out.Release()
					t.Fatalf("status %d produced a response to an invalid request", code)
				}
				classified, ok := errors.AsType[*EndpointError](err)
				if !ok || classified.Op != "prepare response" || !strings.Contains(classified.Err.Error(), tc.cause) {
					t.Fatalf("status %d preparation error = %v; want cause containing %q", code, err, tc.cause)
				}
			}
		})
	}
}

func TestEndpointRequestAllocationPreservesInputOwnershipAndOrder(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	for _, typed := range []bool{false, true} {
		name := "text"
		if typed {
			name = "typed"
		}
		t.Run(name, func(t *testing.T) {
			token, target := []byte("OPTIONS"), []byte("sip:callee@example.net")
			from, to := []byte("<sip:caller@example.net>;tag=caller"), []byte("<sip:callee@example.net>")
			id, contact := []byte("ordered-request@example.net"), []byte("<sip:caller@sender.example.net>;expires=50")
			body := []byte{'a', 0, 'b'}
			spec := RequestSpec{Method: preparationMethod(t, token), CSeq: 17, HasCSeq: true, TextBody: body}
			if typed {
				var err error
				spec.Target, err = sip.ParseURI(target, sip.URIParseOptions{})
				if err != nil {
					t.Fatal(err)
				}
				spec.From, spec.To = preparationHeader(t, "f", from), preparationHeader(t, "t", to)
				spec.CallID, spec.Contact = preparationHeader(t, "i", id), preparationHeader(t, "m", contact)
			} else {
				spec.TargetText, spec.FromText, spec.ToText = target, from, to
				spec.CallIDText, spec.ContactText = id, contact
			}
			out := preparationSend(t, e, spec)
			defer out.Release()
			for _, input := range [][]byte{token, target, from, to, id, contact, body} {
				clear(input)
			}
			m := out.Message()
			first, ok := m.HeaderAt(0)
			if !ok || first.Type() != sip.HeaderGeneric || string(first.WireName()) != "Via" || first.Value() != nil || m.HeaderCount() != 7 {
				t.Fatalf("request has %d rows with first %q: %q, type %v", m.HeaderCount(), first.Name(), first.Value(), first.Type())
			}
			if err := m.ReplaceHeader(0, preparationHeader(t, "Via", []byte("SIP/2.0/UDP sender.example.net;branch=z9hG4bK-ordered"))); err != nil {
				t.Fatal(err)
			}
			const want = "OPTIONS sip:callee@example.net SIP/2.0\r\n" +
				"Via: SIP/2.0/UDP sender.example.net;branch=z9hG4bK-ordered\r\nMax-Forwards: 70\r\n" +
				"From: <sip:caller@example.net>;tag=caller\r\nTo: <sip:callee@example.net>\r\n" +
				"Call-ID: ordered-request@example.net\r\nCSeq: 17 OPTIONS\r\nContact: <sip:caller@sender.example.net>;expires=50\r\n" +
				"Content-Type: text/plain\r\nContent-Length: 3\r\n\r\na\x00b"
			if got := string(encodePrepared(t, m)); got != want {
				t.Fatalf("prepared request wire = %q; want %q", got, want)
			}
		})
	}
}
