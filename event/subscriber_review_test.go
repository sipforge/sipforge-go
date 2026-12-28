package event_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSubscriberRefreshPreservesEarliestOfMultipleNotifications(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{RefreshLead: 25 * time.Millisecond})
	req := f.establish(t, 90, "active;expires=60")
	refresh := f.send(t, event.SubscribeOptions{Expires: 35, HasExpires: true})
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "pending;expires=2"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.state(t, event.Pending)
	earliest := f.sub.Info().Deadline
	f.notify(t, req, "same", 3, f.earlyFields(t, req, "active;expires=30"), "")
	f.readFinal(t, 200, "3 NOTIFY")
	f.state(t, event.Active)
	if got := f.sub.Info().Deadline; earliest.IsZero() || !got.Equal(earliest) {
		t.Fatalf("later NOTIFY replaced the earlier lease: got=%v want=%v", got, earliest)
	}
	f.respond(t, refresh, 200, "same", "Expires: 25\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	if got := f.sub.Info(); got.Expires != 25 || !got.Deadline.Equal(earliest) {
		t.Fatalf("refresh response lost grant or shorter effective lease: got=%+v want deadline=%v grant=25", got, earliest)
	}
}

func TestSubscriberInitialFetchUsesTimerN(t *testing.T) {
	t.Parallel()
	const t1 = 20 * time.Millisecond
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{FinalWait: 50 * time.Millisecond})
	start := time.Now()
	req := f.send(t, event.SubscribeOptions{HasExpires: true})
	requireSubscribeExpiry(t, req, 0)
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 0\r\n")
	f.state(t, event.Accepted)
	got := f.state(t, event.Terminated)
	if elapsed := time.Since(start); elapsed < 63*t1 || got.Reason != "timeout" {
		t.Fatalf("initial fetch ended after %v: %+v", elapsed, got)
	}
}

func TestSubscriberDoesNotConfirmRefreshWhileLocationIsPending(t *testing.T) {
	t.Parallel()
	const t1 = 20 * time.Millisecond
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
	req := f.establish(t, 90, "active;expires=60")
	location := make(chan func([]sipforge.LocationCandidate, error), 1)
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		location <- complete
	}); err != nil {
		t.Fatal(err)
	}
	draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.sub.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: f.transport}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	complete := waitEventValue(t, location)
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "pending;expires=50"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.state(t, event.Pending)
	start := time.Now()
	complete([]sipforge.LocationCandidate{{
		Address: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(), Transport: sipforge.TransportUDP,
	}}, nil)
	refresh := f.readMethod(t, "SUBSCRIBE")
	f.respond(t, refresh, 200, "same", "Expires: 90\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	got := f.state(t, event.Terminated)
	if elapsed := time.Since(start); elapsed < 63*t1 || got.Reason != "timeout" {
		t.Fatalf("refresh's Timer N ended after %v: %+v", elapsed, got)
	}
}

func TestSubscriberKeepsAdmittedBranchWhileNotifyResponseIsPending(t *testing.T) {
	t.Parallel()
	const t1 = 20 * time.Millisecond
	entered, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1},
		event.Package{Name: "example", DefaultExpires: 90, AllowForks: true}, event.SubscriberOptions{
			OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
				if incoming.Subscription.HasExpires {
					close(entered)
					<-unblock
				}
				return event.NotifyResponse{}
			},
		})
	req := f.send(t, event.SubscribeOptions{})
	sentAt := time.Now()
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 35\r\n")
	f.state(t, event.Accepted)
	f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=20"), "")
	waitEventValue(t, entered)

	// The package accepted delivery before Timer N and is still selecting its
	// response when the admission window for new branches closes.
	cutoff := time.NewTimer(time.Until(sentAt.Add(64*t1 + 100*time.Millisecond)))
	defer cutoff.Stop()
	<-cutoff.C
	if got := f.sub.Info().State; got != event.Accepted {
		t.Fatalf("Timer N changed state for an admitted notification: %v", got)
	}
	release()
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	branch, exists := f.sub.InfoFor(subscriptionKey(f, "same"))
	if !exists || branch.Expires != 35 || branch.Deadline.IsZero() {
		t.Fatalf("admitted branch lost its response grant: %+v exists=%t", branch, exists)
	}
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "active"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.notify(t, req, "new", 1, f.earlyFields(t, req, "active"), "")
	f.readFinal(t, 481, "1 NOTIFY")
}

func TestSubscriberRejectsDuplicateEventOnAdmittedDialog(t *testing.T) {
	for _, adopted := range []bool{false, true} {
		t.Run(fmt.Sprintf("adopted=%t", adopted), func(t *testing.T) {
			options := event.SubscriberOptions{OmitEventID: adopted}
			if !adopted {
				options.Event = sip.EventValue{Name: []byte("example"), ID: []byte("Shared")}
			}
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, options)
			req := f.establish(t, 90, "active;expires=60")
			if adopted {
				f.notify(t, req, "same", 2, "Event: example;id=Shared\r\nSubscription-State: active\r\n", "")
				f.readFinal(t, 200, "2 NOTIFY")
				f.notifyTransmitted(t, "same", 2)
			}
			key := subscriptionKey(f, "same")
			info, exists := f.sub.InfoFor(key)
			if !exists || string(info.Event.ID) != "Shared" {
				t.Fatalf("primary subscription did not own the identity: %+v exists=%t", info, exists)
			}
			dialog := f.endpoint.FindDialog(key)
			if dialog == nil {
				t.Fatal("admitted dialog not found")
			}
			defer dialog.Release()
			makeSubscriber := func(id string) *event.Subscriber {
				t.Helper()
				sub, err := f.service.NewSubscriber(dialog, event.SubscriberOptions{
					Event: sip.EventValue{Name: []byte("example"), ID: []byte(id)},
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(sub.Close)
				return sub
			}
			send := event.SubscribeSendOptions{Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort()}
			duplicate := makeSubscriber("Shared")
			draft, err := duplicate.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			err = duplicate.SendSubscribe(t.Context(), draft, send)
			if err == nil {
				t.Fatal("duplicate Event identity accepted for the same full dialog")
			}
			defer draft.Release()
			if !errors.Is(err, sipforge.ErrDialogState) || draft.Message() == nil || duplicate.Info().State != event.Null {
				t.Fatalf("duplicate rejection = %v, live draft=%t, state=%v", err, draft.Message() != nil, duplicate.Info().State)
			}
			requireQuietSubscribePeer(t, f.peer)
			f.notify(t, req, "same", 3, "Event: example;id=Shared\r\nSubscription-State: active\r\n", "")
			f.readFinal(t, 200, "3 NOTIFY")
			f.notifyTransmitted(t, "same", 3)

			distinct := makeSubscriber("Distinct")
			draft, err = distinct.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if err := distinct.SendSubscribe(t.Context(), draft, send); err != nil {
				draft.Release()
				t.Fatalf("distinct Event ID rejected on the same dialog: %v", err)
			}
			wire := f.readMethod(t, "SUBSCRIBE")
			if got := eventField(t, wire).ID; string(got) != "Distinct" {
				t.Fatalf("distinct subscription used Event ID %q", got)
			}
			f.respond(t, wire, 200, "same", "Expires: 60\r\n")
		})
	}
}

func TestSubscriberNotifyAcceptUsesMatchingMediaParameters(t *testing.T) {
	content := []byte("response with a media parameter")
	body, err := sip.NewBody(sip.MediaType{
		Type: []byte("text"), Subtype: []byte("plain"),
		Parameters: []sip.MediaParameter{{Name: []byte("format"), Value: []byte("flowed")}},
	}, content)
	if err != nil {
		t.Fatal(err)
	}
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{
			OnNotify: func(*event.Subscriber, event.NotifyEvent) event.NotifyResponse {
				return event.NotifyResponse{Body: body}
			},
		})
	req := f.establish(t, 90, "active;expires=60")
	for i, tc := range []struct {
		accept string
		want   string
	}{
		{accept: "text/plain;q=1, text/plain;format=flowed;q=0"},
		{accept: "text/plain;format=flowed;q=0, text/plain;q=1"},
		{accept: "text/plain;q=1, text/plain;format=flowed;q=0;hint=\"vendor;a,b\""},
		{accept: "text/plain;format=fixed;q=0, text/plain;q=1", want: string(content)},
		{accept: "text/plain;format=flowed;q=1;hint=vendor", want: string(content)},
		{accept: strings.Repeat("application/json,", 31) + "text/plain;q=1,text/plain;format=flowed;q=0"},
	} {
		seq := i + 2
		f.notify(t, req, "same", seq, f.earlyFields(t, req, "active")+"Accept: "+tc.accept+"\r\n", "")
		wire := f.readFinal(t, 200, fmt.Sprintf("%d NOTIFY", seq))
		message, err := sip.Parse(wire)
		if err != nil {
			t.Fatal(err)
		}
		var payload string
		if body := message.Body(); body != nil {
			payload = string(body.Bytes())
		}
		if payload != tc.want {
			t.Fatalf("Accept %q led to body %q, want %q", tc.accept, payload, tc.want)
		}
	}
}

func TestSubscriberOffersRenewalAfterLateRefreshConfirmation(t *testing.T) {
	const lead = 1500 * time.Millisecond
	type observation struct {
		at time.Time
		event.RenewalEvent
	}
	renewals := make(chan observation, 2)
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{
			RefreshLead: lead,
			OnRenew: func(_ *event.Subscriber, opportunity event.RenewalEvent) {
				renewals <- observation{time.Now(), opportunity}
			},
		})
	req := f.establish(t, 90, "active;expires=60")
	refresh := f.send(t, event.SubscribeOptions{Expires: 2, HasExpires: true})
	f.respond(t, refresh, 200, "same", "Expires: 2\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	grant := f.sub.Info()
	if grant.Expires != 2 || grant.Deadline.IsZero() {
		t.Fatalf("short refresh grant = %+v", grant)
	}

	// Let the renewal opportunity pass while the refresh still awaits its
	// confirming NOTIFY, leaving more than a second in the granted lease.
	opportunity := time.NewTimer(time.Until(grant.Deadline.Add(-lead + 150*time.Millisecond)))
	defer opportunity.Stop()
	select {
	case premature := <-renewals:
		t.Fatalf("renewal offered during an unconfirmed refresh: %+v", premature)
	case <-opportunity.C:
	}
	confirmedAt := time.Now()
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "active"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	beforeExpiry := time.NewTimer(time.Until(grant.Deadline))
	defer beforeExpiry.Stop()
	select {
	case due := <-renewals:
		if due.at.Before(confirmedAt) || !due.at.Before(grant.Deadline) || due.Dialog != grant.Dialog ||
			due.Expires != 2 || !due.Deadline.Equal(grant.Deadline) {
			t.Fatalf("renewal after confirmation = %+v, want grant %+v", due, grant)
		}
	case <-beforeExpiry.C:
		t.Fatal("confirmation did not resume the renewal before lease expiry")
	}
}

func TestSubscriberShutdownReleasesNotifyAwaitingDialogObserver(t *testing.T) {
	reports := make(chan sipforge.ReferenceReport, 1)
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{
			MaxEntries: 128,
			Report:     func(report sipforge.ReferenceReport) { reports <- report },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	shutdownStarted := false
	t.Cleanup(func() {
		if !shutdownStarted {
			if err := endpoint.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90})
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	releaseTransport := sync.OnceFunc(transport.Release)
	defer releaseTransport()
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	local := fmt.Sprintf("<sip:subscriber@%s>", transport.LocalAddr())
	remote := fmt.Sprintf("<sip:notifier@%s>", peer.LocalAddr())
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	releaseDialog := sync.OnceFunc(dialog.Release)
	defer releaseDialog()
	states := make(chan event.StateEvent, 8)
	notifies := make(chan struct{}, 2)
	subscriber, err := service.NewSubscriber(dialog, event.SubscriberOptions{
		Event:   sip.EventValue{Name: []byte("example")},
		OnState: func(_ *event.Subscriber, changed event.StateEvent) { states <- changed },
		OnNotify: func(*event.Subscriber, event.NotifyEvent) event.NotifyResponse {
			notifies <- struct{}{}
			return event.NotifyResponse{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	f := &liveSubscriberFixture{dialog: dialog, peer: peer, transport: transport, sub: subscriber, states: states}
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 90\r\n")
	f.state(t, event.Accepted)
	f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=60"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	waitEventValue(t, notifies)

	branch := endpoint.FindDialog(subscriptionKey(f, "same"))
	if branch == nil {
		t.Fatal("admitted dialog not found")
	}
	observing, unblocked := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(unblocked) })
	defer unblock()
	usage, err := branch.AddUsage(sipforge.DialogUsageOptions{
		ObserveRequest: func(*sipforge.Dialog, *sipforge.ReceiveContext) {
			close(observing)
			<-unblocked
		},
	})
	branch.Release()
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()

	// A pending location completes with ErrEndpointClosed as soon as shutdown
	// stops admission, independently of the observer still blocking ingress.
	closing := make(chan error, 1)
	if err := endpoint.SetLocationProvider(func(context.Context, sipforge.RouteTarget, func([]sipforge.LocationCandidate, error)) {}); err != nil {
		t.Fatal(err)
	}
	if err := endpoint.LocateSequence(t.Context(), sipforge.RouteTarget{Host: "127.0.0.1"},
		func(_ []sipforge.LocationCandidate, err error) { closing <- err }); err != nil {
		t.Fatal(err)
	}

	f.notify(t, req, "same", 2, f.earlyFields(t, req, "active"), "")
	waitEventValue(t, observing)
	usage.Release()
	releaseDialog()
	releaseTransport()
	shutdownStarted = true
	closed := make(chan error, 1)
	go func() { closed <- endpoint.Close() }()
	if err := waitEventValue(t, closing); !errors.Is(err, sipforge.ErrEndpointClosed) {
		t.Fatalf("shutdown admission signal = %v", err)
	}
	unblock()
	if err := waitEventValue(t, closed); err != nil {
		t.Fatal(err)
	}
	report := waitEventValue(t, reports)
	if len(report.References) != 0 || report.Omitted != 0 {
		t.Fatalf("shutdown retained references after NOTIFY observer finished: %+v", report)
	}
	select {
	case <-notifies:
		t.Fatal("NOTIFY reached the subscriber callback after shutdown began")
	default:
	}
}

func TestSubscriberDeclinesNotifyBeforeInitialNativeAdmission(t *testing.T) {
	received := make(chan struct{}, 1)
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{
			OnNotify: func(*event.Subscriber, event.NotifyEvent) event.NotifyResponse {
				received <- struct{}{}
				return event.NotifyResponse{}
			},
		})
	type observation struct {
		request *sip.Message
		err     error
	}
	type notifyTransaction struct {
		key sipforge.TransactionKey
		err error
	}
	gated, resume := make(chan observation, 1), make(chan struct{})
	receivedTransaction := make(chan notifyTransaction, 1)
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	veto := errors.New("temporarily veto initial SUBSCRIBE")
	var first atomic.Bool
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "hold-initial-subscribe-before-admission", Priority: -1,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			method := in.Message().Method()
			if string(method.Token()) == "NOTIFY" {
				key, err := in.TransactionKey(sipforge.TransactionServer, method)
				receivedTransaction <- notifyTransaction{key, err}
			}
			return false
		},
		TransmitRequest: func(out *sipforge.SendContext) error {
			if string(out.Message().Method().Token()) != "SUBSCRIBE" || first.Swap(true) {
				return nil
			}
			cloned, err := out.Message().Clone()
			gated <- observation{cloned, err}
			<-resume
			return veto
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	send := event.SubscribeSendOptions{Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort()}
	result := make(chan error, 1)
	go func() { result <- f.sub.SendSubscribe(t.Context(), draft, send) }()
	request := waitEventValue(t, gated)
	if request.err != nil {
		t.Fatal(request.err)
	}
	f.notify(t, request.request, "same", 1, f.earlyFields(t, request.request, "terminated;reason=rejected"), "")
	f.readFinal(t, 481, "1 NOTIFY")
	unblock()
	if err := waitEventValue(t, result); !errors.Is(err, veto) {
		t.Fatalf("initial SUBSCRIBE admission result = %v", err)
	}
	defer func() {
		if draft.Message() != nil {
			draft.Release()
		}
	}()
	if draft.Message() == nil || f.sub.Info().State != event.Null || len(f.sub.Branches()) != 0 {
		t.Fatalf("vetoed request changed ownership or usage: live draft=%t info=%+v branches=%+v",
			draft.Message() != nil, f.sub.Info(), f.sub.Branches())
	}
	select {
	case <-received:
		t.Fatal("terminal NOTIFY reached an unadmitted subscriber")
	case changed := <-f.states:
		t.Fatalf("unadmitted subscription emitted state change: %+v", changed)
	case e := <-f.events:
		t.Fatalf("unadmitted subscription reported a transaction: %+v", e)
	default:
	}
	notify := waitEventValue(t, receivedTransaction)
	if notify.err != nil {
		t.Fatal(notify.err)
	}
	waitForServerFinal(t, f.endpoint, notify.key, 481)
	if err := f.sub.SendSubscribe(t.Context(), draft, send); err != nil {
		t.Fatalf("retrying the vetoed draft: %v", err)
	}
	req := f.readMethod(t, "SUBSCRIBE")
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 90\r\n")
	f.state(t, event.Accepted)
}

func TestSubscriberEndsAfterFirstNotifyFailsPastTimerN(t *testing.T) {
	for _, transportVeto := range []bool{false, true} {
		t.Run(fmt.Sprintf("response veto=%t", transportVeto), func(t *testing.T) {
			t.Parallel()
			const t1 = 20 * time.Millisecond
			delivered, resume := make(chan struct{}, 1), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			defer unblock()
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1},
				event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{
					OnNotify: func(*event.Subscriber, event.NotifyEvent) event.NotifyResponse {
						delivered <- struct{}{}
						<-resume
						if transportVeto {
							return event.NotifyResponse{}
						}
						return event.NotifyResponse{StatusCode: 403}
					},
				})
			if transportVeto {
				_, err := f.endpoint.RegisterModule(sipforge.Module{Name: "veto-first-notify-final",
					TransmitResponse: func(out *sipforge.SendContext) error {
						if out.Message().StatusCode() == 200 {
							return errors.New("veto NOTIFY final response")
						}
						return nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			req := f.send(t, event.SubscribeOptions{})
			sentAt := time.Now()
			f.state(t, event.Sent)
			f.respond(t, req, 200, "same", "Expires: 90\r\n")
			f.state(t, event.Accepted)
			f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=60"), "")
			waitEventValue(t, delivered)
			cutoff := time.NewTimer(time.Until(sentAt.Add(64*t1 + 100*time.Millisecond)))
			defer cutoff.Stop()
			<-cutoff.C
			if got := f.sub.Info().State; got != event.Accepted {
				t.Fatalf("subscription changed while first NOTIFY was still in progress: %v", got)
			}
			unblock()
			if !transportVeto {
				f.readFinal(t, 403, "1 NOTIFY")
			}
			f.state(t, event.Terminated)
			if got := f.sub.Info(); got.State != event.Terminated || len(f.sub.Branches()) != 0 {
				t.Fatalf("failed NOTIFY established a persistent subscription: %+v", got)
			}
			f.notify(t, req, "same", 2, f.earlyFields(t, req, "active;expires=60"), "")
			f.readFinal(t, 481, "2 NOTIFY")
			select {
			case <-delivered:
				t.Fatal("ended subscription accepted another NOTIFY")
			case changed := <-f.states:
				t.Fatalf("failure reported multiple state transitions: %+v", changed)
			default:
			}
		})
	}
}

func TestSubscriberRetiresUnmatchedNotifyWhenFinalResponseIsVetoed(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
	type observation struct {
		key sipforge.TransactionKey
		err error
	}
	keys := make(chan observation, 2)
	vetoed := make(chan struct{})
	var first atomic.Bool
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "veto-unsupported-notify-final", Priority: -1,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			method := in.Message().Method()
			if string(method.Token()) == "NOTIFY" {
				key, err := in.TransactionKey(sipforge.TransactionServer, method)
				keys <- observation{key, err}
			}
			return false
		},
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 489 && !first.Swap(true) {
				close(vetoed)
				return errors.New("veto unsupported NOTIFY final response")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer draft.Release()
	wire := f.notify(t, draft.Message(), "unmatched", 1, "Event: unregistered\r\nSubscription-State: active\r\n", "")
	request := waitEventValue(t, keys)
	if request.err != nil {
		t.Fatal(request.err)
	}
	waitEventValue(t, vetoed)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for {
		tx := f.endpoint.FindTransaction(request.key)
		if tx == nil {
			break
		}
		tx.Release()
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("veto left the unmatched NOTIFY transaction registered")
		}
	}
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), wire)
	f.readFinal(t, 489, "1 NOTIFY")
}

func TestSubscriberNotifyOnlyForkPreservesInitialIntervalAfterRejectedRefresh(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90, AllowForks: true}, event.SubscriberOptions{})
	req := f.send(t, event.SubscribeOptions{})
	requireSubscribeExpiry(t, req, 90)
	f.state(t, event.Sent)
	f.respond(t, req, 200, "a", "Expires: 25\r\n")
	f.state(t, event.Accepted)
	f.notify(t, req, "b", 1, f.earlyFields(t, req, "active;expires=60"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	key := subscriptionKey(f, "b")
	original, exists := f.sub.InfoFor(key)
	if !exists || original.Expires != 90 || original.Deadline.IsZero() {
		t.Fatalf("NOTIFY-only fork has no initial interval or deadline: %+v exists=%t", original, exists)
	}
	refresh := f.send(t, event.SubscribeOptions{Dialog: key, Expires: 40, HasExpires: true})
	requireSubscribeExpiry(t, refresh, 40)
	f.respond(t, refresh, 500, "b", "")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 500)
	if got, exists := f.sub.InfoFor(key); !exists || got.State != event.Active || !got.Deadline.Equal(original.Deadline) {
		t.Fatalf("rejected refresh spent the existing lease: got=%+v original=%+v exists=%t", got, original, exists)
	}
	next, err := f.sub.PrepareSubscribe(event.SubscribeOptions{Dialog: key})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	requireSubscribeExpiry(t, next.Message(), 90)
}

func TestSubscriberRetiresForeignUnansweredNotifyAtTimerCapacity(t *testing.T) {
	const pendingTimers = 12
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		Limits:             sipforge.EndpointLimits{PendingTimers: pendingTimers},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90})
	peer, transport := newSubscribePeer(t, endpoint)
	local := fmt.Sprintf("<sip:subscriber@%s>", transport.LocalAddr())
	remote := fmt.Sprintf("<sip:notifier@%s>", peer.LocalAddr())
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dialog.Release()
	f := &liveSubscriberFixture{
		dialog: dialog, peer: peer, transport: transport,
		states: make(chan event.StateEvent, 8), events: make(chan subscriberTransactionObservation, 16),
	}
	f.sub, err = service.NewSubscriber(dialog, event.SubscriberOptions{
		Event:   sip.EventValue{Name: []byte("example")},
		OnState: func(_ *event.Subscriber, changed event.StateEvent) { f.states <- changed },
		OnTransaction: func(_ *event.Subscriber, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			f.events <- subscriberTransactionObservation{event: change, info: tx.Info()}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer f.sub.Close()
	req := f.establish(t, 90, "active;expires=60")
	branch := endpoint.FindDialog(subscriptionKey(f, "same"))
	if branch == nil {
		t.Fatal("admitted dialog not found")
	}
	defer branch.Release()
	f.sub.Close()

	method, err := sip.NewMethod([]byte("NOTIFY"))
	if err != nil {
		t.Fatal(err)
	}
	foreign := make(chan subscriberTransactionObservation, 8)
	usage, err := branch.AddUsage(sipforge.DialogUsageOptions{
		MethodToken: method,
		Receive:     func(*sipforge.Dialog, *sipforge.ReceiveContext) bool { return false },
		OnTransaction: func(_ *sipforge.Dialog, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			foreign <- subscriberTransactionObservation{event: change, info: tx.Info()}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()

	var fillers []func()
	defer func() {
		for _, cancel := range fillers {
			cancel()
		}
	}()
	for range pendingTimers + 1 {
		cancel, err := branch.After(time.Hour, func() {})
		if errors.Is(err, sipforge.ErrEndpointCapacity) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		fillers = append(fillers, cancel)
	}
	if len(fillers) == 0 || len(fillers) > pendingTimers {
		t.Fatalf("unexpected capacity while filling timer slots: %d", len(fillers))
	}
	last := len(fillers) - 1
	fillers[last]()
	fillers = fillers[:last]

	type routeLookup struct {
		ctx    context.Context
		target sipforge.RouteTarget
		timer  error
	}
	location := make(chan routeLookup, 2)
	if err := endpoint.SetLocationProvider(func(ctx context.Context, target sipforge.RouteTarget, _ func([]sipforge.LocationCandidate, error)) {
		cancel, err := branch.After(time.Hour, func() {})
		if cancel != nil {
			cancel()
		}
		location <- routeLookup{ctx, target, err}
	}); err != nil {
		t.Fatal(err)
	}

	// Without rport, the unsupported NOTIFY response goes through deferred
	// location. The native Trying timer takes the one available timer slot.
	wire := fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-foreign-at-capacity\r\nMax-Forwards: 70\r\nFrom: %s;tag=same\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 2 NOTIFY\r\nEvent: unregistered\r\nSubscription-State: active\r\nContent-Length: 0\r\n\r\n",
		transport.LocalAddr(), peer.LocalAddr(), remote, eventValue(t, req, sip.HeaderFrom), eventValue(t, req, sip.HeaderCallID))
	subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
	started := waitEventValue(t, foreign)
	if started.event.Kind != sipforge.TransactionReceive || started.event.State != sipforge.TransactionTrying {
		t.Fatalf("foreign NOTIFY transaction did not start: %+v", started)
	}
	lookup := waitEventValue(t, location)
	peerAddress := peer.LocalAddr().(*net.UDPAddr).AddrPort()
	if !errors.Is(lookup.timer, sipforge.ErrEndpointCapacity) ||
		lookup.target.Host != peerAddress.Addr().String() || lookup.target.Port != peerAddress.Port() {
		t.Fatalf("response lookup did not occur at timer capacity: target=%+v timer=%v", lookup.target, lookup.timer)
	}
	stopped := waitEventValue(t, foreign)
	if stopped.event.State != sipforge.TransactionTerminated || stopped.info.Key != started.info.Key {
		t.Fatalf("unexpected foreign transaction outcome: %+v", stopped)
	}
	if live := endpoint.FindTransaction(started.info.Key); live != nil {
		live.Release()
		t.Fatal("retired foreign transaction remained registered")
	}
	waitEventValue(t, lookup.ctx.Done())
	requireQuietSubscribePeer(t, peer)
}
