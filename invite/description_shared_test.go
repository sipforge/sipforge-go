package invite

import (
	"errors"
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDescriptionInspectSharedMixedWithoutSDP(t *testing.T) {
	const layers = 7
	var containers []*sip.Multipart
	leaf := newSharedDescriptionMultipart(t, "leaf")
	addSharedDescriptionPart(t, leaf, "text", "plain", "notes", "")
	containers = append(containers, leaf)
	for i := range layers {
		container := newSharedDescriptionMultipart(t, fmt.Sprintf("layer-%02d", i))
		appendSharedDescriptionBody(t, container, containers[i].Body(), "")
		appendSharedDescriptionBody(t, container, containers[i].Body(), "")
		containers = append(containers, container)
	}
	root := containers[layers]
	message := newSharedDescriptionMessage(t, root.Body())
	description, err := InspectDescription(message)
	if description != nil || err != nil {
		t.Fatalf("shared mixed with unrelated leaves: description %v, error %v", description, err)
	}
	var candidate descriptionCandidate
	if err := candidate.scan(message.Body(), root.MediaType(), message, 0); err != nil {
		t.Fatal(err)
	}
	if len(candidate.sessionFree) != len(containers) {
		t.Fatalf("cached %d unique containers, want %d", len(candidate.sessionFree), len(containers))
	}
	for i, container := range containers {
		if depth, ok := candidate.sessionFree[container]; !ok || depth != layers-i {
			t.Fatalf("container %d: cached depth %d present %t, want %d", i, depth, ok, layers-i)
		}
	}
}

func TestDescriptionInspectSharedSDPRemainsAmbiguous(t *testing.T) {
	shared := newSharedDescriptionMultipart(t, "common")
	addSharedDescriptionPart(t, shared, "application", "sdp", sharedDescriptionSDP, "")
	root := newSharedDescriptionMultipart(t, "root")
	appendSharedDescriptionBody(t, root, shared.Body(), "")
	message := newSharedDescriptionMessage(t, root.Body())
	if description, err := InspectDescription(message); description == nil || err != nil {
		t.Fatalf("single shared SDP occurrence: description %v, error %v", description, err)
	}
	appendSharedDescriptionBody(t, root, shared.Body(), "")
	if description, err := InspectDescription(message); description != nil || !errors.Is(err, ErrInvalidDescription) {
		t.Fatalf("duplicate shared SDP occurrence: description %v, error %v", description, err)
	}
}

func TestDescriptionInspectSharedMixedRevalidatesGreaterDepth(t *testing.T) {
	root := newSharedDescriptionMultipart(t, "root")
	shared := newSharedDescriptionMultipart(t, "shared")
	appendSharedDescriptionBody(t, root, shared.Body(), "")
	deeper := shared
	for i := range descriptionMultipartDepth - 2 {
		outer := newSharedDescriptionMultipart(t, fmt.Sprintf("outer-%02d", i))
		appendSharedDescriptionBody(t, outer, deeper.Body(), "")
		deeper = outer
	}
	appendSharedDescriptionBody(t, root, deeper.Body(), "")

	// This local edit is legal by itself. Through the second occurrence
	// of shared, the new child exceeds the whole message's nesting bound.
	child := newSharedDescriptionMultipart(t, "child")
	appendSharedDescriptionBody(t, shared, child.Body(), "")
	message := newSharedDescriptionMessage(t, root.Body())
	if description, err := InspectDescription(message); description != nil || !errors.Is(err, ErrInvalidDescription) {
		t.Fatalf("shared mixed at excessive depth: description %v, error %v", description, err)
	}
}

func TestDescriptionInspectDispositionAllowsBareParameter(t *testing.T) {
	for _, disposition := range []string{"", "SeSSion; x-flag; handling=optional", "render; x-flag; handling=optional"} {
		name := disposition
		if name == "" {
			name = "default session"
		}
		want := disposition != "render; x-flag; handling=optional"
		t.Run(name, func(t *testing.T) {
			body := newSharedDescriptionBody(t, "application", "sdp", sharedDescriptionSDP)
			message := newSharedDescriptionMessage(t, body)
			if disposition != "" {
				if err := message.AppendHeader(sharedDescriptionDisposition(t, disposition)); err != nil {
					t.Fatal(err)
				}
			}
			check := func(message *sip.Message) {
				t.Helper()
				if description, err := InspectDescription(message); (description != nil) != want || err != nil {
					t.Fatalf("disposition %q: description %v, error %v, wanted description %t", disposition, description, err, want)
				}
			}
			check(message)

			mixed := newSharedDescriptionMultipart(t, "mixed")
			appendSharedDescriptionBody(t, mixed, body, disposition)
			check(newSharedDescriptionMessage(t, mixed.Body()))
		})
	}
}

func TestDescriptionInspectConstructedPartContentType(t *testing.T) {
	for _, tc := range []struct {
		name        string
		headerName  string
		headerValue string
		bodyMedia   sip.MediaType
		wantInvalid bool
	}{
		{
			name: "conflicting explicit media", headerName: "Content-Type", headerValue: "text/plain",
			bodyMedia: sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp")}, wantInvalid: true,
		},
		{
			name: "compact name is unrelated in MIME", headerName: "c", headerValue: "text/plain",
			bodyMedia: sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp")},
		},
		{
			name: "explicit media supplies the body type", headerName: "Content-Type", headerValue: "application/sdp",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := sip.NewBody(tc.bodyMedia, []byte(sharedDescriptionSDP))
			if err != nil {
				t.Fatal(err)
			}
			part := sip.NewMultipartPart()
			if err := part.SetBody(body); err != nil {
				t.Fatal(err)
			}
			header, err := sip.NewGenericHeader([]byte(tc.headerName), []byte(tc.headerValue))
			if err != nil {
				t.Fatal(err)
			}
			if err := part.AppendHeader(header); err != nil {
				t.Fatal(err)
			}
			mixed := newSharedDescriptionMultipart(t, "mixed")
			if err := mixed.AppendPart(part); err != nil {
				t.Fatal(err)
			}
			description, err := InspectDescription(newSharedDescriptionMessage(t, mixed.Body()))
			if tc.wantInvalid {
				if description != nil || !errors.Is(err, ErrInvalidDescription) {
					t.Fatalf("constructed part: description %v, error %v, want invalid description", description, err)
				}
			} else if description == nil || err != nil {
				t.Fatalf("constructed part: description %v, error %v, want valid description", description, err)
			}
		})
	}
}

func TestDescriptionMediaComparisonUsesEachParameterOnce(t *testing.T) {
	first := sip.MediaParameter{Name: []byte("first"), Value: []byte("1")}
	second := sip.MediaParameter{Name: []byte("second"), Value: []byte("2")}
	media := sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp"), Parameters: []sip.MediaParameter{first, second}}
	reordered := media
	reordered.Parameters = []sip.MediaParameter{second, first}
	if !equalDescriptionMedia(media, reordered) {
		t.Fatal("parameters with different order and equal values should match")
	}
	duplicate := media
	duplicate.Parameters = []sip.MediaParameter{first, first}
	if equalDescriptionMedia(media, duplicate) {
		t.Fatal("a repeated parameter must not match two distinct parameters")
	}
}

const sharedDescriptionSDP = "v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=Shared description\r\nt=0 0\r\n"

func newSharedDescriptionMultipart(t *testing.T, boundary string) *sip.Multipart {
	t.Helper()
	mixed, err := sip.NewMultipart(sip.MediaType{}, []byte(boundary))
	if err != nil {
		t.Fatal(err)
	}
	return mixed
}

func addSharedDescriptionPart(t *testing.T, mixed *sip.Multipart, mainType, subType, value, disposition string) {
	t.Helper()
	appendSharedDescriptionBody(t, mixed, newSharedDescriptionBody(t, mainType, subType, value), disposition)
}

func newSharedDescriptionBody(t *testing.T, mainType, subType, value string) *sip.Body {
	t.Helper()
	body, err := sip.NewBody(sip.MediaType{Type: []byte(mainType), Subtype: []byte(subType)}, []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func appendSharedDescriptionBody(t *testing.T, mixed *sip.Multipart, body *sip.Body, disposition string) {
	t.Helper()
	part := sip.NewMultipartPart()
	if err := part.SetBody(body); err != nil {
		t.Fatal(err)
	}
	if disposition != "" {
		if err := part.AppendHeader(sharedDescriptionDisposition(t, disposition)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mixed.AppendPart(part); err != nil {
		t.Fatal(err)
	}
}

func sharedDescriptionDisposition(t *testing.T, disposition string) sip.Header {
	t.Helper()
	header, err := sip.NewGenericHeader([]byte("Content-Disposition"), []byte(disposition))
	if err != nil {
		t.Fatal(err)
	}
	return header
}

func newSharedDescriptionMessage(t *testing.T, body *sip.Body) *sip.Message {
	t.Helper()
	message, err := sip.Parse([]byte("INVITE sip:callee@example.test SIP/2.0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.SetBody(body); err != nil {
		t.Fatal(err)
	}
	return message
}
