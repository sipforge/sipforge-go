package invite_test

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func requireTrickleEvent(t *testing.T, event invite.TrickleEvent, key sipforge.DialogKey, mid, ufrag, pwd string, candidates ...string) {
	t.Helper()
	if event.Dialog != key || event.MID != mid || event.Credentials != (invite.ICECredentials{UsernameFragment: ufrag, Password: pwd}) || !slices.Equal(event.Candidates, candidates) {
		t.Fatalf("Trickle event = %+v, want dialog %+v MID %q candidate order %q", event, key, mid, candidates)
	}
}

func requireTrickleInfoEmptyResponse(t *testing.T, response *sip.Message) {
	t.Helper()
	if sessionHeader(response, "Info-Package") != "" || (response.Body() != nil && len(response.Body().Bytes()) != 0) {
		t.Fatalf("Trickle INFO response %d carries a package or body", response.StatusCode())
	}
}

func TestTrickleInfoReceivesCumulativeCandidatesByMIDAndReplaysResponse(t *testing.T) {
	const first = sessionRequestSequence + 20
	delivered := make(chan invite.TrickleEvent, 16)
	unblock := make(chan struct{})
	var release sync.Once
	var firstApplicationCall sync.Once
	defer release.Do(func() { close(unblock) })
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo: []string{trickleICEOption},
		OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) {
			delivered <- event
			firstApplicationCall.Do(func() { <-unblock })
		},
	}, true, true)
	key := f.confirm(t, trickleInviteCaps)

	// A changed foundation and priority still denote the same media endpoint.
	duplicateA := strings.Replace(tricklePeerA, "r0 1 UDP 2130706431", "duplicate 1 UDP 1234", 1)
	video := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "v", []string{duplicateA, tricklePeerB}, false)
	audio := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerA, tricklePeerC}, false)
	audioMedia := bytes.Index(audio, []byte("m="))
	if audioMedia < 0 {
		t.Fatal("fixture has no audio media line")
	}
	both := append(video, audio[audioMedia:]...)
	wire := f.request("INFO", "trickle-cumulative-first", first, trickleInfoFields, both)
	f.send(t, wire)
	// SIP acceptance must be independent of the application's downstream ICE work.
	firstResponse, accepted := readInfoResponse(t, f.reinviteFixture, first, 200)
	requireTrickleInfoEmptyResponse(t, accepted)
	release.Do(func() { close(unblock) })
	wanted := map[string]string{"v": tricklePeerB, "a": tricklePeerC}
	for range 2 {
		event := sessionEvent(t, delivered)
		candidate, found := wanted[event.MID]
		if !found {
			t.Fatalf("unexpected or repeated MID %q", event.MID)
		}
		requireTrickleEvent(t, event, key, event.MID, iceAnswerUfrag, iceAnswerPwd, candidate)
		if event.EndOfCandidates {
			t.Fatal("media completed without the end marker")
		}
		delete(wanted, event.MID)
	}
	f.send(t, wire)
	replayed, _ := readInfoResponse(t, f.reinviteFixture, first, 200)
	if !bytes.Equal(firstResponse, replayed) {
		t.Fatalf("same INFO transaction changed response\nfirst %q\nrepeat %q", firstResponse, replayed)
	}

	second := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "v", []string{tricklePeerA, tricklePeerB, tricklePeerC, tricklePeerD}, true)
	f.send(t, f.request("INFO", "trickle-cumulative-close", first+1, trickleInfoFields, second))
	_, accepted = readInfoResponse(t, f.reinviteFixture, first+1, 200)
	requireTrickleInfoEmptyResponse(t, accepted)
	update := sessionEvent(t, delivered)
	requireTrickleEvent(t, update, key, "v", iceAnswerUfrag, iceAnswerPwd, tricklePeerC, tricklePeerD)
	if !update.EndOfCandidates {
		completion := sessionEvent(t, delivered)
		requireTrickleEvent(t, completion, key, "v", iceAnswerUfrag, iceAnswerPwd)
		if !completion.EndOfCandidates {
			t.Fatal("current generation did not close after candidate delivery")
		}
	}

	for i, tc := range []struct{ name, ufrag, password, mid string }{
		{name: "closed", ufrag: iceAnswerUfrag, password: iceAnswerPwd, mid: "v"},
		{name: "unknown-mid", ufrag: iceAnswerUfrag, password: iceAnswerPwd, mid: "unknown"},
		{name: "wrong-password", ufrag: iceAnswerUfrag, password: iceOfferPwd, mid: "a"},
	} {
		fragment := trickleRawFragment(tc.ufrag, tc.password, tc.mid, []string{"new 1 UDP 2130706427 198.51.100.18 42008 typ host"}, true)
		f.send(t, f.request("INFO", "trickle-no-effect-"+tc.name, first+2+i, trickleInfoFields, fragment))
		_, accepted = readInfoResponse(t, f.reinviteFixture, first+2+i, 200)
		requireTrickleInfoEmptyResponse(t, accepted)
	}
	const afterIgnored = first + 5
	validAudio := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, false)
	f.send(t, f.request("INFO", "trickle-audio-after-ignored", afterIgnored, trickleInfoFields, validAudio))
	_, accepted = readInfoResponse(t, f.reinviteFixture, afterIgnored, 200)
	requireTrickleInfoEmptyResponse(t, accepted)
	requireTrickleEvent(t, sessionEvent(t, delivered), key, "a", iceAnswerUfrag, iceAnswerPwd, tricklePeerB)
	const sessionClosureSequence = afterIgnored + 1
	closure := []byte("a=ice-ufrag:" + iceAnswerUfrag + "\r\na=ice-pwd:" + iceAnswerPwd + "\r\na=end-of-candidates\r\n")
	f.send(t, f.request("INFO", "trickle-session-closure", sessionClosureSequence, trickleInfoFields, closure))
	_, accepted = readInfoResponse(t, f.reinviteFixture, sessionClosureSequence, 200)
	requireTrickleInfoEmptyResponse(t, accepted)
	closed := sessionEvent(t, delivered)
	requireTrickleEvent(t, closed, key, "a", iceAnswerUfrag, iceAnswerPwd)
	if !closed.EndOfCandidates {
		t.Fatal("session-scoped completion did not close the remaining matching media")
	}
	sessionNoEvent(t, delivered)
	f.checkMedia(t, string(marshalDescription(t, f.offer)), string(marshalDescription(t, f.answer)))
	sessionNoEvent(t, f.media)
	f.checkSession(t, key)
}

func TestTrickleInfoRejectsUnannouncedPackageAndWrongMediaWithoutEndingDialog(t *testing.T) {
	for _, willing := range []bool{false, true} {
		name := "unannounced package"
		if willing {
			name = "unacceptable media"
		}
		t.Run(name, func(t *testing.T) {
			delivered := make(chan invite.TrickleEvent, 4)
			options := invite.SessionOptions{
				RecvInfo:  []string{},
				OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
			}
			if willing {
				options.RecvInfo = []string{trickleICEOption}
			}
			f := startTrickleInfoClient(t, options, false, true)
			key := f.confirm(t, trickleInviteCaps)
			fields, want := trickleInfoFields, 469
			if willing {
				fields = strings.Replace(fields, "application/trickle-ice-sdpfrag", "application/sdp", 1)
				want = 415
			}
			fragment := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, false)
			const seq = sessionRequestSequence + 20
			f.send(t, f.request("INFO", "trickle-info-reject", seq, fields, fragment))
			_, response := readInfoResponse(t, f.reinviteFixture, seq, want)
			requireTrickleInfoEmptyResponse(t, response)
			if want == 469 {
				requireTrickleRows(t, response, "")
			}
			sessionNoEvent(t, delivered)
			f.checkSession(t, key)
		})
	}
}

func TestTrickleInfoIgnoresOldCredentialsAfterFullSDPRestart(t *testing.T) {
	delivered := make(chan invite.TrickleEvent, 8)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo:  []string{trickleICEOption},
		OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
	}, false, true)
	key := f.confirm(t, trickleInviteCaps)
	const first = sessionRequestSequence + 20
	oldFragment := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, true)
	f.send(t, f.request("INFO", "trickle-before-restart", first, trickleInfoFields, oldFragment))
	readInfoResponse(t, f.reinviteFixture, first, 200)
	oldEvent := sessionEvent(t, delivered)
	requireTrickleEvent(t, oldEvent, key, "a", iceAnswerUfrag, iceAnswerPwd, tricklePeerB)
	if !oldEvent.EndOfCandidates {
		end := sessionEvent(t, delivered)
		requireTrickleEvent(t, end, key, "a", iceAnswerUfrag, iceAnswerPwd)
		if !end.EndOfCandidates {
			t.Fatal("old generation completion not observed")
		}
	}

	const newUfrag = "new2"
	const newPwd = "Restart12345678901234567"
	toRestart := pionDescription(t, marshalDescription(t, f.offer))
	toRestart.Origin.SessionVersion++
	request := f.outgoing(t, toRestart, invite.ReinviteOptions{})
	restarted := pionDescription(t, marshalDescription(t, f.answer))
	restarted.Origin.SessionVersion++
	for i, attr := range restarted.Attributes {
		switch attr.Key {
		case "ice-ufrag":
			restarted.Attributes[i].Value = newUfrag
		case "ice-pwd":
			restarted.Attributes[i].Value = newPwd
		}
	}
	f.send(t, reliableResponse(request, 200, "", f.contact, trickleInviteCaps, string(marshalDescription(t, restarted))))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, tricklePeerTag)
	requireReinviteSuccessfulMedia(t, f.media)
	stale := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerC}, true)
	f.send(t, f.request("INFO", "trickle-stale-after-restart", first+1, trickleInfoFields, stale))
	readInfoResponse(t, f.reinviteFixture, first+1, 200)

	active := trickleRawFragment(newUfrag, newPwd, "a", []string{tricklePeerB, tricklePeerC}, false)
	f.send(t, f.request("INFO", "trickle-current-after-restart", first+2, trickleInfoFields, active))
	readInfoResponse(t, f.reinviteFixture, first+2, 200)
	current := sessionEvent(t, delivered)
	requireTrickleEvent(t, current, key, "a", newUfrag, newPwd, tricklePeerB, tricklePeerC)
	if current.EndOfCandidates {
		t.Fatal("old credentials closed the restarted generation")
	}
	sessionNoEvent(t, delivered)
	f.checkSession(t, key)
}

func TestTrickleInfoReturns469AfterCommittedLocalWithdrawal(t *testing.T) {
	delivered := make(chan invite.TrickleEvent, 4)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo:  []string{trickleICEOption},
		OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
	}, false, true)
	key := f.confirm(t, trickleInviteCaps)
	if err := f.session.SetRecvInfo([]string{}); err != nil {
		t.Fatal(err)
	}
	const first = sessionRequestSequence + 20
	fragment := trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, false)
	f.send(t, f.request("INFO", "trickle-before-accepted-withdrawal", first, trickleInfoFields, fragment))
	readInfoResponse(t, f.reinviteFixture, first, 200)
	requireTrickleEvent(t, sessionEvent(t, delivered), key, "a", iceAnswerUfrag, iceAnswerPwd, tricklePeerB)

	unchanged := pionDescription(t, marshalDescription(t, f.offer))
	request := f.outgoing(t, unchanged, invite.ReinviteOptions{})
	requireTrickleRows(t, request, "")
	f.send(t, reliableResponse(request, 200, "", f.contact, trickleInviteCaps, string(marshalDescription(t, f.answer))))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, tricklePeerTag)
	requireReinviteSuccessfulMedia(t, f.media)

	fragment = trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerC}, false)
	f.send(t, f.request("INFO", "trickle-after-accepted-withdrawal", first+1, trickleInfoFields, fragment))
	_, rejected := readInfoResponse(t, f.reinviteFixture, first+1, 469)
	requireTrickleInfoEmptyResponse(t, rejected)
	requireTrickleRows(t, rejected, "")
	sessionNoEvent(t, delivered)
	f.checkSession(t, key)
}

func TestTrickleInfoSelectsExactlyOneMultipartPackageEntity(t *testing.T) {
	delivered := make(chan invite.TrickleEvent, 4)
	f := startTrickleInfoClient(t, invite.SessionOptions{
		RecvInfo:  []string{trickleICEOption},
		OnTrickle: func(_ *invite.Session, event invite.TrickleEvent) { delivered <- event },
	}, false, true)
	key := f.confirm(t, trickleInviteCaps)
	const (
		sequence = sessionRequestSequence + 20
		boundary = "sipforge-trickle-fragment"
		fields   = "Info-Package: trickle-ice\r\nContent-Type: multipart/mixed;boundary=" + boundary + "\r\n"
	)
	packagePart := mimeFixture{
		headers: "Content-Type: application/trickle-ice-sdpfrag\r\nContent-Disposition: Info-Package\r\n",
		content: trickleRawFragment(iceAnswerUfrag, iceAnswerPwd, "a", []string{tricklePeerB}, false),
	}
	unrelated := mimeFixture{
		headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\n",
		content: []byte("outer INFO metadata"),
	}
	ambiguous := mixedFixture(boundary, packagePart, unrelated, packagePart)
	f.send(t, f.request("INFO", "ambiguous-trickle-package", sequence, fields, ambiguous))
	_, rejected := readInfoResponse(t, f.reinviteFixture, sequence, 400)
	requireTrickleInfoEmptyResponse(t, rejected)

	body := mixedFixture(boundary, unrelated, packagePart)
	f.send(t, f.request("INFO", "one-trickle-package", sequence+1, fields, body))
	_, accepted := readInfoResponse(t, f.reinviteFixture, sequence+1, 200)
	requireTrickleInfoEmptyResponse(t, accepted)
	requireTrickleEvent(t, sessionEvent(t, delivered), key, "a", iceAnswerUfrag, iceAnswerPwd, tricklePeerB)
	sessionNoEvent(t, delivered)
	f.checkSession(t, key)
}
