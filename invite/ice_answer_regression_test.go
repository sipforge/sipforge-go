package invite_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/invite"
)

func TestICEPrepareMixedAnswerValidatesDefaultsBeforePromotion(t *testing.T) {
	offer := iceGenerationDocument(t, iceGenerationAudio+iceGenerationDefaults+iceGenerationVideo)
	answer := iceGenerationDocument(t, iceGenerationDefaults+"a=ice-ufrag:other\r\n"+
		iceGenerationAudio+iceGenerationChanged+iceGenerationVideo)
	if prepared, err := invite.PrepareICEAnswer(offer, answer); prepared != nil || !errors.Is(err, invite.ErrInvalidICE) {
		t.Fatalf("mixed answer with duplicate session defaults = %v, %v", prepared != nil, err)
	}
	plain := iceGenerationDocument(t, iceGenerationAudio+iceGenerationVideo)
	if prepared, err := invite.PrepareICEAnswer(plain, answer); prepared == nil || err != nil {
		t.Fatalf("plain fallback after discarding unused ICE defaults = %v, %v", prepared != nil, err)
	}
}

func TestICEPrepareRejectsLineBreakAndMismatchInOffer(t *testing.T) {
	offer := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio)
	answer := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio)
	answer.MediaDescriptions[0].Attributes = append(answer.MediaDescriptions[0].Attributes,
		sdp.Attribute{Key: "ice-ufrag", Value: "example\n"})
	if _, err := invite.PrepareICEAnswer(offer, answer); !errors.Is(err, invite.ErrInvalidICE) {
		t.Fatalf("answer with a line break in a structured attribute = %v", err)
	}
	badOffer := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio+"a=ice-mismatch\r\n")
	validAnswer := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio)
	if _, err := invite.PrepareICEAnswer(badOffer, validAnswer); !errors.Is(err, invite.ErrInvalidICE) {
		t.Fatalf("offer with ice-mismatch = %v", err)
	}
	if _, err := invite.InspectICEExchange(badOffer, validAnswer); !errors.Is(err, invite.ErrInvalidICE) {
		t.Fatalf("exchange with ice-mismatch in offer = %v", err)
	}
}

func TestICEPreparedAnswerEnforcesOutboundUsernameLimit(t *testing.T) {
	offer := iceGenerationDocument(t, iceGenerationDefaults+iceGenerationAudio)
	for _, session := range []bool{false, true} {
		for _, length := range []int{32, 33} {
			t.Run(fmt.Sprintf("session=%t/length=%d", session, length), func(t *testing.T) {
				credentials := "a=ice-ufrag:" + strings.Repeat("a", length) + "\r\na=ice-pwd:ExampleICEPasswordForAnswer\r\n"
				body := iceGenerationAudio + credentials
				if session {
					body = credentials + iceGenerationAudio
				}
				answer := iceGenerationDocument(t, body)
				if inspected, err := invite.InspectICE(answer); err != nil || !inspected[0].Enabled() {
					t.Fatalf("received username at supported length = %v", err)
				}
				prepared, err := invite.PrepareICEAnswer(offer, answer)
				if length == 32 && (err != nil || prepared == nil) || length == 33 && !errors.Is(err, invite.ErrInvalidICE) {
					t.Fatalf("prepared answer at length %d = %v, %v", length, prepared != nil, err)
				}
			})
		}
	}
}
