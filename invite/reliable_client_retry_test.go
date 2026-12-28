package invite_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReliableProgressClientRetriesPRACKAfterLocalRefusal(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	transport, peer := sessionUDP(t, endpoint)
	veto := errors.New("test PRACK refused before transport admission")
	var refused atomic.Bool
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-reliable-prack-first-refusal",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if string(out.Message().Method().Token()) == "PRACK" && !refused.Swap(true) {
				return veto
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 16)
	offers := make(chan invite.OfferEvent, 4)
	media := make(chan invite.ExchangeResult, 4)
	session, _, contact := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		Reliability:   invite.ReliabilitySupported,
		OnState:       func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnOfferDetail: func(_ *invite.Session, event invite.OfferEvent) { offers <- event },
		OnExchange:    func(_ *invite.Session, result invite.ExchangeResult) { media <- result },
	})
	request := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	send := func(message []byte) { sessionUDPWrite(t, peer, transport.LocalAddr(), message) }
	progress := reliableProvisional(request, 183, "retry-peer", contact, 111, fullDescription)
	send(progress)
	sessionState(t, states, invite.Calling, invite.Early)
	requireDescription(t, sessionEvent(t, offers).Description, []byte(fullDescription))
	if err := session.SetAnswer(pionDescription(t, []byte(sessionAnswer))); err != nil {
		t.Fatal(err)
	}
	if outcome := sessionEvent(t, media); !errors.Is(outcome.Err, veto) {
		t.Fatalf("PRACK refusal outcome = %+v, want the local submit error", outcome)
	}
	if local, remote := session.Descriptions(); local != nil || remote != nil {
		t.Fatalf("refusal committed an untransmitted answer: %v / %v", local, remote)
	}
	send(progress)
	_, prack := readReliablePRACK(t, peer, request, 111, sessionHeader(request, "To")+";tag=retry-peer", contact)
	requireReinviteSDP(t, prack, sessionAnswer)
	requireReinviteSuccessfulMedia(t, media)
	send(sessionResponse(prack, 200, "OK", "", "", ""))
	send(sessionResponse(request, 200, "OK", "retry-peer", contact, ""))
	sessionState(t, states, invite.Early, invite.Connecting)
	_, ack := sessionUDPRequest(t, peer, sip.MethodAck)
	sessionBody(t, ack, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)
	sessionNoEvent(t, offers)
}
