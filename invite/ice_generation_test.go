package invite_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/invite"
)

const iceGenerationBase = "v=0\r\no=- 1 1 IN IP4 192.0.2.10\r\ns=ICE example\r\n" +
	"c=IN IP4 192.0.2.10\r\nt=0 0\r\n"

const iceGenerationDefaults = "a=ice-ufrag:base\r\na=ice-pwd:previousDefaultPassword\r\n"
const iceGenerationAudio = "m=audio 5000 RTP/AVP 0\r\na=mid:audio\r\n"
const iceGenerationVideo = "m=video 5002 RTP/AVP 31\r\na=mid:video\r\n"
const iceGenerationChanged = "a=ice-ufrag:next\r\na=ice-pwd:replacementVideoPassword\r\n"

func TestCompareICEGenerationsUsesEffectiveCredentials(t *testing.T) {
	previous := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio+iceGenerationVideo)
	next := iceGenerationDocument(t, iceGenerationAudio+iceGenerationDefaults+iceGenerationVideo+iceGenerationChanged)
	for _, tc := range []struct {
		name     string
		previous *sdp.SessionDescription
		next     *sdp.SessionDescription
		want     []invite.ICEGeneration
	}{
		{name: "first generations", next: previous, want: []invite.ICEGeneration{invite.ICENew, invite.ICENew}},
		{name: "identical", previous: previous, next: previous, want: []invite.ICEGeneration{invite.ICEUnchanged, invite.ICEUnchanged}},
		{name: "move scope and restart one", previous: previous, next: next, want: []invite.ICEGeneration{invite.ICEUnchanged, invite.ICERestarted}},
		{name: "rejected stream is inactive", previous: previous,
			next: iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio+strings.Replace(iceGenerationVideo, "5002", "0", 1)),
			want: []invite.ICEGeneration{invite.ICEUnchanged, invite.ICEInactive}},
		{name: "reactivated stream starts a generation",
			previous: iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio+strings.Replace(iceGenerationVideo, "5002", "0", 1)),
			next:     previous, want: []invite.ICEGeneration{invite.ICEUnchanged, invite.ICENew}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := invite.CompareICEGenerations(tc.previous, tc.next)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("generations = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestCompareICEGenerationsRejectsInvalidContinuity(t *testing.T) {
	previous := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio+iceGenerationVideo)
	for _, tc := range []struct {
		name, next string
		previous   *sdp.SessionDescription
	}{
		{"only username changed", iceGenerationDefaults + iceGenerationAudio + iceGenerationVideo + "a=ice-ufrag:next\r\n", previous},
		{"only password changed", iceGenerationAudio + "a=ice-ufrag:base\r\na=ice-pwd:replacementVideoPassword\r\n", iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio)},
		{"mismatched MID", iceGenerationDefaults + iceGenerationAudio + strings.Replace(iceGenerationVideo, "mid:video", "mid:camera", 1) + iceGenerationChanged, previous},
		{"missing retained position", iceGenerationDefaults + iceGenerationAudio, previous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := invite.CompareICEGenerations(tc.previous, iceGenerationDocument(t, tc.next))
			if got != nil || !errors.Is(err, invite.ErrInvalidICE) {
				t.Fatalf("invalid continuation = %v, %v", got, err)
			}
			if strings.Contains(err.Error(), "replacementVideoPassword") {
				t.Fatal("ICE error included a credential")
			}
		})
	}
}

func iceGenerationDocument(t *testing.T, media string) *sdp.SessionDescription {
	t.Helper()
	description := new(sdp.SessionDescription)
	if err := description.Unmarshal([]byte(iceGenerationBase + media)); err != nil {
		t.Fatal(err)
	}
	return description
}
