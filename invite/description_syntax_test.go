package invite_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go/invite"
)

func TestDescriptionRejectsInvalidFullSDPWireSyntax(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to string
	}{
		{name: "short timing", from: "t=0 0", to: "t=1 2"},
		{name: "leading zero timing", from: "t=0 0", to: "t=00 0"},
		{name: "overflowing timing", from: "t=0 0", to: "t=18446744073709551616 0"},
		{name: "empty attribute", from: "a=sendrecv", to: "a="},
		{name: "empty attribute name", from: "a=sendrecv", to: "a=:foo"},
		{name: "empty attribute value", from: "a=sendrecv", to: "a=x:"},
		{name: "invalid media format", from: "m=audio 49170 RTP/AVP 0 8", to: "m=audio 49170 RTP/AVP :"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := strings.Replace(fullDescription, tc.from, tc.to, 1)
			message, _ := inviteFixture(t, sdpField, []byte(wire))
			description, err := invite.InspectDescription(message)
			if description != nil || !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("inspection returned description present %t, error %v", description != nil, err)
			}
		})
	}
}

func TestDescriptionRejectsInvalidFullSDPApplicationSyntax(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*sdp.SessionDescription)
	}{
		{name: "short timing", edit: func(d *sdp.SessionDescription) {
			d.TimeDescriptions[0].Timing = sdp.Timing{StartTime: 1, StopTime: 2}
		}},
		{name: "empty attribute", edit: func(d *sdp.SessionDescription) {
			d.Attributes[0] = sdp.Attribute{}
		}},
		{name: "empty attribute name", edit: func(d *sdp.SessionDescription) {
			d.Attributes[0] = sdp.NewAttribute("", "foo")
		}},
		{name: "empty attribute value on wire", edit: func(d *sdp.SessionDescription) {
			d.Attributes[0] = sdp.NewPropertyAttribute("x:")
		}},
		{name: "invalid media format", edit: func(d *sdp.SessionDescription) {
			d.MediaDescriptions[0].MediaName.Formats = []string{":"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			description := pionDescription(t, []byte(fullDescription))
			tc.edit(description)
			body, err := invite.NewDescriptionBody(description)
			if body != nil || !errors.Is(err, invite.ErrInvalidDescription) {
				t.Fatalf("construction returned body present %t, error %v", body != nil, err)
			}
		})
	}
}

func TestDescriptionPreservesValidFullSDPExtensionSyntax(t *testing.T) {
	const attribute = "a=x-custom!:%:[value] α:"
	wire := strings.Replace(zeroMediaDescription, "t=0 0", "t=2208988800 18446744073709551615", 1) +
		attribute + "\r\n" + "a=x-property!\r\n"
	message, _ := inviteFixture(t, sdpField, []byte(wire))
	description, err := invite.InspectDescription(message)
	if err != nil {
		t.Fatal(err)
	}
	requireDescription(t, description, []byte(wire))
	body, err := invite.NewDescriptionBody(description)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(body.Bytes()); got != wire {
		t.Fatalf("valid SDP syntax did not round-trip\ngot:  %q\nwant: %q", got, wire)
	}
}
