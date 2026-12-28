package invite_test

import (
	"bytes"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func (f *updateTestPeer) answerUpdate(t *testing.T, status int, description *sdp.SessionDescription) {
	t.Helper()
	draft, err := f.session.PrepareUpdateResponse(status, sip.DefaultReasonPhrase(status), description)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendUpdateResponse(t.Context(), draft); err != nil {
		draft.Release()
		t.Fatal(err)
	}
}

func requireUpdateRetryAfter(t *testing.T, response *sip.Message) {
	t.Helper()
	row := sessionHeader(response, "Retry-After")
	seconds, err := strconv.Atoi(row)
	if err != nil || seconds < 0 || seconds > 10 {
		t.Fatalf("Retry-After = %q, want integer in [0,10]", row)
	}
}

func TestUpdatePreparationRequiresAdvertisedCapability(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         sipforge.CapabilitySupport
	}{
		{name: "unknown", want: sipforge.CapabilityUnknown},
		{name: "omitted", fields: "Allow: INVITE, ACK\r\n", want: sipforge.CapabilityUnsupported},
		{name: "supported", fields: updateAllow, want: sipforge.CapabilitySupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{}, sipforge.TransactionClient, fullDescription, "")
			f.confirm(t, tc.fields)
			dialog := f.session.Dialog()
			defer dialog.Release()
			if got := dialog.RemoteCapability(sip.HeaderAllow, []byte(updateMethod)); got != tc.want {
				t.Fatalf("remote UPDATE capability = %v, want %v", got, tc.want)
			}
			if tc.want == sipforge.CapabilitySupported {
				out, err := f.session.PrepareUpdate(nil)
				if err != nil {
					t.Fatal(err)
				}
				out.Release()
			} else {
				requireUpdateBlocked(t, f.session, nil)
			}
			sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
		})
	}
}

func TestUpdateConfirmedRejectsAndAcceptsPeerOffersIndependentlyOfTarget(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	route := "<sip:fixed-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	f.confirm(t, updateAllow+"Record-Route: "+route+"\r\n")
	key := f.session.Info().Dialog
	oldTarget := f.peerContact
	newTarget := "sip:changed-target@" + sessionPeerAddress(f.peer).String()
	wrongRoute := "<sip:wrong-route@" + sessionPeerAddress(f.peer).String() + ";lr>"
	remoteOffer := reinviteChangedAnswer
	const rejectSeq = 605
	f.send(t, f.request(updateMethod, rejectSeq, "peer-update-refusal", newTarget,
		"Record-Route: "+wrongRoute+"\r\n", remoteOffer))
	if got := f.requireOffer(t, remoteOffer); got.Dialog != key || got.CSeq != rejectSeq {
		t.Fatalf("rejected offer identity = %+v", got)
	}
	f.requireControl(t, rejectSeq, remoteOffer)
	f.answerUpdate(t, 488, nil)
	_, rejection := f.readReply(t, 488, "605 UPDATE")
	if value := sessionHeader(rejection, "Warning"); value == "" {
		t.Fatal("UPDATE refusal did not provide an explanatory Warning")
	}
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 488, rejectSeq)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)

	before := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	sessionBody(t, before, "")
	requireUpdateTarget(t, before, oldTarget, route)
	f.send(t, sessionResponse(before, 200, "OK", "", oldTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	sessionNoEvent(t, f.media)

	const acceptSeq = rejectSeq + 1
	f.send(t, f.request(updateMethod, acceptSeq, "peer-update-success", newTarget,
		"Record-Route: "+wrongRoute+"\r\n", remoteOffer))
	f.requireOffer(t, remoteOffer)
	f.requireControl(t, acceptSeq, remoteOffer)
	localAnswer := confirmedUpdateAnswer()
	if err := f.session.SetAnswer(pionDescription(t, []byte(localAnswer))); err != nil {
		t.Fatal(err)
	}
	f.answerUpdate(t, 200, nil)
	_, accepted := f.readReply(t, 200, "606 UPDATE")
	requireReinviteSDP(t, accepted, localAnswer)
	if value := sessionHeader(accepted, "Contact"); value != "<"+f.localContact+">" {
		t.Fatalf("UPDATE final Contact = %q, want original local Contact", value)
	}
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 200, acceptSeq)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, localAnswer, remoteOffer)

	after := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	requireUpdateTarget(t, after, newTarget, route)
	finalTarget := "sip:response-target@" + sessionPeerAddress(f.peer).String()
	f.send(t, reliableResponse(after, 200, "", finalTarget, "Record-Route: "+wrongRoute+"\r\n", ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	next := f.sendUpdate(t, nil, "", invite.UpdateOptions{})
	requireUpdateTarget(t, next, finalTarget, route)
	f.send(t, sessionResponse(next, 200, "OK", "", finalTarget, ""))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	sessionUDPQuiet(t, f.peer, 35*time.Millisecond)
	sessionNoEvent(t, f.media)
	sessionNoEvent(t, f.notifications)
	sessionNoEvent(t, f.states)
	if info := f.session.Info(); info.State != invite.Confirmed || info.Dialog != key {
		t.Fatalf("UPDATE changed confirmed dialog: %+v", info)
	}
}

func confirmedUpdateAnswer() string {
	return "v=0\r\no=fixture 12345 67891 IN IP4 192.0.2.10\r\ns=Update accepted\r\nc=IN IP4 192.0.2.20\r\nt=0 0\r\n" +
		"m=audio 49172 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendonly\r\n" +
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=inactive\r\n"
}

func TestUpdateConfirmedOutgoingFailureReleasesOfferAndPreservesMedia(t *testing.T) {
	for _, status := range []int{488, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
			f.confirm(t, updateAllow)
			offer := pionDescription(t, []byte(reinviteChangedOffer))
			first := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
			requireReinviteSDP(t, first, reinviteChangedOffer)
			target := f.peerContact
			if status == 200 {
				target = "sip:missing-answer-contact@" + sessionPeerAddress(f.peer).String()
			}
			f.send(t, sessionResponse(first, status, sip.DefaultReasonPhrase(status), "", target, ""))
			outcome := f.requireEvent(t, updateMethod, sipforge.TransactionReceive, status, 0)
			if outcome.err != nil {
				t.Fatalf("ordinary UPDATE wire outcome error: %v", outcome.err)
			}
			if result := sessionEvent(t, f.media); result.Err == nil {
				t.Fatalf("UPDATE %d without a usable answer reported a successful media change: %+v", status, result)
			}
			checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
			second := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
			requireUpdateTarget(t, second, target, "")
			requireReinviteSDP(t, second, reinviteChangedOffer)
			f.send(t, sessionResponse(second, 200, "OK", "", target, reinviteChangedAnswer))
			f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
			f.requireMedia(t)
			checkUpdateDescriptions(t, f.session, reinviteChangedOffer, reinviteChangedAnswer)
			sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
			sessionNoEvent(t, f.states)
		})
	}
}

func TestUpdateOverlapPrecedesGlareAndCrossedReinviteDoesNotDisplaceOffer(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 180 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	outgoing := f.sendUpdate(t, offer, "", invite.UpdateOptions{})
	requireUpdateBlocked(t, f.session, offer)
	newInvite, err := f.session.PrepareReinvite(offer)
	if newInvite != nil {
		newInvite.Release()
	}
	if err == nil || newInvite != nil {
		t.Fatalf("new local re-INVITE with pending UPDATE offer = %v, %v", newInvite, err)
	}

	const immediateGlare = 605
	f.send(t, f.request(updateMethod, immediateGlare, "update-glare", f.peerContact, "", reinviteChangedAnswer))
	f.readReply(t, 491, "605 UPDATE")
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 491, immediateGlare)
	sessionNoEvent(t, f.notifications)

	const bodylessSeq = immediateGlare + 1
	bodyless := f.request(updateMethod, bodylessSeq, "update-bodyless-overlap", f.peerContact, "", "")
	f.send(t, bodyless)
	f.requireControl(t, bodylessSeq, "")
	f.send(t, bodyless)
	sessionNoEvent(t, f.notifications)
	const distinctSeq = bodylessSeq + 1
	f.send(t, f.request(updateMethod, distinctSeq, "update-overlap-before-glare", f.peerContact, "", reinviteChangedAnswer))
	_, busy := f.readReply(t, 500, "607 UPDATE")
	requireUpdateRetryAfter(t, busy)
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 500, distinctSeq)
	sessionNoEvent(t, f.notifications)
	f.answerUpdate(t, 200, nil)
	firstSuccess, response := f.readReply(t, 200, "606 UPDATE")
	sessionBody(t, response, "")
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 200, bodylessSeq)
	f.send(t, bodyless)
	replay, _ := f.readReply(t, 200, "606 UPDATE")
	if !bytes.Equal(firstSuccess, replay) {
		t.Fatal("original bodyless UPDATE transaction did not replay its exact success")
	}
	sessionNoEvent(t, f.media)

	const crossed = distinctSeq + 1
	f.send(t, f.request("INVITE", crossed, "crossed-reinvite-update", f.peerContact, "", reinviteChangedAnswer))
	f.readReply(t, 491, "608 INVITE")
	f.requireEvent(t, "INVITE", sipforge.TransactionTransmit, 491, crossed)
	f.send(t, f.request("ACK", crossed, "crossed-reinvite-update", "", "", ""))
	sessionNoEvent(t, f.notifications)
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	f.send(t, sessionResponse(outgoing, 200, "OK", "", f.peerContact, reinviteChangedAnswer))
	f.requireEvent(t, updateMethod, sipforge.TransactionReceive, 200, 0)
	f.requireMedia(t)
	checkUpdateDescriptions(t, f.session, reinviteChangedOffer, reinviteChangedAnswer)
	sessionUDPQuiet(t, f.peer, 35*time.Millisecond)
	sessionNoEvent(t, f.states)
}

func TestUpdateOfferedGlareWithAnEarlierRemoteOfferGets500(t *testing.T) {
	f := openUpdatePeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionClient, fullDescription, "")
	f.confirm(t, updateAllow)
	const incomingInvite = 605
	f.send(t, f.request("INVITE", incomingInvite, "before-update-glare", f.peerContact, "", reinviteChangedAnswer))
	f.requireOffer(t, reinviteChangedAnswer)
	f.readReply(t, 100, "605 INVITE")
	f.requireEvent(t, "INVITE", sipforge.TransactionTransmit, 100, incomingInvite)
	f.send(t, f.request(updateMethod, incomingInvite+1, "late-remote-offer", f.peerContact, "", reinviteChangedAnswer))
	_, refusal := f.readReply(t, 500, "606 UPDATE")
	requireUpdateRetryAfter(t, refusal)
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 500, incomingInvite+1)
	sessionNoEvent(t, f.notifications)
	out, err := f.session.PrepareReinviteResponse(488, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinviteResponse(t.Context(), out); err != nil {
		out.Release()
		t.Fatal(err)
	}
	f.readReply(t, 488, "605 INVITE")
	f.send(t, f.request("ACK", incomingInvite, "before-update-glare", "", "", ""))
	checkUpdateDescriptions(t, f.session, fullDescription, sessionAnswer)
	sessionNoEvent(t, f.states)
}

func TestUpdateCapabilityIsAdvertisedOnInvitationAndEligibleReplies(t *testing.T) {
	t.Run("invitation", func(t *testing.T) {
		f := openUpdatePeer(t, sipforge.TransactionTimers{}, sipforge.TransactionClient, fullDescription, "")
		if !reliableContains(f.initial, "Allow", updateMethod) {
			t.Fatal("enabled client omitted UPDATE from initial INVITE Allow")
		}
	})
	for _, code := range []int{183, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f := openUpdatePeer(t, sipforge.TransactionTimers{}, sipforge.TransactionServer, fullDescription,
				updateAllow+"Require: 100rel\r\nSupported: 100rel\r\n")
			sessionSendResponse(t, f.session, invite.Null, code, sip.DefaultReasonPhrase(code), pionDescription(t, []byte(sessionAnswer)))
			_, reply := f.readReply(t, code, sessionHeader(f.initial, "CSeq"))
			if code == 183 {
				requireReliableProgressField(t, reply, true)
			}
			if !reliableContains(reply, "Allow", updateMethod) {
				t.Fatalf("enabled server omitted UPDATE from %d Allow", code)
			}
		})
	}
}

func TestUpdateAutomaticOffersAndBodylessRefreshHaveSeparateMedia(t *testing.T) {
	f := openUpdatePeerWithMode(t, sipforge.TransactionTimers{T1: 140 * time.Millisecond}, sipforge.TransactionServer, fullDescription,
		updateAllow, invite.UpdateAutomatic)
	f.confirm(t, "")
	const offered = 605
	f.send(t, f.request(updateMethod, offered, "update-auto-offer", f.peerContact, "", reinviteChangedOffer))
	f.requireOffer(t, reinviteChangedOffer)
	f.requireControl(t, offered, reinviteChangedOffer)
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
		t.Fatal(err)
	}
	_, success := f.readReply(t, 200, "605 UPDATE")
	requireReinviteSDP(t, success, reinviteChangedAnswer)
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 200, offered)
	f.requireMedia(t)

	const refresh = offered + 1
	f.send(t, f.request(updateMethod, refresh, "update-auto-bodyless", f.peerContact, "", ""))
	f.requireControl(t, refresh, "")
	_, success = f.readReply(t, 200, "606 UPDATE")
	sessionBody(t, success, "")
	f.requireEvent(t, updateMethod, sipforge.TransactionTransmit, 200, refresh)
	checkUpdateDescriptions(t, f.session, reinviteChangedAnswer, reinviteChangedOffer)
	sessionNoEvent(t, f.media)
	sessionNoEvent(t, f.notifications)
	sessionNoEvent(t, f.states)
}
