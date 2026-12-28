package presence_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

func newPresenceClientOnPeer(t *testing.T, p *presenceWirePeer, service *event.Service, options presence.SubscriberOptions) *presence.Subscriber {
	t.Helper()
	local := fmt.Sprintf("<sip:subscriber@%s>", p.transport.LocalAddr())
	remote := fmt.Sprintf("<sip:watching@%s>", p.address())
	dialog, err := p.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	sub, err := presence.NewSubscriber(service, dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	return sub
}

type presenceClientFixture struct {
	peer    *presenceWirePeer
	sub     *presence.Subscriber
	initial *sip.Message
}

func startPresenceClient(t *testing.T, options presence.SubscriberOptions, interval uint32, grant int) presenceClientFixture {
	t.Helper()
	peer := newPresenceWirePeer(t)
	service := peer.service(t, event.ServiceOptions{}, presence.PackageOptions{})
	sub := newPresenceClientOnPeer(t, peer, service, options)
	draft, err := sub.PrepareSubscribe(event.SubscribeOptions{HasExpires: true, Expires: interval})
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: peer.transport, Peer: peer.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	initial := peer.expectRequest(t, "SUBSCRIBE")
	peer.reply(t, initial, 200, presenceHeader(t, initial, sip.HeaderTo)+";tag=notifier",
		fmt.Sprintf("Expires: %d\r\nContact: <sip:watching@%s>\r\n", grant, peer.address()))
	eventuallyPresence(t, func() bool { return sub.Info().State == event.Accepted })
	return presenceClientFixture{peer: peer, sub: sub, initial: initial}
}

func (f presenceClientFixture) notify(t *testing.T, seq int, state, media, body string) {
	t.Helper()
	f.notifyWithEvent(t, seq, presenceHeader(t, f.initial, sip.HeaderEvent), state, media, body)
}

func (f presenceClientFixture) notifyWithEvent(t *testing.T, seq int, identity, state, media, body string) {
	t.Helper()
	f.notifyWithBranch(t, seq, fmt.Sprintf("presence-notify-%d", seq), identity, state, media, body)
}

func (f presenceClientFixture) notifyWithBranch(t *testing.T, seq int, branch, identity, state, media, body string) {
	t.Helper()
	p := f.peer
	fields := ""
	if media != "" {
		fields = "Content-Type: " + media + "\r\n"
	}
	p.write(t, fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s;tag=notifier\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n"+
		"Contact: <sip:watching@%s>\r\nEvent: %s\r\nSubscription-State: %s\r\n%sContent-Length: %d\r\n\r\n%s",
		p.transport.LocalAddr(), p.address(), branch, presenceHeader(t, f.initial, sip.HeaderTo), presenceHeader(t, f.initial, sip.HeaderFrom),
		presenceHeader(t, f.initial, sip.HeaderCallID), seq, p.address(), identity, state, fields, len(body), body))
}

func (f presenceClientFixture) response(t *testing.T, seq, code int) *sip.Message {
	t.Helper()
	return f.peer.expectFinal(t, code, fmt.Sprintf("%d NOTIFY", seq))
}

func presencePIDFWire(ids ...string) string {
	var body strings.Builder
	body.WriteString(`<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:alice@example.test">`)
	for _, id := range ids {
		fmt.Fprintf(&body, `<tuple id="%s"><status><basic>open</basic></status></tuple>`, id)
	}
	body.WriteString("</presence>")
	return body.String()
}

const presenceXPIDFWire = `<presence><presentity uri="sip:alice@example.test;method=SUBSCRIBE"/><atom atomid="Atom"><address uri="sip:desk@example.test"><status status="open"/></address></atom></presence>`

type presenceObservation struct {
	state       event.State
	ids         []string
	handles     bool
	pidf, xpidf bool
}

func observePresence(state event.State, status presence.Snapshot) presenceObservation {
	got := presenceObservation{state: state, pidf: status.PIDF != nil, xpidf: status.XPIDF != nil}
	for _, entry := range status.Tuples {
		got.ids = append(got.ids, strings.Clone(entry.ID))
		got.handles = got.handles || entry.Tuple != nil
	}
	return got
}

func requirePresenceObservation(t *testing.T, got presenceObservation, state event.State, handles bool, ids ...string) {
	t.Helper()
	if got.state != state || got.handles != handles || !slices.Equal(got.ids, ids) {
		t.Fatalf("presence observation = %+v want state=%v tuple handles=%t IDs=%q", got, state, handles, ids)
	}
}

func TestPresenceSubscriberCandidateAcceptanceAndBodylessRetention(t *testing.T) {
	type notifyObservation struct {
		prior            event.State
		callback, getter presenceObservation
	}
	notify := make(chan notifyObservation, 8)
	states := make(chan presenceObservation, 8)
	rejectedDecision := make(chan struct{})
	releaseRejection := sync.OnceFunc(func() { close(rejectedDecision) })
	f := startPresenceClient(t, presence.SubscriberOptions{
		OnNotify: func(sub *presence.Subscriber, incoming presence.NotifyEvent) event.NotifyResponse {
			state := sub.Info().State
			view := observePresence(state, incoming.Presence)
			notify <- notifyObservation{prior: incoming.Prior, callback: view, getter: observePresence(state, sub.Status())}
			if slices.Equal(view.ids, []string{"Rejected"}) {
				select {
				case <-rejectedDecision:
				case <-time.After(presencePeerWait):
				}
				return event.NotifyResponse{StatusCode: 406}
			}
			return event.NotifyResponse{}
		},
		OnState: func(sub *presence.Subscriber, change event.StateEvent) {
			states <- observePresence(change.State, sub.Status())
		},
	}, 90, 90)
	t.Cleanup(releaseRejection)
	requirePresenceObservation(t, receivePresenceValue(t, states), event.Sent, false)
	requirePresenceObservation(t, receivePresenceValue(t, states), event.Accepted, false)

	f.notify(t, 1, "pending;expires=90", "Application/PIDF+XML; charset=UTF-8", presencePIDFWire("A", "B"))
	f.response(t, 1, 200)
	first := receivePresenceValue(t, notify)
	requirePresenceObservation(t, first.callback, event.Accepted, true, "A", "B")
	requirePresenceObservation(t, first.getter, event.Accepted, true, "A", "B")
	if !first.callback.pidf || first.callback.xpidf || first.prior != event.Accepted {
		t.Fatalf("initial receive did not expose a PIDF candidate: %+v", first)
	}
	requirePresenceObservation(t, receivePresenceValue(t, states), event.Pending, true, "A", "B")

	f.notify(t, 2, "active;expires=89", "application/pidf+xml", presencePIDFWire("Rejected"))
	rejected := receivePresenceValue(t, notify)
	requirePresenceObservation(t, rejected.callback, event.Pending, true, "Rejected")
	requirePresenceObservation(t, rejected.getter, event.Pending, true, "Rejected")
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Pending, true, "A", "B")
	releaseRejection()
	f.response(t, 2, 406)
	eventuallyPresence(t, func() bool {
		return slices.Equal(observePresence(f.sub.Info().State, f.sub.Status()).ids, []string{"A", "B"})
	})
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Pending, true, "A", "B")

	f.notify(t, 3, "active;expires=88", "application/pidf+xml", presencePIDFWire("C"))
	f.response(t, 3, 200)
	active := receivePresenceValue(t, notify)
	requirePresenceObservation(t, active.callback, event.Pending, true, "C")
	requirePresenceObservation(t, active.getter, event.Pending, true, "C")
	requirePresenceObservation(t, receivePresenceValue(t, states), event.Active, true, "C")
	if rejected.getter.ids[0] != "Rejected" {
		t.Fatalf("an application copy of candidate ID changed: %q", rejected.getter.ids)
	}

	f.notify(t, 4, "terminated;reason=timeout", "", "")
	f.response(t, 4, 200)
	bodyless := receivePresenceValue(t, notify)
	requirePresenceObservation(t, bodyless.callback, event.Active, false, "C")
	requirePresenceObservation(t, bodyless.getter, event.Active, false, "C")
	requirePresenceObservation(t, receivePresenceValue(t, states), event.Terminated, false, "C")
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Terminated, false, "C")
}

func presenceMultipart(parts ...[2]string) string {
	var body strings.Builder
	for _, part := range parts {
		fmt.Fprintf(&body, "--presence-outer\r\nContent-Type: %s\r\n\r\n%s\r\n", part[0], part[1])
	}
	body.WriteString("--presence-outer--\r\n")
	return body.String()
}

func TestPresenceSubscriberPrefersImmediatePIDFAndRejectsBadSelectedParts(t *testing.T) {
	received := make(chan presenceObservation, 8)
	f := startPresenceClient(t, presence.SubscriberOptions{OnNotify: func(sub *presence.Subscriber, incoming presence.NotifyEvent) event.NotifyResponse {
		received <- observePresence(sub.Info().State, incoming.Presence)
		return event.NotifyResponse{}
	}}, 120, 120)
	const multipart = "multipart/mixed; boundary=presence-outer"
	f.notify(t, 1, "pending;expires=120", multipart, presenceMultipart(
		[2]string{"application/xpidf+xml", presenceXPIDFWire},
		[2]string{"application/pidf+xml", presencePIDFWire("FirstPIDF")},
		[2]string{"application/pidf+xml", presencePIDFWire("LaterPIDF")},
	))
	f.response(t, 1, 200)
	got := receivePresenceValue(t, received)
	requirePresenceObservation(t, got, event.Accepted, true, "FirstPIDF")
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Pending })

	for i, test := range []struct{ name, media, body string }{
		{"ordinary foreign content", "text/plain", "outside presence"},
		{"no immediate supported part", multipart, presenceMultipart(
			[2]string{"multipart/mixed; boundary=inside", "--inside\r\nContent-Type: application/pidf+xml\r\n\r\n" + presencePIDFWire("Nested") + "\r\n--inside--\r\n"},
			[2]string{"text/plain", "outside presence"},
		)},
		{"preferred PIDF is malformed", multipart, presenceMultipart(
			[2]string{"application/xpidf+xml", presenceXPIDFWire},
			[2]string{"application/pidf+xml", "<invalid"},
			[2]string{"application/pidf+xml", presencePIDFWire("DoNotUseLater")},
		)},
		{"malformed direct PIDF", "application/pidf+xml", "<presence"},
	} {
		t.Run(test.name, func(t *testing.T) {
			seq := i + 2
			f.notify(t, seq, "active;expires=119", test.media, test.body)
			response := f.response(t, seq, 488)
			if got := presenceAcceptValues(t, response); !slices.Equal(got, []string{"application/pidf+xml", "application/xpidf+xml"}) {
				t.Fatalf("488 Accept = %q", got)
			}
			if warning := pidfPublicationValues(response, "Warning"); len(warning) != 1 || warning[0] == "" {
				t.Fatalf("488 Warning diagnostic = %q", warning)
			}
			select {
			case callback := <-received:
				t.Fatalf("unusable content invoked receive callback: %+v", callback)
			default:
			}
			requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Pending, true, "FirstPIDF")
		})
	}

	f.notify(t, 6, "active;expires=118", multipart, presenceMultipart(
		[2]string{"multipart/mixed; boundary=inside", "--inside\r\nContent-Type: application/pidf+xml\r\n\r\n" + presencePIDFWire("Nested") + "\r\n--inside--\r\n"},
		[2]string{"Application/XPIDF+XML; charset=UTF-8", presenceXPIDFWire},
	))
	f.response(t, 6, 200)
	got = receivePresenceValue(t, received)
	if !got.xpidf || got.pidf {
		t.Fatalf("first immediate legacy selection = %+v", got)
	}
	requirePresenceObservation(t, got, event.Pending, false, "")
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Active })
	status := f.sub.Status()
	if status.XPIDF == nil || status.PIDF != nil || len(status.Tuples) != 1 || !status.Tuples[0].Open ||
		status.Tuples[0].Contact != "sip:alice@example.test;method=SUBSCRIBE" {
		t.Fatalf("committed legacy presence = %+v", status)
	}
}

func TestPresenceSubscriberCommitsAndClearsWithoutReceiveCallback(t *testing.T) {
	f := startPresenceClient(t, presence.SubscriberOptions{}, 90, 90)
	f.notify(t, 1, "pending;expires=90", "application/pidf+xml", presencePIDFWire("Old"))
	f.response(t, 1, 200)
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Pending })
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Pending, true, "Old")
	f.notify(t, 2, "active;expires=89", "application/pidf+xml", presencePIDFWire())
	f.response(t, 2, 200)
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Active })
	got := observePresence(f.sub.Info().State, f.sub.Status())
	requirePresenceObservation(t, got, event.Active, false)
	if !got.pidf {
		t.Fatal("zero-tuple PIDF did not become the full committed document")
	}
	f.notify(t, 3, "active;expires=88", "Application/XPIDF+XML; charset=UTF-8", presenceXPIDFWire)
	f.response(t, 3, 200)
	eventuallyPresence(t, func() bool { return f.sub.Status().XPIDF != nil })
	legacy := f.sub.Status()
	if legacy.PIDF != nil || len(legacy.Tuples) != 1 || !legacy.Tuples[0].Open ||
		legacy.Tuples[0].Contact != "sip:alice@example.test;method=SUBSCRIBE" || legacy.Tuples[0].Tuple != nil {
		t.Fatalf("direct XPIDF did not replace zero-tuple PIDF: %+v", legacy)
	}
}

func TestPresenceSubscriberRejectsUnmatchedEventWithoutPublishingContent(t *testing.T) {
	f := startPresenceClient(t, presence.SubscriberOptions{}, 90, 90)
	identity := presenceHeader(t, f.initial, sip.HeaderEvent)
	if !strings.HasPrefix(identity, "presence;id=") || identity == "presence;id=" {
		t.Fatalf("default presence Event identity = %q", identity)
	}
	f.notifyWithEvent(t, 1, "presence;id=Different", "active;expires=90", "application/pidf+xml", presencePIDFWire("Unmatched"))
	f.response(t, 1, 481)
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Accepted, false)
	f.notify(t, 2, "active;expires=89", "application/pidf+xml", presencePIDFWire("Matched"))
	f.response(t, 2, 200)
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Active })
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Active, true, "Matched")
}

func TestPresenceSubscriberAllowsUnusableContentByApplicationPolicy(t *testing.T) {
	received := make(chan presenceObservation, 4)
	f := startPresenceClient(t, presence.SubscriberOptions{AcceptUnusableContent: true,
		OnNotify: func(sub *presence.Subscriber, incoming presence.NotifyEvent) event.NotifyResponse {
			received <- observePresence(sub.Info().State, incoming.Presence)
			return event.NotifyResponse{}
		},
	}, 90, 90)
	f.notify(t, 1, "pending;expires=90", "application/pidf+xml", presencePIDFWire("Current"))
	f.response(t, 1, 200)
	receivePresenceValue(t, received)
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Pending })
	f.notify(t, 2, "active;expires=89", "text/plain", "owned by application")
	f.response(t, 2, 200)
	got := receivePresenceValue(t, received)
	if len(got.ids) != 0 || got.pidf || got.xpidf {
		t.Fatalf("unsupported media supplied a candidate: %+v", got)
	}
	eventuallyPresence(t, func() bool { return f.sub.Info().State == event.Active })
	requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Active, true, "Current")
}

func TestPresenceSubscriberRenewsAutomaticallyUnlessApplicationOwnsIt(t *testing.T) {
	for _, callback := range []bool{false, true} {
		t.Run(fmt.Sprintf("application-owns-renewal=%t", callback), func(t *testing.T) {
			renewals := make(chan event.RenewalEvent, 2)
			extra, _, err := sip.ParseHeaderValue([]byte("X-Presence-Fixture"), []byte("automatic"))
			if err != nil {
				t.Fatal(err)
			}
			options := presence.SubscriberOptions{RefreshLead: 650 * time.Millisecond, Headers: []sip.Header{extra}}
			if callback {
				options.OnRenew = func(_ *presence.Subscriber, renewal event.RenewalEvent) { renewals <- renewal }
			}
			f := startPresenceClient(t, options, 25, 1)
			f.notify(t, 1, "active;expires=1", "application/pidf+xml", presencePIDFWire("Short"))
			f.response(t, 1, 200)
			if callback {
				if got := receivePresenceValue(t, renewals); got.Expires != 25 || got.Dialog.RemoteTag != "notifier" {
					t.Fatalf("application renewal = %+v", got)
				}
				f.peer.expectQuiet(t)
				return
			}
			req := f.peer.expectRequest(t, "SUBSCRIBE")
			if got := presenceHeader(t, req, sip.HeaderExpires); got != "25" {
				t.Fatalf("automatic renewal lost requested interval: %q", got)
			}
			if got := presenceHeader(t, req, sip.HeaderEvent); got != presenceHeader(t, f.initial, sip.HeaderEvent) {
				t.Fatalf("automatic renewal changed Event: %q", got)
			}
			if got := presenceHeader(t, req, sip.HeaderTo); !strings.HasSuffix(got, ";tag=notifier") {
				t.Fatalf("automatic renewal was outside the established dialog: %q", got)
			}
			if got := pidfPublicationValues(req, "X-Presence-Fixture"); !slices.Equal(got, []string{"automatic"}) {
				t.Fatalf("automatic renewal lost usage headers: %q", got)
			}
			if got := presenceAcceptValues(t, req); !slices.Equal(got, []string{"application/pidf+xml", "application/xpidf+xml"}) {
				t.Fatalf("automatic renewal Accept = %q", got)
			}
			requirePresenceBodyless(t, req)
		})
	}
}
