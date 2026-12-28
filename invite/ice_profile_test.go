package invite_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go/invite"
)

const (
	iceOfferUfrag       = "of01"
	iceOfferPwd         = "Offer1234567890123456789"
	iceAnswerUfrag      = "an01"
	iceAnswerPwd        = "Answer1234567890123456789"
	iceVideoUfrag       = "vid1"
	iceAnswerVideoUfrag = "vid2"
	iceVideoPwd         = "Video1234567890123456789"
)

var (
	iceOfferAudioCandidates = []string{
		"h1 1 UDP 2130706431 192.0.2.11 41000 typ host generation 0 network-id 2 x-label local-audio",
		"s1 1 UDP 1694498815 198.51.100.55 51000 typ srflx raddr 192.0.2.11 rport 41000 generation 0 x-label reflected",
		"r1 1 UDP 16777215 203.0.113.91 52000 typ relay raddr 198.51.100.55 rport 51000 generation 0 x-origin external-allocation",
	}
	iceOfferVideoCandidates = []string{
		"h2 1 UDP 2130706175 192.0.2.22 42000 typ host generation 0 network-cost 20 x-label partial",
	}
	iceAnswerAudioCandidates = []string{
		"ah 1 UDP 2130706431 2001:db8:20::17 53000 typ host generation 0 x-network lab",
	}
	iceAnswerVideoCandidates = []string{
		"vh 1 UDP 2130706431 2001:db8:20::18 43000 typ host generation 0",
		"vr 1 UDP 16777215 2001:db8:20::19 54000 typ relay raddr 2001:db8:20::18 rport 43000 generation 0 x-origin external-allocation",
	}
)

func iceFixtureConnection(address, family string) *sdp.ConnectionInformation {
	return &sdp.ConnectionInformation{NetworkType: "IN", AddressType: family, Address: &sdp.Address{Address: address}}
}

// Build full peer media documents using only Pion's SDP structures. The
// candidate values are fixture metadata, including a supplied relay address.
func icePlainProfile(answer bool) *sdp.SessionDescription {
	origin, family, audioAddress, videoAddress := "192.0.2.11", "IP4", "203.0.113.91", "192.0.2.22"
	username, audioDirection, videoDirection := "offerer", "sendrecv", "sendonly"
	id, version, audioPort, videoPort := uint64(50910), uint64(7), 52000, 42000
	if answer {
		origin, family, audioAddress, videoAddress = "2001:db8:20::17", "IP6", "2001:db8:20::17", "2001:db8:20::19"
		username, audioDirection, videoDirection = "answerer", "recvonly", "recvonly"
		id, version, audioPort, videoPort = 50911, 12, 53000, 54000
	}
	return &sdp.SessionDescription{
		Origin: sdp.Origin{
			Username: username, SessionID: id, SessionVersion: version,
			NetworkType: "IN", AddressType: family, UnicastAddress: origin,
		},
		SessionName: "Full typed ICE fixture", ConnectionInformation: iceFixtureConnection(audioAddress, family),
		TimeDescriptions: []sdp.TimeDescription{{Timing: sdp.Timing{StartTime: 0, StopTime: 0}}},
		Attributes:       []sdp.Attribute{{Key: "x-session-example", Value: "retained metadata"}},
		MediaDescriptions: []*sdp.MediaDescription{
			{
				MediaName: sdp.MediaName{Media: "audio", Port: sdp.RangedPort{Value: audioPort}, Protos: []string{"RTP", "AVP"}, Formats: []string{"0"}},
				Attributes: []sdp.Attribute{
					{Key: "mid", Value: "audio"}, {Key: "rtpmap", Value: "0 PCMU/8000"},
					{Key: audioDirection}, {Key: "rtcp-mux"}, {Key: "x-audio-example", Value: "application data"},
				},
			},
			{
				MediaName:             sdp.MediaName{Media: "video", Port: sdp.RangedPort{Value: videoPort}, Protos: []string{"RTP", "AVP"}, Formats: []string{"96"}},
				ConnectionInformation: iceFixtureConnection(videoAddress, family),
				Attributes: []sdp.Attribute{
					{Key: "mid", Value: "video"}, {Key: "rtpmap", Value: "96 H264/90000"},
					{Key: videoDirection}, {Key: "rtcp-mux"}, {Key: "x-video-example", Value: "reordered only by application"},
				},
			},
		},
	}
}

func iceMediaAttributes(media *sdp.MediaDescription, username, password string, candidates []string, complete bool) {
	if username != "" {
		media.Attributes = append(media.Attributes, sdp.Attribute{Key: "ice-ufrag", Value: username})
	}
	if password != "" {
		media.Attributes = append(media.Attributes, sdp.Attribute{Key: "ice-pwd", Value: password})
	}
	for _, candidate := range candidates {
		media.Attributes = append(media.Attributes, sdp.Attribute{Key: "candidate", Value: candidate})
	}
	if complete {
		media.Attributes = append(media.Attributes, sdp.Attribute{Key: "end-of-candidates"})
	}
}

func iceFullProfile(answer bool) *sdp.SessionDescription {
	description := icePlainProfile(answer)
	username, password := iceOfferUfrag, iceOfferPwd
	audio, video := iceOfferAudioCandidates, iceOfferVideoCandidates
	videoUsername, videoPassword := iceVideoUfrag, ""
	if answer {
		username, password = iceAnswerUfrag, iceAnswerPwd
		audio, video = iceAnswerAudioCandidates, iceAnswerVideoCandidates
		videoUsername, videoPassword = iceAnswerVideoUfrag, iceVideoPwd
	}
	description.Attributes = append(description.Attributes,
		sdp.Attribute{Key: "ice-ufrag", Value: username},
		sdp.Attribute{Key: "ice-pwd", Value: password},
		sdp.Attribute{Key: "ice-options", Value: "trickle ice2"},
	)
	iceMediaAttributes(description.MediaDescriptions[0], "", "", audio, !answer)
	iceMediaAttributes(description.MediaDescriptions[1], videoUsername, videoPassword, video, answer)
	return description
}

func iceSections(t *testing.T, description *sdp.SessionDescription) []invite.ICESection {
	t.Helper()
	sections, err := invite.InspectICE(description)
	if err != nil {
		t.Fatal(err)
	}
	return sections
}

func requireICEScopedSection(t *testing.T, section invite.ICESection, mid, username, password string, candidates []string, complete bool) {
	t.Helper()
	if section.MID != mid || section.Credentials.UsernameFragment != username || section.Credentials.Password != password ||
		!slices.Equal(section.Candidates, candidates) || section.EndOfCandidates != complete ||
		section.Rejected || section.Mismatch || !section.Enabled() {
		t.Fatalf("ICE section %q did not preserve its effective scope, candidate order or completion: candidates=%q complete=%t enabled=%t",
			section.MID, section.Candidates, section.EndOfCandidates, section.Enabled())
	}
}

func TestICEInspectUsesIndependentCredentialScopesAndOwnedCandidates(t *testing.T) {
	description := icePlainProfile(false)
	description.Attributes = append(description.Attributes,
		sdp.Attribute{Key: "ice-ufrag", Value: iceOfferUfrag},
		sdp.Attribute{Key: "ice-pwd", Value: iceOfferPwd},
	)
	// Each section overrides a different attribute. The video can inherit
	// the default username with its own password because audio has another
	// effective username.
	iceMediaAttributes(description.MediaDescriptions[0], "audioSpecific", "", iceOfferAudioCandidates, true)
	iceMediaAttributes(description.MediaDescriptions[1], "", iceVideoPwd, iceOfferVideoCandidates, false)
	before := marshalDescription(t, description)
	sections := iceSections(t, description)
	if len(sections) != 2 {
		t.Fatalf("got %d ICE sections, want ordered audio and video", len(sections))
	}
	requireICEScopedSection(t, sections[0], "audio", "audioSpecific", iceOfferPwd, iceOfferAudioCandidates, true)
	requireICEScopedSection(t, sections[1], "video", iceOfferUfrag, iceVideoPwd, iceOfferVideoCandidates, false)

	sections[0].Candidates[0] = "changed by inspection caller"
	sections[0].Credentials.UsernameFragment = "changedCopy"
	requireDescription(t, description, before)
	resnapshot := iceSections(t, description)
	requireICEScopedSection(t, resnapshot[0], "audio", "audioSpecific", iceOfferPwd, iceOfferAudioCandidates, true)
	// Mutating the input after the read does not replace values in a prior snapshot.
	description.MediaDescriptions[1].Attributes = nil
	requireICEScopedSection(t, resnapshot[1], "video", iceOfferUfrag, iceVideoPwd, iceOfferVideoCandidates, false)
}

func TestICEInspectRejectsIncompleteOrConflictingCredentialsWithoutEchoing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		media0    []sdp.Attribute
		media1    []sdp.Attribute
		sensitive []string
	}{
		{
			name:      "username without password",
			media0:    []sdp.Attribute{{Key: "ice-ufrag", Value: "SensitiveName"}},
			sensitive: []string{"SensitiveName"},
		},
		{
			name:      "password without username",
			media0:    []sdp.Attribute{{Key: "ice-pwd", Value: iceOfferPwd}},
			sensitive: []string{iceOfferPwd},
		},
		{
			name:      "invalid username token",
			media0:    []sdp.Attribute{{Key: "ice-ufrag", Value: "Secret Name"}, {Key: "ice-pwd", Value: iceOfferPwd}},
			sensitive: []string{"Secret Name", iceOfferPwd},
		},
		{
			name:      "password shorter than floor",
			media0:    []sdp.Attribute{{Key: "ice-ufrag", Value: iceOfferUfrag}, {Key: "ice-pwd", Value: "secret123"}},
			sensitive: []string{iceOfferUfrag, "secret123"},
		},
		{
			name:      "same effective username with different passwords",
			media0:    []sdp.Attribute{{Key: "ice-ufrag", Value: "sameUser"}, {Key: "ice-pwd", Value: iceOfferPwd}},
			media1:    []sdp.Attribute{{Key: "ice-ufrag", Value: "sameUser"}, {Key: "ice-pwd", Value: iceVideoPwd}},
			sensitive: []string{"sameUser", iceOfferPwd, iceVideoPwd},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			description := icePlainProfile(false)
			description.MediaDescriptions[0].Attributes = append(description.MediaDescriptions[0].Attributes, tc.media0...)
			description.MediaDescriptions[1].Attributes = append(description.MediaDescriptions[1].Attributes, tc.media1...)
			sections, err := invite.InspectICE(description)
			if err == nil || sections != nil {
				t.Fatalf("invalid ICE description returned usable sections (%d) without a rejection", len(sections))
			}
			for _, secret := range tc.sensitive {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("ICE validator included a credential value in its error")
				}
			}
		})
	}
}

func TestICEPrepareAnswerToNonICEOfferOwnsPlainSDP(t *testing.T) {
	offer := icePlainProfile(false)
	proposed := iceFullProfile(true)
	proposed.Attributes = append(proposed.Attributes, sdp.Attribute{Key: "ice-lite"})
	proposed.MediaDescriptions[0].Attributes = append(proposed.MediaDescriptions[0].Attributes,
		sdp.Attribute{Key: "remote-candidates", Value: "1 192.0.2.11 41000"})
	beforeOffer, beforeAnswer := marshalDescription(t, offer), marshalDescription(t, proposed)

	plain, err := invite.PrepareICEAnswer(offer, proposed)
	if err != nil {
		t.Fatal(err)
	}
	requireDescription(t, plain, marshalDescription(t, icePlainProfile(true)))
	requireDescription(t, offer, beforeOffer)
	requireDescription(t, proposed, beforeAnswer)
	sections := iceSections(t, plain)
	if len(sections) != 2 || sections[0].Enabled() || sections[1].Enabled() {
		t.Fatal("answer filtering activated ICE for a non-ICE offer")
	}

	plain.ConnectionInformation.Address.Address = "2001:db8:99::22"
	plain.MediaDescriptions[0].Attributes[0].Value = "app-edited-mid"
	plain.MediaDescriptions[0].MediaName.Formats[0] = "18"
	requireDescription(t, offer, beforeOffer)
	requireDescription(t, proposed, beforeAnswer)
}

func iceFourSectionProfile(answer bool) *sdp.SessionDescription {
	out := icePlainProfile(answer)
	for i, mid := range []string{"mismatch-video", "rejected-video"} {
		video := icePlainProfile(answer).MediaDescriptions[1]
		video.Attributes[0].Value = mid
		video.MediaName.Port.Value += (i + 1) * 100
		out.MediaDescriptions = append(out.MediaDescriptions, video)
	}
	return out
}

func TestICEPrepareMixedAnswerPreservesFallbackAndRejectsPerSection(t *testing.T) {
	offer, proposed := iceFourSectionProfile(false), iceFourSectionProfile(true)
	iceMediaAttributes(offer.MediaDescriptions[0], iceOfferUfrag, iceOfferPwd, iceOfferAudioCandidates, true)
	iceMediaAttributes(offer.MediaDescriptions[2], iceVideoUfrag, iceVideoPwd, iceOfferVideoCandidates, false)
	iceMediaAttributes(offer.MediaDescriptions[3], iceVideoUfrag, iceVideoPwd, nil, false)

	proposed.Attributes = append(proposed.Attributes,
		sdp.Attribute{Key: "ice-ufrag", Value: iceAnswerUfrag},
		sdp.Attribute{Key: "ice-pwd", Value: iceAnswerPwd},
		sdp.Attribute{Key: "ice-options", Value: "trickle ice2"},
	)
	for _, medium := range proposed.MediaDescriptions {
		iceMediaAttributes(medium, "", "", iceAnswerAudioCandidates, true)
	}
	proposed.MediaDescriptions[2].Attributes = append(proposed.MediaDescriptions[2].Attributes, sdp.Attribute{Key: "ice-mismatch"})
	proposed.MediaDescriptions[3].MediaName.Port.Value = 0

	wantPlain := iceFourSectionProfile(true)
	wantPlain.MediaDescriptions[3].MediaName.Port.Value = 0
	offerBytes, proposedBytes := marshalDescription(t, offer), marshalDescription(t, proposed)
	prepared, err := invite.PrepareICEAnswer(offer, proposed)
	if err != nil {
		t.Fatal(err)
	}
	requireDescription(t, offer, offerBytes)
	requireDescription(t, proposed, proposedBytes)

	if _, has := prepared.Attribute("ice-ufrag"); has {
		t.Fatal("mixed answer left a session default username on fallback media")
	}
	if _, has := prepared.Attribute("ice-pwd"); has {
		t.Fatal("mixed answer left a session default password on fallback media")
	}
	for i, medium := range prepared.MediaDescriptions {
		want := wantPlain.MediaDescriptions[i]
		if medium.MediaName.String() != want.MediaName.String() ||
			(medium.ConnectionInformation == nil) != (want.ConnectionInformation == nil) {
			t.Fatalf("ICE answer changed media %d endpoint or formats", i)
		}
		if want.ConnectionInformation != nil && medium.ConnectionInformation.String() != want.ConnectionInformation.String() {
			t.Fatalf("ICE answer changed media %d connection", i)
		}
		if i == 1 || i == 3 {
			if !slices.Equal(medium.Attributes, want.Attributes) {
				t.Fatalf("non-ICE or rejected media %d did not preserve exactly the ordinary SDP attributes", i)
			}
		} else if len(medium.Attributes) < len(want.Attributes) || !slices.Equal(medium.Attributes[:len(want.Attributes)], want.Attributes) {
			t.Fatalf("ICE answer changed ordinary attributes on media %d", i)
		}
	}
	exchange, err := invite.InspectICEExchange(offer, prepared)
	if err != nil {
		t.Fatal(err)
	}
	if len(exchange) != 4 {
		t.Fatalf("mixed ICE exchange has %d media, want four", len(exchange))
	}
	requireICEScopedSection(t, exchange[0].Answer, "audio", iceAnswerUfrag, iceAnswerPwd, iceAnswerAudioCandidates, true)
	if !exchange[0].Enabled() || exchange[1].Enabled() || exchange[2].Enabled() || exchange[3].Enabled() ||
		exchange[1].Offer.Enabled() || !exchange[2].Offer.Enabled() || !exchange[2].Answer.Mismatch ||
		len(exchange[2].Answer.Candidates) != 0 || !exchange[3].Answer.Rejected {
		t.Fatal("mixed exchange did not distinguish active, fallback, mismatch and rejected media")
	}

	exchange[0].Offer.Candidates[0] = "changed by the application"
	exchange[0].Answer.Candidates[0] = "changed by the application"
	requireDescription(t, offer, offerBytes)
	sectionsAgain := iceSections(t, prepared)
	requireICEScopedSection(t, sectionsAgain[0], "audio", iceAnswerUfrag, iceAnswerPwd, iceAnswerAudioCandidates, true)
}

func TestICEExchangeWithNonICEAnswerEndsICEWithoutOwningInputs(t *testing.T) {
	offer, answer := iceFullProfile(false), icePlainProfile(true)
	beforeOffer, beforeAnswer := marshalDescription(t, offer), marshalDescription(t, answer)
	exchange, err := invite.InspectICEExchange(offer, answer)
	if err != nil {
		t.Fatal(err)
	}
	if len(exchange) != 2 {
		t.Fatalf("ICE exchange returned %d media sections, want two", len(exchange))
	}
	for i, section := range exchange {
		if section.Enabled() || !section.Offer.Enabled() || section.Answer.Enabled() ||
			section.Offer.MID != section.Answer.MID {
			t.Fatalf("non-ICE answer failed to disable corresponding section %d", i)
		}
	}
	requireDescription(t, offer, beforeOffer)
	requireDescription(t, answer, beforeAnswer)
}

func TestICEExchangeExplicitMismatchDisablesOnlyMarkedMedia(t *testing.T) {
	offer, answer := iceFullProfile(false), iceFullProfile(true)
	answer.MediaDescriptions[0].Attributes = append(answer.MediaDescriptions[0].Attributes, sdp.Attribute{Key: "ice-mismatch"})
	before := marshalDescription(t, answer)
	exchange, err := invite.InspectICEExchange(offer, answer)
	if err != nil {
		t.Fatal(err)
	}
	if len(exchange) != 2 || !exchange[0].Answer.Mismatch || exchange[0].Enabled() || !exchange[1].Enabled() ||
		exchange[0].Answer.Rejected || exchange[1].Answer.Mismatch {
		t.Fatal("received ice-mismatch did not disable exactly its non-rejected media section")
	}
	requireDescription(t, answer, before)
}
