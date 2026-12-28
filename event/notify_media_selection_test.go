package event_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSelectNotifyMediaSpecificityOrderAndLegacyEligibility(t *testing.T) {
	formats := []event.NotifyFormat{
		{Media: sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, AllowWildcard: true},
		{Media: sip.MediaType{Type: []byte("application"), Subtype: []byte("xpidf+xml")}},
	}
	var surplus []string
	for i := range 34 {
		surplus = append(surplus, fmt.Sprintf("application/other-%d", i))
	}
	surplus = append(surplus, "application/xpidf+xml")
	for _, tc := range []struct {
		name, want string
		accept     []string
	}{
		{name: "absent", want: "pidf+xml"},
		{name: "explicit empty", accept: []string{""}},
		{name: "wildcard excludes legacy", want: "pidf+xml", accept: []string{"application/*"}},
		{name: "most specific excludes", accept: []string{"application/*;q=1", "application/pidf+xml;q=0"}},
		{name: "legacy is allowed with explicit weight", want: "xpidf+xml", accept: []string{"application/pidf+xml;q=0.4, APPLICATION/XPIDF+XML;q=0.8"}},
		{name: "position across multiple header rows", want: "xpidf+xml", accept: []string{"application/xpidf+xml", "application/pidf+xml"}},
		{name: "media params before q constrain the match", want: "pidf+xml", accept: []string{"application/xpidf+xml;charset=latin1;q=1, application/pidf+xml;q=0.4"}},
		{name: "accept extension follows q", want: "xpidf+xml", accept: []string{`application/xpidf+xml;q=0.8;hint="value,with comma", application/pidf+xml;q=0.4`}},
		{name: "counted list keeps later offers", want: "xpidf+xml", accept: []string{strings.Join(surplus, ", ")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []sip.Header
			for _, text := range tc.accept {
				header, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte(text))
				if err != nil {
					t.Fatalf("parse test Accept %q: %v", text, err)
				}
				rows = append(rows, header)
			}
			format, found := event.SelectNotifyMedia(rows, formats)
			if found != (tc.want != "") || string(format.Subtype) != tc.want {
				t.Fatalf("selected media %s/%s, found=%t, want %q", format.Type, format.Subtype, found, tc.want)
			}
		})
	}
}
