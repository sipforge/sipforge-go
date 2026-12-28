package presence_test

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

func TestPresenceInitialFailureDiscardsBlockedEarlyCandidate(t *testing.T) {
	p := newPresenceWirePeer(t)
	service := p.service(t, event.ServiceOptions{}, presence.PackageOptions{})
	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	sub := newPresenceClientOnPeer(t, p, service, presence.SubscriberOptions{
		OnNotify: func(*presence.Subscriber, presence.NotifyEvent) event.NotifyResponse {
			close(entered)
			<-resume
			return event.NotifyResponse{StatusCode: 200}
		},
	})
	draft, err := sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	initial := p.expectRequest(t, "SUBSCRIBE")
	notifyTransport, err := p.endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(notifyTransport.Release)
	notifyPeer := *p
	notifyPeer.transport = notifyTransport
	f := presenceClientFixture{peer: &notifyPeer, sub: sub, initial: initial}
	f.notify(t, 1, "active;expires=300", presence.PIDFMediaType, presencePIDFWire("unaccepted"))
	select {
	case <-entered:
	case <-time.After(presencePeerWait):
		t.Fatal("early candidate did not reach OnNotify")
	}
	p.reply(t, initial, 403, presenceHeader(t, initial, sip.HeaderTo)+";tag=notifier", "")
	eventuallyPresence(t, func() bool { return sub.Info().State == event.Terminated })
	unblock()
	f.response(t, 1, 481)
	requirePresenceObservation(t, observePresence(sub.Info().State, sub.Status()), event.Terminated, false)
}

func TestPresenceRequestPreferenceSurvivesFirstBranchEstablishment(t *testing.T) {
	f := startPresenceClient(t, presence.SubscriberOptions{}, 25, 1)
	draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{HasExpires: true, Expires: 40})
	if err != nil {
		t.Fatal(err)
	}
	draft.Release()
	f.notify(t, 1, "active;expires=1", presence.PIDFMediaType, presencePIDFWire("live"))
	f.response(t, 1, 200)
	next := f.peer.expectRequest(t, "SUBSCRIBE")
	if got := presenceHeader(t, next, sip.HeaderExpires); got != "40" {
		t.Fatalf("first in-dialog renewal Expires = %q, want 40", got)
	}
}

type presenceStopContext struct {
	context.Context
	done <-chan struct{}
	stop func() bool
}

func (c presenceStopContext) Done() <-chan struct{} { return c.done }

func (c presenceStopContext) AfterFunc(func()) func() bool { return c.stop }

func TestPresenceSubscriberCloseAllowsCallerContextStopToInspectUsage(t *testing.T) {
	p := newPresenceWirePeer(t)
	service := p.service(t, event.ServiceOptions{}, presence.PackageOptions{})
	sub := newPresenceClientOnPeer(t, p, service, presence.SubscriberOptions{})
	draft, err := sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	stopFinished := make(chan bool, 1)
	ctx := presenceStopContext{Context: t.Context(), done: make(chan struct{}), stop: func() bool {
		inspected := make(chan struct{})
		go func() {
			sub.Info()
			close(inspected)
		}()
		select {
		case <-inspected:
			stopFinished <- true
		case <-time.After(150 * time.Millisecond):
			stopFinished <- false
		}
		return true
	}}
	if err := sub.SendSubscribe(ctx, draft, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	p.expectRequest(t, "SUBSCRIBE")
	sub.Close()
	select {
	case ok := <-stopFinished:
		if !ok {
			t.Fatal("subscriber held its lock while stopping the caller's context")
		}
	case <-time.After(presencePeerWait):
		t.Fatal("caller context was not detached")
	}
}

func TestPresenceSubscriberKeepsCommittedZeroCSeqSnapshot(t *testing.T) {
	written := make(chan struct{}, 2)
	f := startPresenceClient(t, presence.SubscriberOptions{
		OnTransaction: func(_ *presence.Subscriber, _ *sipforge.Transaction, current sipforge.TransactionEvent) {
			if current.Kind == sipforge.TransactionTransmit && current.StatusCode == 200 {
				written <- struct{}{}
			}
		},
	}, 600, 300)
	identity := presenceHeader(t, f.initial, sip.HeaderEvent)
	for _, id := range []string{"original", "same-sequence"} {
		f.notifyWithBranch(t, 0, id, identity, "active;expires=300", presence.PIDFMediaType, presencePIDFWire(id))
		f.response(t, 0, 200)
		select {
		case <-written:
		case <-time.After(presencePeerWait):
			t.Fatal("local success response was never observed")
		}
		requirePresenceObservation(t, observePresence(f.sub.Info().State, f.sub.Status()), event.Active, true, "original")
	}
}

func TestPresenceSubscriberGuardsPackageOfferThroughTransmitHooks(t *testing.T) {
	xpidf, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte(presence.XPIDFMediaType))
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []bool{false, true} {
		name := "application edit"
		if hook {
			name = "transmit hook"
		}
		t.Run(name, func(t *testing.T) {
			p := newPresenceWirePeer(t)
			service := p.service(t, event.ServiceOptions{}, presence.PackageOptions{})
			failures := make(chan error, 1)
			sub := newPresenceClientOnPeer(t, p, service, presence.SubscriberOptions{
				OnState: func(_ *presence.Subscriber, current event.StateEvent) {
					if current.Err != nil {
						failures <- current.Err
					}
				},
			})
			replaceOffer := func(out *sipforge.SendContext) error {
				index, _, ok := out.Message().FindHeaderByType(sip.HeaderAccept, 0)
				if !ok {
					return errors.New("prepared SUBSCRIBE lacks Accept")
				}
				return out.Message().ReplaceHeader(index, xpidf)
			}
			if hook {
				if _, err := p.endpoint.RegisterModule(sipforge.Module{
					Name: "replace-presence-offer", TransmitRequest: replaceOffer,
				}); err != nil {
					t.Fatal(err)
				}
			}
			draft, err := sub.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !hook {
				if err := replaceOffer(draft); err != nil {
					t.Fatal(err)
				}
			}
			err = sub.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: p.transport, Peer: p.address()})
			if err != nil {
				if draft.Message() == nil || !errors.Is(err, sipforge.ErrInvalidTransaction) {
					t.Fatalf("rejected offer = %v, caller draft live=%t", err, draft.Message() != nil)
				}
				draft.Release()
			} else {
				if !hook || draft.Message() != nil {
					t.Fatalf("invalid draft reached native admission, hook=%t live=%t", hook, draft.Message() != nil)
				}
				select {
				case failure := <-failures:
					if !errors.Is(failure, sipforge.ErrInvalidTransaction) {
						t.Fatalf("transmit offer veto = %v", failure)
					}
				case <-time.After(presencePeerWait):
					t.Fatal("accepted send did not report its local offer veto")
				}
			}
			p.expectQuiet(t)
		})
	}
}
