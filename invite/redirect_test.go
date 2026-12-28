package invite_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func redirectResponse(request *sip.Message, tag string, contactRows ...string) []byte {
	wire := sessionResponse(request, 302, "Moved Temporarily", tag, "", "")
	var rows []byte
	for _, row := range contactRows {
		rows = fmt.Appendf(rows, "Contact: %s\r\n", row)
	}
	return bytes.Replace(wire, []byte("Content-Length:"), append(rows, "Content-Length:"...), 1)
}

func redirectContact(target, parameters string) string {
	return "<" + target + ">" + parameters
}

func redirectRawPeer(t *testing.T) *net.UDPConn {
	t.Helper()
	peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

func redirectReadACK(t *testing.T, peer *net.UDPConn, request *sip.Message, tag string) []byte {
	t.Helper()
	wire, ack := sessionUDPRead(t, peer)
	if ack.Method().Kind() != sip.MethodAck {
		t.Fatalf("first datagram after unsuccessful final is not its ACK: %q", wire)
	}
	sessionACKIdentity(t, ack, request, tag)
	if ackVia, requestVia := sessionHeader(ack, "Via"), sessionHeader(request, "Via"); ackVia != requestVia {
		t.Fatalf("failure ACK Via = %q, want that attempt's Via %q", ackVia, requestVia)
	}
	return wire
}

func redirectSequence(t *testing.T, request *sip.Message) uint32 {
	t.Helper()
	_, row, found := request.FindHeaderByName([]byte("CSeq"), nil, 0)
	sequence, method, ok := row.CSeq()
	if !found || !ok || method.Kind() != sip.MethodInvite {
		t.Fatalf("invalid INVITE CSeq: %q", row.Value())
	}
	return sequence
}

func redirectReadInvite(t *testing.T, peer *net.UDPConn, original, previous *sip.Message, target, wantTo string) *sip.Message {
	t.Helper()
	wire, request := sessionUDPRead(t, peer)
	redirectAssertFreshInvite(t, wire, request, original, previous, target, wantTo)
	return request
}

func redirectAssertFreshInvite(t *testing.T, wire []byte, request, original, previous *sip.Message, target, wantTo string) {
	t.Helper()
	if request.Method().Kind() != sip.MethodInvite {
		t.Fatalf("next redirect datagram is not an INVITE: %q", wire)
	}
	sessionAssertMethodTarget(t, wire, "INVITE", target)
	for _, header := range []string{"Call-ID", "From", "Contact"} {
		if got, want := sessionHeader(request, header), sessionHeader(original, header); got == "" || got != want {
			t.Fatalf("redirected INVITE %s = %q, want %q", header, got, want)
		}
	}
	if got := sessionHeader(request, "To"); got != wantTo || strings.Contains(got, ";tag=") {
		t.Fatalf("redirected INVITE To = %q, want untagged %q", got, wantTo)
	}
	if via := sessionHeader(request, "Via"); via == "" || via == sessionHeader(previous, "Via") || via == sessionHeader(original, "Via") {
		t.Fatalf("redirected INVITE has no fresh Via branch: %q", via)
	}
	if got, want := redirectSequence(t, request), redirectSequence(t, previous)+1; got != want {
		t.Fatalf("redirected INVITE CSeq = %d, want %d", got, want)
	}
	if original.Body() != nil {
		sessionBody(t, request, string(original.Body().Bytes()))
	} else {
		sessionBody(t, request, "")
	}
}

type redirectObservation struct {
	callID   string
	target   string
	response sipforge.MessageView
	err      error
}

func redirectObserved(session *invite.Session, event invite.RedirectEvent) redirectObservation {
	observed := redirectObservation{callID: session.Info().Dialog.CallID, response: event.Response}
	if event.Target == nil {
		observed.err = errors.New("redirect event omitted its target")
		return observed
	}
	var buf [1024]byte
	n, err := event.Target.WriteToBuffer(buf[:], sip.SIPURIWriteOptions{})
	observed.target, observed.err = string(buf[:n]), err
	return observed
}

func redirectDecision(t *testing.T, observations <-chan redirectObservation, initial *sip.Message, target string) redirectObservation {
	t.Helper()
	got := sessionEvent(t, observations)
	if got.err != nil || got.target != target || got.callID != sessionHeader(initial, "Call-ID") {
		t.Fatalf("redirect observation = %+v, want target %q on originating call %q", got, target, sessionHeader(initial, "Call-ID"))
	}
	return got
}

func redirectState(t *testing.T, states <-chan invite.StateEvent, want invite.State) invite.StateEvent {
	t.Helper()
	deadline := time.After(sessionTestWait)
	for {
		select {
		case event := <-states:
			if event.State == want {
				return event
			}
			if event.State == invite.Disconnected || event.State == invite.Confirmed || want == invite.Disconnected && event.State == invite.Connecting {
				t.Fatalf("unexpected redirect transition before state %v: %+v", want, event)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for redirected session state %v", want)
			return invite.StateEvent{}
		}
	}
}

func redirectAssertTerminal(t *testing.T, states <-chan invite.StateEvent, session *invite.Session, code int, received bool) {
	t.Helper()
	event := redirectState(t, states, invite.Disconnected)
	info := session.Info()
	if event.Cause.Code != code || event.Cause.Received != received || info.State != invite.Disconnected ||
		info.Cause.Code != code || info.Cause.Received != received {
		t.Fatalf("redirect terminal event %+v / session %+v, want code %d received %v", event, info, code, received)
	}
	if received {
		if event.Response == nil || event.Response.StatusCode() != code {
			t.Fatalf("redirect terminal response = %v, want received %d", event.Response, code)
		}
	}
}

func TestSessionRedirectWithoutPolicyAcks302AndDisconnects(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	wire := redirectResponse(initial, "redirected", redirectContact(sessionForkContact(peer, "eligible"), ""))
	sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	ack := redirectReadACK(t, peer, initial, "redirected")
	redirectAssertTerminal(t, states, session, 302, true)
	sessionUDPWrite(t, peer, transport.LocalAddr(), wire)
	if replay := redirectReadACK(t, peer, initial, "redirected"); !bytes.Equal(ack, replay) {
		t.Fatalf("initial 302 ACK replay changed: %q, want %q", replay, ack)
	}
	sessionUDPQuiet(t, peer, 35*time.Millisecond)
	sessionNoEvent(t, states)
}

func TestSessionRedirectFollowPreservesLocalIdentityAndSelectsCalledIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		action   invite.RedirectAction
		deferred bool
	}{
		{name: "retain To", action: invite.RedirectFollow},
		{name: "replace To", action: invite.RedirectFollowReplaceTo},
		{name: "resume after initial send context cancellation", action: invite.RedirectFollow, deferred: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
			transport, originalPeer := sessionUDP(t, endpoint)
			forwardedPeer := redirectRawPeer(t)
			target := sessionForkContact(forwardedPeer, "forwarded")
			movedTarget, err := sip.ParseURI([]byte(sessionForkContact(originalPeer, "mutated-copy")), sip.URIParseOptions{})
			if err != nil {
				t.Fatal(err)
			}
			states := make(chan invite.StateEvent, 8)
			decisions := make(chan redirectObservation, 8)
			session, _, _ := sessionClient(t, endpoint, service, transport, originalPeer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
					decisions <- redirectObserved(s, event)
					if event.Target != nil {
						*event.Target = *movedTarget.Clone()
					}
					if tc.deferred {
						return invite.RedirectDefer
					}
					return tc.action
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
			for _, field := range []struct{ name, value string }{
				{"X-Redirect-Test", "safe caller metadata"},
				{"Authorization", "Bearer fixture-origin-only"},
				{"Proxy-Authorization", "Bearer fixture-proxy-only"},
			} {
				row, err := sip.NewGenericHeader([]byte(field.name), []byte(field.value))
				if err != nil {
					t.Fatal(err)
				}
				if err := out.Message().AppendHeader(row); err != nil {
					t.Fatal(err)
				}
			}
			initialContext, cancelInitial := context.WithCancel(t.Context())
			defer cancelInitial()
			result, pending, err := session.SendInvite(initialContext, out, transport, sessionPeerAddress(originalPeer), invite.ClientSendOptions{})
			if err != nil || !pending && result.Err != nil {
				t.Fatalf("initial send = %+v, pending %v, error %v", result, pending, err)
			}
			_, initial := sessionUDPRequest(t, originalPeer, sip.MethodInvite)
			sessionState(t, states, invite.Null, invite.Calling)
			for _, field := range []string{"Authorization", "Proxy-Authorization"} {
				if sessionHeader(initial, field) == "" {
					t.Fatalf("initial INVITE fixture lacks %s", field)
				}
			}

			sessionUDPWrite(t, originalPeer, transport.LocalAddr(), redirectResponse(initial, "original-tag", redirectContact(target, "")))
			redirectReadACK(t, originalPeer, initial, "original-tag")
			decision := redirectDecision(t, decisions, initial, target)
			if decision.response == nil || decision.response.StatusCode() != 302 {
				t.Fatalf("first redirect callback has invalid response snapshot: %v", decision.response)
			}
			if tc.deferred {
				cancelInitial()
				sessionUDPQuiet(t, originalPeer, 25*time.Millisecond)
				sessionUDPQuiet(t, forwardedPeer, 25*time.Millisecond)
				if err := session.ResumeRedirect(tc.action); err != nil {
					t.Fatal(err)
				}
			}
			wantTo := sessionHeader(initial, "To")
			if tc.action == invite.RedirectFollowReplaceTo {
				wantTo = "<sip:forwarded@" + sessionPeerAddress(forwardedPeer).Addr().String() + ">"
			}
			forwarded := redirectReadInvite(t, forwardedPeer, initial, initial, target, wantTo)
			if trace := sessionHeader(forwarded, "X-Redirect-Test"); trace != "safe caller metadata" {
				t.Fatalf("redirect did not retain safe caller metadata: %q", trace)
			}
			if sessionHeader(forwarded, "Authorization") != "" || sessionHeader(forwarded, "Proxy-Authorization") != "" {
				t.Fatal("redirect transferred credentials from the prior attempt")
			}
			sessionUDPQuiet(t, originalPeer, 25*time.Millisecond)
			sessionUDPWrite(t, forwardedPeer, transport.LocalAddr(), sessionResponse(forwarded, 486, "Busy Here", "forwarded-tag", "", ""))
			redirectReadACK(t, forwardedPeer, forwarded, "forwarded-tag")
			redirectAssertTerminal(t, states, session, 486, true)
			sessionNoEvent(t, decisions)
		})
	}
}

func TestSessionRedirectStablePreferenceAndMergedUniqueTargets(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 16)
	decisions := make(chan redirectObservation, 16)
	session, _, initialTarget := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
			decisions <- redirectObserved(s, event)
			return invite.RedirectFollow
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	b, c, d, e := sessionForkContact(peer, "b"), sessionForkContact(peer, "c"), sessionForkContact(peer, "d"), sessionForkContact(peer, "e")
	to := sessionHeader(initial, "To")
	first := redirectResponse(initial, "a-302", redirectContact(c, ";q=0.3")+", "+redirectContact(e, ";q=0.3"), redirectContact(b, ";q=0.6"))
	sessionUDPWrite(t, peer, transport.LocalAddr(), first)
	redirectReadACK(t, peer, initial, "a-302")
	redirectDecision(t, decisions, initial, b)
	tryB := redirectReadInvite(t, peer, initial, initial, b, to)

	originalEquivalent := strings.Replace(initialTarget, "callee", "c%61llee", 1)
	second := redirectResponse(tryB, "b-302", redirectContact(originalEquivalent, ";q=1")+", "+redirectContact(b, ";q=0.95"), redirectContact(d, ";q=0.9"))
	sessionUDPWrite(t, peer, transport.LocalAddr(), second)
	redirectReadACK(t, peer, tryB, "b-302")
	redirectDecision(t, decisions, initial, d)
	request := redirectReadInvite(t, peer, initial, tryB, d, to)

	for _, attempt := range []struct {
		code   int
		reason string
		tag    string
		next   string
	}{
		{500, "Server Internal Error", "d-500", c},
		{480, "Temporarily Unavailable", "c-480", e},
		{486, "Busy Here", "e-486", ""},
	} {
		sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(request, attempt.code, attempt.reason, attempt.tag, "", ""))
		redirectReadACK(t, peer, request, attempt.tag)
		if attempt.next != "" {
			redirectDecision(t, decisions, initial, attempt.next)
			request = redirectReadInvite(t, peer, initial, request, attempt.next, to)
		}
	}
	redirectAssertTerminal(t, states, session, 486, true)
	sessionUDPQuiet(t, peer, 35*time.Millisecond)
	sessionNoEvent(t, decisions)
}

func TestSessionRedirectPolicyDefersResumesStopsOrExhausts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		actions  []invite.RedirectAction
		deferOne bool
		limit    int
		code     int
		received bool
	}{
		{name: "defer then resume skip", actions: []invite.RedirectAction{invite.RedirectDefer, invite.RedirectSkip}, deferOne: true, code: 302, received: true},
		{name: "stop leaves untried Contact", actions: []invite.RedirectAction{invite.RedirectStop}, code: 487},
		{name: "skip exhausts remaining Contacts", actions: []invite.RedirectAction{invite.RedirectSkip, invite.RedirectSkip}, code: 302, received: true},
		{name: "visit limit includes initial target", actions: []invite.RedirectAction{invite.RedirectSkip}, limit: 2, code: 302, received: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 16)
			decisions := make(chan redirectObservation, 8)
			index := 0
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState:       func(_ *invite.Session, event invite.StateEvent) { states <- event },
				RedirectLimit: tc.limit,
				OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
					decisions <- redirectObserved(s, event)
					if index >= len(tc.actions) {
						return invite.RedirectStop
					}
					action := tc.actions[index]
					index++
					return action
				},
			})
			initial := sessionSendInvite(t, session, nil, transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			first, second := sessionForkContact(peer, "first"), sessionForkContact(peer, "second")
			response := redirectResponse(initial, "routing", redirectContact(first, "")+", "+redirectContact(second, ";q=0.5"))
			sessionUDPWrite(t, peer, transport.LocalAddr(), response)
			redirectReadACK(t, peer, initial, "routing")
			decision := redirectDecision(t, decisions, initial, first)
			if decision.response == nil || decision.response.StatusCode() != 302 {
				t.Fatalf("initial redirect decision response = %v, want owned 302", decision.response)
			}
			if tc.deferOne {
				sessionUDPQuiet(t, peer, 35*time.Millisecond)
				sessionNoEvent(t, decisions)
				if info := session.Info(); info.State == invite.Disconnected {
					t.Fatalf("deferring prematurely disconnected the session: %+v", info)
				}
				if err := session.ResumeRedirect(invite.RedirectAction(255)); err == nil {
					t.Fatal("an undefined resumption action was accepted")
				}
				sessionNoEvent(t, decisions)
				if err := session.ResumeRedirect(invite.RedirectSkip); err != nil {
					t.Fatal(err)
				}
			}
			if len(tc.actions) == 2 {
				redirectDecision(t, decisions, initial, second)
			}
			redirectAssertTerminal(t, states, session, tc.code, tc.received)
			if err := session.ResumeRedirect(invite.RedirectFollow); err == nil {
				t.Fatal("a settled redirect could still be resumed")
			}
			sessionUDPQuiet(t, peer, 35*time.Millisecond)
			sessionNoEvent(t, decisions)
		})
	}
}

func TestSessionRedirectLeavesCandidatesUntriedAfterSuccessOrGlobalFailure(t *testing.T) {
	for _, final := range []int{200, 603} {
		t.Run(fmt.Sprint(final), func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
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
			b, c, d := sessionForkContact(peer, "b"), sessionForkContact(peer, "c"), sessionForkContact(peer, "d")
			sessionUDPWrite(t, peer, transport.LocalAddr(), redirectResponse(initial, "origin", redirectContact(b, ";q=1"), redirectContact(c, ";q=0.6"), redirectContact(d, ";q=0.3")))
			redirectReadACK(t, peer, initial, "origin")
			redirectDecision(t, decisions, initial, b)
			to := sessionHeader(initial, "To")
			ordinary := redirectReadInvite(t, peer, initial, initial, b, to)
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(ordinary, 500, "Server Internal Error", "ordinary", "", ""))
			redirectReadACK(t, peer, ordinary, "ordinary")
			redirectDecision(t, decisions, initial, c)
			selected := redirectReadInvite(t, peer, initial, ordinary, c, to)
			if final == 603 {
				sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(selected, final, "Decline", "global", "", ""))
				redirectReadACK(t, peer, selected, "global")
				redirectAssertTerminal(t, states, session, final, true)
			} else {
				success := sessionResponse(selected, final, "OK", "selected", c, sessionAnswer)
				sessionUDPWrite(t, peer, transport.LocalAddr(), success)
				redirectState(t, states, invite.Connecting)
				wire, ack := sessionUDPRequest(t, peer, sip.MethodAck)
				sessionACKIdentity(t, ack, selected, "selected")
				sessionAssertMethodTarget(t, wire, "ACK", c)
				sessionBody(t, ack, "")
				redirectState(t, states, invite.Confirmed)
				if info := session.Info(); info.Dialog.RemoteTag != "selected" || !info.Participating {
					t.Fatalf("successful redirect did not establish the chosen dialog: %+v", info)
				}
				sessionUDPWrite(t, peer, transport.LocalAddr(), success)
				replay, _ := sessionUDPRequest(t, peer, sip.MethodAck)
				if !bytes.Equal(wire, replay) {
					t.Fatalf("redirected success ACK replay changed: %q, want %q", replay, wire)
				}
			}
			sessionUDPQuiet(t, peer, 35*time.Millisecond)
			sessionNoEvent(t, decisions)
			sessionNoEvent(t, states)
		})
	}
}

func TestSessionRedirectPolicyIgnoresIneligibleContacts(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows func(*net.UDPConn, string) []string
	}{
		{name: "wildcard", rows: func(*net.UDPConn, string) []string { return []string{"*"} }},
		{name: "original, expired and unsupported", rows: func(peer *net.UDPConn, original string) []string {
			return []string{redirectContact(original, ""), redirectContact(sessionForkContact(peer, "expired"), ";expires=0"), "<tel:+15550000000>"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
			transport, peer := sessionUDP(t, endpoint)
			states := make(chan invite.StateEvent, 8)
			decisions := make(chan redirectObservation, 8)
			session, _, target := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
				OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
					decisions <- redirectObserved(s, event)
					return invite.RedirectStop
				},
			})
			initial := sessionSendInvite(t, session, nil, transport, peer)
			sessionState(t, states, invite.Null, invite.Calling)
			sessionUDPWrite(t, peer, transport.LocalAddr(), redirectResponse(initial, "ineligible", tc.rows(peer, target)...))
			redirectReadACK(t, peer, initial, "ineligible")
			redirectAssertTerminal(t, states, session, 302, true)
			sessionUDPQuiet(t, peer, 35*time.Millisecond)
			sessionNoEvent(t, decisions)
		})
	}
}

func TestSessionRedirectContinuesAfterLocalRoutingFailure(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	unreachablePeer := redirectRawPeer(t)
	unreachable := sessionPeerAddress(unreachablePeer)
	available := sessionPeerAddress(peer)
	lookups := make(chan sipforge.RouteTarget, 8)
	blocked := errors.New("test route has no usable destination")
	if err := endpoint.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		lookups <- target
		if target.Port == unreachable.Port() {
			complete(nil, blocked)
			return
		}
		complete([]sipforge.LocationCandidate{{Address: available, Transport: sipforge.TransportUDP}}, nil)
	}); err != nil {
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
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	failedTarget, nextTarget := sessionForkContact(unreachablePeer, "unreachable"), sessionForkContact(peer, "available")
	sessionUDPWrite(t, peer, transport.LocalAddr(), redirectResponse(initial, "original", redirectContact(failedTarget, ""), redirectContact(nextTarget, ";q=0.5")))
	redirectReadACK(t, peer, initial, "original")
	redirectDecision(t, decisions, initial, failedTarget)
	if destination := sessionEvent(t, lookups); destination.Port != unreachable.Port() {
		t.Fatalf("first application decision looked up %+v, want %s", destination, unreachable)
	}
	redirectDecision(t, decisions, initial, nextTarget)
	if destination := sessionEvent(t, lookups); destination.Port != available.Port() {
		t.Fatalf("next application decision looked up %+v, want %s", destination, available)
	}
	_, selected := sessionUDPRequest(t, peer, sip.MethodInvite)
	sessionUDPQuiet(t, unreachablePeer, 25*time.Millisecond)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(selected, 486, "Busy Here", "available", "", ""))
	redirectReadACK(t, peer, selected, "available")
	redirectAssertTerminal(t, states, session, 486, true)
	sessionNoEvent(t, decisions)
	sessionNoEvent(t, lookups)
}

func TestSessionRedirectResumingExpiredContactAdvancesToLiveTarget(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	decisions := make(chan redirectObservation, 8)
	implicit := sessionForkContact(peer, "implicit-maximum")
	expiring := sessionForkContact(peer, "expires-during-defer")
	live := sessionForkContact(peer, "live")
	session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
		OnRedirect: func(s *invite.Session, event invite.RedirectEvent) invite.RedirectAction {
			decision := redirectObserved(s, event)
			decisions <- decision
			if decision.target == expiring {
				return invite.RedirectDefer
			}
			return invite.RedirectFollow
		},
	})
	initial := sessionSendInvite(t, session, nil, transport, peer)
	sessionState(t, states, invite.Null, invite.Calling)
	response := redirectResponse(initial, "routing", redirectContact(implicit, ";q=1"), redirectContact(expiring, ";q=0.9;expires=1"), redirectContact(live, ";q=0.5;expires=60"))
	response = bytes.Replace(response, []byte("Content-Length:"), []byte("Expires: 0\r\nContent-Length:"), 1)
	sessionUDPWrite(t, peer, transport.LocalAddr(), response)
	redirectReadACK(t, peer, initial, "routing")
	redirectDecision(t, decisions, initial, expiring)

	// The Contact's one-second lifetime starts before the decision callback.
	// Use a bounded read to wait past it and detect an unsolicited attempt.
	sessionUDPQuiet(t, peer, 1100*time.Millisecond)
	sessionNoEvent(t, decisions)
	if err := session.ResumeRedirect(invite.RedirectFollow); err != nil {
		t.Fatal(err)
	}
	redirectDecision(t, decisions, initial, live)
	forwarded := redirectReadInvite(t, peer, initial, initial, live, sessionHeader(initial, "To"))
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionResponse(forwarded, 486, "Busy Here", "live", "", ""))
	redirectReadACK(t, peer, forwarded, "live")
	redirectAssertTerminal(t, states, session, 486, true)
	sessionNoEvent(t, decisions)
}
