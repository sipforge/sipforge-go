package event_test

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

type liveSubscriberFixture struct {
	endpoint  *sipforge.Endpoint
	service   *event.Service
	dialog    *sipforge.Dialog
	transport *sipforge.Transport
	peer      *net.UDPConn
	sub       *event.Subscriber

	states chan event.StateEvent
	events chan subscriberTransactionObservation
}

type subscriberTransactionObservation struct {
	event sipforge.TransactionEvent
	info  sipforge.TransactionInfo
	state event.State
}

func newLiveSubscriber(t *testing.T, timers sipforge.TransactionTimers, pkg event.Package, options event.SubscriberOptions) *liveSubscriberFixture {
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
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, pkg)
	peer, transport := newSubscribePeer(t, endpoint)
	peerAddress := peer.LocalAddr().String()
	local := fmt.Sprintf("<sip:subscriber@%s>", transport.LocalAddr())
	remote := fmt.Sprintf("<sip:notifier@%s>", peerAddress)
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte(local), RemoteText: []byte(remote), ContactText: []byte(local),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	f := &liveSubscriberFixture{
		endpoint: endpoint, service: service, dialog: dialog, peer: peer, transport: transport,
		states: make(chan event.StateEvent, 64), events: make(chan subscriberTransactionObservation, 64),
	}
	if len(options.Event.Name) == 0 {
		options.Event.Name = []byte(pkg.Name)
	}
	onState, onTransaction := options.OnState, options.OnTransaction
	options.OnState = func(sub *event.Subscriber, changed event.StateEvent) {
		f.states <- changed
		if onState != nil {
			onState(sub, changed)
		}
	}
	options.OnTransaction = func(sub *event.Subscriber, tx *sipforge.Transaction, e sipforge.TransactionEvent) {
		f.events <- subscriberTransactionObservation{event: e, info: tx.Info(), state: sub.Info().State}
		if onTransaction != nil {
			onTransaction(sub, tx, e)
		}
	}
	f.sub, err = service.NewSubscriber(dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.sub.Close)
	return f
}

func (f *liveSubscriberFixture) send(t *testing.T, options event.SubscribeOptions) *sip.Message {
	t.Helper()
	out, err := f.sub.PrepareSubscribe(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.sub.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{
		Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(),
	}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	return f.readMethod(t, "SUBSCRIBE")
}

func (f *liveSubscriberFixture) readMethod(t *testing.T, method string) *sip.Message {
	t.Helper()
	for range 8 {
		_, msg := subscribePeerRead(t, f.peer, f.transport.LocalAddr())
		if msg.IsRequest() && string(msg.Method().Token()) == method {
			return msg
		}
		if msg.IsRequest() || msg.StatusCode() >= 200 {
			t.Fatalf("unexpected SIP packet while waiting for %s: method %s, status %d", method, msg.Method().Token(), msg.StatusCode())
		}
	}
	t.Fatalf("no %s request", method)
	return nil
}

func (f *liveSubscriberFixture) readFinal(t *testing.T, code int, cseq string) []byte {
	t.Helper()
	for range 8 {
		wire, msg := subscribePeerRead(t, f.peer, f.transport.LocalAddr())
		if !msg.IsRequest() && msg.StatusCode() < 200 {
			continue
		}
		if msg.IsRequest() || msg.StatusCode() != code || eventValue(t, msg, sip.HeaderCSeq) != cseq {
			t.Fatalf("unexpected SIP packet: got %q; want %d responding to %s", wire, code, cseq)
		}
		return wire
	}
	t.Fatalf("no final response to %s", cseq)
	return nil
}

// The peer can read a UDP response before the endpoint releases its write slot.
// The server transaction's final state confirms that the send has settled.
func waitForServerFinal(t *testing.T, endpoint *sipforge.Endpoint, key sipforge.TransactionKey, status int) {
	t.Helper()
	settled := time.NewTicker(time.Millisecond)
	defer settled.Stop()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for {
		if tx := endpoint.FindTransaction(key); tx != nil {
			info := tx.Info()
			tx.Release()
			if info.State == sipforge.TransactionCompleted && info.StatusCode == status {
				return
			}
		}
		select {
		case <-settled.C:
		case <-deadline.C:
			t.Fatalf("server transaction did not complete with %d", status)
		}
	}
}

func (f *liveSubscriberFixture) respond(t *testing.T, request *sip.Message, code int, remoteTag, extra string) {
	t.Helper()
	to := eventValue(t, request, sip.HeaderTo)
	if remoteTag != "" && !strings.Contains(to, ";tag=") {
		to += ";tag=" + remoteTag
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d Test Response\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		code, eventValue(t, request, sip.HeaderVia), eventValue(t, request, sip.HeaderFrom), to,
		eventValue(t, request, sip.HeaderCallID), eventValue(t, request, sip.HeaderCSeq), extra)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), wire)
}

func (f *liveSubscriberFixture) notify(t *testing.T, request *sip.Message, branch string, seq int, fields, body string) []byte {
	t.Helper()
	return f.notifyFrom(t, request, branch, seq, fields, body, f.peer.LocalAddr().(*net.UDPAddr).AddrPort())
}

func (f *liveSubscriberFixture) notifyFrom(t *testing.T, request *sip.Message, branch string, seq int, fields, body string, contact netip.AddrPort) []byte {
	t.Helper()
	from := fmt.Sprintf("<sip:notifier@%s>;tag=%s", f.peer.LocalAddr(), branch)
	wire := fmt.Appendf(nil, "NOTIFY sip:subscriber@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-62-%s-%d;rport\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\nContact: <sip:contact-%s@%s>\r\n%sContent-Length: %d\r\n\r\n%s",
		f.transport.LocalAddr(), f.peer.LocalAddr(), branch, seq, from, eventValue(t, request, sip.HeaderFrom),
		eventValue(t, request, sip.HeaderCallID), seq, branch, contact, fields, len(body), body)
	subscribePeerWrite(t, f.peer, f.transport.LocalAddr(), wire)
	return wire
}

func (f *liveSubscriberFixture) state(t *testing.T, want event.State) event.StateEvent {
	t.Helper()
	changed := waitEventValue(t, f.states)
	if changed.State != want {
		t.Fatalf("subscriber state transition = %+v, want state %v", changed, want)
	}
	return changed
}

func (f *liveSubscriberFixture) txEvent(t *testing.T, role sipforge.TransactionRole, method string, kind sipforge.TransactionEventKind, code int) subscriberTransactionObservation {
	t.Helper()
	return f.matchTransactionEvent(t, role, method, kind, code, "")
}

func (f *liveSubscriberFixture) notifyTransmitted(t *testing.T, tag string, sequence int) {
	t.Helper()
	branch := fmt.Sprintf("z9hG4bK-62-%s-%d", tag, sequence)
	f.matchTransactionEvent(t, sipforge.TransactionServer, "NOTIFY", sipforge.TransactionTransmit, 200, branch)
}

func (f *liveSubscriberFixture) matchTransactionEvent(t *testing.T, role sipforge.TransactionRole, method string,
	kind sipforge.TransactionEventKind, code int, branch string) subscriberTransactionObservation {
	t.Helper()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for {
		select {
		case got := <-f.events:
			if got.info.Role == role && string(got.info.Method.Token()) == method && got.event.Kind == kind &&
				got.event.StatusCode == code && (branch == "" || got.info.Branch == branch) {
				return got
			}
		case <-deadline.C:
			t.Fatalf("no transaction event: role=%v method=%s kind=%v code=%d branch=%q", role, method, kind, code, branch)
		}
	}
}

func (f *liveSubscriberFixture) earlyFields(t *testing.T, request *sip.Message, state string) string {
	t.Helper()
	return "Event: " + eventValue(t, request, sip.HeaderEvent) + "\r\nSubscription-State: " + state + "\r\n"
}

func TestSubscriberInitialResponseAndNotificationOrdering(t *testing.T) {
	for _, order := range []struct {
		name      string
		early     bool
		finalCode int
	}{
		{name: "ordinary success before notification", finalCode: 200},
		{name: "legacy success before notification", finalCode: 202},
		{name: "notification first followed by legacy success", early: true, finalCode: 202},
	} {
		t.Run(order.name, func(t *testing.T) {
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
			request := f.send(t, event.SubscribeOptions{})
			f.state(t, event.Sent)
			f.respond(t, request, 180, "provisional", "")
			provisional := f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 180)
			if provisional.state != event.Sent || f.sub.Info().State != event.Sent {
				t.Fatalf("provisional response changed state: callback=%v current=%v", provisional.state, f.sub.Info().State)
			}
			sendNotification := func() {
				f.notify(t, request, "notifier", 1, f.earlyFields(t, request, "pending;expires=60"), "")
				f.readFinal(t, 200, "1 NOTIFY")
				f.state(t, event.Pending)
			}
			if order.early {
				sendNotification()
			}
			f.respond(t, request, order.finalCode, "notifier", "Expires: 60\r\n")
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, order.finalCode)
			if !order.early {
				f.state(t, event.Accepted)
				sendNotification()
			}
			info := f.sub.Info()
			if info.State != event.Pending || info.Dialog.RemoteTag != "notifier" || info.Expires != 60 {
				t.Fatalf("final pending subscription = %+v", info)
			}
		})
	}
}

func TestSubscriberInitialFailureExposesSIPOutcome(t *testing.T) {
	for _, code := range []int{401, 423, 481} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
			request := f.send(t, event.SubscribeOptions{})
			f.state(t, event.Sent)
			f.respond(t, request, code, "failure", "")
			outcome := f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, code)
			if outcome.event.Err != nil {
				t.Fatalf("wire failure was reported as transport error: %v", outcome.event.Err)
			}
			f.state(t, event.Terminated)
		})
	}
}

func TestSubscriberRetriesDigestChallengeWithoutChangingUsage(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
	client, err := auth.NewDigestClient(auth.DigestClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	err = client.SetCredentials([]auth.DigestCredential{
		{Username: "test-subscriber", Realm: "subscription.test", Password: []byte("fixture-password")},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.sub.PrepareSubscribe(event.SubscribeOptions{Expires: 53, HasExpires: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.sub.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{
		Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(), Digest: client,
	}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	request := f.readMethod(t, "SUBSCRIBE")
	f.state(t, event.Sent)
	f.respond(t, request, 401, "challenge", `WWW-Authenticate: Digest realm="subscription.test", nonce="local-fixture", algorithm=SHA-256, qop="auth"`+"\r\n")
	challenge := f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 401)
	if challenge.event.Err != nil {
		t.Fatalf("handled challenge reported transport error: %v", challenge.event.Err)
	}
	retry := f.readMethod(t, "SUBSCRIBE")
	requireSubscribeExpiry(t, retry, 53)
	for _, field := range []sip.HeaderType{sip.HeaderCallID, sip.HeaderEvent, sip.HeaderFrom} {
		if got, want := eventValue(t, retry, field), eventValue(t, request, field); got != want {
			t.Fatalf("Digest retry changed usage header: got %q want %q", got, want)
		}
	}
	var first, second uint32
	if _, err := fmt.Sscanf(eventValue(t, request, sip.HeaderCSeq), "%d SUBSCRIBE", &first); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscanf(eventValue(t, retry, sip.HeaderCSeq), "%d SUBSCRIBE", &second); err != nil {
		t.Fatal(err)
	}
	if second <= first || eventValue(t, retry, sip.HeaderVia) == eventValue(t, request, sip.HeaderVia) {
		t.Fatalf("Digest retry did not get a fresh transaction: initial CSeq=%d retry=%d", first, second)
	}
	auth := eventValue(t, retry, sip.HeaderAuthorization)
	if !strings.HasPrefix(auth, "Digest ") || !strings.Contains(auth, `nonce="local-fixture"`) {
		t.Fatalf("Digest retry did not select the offered challenge: %q", auth)
	}
	f.respond(t, retry, 200, "same", "Expires: 53\r\n")
	f.state(t, event.Accepted)
	f.notify(t, retry, "same", 1, f.earlyFields(t, retry, "active;expires=50"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
}

func TestSubscriberInitialTransactionReportsLocalTimeout(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 20 * time.Millisecond, TD: 80 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
	f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	failure := f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionProtocolTimer, 408)
	if !errors.Is(failure.event.Err, sipforge.ErrTransactionTimeout) {
		t.Fatalf("local timeout transaction outcome = %+v", failure.event)
	}
	if stopped := f.state(t, event.Terminated); stopped.Reason != "timeout" || !errors.Is(stopped.Err, sipforge.ErrTransactionTimeout) {
		t.Fatalf("local timeout state transition = %+v", stopped)
	}
}
