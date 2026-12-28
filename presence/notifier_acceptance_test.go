package presence_test

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

const presenceNotifierAOR = "sip:alice@example.test"

type presenceNotifierAllocation struct {
	notifier *presence.Notifier
	dialog   *sipforge.Dialog
	tx       *sipforge.Transaction
	events   <-chan sipforge.TransactionEvent
	err      error
}

type presenceServerFixture struct {
	peer        *presenceWirePeer
	contact     string
	allocations <-chan presenceNotifierAllocation
}

func newPresenceServer(t *testing.T, compatibility bool, options presence.NotifierOptions) presenceServerFixture {
	t.Helper()
	p := newPresenceWirePeer(t)
	contact := fmt.Sprintf("<sip:alice@%s;gr=presence-fixture>", p.transport.LocalAddr())
	allocations := make(chan presenceNotifierAllocation, 4)
	options.NotifySend = event.NotifySendOptions{Transport: p.transport, Peer: p.address()}
	p.service(t, event.ServiceOptions{OnSubscribe: func(s *event.Service, in *sipforge.ReceiveContext) bool {
		message := in.Message()
		for i := range message.HeaderCount() {
			header, _ := message.HeaderAt(i)
			if header.Type() == sip.HeaderTo {
				to, _ := header.Address()
				if _, tagged := to.Tag(); tagged {
					return false
				}
			}
		}
		var result presenceNotifierAllocation
		result.err = func() error {
			transactionEvents := make(chan sipforge.TransactionEvent, 16)
			result.events = transactionEvents
			var err error
			result.tx, err = p.endpoint.NewServerTransaction(in, func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
				if change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 {
					transactionEvents <- sipforge.TransactionEvent{Kind: change.Kind, StatusCode: change.StatusCode, TransmittedAt: change.TransmittedAt}
				}
			})
			if err != nil {
				return err
			}
			if err := result.tx.FeedRequest(in); err != nil {
				return err
			}
			result.dialog, err = p.endpoint.NewServerSubscribeDialog(in, result.tx, sipforge.ServerDialogOptions{ContactText: []byte(contact)})
			if err != nil {
				return err
			}
			result.notifier, err = presence.NewNotifier(s, result.dialog, in, result.tx, options)
			return err
		}()
		allocations <- result
		return true
	}}, presence.PackageOptions{CompatibilityExpiry: compatibility})
	return presenceServerFixture{peer: p, contact: contact, allocations: allocations}
}

func (f presenceServerFixture) subscribe(t *testing.T, usage, seq int, to, eventValue, expires, accept, body string) {
	t.Helper()
	target := fmt.Sprintf("sip:alice@%s", f.peer.transport.LocalAddr())
	if to == "" {
		to = "<" + presenceNotifierAOR + ">"
	} else {
		target = strings.Trim(f.contact, "<>")
	}
	fields := ""
	if eventValue != "" {
		fields += "Event: " + eventValue + "\r\n"
	}
	if expires != "" {
		fields += "Expires: " + expires + "\r\n"
	}
	if accept != "" {
		fields += accept
	}
	if body != "" {
		fields += "Content-Type: text/plain\r\n"
	}
	f.peer.write(t, fmt.Appendf(nil, "SUBSCRIBE %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-presence-subscribe-%d-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:watcher@%s>;tag=watcher-%d\r\nTo: %s\r\nCall-ID: presence-notifier-%d@example.test\r\n"+
		"CSeq: %d SUBSCRIBE\r\nContact: <sip:watcher@%s>\r\n%sContent-Length: %d\r\n\r\n%s",
		target, f.peer.address(), usage, seq, f.peer.address(), usage, to, usage, seq, f.peer.address(), fields, len(body), body))
}

func (f presenceServerFixture) initial(t *testing.T, usage int, identity, expires, accept, body string) presenceNotifierAllocation {
	t.Helper()
	f.subscribe(t, usage, 10, "", identity, expires, accept, body)
	result := receivePresenceValue(t, f.allocations)
	if result.tx != nil {
		t.Cleanup(result.tx.Release)
	}
	if result.dialog != nil {
		t.Cleanup(result.dialog.Release)
	}
	if result.notifier != nil {
		t.Cleanup(result.notifier.Close)
	}
	return result
}

func (f presenceServerFixture) accept(t *testing.T, initial presenceNotifierAllocation, expires uint32) *sip.Message {
	t.Helper()
	if initial.err != nil || initial.notifier == nil {
		t.Fatalf("allocate presence notifier: %v", initial.err)
	}
	if err := initial.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	got := f.peer.expectFinal(t, 200, "10 SUBSCRIBE")
	if value := presenceHeader(t, got, sip.HeaderExpires); value != strconv.FormatUint(uint64(expires), 10) {
		t.Fatalf("initial Expires = %q want %d", value, expires)
	}
	requirePresenceBodyless(t, got)
	written := receivePresenceValue(t, initial.events)
	if written.StatusCode != 200 || written.TransmittedAt.IsZero() {
		t.Fatalf("initial native response was not committed: %+v", written)
	}
	return got
}

func (f presenceServerFixture) submit(t *testing.T, notifier *presence.Notifier, state event.State) *sip.Message {
	t.Helper()
	draft, err := notifier.PrepareNotify(event.NotifyOptions{State: state})
	if err != nil {
		t.Fatal(err)
	}
	if err := notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: f.peer.transport, Peer: f.peer.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return f.peer.expectRequest(t, "NOTIFY")
}

func (f presenceServerFixture) ack(t *testing.T, notify *sip.Message) {
	t.Helper()
	f.peer.reply(t, notify, 200, presenceHeader(t, notify, sip.HeaderTo), "")
}

func TestPresenceNotifierReportsInitialAdmissionWithoutSending(t *testing.T) {
	for _, test := range []struct {
		name, identity, accept string
		code                   int
	}{
		{name: "missing Event", code: 400},
		{name: "foreign Event", identity: "other", code: 489},
		{name: "explicit empty Accept", identity: "presence", accept: "Accept:\r\n", code: 406},
		{name: "incompatible Accept", identity: "presence", accept: "Accept: text/plain\r\n", code: 406},
		{name: "quality zero", identity: "presence", accept: "Accept: application/pidf+xml;q=0\r\n", code: 406},
		{name: "wildcard does not allow legacy", identity: "presence", accept: "Accept: */*, application/pidf+xml;q=0\r\n", code: 406},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newPresenceServer(t, false, presence.NotifierOptions{})
			usage := f.initial(t, 1, test.identity, "300", test.accept, "")
			var admission *presence.AdmissionError
			if usage.notifier != nil || !errors.As(usage.err, &admission) || admission.StatusCode != test.code {
				t.Fatalf("initial admission = %p, %v want mapped status %d", usage.notifier, usage.err, test.code)
			}
			f.peer.expectQuiet(t)
			if status := usage.tx.Info().StatusCode; status >= 200 {
				t.Fatalf("creation failure sent status %d before the application responded", status)
			}
		})
	}
}

func TestPresenceNotifierGrantAndExactEventAndAcceptSelection(t *testing.T) {
	for _, test := range []struct {
		name, expires, accept, media string
		compatibility                bool
		grant                        uint32
	}{
		{name: "standards default", media: "application/pidf+xml", grant: 3600},
		{name: "compatibility default", compatibility: true, media: "application/pidf+xml", grant: 600},
		{name: "compatibility lower request", compatibility: true, expires: "300", accept: "Accept: application/*\r\n", media: "application/pidf+xml", grant: 300},
		{name: "compatibility ceiling and explicit legacy", compatibility: true, expires: "900", accept: "Accept: application/xpidf+xml\r\n", media: "application/xpidf+xml", grant: 600},
		{name: "prefer higher legacy weight", expires: "300", accept: "Accept: application/pidf+xml;q=0.4, APPLICATION/XPIDF+XML;q=0.8\r\n", media: "application/xpidf+xml", grant: 300},
		{name: "respect exact exclusion", expires: "300", accept: "Accept: application/*;q=1, application/pidf+xml;q=0, application/xpidf+xml;q=0.2\r\n", media: "application/xpidf+xml", grant: 300},
		{name: "respect tied offered order", expires: "300", accept: "Accept: application/xpidf+xml\r\nAccept: application/pidf+xml\r\n", media: "application/xpidf+xml", grant: 300},
		{name: "exact offers outrank wildcard at equal quality", expires: "300", accept: "Accept: application/xpidf+xml;q=0.6, */*;q=0.6\r\n", media: "application/xpidf+xml", grant: 300},
		{name: "prefer higher PIDF weight", expires: "300", accept: "Accept: application/xpidf+xml;q=0.25, application/pidf+xml;q=0.75\r\n", media: "application/pidf+xml", grant: 300},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newPresenceServer(t, test.compatibility, presence.NotifierOptions{})
			usage := f.initial(t, 1, "PrEsEnCe;id=Alpha", test.expires, test.accept, "The application did not install a content filter.")
			f.accept(t, usage, test.grant)
			n := usage.notifier
			eventuallyPresence(t, func() bool { return n.Info().Expires == test.grant })
			if info := n.Info(); info.State != event.Null || len(n.Status()) != 0 {
				t.Fatalf("accepting without NOTIFY changed usage: %+v status=%+v", info, n.Status())
			}
			if err := n.SetStatus([]presence.TupleStatus{
				{ID: "Desk", Open: true, Contact: "sip:desk@example.test"},
				{ID: "Other", Contact: "sip:other@example.test"},
			}); err != nil {
				t.Fatal(err)
			}
			draft, err := n.PrepareNotify(event.NotifyOptions{State: event.Pending})
			if err != nil {
				t.Fatal(err)
			}
			if got := presenceBodyMedia(t, draft.Message()); got != test.media {
				t.Fatalf("prepared NOTIFY media = %q want %q", got, test.media)
			}
			f.peer.expectQuiet(t)
			if n.Info().State != event.Null {
				t.Fatal("status update or preparation applied a state change")
			}
			if err := n.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: f.peer.transport, Peer: f.peer.address()}); err != nil {
				draft.Release()
				t.Fatal(err)
			}
			request := f.peer.expectRequest(t, "NOTIFY")
			if got := presenceHeader(t, request, sip.HeaderEvent); got != "PrEsEnCe;id=Alpha" {
				t.Fatalf("NOTIFY Event identity = %q", got)
			}
			if got := presenceBodyMedia(t, request); got != test.media {
				t.Fatalf("wire NOTIFY media = %q want %q", got, test.media)
			}
			if test.media == "application/pidf+xml" {
				_, got, err := presence.DecodePIDF(request.Body().Bytes())
				if err != nil || len(got) != 2 || got[0].ID != "Desk" || !got[0].Open || got[1].ID != "Other" {
					t.Fatalf("application tuple disclosure affected by SUBSCRIBE body: %+v, %v", got, err)
				}
				root := decodePIDFWire(t, request.Body().Bytes())
				if got := pidfWireAttr(root, "", "entity"); got != presenceNotifierAOR {
					t.Fatalf("PIDF presentity = %q", got)
				}
			} else {
				presentity, address, _, state := readXPIDFRecord(t, request.Body().Bytes())
				if address != presenceNotifierAOR || presentity != presenceNotifierAOR+";method=SUBSCRIBE" || state != "open" {
					t.Fatalf("XPIDF presentity/address/state = %q %q %q", presentity, address, state)
				}
			}
			f.ack(t, request)
		})
	}
}

func TestPresenceNotifierStatusCopiesAndRetainsPositionIdentities(t *testing.T) {
	f := newPresenceServer(t, false, presence.NotifierOptions{})
	first := f.initial(t, 1, "presence;id=First", "300", "", "")
	f.accept(t, first, 300)
	second := f.initial(t, 2, "presence;id=Second", "300", "", "")
	f.accept(t, second, 300)
	for _, usage := range []presenceNotifierAllocation{first, second} {
		for _, state := range []event.State{event.Null, event.Terminated} {
			draft, err := usage.notifier.PrepareNotify(event.NotifyOptions{State: state})
			if err != nil {
				t.Fatal(err)
			}
			requirePresenceBodyless(t, draft.Message())
			draft.Release()
		}
		if draft, err := usage.notifier.PrepareNotify(event.NotifyOptions{State: event.Active}); err == nil {
			draft.Release()
			t.Fatal("explicit active NOTIFY was allowed without tuples")
		}
	}
	status := []presence.TupleStatus{{ID: "Desk", Open: true, Contact: "sip:desk@example.test"}}
	if err := first.notifier.SetStatus(status); err != nil {
		t.Fatal(err)
	}
	status[0].ID = "Other"
	if err := second.notifier.SetStatus(status); err != nil {
		t.Fatal(err)
	}
	clear(status)
	stored := first.notifier.Status()
	if len(stored) != 1 || stored[0].ID != "Desk" || !stored[0].Open || stored[0].Contact != "sip:desk@example.test" {
		t.Fatalf("status aliased source: %+v", stored)
	}
	stored[0].ID = "SnapshotMutation"
	if err := first.notifier.SetStatus([]presence.TupleStatus{{ID: "NewID", Open: false, Contact: "sip:mobile@example.test"}}); err != nil {
		t.Fatal(err)
	}
	f.peer.expectQuiet(t)
	if first.notifier.Info().State != event.Null || second.notifier.Info().State != event.Null {
		t.Fatal("setting status changed SIP subscription state")
	}
	wire := f.submit(t, first.notifier, event.Active)
	_, entries, err := presence.DecodePIDF(wire.Body().Bytes())
	if err != nil || len(entries) != 1 || entries[0].ID != "Desk" || entries[0].Open || entries[0].Contact != "sip:mobile@example.test" {
		t.Fatalf("updated status did not preserve established ID: %+v, %v", entries, err)
	}
	f.ack(t, wire)
	eventuallyPresence(t, func() bool { return first.notifier.Info().State == event.Active })
	if err := first.notifier.SetStatus(nil); err != nil {
		t.Fatal(err)
	}
	if got := second.notifier.Status(); len(first.notifier.Status()) != 0 || len(got) != 1 || got[0].ID != "Other" ||
		first.notifier.Info().State != event.Active || second.notifier.Info().State != event.Null {
		t.Fatalf("clearing status changed another usage or SIP state: first=%+v second=%+v", first.notifier.Status(), got)
	}
	current, err := first.notifier.PrepareNotify(event.NotifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	requirePresenceBodyless(t, current.Message())
	current.Release()
	f.peer.expectQuiet(t)
}

func TestPresenceNotifierApplicationOwnsConfirmationOfAcceptedRefresh(t *testing.T) {
	refreshes := make(chan uint32, 2)
	f := newPresenceServer(t, false, presence.NotifierOptions{
		OnRefresh: func(_ *presence.Notifier, incoming event.RefreshEvent) event.SubscribeResponse {
			refreshes <- incoming.RequestedExpires
			return event.SubscribeResponse{}
		},
	})
	usage := f.initial(t, 1, "presence", "300", "", "")
	initial := f.accept(t, usage, 300)
	n := usage.notifier
	if err := n.SetStatus([]presence.TupleStatus{{ID: "Desk", Open: true}}); err != nil {
		t.Fatal(err)
	}
	request := f.submit(t, n, event.Active)
	f.ack(t, request)
	eventuallyPresence(t, func() bool { return n.Info().State == event.Active })
	f.subscribe(t, 1, 11, presenceHeader(t, initial, sip.HeaderTo), "presence", "240", "Accept: application/xpidf+xml\r\n", "")
	f.peer.expectFinal(t, 200, "11 SUBSCRIBE")
	if actual := receivePresenceValue(t, refreshes); actual != 240 {
		t.Fatalf("application refresh requested %d seconds", actual)
	}
	eventuallyPresence(t, func() bool { return n.Info().Expires == 240 })
	f.peer.expectQuiet(t)
	manual := f.submit(t, n, event.Active)
	if got := presenceBodyMedia(t, manual); got != "application/xpidf+xml" {
		t.Fatalf("application-owned confirmation ignored accepted format: %q", got)
	}
	f.ack(t, manual)
}

func TestPresenceNotifierAcceptedRefreshSwitchesMediaAndRemovalCanBeBodyless(t *testing.T) {
	f := newPresenceServer(t, false, presence.NotifierOptions{})
	const identity = "presence;id=Dialog"
	usage := f.initial(t, 1, identity, "300", "", "")
	response := f.accept(t, usage, 300)
	to := presenceHeader(t, response, sip.HeaderTo)
	n := usage.notifier
	if err := n.SetStatus([]presence.TupleStatus{{ID: "Desk", Open: true}}); err != nil {
		t.Fatal(err)
	}
	initial := f.submit(t, n, event.Active)
	if got := presenceBodyMedia(t, initial); got != "application/pidf+xml" {
		t.Fatalf("initial body = %q", got)
	}
	f.ack(t, initial)
	eventuallyPresence(t, func() bool { return n.Info().State == event.Active })

	f.subscribe(t, 1, 11, to, identity, "240", "Accept: application/xpidf+xml\r\n", "")
	f.peer.expectFinal(t, 200, "11 SUBSCRIBE")
	confirmation := f.peer.expectRequest(t, "NOTIFY")
	if got := presenceBodyMedia(t, confirmation); got != "application/xpidf+xml" {
		t.Fatalf("accepted refresh confirmation = %q", got)
	}
	if state := presenceHeader(t, confirmation, sip.HeaderSubscriptionState); !strings.HasPrefix(state, "active;") {
		t.Fatalf("refresh confirms wrong state: %q", state)
	}
	f.ack(t, confirmation)

	f.subscribe(t, 1, 12, to, identity, "180", "Accept: text/plain\r\n", "")
	f.peer.expectFinal(t, 406, "12 SUBSCRIBE")
	f.peer.expectQuiet(t)
	explicit := f.submit(t, n, event.Active)
	if got := presenceBodyMedia(t, explicit); got != "application/xpidf+xml" {
		t.Fatalf("rejected offer replaced the accepted media: %q", got)
	}
	f.ack(t, explicit)

	f.subscribe(t, 1, 13, to, identity, "0", "Accept: text/plain\r\n", "")
	final := f.peer.expectFinal(t, 200, "13 SUBSCRIBE")
	if got := presenceHeader(t, final, sip.HeaderExpires); got != "0" {
		t.Fatalf("removal Expiry = %q", got)
	}
	terminal := f.peer.expectRequest(t, "NOTIFY")
	requirePresenceBodyless(t, terminal)
	if got := presenceHeader(t, terminal, sip.HeaderSubscriptionState); got != "terminated;reason=timeout" {
		t.Fatalf("removal state = %q", got)
	}
	f.ack(t, terminal)
	eventuallyPresence(t, func() bool { return n.Info().State == event.Terminated })
}

func TestPresenceNotifierDelegatesRefreshAndExpiryToConfiguredCallbacks(t *testing.T) {
	for _, callback := range []bool{false, true} {
		t.Run(fmt.Sprintf("application-owns-timeout=%t", callback), func(t *testing.T) {
			timeouts := make(chan *presence.Notifier, 2)
			refreshes := make(chan uint32, 2)
			options := presence.NotifierOptions{
				OnRefresh: func(_ *presence.Notifier, incoming event.RefreshEvent) event.SubscribeResponse {
					refreshes <- incoming.RequestedExpires
					return event.SubscribeResponse{StatusCode: 403}
				},
			}
			if callback {
				options.OnTimeout = func(n *presence.Notifier) { timeouts <- n }
			}
			f := newPresenceServer(t, false, options)
			usage := f.initial(t, 1, "presence", "300", "", "")
			res := f.accept(t, usage, 300)
			n := usage.notifier
			if err := n.SetStatus([]presence.TupleStatus{{ID: "Desk", Open: true}}); err != nil {
				t.Fatal(err)
			}
			req := f.submit(t, n, event.Active)
			f.ack(t, req)
			eventuallyPresence(t, func() bool { return n.Info().State == event.Active })
			f.subscribe(t, 1, 11, presenceHeader(t, res, sip.HeaderTo), "presence", "180", "Accept: application/xpidf+xml\r\n", "")
			f.peer.expectFinal(t, 403, "11 SUBSCRIBE")
			if received := receivePresenceValue(t, refreshes); received != 180 {
				t.Fatalf("application refresh received %d seconds", received)
			}
			f.peer.expectQuiet(t)
			if err := n.SetTimeout(10 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			if callback {
				if actual := receivePresenceValue(t, timeouts); actual != n {
					t.Fatal("application timeout received a different usage")
				}
				f.peer.expectQuiet(t)
				return
			}
			terminal := f.peer.expectRequest(t, "NOTIFY")
			if got := presenceHeader(t, terminal, sip.HeaderSubscriptionState); got != "terminated;reason=timeout" {
				t.Fatalf("default natural expiry = %q", got)
			}
			if got := presenceBodyMedia(t, terminal); got != "application/pidf+xml" {
				t.Fatalf("application's rejected refresh changed expiry NOTIFY to %q", got)
			}
			f.ack(t, terminal)
		})
	}
}
