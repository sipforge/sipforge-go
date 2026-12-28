package invite_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func trickleProfile(candidates bool) *sdp.SessionDescription {
	description := icePlainProfile(false)
	description.Attributes = append(description.Attributes,
		sdp.Attribute{Key: "ice-options", Value: "ice2"},
		sdp.Attribute{Key: "ice-ufrag", Value: iceOfferUfrag},
		sdp.Attribute{Key: "ice-pwd", Value: iceOfferPwd},
	)
	for _, media := range description.MediaDescriptions {
		media.Attributes = append(media.Attributes, sdp.Attribute{Key: "rtcp", Value: "42001 IN IP4 192.0.2.22"})
	}
	if candidates {
		iceMediaAttributes(description.MediaDescriptions[0], "", "", iceOfferAudioCandidates[:1], true)
	}
	return description
}

func requireTrickleMedia(t *testing.T, media *sdp.MediaDescription, mid string, port int, rtcp bool, candidates []string, complete bool) {
	t.Helper()
	gotMID, present := media.Attribute("mid")
	if !present || gotMID != mid || media.MediaName.Port.Value != port {
		t.Fatalf("media MID %q port %d, want %q port %d", gotMID, media.MediaName.Port.Value, mid, port)
	}
	_, hasRTCP := media.Attribute("rtcp")
	_, hasMux := media.Attribute("rtcp-mux")
	_, hasEnd := media.Attribute("end-of-candidates")
	_, hasMismatch := media.Attribute("ice-mismatch")
	var gotCandidates []string
	for _, attr := range media.Attributes {
		if attr.Key == "candidate" {
			gotCandidates = append(gotCandidates, attr.Value)
		}
	}
	if hasRTCP != rtcp || !hasMux || hasEnd != complete || hasMismatch || !slices.Equal(gotCandidates, candidates) {
		t.Fatalf("media %s attributes = %+v, want rtcp=%t mux=true complete=%t candidates=%q", mid, media.Attributes, rtcp, complete, candidates)
	}
}

func TestTrickleSDPProfilesPreservePionMetadataAndOwnership(t *testing.T) {
	description := trickleProfile(true)
	rejectedMedia := icePlainProfile(false).MediaDescriptions[1]
	rejectedMedia.MediaName.Port.Value = 0
	rejectedMedia.Attributes[0].Value = "rejected"
	rejectedMedia.Attributes = append(rejectedMedia.Attributes, sdp.Attribute{Key: "rtcp", Value: "42003"})
	description.MediaDescriptions = append(description.MediaDescriptions, rejectedMedia)
	before := marshalDescription(t, description)
	full, err := invite.PrepareTrickleICE(description, invite.TrickleICEFull)
	if err != nil {
		t.Fatal(err)
	}
	options, ok := full.Attribute("ice-options")
	if !ok || !slices.Contains(strings.Fields(options), "ice2") || !slices.Contains(strings.Fields(options), "trickle") {
		t.Fatalf("session ice-options = %q", options)
	}
	if username, _ := full.Attribute("ice-ufrag"); username != iceOfferUfrag {
		t.Fatalf("username fragment = %q", username)
	}
	if password, _ := full.Attribute("ice-pwd"); password != iceOfferPwd {
		t.Fatalf("password = %q", password)
	}
	if note, _ := full.Attribute("x-session-example"); note != "retained metadata" {
		t.Fatalf("session attribute = %q", note)
	}
	requireTrickleMedia(t, full.MediaDescriptions[0], "audio", 52000, true, iceOfferAudioCandidates[:1], true)
	requireTrickleMedia(t, full.MediaDescriptions[1], "video", 9, false, nil, false)
	requireTrickleMedia(t, full.MediaDescriptions[2], "rejected", 0, true, nil, false)
	if full.ConnectionInformation.Address.Address != "203.0.113.91" ||
		full.MediaDescriptions[1].ConnectionInformation.Address.Address != "192.0.2.22" {
		t.Fatalf("connections after preparation = %+v, %+v", full.ConnectionInformation, full.MediaDescriptions[1].ConnectionInformation)
	}
	if note, _ := full.MediaDescriptions[1].Attribute("x-video-example"); note != "reordered only by application" {
		t.Fatalf("media attribute = %q", note)
	}
	full.ConnectionInformation.Address.Address = "192.0.2.199"
	full.MediaDescriptions[0].Attributes[0].Value = "changed"
	if wire := marshalDescription(t, description); !bytes.Equal(wire, before) {
		t.Fatalf("preparation or result mutation changed source SDP\nbefore %q\nafter %q", before, wire)
	}

	t.Run("half requires candidate for each active ICE media", func(t *testing.T) {
		if result, err := invite.PrepareTrickleICE(description, invite.TrickleICEHalf); err == nil || result != nil {
			t.Fatalf("half trickle without video candidate = %v, %v", result, err)
		}
	})
	for _, duplicate := range []bool{false, true} {
		name := "missing MID"
		if duplicate {
			name = "duplicate MID"
		}
		t.Run(name, func(t *testing.T) {
			invalid := trickleProfile(true)
			if duplicate {
				invalid.MediaDescriptions[1].Attributes[0].Value = "audio"
			} else {
				invalid.MediaDescriptions[1].Attributes = invalid.MediaDescriptions[1].Attributes[1:]
			}
			if result, err := invite.PrepareTrickleICE(invalid, invite.TrickleICEFull); err == nil || result != nil {
				t.Fatalf("full trickle with invalid media identity = %v, %v", result, err)
			}
		})
	}
}

func TestTrickleSDPProfilesOnInitialInviteWire(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       invite.TrickleICEMode
		policy     invite.TrickleICEPolicy
		port       int
		candidates []string
	}{
		{name: "half with unknown peer", mode: invite.TrickleICEHalf, policy: invite.TrickleICESupported, port: 52000, candidates: iceOfferAudioCandidates[:2]},
		{name: "full with required option", mode: invite.TrickleICEFull, policy: invite.TrickleICERequired, port: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{TrickleICE: tc.policy})
			original := trickleProfile(false)
			original.MediaDescriptions = original.MediaDescriptions[:1]
			if len(tc.candidates) != 0 {
				iceMediaAttributes(original.MediaDescriptions[0], "", "", tc.candidates, true)
			}
			prepared, err := invite.PrepareTrickleICE(original, tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			request := sessionSendInvite(t, session, prepared, transport, peer)
			requireReinviteSDP(t, request, string(marshalDescription(t, prepared)))
			requireTrickleMedia(t, prepared.MediaDescriptions[0], "audio", tc.port, len(tc.candidates) != 0, tc.candidates, len(tc.candidates) != 0)
			if opts, _ := prepared.Attribute("ice-options"); !slices.Contains(strings.Fields(opts), "ice2") || !slices.Contains(strings.Fields(opts), "trickle") {
				t.Fatalf("initial SDP ice-options = %q", opts)
			}
			if support := reliableContains(request, "Require", trickleICEOption); support != (tc.policy == invite.TrickleICERequired) {
				t.Fatalf("initial wire Require trickle-ice = %t with policy %v", support, tc.policy)
			}
		})
	}
}

func TestTrickleFullSDPAnswerOnInitialInviteWire(t *testing.T) {
	offer := trickleProfile(true)
	offer.MediaDescriptions = offer.MediaDescriptions[:1]
	preparedOffer, err := invite.PrepareTrickleICE(offer, invite.TrickleICEHalf)
	if err != nil {
		t.Fatal(err)
	}
	f := newReliableProgressServer(t, sipforge.TransactionTimers{}, invite.SessionOptions{
		TrickleICE: invite.TrickleICESupported,
	}, "Supported: trickle-ice\r\n", string(marshalDescription(t, preparedOffer)))
	answer := icePlainProfile(true)
	answer.MediaDescriptions = answer.MediaDescriptions[:1]
	iceMediaAttributes(answer.MediaDescriptions[0], iceAnswerUfrag, iceAnswerPwd, nil, false)
	answer.MediaDescriptions[0].Attributes = append(answer.MediaDescriptions[0].Attributes, sdp.Attribute{Key: "rtcp", Value: "53001"})
	preparedAnswer, err := invite.PrepareTrickleICE(answer, invite.TrickleICEFull)
	if err != nil {
		t.Fatal(err)
	}
	f.respond(t, 200, preparedAnswer)
	_, response, _ := f.readInitialProgress(t, 200, false)
	requireReinviteSDP(t, response, string(marshalDescription(t, preparedAnswer)))
	requireTrickleMedia(t, preparedAnswer.MediaDescriptions[0], "audio", 9, false, nil, false)
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
}
