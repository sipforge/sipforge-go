package event_test

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func nativeReferSubscriber(t *testing.T, f *liveSubscriberFixture, dialog *sipforge.Dialog) *event.Subscriber {
	t.Helper()
	sub, err := f.service.NewReferSubscriber(dialog, event.SubscriberOptions{
		OnState: func(_ *event.Subscriber, changed event.StateEvent) { f.states <- changed },
		OnTransaction: func(sub *event.Subscriber, tx *sipforge.Transaction, changed sipforge.TransactionEvent) {
			f.events <- subscriberTransactionObservation{event: changed, info: tx.Info(), state: sub.Info().State}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Close)
	return sub
}

func TestNativeReferValidationUsesFinalDraftAndLeavesRejectedOwnership(t *testing.T) {
	f := nativeReferFixture(t)
	f.sub.Close()
	marker, err := sip.BorrowGenericHeader([]byte("X-Refer-Edited"), []byte("yes"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "native-refer-validation-test",
		TransmitRequest: func(out *sipforge.SendContext) error {
			return out.Message().AppendHeader(marker)
		},
	}); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("test REFER veto")
	f.sub, err = f.service.NewReferSubscriber(f.dialog, event.SubscriberOptions{
		ValidateRefer: func(view sipforge.MessageView) error {
			f.sub.Info()
			for i := range view.HeaderCount() {
				row, _ := view.HeaderAt(i)
				if string(row.Name()) == "X-Refer-Edited" {
					return denied
				}
			}
			return errors.New("REFER validation ran before the transmit edit")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.sub.Close)
	resource, err := sip.BorrowGenericHeader([]byte("Refer-To"), []byte("<sip:destination@example.test>"))
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.sub.PrepareRefer([]sip.Header{resource}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if draft.Message() != nil {
			draft.Release()
		}
	}()
	before := f.dialog.Info().NextLocalCSeq
	err = f.sub.SendRefer(t.Context(), draft, event.SubscribeSendOptions{
		Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(),
	})
	if !errors.Is(err, denied) || draft.Message() == nil || f.sub.Info().State != event.Null || f.dialog.Info().NextLocalCSeq != before {
		t.Fatalf("REFER validation failed to preserve draft, phase or CSeq: %v", err)
	}
}

func nativeReferFixture(t *testing.T) *liveSubscriberFixture {
	t.Helper()
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "refer", DefaultExpires: 300, MediaTypes: []string{"message/sipfrag"}, AllowForks: true}, event.SubscriberOptions{})
	f.sub.Close()
	f.sub = nativeReferSubscriber(t, f, f.dialog)
	return f
}

func sendNativeRefer(t *testing.T, f *liveSubscriberFixture, options ...string) (*sip.Message, string) {
	t.Helper()
	resource, err := sip.BorrowGenericHeader([]byte("Refer-To"), []byte("<sip:destination@example.test>"))
	if err != nil {
		t.Fatal(err)
	}
	headers := []sip.Header{resource}
	for _, option := range options {
		name, value, _ := strings.Cut(option, ": ")
		row, _, err := sip.ParseHeaderValue([]byte(name), []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		headers = append(headers, row)
	}
	out, err := f.sub.PrepareRefer(headers, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.sub.SendRefer(t.Context(), out, event.SubscribeSendOptions{
		Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(),
	}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	request := f.readMethod(t, "REFER")
	if _, _, ok := request.FindHeaderByType(sip.HeaderEvent, 0); ok {
		t.Fatal("initial REFER carries Event")
	}
	if offer := eventValue(t, request, sip.HeaderAccept); offer != "message/sipfrag" {
		t.Fatalf("initial REFER Accept = %q", offer)
	}
	f.state(t, event.Sent)
	sequence, _, _ := strings.Cut(eventValue(t, request, sip.HeaderCSeq), " ")
	return request, sequence
}

func TestNativeReferEarlyForksUseNotificationLeaseAndOriginalCSeq(t *testing.T) {
	f := nativeReferFixture(t)
	request, id := sendNativeRefer(t, f, "Expires: 600", "Refer-Sub: false")
	requireSubscribeExpiry(t, request, 600)
	if _, proposed, present := request.FindHeaderByName([]byte("Refer-Sub"), nil, 0); !present || string(proposed.Value()) != "false" {
		t.Fatalf("initial REFER lost the application Refer-Sub proposal: %q", proposed.Value())
	}
	f.notify(t, request, "a", 1, "Event: refer;id="+id+"\r\nSubscription-State: active;expires=90\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	firstA := f.sub.Info()
	f.respond(t, request, 202, "a", "Expires: 600\r\n")
	if got := f.txEvent(t, sipforge.TransactionClient, "REFER", sipforge.TransactionReceive, 202); got.event.Err != nil || got.state != event.Active {
		t.Fatalf("legacy REFER response = %+v", got)
	}
	f.notify(t, request, "a", 2, "Event: refer\r\nSubscription-State: active;expires=80\r\n", "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.state(t, event.Active)
	f.notify(t, request, "b", 1, "Event: refer\r\nSubscription-State: pending;expires=45\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Pending)
	keyA, keyB := subscriptionKey(f, "a"), subscriptionKey(f, "b")
	a, okA := f.sub.InfoFor(keyA)
	b, okB := f.sub.InfoFor(keyB)
	if !okA || !okB || a.Expires != 90 || !a.Deadline.Before(firstA.Deadline) || b.Expires != 45 || b.Deadline.IsZero() ||
		string(a.Event.ID) != id || string(b.Event.ID) != id {
		t.Fatalf("fork grants or identities changed: A=%+v B=%+v, want REFER ID %s", a, b, id)
	}
	remove := f.send(t, event.SubscribeOptions{Dialog: keyA, HasExpires: true, Expires: 0})
	requireSubscribeExpiry(t, remove, 0)
	if got := eventField(t, remove); string(got.Name) != "refer" || string(got.ID) != id {
		t.Fatalf("removal Event = %+v, want refer;id=%s", got, id)
	}
	f.respond(t, remove, 200, "a", "Expires: 0\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	f.notify(t, request, "a", 3, "Event: refer\r\nSubscription-State: terminated;reason=noresource\r\n", "")
	f.readFinal(t, 200, "3 NOTIFY")
	f.state(t, event.Terminated)
	if got := f.sub.Branches(); len(got) != 1 || got[0].Dialog != keyB || got[0].State != event.Pending {
		t.Fatalf("removing branch A affected B: %+v", got)
	}
}

func TestNativeReferRefreshCombinesResponseGrantAndReportDeadline(t *testing.T) {
	for _, tc := range []struct {
		name          string
		responseFirst bool
		response      string
		grant         uint32
		report        string
		reportExpiry  time.Duration
	}{
		{name: "shorter report first", response: "Expires: 50\r\n", grant: 50, report: "active;expires=15", reportExpiry: 15 * time.Second},
		{name: "shorter report last", responseFirst: true, response: "Expires: 50\r\n", grant: 50, report: "active;expires=15", reportExpiry: 15 * time.Second},
		{name: "longer report first", response: "Expires: 50\r\n", grant: 50, report: "active;expires=70", reportExpiry: 70 * time.Second},
		{name: "longer report last", responseFirst: true, response: "Expires: 50\r\n", grant: 50, report: "active;expires=70", reportExpiry: 70 * time.Second},
		{name: "omitted report expiry first", response: "Expires: 15\r\n", grant: 15, report: "active"},
		{name: "omitted expiry in both messages", responseFirst: true, grant: 80, report: "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := nativeReferFixture(t)
			f.sub.Close()
			type receipt struct {
				method string
				at     time.Time
			}
			received := make(chan receipt, 16)
			var err error
			f.sub, err = f.service.NewReferSubscriber(f.dialog, event.SubscriberOptions{
				OnState: func(_ *event.Subscriber, changed event.StateEvent) { f.states <- changed },
				OnTransaction: func(_ *event.Subscriber, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
					if change.Kind == sipforge.TransactionReceive && change.Receive != nil {
						received <- receipt{method: string(tx.Info().Method.Token()), at: change.Receive.ReceivedAt()}
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(f.sub.Close)
			receivedAt := func(method string) time.Time {
				t.Helper()
				got := waitEventValue(t, received)
				if got.method != method || got.at.IsZero() {
					t.Fatalf("receipt = %+v, want %s and a timestamp", got, method)
				}
				return got.at
			}
			request, id := sendNativeRefer(t, f)
			f.respond(t, request, 202, "refresh", "Expires: 600\r\n")
			f.state(t, event.Accepted)
			receivedAt("REFER")
			// The remote and local CSeq spaces are independent.
			const firstNotify = 2_000_000_000
			notify := func(sequence int, state string) time.Time {
				t.Helper()
				f.notify(t, request, "refresh", sequence, "Event: refer;id="+id+"\r\nSubscription-State: "+state+"\r\n", "")
				f.readFinal(t, 200, fmt.Sprintf("%d NOTIFY", sequence))
				f.state(t, event.Active)
				return receivedAt("NOTIFY")
			}
			seed := notify(firstNotify, "active;expires=25").Add(25 * time.Second)
			if got := f.sub.Info(); got.Expires != 25 || !got.Deadline.Equal(seed) {
				t.Fatalf("initial NOTIFY lease = %+v, want 25 seconds expiring at %v", got, seed)
			}
			notify(firstNotify+1, "active;expires=300")
			if got := f.sub.Info(); got.Expires != 25 || !got.Deadline.Equal(seed) {
				t.Fatalf("ordinary NOTIFY lengthened initial lease: %+v, want 25 seconds expiring at %v", got, seed)
			}
			refresh := f.send(t, event.SubscribeOptions{Expires: 80, HasExpires: true})
			if got := eventField(t, refresh); string(got.ID) != id {
				t.Fatalf("refresh Event ID = %q, want %q", got.ID, id)
			}
			answer := func() time.Time {
				t.Helper()
				f.respond(t, refresh, 200, "refresh", tc.response)
				return receivedAt("SUBSCRIBE").Add(time.Duration(tc.grant) * time.Second)
			}
			var grantDeadline, reportedAt time.Time
			if tc.responseFirst {
				grantDeadline = answer()
				if got := f.sub.Info(); got.Expires != tc.grant || !got.Deadline.Equal(grantDeadline) {
					t.Fatalf("response did not apply the known grant: %+v, want %d seconds expiring at %v", got, tc.grant, grantDeadline)
				}
				reportedAt = notify(firstNotify+2, tc.report)
			} else {
				reportedAt = notify(firstNotify+2, tc.report)
				grantDeadline = answer()
			}
			want := grantDeadline
			if reported := reportedAt.Add(tc.reportExpiry); tc.reportExpiry != 0 && reported.Before(want) {
				want = reported
			}
			check := func() {
				t.Helper()
				if got := f.sub.Info(); got.Expires != tc.grant || !got.Deadline.Equal(want) {
					t.Fatalf("effective refresh lease = %+v, want grant %d and deadline %v", got, tc.grant, want)
				}
			}
			check()
			notify(firstNotify+3, "active")
			check()
			notify(firstNotify+4, "active;expires=300")
			check()
			next, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			_, expiry, _ := next.Message().FindHeaderByType(sip.HeaderExpires, 0)
			if value, ok := expiry.NumericValue(); !ok || value != uint64(tc.grant) {
				t.Fatalf("next refresh Expires = %q, want accepted grant %d", expiry.Value(), tc.grant)
			}
		})
	}
}

func TestNativeReferLaterUsageRequiresIDAndRefusalEndsAttempt(t *testing.T) {
	f := nativeReferFixture(t)
	first, original := sendNativeRefer(t, f)
	if _, _, found := first.FindHeaderByType(sip.HeaderExpires, 0); found {
		t.Fatal("initial REFER added automatic Expires")
	}
	f.respond(t, first, 202, "established", "Expires: 600\r\n")
	accepted := f.state(t, event.Accepted)
	if accepted.Response == nil || accepted.Response.StatusCode() != 202 || f.sub.Info().Expires != 0 || !f.sub.Info().Deadline.IsZero() {
		t.Fatalf("202 changed the grant or lost its actual status: %+v, %+v", accepted, f.sub.Info())
	}
	f.notify(t, first, "established", 1, "Event: refer\r\nSubscription-State: active;expires=90\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	branch := f.endpoint.FindDialog(subscriptionKey(f, "established"))
	if branch == nil {
		t.Fatal("first REFER did not establish its dialog")
	}
	defer branch.Release()
	f.sub.Close()
	f.sub = nativeReferSubscriber(t, f, branch)
	second, later := sendNativeRefer(t, f)
	if original == later {
		t.Fatalf("in-dialog REFER reused CSeq %s", later)
	}
	for i, eventHeader := range []string{"refer", "refer;id=" + original} {
		sequence := i + 2
		f.notify(t, second, "established", sequence, "Event: "+eventHeader+"\r\nSubscription-State: active;expires=90\r\n", "")
		f.readFinal(t, 481, fmt.Sprintf("%d NOTIFY", sequence))
	}
	f.respond(t, second, 403, "established", "")
	ended := f.state(t, event.Terminated)
	if ended.Response == nil || ended.Response.StatusCode() != 403 || branch.Info().State != sipforge.DialogConfirmed {
		t.Fatalf("refusal lost its response or affected dialog: %+v, %v", ended, branch.Info().State)
	}
	notify := f.notify(t, second, "established", 4, "Event: refer;id="+later+"\r\nSubscription-State: active;expires=90\r\n", "")
	f.readFinal(t, 481, "4 NOTIFY")
	request, err := sip.Parse(notify)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := transaction.ServerIdentity(request, false)
	if err != nil {
		t.Fatal(err)
	}
	waitForServerFinal(t, f.endpoint, identity.Key, 481)

	f.sub = nativeReferSubscriber(t, f, branch)
	third, current := sendNativeRefer(t, f)
	f.notify(t, third, "established", 5, "Event: refer;id="+current+"\r\nSubscription-State: active;expires=55\r\n", "")
	f.readFinal(t, 200, "5 NOTIFY")
	f.state(t, event.Active)
	if got := f.sub.Info(); got.Expires != 55 || string(got.Event.ID) != current {
		t.Fatalf("later matching in-dialog NOTIFY chose wrong identity or lease: %+v", got)
	}
}

func TestNativeReferTaggedDialogRejectsNewPeerGRUUAtAdmission(t *testing.T) {
	f := nativeReferFixture(t)
	const remoteTag = "refresh-gruu"
	first, original := sendNativeRefer(t, f)
	f.respond(t, first, 200, remoteTag, "")
	f.state(t, event.Accepted)
	f.notify(t, first, remoteTag, 1, "Event: refer;id="+original+"\r\nSubscription-State: active;expires=90\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	branch := f.endpoint.FindDialog(subscriptionKey(f, remoteTag))
	if branch == nil {
		t.Fatal("first REFER did not establish its dialog")
	}
	defer branch.Release()
	entered, proceed := make(chan struct{}), make(chan struct{})
	advance := sync.OnceFunc(func() { close(proceed) })
	legacy, err := f.service.NewReferSubscriber(branch, event.SubscriberOptions{
		ValidateRefer: func(sipforge.MessageView) error {
			close(entered)
			<-proceed
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(legacy.Close)
	resource, err := sip.BorrowGenericHeader([]byte("Refer-To"), []byte("<sip:destination@example.test>"))
	if err != nil {
		t.Fatal(err)
	}
	rows := []sip.Header{resource}
	draft, err := legacy.PrepareRefer(rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := branch.Info().NextLocalCSeq
	sendDone := make(chan struct{})
	var sendErr error
	go func() {
		defer close(sendDone)
		sendErr = legacy.SendRefer(t.Context(), draft, event.SubscribeSendOptions{
			Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(),
		})
	}()
	defer func() {
		advance()
		<-sendDone
		if sendErr != nil {
			draft.Release()
		}
	}()
	waitEventValue(t, entered)
	// An accepted in-dialog NOTIFY updates the peer Contact while the
	// independent REFER admission is still running its transmit veto hook.
	gruu := fmt.Sprintf("sip:notifier@%s;gr=peer-fixture", f.peer.LocalAddr())
	packet := fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-refer-peer-gruu;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:notifier@%s>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 2 NOTIFY\r\n"+
		"Contact: <%s>\r\nEvent: refer;id=%s\r\nSubscription-State: active;expires=85\r\nContent-Length: 0\r\n\r\n",
		f.transport.LocalAddr(), f.peer.LocalAddr(), f.peer.LocalAddr(), remoteTag, eventValue(t, first, sip.HeaderFrom),
		eventValue(t, first, sip.HeaderCallID), gruu, original)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), packet)
	f.readFinal(t, 200, "2 NOTIFY")
	f.state(t, event.Active)
	if peer, ok := branch.Info().Target.AsSIPURI(); !ok || !referTestGRUU(peer) {
		t.Fatal("written NOTIFY response did not commit the peer GRUU")
	}
	advance()
	waitEventValue(t, sendDone)
	if !errors.Is(sendErr, sipforge.ErrDialogState) || draft.Message() == nil || legacy.Info().State != event.Null || branch.Info().NextLocalCSeq != before {
		t.Fatalf("tagged REFER changed state, sequence, or ownership after target refresh: %v", sendErr)
	}
	requireQuietSubscribePeer(t, f.peer)
	if out, err := legacy.PrepareRefer(rows, nil); !errors.Is(err, sipforge.ErrDialogState) {
		out.Release()
		t.Fatalf("prepared tagged REFER with the refreshed GRUU: %v", err)
	}
	if sub, err := f.service.NewReferSubscriber(branch, event.SubscriberOptions{}); !errors.Is(err, sipforge.ErrDialogState) {
		if sub != nil {
			sub.Close()
		}
		t.Fatalf("constructed tagged REFER subscriber with the refreshed GRUU: %v", err)
	}
	refresh := f.send(t, event.SubscribeOptions{Expires: 60, HasExpires: true})
	if id := eventField(t, refresh); string(id.ID) != original {
		t.Fatalf("maintaining the existing subscription lost its original identity: %+v", id)
	}
	if peer, ok := refresh.RequestURI().AsSIPURI(); !ok || !referTestGRUU(peer) {
		t.Fatal("existing SUBSCRIBE did not use the refreshed GRUU")
	}
	info := branch.Info()
	fresh, err := f.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: info.Local.Value(), RemoteText: info.Remote.Value(), Contact: info.Contact, Target: info.Target,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Release()
	freshSub := nativeReferSubscriber(t, f, fresh)
	freshDraft, err := freshSub.PrepareRefer(rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer freshDraft.Release()
	_, to, _ := freshDraft.Message().FindHeaderByType(sip.HeaderTo, 0)
	address, _ := to.Address()
	if _, tagged := address.Tag(); tagged {
		t.Fatal("fresh REFER to the peer GRUU has a To tag")
	}
}

func referTestGRUU(uri *sip.SIPURI) bool {
	gr, _ := uri.Parameter("gr")
	return string(gr) == "peer-fixture"
}

func TestNativeReferImplicitPackageRequiresReferAndUnknownLeaseRequiresExplicitRefresh(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{}, event.Package{Name: "test-package", DefaultExpires: 300}, event.SubscriberOptions{})
	registerEventPackage(t, f.service, event.Package{
		Name: "refer", DefaultExpires: 300, MediaTypes: []string{"message/sipfrag"}, Notifier: true, AllowForks: true, ImplicitOnly: true,
	})
	sub, err := f.service.NewSubscriber(f.dialog, event.SubscriberOptions{Event: sip.EventValue{Name: []byte("refer")}})
	if !errors.Is(err, event.ErrImplicitSubscribe) || sub != nil {
		if sub != nil {
			sub.Close()
		}
		t.Fatalf("constructed explicit subscriber for implicit refer package: %v", err)
	}
	f.sub = nativeReferSubscriber(t, f, f.dialog)
	first, original := sendNativeRefer(t, f)
	f.respond(t, first, 200, "legacy-expiry", "")
	f.state(t, event.Accepted)
	f.notify(t, first, "legacy-expiry", 1, "Event: refer;id="+original+"\r\nSubscription-State: active\r\n", "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	if got := f.sub.Info(); got.Expires != 0 || !got.Deadline.IsZero() {
		t.Fatalf("legacy NOTIFY without an interval invented a grant: %+v", got)
	}
	if draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{}); !errors.Is(err, sipforge.ErrDialogState) || draft != nil {
		draft.Release()
		t.Fatalf("default preparation silently chose an unknown lease: %v", err)
	}
	for _, seconds := range []uint32{20, 0} {
		draft, err := f.sub.PrepareSubscribe(event.SubscribeOptions{HasExpires: true, Expires: seconds})
		if err != nil {
			t.Fatal(err)
		}
		requireSubscribeExpiry(t, draft.Message(), seconds)
		draft.Release()
	}
}
