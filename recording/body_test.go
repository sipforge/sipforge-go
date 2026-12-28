package recording_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/recording"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRecordingBodyReplacesEnvelopeAndSnapshotsInput(t *testing.T) {
	message := parseRecordingEntity(t, "text/plain", "old")
	var description sdp.SessionDescription
	if err := description.Unmarshal([]byte("v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=Recording\r\nt=0 0\r\n")); err != nil {
		t.Fatal(err)
	}
	metadata := []byte("<recording/>\x00")
	if err := recording.SetBody(message, &description, metadata); err != nil {
		t.Fatal(err)
	}
	clear(metadata)
	description.SessionName = "Modified"
	message = encodeAndParseRecordingEntity(t, message)
	parts, err := message.Body().Multipart()
	if err != nil || parts.PartCount() != 2 || string(parts.MediaType().Subtype) != "mixed" {
		t.Fatalf("expected SDP and metadata parts, got %v, %v", parts, err)
	}
	metadataPart := parts.PartAt(1)
	if got := parts.FindPartByHeader([]byte("Content-Type"), []byte("application/rs-metadata+xml"), nil); got != metadataPart {
		t.Fatal("metadata part lacks the corrected Content-Type")
	}
	if got := parts.FindPartByHeader([]byte("Content-Disposition"), []byte("recording-session"), nil); got != metadataPart {
		t.Fatal("metadata part lacks the recording disposition")
	}
	if got, present, err := recording.FindMetadata(message, false); err != nil || !present || string(got) != "<recording/>\x00" {
		t.Fatalf("metadata = %q, present = %t, err = %v", got, present, err)
	}
	if got, err := invite.InspectDescription(message); err != nil || got == nil || got.SessionName != "Recording" || len(got.MediaDescriptions) != 0 {
		t.Fatalf("SDP = %+v, err = %v", got, err)
	}
	if err := recording.SetBody(message, nil, []byte{}); err != nil {
		t.Fatal(err)
	}
	message = encodeAndParseRecordingEntity(t, message)
	if _, header, ok := message.FindHeaderByName([]byte("Content-Disposition"), nil, 0); !ok || string(header.Value()) != "recording-session" {
		t.Fatal("metadata-only message lacks the recording disposition")
	}
	if got, present, err := recording.FindMetadata(message, false); err != nil || !present || len(got) != 0 {
		t.Fatalf("empty typed metadata = %q, present = %t, err = %v", got, present, err)
	}
	if err := recording.SetBody(message, nil, nil); err != nil {
		t.Fatal(err)
	}
	message = encodeAndParseRecordingEntity(t, message)
	if _, _, ok := message.FindHeaderByName([]byte("Content-Disposition"), nil, 0); ok {
		t.Fatal("empty message retains a stale disposition")
	}
	if got, present, err := recording.FindMetadata(message, false); err != nil || present || got != nil {
		t.Fatalf("absent metadata = %q, present = %t, err = %v", got, present, err)
	}
}

func TestFindRecordingMetadataWithCountedBorrowAndLegacyType(t *testing.T) {
	const body = "--edge\r\nContent-Type: APPLICATION/RS-METADATA\r\n\r\n<xml/>\x00\r\n" +
		"--edge\r\nContent-Type: application/sdp\r\n\r\nv=0\r\n--edge--\r\n"
	wire := recordingEntityWire(`multipart/mixed;boundary="edge"`, body)
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	if got, present, err := recording.FindMetadata(message, false); err != nil || present || got != nil {
		t.Fatalf("unselected legacy metadata = %q, present = %t, err = %v", got, present, err)
	}
	payload, present, err := recording.FindMetadata(message, true)
	if err != nil || !present || string(payload) != "<xml/>\x00" || cap(payload) != len(payload) {
		t.Fatalf("legacy metadata = %q, present = %t, err = %v", payload, present, err)
	}
	// The native view borrows the parsed frame storage. A wrapper whose only
	// body access is MessageView.Clone retains independent backing bytes.
	copyPayload, copied, err := recording.FindMetadata(struct{ sipforge.MessageView }{message}, true)
	if err != nil || !copied || !bytes.Equal(copyPayload, payload) {
		t.Fatalf("cloned metadata = %q, present = %t, err = %v", copyPayload, copied, err)
	}
	start := bytes.Index(wire, []byte("<xml/>"))
	if &wire[start] != &payload[0] || &wire[start] == &copyPayload[0] {
		t.Fatal("unexpected storage ownership for native and cloned metadata")
	}
}

func TestFindRecordingMetadataRejectsMalformedAndAmbiguousMultipart(t *testing.T) {
	const part = "--edge\r\nContent-Type: application/rs-metadata+xml\r\n\r\n<xml/>\r\n"
	for _, test := range []struct{ name, body string }{
		{"missing close", part},
		{"multiple metadata parts", part + part + "--edge--\r\n"},
		{"malformed nested entity", part + "--edge\r\nContent-Type: multipart/mixed;boundary=unseen\r\n\r\nmissing\r\n--edge--\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := parseRecordingEntity(t, "multipart/mixed;boundary=edge", test.body)
			if got, present, err := recording.FindMetadata(message, false); err == nil || present || got != nil {
				t.Fatalf("invalid multipart metadata = %q, present = %t, err = %v", got, present, err)
			}
		})
	}
}

func recordingEntityWire(media, body string) []byte {
	return fmt.Appendf(nil, "SIP/2.0 200 OK\r\nc: %s\r\nl: %d\r\n\r\n%s", media, len(body), body)
}

func parseRecordingEntity(t *testing.T, media, body string) *sip.Message {
	t.Helper()
	message, err := sip.Parse(recordingEntityWire(media, body))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func encodeAndParseRecordingEntity(t *testing.T, message *sip.Message) *sip.Message {
	t.Helper()
	capacity, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, capacity)
	count, err := message.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := sip.Parse(wire[:count])
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}
