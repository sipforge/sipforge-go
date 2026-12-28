package transfer_test

import (
	"bytes"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

func TestREFERStatusFragmentHonorsCountedBodyAndMedia(t *testing.T) {
	const failure = "SIP/2.0 486 Target Busy\r\nRetry-After: 6\r\n"
	source := []byte(failure + "\xff")
	media := sip.MediaType{
		Type: []byte("Message"), Subtype: []byte("SIPFrag"),
		Parameters: []sip.MediaParameter{{Name: []byte("Version"), Value: []byte("2.0")}},
	}
	body, err := sip.NewBody(media, source[:len(failure):len(failure)])
	if err != nil {
		t.Fatal(err)
	}
	first, err := transfer.ParseStatusFragment(body)
	if err != nil || first.StatusCode != 486 || first.Reason != "Target Busy" || !bytes.Equal(first.Bytes, []byte(failure)) ||
		len(first.Media.Parameters) != 1 || string(first.Media.Parameters[0].Value) != "2.0" {
		t.Fatalf("fragment = %+v, %v", first, err)
	}
	if !bytes.Equal(source, []byte(failure+"\xff")) {
		t.Fatal("reading counted SIP fragment changed the source or its guard")
	}
	clear(source)
	clear(first.Bytes)
	clear(first.Media.Type)
	second, err := transfer.ParseStatusFragment(body)
	if err != nil || string(second.Bytes) != failure || string(second.Media.Type) != "Message" {
		t.Fatalf("reading independent fragment = %+v, %v", second, err)
	}

	trying, err := transfer.NewStatusBody(100, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := transfer.ParseStatusFragment(trying)
	if err != nil || got.StatusCode != 100 || got.Reason != "Trying" || string(got.Bytes) != "SIP/2.0 100 Trying\r\n" {
		t.Fatalf("default missing-version fragment = %+v, %v", got, err)
	}

	for _, test := range []struct {
		name, major, version, bytes string
	}{
		{"wrong media", "application", "", "SIP/2.0 180 Ringing\r\n"},
		{"wrong version", "message", "3.0", "SIP/2.0 180 Ringing\r\n"},
		{"truncated status line", "message", "", "SIP/2.0 180 Ringing"},
		{"request instead of status", "message", "", "INVITE sip:target@example.test SIP/2.0\r\n"},
		{"malformed extra field", "message", "", "SIP/2.0 180 Ringing\r\nMalformed field\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			offer := sip.MediaType{Type: []byte(test.major), Subtype: []byte("sipfrag")}
			if test.version != "" {
				offer.Parameters = []sip.MediaParameter{{Name: []byte("version"), Value: []byte(test.version)}}
			}
			input, err := sip.NewBody(offer, []byte(test.bytes))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := transfer.ParseStatusFragment(input); err == nil || got.StatusCode != 0 || len(got.Bytes) != 0 {
				t.Fatalf("invalid fragment produced %+v, %v", got, err)
			}
		})
	}
}
