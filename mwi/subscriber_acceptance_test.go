package mwi_test

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/dialogevent"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/mwi"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

func eventService(t *testing.T, p *mwiPeer, options event.ServiceOptions) *event.Service {
	t.Helper()
	service, err := event.NewService(p.endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	if err := mwi.Register(service); err != nil {
		t.Fatal(err)
	}
	return service
}

func clientDialog(t *testing.T, p *mwiPeer) *sipforge.Dialog {
	t.Helper()
	local := fmt.Sprintf("<sip:subscriber@%s>", p.transport.LocalAddr())
	remote := fmt.Sprintf("<sip:mailbox@%s>", p.address())
	d, err := p.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	return d
}

func newMWISubscriber(t *testing.T, p *mwiPeer, service *event.Service, options mwi.SubscriberOptions) *event.Subscriber {
	t.Helper()
	sub, err := mwi.NewSubscriber(service, clientDialog(t, p), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	return sub
}

type subscribingUsage interface {
	PrepareSubscribe(event.SubscribeOptions) (*sipforge.SendContext, error)
	SendSubscribe(context.Context, *sipforge.SendContext, event.SubscribeSendOptions) error
	Info() event.SubscriberInfo
}

func sendSubscribe(t *testing.T, p *mwiPeer, sub subscribingUsage, options event.SubscribeOptions) *sip.Message {
	t.Helper()
	draft, err := sub.PrepareSubscribe(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return p.request(t, "SUBSCRIBE")
}

func replySubscribe(t *testing.T, p *mwiPeer, request *sip.Message, tag string, grant uint32) {
	t.Helper()
	to := headerValue(t, request, sip.HeaderTo)
	if tag != "" {
		to += ";tag=" + tag
	}
	p.reply(t, request, to, fmt.Sprintf("Expires: %d\r\nContact: <sip:mailbox@%s>\r\n", grant, p.address()))
}

func eventName(identity string) string {
	name, _, _ := strings.Cut(identity, ";")
	return name
}

func writeNotify(t *testing.T, p *mwiPeer, initial *sip.Message, seq uint32, tag, identity, state, media, content string) {
	t.Helper()
	fields := ""
	if media != "" {
		fields = "Content-Type: " + media + "\r\n"
	}
	p.write(t, fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-mwi-%s-%d-%s;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n"+
		"Contact: <sip:mailbox@%s>\r\nEvent: %s\r\nSubscription-State: %s\r\n%sContent-Length: %d\r\n\r\n%s",
		p.transport.LocalAddr(), p.address(), tag, seq, eventName(identity), headerValue(t, initial, sip.HeaderTo), tag,
		headerValue(t, initial, sip.HeaderFrom), headerValue(t, initial, sip.HeaderCallID), seq, p.address(), identity, state, fields, len(content), content))
}

func awaitState(t *testing.T, states <-chan event.StateEvent, wanted event.State) event.StateEvent {
	t.Helper()
	for range 12 {
		state := awaitValue(t, states)
		if state.State == wanted {
			return state
		}
	}
	t.Fatalf("no state transition to %v", wanted)
	return event.StateEvent{}
}

func TestMWIRegistrationAndInitialPreparation(t *testing.T) {
	p := newMWIPeer(t)
	service := eventService(t, p, event.ServiceOptions{})
	pkg, ok := service.Package("MeSsAgE-SuMmArY")
	if !ok || pkg.Name != "message-summary" || !pkg.Notifier || !pkg.AllowForks || pkg.DefaultExpires != 3600 ||
		!slices.Equal(pkg.MediaTypes, []string{summaryMedia}) || !slices.Equal(service.AllowEvents(), []string{"message-summary"}) {
		t.Fatalf("registry = %+v, Allow-Events = %q", pkg, service.AllowEvents())
	}
	for _, omit := range []bool{false, true} {
		t.Run(fmt.Sprintf("omit Event ID=%t", omit), func(t *testing.T) {
			sub := newMWISubscriber(t, p, service, mwi.SubscriberOptions{OmitEventID: omit})
			draft, err := sub.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer draft.Release()
			message := draft.Message()
			_, eventHeader, haveEvent := message.FindHeaderByType(sip.HeaderEvent, 0)
			identity, parsed := eventHeader.Event()
			if !haveEvent || !parsed || string(identity.Name) != "message-summary" ||
				(len(identity.ID) == 0) != omit || len(identity.Parameters) != 0 ||
				sub.Info().State != event.Null || sub.Info().Expires != 3600 {
				t.Fatalf("usage = %+v, Event = %+v", sub.Info(), identity)
			}
			if !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" ||
				headerValue(t, message, sip.HeaderAccept) != summaryMedia || headerValue(t, message, sip.HeaderExpires) != "3600" ||
				!strings.Contains(headerValue(t, message, sip.HeaderAllowEvents), "message-summary") {
				t.Fatal("incorrect initial SUBSCRIBE envelope")
			}
			requireBody(t, message, "", "")
			p.expectQuiet(t)
		})
	}
}

func TestMWISubscriberReceivesEarlyRawContentAndUsesCallbackDisposition(t *testing.T) {
	p := newMWIPeer(t)
	service := eventService(t, p, event.ServiceOptions{})
	states := make(chan event.StateEvent, 12)
	type delivery struct {
		body  receivedBody
		prior event.State
		cseq  string
		err   error
	}
	received := make(chan delivery, 8)
	sub := newMWISubscriber(t, p, service, mwi.SubscriberOptions{
		OnState: func(_ *event.Subscriber, ev event.StateEvent) { states <- ev },
		OnNotify: func(_ *event.Subscriber, ev event.NotifyEvent) event.NotifyResponse {
			msg, err := ev.Request.Clone()
			if err != nil {
				received <- delivery{err: err}
				return event.NotifyResponse{StatusCode: 500}
			}
			_, header, _ := msg.FindHeaderByType(sip.HeaderCSeq, 0)
			payload := readBody(msg)
			received <- delivery{body: payload, prior: ev.Prior, cseq: string(header.Value())}
			if payload.media == "text/plain" {
				return event.NotifyResponse{StatusCode: 415}
			}
			return event.NotifyResponse{}
		},
	})
	initial := sendSubscribe(t, p, sub, event.SubscribeOptions{})
	identity := headerValue(t, initial, sip.HeaderEvent)

	overflow := strings.Replace(waitingGroup, "4294967295", "4294967296", 1)
	writeNotify(t, p, initial, 1, "A", identity, "active;expires=60", summaryMedia, overflow)
	first := awaitValue(t, received)
	if first.err != nil || first.prior != event.Sent || first.cseq != "1 NOTIFY" ||
		first.body != (receivedBody{true, summaryMedia, 0, overflow}) {
		t.Fatalf("early NOTIFY = %+v", first)
	}
	// The application interprets and saturates its own count. The pipe still
	// exposes the incoming decimal spelling and bare group account URI.
	_, countText, _ := strings.Cut(first.body.body, "Voice-Message: ")
	countText, _, _ = strings.Cut(countText, "/")
	count, err := strconv.ParseUint(countText, 10, 64)
	if err != nil || countText != "4294967296" || min(count, uint64(math.MaxUint32)) != uint64(4294967295) ||
		!strings.HasPrefix(first.body.body, "Messages-Waiting: yes\r\nMessage-Account: sip:team-voicemail@example.test\r\n") {
		t.Fatalf("application interpretation of raw group summary = %d, %v, %q", count, err, first.body.body)
	}
	p.final(t, 200, "1 NOTIFY")
	awaitState(t, states, event.Active)
	replySubscribe(t, p, initial, "A", 60)
	for _, test := range []struct {
		sequence           uint32
		state, media, body string
		response           int
	}{
		{2, "active;expires=60", summaryMedia, "Voice-Message: 1/0\r\n", 200},
		{3, "terminated;reason=timeout", "text/plain", "raw\x00octets", 415},
	} {
		writeNotify(t, p, initial, test.sequence, "A", identity, test.state, test.media, test.body)
		cseq := fmt.Sprintf("%d NOTIFY", test.sequence)
		actual := awaitValue(t, received)
		if actual.err != nil || actual.cseq != cseq || actual.body != (receivedBody{true, test.media, 0, test.body}) {
			t.Fatalf("raw notification received = %+v", actual)
		}
		p.final(t, test.response, cseq)
	}
	if sub.Info().State != event.Active {
		t.Fatalf("rejecting terminal NOTIFY changed usage state to %v", sub.Info().State)
	}
	removal := sendSubscribe(t, p, sub, event.SubscribeOptions{HasExpires: true})
	if headerValue(t, removal, sip.HeaderExpires) != "0" || headerValue(t, removal, sip.HeaderEvent) != identity {
		t.Fatal("wire unsubscription changed expiry or Event identity")
	}
	replySubscribe(t, p, removal, "", 0)
	writeNotify(t, p, initial, 4, "A", identity, "terminated;reason=timeout", "", "")
	if final := awaitValue(t, received); final.err != nil || final.body.present || final.cseq != "4 NOTIFY" {
		t.Fatalf("bodyless notification = %+v", final)
	}
	p.final(t, 200, "4 NOTIFY")
	awaitState(t, states, event.Terminated)
}

func TestMWISubscriberRenewsAtGrantAndFetchHasNoLease(t *testing.T) {
	for _, fetch := range []bool{false, true} {
		t.Run(fmt.Sprintf("fetch=%t", fetch), func(t *testing.T) {
			p := newMWIPeer(t)
			service := eventService(t, p, event.ServiceOptions{})
			states := make(chan event.StateEvent, 8)
			sub := newMWISubscriber(t, p, service, mwi.SubscriberOptions{
				RefreshLead: 299 * time.Second,
				OnState:     func(_ *event.Subscriber, ev event.StateEvent) { states <- ev },
			})
			initial := sendSubscribe(t, p, sub, event.SubscribeOptions{HasExpires: fetch})
			identity := headerValue(t, initial, sip.HeaderEvent)
			if fetch {
				if headerValue(t, initial, sip.HeaderExpires) != "0" {
					t.Fatal("fetch wire carried nonzero expiry")
				}
				replySubscribe(t, p, initial, "A", 0)
				awaitState(t, states, event.Accepted)
				writeNotify(t, p, initial, 1, "A", identity, "terminated;reason=timeout", summaryMedia, waitingGroup)
				p.final(t, 200, "1 NOTIFY")
				awaitState(t, states, event.Terminated)
				if info := sub.Info(); !info.Deadline.IsZero() || len(sub.Branches()) != 0 {
					t.Fatalf("fetch left a live lease: %+v", info)
				}
				p.expectQuiet(t)
				return
			}
			if headerValue(t, initial, sip.HeaderExpires) != "3600" {
				t.Fatal("default request omitted the package expiry")
			}
			replySubscribe(t, p, initial, "A", 300)
			awaitState(t, states, event.Accepted)
			writeNotify(t, p, initial, 1, "A", identity, "active;expires=300", summaryMedia, waitingPlain)
			p.final(t, 200, "1 NOTIFY")
			awaitState(t, states, event.Active)
			removal, err := sub.PrepareSubscribe(event.SubscribeOptions{HasExpires: true})
			if err != nil {
				t.Fatal(err)
			}
			expires := headerValue(t, removal.Message(), sip.HeaderExpires)
			removal.Release()
			if expires != "0" {
				t.Fatalf("release-only removal draft requested %q", expires)
			}
			renewal := p.request(t, "SUBSCRIBE")
			if headerValue(t, renewal, sip.HeaderExpires) != "300" || headerValue(t, renewal, sip.HeaderEvent) != identity {
				t.Fatalf("default renewal after discarded removal used Expires %q and Event %q",
					headerValue(t, renewal, sip.HeaderExpires), headerValue(t, renewal, sip.HeaderEvent))
			}
			requireBody(t, renewal, "", "")
			if got := sub.Info().Expires; got != 0 {
				t.Fatalf("automatic preparation changed the saved draft preference to %d", got)
			}
		})
	}
}

func TestMWIUnsolicitedNotificationReachesEndpointModule(t *testing.T) {
	p := newMWIPeer(t)
	service := eventService(t, p, event.ServiceOptions{})
	subscriptions := make(chan struct{}, 2)
	sub := newMWISubscriber(t, p, service, mwi.SubscriberOptions{
		OnNotify: func(_ *event.Subscriber, _ event.NotifyEvent) event.NotifyResponse {
			subscriptions <- struct{}{}
			return event.NotifyResponse{}
		},
	})
	offered := make(chan receivedBody, 2)
	if _, err := p.endpoint.RegisterModule(sipforge.Module{
		Name:     "mwi-application-fallback",
		Priority: 100,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if string(in.Message().Method().Token()) != "NOTIFY" {
				return false
			}
			message, err := in.Message().Clone()
			if err != nil {
				t.Error(err)
				return false
			}
			offered <- readBody(message)
			return true
		},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tagged := range []bool{false, true} {
		to := fmt.Sprintf("<sip:subscriber@%s>", p.transport.LocalAddr())
		seq := 1
		if tagged {
			to += ";tag=absent-usage"
			seq++
		}
		p.write(t, fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-mwi-unsolicited-%d;rport\r\nMax-Forwards: 70\r\n"+
			"From: <sip:mailbox@%s>;tag=outside\r\nTo: %s\r\nCall-ID: unsolicited@example.test\r\nCSeq: %d NOTIFY\r\n"+
			"Event: message-summary\r\nSubscription-State: active;expires=60\r\nContact: <sip:mailbox@%s>\r\n"+
			"Content-Type: %s\r\nContent-Length: %d\r\n\r\n%s",
			p.transport.LocalAddr(), p.address(), seq, p.address(), to, seq, p.address(), summaryMedia, len(waitingGroup), waitingGroup))
		if !tagged {
			if body := awaitValue(t, offered); body != (receivedBody{true, summaryMedia, 0, waitingGroup}) {
				t.Fatalf("unsolicited body = %+v", body)
			}
			p.expectQuiet(t)
		} else {
			p.final(t, 481, "2 NOTIFY")
		}
	}
	if len(sub.Branches()) != 0 || sub.Info().State != event.Null {
		t.Fatalf("unsolicited traffic changed package usage %+v", sub.Info())
	}
	select {
	case <-subscriptions:
		t.Fatal("unsolicited traffic reached subscription callback")
	case unexpected := <-offered:
		t.Fatalf("tagged unmatched request fell through: %+v", unexpected)
	default:
	}
}

func TestMWIPresenceAndDialogHaveIndependentForkPolicies(t *testing.T) {
	for _, kind := range []string{"presence", "dialog", "message-summary"} {
		t.Run(kind, func(t *testing.T) {
			p := newMWIPeer(t)
			service := eventService(t, p, event.ServiceOptions{})
			d := clientDialog(t, p)
			var sub subscribingUsage
			var err error
			states := make(chan event.StateEvent, 8)
			var media, a, b string
			switch kind {
			case "presence":
				if err := presence.Register(service, presence.PackageOptions{}); err != nil {
					t.Fatal(err)
				}
				presenceSub, subErr := presence.NewSubscriber(service, d, presence.SubscriberOptions{
					OnState: func(_ *presence.Subscriber, ev event.StateEvent) { states <- ev },
				})
				sub, err = presenceSub, subErr
				if subErr == nil {
					t.Cleanup(presenceSub.Close)
				}
				media = "application/pidf+xml"
				a = `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="sip:mailbox@example.test"><tuple id="a"><status><basic>open</basic></status></tuple></presence>`
				b = strings.Replace(a, `id="a"`, `id="b"`, 1)
			case "dialog":
				if err := dialogevent.Register(service, dialogevent.PackageOptions{}); err != nil {
					t.Fatal(err)
				}
				dialogSub, subErr := dialogevent.NewSubscriber(service, d, dialogevent.SubscriberOptions{
					OnState: func(_ *dialogevent.Subscriber, ev event.StateEvent) { states <- ev },
				})
				sub, err = dialogSub, subErr
				if subErr == nil {
					t.Cleanup(dialogSub.Close)
				}
				media = "application/dialog-info+xml"
				a = `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:mailbox@example.test" state="full" version="9"><dialog id="a"><state>early</state></dialog></dialog-info>`
				b = strings.Replace(strings.Replace(a, `id="a"`, `id="b"`, 1), `version="9"`, `version="1"`, 1)
			case "message-summary":
				mwiSub, subErr := mwi.NewSubscriber(service, d, mwi.SubscriberOptions{
					OnState: func(_ *event.Subscriber, ev event.StateEvent) { states <- ev },
				})
				sub, err = mwiSub, subErr
				if subErr == nil {
					t.Cleanup(mwiSub.Close)
				}
				media, a, b = summaryMedia, waitingGroup, waitingEmpty
			}
			if err != nil {
				t.Fatal(err)
			}
			initial := sendSubscribe(t, p, sub, event.SubscribeOptions{HasExpires: true, Expires: 60})
			identity := headerValue(t, initial, sip.HeaderEvent)
			replySubscribe(t, p, initial, "A", 60)
			awaitState(t, states, event.Accepted)
			writeNotify(t, p, initial, 1, "A", identity, "active;expires=60", media, a)
			p.final(t, 200, "1 NOTIFY")
			first := awaitState(t, states, event.Active)
			writeNotify(t, p, initial, 1, "B", identity, "active;expires=50", media, b)
			if kind == "presence" {
				p.final(t, 481, "1 NOTIFY")
				if sub.Info().Dialog.RemoteTag != "A" || first.Dialog.RemoteTag != "A" {
					t.Fatal("presence selected another branch")
				}
				return
			}
			p.final(t, 200, "1 NOTIFY")
			second := awaitState(t, states, event.Active)
			branches := sub.(interface{ Branches() []event.SubscriberInfo }).Branches()
			if len(branches) != 2 || first.Dialog.RemoteTag != "A" || second.Dialog.RemoteTag != "B" ||
				branches[0].Dialog.RemoteTag != "A" || branches[1].Dialog.RemoteTag != "B" ||
				!branches[0].Deadline.After(branches[1].Deadline) {
				t.Fatalf("fork states = %+v then %+v, branches %+v", first, second, branches)
			}
			if dialogSub, ok := sub.(*dialogevent.Subscriber); ok {
				if dialogSub.DocumentFor(first.Dialog).Version() != 9 || dialogSub.DocumentFor(second.Dialog).Version() != 1 {
					t.Fatal("dialog-info versions leaked across branches")
				}
			}
		})
	}
}
