package recording

import (
	"errors"
	"testing"

	"github.com/pion/sdp/v3"
)

func TestRecordingAnswerRequiresOneBareDirectionPerLevel(t *testing.T) {
	mediaName := sdp.MediaName{Media: "audio", Port: sdp.RangedPort{Value: 5000}, Protos: []string{"RTP", "AVP"}}
	offer := &sdp.SessionDescription{
		Attributes:        []sdp.Attribute{{Key: "sendonly"}},
		MediaDescriptions: []*sdp.MediaDescription{{MediaName: mediaName}},
	}
	for _, test := range []struct {
		name    string
		session []sdp.Attribute
		media   []sdp.Attribute
		valid   bool
	}{
		{name: "inherit recvonly", session: []sdp.Attribute{{Key: "recvonly"}}, valid: true},
		{name: "override session direction", session: []sdp.Attribute{{Key: "sendrecv"}}, media: []sdp.Attribute{{Key: "recvonly"}}, valid: true},
		{name: "duplicate media direction", media: []sdp.Attribute{{Key: "recvonly"}, {Key: "sendonly"}}},
		{name: "media direction has a value", media: []sdp.Attribute{{Key: "recvonly", Value: "unexpected"}}},
		{name: "duplicate session direction", session: []sdp.Attribute{{Key: "recvonly"}, {Key: "sendonly"}}, media: []sdp.Attribute{{Key: "recvonly"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			answer := &sdp.SessionDescription{
				Attributes:        test.session,
				MediaDescriptions: []*sdp.MediaDescription{{MediaName: mediaName, Attributes: test.media}},
			}
			err := ValidateSRSAnswer(offer, answer)
			if (err == nil) != test.valid || err != nil && !errors.Is(err, ErrInvalidDescription) {
				t.Fatalf("answer validation = %v, want valid %t", err, test.valid)
			}
		})
	}
}
