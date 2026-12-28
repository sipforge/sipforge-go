package invite_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/invite"
)

func TestTrickleInfoFragmentCarriesScopedCredentialsAndReverseMIDOrder(t *testing.T) {
	const (
		defaultUfrag = "aud1"
		defaultPwd   = "Default12345678901234567"
		videoUfrag   = "vid2"
		audioPwd     = "Audio1234567890123456789"
	)
	video := "v7 1 UDP 2130706175 192.0.2.27 41000 typ host generation 0 x-label video"
	audio := []string{
		"a4 1 UDP 2130706431 192.0.2.14 42000 typ host",
		"a5 2 UDP 1694498814 198.51.100.15 42001 typ srflx raddr 192.0.2.14 rport 42001",
	}
	provided := "a=ice-ufrag:" + defaultUfrag + "\r\na=ice-pwd:" + defaultPwd + "\r\na=x-future:session metadata\r\n" +
		"m=video 50200 RTP/AVP 96\r\na=ice-ufrag:" + videoUfrag + "\r\na=x-future:video metadata\r\n" +
		"a=mid:video\r\na=candidate:" + video + "\r\na=end-of-candidates\r\n" +
		"m=audio 50000 RTP/AVP 0\r\na=ice-pwd:" + audioPwd + "\r\na=mid:audio\r\n" +
		"a=candidate:" + audio[0] + "\r\na=x-future:skip this\r\na=candidate:" + audio[1] + "\r\n"
	buffer := []byte(provided)
	parsed, err := invite.ParseTrickleFragment(buffer)
	if err != nil {
		t.Fatal(err)
	}
	for i := range buffer {
		buffer[i] = 'x'
	}
	if parsed.Credentials != (invite.ICECredentials{UsernameFragment: defaultUfrag, Password: defaultPwd}) || parsed.EndOfCandidates || len(parsed.Media) != 2 {
		t.Fatalf("session fragment = %+v", parsed)
	}
	for i, want := range []struct {
		mid        string
		line       string
		override   invite.ICECredentials
		candidates []string
		end        bool
	}{
		{mid: "video", line: "video 50200 RTP/AVP 96", override: invite.ICECredentials{UsernameFragment: videoUfrag}, candidates: []string{video}, end: true},
		{mid: "audio", line: "audio 50000 RTP/AVP 0", override: invite.ICECredentials{Password: audioPwd}, candidates: audio},
	} {
		media := parsed.Media[i]
		if media.MID != want.mid || media.MediaLine != want.line || media.Credentials != want.override ||
			media.EndOfCandidates != want.end || !slices.Equal(media.Candidates, want.candidates) {
			t.Fatalf("section %d = %+v, want %+v", i, media, want)
		}
	}
	wire, err := parsed.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wire, []byte("x-future:")) || !bytes.Contains(wire, []byte("a=mid:video\r\na=candidate:"+video+"\r\n")) ||
		!bytes.Contains(wire, []byte("a=mid:audio\r\na=candidate:"+audio[0]+"\r\na=candidate:"+audio[1]+"\r\n")) {
		t.Fatalf("fragment re-encoded with incorrect scope or ordering: %q", wire)
	}
	alsoParsed, err := invite.ParseTrickleFragment(wire)
	if err != nil || len(alsoParsed.Media) != 2 || alsoParsed.Media[0].MID != "video" || alsoParsed.Media[1].MID != "audio" {
		t.Fatalf("round trip = %+v, %v", alsoParsed, err)
	}
}

func TestTrickleInfoFragmentUsesDefaultPseudoMediaAndExactCRLF(t *testing.T) {
	const (
		ufrag     = "gen1"
		password  = "Session12345678901234567"
		candidate = "x3 1 UDP 16777215 203.0.113.43 44100 typ relay raddr 198.51.100.53 rport 44000"
	)
	fragment := invite.TrickleFragment{
		Credentials: invite.ICECredentials{UsernameFragment: ufrag, Password: password},
		Media:       []invite.TrickleMediaFragment{{MID: "u1", Candidates: []string{candidate}, EndOfCandidates: true}},
	}
	wire, err := fragment.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := "a=ice-ufrag:" + ufrag + "\r\na=ice-pwd:" + password + "\r\n" +
		"m=audio 9 RTP/AVP 0\r\na=mid:u1\r\na=candidate:" + candidate + "\r\na=end-of-candidates\r\n"
	if string(wire) != want {
		t.Fatalf("fragment wire = %q, want %q", wire, want)
	}

	for _, tc := range []struct {
		name     string
		fragment string
		end      bool
		media    bool
	}{
		{name: "empty scoped confirmation", fragment: "m=audio 9 RTP/AVP 0\r\na=mid:u1\r\n", media: true},
		{name: "session-scoped closure", fragment: "a=end-of-candidates\r\n", end: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := invite.ParseTrickleFragment([]byte("a=ice-ufrag:" + ufrag + "\r\na=ice-pwd:" + password + "\r\n" + tc.fragment))
			if err != nil || parsed.EndOfCandidates != tc.end || (len(parsed.Media) != 0) != tc.media {
				t.Fatalf("fragment = %+v, %v", parsed, err)
			}
			if tc.media && (parsed.Media[0].MID != "u1" || len(parsed.Media[0].Candidates) != 0 || parsed.Media[0].EndOfCandidates) {
				t.Fatalf("empty confirmation = %+v", parsed.Media[0])
			}
		})
	}
}

func TestTrickleInfoFragmentRejectsInvalidSyntaxAndIncompleteApplicableCredentials(t *testing.T) {
	const credentials = "a=ice-ufrag:base\r\na=ice-pwd:Default12345678901234567\r\n"
	const pseudo = "m=audio 9 RTP/AVP 0\r\n"
	const candidate = "a=candidate:f1 1 UDP 2113937151 192.0.2.91 43000 typ host\r\n"
	for _, tc := range []struct{ name, raw string }{
		{"empty body", ""},
		{"full SDP", "v=0\r\no=caller 1 1 IN IP4 192.0.2.91\r\ns=not a fragment\r\nt=0 0\r\n" + credentials + pseudo + "a=mid:audio\r\n" + candidate},
		{"bare LF", strings.ReplaceAll(credentials+pseudo+"a=mid:audio\r\n"+candidate, "\r\n", "\n")},
		{"candidate without MID", credentials + pseudo + candidate},
		{"duplicate MID", credentials + pseudo + "a=mid:a\r\n" + candidate + pseudo + "a=mid:a\r\n" + candidate},
		{"missing password", "a=ice-ufrag:base\r\n" + pseudo + "a=mid:a\r\n" + candidate},
		{"valued completion", credentials + pseudo + "a=mid:a\r\na=end-of-candidates:yes\r\n"},
		{"incomplete candidate", credentials + pseudo + "a=mid:a\r\na=candidate:only-foundation\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if parsed, err := invite.ParseTrickleFragment([]byte(tc.raw)); err == nil {
				t.Fatalf("invalid fragment accepted: %+v", parsed)
			}
		})
	}
	fragment := invite.TrickleFragment{
		Credentials: invite.ICECredentials{UsernameFragment: "base", Password: "Default12345678901234567"},
		Media:       []invite.TrickleMediaFragment{{MID: "valid\r\na=mid:injected", Candidates: []string{strings.TrimSpace(strings.TrimPrefix(candidate, "a=candidate:"))}}},
	}
	if wire, err := fragment.Marshal(); err == nil {
		t.Fatalf("MID containing a line break was marshaled: %q", wire)
	}
}
