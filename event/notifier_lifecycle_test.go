package event_test

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierInitialFetchSendsDefaultTerminalNotify(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "0", event.NotifierOptions{})
	f.accept(t, 0)
	final := f.expectNotify(t)
	requireNotifierEvent(t, final)
	requireNotifierStateField(t, final, "terminated", "timeout", false)
	if got := f.state(t, event.Terminated); got.Reason != "timeout" {
		t.Fatalf("fetch state callback = %+v", got)
	}
	f.replyNotify(t, final, 202)
	if got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 202); got.state != event.Terminated || got.event.Err != nil {
		t.Fatalf("fetch lost the terminal transaction: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierTimeoutCallbackOwnsFinalNotify(t *testing.T) {
	type timeout struct {
		before event.NotifierInfo
		at     time.Time
		err    error
	}
	called := make(chan timeout, 2)
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("application supplied timeout"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var route event.NotifySendOptions
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "1", event.NotifierOptions{
		OnTimeout: func(n *event.Notifier) {
			before, at := n.Info(), time.Now()
			out, err := n.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "timeout", Body: body})
			if err == nil {
				err = n.SendNotify(ctx, out, route)
				if err != nil {
					out.Release()
				}
			}
			called <- timeout{before, at, err}
		},
	})
	route = f.sendOptions()
	f.establish(t, event.Active)
	deadline := f.notifier.Info().Deadline
	terminal := f.expectNotify(t)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if got := terminal.Body(); got == nil || string(got.Bytes()) != "application supplied timeout" {
		t.Fatalf("timeout NOTIFY lost package body: %v", got)
	}
	if got := waitEventValue(t, called); got.err != nil || got.before.State != event.Active ||
		deadline.IsZero() || got.at.Before(deadline) {
		t.Fatalf("timeout callback = %+v, want active usage at expiry %v", got, deadline)
	}
	f.state(t, event.Terminated)
	f.replyNotify(t, terminal, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	requireQuietSubscribePeer(t, f.peer)
	select {
	case duplicate := <-called:
		t.Fatalf("duplicate timeout callback: %+v", duplicate)
	default:
	}
}

func TestNotifierCanCancelReplacementRecoveryTimeout(t *testing.T) {
	called := make(chan struct{}, 2)
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnTimeout: func(*event.Notifier) { called <- struct{}{} },
	})
	f.establish(t, event.Active)
	before := f.notifier.Info()
	if err := f.notifier.SetTimeout(time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SetTimeout(65 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SetTimeout(0); err != nil {
		t.Fatal(err)
	}
	past := time.NewTimer(100 * time.Millisecond)
	defer past.Stop()
	select {
	case <-called:
		t.Fatal("canceled recovery timeout invoked the application")
	case <-past.C:
	}
	if got := f.notifier.Info(); got.State != event.Active || !got.Deadline.Equal(before.Deadline) {
		t.Fatalf("recovery timer changed the negotiated lease: before=%+v after=%+v", before, got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierRemovesUsageOnMandatoryFinalFailureOrTimerF(t *testing.T) {
	for _, code := range []int{481, 489, 0} {
		t.Run(fmt.Sprintf("peer status=%d", code), func(t *testing.T) {
			timers := sipforge.TransactionTimers{}
			if code == 0 {
				timers = sipforge.TransactionTimers{T1: 20 * time.Millisecond, TD: 100 * time.Millisecond}
			}
			f := newNotifierFixture(t, timers, "90", event.NotifierOptions{})
			f.accept(t, 90)
			active := f.submit(t, event.NotifyOptions{State: event.Active})
			f.state(t, event.Active)
			if code != 0 {
				f.replyNotify(t, active, code)
				got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, code)
				if got.event.Err != nil {
					t.Fatalf("peer failure reported as a local transport error: %+v", got)
				}
			} else {
				got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionProtocolTimer, 408)
				if !errors.Is(got.event.Err, sipforge.ErrTransactionTimeout) {
					t.Fatalf("Timer F outcome = %+v", got)
				}
			}
			f.state(t, event.Terminated)
			if got := f.notifier.Info().State; got != event.Terminated {
				t.Fatalf("mandatory retirement left state %v", got)
			}
			if code != 0 {
				requireQuietSubscribePeer(t, f.peer)
				return
			}

			// UDP retransmissions of the failed transaction are allowed.
			// Retirement must not send a new NOTIFY.
			cseq, via := eventValue(t, active, sip.HeaderCSeq), eventValue(t, active, sip.HeaderVia)
			if err := f.peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			buffer := make([]byte, 4096)
			for range 8 {
				count, _, err := f.peer.ReadFromUDPAddrPort(buffer)
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				replay, err := sip.Parse(buffer[:count])
				if err != nil || !replay.IsRequest() || string(replay.Method().Token()) != "NOTIFY" ||
					eventValue(t, replay, sip.HeaderCSeq) != cseq || eventValue(t, replay, sip.HeaderVia) != via {
					t.Fatalf("NOTIFY failure generated new traffic: %q, error=%v", buffer[:count], err)
				}
			}
			t.Fatal("too many retransmissions after Timer F")
		})
	}
}

func TestNotifierLocalTerminationPreservesInspectionAndSharedDialog(t *testing.T) {
	for _, report := range []bool{false, true} {
		t.Run(fmt.Sprintf("report=%t", report), func(t *testing.T) {
			f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
			f.establish(t, event.Active)
			first, err := f.endpoint.RegisterModule(sipforge.Module{Name: "notifier-package-state"})
			if err != nil {
				t.Fatal(err)
			}
			second, err := f.endpoint.RegisterModule(sipforge.Module{Name: "notifier-application-state"})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.notifier.SetModuleData(first, "package"); err != nil {
				t.Fatal(err)
			}
			if err := f.notifier.SetModuleData(second, "application"); err != nil {
				t.Fatal(err)
			}
			nextSequence := f.dialog.Info().NextLocalCSeq
			f.notifier.Terminate(report)
			if report {
				if got := f.state(t, event.Terminated); got.Response != nil || got.Err != nil {
					t.Fatalf("local termination carried a transaction result: %+v", got)
				}
			} else {
				select {
				case got := <-f.states:
					t.Fatalf("local termination emitted an unrequested callback: %+v", got)
				default:
				}
			}
			if got := f.notifier.Info(); got.State != event.Terminated || got.Dialog != f.dialog.Info().Key {
				t.Fatalf("retained notifier snapshot = %+v", got)
			}
			for module, want := range map[sipforge.ModuleID]string{first: "package", second: "application"} {
				if got, found := f.notifier.ModuleData(module); !found || got != want {
					t.Fatalf("retained module %d = %v present=%t, want %s", module, got, found, want)
				}
			}
			requireQuietSubscribePeer(t, f.peer)

			options, err := sip.NewMethod([]byte("OPTIONS"))
			if err != nil {
				t.Fatal(err)
			}
			draft, err := f.dialog.PrepareRequest(options, sipforge.DialogRequestOptions{})
			if err != nil {
				t.Fatal(err)
			}
			peer := f.peer.LocalAddr().(*net.UDPAddr).AddrPort()
			completed := make(chan int, 1)
			tx, err := f.dialog.SendRequest(t.Context(), draft, sipforge.DialogSendOptions{Transport: f.transport, Peer: peer},
				func(_ *sipforge.Transaction, got sipforge.TransactionEvent) {
					if got.Kind == sipforge.TransactionReceive && got.StatusCode >= 200 {
						completed <- got.StatusCode
					}
				})
			if err != nil {
				draft.Release()
				t.Fatal(err)
			}
			defer tx.Release()
			wire, request := subscribePeerRead(t, f.peer, f.transport.LocalAddr())
			key := f.dialog.Info().Key
			if !request.IsRequest() || string(request.Method().Token()) != "OPTIONS" ||
				eventValue(t, request, sip.HeaderCallID) != key.CallID {
				t.Fatalf("independent dialog traffic after notifier ended = %q", wire)
			}
			_, from, _ := request.FindHeaderByType(sip.HeaderFrom, 0)
			_, to, _ := request.FindHeaderByType(sip.HeaderTo, 0)
			local, _ := from.Address()
			remote, _ := to.Address()
			lt, _ := local.Tag()
			rt, _ := remote.Tag()
			_, cseq, _ := request.FindHeaderByType(sip.HeaderCSeq, 0)
			sequence, _, _ := cseq.CSeq()
			if string(lt) != key.LocalTag || string(rt) != key.RemoteTag || sequence != nextSequence ||
				subscriberTarget(t, request.RequestURI()) != fmt.Sprintf("sip:subscriber@%s", peer) {
				t.Fatalf("retiring notifier changed dialog route, identity or sequence: %q", wire)
			}
			f.replyNotify(t, request, 200)
			if status := waitEventValue(t, completed); status != 200 {
				t.Fatalf("independent dialog OPTIONS got %d", status)
			}
		})
	}
}

func TestNotifierTerminalNotifyCompletesAfterRetirementAndRejectsLateRefresh(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{})
	initial := f.establish(t, event.Active)
	final := f.submit(t, event.NotifyOptions{State: event.Terminated, Reason: "deactivated"})
	requireNotifierStateField(t, final, "terminated", "deactivated", false)
	if got := f.state(t, event.Terminated); got.Reason != "deactivated" {
		t.Fatalf("terminal notification state = %+v", got)
	}
	f.replyNotify(t, final, 200)
	if got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200); got.state != event.Terminated || got.event.Err != nil {
		t.Fatalf("terminal notification lost associated response: %+v", got)
	}
	latest := f.subscribeWire(34, eventValue(t, initial, sip.HeaderTo), notifierEventIdentity, "30", "")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), latest)
	f.expectResponse(t, 481, 34)
	requireQuietSubscribePeer(t, f.peer)
}

func TestEventGRUUTargetSeparatesNewSubscriptionFromExistingRefresh(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
	initial := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, initial, 200, "device", "Expires: 90\r\n")
	f.state(t, event.Accepted)
	peer := f.peer.LocalAddr()
	device := fmt.Sprintf("sip:device@%s;gr=device-fixture", peer)
	wire := fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-63-gruu;rport\r\nMax-Forwards: 70\r\nFrom: <sip:notifier@%s>;tag=device\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 1 NOTIFY\r\nContact: <%s>\r\n%sContent-Length: 0\r\n\r\n",
		f.transport.LocalAddr(), peer, peer, eventValue(t, initial, sip.HeaderFrom),
		eventValue(t, initial, sip.HeaderCallID), device, f.earlyFields(t, initial, "active;expires=60"))
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), wire)
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	key := subscriptionKey(f, "device")
	dialog := f.endpoint.FindDialog(key)
	if dialog == nil {
		t.Fatal("dialog established by GRUU NOTIFY was not found")
	}
	defer dialog.Release()
	refresh := f.send(t, event.SubscribeOptions{Dialog: key, HasExpires: true, Expires: 45})
	if got := subscriberTarget(t, refresh.RequestURI()); got != device {
		t.Fatalf("refresh target = %q, want %q", got, device)
	}
	for _, field := range []sip.HeaderType{sip.HeaderCallID, sip.HeaderFrom} {
		if got, want := eventValue(t, refresh, field), eventValue(t, initial, field); got != want {
			t.Fatalf("refresh changed dialog identity: got=%q want=%q", got, want)
		}
	}
	_, refreshTo, _ := refresh.FindHeaderByType(sip.HeaderTo, 0)
	address, _ := refreshTo.Address()
	if tag, present := address.Tag(); !present || string(tag) != key.RemoteTag {
		t.Fatalf("in-dialog refresh lost remote tag: %q", tag)
	}
	f.respond(t, refresh, 200, key.RemoteTag, "Expires: 45\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)

	followup, err := f.service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte("example"), ID: []byte("new-usage")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer followup.Close()
	out, err := followup.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := followup.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{
		Transport: f.transport, Peer: peer.(*net.UDPAddr).AddrPort(),
	}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	separate := f.readMethod(t, "SUBSCRIBE")
	if got := subscriberTarget(t, separate.RequestURI()); got != device {
		t.Fatalf("new subscription target = %q, want %q", got, device)
	}
	_, to, _ := separate.FindHeaderByType(sip.HeaderTo, 0)
	remote, _ := to.Address()
	_, tagged := remote.Tag()
	if tagged || eventValue(t, separate, sip.HeaderCallID) == key.CallID ||
		eventValue(t, separate, sip.HeaderFrom) == eventValue(t, initial, sip.HeaderFrom) {
		t.Fatal("a separate subscription reused the established GRUU dialog identity")
	}
	f.respond(t, separate, 200, "another-device-usage", "Expires: 60\r\n")
}

func TestNotifierSharedDialogRetainsSeparateModuleDataAfterTermination(t *testing.T) {
	type allocation struct {
		usage *event.Notifier
		err   error
	}
	added := make(chan allocation, 1)
	secondStates := make(chan event.StateEvent, 8)
	secondAck := make(chan int, 2)
	var dialog *sipforge.Dialog
	var route event.NotifySendOptions
	f := newNotifierFixtureWithService(t, sipforge.TransactionTimers{}, "90", "Accept: text/plain\r\n",
		event.NotifierOptions{}, event.ServiceOptions{
			OnSubscribe: func(service *event.Service, in *sipforge.ReceiveContext) bool {
				second, err := service.NewNotifier(dialog, in, in.Transaction(), event.NotifierOptions{
					NotifySend: route,
					OnState:    func(_ *event.Notifier, changed event.StateEvent) { secondStates <- changed },
					OnTransaction: func(_ *event.Notifier, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
						if tx != nil && string(tx.Info().Method.Token()) == "NOTIFY" &&
							change.Kind == sipforge.TransactionReceive && change.StatusCode >= 200 {
							secondAck <- change.StatusCode
						}
					},
				})
				added <- allocation{second, err}
				return true
			},
		})
	dialog, route = f.dialog, f.sendOptions()
	initial := f.establish(t, event.Active)
	to := eventValue(t, initial, sip.HeaderTo)
	const secondEvent = "example;id=SharedDialogSecond"
	request := f.subscribeWire(34, to, secondEvent, "80", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), request)
	allocated := waitEventValue(t, added)
	if allocated.err != nil {
		t.Fatal(allocated.err)
	}
	second := allocated.usage
	defer second.Close()
	if err := second.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	reply := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, reply, 80)
	timer := time.NewTimer(eventPeerWait)
	defer timer.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for second.Info().Deadline.IsZero() {
		select {
		case <-tick.C:
		case <-timer.C:
			t.Fatal("second subscription response did not commit its grant")
		}
	}
	draft, err := second.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.SendNotify(t.Context(), draft, route); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	notify := f.expectNotify(t)
	if got := eventValue(t, notify, sip.HeaderEvent); got != secondEvent {
		t.Fatalf("new usage sent a different Event identity: %q", got)
	}
	if got := waitEventValue(t, secondStates); got.State != event.Pending {
		t.Fatalf("second usage transition = %+v", got)
	}
	f.replyNotify(t, notify, 200)
	if got := waitEventValue(t, secondAck); got != 200 {
		t.Fatalf("second usage notification outcome = %d", got)
	}
	key := f.dialog.Info().Key
	id, err := f.endpoint.RegisterModule(sipforge.Module{Name: "context-for-both-notifier-usages"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SetModuleData(id, "first"); err != nil {
		t.Fatal(err)
	}
	if err := second.SetModuleData(id, "second"); err != nil {
		t.Fatal(err)
	}
	f.notifier.Terminate(true)
	f.state(t, event.Terminated)
	if got := f.notifier.Info(); got.State != event.Terminated || got.Dialog != key {
		t.Fatalf("retained first usage state = %+v", got)
	}
	if got := second.Info(); got.State != event.Pending || got.Dialog != key {
		t.Fatalf("retiring first usage disturbed second usage on the same dialog: %+v", got)
	}
	if value, found := f.notifier.ModuleData(id); !found || value != "first" {
		t.Fatalf("retained first usage module data = %v present=%t", value, found)
	}
	if value, found := second.ModuleData(id); !found || value != "second" {
		t.Fatalf("second usage module data = %v present=%t", value, found)
	}

	refresh := f.subscribeWire(35, to, secondEvent, "25", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), refresh)
	renewed := f.expectResponse(t, 200, 35)
	requireSubscribeExpiry(t, renewed, 25)
	confirmation := f.expectNotify(t)
	if got := eventValue(t, confirmation, sip.HeaderEvent); got != secondEvent {
		t.Fatalf("surviving usage confirmation Event = %q", got)
	}
	requireNotifierStateField(t, confirmation, "pending", "", true)
	f.replyNotify(t, confirmation, 200)
	if got := waitEventValue(t, secondAck); got != 200 {
		t.Fatalf("surviving usage notification outcome = %d", got)
	}
}
