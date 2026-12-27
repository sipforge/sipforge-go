package invite

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"
)

func TestICEInspectionEffectiveScopeAndCandidateSnapshot(t *testing.T) {
	const defaultPassword = "ExampleICEPasswordForAudio01"
	const mediaPassword = "ExampleICEPasswordForVideo02"
	const first = "11 1 UDP 2113937151 192.0.2.41 5004 typ host generation 0"
	const second = "12 1 UDP 1677729535 198.51.100.31 44412 typ srflx raddr 192.0.2.41 rport 5004"
	description := iceInspectionDocument(t,
		"a=ice-ufrag:Base\r\na=ice-pwd:"+defaultPassword+"\r\n"+
			"m=audio 5004 RTP/AVP 0\r\na=mid:one\r\na=ice-ufrag:aU+/\r\na=candidate:"+first+"\r\na=candidate:"+second+"\r\n"+
			"m=video 5006 RTP/AVP 96\r\na=mid:two\r\na=ice-pwd:"+mediaPassword+"\r\na=end-of-candidates\r\n"+
			"m=video 0 RTP/AVP 96\r\na=mid:disabled\r\n"+
			"m=audio 5008 RTP/AVP 0\r\na=mid:mismatch\r\na=ice-mismatch\r\n",
	)
	original, err := description.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sections, err := InspectICE(description)
	if err != nil || len(sections) != 4 {
		t.Fatalf("inspect sections = %d, %v", len(sections), err)
	}
	audio, video, rejected, mismatch := sections[0], sections[1], sections[2], sections[3]
	if !audio.Enabled() || audio.MID != "one" || audio.Credentials != (ICECredentials{"aU+/", defaultPassword}) ||
		audio.EndOfCandidates || !slices.Equal(audio.Candidates, []string{first, second}) {
		t.Fatal("audio section did not retain the inherited password and partial candidates")
	}
	if !video.Enabled() || video.MID != "two" || video.Credentials != (ICECredentials{"Base", mediaPassword}) ||
		!video.EndOfCandidates || len(video.Candidates) != 0 {
		t.Fatal("video section did not retain the inherited username fragment and explicit completion")
	}
	if rejected.Enabled() || !rejected.Rejected || mismatch.Enabled() || !mismatch.Mismatch {
		t.Fatal("rejected or mismatched media was enabled")
	}
	sections[0].Candidates[0] = "changed snapshot"
	wire, err := description.Marshal()
	if err != nil || !bytes.Equal(wire, original) {
		t.Fatalf("inspection or snapshot edit changed the supplied SDP: %v", err)
	}
}

func TestICEInspectionSessionCompletionAppliesToParticipatingMedia(t *testing.T) {
	const media = "m=audio 5004 RTP/AVP 0\r\nm=video 5006 RTP/AVP 96\r\n" +
		"m=video 0 RTP/AVP 96\r\nm=audio 5008 RTP/AVP 0\r\na=ice-mismatch\r\n"
	const credentials = "a=ice-ufrag:Base\r\na=ice-pwd:ExampleICEPasswordForSession\r\n"
	description := iceInspectionDocument(t, credentials+"a=end-of-candidates\r\n"+media)
	sections, err := InspectICE(description)
	if err != nil || len(sections) != 4 {
		t.Fatalf("session completion = %d sections, %v", len(sections), err)
	}
	for i, section := range sections {
		if complete := i < 2; section.EndOfCandidates != complete {
			t.Fatalf("media %d completion = %t, want %t", i+1, section.EndOfCandidates, complete)
		}
	}
	for _, invalid := range []string{"a=end-of-candidates:value\r\n", "a=ice-mismatch\r\n"} {
		if _, err := InspectICE(iceInspectionDocument(t, credentials+invalid+media)); !errors.Is(err, ErrInvalidICE) {
			t.Fatalf("invalid session attribute returned %v", err)
		}
	}
}

func TestICEInspectionRejectsAmbiguousAndIncompleteMedia(t *testing.T) {
	const firstPassword = "ExampleICEPasswordAlpha01"
	const secondPassword = "ExampleICEPasswordBeta002"
	const active = "m=audio 5004 RTP/AVP 0\r\n"
	const inactive = "m=audio 0 RTP/AVP 0\r\n"
	const base = "a=ice-ufrag:Base\r\na=ice-pwd:" + firstPassword + "\r\n"
	for _, tc := range []struct {
		name, attributes string
	}{
		{name: "duplicate session credentials", attributes: base + "a=ice-ufrag:Base\r\n" + active},
		{name: "duplicate media credentials", attributes: active + base + "a=ice-pwd:" + firstPassword + "\r\n"},
		{name: "duplicate MID in a media section", attributes: active + "a=mid:audio\r\na=mid:other\r\n"},
		{name: "duplicate MID across active and rejected sections", attributes: active + "a=mid:audio\r\n" + inactive + "a=mid:audio\r\n"},
		{name: "credential without effective pair", attributes: "a=ice-ufrag:Base\r\n" + active},
		{name: "candidate without effective pair", attributes: active + "a=candidate:11 1 UDP 2113937151 192.0.2.41 5004 typ host\r\n"},
		{name: "inconsistent shared username fragment", attributes: base + active + active + "a=ice-pwd:" + secondPassword + "\r\n"},
		{name: "too short username fragment", attributes: base + active + "a=ice-ufrag:abc\r\n"},
		{name: "invalid password character", attributes: "a=ice-ufrag:Base\r\na=ice-pwd:" + secondPassword + "_\r\n" + active},
		{name: "completion with a value", attributes: base + active + "a=end-of-candidates:value\r\n"},
		{name: "mismatch with a value", attributes: base + active + "a=ice-mismatch:value\r\n"},
		{name: "oversize password", attributes: "a=ice-ufrag:Base\r\na=ice-pwd:" + strings.Repeat("x", 257) + "\r\n" + active},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InspectICE(iceInspectionDocument(t, tc.attributes))
			if got != nil || !errors.Is(err, ErrInvalidICE) {
				t.Fatalf("malformed ICE inspection returned %d results and %v", len(got), err)
			}
			if strings.Contains(err.Error(), firstPassword) || strings.Contains(err.Error(), secondPassword) {
				t.Fatal("ICE error exposed a credential value")
			}
		})
	}
}

func TestICEInspectionDoesNotInferUseOnInactiveSections(t *testing.T) {
	description := iceInspectionDocument(t,
		"a=ice-options:ice2 trickle\r\n"+
			"m=audio 5004 RTP/AVP 0\r\na=mid:ordinary\r\n"+
			"m=audio 0 RTP/AVP 0\r\na=mid:rejected\r\na=ice-ufrag:Dead\r\n"+
			"m=audio 5006 RTP/AVP 0\r\na=mid:mismatch\r\na=ice-ufrag:Fail\r\na=ice-mismatch\r\n"+
			"m=audio 5008 RTP/AVP 0\r\na=mid:extended\r\na=ice-ufrag:"+strings.Repeat("X", 256)+"\r\na=ice-pwd:"+strings.Repeat("Y", 256)+"\r\n",
	)
	sections, err := InspectICE(description)
	if err != nil || len(sections) != 4 {
		t.Fatalf("inspect sections = %d, %v", len(sections), err)
	}
	if sections[0].Enabled() || sections[1].Enabled() || sections[2].Enabled() || !sections[3].Enabled() {
		t.Fatal("wrong ICE participation with unsupported, rejected, mismatched and extended credentials")
	}
}

func iceInspectionDocument(t *testing.T, attributes string) *sdp.SessionDescription {
	t.Helper()
	wire := []byte("v=0\r\no=- 4890132 1 IN IP4 192.0.2.41\r\ns=ICE inspection\r\nc=IN IP4 192.0.2.41\r\nt=0 0\r\n" + attributes)
	description := new(sdp.SessionDescription)
	if err := description.Unmarshal(wire); err != nil {
		t.Fatal("invalid inspection fixture")
	}
	return description
}
