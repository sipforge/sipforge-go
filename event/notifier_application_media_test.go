package event_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierApplicationMediaDefersDraftCheckAndGuardsWire(t *testing.T) {
	selected := sip.MediaType{Type: []byte("application"), Subtype: []byte("json")}
	alternate := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	plain, err := sip.NewBody(alternate, []byte("application content"))
	if err != nil {
		t.Fatal(err)
	}
	invalid, err := sip.NewBody(sip.MediaType{Type: []byte("image"), Subtype: []byte("png")}, []byte("out of offer"))
	if err != nil {
		t.Fatal(err)
	}
	wildcard, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("*")}, []byte("no concrete type"))
	if err != nil {
		t.Fatal(err)
	}
	f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "Accept: text/plain, application/*\r\n", event.NotifierOptions{
		SelectNotifyMedia:      func([]sip.Header) sip.MediaType { return selected },
		ApplicationNotifyMedia: true,
		BuildNotifyBody:        func(event.NotifyContent) (*sip.Body, error) { return plain, nil },
	})
	accepted := f.accept(t, 90)
	draft, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active, Body: invalid})
	if err != nil {
		t.Fatal(err)
	}
	if got := draft.Message().Body(); got == nil || string(got.Bytes()) != "out of offer" {
		t.Fatalf("edited draft body = %v", got)
	}
	if err := f.notifier.SendNotify(t.Context(), draft, f.sendOptions()); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("send of unoffered media = %v", err)
	}
	draft.Release()

	for _, replacement := range []*sip.Body{invalid, wildcard} {
		module, err := f.endpoint.RegisterModule(sipforge.Module{Name: "replace-application-notify-content", TransmitRequest: func(out *sipforge.SendContext) error {
			return out.Message().SetBody(replacement)
		}})
		if err != nil {
			t.Fatal(err)
		}
		draft, err = f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active, Body: plain})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.notifier.SendNotify(t.Context(), draft, f.sendOptions()); !errors.Is(err, sipforge.ErrInvalidTransaction) {
			t.Fatalf("send of media replaced by a hook %v = %v", replacement.MediaType(), err)
		}
		draft.Release()
		if err := f.endpoint.RemoveModule(module); err != nil {
			t.Fatal(err)
		}
	}
	requireQuietSubscribePeer(t, f.peer)

	notify := f.submit(t, event.NotifyOptions{State: event.Active, Body: plain})
	if got := notify.Body(); got == nil || !got.MediaType().Match(alternate, sip.MediaAllParameters) {
		t.Fatalf("wire omitted alternate offered media: %v", got)
	}
	f.state(t, event.Active)
	f.replyNotify(t, notify, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)

	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "0", "Accept: application/json\r\n"))
	f.expectResponse(t, 200, 34)
	terminal := f.expectNotify(t)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if terminal.Body() != nil {
		t.Fatal("terminal confirmation used content outside the accepted removal offer")
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, terminal, 200)
}

func TestNotifierApplicationMediaManualRemovalOmitsIneligibleInheritedBody(t *testing.T) {
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	body, err := sip.NewBody(plain, []byte("remembered"))
	if err != nil {
		t.Fatal(err)
	}
	staged := make(chan error, 1)
	fixture := make(chan *notifierFixture, 1)
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		SelectNotifyMedia:         func([]sip.Header) sip.MediaType { return plain },
		ApplicationNotifyMedia:    true,
		ManualRefreshConfirmation: true,
		BuildNotifyBody:           func(event.NotifyContent) (*sip.Body, error) { return body, nil },
		OnRefresh: func(n *event.Notifier, refresh event.RefreshEvent) event.SubscribeResponse {
			peer := <-fixture
			draft, err := n.PrepareNotify(event.NotifyOptions{State: refresh.State, Reason: "timeout"})
			if err == nil {
				err = n.SendNotify(t.Context(), draft, peer.sendOptions())
				if err != nil {
					draft.Release()
				}
			}
			staged <- err
			return event.SubscribeResponse{}
		},
	})
	fixture <- f
	accepted := f.establish(t, event.Active)
	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "0", "Accept: image/png\r\n"))
	if err := waitEventValue(t, staged); err != nil {
		t.Fatalf("stage incompatible removal confirmation: %v", err)
	}
	f.expectResponse(t, 200, 34)
	terminal := f.expectNotify(t)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if terminal.Body() != nil {
		t.Fatal("manual terminal confirmation retained unoffered media")
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, terminal, 200)
}

func TestNotifierApplicationMediaRemovalPreservesOfferedAlternative(t *testing.T) {
	summary := sip.MediaType{Type: []byte("application"), Subtype: []byte("simple-message-summary")}
	alternate := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	body, err := sip.NewBody(alternate, []byte("remembered alternative"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"automatic", "application callback"} {
		t.Run(name, func(t *testing.T) {
			staged := make(chan error, 1)
			fixture := make(chan *notifierFixture, 1)
			options := event.NotifierOptions{
				SelectNotifyMedia:      func([]sip.Header) sip.MediaType { return summary },
				ApplicationNotifyMedia: true,
				BuildNotifyBody:        func(event.NotifyContent) (*sip.Body, error) { return body, nil },
			}
			if name == "application callback" {
				options.ManualRefreshConfirmation = true
				options.OnRefresh = func(n *event.Notifier, refresh event.RefreshEvent) event.SubscribeResponse {
					peer := <-fixture
					draft, err := n.PrepareNotify(event.NotifyOptions{State: refresh.State, Reason: "timeout", Body: body})
					if err == nil {
						err = n.SendNotify(t.Context(), draft, peer.sendOptions())
						if err != nil {
							draft.Release()
						}
					}
					staged <- err
					return event.SubscribeResponse{}
				}
			}
			f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "Accept: application/simple-message-summary, text/plain\r\n", options)
			fixture <- f
			accepted := f.establish(t, event.Active)
			to := eventValue(t, accepted, sip.HeaderTo)
			subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "0", "Accept: text/plain\r\n"))
			if name == "application callback" {
				if err := waitEventValue(t, staged); err != nil {
					t.Fatalf("stage offered alternative confirmation: %v", err)
				}
			}
			f.expectResponse(t, 200, 34)
			terminal := f.expectNotify(t)
			requireNotifierStateField(t, terminal, "terminated", "timeout", false)
			if got := terminal.Body(); got == nil || !got.MediaType().Match(alternate, sip.MediaAllParameters) ||
				string(got.Bytes()) != "remembered alternative" {
				t.Fatalf("terminal confirmation lost an offered alternative: %v", got)
			}
			f.state(t, event.Terminated)
			f.replyNotify(t, terminal, 200)
		})
	}
}
