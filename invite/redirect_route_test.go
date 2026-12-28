package invite_test

import (
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionRedirectPreservesCallerPreparedStrictRouteAndLogicalTarget(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, proxy := sessionUDP(t, endpoint)
	unusedDirectPeer := redirectRawPeer(t)
	proxyURI := sessionForkContact(proxy, "strict-proxy")
	forwardedURI := sessionForkContact(unusedDirectPeer, "forwarded")
	states := make(chan invite.StateEvent, 8)
	decisions := make(chan redirectObservation, 4)
	session, _, originalTarget := sessionClient(t, endpoint, service, transport, proxy, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
			decisions <- redirectObserved(s, event)
			return invite.RedirectFollow
		},
	})
	out, err := session.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	strict, err := sip.NewGenericHeader([]byte("Route"), []byte(redirectContact(proxyURI, "")))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().AppendHeader(strict); err != nil {
		t.Fatal(err)
	}
	selected, err := out.PrepareRequestRoute(sipforge.RequestRouteOptions{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if selected.Host != sessionPeerAddress(proxy).Addr().String() || selected.Port != sessionPeerAddress(proxy).Port() ||
		sessionHeader(out.Message(), "Route") != redirectContact(originalTarget, "") {
		t.Fatalf("initial route was not prepared strictly: route %+v / Route %q", selected, sessionHeader(out.Message(), "Route"))
	}
	result, pending, err := session.SendInvite(t.Context(), out, transport, sessionPeerAddress(proxy), invite.ClientSendOptions{})
	if err != nil || !pending && result.Err != nil {
		t.Fatalf("strictly prepared initial send = %+v, pending %v, error %v", result, pending, err)
	}
	wire, initial := sessionUDPRequest(t, proxy, sip.MethodInvite)
	sessionAssertMethodTarget(t, wire, "INVITE", proxyURI)
	sessionState(t, states, invite.Null, invite.Calling)

	response := redirectResponse(initial, "original", redirectContact(originalTarget, ""), redirectContact(forwardedURI, ";q=0.8"))
	sessionUDPWrite(t, proxy, transport.LocalAddr(), response)
	redirectReadACK(t, proxy, initial, "original")
	redirectDecision(t, decisions, initial, forwardedURI)
	forwarded := redirectReadInvite(t, proxy, initial, initial, proxyURI, sessionHeader(initial, "To"))
	if got := sessionHeader(forwarded, "Route"); got != redirectContact(forwardedURI, "") {
		t.Fatalf("redirected strict Route = %q, want logical forwarded target %q", got, forwardedURI)
	}
	sessionUDPQuiet(t, unusedDirectPeer, 25*time.Millisecond)
	sessionUDPWrite(t, proxy, transport.LocalAddr(), sessionResponse(forwarded, 486, "Busy Here", "forwarded", "", ""))
	redirectReadACK(t, proxy, forwarded, "forwarded")
	redirectAssertTerminal(t, states, session, 486, true)
	sessionNoEvent(t, decisions)
}

func TestSessionRedirectRejectsChangedEncodedOfferAndTriesNextTarget(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	mutatedPeer := redirectRawPeer(t)
	mutatedTarget, nextTarget := sessionForkContact(mutatedPeer, "mutated"), sessionForkContact(peer, "next")
	mutatedURI, err := sip.ParseURI([]byte(mutatedTarget), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	changedOffer := pionDescription(t, []byte(strings.Replace(fullDescription, "49170", "49171", 1)))
	changedBody, err := invite.NewDescriptionBody(changedOffer)
	if err != nil {
		t.Fatal(err)
	}
	mutations := make(chan error, 4)
	_, err = endpoint.RegisterModule(sipforge.Module{
		Name: "invite-redirect-test-encode-offer-change",
		TransmitRequest: func(out *sipforge.SendContext) error {
			message := out.Message()
			if message.Method().Kind() == sip.MethodInvite && message.RequestURI().Match(mutatedURI, sip.SIPURIMatchOptions{Protocol: true}) {
				err := message.SetBody(changedBody)
				mutations <- err
				return err
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan invite.StateEvent, 16)
	decisions := make(chan redirectObservation, 8)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
			decisions <- redirectObserved(s, event)
			return invite.RedirectFollow
		},
	})
	initial := sessionSendInvite(t, session, pionDescription(t, []byte(fullDescription)), transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	sessionUDPWrite(t, peer, transport.LocalAddr(), redirectResponse(initial, "original", redirectContact(mutatedTarget, ""), redirectContact(nextTarget, ";q=0.5")))
	redirectReadACK(t, peer, initial, "original")
	redirectDecision(t, decisions, initial, mutatedTarget)
	if err := sessionEvent(t, mutations); err != nil {
		t.Fatalf("test hook could not replace SDP: %v", err)
	}
	redirectDecision(t, decisions, initial, nextTarget)
	wire, forwarded := sessionUDPRequest(t, peer, sip.MethodInvite)
	sessionAssertMethodTarget(t, wire, "INVITE", nextTarget)
	sessionBody(t, forwarded, fullDescription)
	sessionUDPQuiet(t, mutatedPeer, 25*time.Millisecond)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(forwarded, 486, "Busy Here", "forwarded", "", ""))
	redirectReadACK(t, peer, forwarded, "forwarded")
	redirectAssertTerminal(t, states, session, 486, true)
	sessionNoEvent(t, decisions)
	sessionNoEvent(t, mutations)
}
