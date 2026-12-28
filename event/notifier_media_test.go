package event_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierMediaCommitsAcceptedRefreshAndBuildsConfirmation(t *testing.T) {
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	json := sip.MediaType{Type: []byte("application"), Subtype: []byte("json")}
	type content struct {
		format, local    string
		state, requested event.State
	}
	prepared := make(chan content, 4)
	var usage atomic.Pointer[event.Notifier]
	f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "Accept: text/plain, application/json\r\n", event.NotifierOptions{
		SelectNotifyMedia: func(rows []sip.Header) sip.MediaType {
			if notifier := usage.Load(); notifier != nil {
				notifier.Info()
			}
			value := string(rows[0].Value())
			rows[0] = sip.Header{}
			switch {
			case strings.Contains(value, "text/plain"):
				return plain
			case strings.Contains(value, "application/json"):
				return json
			default:
				return sip.MediaType{}
			}
		},
		BuildNotifyBody: func(info event.NotifyContent) (*sip.Body, error) {
			usage.Load().Info()
			format := string(info.Format.Type) + "/" + string(info.Format.Subtype)
			prepared <- content{format: format, local: string(info.Local.Value()), state: info.State, requested: info.RequestedState}
			if len(info.Format.Type) == 0 {
				return nil, nil
			}
			body, err := sip.NewBody(info.Format, []byte("current state"))
			info.Format.Type[0] = 'z'
			return body, err
		},
	})
	usage.Store(f.notifier)
	plain.Type[0] = 'z'
	accepted := f.accept(t, 90)
	to := eventValue(t, accepted, sip.HeaderTo)
	local := string(f.dialog.Info().Local.Value())
	requireBody := func(message *sip.Message, format sip.MediaType, want content) {
		t.Helper()
		body := message.Body()
		if body == nil || !body.MediaType().Match(format, sip.MediaAllParameters) || string(body.Bytes()) != "current state" {
			t.Fatalf("NOTIFY body = %+v, want %s/%s", body, format.Type, format.Subtype)
		}
		want.local = local
		if got := waitEventValue(t, prepared); got != want {
			t.Fatalf("NOTIFY content = %+v, want %+v", got, want)
		}
	}
	initialNotify := f.submit(t, event.NotifyOptions{State: event.Active})
	requireBody(initialNotify, sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, content{format: "text/plain", state: event.Active, requested: event.Active})
	f.state(t, event.Active)
	f.replyNotify(t, initialNotify, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	stale, err := f.notifier.PrepareNotify(event.NotifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Release()
	requireBody(stale.Message(), sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, content{format: "text/plain", state: event.Active, requested: event.Null})

	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "50", "Accept: application/json\r\n"))
	f.expectResponse(t, 200, 34)
	confirmed := f.expectNotify(t)
	requireBody(confirmed, json, content{format: "application/json", state: event.Active, requested: event.Null})
	f.state(t, event.Active)
	f.replyNotify(t, confirmed, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	if err := f.notifier.SendNotify(t.Context(), stale, f.sendOptions()); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("submitting a previously prepared representation returned %v", err)
	}

	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(35, to, notifierEventIdentity, "50", "Accept: image/png\r\n"))
	f.expectResponse(t, 406, 35)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 406)
	requireQuietSubscribePeer(t, f.peer)
	repeated, err := f.notifier.PrepareNotify(event.NotifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requireBody(repeated.Message(), json, content{format: "application/json", state: event.Active, requested: event.Null})
	repeated.Release()

	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(36, to, notifierEventIdentity, "50", "Accept: invalid\r\nAccept: application/json\r\n"))
	f.expectResponse(t, 406, 36)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 406)
	requireQuietSubscribePeer(t, f.peer)

	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(37, to, notifierEventIdentity, "0", "Accept: invalid\r\n"))
	final := f.expectResponse(t, 200, 37)
	requireSubscribeExpiry(t, final, 0)
	terminal := f.expectNotify(t)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if terminal.Body() != nil {
		t.Fatal("terminal NOTIFY on incompatible removal contains a body")
	}
	if want, got := (content{format: "/", local: local, state: event.Terminated, requested: event.Terminated}), waitEventValue(t, prepared); got != want {
		t.Fatalf("terminal NOTIFY content = %+v, want %+v", got, want)
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, terminal, 200)
}

func TestNotifierSelectedMediaGuardsContentAfterTransmitHooks(t *testing.T) {
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	json := sip.MediaType{Type: []byte("application"), Subtype: []byte("json")}
	wrongBody, err := sip.NewBody(json, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "Accept: text/plain, application/json\r\n", event.NotifierOptions{
		SelectNotifyMedia: func([]sip.Header) sip.MediaType { return plain },
		BuildNotifyBody: func(info event.NotifyContent) (*sip.Body, error) {
			return sip.NewBody(info.Format, []byte("current state"))
		},
	})
	if out, err := f.notifier.PrepareNotify(event.NotifyOptions{Body: wrongBody}); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		out.Release()
		t.Fatalf("preparing with an unselected media type returned %v", err)
	}
	module, err := f.endpoint.RegisterModule(sipforge.Module{Name: "replace-selected-notifier-type", TransmitRequest: func(out *sipforge.SendContext) error {
		return out.Message().SetBody(wrongBody)
	}})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.notifier.PrepareNotify(event.NotifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(t.Context(), draft, f.sendOptions()); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("transmitting unselected media returned %v", err)
	}
	draft.Release()
	requireQuietSubscribePeer(t, f.peer)
	if err := f.endpoint.RemoveModule(module); err != nil {
		t.Fatal(err)
	}
	f.establish(t, event.Active)
}

func TestNotifierManualRefreshSkipsAutomaticConfirmation(t *testing.T) {
	calls := make(chan uint32, 1)
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		ManualRefreshConfirmation: true,
		OnRefresh: func(n *event.Notifier, refresh event.RefreshEvent) event.SubscribeResponse {
			calls <- n.Info().Expires
			return event.SubscribeResponse{}
		},
	})
	accepted := f.establish(t, event.Active)
	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "40", ""))
	final := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, final, 40)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 200)
	if prior := waitEventValue(t, calls); prior != 90 || f.notifier.Info().Expires != 40 {
		t.Fatalf("manual confirmation lease change: previous=%d current=%d", prior, f.notifier.Info().Expires)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierMediaBuildsAutomaticTimeoutBody(t *testing.T) {
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "0", event.NotifierOptions{
		SelectNotifyMedia: func([]sip.Header) sip.MediaType { return plain },
		BuildNotifyBody: func(info event.NotifyContent) (*sip.Body, error) {
			return sip.NewBody(info.Format, []byte(info.State.String()+"/"+info.RequestedState.String()))
		},
	})
	f.accept(t, 0)
	terminal := f.expectNotify(t)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if body := terminal.Body(); body == nil || !body.MediaType().Match(plain, sip.MediaAllParameters) || string(body.Bytes()) != "TERMINATED/TERMINATED" {
		t.Fatalf("automatic timeout body = %+v", body)
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, terminal, 200)
}

func TestNotifierAcceptanceCancelsEncodedOldContentDuringManualRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, expires, offered string
	}{
		{name: "changed format", expires: "50", offered: "application/json"},
		{name: "shorter grant", expires: "50", offered: "text/plain"},
		{name: "accepted removal", expires: "0", offered: "text/plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkNotifierManualRefreshStopsOldWrite(t, tc.expires, tc.offered)
		})
	}
}

func TestNotifierMediaBuildTimeDoesNotInvalidateCurrentGrant(t *testing.T) {
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	entered, proceed := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(proceed) })
	defer unblock()
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		SelectNotifyMedia: func([]sip.Header) sip.MediaType { return plain },
		BuildNotifyBody: func(info event.NotifyContent) (*sip.Body, error) {
			if info.RequestedState == event.Null {
				close(entered)
				<-proceed
			}
			return sip.NewBody(info.Format, []byte("current"))
		},
	})
	accepted := f.establish(t, event.Active)
	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, "50", "Accept: text/plain\r\n"))
	f.expectResponse(t, 200, 34)
	waitEventValue(t, entered)
	// Hold the provider across a full second of the same accepted lease.
	waitEventValue(t, time.After(1100*time.Millisecond))
	unblock()
	confirmation := f.expectNotify(t)
	state := requireNotifierStateField(t, confirmation, "active", "", true)
	if state.Expires >= 49 || state.Expires == 0 {
		t.Fatalf("confirmation Expires = %d after delayed body construction", state.Expires)
	}
	f.state(t, event.Active)
	f.replyNotify(t, confirmation, 200)
}

func TestNotifierCurrentAndStaleNonterminalDuringTerminalOnlyLease(t *testing.T) {
	t.Run("explicit initial zero", func(t *testing.T) {
		f := newNotifierFixture(t, sipforge.TransactionTimers{}, "0", event.NotifierOptions{})
		out, err := f.notifier.PrepareNotify(event.NotifyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer out.Release()
		requireNotifierStateField(t, out.Message(), "terminated", "timeout", false)
		state, err := sip.NewSubscriptionStateHeader(sip.SubscriptionStateValue{State: []byte("active"), HasExpires: true, Expires: 0})
		if err != nil {
			t.Fatal(err)
		}
		index, _, _ := out.Message().FindHeaderByType(sip.HeaderSubscriptionState, 0)
		if err := out.Message().ReplaceHeader(index, state); err != nil {
			t.Fatal(err)
		}
		if err := f.notifier.SendNotify(t.Context(), out, f.sendOptions()); !errors.Is(err, sipforge.ErrDialogState) {
			t.Fatalf("initial zero-expiry nonterminal NOTIFY returned %v", err)
		}
	})
	t.Run("delegated timeout", func(t *testing.T) {
		called := make(chan struct{}, 1)
		f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{OnTimeout: func(*event.Notifier) { called <- struct{}{} }})
		f.establish(t, event.Active)
		stale, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
		if err != nil {
			t.Fatal(err)
		}
		defer stale.Release()
		if err := f.notifier.SetTimeout(time.Millisecond); err != nil {
			t.Fatal(err)
		}
		waitEventValue(t, called)
		if err := f.notifier.SendNotify(t.Context(), stale, f.sendOptions()); !errors.Is(err, sipforge.ErrDialogState) {
			t.Fatalf("nonterminal NOTIFY after delegated timeout returned %v", err)
		}
		out, err := f.notifier.PrepareNotify(event.NotifyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer out.Release()
		requireNotifierStateField(t, out.Message(), "terminated", "timeout", false)
	})
}

func checkNotifierManualRefreshStopsOldWrite(t *testing.T, expires, offered string) {
	t.Helper()
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	json := sip.MediaType{Type: []byte("application"), Subtype: []byte("json")}
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		SelectNotifyMedia: func(rows []sip.Header) sip.MediaType {
			if string(rows[0].Value()) == "application/json" {
				return json
			}
			return plain
		},
		OnRefresh:                 func(*event.Notifier, event.RefreshEvent) event.SubscribeResponse { return event.SubscribeResponse{} },
		ManualRefreshConfirmation: true,
	})
	accepted := f.establish(t, event.Active)
	unblock, sent := startNotifierBlockedSend(t, f, plain)
	to := eventValue(t, accepted, sip.HeaderTo)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.subscribeWire(34, to, notifierEventIdentity, expires, "Accept: "+offered+"\r\n"))
	f.expectResponse(t, 200, 34)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 200)
	unblock()
	if err := waitEventValue(t, sent); !errors.Is(err, context.Canceled) {
		t.Fatalf("old representation completed with %v", err)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierInitialShortGrantCancelsEncodedEarlyNotify(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	plain := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	unblock, sent := startNotifierBlockedSend(t, f, plain)
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{HasExpires: true, Expires: 40}); err != nil {
		t.Fatal(err)
	}
	requireSubscribeExpiry(t, f.expectResponse(t, 200, 33), 40)
	f.initialFinal(t, 200)
	unblock()
	if err := waitEventValue(t, sent); !errors.Is(err, context.Canceled) {
		t.Fatalf("old initial notification completed with %v", err)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func startNotifierBlockedSend(t *testing.T, f *notifierFixture, media sip.MediaType) (func(), <-chan error) {
	t.Helper()
	entered, proceed := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(unblock)
	body, err := sip.NewApplicationBody(media, sip.ApplicationBody{
		Write: func(dst []byte) (int, error) {
			close(entered)
			<-proceed
			return copy(dst, "old"), nil
		},
		MaxBytes: 3, HasMaxBytes: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.notifier.PrepareNotify(event.NotifyOptions{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		err := f.notifier.SendNotify(t.Context(), out, f.sendOptions())
		if err != nil {
			out.Release()
		}
		sent <- err
	}()
	waitEventValue(t, entered)
	return unblock, sent
}
