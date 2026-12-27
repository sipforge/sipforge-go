package invite

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	fragmentTestPassword = "enoughIcePasswordData22"
	fragmentTestDefaults = "a=ice-ufrag:base\r\na=ice-pwd:" + fragmentTestPassword + "\r\n"
	fragmentTestV6       = "Au1 1 UDP 2130706431 2001:db8::4 5000 typ host"
	fragmentTestV4       = "Au2 1 UDP 1694498815 192.0.2.3 5001 typ srflx raddr 198.51.100.61 rport 5000"
	fragmentTestName     = "Au3 2 tcp 100 Camera42.local. 9 typ host tcptype active"
)

func TestTrickleFragmentScopesAndPseudoMedia(t *testing.T) {
	input := []byte(fragmentTestDefaults +
		"a=unknown-session:ignore me\r\n" +
		"m=video 5000 RTP/AVP 96 97\r\na=ice-ufrag:ovrd\r\na=mid:second\r\n" +
		"a=rtcp-mux\r\na=unknown-media:still scoped\r\n" +
		"a=candidate:" + fragmentTestV6 + "\r\na=candidate:" + fragmentTestV4 + "\r\na=end-of-candidates\r\n" +
		"m=audio 9 RTP/AVP 0\r\na=mid:first\r\na=candidate:" + fragmentTestName + "\r\n")
	fragment, err := ParseTrickleFragment(input)
	if err != nil {
		t.Fatal(err)
	}
	clear(input)
	want := TrickleFragment{
		Credentials: ICECredentials{UsernameFragment: "base", Password: fragmentTestPassword},
		Media: []TrickleMediaFragment{
			{MID: "second", MediaLine: "video 5000 RTP/AVP 96 97", Credentials: ICECredentials{UsernameFragment: "ovrd"},
				Candidates: []string{fragmentTestV6, fragmentTestV4}, EndOfCandidates: true},
			{MID: "first", MediaLine: defaultTrickleMediaLine, Candidates: []string{fragmentTestName}},
		},
	}
	if !reflect.DeepEqual(fragment, want) {
		t.Fatal("decoded fragment lost scope, ownership or candidate order")
	}
	if got := effectiveTrickleCredentials(fragment.Credentials, fragment.Media[0].Credentials); got.UsernameFragment != "ovrd" || got.Password != fragmentTestPassword {
		t.Fatal("media override did not inherit the session password")
	}
	fragment.Media[1].MediaLine = ""
	wire, err := fragment.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	wantWire := fragmentTestDefaults +
		"m=video 5000 RTP/AVP 96 97\r\na=ice-ufrag:ovrd\r\na=mid:second\r\n" +
		"a=candidate:" + fragmentTestV6 + "\r\na=candidate:" + fragmentTestV4 + "\r\na=end-of-candidates\r\n" +
		"m=audio 9 RTP/AVP 0\r\na=mid:first\r\na=candidate:" + fragmentTestName + "\r\n"
	if got := string(wire); got != wantWire {
		t.Fatal("encoded fragment changed ordered candidates or explicit credential scope")
	}
	reparsed, err := ParseTrickleFragment(wire)
	if err != nil || !reflect.DeepEqual(reparsed, want) {
		t.Fatalf("canonical round trip failed: %v", err)
	}
}

func TestTrickleFragmentConfirmationAndSessionCompletion(t *testing.T) {
	for _, end := range []bool{false, true} {
		want := TrickleFragment{
			Credentials:     ICECredentials{UsernameFragment: "base", Password: fragmentTestPassword},
			EndOfCandidates: end,
		}
		wire, err := want.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseTrickleFragment(wire)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("session-only fragment with completion %t failed: %v", end, err)
		}
	}
	mediaOnly := "m=audio 9 RTP/AVP 0\r\n" + fragmentTestDefaults +
		"a=mid:voice\r\na=end-of-candidates\r\n"
	got, err := ParseTrickleFragment([]byte(mediaOnly))
	if err != nil || got.Credentials != (ICECredentials{}) || len(got.Media) != 1 || !got.Media[0].EndOfCandidates {
		t.Fatalf("media-only credentials or completion lost: %v", err)
	}
}

func TestTrickleFragmentRejectsInvalidScopesAndBoundaries(t *testing.T) {
	const audio = "m=audio 9 RTP/AVP 0\r\n"
	for _, tc := range []struct{ name, wire string }{
		{"empty", ""},
		{"missing password", "a=ice-ufrag:only\r\n"},
		{"repeated credential", fragmentTestDefaults + "a=ice-ufrag:dupe\r\n"},
		{"LF line", strings.ReplaceAll(fragmentTestDefaults, "\r\n", "\n")},
		{"missing final delimiter", strings.TrimSuffix(fragmentTestDefaults, "\r\n")},
		{"full SDP", "v=0\r\n" + fragmentTestDefaults},
		{"valued completion", fragmentTestDefaults + "a=end-of-candidates:\r\n"},
		{"session candidate", fragmentTestDefaults + "a=candidate:" + fragmentTestV6 + "\r\n"},
		{"candidate before MID", fragmentTestDefaults + audio + "a=candidate:" + fragmentTestV6 + "\r\na=mid:late\r\n"},
		{"duplicate MID", fragmentTestDefaults + audio + "a=mid:same\r\n" + audio + "a=mid:same\r\n"},
		{"invalid pseudo line", fragmentTestDefaults + "m=audio 9\r\na=mid:short\r\n"},
		{"incomplete effective credentials", "a=ice-pwd:" + fragmentTestPassword + "\r\n" + audio + "a=mid:only\r\n"},
		{"malformed candidate", fragmentTestDefaults + audio + "a=mid:bad\r\na=candidate:" + strings.Replace(fragmentTestV6, "5000", "65536", 1) + "\r\n"},
		{"too large", strings.Repeat("x", maxTrickleFragmentBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseTrickleFragment([]byte(tc.wire)); !errors.Is(err, ErrInvalidTrickleFragment) {
				t.Fatalf("got %v, want ErrInvalidTrickleFragment", err)
			}
		})
	}

	longUfrag := strings.Repeat("U", 256)
	longIncoming := strings.Replace(fragmentTestDefaults, "base", longUfrag, 1)
	fragment, err := ParseTrickleFragment([]byte(longIncoming))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fragment.Marshal(); !errors.Is(err, ErrInvalidTrickleFragment) {
		t.Fatalf("sent overlong username fragment: %v", err)
	}
	fragment.Credentials.UsernameFragment = "okay"
	fragment.Media = []TrickleMediaFragment{{MID: "voice", Candidates: make([]string, maxTrickleFragmentBytes/len(fragmentTestV6)+1)}}
	for i := range fragment.Media[0].Candidates {
		fragment.Media[0].Candidates[i] = fragmentTestV6
	}
	if wire, err := fragment.Marshal(); wire != nil || !errors.Is(err, ErrInvalidTrickleFragment) {
		t.Fatalf("oversized outbound body length %d, error %v", len(wire), err)
	}
	fragment.Media[0].Candidates = []string{fragmentTestV6 + "\r\na=end-of-candidates"}
	if _, err := fragment.Marshal(); !errors.Is(err, ErrInvalidTrickleFragment) {
		t.Fatalf("candidate accepted an embedded attribute line: %v", err)
	}
}

func TestTrickleCandidateTransportIdentity(t *testing.T) {
	known, err := trickleCandidateKey(fragmentTestV6)
	if err != nil {
		t.Fatal(err)
	}
	matching := "New 1 udp 1000 2001:0DB8:0:0:0:0:0:4 5000 typ host x-ext value"
	if got, err := trickleCandidateKey(matching); err != nil || got != known {
		t.Fatalf("equivalent transport address differs: %v", err)
	}
	if got, err := trickleCandidateKey(strings.Replace(matching, " 5000 ", " 00005000 ", 1)); err != nil || got != known {
		t.Fatalf("zero-padding changed port identity: %v", err)
	}
	for _, pair := range [][2]string{{" 1 ", " 2 "}, {" udp ", " tcp "}, {"5000", "5001"}, {":4 ", ":5 "}} {
		changed := strings.Replace(matching, pair[0], pair[1], 1)
		if got, err := trickleCandidateKey(changed); err != nil || got == known {
			t.Fatalf("changed transport identity did not differ for %q: %v", pair[0], err)
		}
	}
	name, err := trickleCandidateKey(fragmentTestName)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := trickleCandidateKey(strings.Replace(fragmentTestName, "Camera42.local.", "camera42.local", 1)); err != nil || got != name {
		t.Fatalf("case or trailing dot changed FQDN identity: %v", err)
	}
}

func FuzzTrickleFragmentRoundTrip(f *testing.F) {
	for _, wire := range []string{
		fragmentTestDefaults,
		fragmentTestDefaults + "a=end-of-candidates\r\n",
		fragmentTestDefaults + "m=audio 9 RTP/AVP 0\r\na=mid:first\r\na=candidate:" + fragmentTestV6 + "\r\n",
		"a=ice-ufrag:broken\n",
	} {
		f.Add([]byte(wire))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		parsed, err := ParseTrickleFragment(body)
		if err != nil {
			return
		}
		if len(parsed.Credentials.UsernameFragment) > 32 {
			return
		}
		for _, medium := range parsed.Media {
			if len(medium.Credentials.UsernameFragment) > 32 {
				return
			}
		}
		encoded, err := parsed.Marshal()
		if err != nil {
			t.Fatalf("parsed Trickle fragment cannot be marshaled: %v", err)
		}
		reparsed, err := ParseTrickleFragment(encoded)
		if err != nil || !reflect.DeepEqual(parsed, reparsed) {
			t.Fatalf("Trickle fragment round trip changed its meaning: %v", err)
		}
	})
}
