package invite_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteOfferedClientCommitsMixedPreviewAndReplaysACK(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
	key := f.session.Info().Dialog
	draft, err := f.session.PrepareReinvite(pionDescription(t, []byte(reinviteChangedOffer)))
	if err != nil {
		t.Fatal(err)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.checkSession(t, key)
	f.checkMedia(t, fullDescription, sessionAnswer)
	if err := f.session.SendReinvite(t.Context(), draft, invite.ReinviteOptions{}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	_, request := sessionUDPRequest(t, f.peer, sip.MethodInvite)
	requireReinviteSDP(t, request, reinviteChangedOffer)
	if sessionHeader(request, "Call-ID") != f.dialog || sessionHeader(request, "From") != f.local ||
		sessionHeader(request, "To") != f.remote || sessionHeader(request, "CSeq") == sessionHeader(f.start, "CSeq") {
		t.Fatalf("re-INVITE used a different identity or reused initial CSeq: %+v", request)
	}
	fields, _, _ := strings.Cut(string(sessionResponse(request, 183, "Session Progress", "", "", "")), "Content-Length:")
	mixed := mixedFixture("reinvite-mixed",
		mimeFixture{headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\n", content: []byte("Unrelated part")},
		mimeFixture{headers: sdpField, content: []byte(reinviteChangedAnswer)},
	)
	f.send(t, fmt.Appendf(nil, "%sContent-Type: multipart/mixed;boundary=reinvite-mixed\r\nContent-Length: %d\r\n\r\n%s", fields, len(mixed), mixed))
	preview := sessionEvent(t, f.media)
	if preview.Err != nil || !preview.Preview {
		t.Fatalf("preview = %+v, want compatible provisional answer", preview)
	}
	requireDescription(t, preview.Remote, []byte(reinviteChangedAnswer))
	f.checkMedia(t, fullDescription, sessionAnswer)
	f.checkSession(t, key)

	newTarget := "sip:refresh@" + sessionPeerAddress(f.peer).String()
	success := sessionResponse(request, 200, "OK", "", newTarget, sessionAnswer)
	f.send(t, success)
	ackWire, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "reinvite-peer")
	sessionBody(t, ack, "")
	if sessionHeader(ack, "Via") == sessionHeader(request, "Via") {
		t.Fatal("successful ACK reused the re-INVITE transaction branch")
	}
	refreshed, err := sip.ParseURI([]byte(newTarget), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !ack.RequestURI().Match(refreshed, sip.SIPURIMatchOptions{Protocol: true}) {
		t.Fatalf("success ACK request URI did not use new target %s", newTarget)
	}
	requireReinviteSuccessfulMedia(t, f.media)
	f.send(t, success)
	replay, _ := sessionUDPRequest(t, f.peer, sip.MethodAck)
	if !bytes.Equal(ackWire, replay) {
		t.Fatalf("duplicate response changed ACK bytes\nfirst: %q\nrepeat: %q", ackWire, replay)
	}
	f.checkMedia(t, reinviteChangedOffer, reinviteChangedAnswer)
	sessionNoEvent(t, f.media)
	f.checkSession(t, key)
}

func TestReinviteOfferlessOutgoingFromOriginalServer(t *testing.T) {
	offers := make(chan invite.OfferEvent, 4)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { offers <- event },
	})
	requireDescription(t, sessionEvent(t, offers).Description, []byte(fullDescription))
	key := f.session.Info().Dialog
	request := f.outgoing(t, nil, invite.ReinviteOptions{})
	sessionBody(t, request, "")
	f.send(t, sessionResponse(request, 200, "OK", "", "sip:caller@"+sessionPeerAddress(f.peer).String(), reinviteChangedOffer))
	event := sessionEvent(t, offers)
	if event.Dialog != key {
		t.Fatalf("offer dialog = %+v, want %+v", event.Dialog, key)
	}
	sequence := fmt.Sprintf("%d INVITE", event.CSeq)
	if sequence != sessionHeader(request, "CSeq") {
		t.Fatalf("offer CSeq = %d, want %s", event.CSeq, sessionHeader(request, "CSeq"))
	}
	requireDescription(t, event.Description, []byte(reinviteChangedOffer))
	f.checkMedia(t, sessionAnswer, fullDescription)
	answer := pionDescription(t, []byte(reinviteChangedAnswer))
	if err := f.session.SetAnswer(answer); err != nil {
		t.Fatal(err)
	}
	answer.Origin.SessionVersion = 0
	ackWire, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, request, "caller")
	requireReinviteSDP(t, ack, reinviteChangedAnswer)
	requireReinviteSuccessfulMedia(t, f.media)
	f.send(t, sessionResponse(request, 200, "OK", "", "sip:caller@"+sessionPeerAddress(f.peer).String(), reinviteChangedOffer))
	replay, _ := sessionUDPRequest(t, f.peer, sip.MethodAck)
	if !bytes.Equal(ackWire, replay) {
		t.Fatal("repeated offerless success did not replay the exact ACK with its answer")
	}
	sessionNoEvent(t, offers)
	f.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)
	f.checkSession(t, key)
}

func TestReinviteOutgoingCancelKeepsSession(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		t.Run(fmt.Sprintf("deferred=%t", deferred), func(t *testing.T) {
			provisional := make(chan struct{}, 4)
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{
				OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
					if tx.Info().Method.Kind() == sip.MethodInvite && event.Kind == sipforge.TransactionReceive && event.StatusCode == 180 {
						provisional <- struct{}{}
					}
				},
			})
			key := f.session.Info().Dialog
			request := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
			if deferred {
				out, err := f.session.PrepareCancelReinvite()
				if out != nil {
					out.Release()
				}
				if err != nil || out != nil {
					t.Fatalf("deferred CANCEL draft = %v, error %v", out, err)
				}
				sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
			}
			f.send(t, sessionResponse(request, 180, "Ringing", "", "", ""))
			sessionEvent(t, provisional)
			if !deferred {
				out, err := f.session.PrepareCancelReinvite()
				if err != nil || out == nil {
					t.Fatalf("explicit CANCEL draft = %v, error %v", out, err)
				}
				sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
				if err := f.session.SendCancelReinvite(t.Context(), out); err != nil {
					out.Release()
					t.Fatal(err)
				}
			}
			_, cancel := sessionUDPRequest(t, f.peer, sip.MethodCancel)
			for _, name := range []string{"Via", "From", "To", "Call-ID"} {
				if got, want := sessionHeader(cancel, name), sessionHeader(request, name); got != want {
					t.Fatalf("CANCEL %s = %q, want %q", name, got, want)
				}
			}
			number, _, _ := strings.Cut(sessionHeader(request, "CSeq"), " ")
			if sessionHeader(cancel, "CSeq") != number+" CANCEL" {
				t.Fatalf("unmatched CANCEL CSeq %q", sessionHeader(cancel, "CSeq"))
			}
			f.send(t, sessionResponse(cancel, 200, "OK", "", "", ""))
			f.send(t, sessionResponse(request, 487, "Request Terminated", "", "", ""))
			_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
			sessionACKIdentity(t, ack, request, "reinvite-peer")
			if sessionHeader(ack, "Via") != sessionHeader(request, "Via") {
				t.Fatal("failure ACK did not match the transaction")
			}
			sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
			f.checkSession(t, key)
			f.checkMedia(t, fullDescription, sessionAnswer)
		})
	}
}

func TestReinviteDialogLossSendsByeWithOriginalCause(t *testing.T) {
	for _, tc := range []struct {
		code   int
		reason string
	}{
		{481, "Call/Transaction Does Not Exist"}, {408, "Request Timeout"}, {0, "silence"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 12 * time.Millisecond, T2: 100 * time.Millisecond, TD: 180 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
			request := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
			if tc.code != 0 {
				f.send(t, sessionResponse(request, tc.code, tc.reason, "", "", ""))
				_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
				sessionACKIdentity(t, ack, request, "reinvite-peer")
				if sessionHeader(ack, "Via") != sessionHeader(request, "Via") {
					t.Fatal("received failure was not acknowledged on its transaction before BYE")
				}
			}
			// This rejects an unexpected ACK in the silence case.
			_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
			if sessionHeader(bye, "Call-ID") != f.dialog || sessionHeader(bye, "From") != f.local || sessionHeader(bye, "To") != f.remote {
				t.Fatal("automatic BYE used a different dialog")
			}
			f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
			ended := sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			wantedCode := tc.code
			if wantedCode == 0 {
				wantedCode = 408
			}
			if ended.Cause.Code != wantedCode || ended.Cause.Received != (tc.code != 0) {
				t.Fatalf("terminal cause = %+v, want original code %d, received=%t", ended.Cause, wantedCode, tc.code != 0)
			}
			if tc.code != 0 && ended.Cause.Reason != tc.reason {
				t.Fatalf("terminal reason = %q, want peer reason %q", ended.Cause.Reason, tc.reason)
			}
			if tc.code == 0 && !errors.Is(ended.Cause.Err, sipforge.ErrTransactionTimeout) {
				t.Fatalf("local timeout cause = %+v, want transaction timeout error", ended.Cause)
			}
		})
	}
}

func TestReinviteRetries491OnceForCallIDCreator(t *testing.T) {
	timers := sipforge.TransactionTimers{T1: 150 * time.Millisecond, T2: 150 * time.Millisecond, TD: 170 * time.Millisecond}
	f := establishReinvite(t, timers, sipforge.TransactionClient, invite.SessionOptions{})
	initial := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{RetryOn491: true})
	receivedAt := time.Now()
	f.send(t, sessionResponse(initial, 491, "Request Pending", "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	_, replacement := sessionUDPReadUntil(t, f.peer, receivedAt.Add(4500*time.Millisecond))
	if age := time.Since(receivedAt); age < 2100*time.Millisecond || replacement.Method().Kind() != sip.MethodInvite {
		t.Fatalf("collision replacement = %v after %v, want INVITE after at least 2.1 s", replacement.Method().Kind(), age)
	}
	if sessionHeader(replacement, "CSeq") == sessionHeader(initial, "CSeq") || sessionHeader(replacement, "Via") == sessionHeader(initial, "Via") {
		t.Fatal("retry reused the previous transaction")
	}
	requireReinviteSDP(t, replacement, reinviteChangedOffer)
	f.send(t, sessionResponse(replacement, 491, "Request Pending", "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionUDPQuiet(t, f.peer, 4100*time.Millisecond)
	f.checkSession(t, f.session.Info().Dialog)
	f.checkMedia(t, fullDescription, sessionAnswer)
}

func TestReinviteCollisionRetryNonCreator(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond, T2: 150 * time.Millisecond, TD: 170 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{})
	key := f.session.Info().Dialog
	initial := f.outgoing(t, pionDescription(t, []byte(reinviteChangedAnswer)), invite.ReinviteOptions{RetryOn491: true})
	receivedAt := time.Now()
	f.send(t, sessionResponse(initial, 491, "Request Pending", "", "", ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	_, replacement := sessionUDPReadUntil(t, f.peer, receivedAt.Add(2450*time.Millisecond))
	if replacement.Method().Kind() != sip.MethodInvite || sessionHeader(replacement, "CSeq") == sessionHeader(initial, "CSeq") {
		t.Fatal("glare retry did not begin a new INVITE")
	}
	requireReinviteSDP(t, replacement, reinviteChangedAnswer)
	f.send(t, sessionResponse(replacement, 200, "OK", "", "sip:caller@"+sessionPeerAddress(f.peer).String(), reinviteChangedOffer))
	_, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
	sessionACKIdentity(t, ack, replacement, "caller")
	requireReinviteSuccessfulMedia(t, f.media)
	f.checkSession(t, key)
	f.checkMedia(t, reinviteChangedAnswer, reinviteChangedOffer)
}

func TestReinviteDeferredCancelClearsWhenFinalArrivesFirst(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{})
	key := f.session.Info().Dialog
	first := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
	deferred, err := f.session.PrepareCancelReinvite()
	if deferred != nil {
		deferred.Release()
	}
	if err != nil || deferred != nil {
		t.Fatalf("preliminary CANCEL = %v, %v", deferred, err)
	}
	staleContact := "sip:rejected@" + sessionPeerAddress(f.peer).String()
	f.send(t, sessionResponse(first, 488, "Not Acceptable Here", "", staleContact, ""))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	if result := sessionEvent(t, f.media); result.Err == nil {
		t.Fatalf("ordinary failure was reported as successful negotiation: %+v", result)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.checkMedia(t, fullDescription, sessionAnswer)

	second := f.outgoing(t, pionDescription(t, []byte(reinviteChangedOffer)), invite.ReinviteOptions{})
	if !second.RequestURI().Match(first.RequestURI(), sip.SIPURIMatchOptions{Protocol: true}) {
		t.Fatal("Contact in rejected modification changed the next request target")
	}
	f.send(t, sessionResponse(second, 180, "Ringing", "", "", ""))
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.send(t, sessionResponse(second, 200, "OK", "", "sip:callee@"+sessionPeerAddress(f.peer).String(), reinviteChangedAnswer))
	sessionUDPRequest(t, f.peer, sip.MethodAck)
	requireReinviteSuccessfulMedia(t, f.media)
	f.checkSession(t, key)
}

func TestReinviteLateSuccessACKAfterSessionEndsWithoutMediaCommit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		byPeer    bool
		offerless bool
	}{
		{name: "offered after local BYE"},
		{name: "offered after peer BYE", byPeer: true},
		{name: "offerless after local BYE", offerless: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offers := make(chan invite.OfferEvent, 4)
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, invite.SessionOptions{
				OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { offers <- event },
			})
			original := f.session.Info().Dialog
			var desired *sdp.SessionDescription
			if !tc.offerless {
				desired = pionDescription(t, []byte(reinviteChangedOffer))
			}
			request := f.outgoing(t, desired, invite.ReinviteOptions{})
			if tc.byPeer {
				f.send(t, f.request("BYE", "end-during-reinvite", 5, "", nil))
				_, byeOK := sessionUDPRead(t, f.peer)
				if byeOK.StatusCode() != 200 || sessionHeader(byeOK, "CSeq") != "5 BYE" {
					t.Fatalf("peer BYE response = %d / %s", byeOK.StatusCode(), sessionHeader(byeOK, "CSeq"))
				}
			} else {
				end := sessionPrepareEnd(t, f.session, sip.MethodBye, sessionLocalEnd)
				sessionSendEnd(t, end)
				_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
				f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
			}
			sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			if f.session.Info().Participating {
				t.Fatal("BYE left the session participating")
			}
			f.checkMedia(t, fullDescription, sessionAnswer)

			lateSuccess := sessionResponse(request, 200, "OK", "", "sip:callee@"+sessionPeerAddress(f.peer).String(), reinviteChangedAnswer)
			f.send(t, lateSuccess)
			first, ack := sessionUDPRequest(t, f.peer, sip.MethodAck)
			sessionACKIdentity(t, ack, request, "reinvite-peer")
			if sessionHeader(ack, "From") != f.local || sessionHeader(ack, "To") != f.remote ||
				sessionHeader(ack, "Via") == sessionHeader(request, "Via") {
				t.Fatal("success ACK used the wrong dialog parties or reused the INVITE transaction branch")
			}
			if tc.offerless {
				if ack.Body() == nil {
					t.Fatal("late offerless success ACK omitted its rejecting answer")
				}
				answer := pionDescription(t, ack.Body().Bytes())
				offered := pionDescription(t, []byte(reinviteChangedAnswer))
				if len(answer.MediaDescriptions) != len(offered.MediaDescriptions) || answer.Origin.SessionID == offered.Origin.SessionID {
					t.Fatalf("rejecting ACK answer did not preserve media order and choose its own origin: %+v", answer)
				}
				for i, medium := range answer.MediaDescriptions {
					if medium.MediaName.Media != offered.MediaDescriptions[i].MediaName.Media || medium.MediaName.Port.Value != 0 {
						t.Fatalf("ACK accepted late media at position %d: %+v", i, medium.MediaName)
					}
				}
			} else {
				sessionBody(t, ack, "")
			}

			f.send(t, lateSuccess)
			replay, _ := sessionUDPRequest(t, f.peer, sip.MethodAck)
			if !bytes.Equal(first, replay) {
				t.Fatal("late success did not replay the exact ACK")
			}
			f.checkMedia(t, fullDescription, sessionAnswer)
			if got := f.session.Info(); got.State != invite.Disconnected || got.Dialog != original {
				t.Fatalf("late success changed ended session identity or state: %+v", got)
			}
			sessionNoEvent(t, f.states)
			sessionNoEvent(t, offers)
			for len(f.media) != 0 {
				if result := sessionEvent(t, f.media); result.Err == nil {
					t.Fatalf("late success published a media update: %+v", result)
				}
			}
		})
	}
}
