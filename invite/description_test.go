package invite_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

const fullDescription = "v=0\r\n" +
	"o=fixture 12345 67890 IN IP4 192.0.2.10\r\n" +
	"s=Description check\r\n" +
	"i=Session level information\r\n" +
	"u=https://example.test/description\r\n" +
	"e=fixture@example.test\r\n" +
	"c=IN IP4 192.0.2.20\r\n" +
	"b=AS:512\r\n" +
	"t=0 0\r\n" +
	"a=sendrecv\r\n" +
	"a=x-fixture:preserve this value\r\n" +
	"m=audio 49170 RTP/AVP 0 8\r\n" +
	"a=rtpmap:0 PCMU/8000\r\n" +
	"a=rtpmap:8 PCMA/8000\r\n" +
	"a=sendonly\r\n" +
	"m=video 51372 RTP/AVP 96\r\n" +
	"c=IN IP4 192.0.2.21\r\n" +
	"a=rtpmap:96 H264/90000\r\n" +
	"a=recvonly\r\n"

const zeroMediaDescription = "v=0\r\no=- 0 0 IN IP4 192.0.2.10\r\ns= \r\nt=0 0\r\n"

func pionDescription(t *testing.T, data []byte) *sdp.SessionDescription {
	t.Helper()
	var description sdp.SessionDescription
	if err := description.Unmarshal(data); err != nil {
		t.Fatalf("Pion Unmarshal: %v\nSDP: %q", err, data)
	}
	return &description
}

func marshalDescription(t *testing.T, description *sdp.SessionDescription) []byte {
	t.Helper()
	data, err := description.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireDescription(t *testing.T, description *sdp.SessionDescription, want []byte) {
	t.Helper()
	if description == nil {
		t.Fatal("expected a full SDP description")
	}
	if got := marshalDescription(t, description); !bytes.Equal(got, want) {
		t.Fatalf("Pion document changed\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func inviteFixture(t *testing.T, headers string, payload []byte) (*sip.Message, []byte) {
	t.Helper()
	wire := fmt.Appendf(nil, "INVITE sip:callee@example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP client.example.test;branch=z9hG4bK-description\r\n"+
		"Max-Forwards: 70\r\n"+
		"From: <sip:caller@example.test>;tag=caller\r\n"+
		"To: <sip:callee@example.test>\r\n"+
		"Call-ID: description@example.test\r\n"+
		"CSeq: 1 INVITE\r\n%sContent-Length: %d\r\n\r\n", headers, len(payload))
	wire = append(wire, payload...)
	return parseDescriptionMessage(t, wire), wire
}

func parseDescriptionMessage(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse SIP envelope: %v\nwire: %q", err, wire)
	}
	return message
}

func newDescriptionInvite(t *testing.T) *sip.Message {
	t.Helper()
	method, err := sip.NewMethod([]byte("INVITE"))
	if err != nil {
		t.Fatal(err)
	}
	uri, err := sip.ParseURI([]byte("sip:callee@example.test"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	message, err := sip.NewRequest(method, uri)
	if err != nil {
		t.Fatal(err)
	}
	return message
}

type mimeFixture struct {
	headers string
	content []byte
}

func mixedFixture(boundary string, parts ...mimeFixture) []byte {
	var wire []byte
	for _, part := range parts {
		wire = fmt.Appendf(wire, "--%s\r\n%s\r\n", boundary, part.headers)
		wire = append(wire, part.content...)
		wire = append(wire, "\r\n"...)
	}
	return fmt.Appendf(wire, "--%s--\r\n", boundary)
}

const sdpField = "Content-Type: application/sdp\r\n"
const outerMixedField = "Content-Type: multipart/mixed;boundary=outer\r\n"
const innerMixedField = "Content-Type: multipart/mixed;boundary=inner\r\n"

type descriptionView struct{ sipforge.MessageView }

func TestDescriptionInspectSelectsSessionEntity(t *testing.T) {
	full := marshalDescription(t, pionDescription(t, []byte(fullDescription)))
	zero := marshalDescription(t, pionDescription(t, []byte(zeroMediaDescription)))
	text := mimeFixture{
		headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\n",
		content: full,
	}
	render := mimeFixture{
		headers: sdpField + "Content-Disposition: render;handling=optional\r\n",
		content: []byte("not a session description"),
	}
	session := mimeFixture{headers: sdpField, content: full}
	for _, tc := range []struct {
		name      string
		headers   string
		body      []byte
		want      []byte
		cloneView bool
	}{
		{name: "plain default session", headers: sdpField, body: full, want: full},
		{
			name:    "compact content type and explicit session",
			headers: "c: Application/SDP\r\nContent-Disposition: Session; handling=optional\r\n",
			body:    full, want: full, cloneView: true,
		},
		{
			name:    "unrelated optional part before session",
			headers: outerMixedField,
			body:    mixedFixture("outer", text, session), want: full,
		},
		{
			name:    "nested mixed and explicitly unrelated SDP",
			headers: outerMixedField + "Content-Disposition: render\r\n",
			body: mixedFixture("outer", render, mimeFixture{
				headers: innerMixedField + "Content-Disposition: render\r\n",
				content: mixedFixture("inner", text, session),
			}), want: full,
		},
		{name: "valid offer with no media", headers: sdpField, body: zero, want: zero},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, wire := inviteFixture(t, tc.headers, tc.body)
			var view sipforge.MessageView = message
			if tc.cloneView {
				view = descriptionView{MessageView: message}
			}
			description, err := invite.InspectDescription(view)
			if err != nil {
				t.Fatal(err)
			}
			// A description returned from inspection must outlive the SIP buffer.
			clear(wire)
			requireDescription(t, description, tc.want)
		})
	}
}

func TestDescriptionInspectDistinguishesAbsenceAndInvalidity(t *testing.T) {
	full := marshalDescription(t, pionDescription(t, []byte(fullDescription)))
	session := mimeFixture{headers: sdpField, content: full}
	optional := "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\n"
	for _, tc := range []struct {
		name    string
		headers string
		body    []byte
		invalid bool
	}{
		{name: "offerless INVITE"},
		{name: "unrelated plain body", headers: optional, body: full},
		{
			name:    "explicit render disposition overrides SDP default",
			headers: sdpField + "Content-Disposition: render;handling=optional\r\n",
			body:    []byte("unrelated and invalid SDP"),
		},
		{
			name: "mixed with only unrelated content", headers: outerMixedField,
			body: mixedFixture("outer", mimeFixture{headers: optional, content: []byte("note")}),
		},
		{name: "empty plain SDP", headers: sdpField, invalid: true},
		{
			name:    "empty compact SDP with explicit session",
			headers: "c: application/sdp\r\nContent-Disposition: session\r\n", invalid: true,
		},
		{
			name: "empty mixed SDP part", headers: outerMixedField,
			body: mixedFixture("outer", mimeFixture{headers: sdpField}), invalid: true,
		},
		{name: "invalid plain SDP", headers: sdpField, body: []byte("not SDP"), invalid: true},
		{
			name: "incomplete session missing timing", headers: sdpField,
			body: []byte("v=0\r\no=- 0 0 IN IP4 192.0.2.10\r\ns= \r\n"), invalid: true,
		},
		{
			name: "media missing connection information", headers: sdpField,
			body: []byte(zeroMediaDescription + "m=audio 49170 RTP/AVP 0\r\n"), invalid: true,
		},
		{
			name: "malformed multipart boundary", headers: outerMixedField,
			body: []byte("--outer\r\n" + sdpField + "\r\n" + fullDescription), invalid: true,
		},
		{
			name: "ambiguous identical session parts", headers: outerMixedField,
			body: mixedFixture("outer", session, session), invalid: true,
		},
		{
			name: "ambiguous nested session part", headers: outerMixedField,
			body: mixedFixture("outer", session, mimeFixture{
				headers: innerMixedField, content: mixedFixture("inner", session),
			}), invalid: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, _ := inviteFixture(t, tc.headers, tc.body)
			description, err := invite.InspectDescription(message)
			if tc.invalid {
				if description != nil || !errors.Is(err, invite.ErrInvalidDescription) {
					t.Fatalf("got description present %t, error %v, want invalid description", description != nil, err)
				}
			} else if description != nil || err != nil {
				t.Fatalf("got description present %t, error %v, want absence", description != nil, err)
			}
		})
	}
}

func roundTripDescriptionMessage(t *testing.T, message *sip.Message) *sip.Message {
	t.Helper()
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, size)
	n, err := message.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	return parseDescriptionMessage(t, wire[:n])
}

func requireDescriptionMedia(t *testing.T, media sip.MediaType, major, minor string) {
	t.Helper()
	if !strings.EqualFold(string(media.Type), major) || !strings.EqualFold(string(media.Subtype), minor) {
		t.Fatalf("got media type %q/%q, want %s/%s", media.Type, media.Subtype, major, minor)
	}
}

func TestDescriptionConstructionSerializesPlainAndMixed(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mixed    bool
		boundary []byte
	}{
		{name: "plain response"},
		{name: "mixed INVITE", mixed: true, boundary: []byte("sdp-fixture")},
		{name: "mixed with generated boundary", mixed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			description := pionDescription(t, []byte(fullDescription))
			want := marshalDescription(t, description)
			var message *sip.Message
			var body *sip.Body
			if tc.mixed {
				message = newDescriptionInvite(t)
				container, err := invite.NewMixedDescriptionBody(description, tc.boundary)
				if err != nil {
					t.Fatal(err)
				}
				if container.PartCount() != 1 || len(container.Boundary()) == 0 {
					t.Fatalf("new mixed body has %d parts with boundary %q", container.PartCount(), container.Boundary())
				}
				part := sip.NewMultipartPart()
				extra, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("additional information"))
				if err != nil {
					t.Fatal(err)
				}
				disposition, err := sip.NewGenericHeader([]byte("Content-Disposition"), []byte("render;handling=optional"))
				if err != nil {
					t.Fatal(err)
				}
				if err := part.AppendHeader(disposition); err != nil {
					t.Fatal(err)
				}
				if err := part.SetBody(extra); err != nil {
					t.Fatal(err)
				}
				if err := container.AppendPart(part); err != nil {
					t.Fatal(err)
				}
				body = container.Body()
			} else {
				var err error
				message, err = sip.NewResponse(200, []byte("OK"))
				if err != nil {
					t.Fatal(err)
				}
				body, err = invite.NewDescriptionBody(description)
				if err != nil {
					t.Fatal(err)
				}
			}
			// Both constructors must capture an owned wire payload at construction.
			description.Origin.SessionVersion++
			description.MediaDescriptions[0].MediaName.Formats[0] = "99"
			description.Attributes[0].Key = "inactive"
			if err := message.SetBody(body); err != nil {
				t.Fatal(err)
			}
			prepared, err := invite.InspectDescription(message)
			if err != nil {
				t.Fatal(err)
			}
			requireDescription(t, prepared, want)
			received := roundTripDescriptionMessage(t, message)
			payload := received.Body()
			if payload == nil {
				t.Fatal("serialized message lost its body")
			}
			if tc.mixed {
				requireDescriptionMedia(t, payload.MediaType(), "multipart", "mixed")
				mixed, err := payload.Multipart()
				if err != nil || mixed == nil {
					t.Fatalf("read serialized multipart: %v", err)
				}
				if mixed.PartCount() != 2 {
					t.Fatalf("got %d parts, want SDP first and the extra part second", mixed.PartCount())
				}
				if len(tc.boundary) != 0 && !bytes.Equal(mixed.Boundary(), tc.boundary) {
					t.Fatalf("boundary = %q, want %q", mixed.Boundary(), tc.boundary)
				}
				first, second := mixed.PartAt(0), mixed.PartAt(1)
				requireDescriptionMedia(t, first.MediaType(), "application", "sdp")
				requireDescriptionMedia(t, second.MediaType(), "text", "plain")
				if got := string(second.Body().Bytes()); got != "additional information" {
					t.Fatalf("additional MIME part = %q", got)
				}
				payload = first.Body()
			} else {
				requireDescriptionMedia(t, payload.MediaType(), "application", "sdp")
			}
			requireDescription(t, pionDescription(t, payload.Bytes()), want)
			inspected, err := invite.InspectDescription(received)
			if err != nil {
				t.Fatal(err)
			}
			requireDescription(t, inspected, want)
		})
	}
}

func TestDescriptionConstructionRejectsIncompleteDocuments(t *testing.T) {
	missingTime := pionDescription(t, []byte(fullDescription))
	missingTime.TimeDescriptions = nil
	nilMedia := pionDescription(t, []byte(fullDescription))
	nilMedia.MediaDescriptions[0] = nil
	for _, tc := range []struct {
		name        string
		description *sdp.SessionDescription
	}{
		{name: "nil"},
		{name: "missing timing", description: missingTime},
		{name: "nil media entry", description: nilMedia},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if body, err := invite.NewDescriptionBody(tc.description); body != nil || !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("plain construction: got body present %t and error %v", body != nil, err)
			}
			if mixed, err := invite.NewMixedDescriptionBody(tc.description, nil); mixed != nil || !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("mixed construction: got multipart present %t and error %v", mixed != nil, err)
			}
		})
	}
}

func FuzzInspectDescription(f *testing.F) {
	f.Add([]byte(fullDescription))
	f.Add([]byte(zeroMediaDescription))
	f.Add([]byte("v=0\r\n"))
	f.Add([]byte("not an SDP document"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 8<<10 {
			return
		}
		message, _ := inviteFixture(t, sdpField, data)
		result, err := invite.InspectDescription(message)
		if err != nil {
			if result != nil || !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("got SDP present %t and error %v for a typed SDP entity", result != nil, err)
			}
			return
		}
		if result == nil {
			t.Fatal("typed SDP entity was reported absent")
		}
		pionDescription(t, marshalDescription(t, result))
	})
}
