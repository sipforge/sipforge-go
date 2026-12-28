package event_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestNotifierStagesRefreshConfirmationUntilSuccessfulResponse(t *testing.T) {
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("renewal decision"))
	if err != nil {
		t.Fatal(err)
	}
	custom, err := sip.BorrowGenericHeader([]byte("X-Notifier-Refresh"), []byte("selected"))
	if err != nil {
		t.Fatal(err)
	}
	type proposal struct {
		event.RefreshEvent
		cseq string
		err  error
	}
	updates := make(chan proposal, 4)
	ctx := t.Context()
	var route event.NotifySendOptions
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(n *event.Notifier, refresh event.RefreshEvent) event.SubscribeResponse {
			record := proposal{RefreshEvent: refresh}
			record.Request, record.Transaction = nil, nil
			cloned, err := refresh.Request.Clone()
			if err == nil {
				_, seq, _ := cloned.FindHeaderByType(sip.HeaderCSeq, 0)
				record.cseq = string(seq.Value())
			}
			state := event.Active
			if refresh.RequestedExpires != 40 {
				state = event.Pending
			}
			if err == nil {
				out, prepareErr := n.PrepareNotify(event.NotifyOptions{State: state})
				err = prepareErr
				if err == nil {
					err = n.SendNotify(ctx, out, route)
					if err != nil {
						out.Release()
					}
				}
			}
			record.err = err
			updates <- record
			if refresh.RequestedExpires != 40 {
				return event.SubscribeResponse{StatusCode: 403, Reason: "Renewal refused"}
			}
			return event.SubscribeResponse{StatusCode: 200, Reason: "Renewal admitted", Headers: []sip.Header{custom},
				Body: body, Expires: 35, HasExpires: true}
		},
	})
	route = f.sendOptions()
	accepted := f.establish(t, event.Pending)
	to := eventValue(t, accepted, sip.HeaderTo)
	request := f.subscribeWire(34, to, notifierEventIdentity, "40", "Accept: text/plain\r\n")
	request = bytes.Replace(request, []byte("Contact: <sip:subscriber@"), []byte("Contact: <sip:updated@"), 1)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), request)
	changed := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, changed, 35)
	if row, header, found := changed.FindHeaderByName([]byte("X-Notifier-Refresh"), nil, 0); !found || row < 0 || string(header.Value()) != "selected" {
		t.Fatal("successful refresh did not carry permitted application header")
	}
	if got := changed.Body(); got == nil || string(got.Bytes()) != "renewal decision" || string(changed.ReasonPhrase()) != "Renewal admitted" {
		t.Fatalf("refresh response lost metadata: body=%v reason=%q", got, changed.ReasonPhrase())
	}
	if got := waitEventValue(t, updates); got.err != nil || got.Dialog != f.dialog.Info().Key || got.Prior != event.Pending ||
		!got.HasExpires || got.RequestedExpires != 40 || got.ProposedExpires != 40 || got.cseq != "34 SUBSCRIBE" {
		t.Fatalf("positive refresh callback = %+v", got)
	}
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 200)
	notify := f.expectNotify(t)
	requireNotifierEvent(t, notify)
	if got, want := subscriberTarget(t, notify.RequestURI()), fmt.Sprintf("sip:updated@%s", f.peer.LocalAddr()); got != want {
		t.Fatalf("confirmation used target %q instead of accepted Contact %q", got, want)
	}
	if got := requireNotifierStateField(t, notify, "active", "", true); got.Expires == 0 || got.Expires > 35 {
		t.Fatalf("refresh NOTIFY used the wrong grant: %+v", got)
	}
	f.state(t, event.Active)
	before := f.notifier.Info()
	if before.Expires != 35 || before.Deadline.IsZero() {
		t.Fatalf("accepted notifer grant = %+v", before)
	}
	f.replyNotify(t, notify, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)

	rejected := f.subscribeWire(35, to, notifierEventIdentity, "30", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), rejected)
	f.expectResponse(t, 403, 35)
	if got := waitEventValue(t, updates); got.err != nil || got.Prior != event.Active || got.RequestedExpires != 30 || got.cseq != "35 SUBSCRIBE" {
		t.Fatalf("rejected refresh callback = %+v", got)
	}
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 403)
	if got := f.notifier.Info(); got.State != event.Active || got.Expires != before.Expires || !got.Deadline.Equal(before.Deadline) {
		t.Fatalf("rejection altered the grant: before=%+v after=%+v", before, got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierUnsubscribeForcesSuccessAndPreservesCallbackMetadata(t *testing.T) {
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("final package message"))
	if err != nil {
		t.Fatal(err)
	}
	header, err := sip.BorrowGenericHeader([]byte("X-Unsubscribe"), []byte("package decision"))
	if err != nil {
		t.Fatal(err)
	}
	type observed struct {
		requested, proposed uint32
		reason              string
		prior, state        event.State
		err                 error
	}
	refreshes := make(chan observed, 2)
	ctx := t.Context()
	var route event.NotifySendOptions
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{
		OnRefresh: func(n *event.Notifier, change event.RefreshEvent) event.SubscribeResponse {
			out, err := n.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "timeout"})
			if err == nil {
				err = n.SendNotify(ctx, out, route)
				if err != nil {
					out.Release()
				}
			}
			refreshes <- observed{requested: change.RequestedExpires, proposed: change.ProposedExpires,
				reason: change.Reason, prior: change.Prior, state: change.State, err: err}
			return event.SubscribeResponse{StatusCode: 403, Reason: "Package decision", Headers: []sip.Header{header}, Body: body}
		},
	})
	route = f.sendOptions()
	accepted := f.establish(t, event.Active)
	request := f.subscribeWire(34, eventValue(t, accepted, sip.HeaderTo), notifierEventIdentity, "0", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), request)
	reply := f.expectResponse(t, 200, 34)
	requireSubscribeExpiry(t, reply, 0)
	if got := reply.Body(); got == nil || string(got.Bytes()) != "final package message" || string(reply.ReasonPhrase()) != "Package decision" {
		t.Fatalf("unsubscribe response lost permitted metadata: body=%v reason=%q", got, reply.ReasonPhrase())
	}
	if _, got, exists := reply.FindHeaderByName([]byte("X-Unsubscribe"), nil, 0); !exists || string(got.Value()) != "package decision" {
		t.Fatal("unsubscribe response omitted application header")
	}
	if got := waitEventValue(t, refreshes); got != (observed{reason: "timeout", prior: event.Active, state: event.Terminated}) {
		t.Fatalf("unsubscribe callback = %+v", got)
	}
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 200)
	terminal := f.expectNotify(t)
	requireNotifierEvent(t, terminal)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	if got := f.state(t, event.Terminated); got.Reason != "timeout" {
		t.Fatalf("unsubscribe terminal state = %+v", got)
	}
	f.replyNotify(t, terminal, 200)
	if got := f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200); got.event.Err != nil || got.state != event.Terminated {
		t.Fatalf("terminal NOTIFY lost its independent transaction outcome: %+v", got)
	}
}

func TestNotifierRejectsRefreshBelowMinimumWithoutChangingGrant(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "90", event.NotifierOptions{MinimumExpires: 60})
	accepted := f.establish(t, event.Active)
	before := f.notifier.Info()
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(),
		f.subscribeWire(34, eventValue(t, accepted, sip.HeaderTo), notifierEventIdentity, "30", ""))
	reply := f.expectResponse(t, 423, 34)
	if got := eventValue(t, reply, sip.HeaderMinExpires); got != fmt.Sprint(60) {
		t.Fatalf("short refresh Min-Expires = %q", got)
	}
	f.observe(t, sipforge.TransactionServer, "SUBSCRIBE", sipforge.TransactionTransmit, 423)
	if got := f.notifier.Info(); got.State != event.Active || got.Expires != before.Expires || !got.Deadline.Equal(before.Deadline) {
		t.Fatalf("short refresh altered the existing subscription: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestNotifierCanRefuseLegacySharingWithoutDisturbingMatchingUsage(t *testing.T) {
	f := newNotifierFixtureWithService(t, sipforge.TransactionTimers{}, "90", "Accept: text/plain\r\n",
		event.NotifierOptions{}, event.ServiceOptions{RefuseLegacySharing: true})
	accepted := f.establish(t, event.Active)
	before := f.notifier.Info()
	to := eventValue(t, accepted, sip.HeaderTo)
	unrelated := f.subscribeWire(34, to, "example;id=AnotherUsage", "45", "")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), unrelated)
	f.expectResponse(t, 403, 34)
	if got := f.notifier.Info(); got.State != event.Active || got.Expires != before.Expires || !got.Deadline.Equal(before.Deadline) {
		t.Fatalf("refusing another Event ID altered the existing subscription: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)

	matching := f.subscribeWire(35, to, notifierEventIdentity, "45", "Accept: text/plain\r\n")
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), matching)
	reply := f.expectResponse(t, 200, 35)
	requireSubscribeExpiry(t, reply, 45)
	notify := f.expectNotify(t)
	requireNotifierEvent(t, notify)
	requireNotifierStateField(t, notify, "active", "", true)
	f.replyNotify(t, notify, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	if got := f.notifier.Info(); got.State != event.Active || got.Expires != 45 || got.Dialog != before.Dialog {
		t.Fatalf("legacy sharing policy blocked the established usage's refresh: %+v", got)
	}
}
