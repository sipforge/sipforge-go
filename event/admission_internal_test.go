package event

import "testing"

func TestInitialSubscribeCountsOnlyPhysicalEventFields(t *testing.T) {
	const start = "SUBSCRIBE sip:resource@example.test SIP/2.0\r\n"
	for _, tc := range []struct {
		name, frame string
		want        int
	}{
		{name: "source unavailable", want: -1},
		{name: "body header lookalike", frame: start + "Content-Length: 12\r\n\r\nEvent: copy", want: 0},
		{name: "folded text", frame: start + "X-Test: first\r\n Event: folded\r\n\r\n", want: 0},
		{name: "compact HCOLON", frame: start + "O \t: sample\r\n ;id=one\r\n\r\n", want: 1},
		{name: "discarded malformed compact duplicate", frame: start + "Event: sample\r\no: .oops\r\n\r\n", want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := wireEventCount([]byte(tc.frame)); got != tc.want {
				t.Fatalf("wire Event count = %d, want %d", got, tc.want)
			}
		})
	}
}
