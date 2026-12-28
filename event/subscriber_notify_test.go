package event_test

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func subscriptionKey(f *liveSubscriberFixture, remoteTag string) sipforge.DialogKey {
	key := f.dialog.Info().Key
	key.RemoteTag = remoteTag
	return key
}

func subscriberTarget(t *testing.T, target *sip.URI) string {
	t.Helper()
	buffer := make([]byte, 4096)
	n, err := target.WriteToBuffer(buffer, sip.SIPURIWriteOptions{})
	if err != nil {
		t.Fatalf("encode request URI: %v", err)
	}
	return string(buffer[:n])
}

func TestSubscriberDispatchesOnlyExactEventIdentity(t *testing.T) {
	received := make(chan event.NotifyEvent, 8)
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 100}, event.SubscriberOptions{
			Event: sip.EventValue{Name: []byte("example"), ID: []byte("Alpha")},
			OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
				received <- event.NotifyEvent{Dialog: incoming.Dialog, Prior: incoming.Prior, Subscription: incoming.Subscription}
				return event.NotifyResponse{}
			},
		})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 100\r\n")
	f.state(t, event.Accepted)
	f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=90"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	first := waitEventValue(t, received)
	f.state(t, event.Active)
	if first.Dialog != subscriptionKey(f, "same") || first.Prior != event.Accepted {
		t.Fatalf("first NOTIFY callback = %+v", first)
	}

	for idx, tc := range []struct {
		name, fields string
		code         int
	}{
		{name: "missing Event", fields: "Subscription-State: active\r\n", code: 400},
		{name: "unsupported package", fields: "Event: unregistered;id=Alpha\r\nSubscription-State: active\r\n", code: 489},
		{name: "missing ID", fields: "Event: example\r\nSubscription-State: active\r\n", code: 481},
		{name: "ID case variant", fields: "Event: example;id=alpha\r\nSubscription-State: active\r\n", code: 481},
		{name: "event case variant", fields: "Event: Example;id=Alpha\r\nSubscription-State: active\r\n", code: 481},
		{name: "missing Subscription-State", fields: "Event: example;id=Alpha\r\n", code: 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seq := idx + 2
			f.notify(t, req, "same", seq, tc.fields, "")
			f.readFinal(t, tc.code, fmt.Sprintf("%d NOTIFY", seq))
			select {
			case unexpected := <-received:
				t.Fatalf("invalid NOTIFY reached callback: %+v", unexpected)
			default:
			}
			if state := f.sub.Info().State; state != event.Active {
				t.Fatalf("invalid NOTIFY changed state to %v", state)
			}
		})
	}
	f.notify(t, req, "same", 8, "Event: example;id=Alpha;x-extra=\"different,value\"\r\nSubscription-State: Extension-State\r\n", "")
	f.readFinal(t, 200, "8 NOTIFY")
	accepted := waitEventValue(t, received)
	f.state(t, event.Unknown)
	if got := f.sub.Info(); got.StateName != "Extension-State" || accepted.Prior != event.Active {
		t.Fatalf("extension state or prior callback state changed: %+v, %+v", got, accepted)
	}
}

func TestSubscriberAdoptsPeerEventIDOnlyWhenOptedIn(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{OmitEventID: true})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	if got := eventField(t, req); got.ID != nil {
		t.Fatalf("initial Event ID was present: %q", got.ID)
	}
	f.respond(t, req, 200, "same", "Expires: 90\r\n")
	f.state(t, event.Accepted)
	f.notify(t, req, "same", 1, "Event: example\r\nSubscription-State: pending;expires=60\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Pending)
	if f.sub.Info().Event.ID != nil {
		t.Fatalf("omitted Event ID acquired bytes: %q", f.sub.Info().Event.ID)
	}
	f.notify(t, req, "same", 2, "Event: example;id=Peer\r\nSubscription-State: active;expires=50\r\n", "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.state(t, event.Active)
	if got := f.sub.Info().Event.ID; string(got) != "Peer" {
		t.Fatalf("adopted ID = %q", got)
	}
	out, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	if got := eventField(t, out.Message()).ID; string(got) != "Peer" {
		t.Fatalf("refresh Event ID = %q", got)
	}
	for i, value := range []string{"example", "example;id=peer"} {
		seq := i + 3
		f.notify(t, req, "same", seq, "Event: "+value+"\r\nSubscription-State: terminated\r\n", "")
		f.readFinal(t, 481, fmt.Sprintf("%d NOTIFY", seq))
	}
	if state := f.sub.Info().State; state != event.Active {
		t.Fatalf("unmatched termination changed state to %v", state)
	}
}

func TestSubscriberUsesNotifyRoutesAndIndependentBranchGrants(t *testing.T) {
	for _, order := range []string{"subscribe response first", "notify first"} {
		t.Run(order, func(t *testing.T) {
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: time.Second},
				event.Package{Name: "example", DefaultExpires: 90, AllowForks: true}, event.SubscriberOptions{})
			req := f.send(t, event.SubscribeOptions{})
			f.state(t, event.Sent)
			route := func(name string) string { return fmt.Sprintf("<sip:%s@%s;lr>", name, f.peer.LocalAddr()) }
			answer := func() {
				f.respond(t, req, 200, "a", fmt.Sprintf("Expires: 60\r\nRecord-Route: %s\r\nContact: <sip:ignored@%s>\r\n", route("ignored"), f.peer.LocalAddr()))
				f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
			}
			if order == "subscribe response first" {
				answer()
				f.state(t, event.Accepted)
				if _, exists := f.sub.InfoFor(subscriptionKey(f, "a")); exists {
					t.Fatal("SUBSCRIBE success created a dialog branch before NOTIFY")
				}
			}
			routes := fmt.Sprintf("Record-Route: %s, %s\r\n", route("first-b"), route("second-b"))
			f.notify(t, req, "b", 1, f.earlyFields(t, req, "active;expires=35")+routes, "")
			f.readFinal(t, 200, "1 NOTIFY")
			f.state(t, event.Active)
			if order == "notify first" {
				answer()
			}
			keyB := subscriptionKey(f, "b")
			b, exists := f.sub.InfoFor(keyB)
			if !exists || b.Dialog != keyB || b.State != event.Active || b.Expires == 60 {
				t.Fatalf("branch B inherited branch A or disappeared: %+v, present=%t", b, exists)
			}
			dialogB := f.endpoint.FindDialog(keyB)
			if dialogB == nil {
				t.Fatalf("no SIP dialog for branch %+v", keyB)
			}
			targetB := dialogB.Info().Target
			dialogB.Release()
			if got := subscriberTarget(t, targetB); got != fmt.Sprintf("sip:contact-b@%s", f.peer.LocalAddr()) {
				t.Fatalf("branch B inherited the SUBSCRIBE target: %q", got)
			}
			f.notify(t, req, "a", 1, f.earlyFields(t, req, "pending;expires=40"), "")
			f.readFinal(t, 200, "1 NOTIFY")
			f.state(t, event.Pending)
			keyA := subscriptionKey(f, "a")
			a, exists := f.sub.InfoFor(keyA)
			if !exists || a.Expires != 60 || a.State != event.Pending || a.Dialog != keyA {
				t.Fatalf("branch A did not retain its matched grant: %+v, present=%t", a, exists)
			}
			if len(f.sub.Branches()) != 2 {
				t.Fatalf("independent branches = %+v", f.sub.Branches())
			}
			f.notify(t, req, "a", 2, f.earlyFields(t, req, "terminated;reason=probation;expires=60;retry-after=15"), "")
			f.readFinal(t, 200, "2 NOTIFY")
			f.state(t, event.Terminated)
			b, exists = f.sub.InfoFor(keyB)
			if !exists || b.State != event.Active || b.Expires == 60 {
				t.Fatalf("ending A altered the surviving branch: %+v, present=%t", b, exists)
			}
			replacement, _ := newSubscribePeer(t, f.endpoint)
			newContact := replacement.LocalAddr().(*net.UDPAddr).AddrPort()
			f.notifyFrom(t, req, "b", 2, f.earlyFields(t, req, "active"), "", newContact)
			f.readFinal(t, 200, "2 NOTIFY")
			f.notifyTransmitted(t, "b", 2)
			if got := f.sub.Branches(); len(got) != 1 || got[0].Dialog != keyB || !got[0].Deadline.Equal(b.Deadline) {
				t.Fatalf("NOTIFY target refresh altered branch identity or lease: %+v", got)
			}
			refresh := f.send(t, event.SubscribeOptions{Dialog: keyB})
			if got := subscriberTarget(t, refresh.RequestURI()); got != fmt.Sprintf("sip:contact-b@%s", newContact) {
				t.Fatalf("branch B refresh target = %q", got)
			}
			to := eventValue(t, refresh, sip.HeaderTo)
			if !strings.HasSuffix(to, ";tag=b") {
				t.Fatalf("refresh To = %q, want branch b", to)
			}
			var receivedRoutes []string
			for i := 0; i < refresh.HeaderCount(); i++ {
				row, _ := refresh.HeaderAt(i)
				if row.Type() == sip.HeaderRoute {
					receivedRoutes = append(receivedRoutes, string(row.Value()))
				}
			}
			if got := strings.ReplaceAll(strings.Join(receivedRoutes, ","), ", ", ","); got != route("first-b")+","+route("second-b") {
				t.Fatalf("branch B refresh route order = %q", receivedRoutes)
			}
		})
	}
}

func TestSubscriberSelectsNotifyResponseWithoutLegacy202(t *testing.T) {
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("subscriber acknowledgement"))
	if err != nil {
		t.Fatal(err)
	}
	hint, err := sip.BorrowGenericHeader([]byte("X-Subscription-Result"), []byte("handled"))
	if err != nil {
		t.Fatal(err)
	}
	type observation struct {
		prior event.State
		tx    sipforge.TransactionInfo
	}
	received := make(chan observation, 8)
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 100}, event.SubscriberOptions{
			OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
				received <- observation{incoming.Prior, incoming.Transaction.Info()}
				if string(incoming.Subscription.State) == "terminated" {
					return event.NotifyResponse{StatusCode: 202}
				}
				return event.NotifyResponse{StatusCode: 200, Reason: "Applied", Headers: []sip.Header{hint}, Body: body}
			},
		})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 100\r\n")
	f.state(t, event.Accepted)
	for i, tc := range []struct {
		state  string
		accept string
		prior  event.State
		next   event.State
		code   int
		want   string
	}{
		{state: "pending;expires=90", prior: event.Accepted, next: event.Pending, code: 200},
		{state: "active;expires=85", accept: "Accept: text/plain\r\n", prior: event.Pending, next: event.Active, code: 200, want: "subscriber acknowledgement"},
		{state: "pending;expires=80", accept: "Accept: application/json\r\n", prior: event.Active, next: event.Pending, code: 200},
		{state: "terminated", prior: event.Pending, next: event.Pending, code: 500},
	} {
		seq := i + 1
		f.notify(t, req, "same", seq, f.earlyFields(t, req, tc.state)+tc.accept, "")
		wire := f.readFinal(t, tc.code, fmt.Sprintf("%d NOTIFY", seq))
		callback := waitEventValue(t, received)
		if callback.prior != tc.prior || callback.tx.Role != sipforge.TransactionServer ||
			string(callback.tx.Method.Token()) != "NOTIFY" || callback.tx.CSeq != uint32(seq) {
			t.Fatalf("NOTIFY callback = %+v want prior=%v CSeq=%d", callback, tc.prior, seq)
		}
		if tc.code == 200 {
			f.state(t, tc.next)
			response, err := sip.Parse(wire)
			if err != nil {
				t.Fatal(err)
			}
			if string(response.ReasonPhrase()) != "Applied" || !bytes.Contains(wire, []byte("\r\nX-Subscription-Result: handled\r\n")) {
				t.Fatalf("application response details missing: %q", wire)
			}
			for _, typ := range []sip.HeaderType{sip.HeaderEvent, sip.HeaderSubscriptionState} {
				if _, _, exists := response.FindHeaderByType(typ, 0); exists {
					t.Fatalf("response carries subscription header: %q", wire)
				}
			}
			if got := response.Body(); tc.want == "" {
				if got != nil && len(got.Bytes()) != 0 {
					t.Fatalf("response without acceptable media carried body: %q", wire)
				}
			} else if got == nil || string(got.Bytes()) != tc.want || eventValue(t, response, sip.HeaderContentType) != "text/plain" {
				t.Fatalf("accepted response body or type missing: %q", wire)
			}
		} else if got := f.sub.Info(); got.State != tc.next {
			t.Fatalf("invalid local status replaced previous state: %+v", got)
		}
	}
}

func TestSubscriberCancelDoesNotAlterKnownNotify(t *testing.T) {
	received := make(chan struct{}, 8)
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 100}, event.SubscriberOptions{
			OnNotify: func(_ *event.Subscriber, _ event.NotifyEvent) event.NotifyResponse {
				received <- struct{}{}
				return event.NotifyResponse{}
			},
		})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, req, 200, "same", "Expires: 100\r\n")
	f.state(t, event.Accepted)
	notify := f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=90"), "")
	original := f.readFinal(t, 200, "1 NOTIFY")
	waitEventValue(t, received)
	f.state(t, event.Active)

	cancel := bytes.Replace(notify, []byte("NOTIFY "), []byte("CANCEL "), 1)
	cancel = bytes.Replace(cancel, []byte("CSeq: 1 NOTIFY\r\n"), []byte("CSeq: 1 CANCEL\r\n"), 1)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), cancel)
	f.readFinal(t, 200, "1 CANCEL")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), notify)
	if replay := f.readFinal(t, 200, "1 NOTIFY"); !bytes.Equal(replay, original) {
		t.Fatalf("cancel changed transaction replay: original=%q replay=%q", original, replay)
	}
	if got := f.sub.Info().State; got != event.Active {
		t.Fatalf("cancel changed subscription state to %v", got)
	}
	select {
	case <-received:
		t.Fatal("cancellation or duplicate delivered another NOTIFY")
	default:
	}
}

func TestSubscriberSharedDialogKeepsOtherUsageAndSequence(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 100},
		event.SubscriberOptions{Event: sip.EventValue{Name: []byte("example"), ID: []byte("a")}})
	first := f.establish(t, 100, "active;expires=90")
	key := subscriptionKey(f, "same")
	dialog := f.endpoint.FindDialog(key)
	if dialog == nil {
		t.Fatalf("no SIP dialog for %+v", key)
	}
	defer dialog.Release()
	states := make(chan event.StateEvent, 8)
	requests := make(chan event.NotifyEvent, 8)
	second, err := f.service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte("example"), ID: []byte("b")},
		OnState: func(_ *event.Subscriber, changed event.StateEvent) {
			states <- changed
		},
		OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
			requests <- event.NotifyEvent{Dialog: incoming.Dialog, Prior: incoming.Prior, Subscription: incoming.Subscription}
			return event.NotifyResponse{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	draft, err := second.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	peer := f.peer.LocalAddr().(*net.UDPAddr).AddrPort()
	if err := second.SendSubscribe(t.Context(), draft, event.SubscribeSendOptions{Transport: f.transport, Peer: peer}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	inDialog := f.readMethod(t, "SUBSCRIBE")
	if got := eventValue(t, inDialog, sip.HeaderTo); !strings.HasSuffix(got, ";tag=same") {
		t.Fatalf("second usage did not reuse the existing dialog: To=%q", got)
	}
	requireState := func(want event.State) {
		t.Helper()
		if got := waitEventValue(t, states); got.State != want || got.Dialog != key {
			t.Fatalf("second usage transition = %+v want=%v dialog=%+v", got, want, key)
		}
	}
	requireState(event.Sent)
	f.respond(t, inDialog, 200, "same", "Expires: 85\r\n")
	requireState(event.Accepted)

	f.notify(t, inDialog, "foreign", 1, f.earlyFields(t, inDialog, "active;expires=60"), "")
	f.readFinal(t, 481, "1 NOTIFY")
	select {
	case unexpected := <-requests:
		t.Fatalf("foreign tag reached existing dialog usage: %+v", unexpected)
	default:
	}
	f.notify(t, inDialog, "same", 2, "Event: example;id=b;vendor=a\r\nSubscription-State: active;expires=60\r\n", "")
	f.readFinal(t, 200, "2 NOTIFY")
	requireState(event.Active)
	if got := waitEventValue(t, requests); got.Dialog != key || got.Prior != event.Accepted {
		t.Fatalf("the second usage did not receive its own notification: %+v", got)
	}
	if got := f.sub.Info(); got.State != event.Active || string(got.Event.ID) != "a" {
		t.Fatalf("second usage changed first usage: %+v", got)
	}

	f.notify(t, first, "same", 3, f.earlyFields(t, first, "terminated;reason=timeout"), "")
	f.readFinal(t, 200, "3 NOTIFY")
	f.state(t, event.Terminated)
	f.sub.Close()
	f.notify(t, first, "same", 4, f.earlyFields(t, first, "active"), "")
	f.readFinal(t, 481, "4 NOTIFY")
	f.notify(t, inDialog, "same", 5, f.earlyFields(t, inDialog, "pending;expires=55"), "")
	f.readFinal(t, 200, "5 NOTIFY")
	waitEventValue(t, requests)
	requireState(event.Pending)
	if got := second.Info(); got.State != event.Pending || got.Dialog != key {
		t.Fatalf("the surviving usage lost its identity: %+v", got)
	}

	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		t.Fatal(err)
	}
	options, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	completion := make(chan int, 1)
	tx, err := dialog.SendRequest(t.Context(), options, sipforge.DialogSendOptions{Transport: f.transport, Peer: peer},
		func(_ *sipforge.Transaction, got sipforge.TransactionEvent) {
			if got.Kind == sipforge.TransactionReceive && got.StatusCode >= 200 {
				completion <- got.StatusCode
			}
		})
	if err != nil {
		options.Release()
		t.Fatal(err)
	}
	defer tx.Release()
	wire := f.readMethod(t, "OPTIONS")
	for _, field := range []sip.HeaderType{sip.HeaderFrom, sip.HeaderTo, sip.HeaderCallID} {
		if got, want := eventValue(t, wire, field), eventValue(t, inDialog, field); got != want {
			t.Fatalf("surviving dialog changed identity for OPTIONS: got=%q want=%q", got, want)
		}
	}
	var subscribeCSeq, optionsCSeq uint32
	if _, err := fmt.Sscanf(eventValue(t, inDialog, sip.HeaderCSeq), "%d SUBSCRIBE", &subscribeCSeq); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscanf(eventValue(t, wire, sip.HeaderCSeq), "%d OPTIONS", &optionsCSeq); err != nil {
		t.Fatal(err)
	}
	if optionsCSeq <= subscribeCSeq {
		t.Fatalf("surviving dialog reused a CSeq: SUBSCRIBE=%d OPTIONS=%d", subscribeCSeq, optionsCSeq)
	}
	f.respond(t, wire, 200, "same", "")
	if got := waitEventValue(t, completion); got != 200 {
		t.Fatalf("surviving dialog OPTIONS status = %d", got)
	}
}
