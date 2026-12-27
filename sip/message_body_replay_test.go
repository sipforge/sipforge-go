package sip

import "testing"

func TestMessageBodyReplayable(t *testing.T) {
	content, err := NewBody(MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("bytes\x00"))
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	application, err := NewApplicationBody(MediaType{}, ApplicationBody{
		Write: func([]byte) (int, error) {
			calls++
			return 0, nil
		},
		Duplicate: func() (ApplicationBody, error) {
			calls++
			return ApplicationBody{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	media := MediaType{
		Type: []byte("multipart"), Subtype: []byte("mixed"),
		Parameters: []MediaParameter{{Name: []byte("boundary"), Value: []byte("Received")}},
	}
	raw, err := ParseMultipart([]byte("--Received\r\n\r\nraw\r\n--Received--\r\n"), media)
	if err != nil {
		t.Fatal(err)
	}
	plainMultipart := newReplayTestMultipart(t, "Plain", content)
	nested := newReplayTestMultipart(t, "Nested", application)
	for _, tc := range []struct {
		name string
		body *Body
		want bool
	}{
		{name: "absent", want: true},
		{name: "bytes", body: content, want: true},
		{name: "application", body: application},
		{name: "received multipart", body: raw.Body(), want: true},
		{name: "constructed multipart", body: plainMultipart.Body(), want: true},
		{name: "nested byte multipart", body: newReplayTestMultipart(t, "Outer", plainMultipart.Body()).Body(), want: true},
		{name: "nested application", body: newReplayTestMultipart(t, "Outer", nested.Body()).Body()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, err := NewResponse(200, []byte("OK"))
			if err != nil {
				t.Fatal(err)
			}
			if err := message.SetBody(tc.body); err != nil {
				t.Fatal(err)
			}
			if got := message.BodyReplayable(); got != tc.want {
				t.Fatalf("BodyReplayable = %t; want %t", got, tc.want)
			}
		})
	}
	if calls != 0 {
		t.Fatalf("checking replayability invoked application hooks %d times", calls)
	}
}

func newReplayTestMultipart(t *testing.T, boundary string, body *Body) *Multipart {
	t.Helper()
	multipart, err := NewMultipart(MediaType{}, []byte(boundary))
	if err != nil {
		t.Fatal(err)
	}
	part := NewMultipartPart()
	if err := part.SetBody(body); err != nil {
		t.Fatal(err)
	}
	if err := multipart.AppendPart(part); err != nil {
		t.Fatal(err)
	}
	return multipart
}

func TestMessageBodyReplayableChecksDepthOfSharedMultipart(t *testing.T) {
	leaf := &Multipart{parts: []*MultipartPart{{body: &Body{}}}}
	shared := &Multipart{parts: []*MultipartPart{{body: leaf.Body()}}}
	nested := shared
	for range maxMultipartDepth - 3 {
		nested = &Multipart{parts: []*MultipartPart{{body: nested.Body()}}}
	}
	root := &Multipart{parts: []*MultipartPart{{body: shared.Body()}, {body: nested.Body()}}}
	message, err := NewResponse(200, []byte("OK"))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.SetBody(root.Body()); err != nil {
		t.Fatal(err)
	}
	if !message.BodyReplayable() {
		t.Fatal("shared multipart within the depth limit should be replayable")
	}
	root.parts[1].body = (&Multipart{parts: []*MultipartPart{{body: nested.Body()}}}).Body()
	if message.BodyReplayable() {
		t.Fatal("a shallow visit to the shared multipart masked excessive nesting")
	}
}
