package event_test

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const notifierEventIdentity = "example;id=CaseSensitive;vendor=fixture"

type notifierFixture struct {
	endpoint      *sipforge.Endpoint
	service       *event.Service
	transport     *sipforge.Transport
	peer          *net.UDPConn
	dialog        *sipforge.Dialog
	tx            *sipforge.Transaction
	notifier      *event.Notifier
	states        chan event.StateEvent
	events        chan notifierTransaction
	initialEvents chan notifierTransaction
	contact       string
	initial       []byte
}

type notifierTransaction struct {
	usage *event.Notifier
	info  sipforge.TransactionInfo
	event sipforge.TransactionEvent
	state event.State
}

func newNotifierFixture(t *testing.T, timers sipforge.TransactionTimers, expires string, options event.NotifierOptions) *notifierFixture {
	t.Helper()
	return newNotifierFixtureWithAccept(t, timers, expires, "Accept: text/plain\r\n", options)
}

func newNotifierFixtureWithAccept(t *testing.T, timers sipforge.TransactionTimers, expires, accept string, options event.NotifierOptions) *notifierFixture {
	t.Helper()
	return newNotifierFixtureWithService(t, timers, expires, accept, options, event.ServiceOptions{})
}

func newNotifierFixtureWithService(t *testing.T, timers sipforge.TransactionTimers, expires, accept string,
	options event.NotifierOptions, serviceOptions event.ServiceOptions) *notifierFixture {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, TransactionTimers: timers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	peer, transport := newSubscribePeer(t, endpoint)
	f := &notifierFixture{
		endpoint: endpoint, transport: transport, peer: peer,
		states: make(chan event.StateEvent, 32), events: make(chan notifierTransaction, 64),
		initialEvents: make(chan notifierTransaction, 8),
		contact:       fmt.Sprintf("<sip:notifier@%s;gr=notifier-fixture>", transport.LocalAddr()),
	}
	onState, onTransaction := options.OnState, options.OnTransaction
	options.OnState = func(n *event.Notifier, state event.StateEvent) {
		f.states <- state
		if onState != nil {
			onState(n, state)
		}
	}
	options.OnTransaction = func(n *event.Notifier, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
		f.events <- notifierTransaction{usage: n, info: tx.Info(), event: change, state: n.Info().State}
		if onTransaction != nil {
			onTransaction(n, tx, change)
		}
	}
	options.NotifySend = f.sendOptions()
	type allocation struct {
		notifier *event.Notifier
		dialog   *sipforge.Dialog
		tx       *sipforge.Transaction
		err      error
	}
	initial := make(chan allocation, 1)
	onLegacySubscribe := serviceOptions.OnSubscribe
	serviceOptions.OnSubscribe = func(service *event.Service, in *sipforge.ReceiveContext) bool {
		message := in.Message()
		for i := range message.HeaderCount() {
			header, _ := message.HeaderAt(i)
			if header.Type() == sip.HeaderTo {
				to, _ := header.Address()
				if _, tagged := to.Tag(); tagged {
					return onLegacySubscribe != nil && onLegacySubscribe(service, in)
				}
			}
		}
		tx, err := endpoint.NewServerTransaction(in, func(tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			f.initialEvents <- notifierTransaction{info: tx.Info(), event: change}
		})
		if err != nil {
			initial <- allocation{err: err}
			return true
		}
		if err := tx.FeedRequest(in); err != nil {
			tx.Release()
			initial <- allocation{err: err}
			return true
		}
		dialog, err := endpoint.NewServerSubscribeDialog(in, tx, sipforge.ServerDialogOptions{ContactText: []byte(f.contact)})
		if err != nil {
			tx.Release()
			initial <- allocation{err: err}
			return true
		}
		notifier, err := service.NewNotifier(dialog, in, tx, options)
		initial <- allocation{notifier: notifier, dialog: dialog, tx: tx, err: err}
		return true
	}
	f.service = newEventService(t, endpoint, serviceOptions)
	registerEventPackage(t, f.service, event.Package{Name: "example", DefaultExpires: 120, Notifier: true, MediaTypes: []string{"text/plain"}})
	f.initial = f.subscribeWire(33, "", notifierEventIdentity, expires, accept)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), f.initial)
	allocated := waitEventValue(t, initial)
	if allocated.tx != nil {
		t.Cleanup(allocated.tx.Release)
	}
	if allocated.dialog != nil {
		t.Cleanup(allocated.dialog.Release)
	}
	if allocated.err != nil {
		t.Fatal(allocated.err)
	}
	f.notifier, f.dialog, f.tx = allocated.notifier, allocated.dialog, allocated.tx
	t.Cleanup(f.notifier.Close)
	return f
}

func (f *notifierFixture) subscribeWire(seq int, localTo, identity, expires, fields string) []byte {
	peer := f.peer.LocalAddr()
	target := fmt.Sprintf("sip:notifier@%s", f.transport.LocalAddr())
	if localTo == "" {
		localTo = "<" + target + ">"
	} else {
		target = strings.Trim(f.contact, "<>")
	}
	if expires != "" {
		fields += "Expires: " + expires + "\r\n"
	}
	return fmt.Appendf(nil, "SUBSCRIBE %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-63-%d;rport\r\nMax-Forwards: 70\r\nFrom: <sip:subscriber@%s>;tag=subscriber\r\nTo: %s\r\nCall-ID: notifier-fixture@example.test\r\nCSeq: %d SUBSCRIBE\r\nContact: <sip:subscriber@%s>\r\nEvent: %s\r\n%sContent-Length: 0\r\n\r\n",
		target, peer, seq, peer, localTo, seq, peer, identity, fields)
}

func (f *notifierFixture) sendOptions() event.NotifySendOptions {
	return event.NotifySendOptions{Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort()}
}

func (f *notifierFixture) expectResponse(t *testing.T, status, sequence int) *sip.Message {
	t.Helper()
	for range 8 {
		wire, msg := subscribePeerRead(t, f.peer, f.transport.LocalAddr())
		if !msg.IsRequest() && msg.StatusCode() < 200 {
			continue
		}
		if msg.IsRequest() || msg.StatusCode() != status || eventValue(t, msg, sip.HeaderCSeq) != fmt.Sprintf("%d SUBSCRIBE", sequence) {
			t.Fatalf("unexpected SIP packet: got %q; want %d response to %d SUBSCRIBE", wire, status, sequence)
		}
		for _, field := range []sip.HeaderType{sip.HeaderEvent, sip.HeaderSubscriptionState} {
			if _, _, found := msg.FindHeaderByType(field, 0); found {
				t.Fatalf("SUBSCRIBE response carries subscription request header: %q", wire)
			}
		}
		return msg
	}
	t.Fatal("no final response to SUBSCRIBE")
	return nil
}

func (f *notifierFixture) expectNotify(t *testing.T) *sip.Message {
	t.Helper()
	for range 8 {
		wire, msg := subscribePeerRead(t, f.peer, f.transport.LocalAddr())
		if msg.IsRequest() && string(msg.Method().Token()) == "NOTIFY" {
			return msg
		}
		if msg.IsRequest() || msg.StatusCode() >= 200 {
			t.Fatalf("unexpected packet before NOTIFY: %q", wire)
		}
	}
	t.Fatal("no NOTIFY")
	return nil
}

func (f *notifierFixture) replyNotify(t *testing.T, req *sip.Message, status int) {
	t.Helper()
	wire := fmt.Appendf(nil, "SIP/2.0 %d Test Response\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\nContact: <sip:subscriber@%s>\r\nContent-Length: 0\r\n\r\n",
		status, eventValue(t, req, sip.HeaderVia), eventValue(t, req, sip.HeaderFrom), eventValue(t, req, sip.HeaderTo),
		eventValue(t, req, sip.HeaderCallID), eventValue(t, req, sip.HeaderCSeq), f.peer.LocalAddr())
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *notifierFixture) observe(t *testing.T, role sipforge.TransactionRole, method string, kind sipforge.TransactionEventKind, status int) notifierTransaction {
	t.Helper()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for {
		select {
		case got := <-f.events:
			if got.info.Role == role && string(got.info.Method.Token()) == method && got.event.Kind == kind && got.event.StatusCode == status {
				if got.usage != f.notifier {
					t.Fatalf("transaction reported through a different notifier: %+v", got)
				}
				return got
			}
		case <-deadline.C:
			t.Fatalf("no notifier transaction event: role=%v method=%s kind=%v status=%d", role, method, kind, status)
		}
	}
}

func (f *notifierFixture) initialFinal(t *testing.T, status int) {
	t.Helper()
	for range 8 {
		change := waitEventValue(t, f.initialEvents)
		if change.event.Kind == sipforge.TransactionTransmit && change.event.StatusCode >= 200 {
			if change.info.Role != sipforge.TransactionServer || change.info.State != sipforge.TransactionCompleted ||
				change.info.StatusCode != status || change.info.CSeq != 33 {
				t.Fatalf("initial SUBSCRIBE transaction final = %+v want=%d", change, status)
			}
			return
		}
	}
	t.Fatalf("no native final for initial SUBSCRIBE with status %d", status)
}

func (f *notifierFixture) state(t *testing.T, want event.State) event.StateEvent {
	t.Helper()
	got := waitEventValue(t, f.states)
	if got.State != want {
		t.Fatalf("notifier state transition = %+v want=%v", got, want)
	}
	return got
}

func (f *notifierFixture) submit(t *testing.T, options event.NotifyOptions) *sip.Message {
	t.Helper()
	out, err := f.notifier.PrepareNotify(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.notifier.SendNotify(t.Context(), out, f.sendOptions()); err != nil {
		out.Release()
		t.Fatal(err)
	}
	return f.expectNotify(t)
}

func requireNotifierStateField(t *testing.T, request *sip.Message, state, reason string, expiry bool) sip.SubscriptionStateValue {
	t.Helper()
	index, field, present := request.FindHeaderByType(sip.HeaderSubscriptionState, 0)
	if _, _, duplicate := request.FindHeaderByType(sip.HeaderSubscriptionState, index+1); duplicate {
		t.Fatal("duplicate NOTIFY Subscription-State")
	}
	value, ok := field.SubscriptionState()
	if !present || !ok || string(value.State) != state || string(value.Reason) != reason || value.HasExpires != expiry {
		t.Fatalf("NOTIFY Subscription-State = %+v, want state=%s reason=%s hasExpires=%t", value, state, reason, expiry)
	}
	return value
}

func requireNotifierEvent(t *testing.T, request *sip.Message) {
	t.Helper()
	eventField(t, request)
	if got := eventValue(t, request, sip.HeaderEvent); got != notifierEventIdentity {
		t.Fatalf("NOTIFY Event = %q, want %q", got, notifierEventIdentity)
	}
}

func TestNotifierAllocatesRequestedIntervalWithinPackageDefault(t *testing.T) {
	for _, tc := range []struct {
		expires string
		want    uint32
	}{
		{want: 120}, {expires: "150", want: 120}, {expires: "45", want: 45}, {expires: "0", want: 0},
	} {
		t.Run(fmt.Sprintf("Expires=%s", tc.expires), func(t *testing.T) {
			f := newNotifierFixture(t, sipforge.TransactionTimers{}, tc.expires, event.NotifierOptions{})
			usage := f.notifier.Info()
			if usage.State != event.Null || usage.Expires != tc.want || string(usage.Event.Name) != "example" ||
				string(usage.Event.ID) != "CaseSensitive" || usage.Dialog != f.dialog.Info().Key {
				t.Fatalf("unsubmitted notifier = %+v, want Expires=%d", usage, tc.want)
			}
		})
	}
}

func TestNotifierInitialMinimumRejectsShortPositiveDuration(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "30", event.NotifierOptions{MinimumExpires: 60})
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	reply := f.expectResponse(t, 423, 33)
	if got := eventValue(t, reply, sip.HeaderMinExpires); got != "60" {
		t.Fatalf("Min-Expires = %q", got)
	}
	f.initialFinal(t, 423)
	requireQuietSubscribePeer(t, f.peer)
	if got := f.notifier.Info().State; got != event.Terminated {
		t.Fatalf("short initial request left a notifier usage in %v", got)
	}
}

func TestNotifierAcceptsBeforeOrAfterFirstPendingNotify(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprintf("early=%t", early), func(t *testing.T) {
			f := newNotifierFixture(t, sipforge.TransactionTimers{}, "100", event.NotifierOptions{})
			marker, err := sip.BorrowGenericHeader([]byte("X-Notifier-Decision"), []byte("pending authorization"))
			if err != nil {
				t.Fatal(err)
			}
			answer := func() {
				t.Helper()
				if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{
					Reason: "Accepted by package", Headers: []sip.Header{marker}, Expires: 83, HasExpires: true,
				}); err != nil {
					t.Fatal(err)
				}
				reply := f.expectResponse(t, 200, 33)
				requireSubscribeExpiry(t, reply, 83)
				if !strings.HasSuffix(eventValue(t, reply, sip.HeaderContact), ";gr=notifier-fixture>") ||
					string(reply.ReasonPhrase()) != "Accepted by package" {
					t.Fatalf("response lost GRUU or application reason: %+v", reply)
				}
				if _, _, found := reply.FindHeaderByName([]byte("X-Notifier-Decision"), nil, 0); !found {
					t.Fatal("response omitted permitted application header")
				}
				f.initialFinal(t, 200)
			}
			if !early {
				answer()
				if got := f.notifier.Info().State; got != event.Null {
					t.Fatalf("200 alone changed NOTIFY state to %v", got)
				}
			}
			pending := f.submit(t, event.NotifyOptions{State: event.Pending})
			requireNotifierEvent(t, pending)
			state := requireNotifierStateField(t, pending, "pending", "", true)
			if state.Expires == 0 || state.Expires > 100 || !early && state.Expires > 83 {
				t.Fatalf("pending NOTIFY expiry = %d", state.Expires)
			}
			if got := eventValue(t, pending, sip.HeaderContact); got != f.contact {
				t.Fatalf("NOTIFY Contact = %q, want GRUU %q", got, f.contact)
			}
			f.state(t, event.Pending)
			f.replyNotify(t, pending, 202)
			f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 202)
			if early {
				answer()
			}
			if got := f.notifier.Info(); got.State != event.Pending || got.Expires != 83 {
				t.Fatalf("acceptance and pending NOTIFY state = %+v", got)
			}
		})
	}
}

func (f *notifierFixture) accept(t *testing.T, expiry uint32) *sip.Message {
	t.Helper()
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	response := f.expectResponse(t, 200, 33)
	requireSubscribeExpiry(t, response, expiry)
	f.initialFinal(t, 200)
	return response
}

func (f *notifierFixture) establish(t *testing.T, state event.State) *sip.Message {
	t.Helper()
	response := f.accept(t, f.notifier.Info().Expires)
	notification := f.submit(t, event.NotifyOptions{State: state})
	f.state(t, state)
	f.replyNotify(t, notification, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
	return response
}

func TestNotifierAllowsExplicitMediaPolicyRefusal(t *testing.T) {
	f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "Accept: application/json\r\n", event.NotifierOptions{})
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{StatusCode: 202}); err == nil {
		t.Fatal("notifier accepted 202 as a locally generated response")
	}
	requireQuietSubscribePeer(t, f.peer)
	if err := f.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{StatusCode: 406, Reason: "Package uses plain text"}); err != nil {
		t.Fatal(err)
	}
	reply := f.expectResponse(t, 406, 33)
	if string(reply.ReasonPhrase()) != "Package uses plain text" {
		t.Fatalf("package refusal reason = %q", reply.ReasonPhrase())
	}
	f.initialFinal(t, 406)
	requireQuietSubscribePeer(t, f.peer)
	if got := f.notifier.Info().State; got != event.Terminated {
		t.Fatalf("package refusal left a notifier usage in %v", got)
	}
}

func TestNotifierPreparesBodiesAndAppliesStateOnlyAfterSend(t *testing.T) {
	f := newNotifierFixtureWithAccept(t, sipforge.TransactionTimers{}, "90", "", event.NotifierOptions{})
	f.establish(t, event.Pending)
	unsupported, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("json")}, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if bad, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active, Body: unsupported}); err == nil {
		bad.Release()
		t.Fatal("package default format permitted an unrelated media type")
	}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("resource is active"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Active, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	requireNotifierEvent(t, out.Message())
	requireNotifierStateField(t, out.Message(), "active", "", true)
	if got := f.notifier.Info().State; got != event.Pending {
		t.Fatalf("preparing NOTIFY changed usage state to %v", got)
	}
	invalid := f.sendOptions()
	invalid.Client.MaxRetransmissions = -1
	if err := f.notifier.SendNotify(t.Context(), out, invalid); err == nil {
		t.Fatal("NOTIFY accepted a negative retransmission limit")
	}
	if out.Message() == nil || f.notifier.Info().State != event.Pending {
		t.Fatal("failed NOTIFY consumed the draft or changed the notifier state")
	}
	requireQuietSubscribePeer(t, f.peer)
	retained := out.Retain()
	if retained == nil {
		t.Fatal("notification draft could not be retained")
	}
	defer retained.Release()
	if err := f.notifier.SendNotify(t.Context(), out, f.sendOptions()); err != nil {
		t.Fatal(err)
	}
	if out.Message() != nil || retained.Message() == nil {
		t.Fatal("submission did not transfer only the submitted draft reference")
	}
	active := f.expectNotify(t)
	if got := active.Body(); got == nil || string(got.Bytes()) != "resource is active" ||
		eventValue(t, active, sip.HeaderContentType) != "text/plain" {
		t.Fatalf("NOTIFY did not send the package's default format: %v", got)
	}
	f.state(t, event.Active)
	f.replyNotify(t, active, 200)
	f.observe(t, sipforge.TransactionClient, "NOTIFY", sipforge.TransactionReceive, 200)
}

func TestNotifierPreparesWholeSecondExpiryAndTerminalReason(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "1", event.NotifierOptions{})
	f.accept(t, 1)
	pending, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Pending})
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Release()
	if got := requireNotifierStateField(t, pending.Message(), "pending", "", true); got.Expires != 0 {
		t.Fatalf("fractional remainder rounded up on the wire: %+v", got)
	}
	terminal, err := f.notifier.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "timeout"})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Release()
	requireNotifierStateField(t, terminal.Message(), "terminated", "timeout", false)
	if got := f.notifier.Info().State; got != event.Null {
		t.Fatalf("preparing notifications changed usage state to %v", got)
	}
}

func TestNotifierDoesNotRejectLongInitialDurationAsTooShort(t *testing.T) {
	f := newNotifierFixture(t, sipforge.TransactionTimers{}, "3600", event.NotifierOptions{MinimumExpires: 4000})
	f.accept(t, 120)
}
