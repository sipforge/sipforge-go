package event_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierZeroGrantReplacesStagedActiveRefreshConfirmation(t *testing.T) {
	staged := make(chan error, 1)
	ctx := t.Context()
	var route event.NotifySendOptions
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(n *event.Notifier, request event.RefreshEvent) event.SubscribeResponse {
			out, err := n.PrepareNotify(event.NotifyOptions{State: event.Active})
			if err == nil {
				err = n.SendNotify(ctx, out, route)
				if err != nil {
					out.Release()
				}
			}
			staged <- err
			return event.SubscribeResponse{StatusCode: 200, HasExpires: true, Expires: 0}
		},
	})
	route = f.sendOptions()
	initial := f.establish(t, event.Active)
	refresh := f.subscribeWire(34, eventValue(t, initial, sip.HeaderTo), notifierEventIdentity, "40", "")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	accepted := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, accepted, 0)
	if err := waitEventValue(t, staged); err != nil {
		t.Fatalf("stage active confirmation: %v", err)
	}
	terminal := f.expectNotify(t)
	requireNotifierEvent(t, terminal)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if got := f.state(t, event.Terminated); got.Reason != "timeout" {
		t.Fatalf("zero granted duration produced unexpected state: %+v", got)
	}
	f.replyNotify(t, terminal, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierRetainsInitialResponseAfterEarlyNotifyMandatoryFailure(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	early := f.submit(t, event.NotifyOptions{State: event.Pending})
	requireNotifierStateField(t, early, "pending", "", true)
	f.state(t, event.Pending)
	f.replyNotify(t, early, 481)
	if got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 481); got.event.Err != nil {
		t.Fatalf("early NOTIFY mandatory failure reported local error: %+v", got)
	}
	f.state(t, event.Terminated)

	f.accept(t, 90)
	if got := f.notifier.Info(); got.State != event.Terminated || !got.Deadline.IsZero() {
		t.Fatalf("late original response rearmed ended notifier: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.states:
		t.Fatalf("late initial response emitted another state: %+v", unexpected)
	default:
	}
}

func TestNotifierLateInitialFinalUsesOriginalOfferAndKeepsNewerRefreshGrant(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(*event.Notifier, event.RefreshEvent) event.SubscribeResponse {
			return event.SubscribeResponse{Expires: 25, HasExpires: true}
		},
	})
	early := f.submit(t, event.NotifyOptions{State: event.Active})
	requireNotifierStateField(t, early, "active", "", true)
	f.state(t, event.Active)
	f.replyNotify(t, early, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)

	refresh := f.subscribeWire(34, eventValue(t, early, sip.HeaderFrom), notifierEventIdentity, "40", "Accept: application/json\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	accepted := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, accepted, 25)
	confirm := f.expectNotify(t)
	requireNotifierStateField(t, confirm, "active", "", true)
	f.replyNotify(t, confirm, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	newer := f.notifier.Info()
	if newer.Expires != 25 || newer.Deadline.IsZero() || newer.State != event.Active {
		t.Fatalf("accepted refresh did not commit its grant: %+v", newer)
	}

	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{Expires: 85, HasExpires: true}); err != nil {
		t.Fatal(err)
	}
	original := f.expectResponse(t, 200, 33)
	f.initialFinal(t, 200)
	requireSubscribeExpiry(t, original, 85)
	if got := f.notifier.Info(); got.Expires != newer.Expires || !got.Deadline.Equal(newer.Deadline) || got.State != event.Active {
		t.Fatalf("late response to original SUBSCRIBE reset the newer grant: before=%+v after=%+v", newer, got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierDoesNotSendContactWithoutGRUUAfterTransmitHook(t *testing.T) {
	for _, viaResponse := range []bool{false, true} {
		t.Run(fmt.Sprintf("SUBSCRIBE response=%t", viaResponse), func(t *testing.T) {
			f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
			plainContact, _, err := sip.ParseHeaderValue([]byte("Contact"),
				[]byte(strings.Replace(f.contact, ";gr=notifier-fixture", "", 1)))
			if err != nil {
				t.Fatal(err)
			}
			var altered atomic.Bool
			omitGRUU := func(out *sipforge.SendContext) error {
				index, _, found := out.Message().FindHeaderByType(sip.HeaderContact, 0)
				if found {
					altered.Store(true)
					return out.Message().ReplaceHeader(index, plainContact)
				}
				return nil
			}
			module := sipforge.Module{Name: "omit-gruu-on-notifier-output"}
			if viaResponse {
				module.TransmitResponse = func(out *sipforge.SendContext) error {
					if out.Message().StatusCode() == 200 {
						return omitGRUU(out)
					}
					return nil
				}
			} else {
				module.TransmitRequest = func(out *sipforge.SendContext) error {
					if string(out.Message().Method().Token()) == "NOTIFY" {
						return omitGRUU(out)
					}
					return nil
				}
			}
			id, err := f.endpoint.RegisterModule(module)
			if err != nil {
				t.Fatal(err)
			}
			if viaResponse {
				err = f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{})
			} else {
				out, prepareErr := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
				if prepareErr != nil {
					t.Fatal(prepareErr)
				}
				err = f.notifier.SendNotify(t.Context(), out, f.sendOptions())
				if err != nil {
					out.Release()
				}
			}
			if err == nil || !altered.Load() {
				t.Fatalf("Contact edit and rejection: altered=%t err=%v", altered.Load(), err)
			}
			if got := f.notifier.Info(); got.State != event.Null || !got.Deadline.IsZero() {
				t.Fatalf("rejected output changed notifier state or deadline: %+v", got)
			}
			requireQuietSubscribePeer(t, f.peer)
			if err := f.endpoint.RemoveModule(id); err != nil {
				t.Fatal(err)
			}
			success := f.accept(t, 90)
			if got := eventValue(t, success, sip.HeaderContact); got != f.contact {
				t.Fatalf("successful SUBSCRIBE response Contact = %q", got)
			}
			pending := f.submit(t, event.NotifyOptions{State: event.Pending})
			if got := eventValue(t, pending, sip.HeaderContact); got != f.contact {
				t.Fatalf("successful NOTIFY Contact = %q", got)
			}
			f.state(t, event.Pending)
			f.replyNotify(t, pending, 200)
			f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
		})
	}
}

func TestNotifierRejectsEarlyNotifyWhenInitialOfferRequires423(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "30", event.NotifierOptions{MinimumExpires: 60})
	out, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err == nil {
		err = f.notifier.SendNotify(t.Context(), out, f.sendOptions())
		if err != nil {
			out.Release()
		}
	}
	if err == nil {
		t.Fatal("allocated short SUBSCRIBE accepted early NOTIFY before its required refusal")
	}
	if got := f.notifier.Info(); got.State != event.Null || !got.Deadline.IsZero() {
		t.Fatalf("rejected early notification changed the allocated usage: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	response := f.expectResponse(t, 423, 33)
	f.initialFinal(t, 423)
	if got := eventValue(t, response, sip.HeaderMinExpires); got != "60" {
		t.Fatalf("required Min-Expires = %q", got)
	}
}

func TestNotifierStateCallbackCanTerminateAndObserveTransition(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnState: func(n *event.Notifier, state event.StateEvent) {
			if state.State == event.Pending {
				n.Terminate(true)
			}
		},
	})
	f.accept(t, 90)
	pending := f.submit(t, event.NotifyOptions{State: event.Pending})
	f.state(t, event.Pending)
	ended := f.state(t, event.Terminated)
	if ended.Previous != event.Pending || ended.Response != nil || ended.Err != nil {
		t.Fatalf("reentrant local termination callback = %+v", ended)
	}
	f.replyNotify(t, pending, 200)
	requireQuietSubscribePeer(t, f.peer)
	select {
	case duplicate := <-f.states:
		t.Fatalf("reentrant termination emitted extra state: %+v", duplicate)
	default:
	}
}

func TestNotifierDeliversRefreshConfirmationAfterEarlierLocationFailure(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	initial := f.establish(t, event.Active)
	location := make(chan func([]sipforge.LocationCandidate, error), 1)
	var first atomic.Bool
	hop := sipforge.LocationCandidate{Address: f.sendOptions().Peer, Transport: sipforge.TransportUDP}
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		if !first.Swap(true) {
			location <- complete
			return
		}
		complete([]sipforge.LocationCandidate{hop}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	previous, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(t.Context(), previous, event.NotifySendOptions{Transport: f.transport}); err != nil {
		previous.Release()
		t.Fatal(err)
	}
	resolve := waitEventValue(t, location)
	refresh := f.subscribeWire(34, eventValue(t, initial, sip.HeaderTo), notifierEventIdentity, "35", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	accepted := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, accepted, 35)
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 200)
	resolve(nil, errors.New("unavailable route for the earlier NOTIFY"))

	confirm := f.expectNotify(t)
	if got := requireNotifierStateField(t, confirm, "active", "", true); got.Expires == 0 || got.Expires > 35 {
		t.Fatalf("confirmation after pending lookup used an incorrect grant: %+v", got)
	}
	f.replyNotify(t, confirm, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierRecomputesWireExpiryAfterDeferredRouteLocation(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "2", event.NotifierOptions{})
	f.accept(t, 2)
	lease := f.notifier.Info().Deadline
	location := make(chan func([]sipforge.LocationCandidate, error), 1)
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		location <- complete
	}); err != nil {
		t.Fatal(err)
	}
	out, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err != nil {
		t.Fatal(err)
	}
	if got := requireNotifierStateField(t, out.Message(), "pending", "", true); got.Expires == 0 || lease.IsZero() {
		out.Release()
		t.Fatalf("prepared NOTIFY must have a positive expiry before holding location: %+v deadline=%v", got, lease)
	}
	if err := f.notifier.SendNotify(t.Context(), out, event.NotifySendOptions{Transport: f.transport}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	resolve := waitEventValue(t, location)
	remaining := time.NewTimer(time.Until(lease.Add(-800 * time.Millisecond)))
	defer remaining.Stop()
	<-remaining.C
	resolve([]sipforge.LocationCandidate{{Address: f.sendOptions().Peer, Transport: sipforge.TransportUDP}}, nil)
	sent := f.expectNotify(t)
	if got := requireNotifierStateField(t, sent, "pending", "", true); got.Expires != 0 {
		t.Fatalf("wire NOTIFY retained the stale pre-location expiry: %+v", got)
	}
	f.state(t, event.Pending)
	f.replyNotify(t, sent, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
}

func TestNotifierCancelsDeferredEarlyNotifyAfterMandatoryFailureOfFirst(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	first := f.submit(t, event.NotifyOptions{State: event.Pending})
	requireNotifierStateField(t, first, "pending", "", true)
	f.state(t, event.Pending)

	type pendingLocation struct {
		ctx      context.Context
		complete func([]sipforge.LocationCandidate, error)
	}
	waiting := make(chan pendingLocation, 1)
	if err := f.endpoint.SetLocationProvider(func(ctx context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		waiting <- pendingLocation{ctx, complete}
	}); err != nil {
		t.Fatal(err)
	}
	second, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(t.Context(), second, event.NotifySendOptions{Transport: f.transport}); err != nil {
		second.Release()
		t.Fatal(err)
	}
	locate := waitEventValue(t, waiting)
	if got := f.notifier.Info().State; got != event.Pending || locate.ctx.Err() != nil {
		t.Fatalf("second NOTIFY did not remain pending during location: state=%v location=%v", got, locate.ctx.Err())
	}

	f.replyNotify(t, first, 481)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 481)
	f.state(t, event.Terminated)
	cancellation := time.NewTimer(eventPeerWait)
	defer cancellation.Stop()
	select {
	case <-locate.ctx.Done():
	case <-cancellation.C:
		t.Fatal("mandatory failure of the first NOTIFY did not cancel the second NOTIFY's location")
	}
	locate.complete([]sipforge.LocationCandidate{{Address: f.sendOptions().Peer, Transport: sipforge.TransportUDP}}, nil)
	f.accept(t, 90)
	if got := f.notifier.Info(); got.State != event.Terminated || !got.Deadline.IsZero() {
		t.Fatalf("deferred early NOTIFY or late initial response resurrected notifier: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.states:
		t.Fatalf("ended notifier reported another transition: %+v", unexpected)
	default:
	}
}

func TestNotifierNaturalExpirySupersedesDeferredOlderNotification(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "1", event.NotifierOptions{})
	f.establish(t, event.Active)
	lease := f.notifier.Info().Deadline
	type pendingLocation struct {
		ctx      context.Context
		complete func([]sipforge.LocationCandidate, error)
	}
	waiting := make(chan pendingLocation, 1)
	if err := f.endpoint.SetLocationProvider(func(ctx context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		waiting <- pendingLocation{ctx, complete}
	}); err != nil {
		t.Fatal(err)
	}
	older, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(t.Context(), older, event.NotifySendOptions{Transport: f.transport}); err != nil {
		older.Release()
		t.Fatal(err)
	}
	locate := waitEventValue(t, waiting)
	if got := f.notifier.Info().State; got != event.Active || locate.ctx.Err() != nil {
		t.Fatalf("older notification did not remain deferred: state=%v location=%v", got, locate.ctx.Err())
	}
	terminal := f.expectNotify(t)
	if time.Now().Before(lease) || locate.ctx.Err() == nil {
		t.Fatalf("natural timeout ignored lease or left older lookup running: lease=%v location=%v", lease, locate.ctx.Err())
	}
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	f.state(t, event.Terminated)
	locate.complete([]sipforge.LocationCandidate{{Address: f.sendOptions().Peer, Transport: sipforge.TransportUDP}}, nil)
	f.replyNotify(t, terminal, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierFailedDeferredDefaultTerminalEndsFetch(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	peer, transport := newSubscribePeer(t, endpoint)
	f := &notifierFixture{
		endpoint: endpoint, peer: peer, transport: transport,
		contact: fmt.Sprintf("<sip:notifier@%s;gr=notifier-fixture>", transport.LocalAddr()),
		states:  make(chan event.StateEvent, 8),
	}
	type allocation struct {
		notifier *event.Notifier
		err      error
	}
	ready := make(chan allocation, 1)
	service := newEventService(t, endpoint, event.ServiceOptions{OnSubscribe: func(s *event.Service, in *sipforge.ReceiveContext) bool {
		if key, err := in.DialogKey(); err == nil && key.LocalTag != "" {
			return false
		}
		tx, err := endpoint.NewServerTransaction(in, nil)
		if err != nil {
			ready <- allocation{err: err}
			return true
		}
		defer tx.Release()
		if err := tx.FeedRequest(in); err != nil {
			ready <- allocation{err: err}
			return true
		}
		dialog, err := endpoint.NewServerSubscribeDialog(in, tx, sipforge.ServerDialogOptions{ContactText: []byte(f.contact)})
		if err != nil {
			ready <- allocation{err: err}
			return true
		}
		defer dialog.Release()
		n, err := s.NewNotifier(dialog, in, tx, event.NotifierOptions{
			NotifySend: event.NotifySendOptions{Transport: transport},
			OnState:    func(_ *event.Notifier, state event.StateEvent) { f.states <- state },
		})
		ready <- allocation{notifier: n, err: err}
		return true
	}})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90, Notifier: true})
	subscribePeerWrite(t, peer, transport.LocalAddr(), f.subscribeWire(33, "", notifierEventIdentity, "0", ""))
	allocated := waitEventValue(t, ready)
	if allocated.err != nil {
		t.Fatal(allocated.err)
	}
	n := allocated.notifier
	defer n.Close()
	location := make(chan func([]sipforge.LocationCandidate, error), 1)
	if err := endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		location <- complete
	}); err != nil {
		t.Fatal(err)
	}
	if err := n.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	fetched := f.expectResponse(t, 200, 33)
	requireSubscribeExpiry(t, fetched, 0)
	delayed := waitEventValue(t, location)
	delayed(nil, errors.New("no route for the default terminal NOTIFY"))
	if got := f.state(t, event.Terminated); got.Reason != "timeout" {
		t.Fatalf("default terminal route failure ended usage with wrong reason: %+v", got)
	}
	to := eventValue(t, fetched, sip.HeaderTo)
	refresh := f.subscribeWire(34, to, notifierEventIdentity, "35", "")
	subscribePeerWrite(t, peer, transport.LocalAddr(), refresh)
	f.expectResponse(t, 481, 34)
	requireQuietSubscribePeer(t, peer)
}

func TestNotifierCloseRetiresRefreshClaimedBeforeTrying(t *testing.T) {
	received := make(chan struct{}, 1)
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(*event.Notifier, event.RefreshEvent) event.SubscribeResponse {
			received <- struct{}{}
			return event.SubscribeResponse{}
		},
	})
	initial := f.establish(t, event.Active)
	type arrival struct {
		key sipforge.TransactionKey
		err error
	}
	entered, resume := make(chan arrival, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	observer, err := f.dialog.AddUsage(sipforge.DialogUsageOptions{
		ObserveRequest: func(_ *sipforge.Dialog, in *sipforge.ReceiveContext) {
			method := in.Message().Method()
			if string(method.Token()) != "SUBSCRIBE" {
				return
			}
			key, err := in.TransactionKey(sipforge.TransactionServer, method)
			entered <- arrival{key, err}
			<-resume
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Release()
	refresh := f.subscribeWire(34, eventValue(t, initial, sip.HeaderTo), notifierEventIdentity, "35", "")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	claimed := waitEventValue(t, entered)
	if claimed.err != nil {
		t.Fatal(claimed.err)
	}
	tx := f.endpoint.FindTransaction(claimed.key)
	if tx == nil {
		t.Fatal("dialog did not register the claimed SUBSCRIBE transaction")
	}
	state := tx.Info().State
	tx.Release()
	if state != sipforge.TransactionNull {
		t.Fatalf("observer did not block before Trying: %v", state)
	}
	closed := make(chan struct{})
	go func() {
		f.notifier.Close()
		close(closed)
	}()
	waitEventValue(t, closed)
	unblock()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for {
		live := f.endpoint.FindTransaction(claimed.key)
		if live == nil {
			break
		}
		live.Release()
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("closing the notifier left its claimed refresh transaction registered")
		}
	}
	select {
	case <-received:
		t.Fatal("closed notifier still invoked the outstanding refresh callback")
	default:
	}
}

func TestNotifierDefersDueTimeoutUntilRefreshRejection(t *testing.T) {
	entered, resume := make(chan struct{}, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	called := make(chan time.Time, 2)
	outcomes := make(chan error, 2)
	ctx := t.Context()
	var route event.NotifySendOptions
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "1", event.NotifierOptions{
		OnRefresh: func(*event.Notifier, event.RefreshEvent) event.SubscribeResponse {
			entered <- struct{}{}
			<-resume
			return event.SubscribeResponse{StatusCode: 403}
		},
		OnTimeout: func(n *event.Notifier) {
			called <- time.Now()
			out, err := n.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "timeout"})
			if err == nil {
				err = n.SendNotify(ctx, out, route)
				if err != nil {
					out.Release()
				}
			}
			outcomes <- err
		},
	})
	route = f.sendOptions()
	initial := f.establish(t, event.Active)
	lease := f.notifier.Info().Deadline
	refresh := f.subscribeWire(34, eventValue(t, initial, sip.HeaderTo), notifierEventIdentity, "50", "")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	waitEventValue(t, entered)

	pastExpiry := time.NewTimer(time.Until(lease.Add(100 * time.Millisecond)))
	defer pastExpiry.Stop()
	select {
	case premature := <-called:
		t.Fatalf("timeout callback ran at %v while refresh was still being decided", premature)
	case <-pastExpiry.C:
	}
	releaseAt := time.Now()
	unblock()
	f.expectResponse(t, 403, 34)
	final := f.expectNotify(t)
	requireNotifierStateField(t, final, "terminated", "timeout", false)
	if at := waitEventValue(t, called); at.Before(releaseAt) {
		t.Fatalf("timeout callback ran at %v before release of refresh at %v", at, releaseAt)
	}
	if err := waitEventValue(t, outcomes); err != nil {
		t.Fatalf("deferred timeout callback could not send final NOTIFY: %v", err)
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, final, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	requireQuietSubscribePeer(t, f.peer)
	select {
	case duplicate := <-called:
		t.Fatalf("expiry callback repeated after rejection at %v", duplicate)
	default:
	}
}
