package mwi

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestMWINotifierContentOwnsMediaAndCountedBytes(t *testing.T) {
	content := &Content{
		MediaType: sip.MediaType{Type: []byte("text"), Subtype: []byte("plain"), Parameters: []sip.MediaParameter{
			{Name: []byte("charset"), Value: []byte("utf-8")},
		}},
		Bytes: []byte{'a', 0, 'b', 0},
	}
	want := content.MediaType
	want.Type, want.Subtype = bytes.Clone(want.Type), bytes.Clone(want.Subtype)
	want.Parameters = []sip.MediaParameter{{Name: []byte("charset"), Value: []byte("utf-8")}}
	body, err := newNotifyBody(content)
	if err != nil {
		t.Fatal(err)
	}
	clear(content.MediaType.Type)
	clear(content.MediaType.Subtype)
	clear(content.MediaType.Parameters[0].Name)
	clear(content.MediaType.Parameters[0].Value)
	clear(content.Bytes)
	if media := body.MediaType(); !media.Match(want, sip.MediaAllParameters) || !bytes.Equal(body.Bytes(), []byte{'a', 0, 'b', 0}) {
		t.Fatalf("owned media=%+v body=%v", media, body.Bytes())
	}
	if _, err := newNotifyBody(&Content{Bytes: []byte("untyped")}); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("untyped content error: %v", err)
	}
}

func TestMWINotifierClosedBodyProviderRejectsPreparation(t *testing.T) {
	body, err := newNotifyBody(&Content{MediaType: sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, Bytes: []byte("remembered")})
	if err != nil {
		t.Fatal(err)
	}
	n := Notifier{remembered: body}
	if got, err := n.defaultNotifyBody(event.NotifyContent{}); got != body || err != nil {
		t.Fatalf("open body provider = %v, %v", got, err)
	}
	n.clearContent()
	if got, err := n.defaultNotifyBody(event.NotifyContent{}); got != nil || !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("closed body provider = %v, %v", got, err)
	}
}

func TestMWINotifierSummaryAdmissionSelection(t *testing.T) {
	for _, test := range []struct {
		name, value string
		omitted, ok bool
	}{
		{name: "omitted", omitted: true, ok: true},
		{name: "exact", value: MediaType, ok: true},
		{name: "wildcard", value: "application/*", ok: true},
		{name: "irrelevant", value: "text/plain"},
		{name: "empty"},
		{name: "most specific exclusion", value: "application/*, application/simple-message-summary;q=0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var rows []sip.Header
			if !test.omitted {
				row, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte(test.value))
				if err != nil {
					t.Fatal(err)
				}
				rows = append(rows, row)
			}
			selected := selectSummaryMedia(rows)
			if ok := string(selected.Type)+"/"+string(selected.Subtype) == MediaType; ok != test.ok {
				t.Fatalf("selected %+v, want selected=%t", selected, test.ok)
			}
		})
	}
}
