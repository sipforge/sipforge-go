package mwi_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/mwi"
	"github.com/sipforge/sipforge-go/sip"
)

type notifierTransactionResult struct {
	receiver *mwi.Notifier
	code     int
}

type notifierAllocation struct {
	notifier *mwi.Notifier
	dialog   *sipforge.Dialog
	tx       *sipforge.Transaction
	reject   *sipforge.SendContext
	written  <-chan int
	results  <-chan notifierTransactionResult
	err      error
}

type mwiServer struct {
	peer    *mwiPeer
	route   event.NotifySendOptions
	created <-chan notifierAllocation
}

func newMWIServer(t *testing.T, options mwi.NotifierOptions) mwiServer {
	t.Helper()
	p := newMWIPeer(t)
	route := event.NotifySendOptions{Transport: p.transport, Peer: p.address()}
	created := make(chan notifierAllocation, 8)
	options.NotifySend = route
	eventService(t, p, event.ServiceOptions{OnSubscribe: func(service *event.Service, in *sipforge.ReceiveContext) bool {
		message := in.Message()
		for i := range message.HeaderCount() {
			header, _ := message.HeaderAt(i)
			if header.Type() == sip.HeaderTo {
				address, _ := header.Address()
				if _, tagged := address.Tag(); tagged {
					return false
				}
			}
		}
		written := make(chan int, 4)
		results := make(chan notifierTransactionResult, 8)
		result := notifierAllocation{written: written, results: results}
		result.err = func() error {
			var err error
			result.tx, err = p.endpoint.NewServerTransaction(in, func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
				if change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 {
					written <- change.StatusCode
				}
			})
			if err != nil {
				return err
			}
			if err := result.tx.FeedRequest(in); err != nil {
				return err
			}
			result.dialog, err = p.endpoint.NewServerSubscribeDialog(in, result.tx, sipforge.ServerDialogOptions{
				ContactText: fmt.Appendf(nil, "<sip:mailbox@%s;gr=mwi-fixture>", p.transport.LocalAddr()),
			})
			if err != nil {
				return err
			}
			settings := options
			settings.OnTransaction = func(notifier *mwi.Notifier, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
				if tx != nil && change.Kind == sipforge.TransactionReceive && change.StatusCode >= 200 &&
					string(tx.Info().Method.Token()) == "NOTIFY" {
					results <- notifierTransactionResult{notifier, change.StatusCode}
				}
				if options.OnTransaction != nil {
					options.OnTransaction(notifier, tx, change)
				}
			}
			result.notifier, err = mwi.NewNotifier(service, result.dialog, in, result.tx, settings)
			var admission *mwi.AdmissionError
			if errors.As(err, &admission) {
				draft, draftErr := p.endpoint.NewResponse(in, admission.StatusCode, "")
				if draftErr != nil {
					return errors.Join(err, draftErr)
				}
				result.reject = draft
			}
			return err
		}()
		created <- result
		return true
	}})
	return mwiServer{p, route, created}
}

func (f mwiServer) subscribe(t *testing.T, id string, seq int, to, expires, accept string) {
	t.Helper()
	p := f.peer
	target := fmt.Sprintf("sip:mailbox@%s", p.transport.LocalAddr())
	if to == "" {
		to = "<" + target + ">"
	} else {
		target += ";gr=mwi-fixture"
	}
	fields := ""
	if expires != "" {
		fields += "Expires: " + expires + "\r\n"
	}
	if accept != "" {
		fields += "Accept: " + accept + "\r\n"
	}
	p.write(t, fmt.Appendf(nil, "SUBSCRIBE %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-mwi-server-%s-%d;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:remote@%s>;tag=subscriber-%s\r\nTo: %s\r\n"+
		"Call-ID: mwi-server-%s@example.test\r\nCSeq: %d SUBSCRIBE\r\nContact: <sip:remote@%s>\r\n"+
		"Event: message-summary;id=%s\r\n%sContent-Length: 0\r\n\r\n",
		target, p.address(), id, seq, p.address(), id, to, id, seq, p.address(), id, fields))
}

func (f mwiServer) initial(t *testing.T, id, expires, accept string) notifierAllocation {
	t.Helper()
	f.subscribe(t, id, 10, "", expires, accept)
	usage := awaitValue(t, f.created)
	if usage.tx != nil {
		t.Cleanup(usage.tx.Release)
	}
	if usage.dialog != nil {
		t.Cleanup(usage.dialog.Release)
	}
	if usage.notifier != nil {
		t.Cleanup(usage.notifier.Close)
	}
	return usage
}

func (f mwiServer) accept(t *testing.T, a notifierAllocation, expires string) *sip.Message {
	t.Helper()
	if a.err != nil || a.notifier == nil {
		t.Fatalf("initial notifier allocation = %v", a.err)
	}
	if err := a.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	response := f.peer.final(t, 200, "10 SUBSCRIBE")
	if got := headerValue(t, response, sip.HeaderExpires); got != expires {
		t.Fatalf("initial grant = %q, want %q", got, expires)
	}
	if got := awaitValue(t, a.written); got != 200 {
		t.Fatalf("initial response write = %d", got)
	}
	return response
}

func summaryContent(body string) *mwi.Content {
	return &mwi.Content{MediaType: sip.MediaType{Type: []byte("application"), Subtype: []byte("simple-message-summary")}, Bytes: []byte(body)}
}

func prepare(t *testing.T, n *mwi.Notifier, opts mwi.NotifyOptions) *sipforge.SendContext {
	t.Helper()
	draft, err := n.PrepareNotify(opts)
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func (f mwiServer) send(t *testing.T, n *mwi.Notifier, draft *sipforge.SendContext) *sip.Message {
	t.Helper()
	if err := n.SendNotify(t.Context(), draft, f.route); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	return f.peer.request(t, "NOTIFY")
}

func (f mwiServer) ack(t *testing.T, usage notifierAllocation, request *sip.Message) {
	t.Helper()
	f.peer.reply(t, request, headerValue(t, request, sip.HeaderTo), "")
	if result := awaitValue(t, usage.results); result.receiver != usage.notifier || result.code != 200 {
		t.Fatalf("NOTIFY final result = %+v on %p", result, usage.notifier)
	}
}

func requireTerminal(t *testing.T, m *sip.Message) {
	t.Helper()
	if actual := headerValue(t, m, sip.HeaderSubscriptionState); actual != "terminated;reason=timeout" {
		t.Fatalf("terminal Subscription-State = %q", actual)
	}
}

func TestMWINotifierAdmissionAndInitialGrants(t *testing.T) {
	for _, test := range []struct {
		id, expires, accept string
		want                uint32
	}{
		{"absent", "", "", 3600},
		{"cap", "7200", summaryMedia, 3600},
		{"small", "120", summaryMedia, 120},
		{"zero", "0", "", 0},
	} {
		t.Run(test.id, func(t *testing.T) {
			f := newMWIServer(t, mwi.NotifierOptions{})
			usage := f.initial(t, test.id, test.expires, test.accept)
			if usage.err != nil || usage.notifier == nil {
				t.Fatalf("admission error = %v", usage.err)
			}
			if info := usage.notifier.Info(); info.Expires != test.want || info.State != event.Null {
				t.Fatalf("initial notifier info = %+v", info)
			}
		})
	}
	t.Run("incompatible media leaves response with application", func(t *testing.T) {
		f := newMWIServer(t, mwi.NotifierOptions{})
		usage := f.initial(t, "refused", "120", "text/plain")
		draft := usage.reject
		defer func() {
			if draft != nil {
				draft.Release()
			}
		}()
		var admission *mwi.AdmissionError
		if usage.notifier != nil || !errors.As(usage.err, &admission) || admission.StatusCode != 406 || draft == nil {
			t.Fatalf("incompatible admission = %v, draft %v", usage.err, usage.reject)
		}
		f.peer.expectQuiet(t)
		result, _, err := usage.tx.SendResponse(t.Context(), draft)
		if err == nil {
			draft = nil
		}
		if err != nil || result.Err != nil {
			t.Fatalf("send application rejection: %v, %v", err, result.Err)
		}
		f.peer.final(t, 406, "10 SUBSCRIBE")
		if got := awaitValue(t, usage.written); got != 406 {
			t.Fatalf("application refusal wrote %d", got)
		}
	})
}

func TestMWINotifierPreparationOwnsAndRemembersContent(t *testing.T) {
	states := make(chan event.StateEvent, 16)
	f := newMWIServer(t, mwi.NotifierOptions{OnState: func(_ *mwi.Notifier, change event.StateEvent) { states <- change }})
	first := f.initial(t, "first", "120", summaryMedia)
	initial := f.accept(t, first, "120")
	f.peer.expectQuiet(t)
	if first.notifier.Info().State != event.Null {
		t.Fatal("initial acceptance changed the notification state")
	}
	second := f.initial(t, "second", "120", "")
	f.accept(t, second, "120")
	n := first.notifier
	pending := f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Pending, Content: summaryContent(waitingGroup)}))
	requireBody(t, pending, summaryMedia, waitingGroup)
	awaitState(t, states, event.Pending)
	f.ack(t, first, pending)

	source := summaryContent(waitingPlain)
	active := prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: source})
	clear(source.Bytes)
	clear(source.MediaType.Subtype)
	requireBody(t, active.Message(), summaryMedia, waitingPlain)
	if n.Info().State != event.Pending {
		t.Fatal("active draft changed pending state")
	}
	request := f.send(t, n, active)
	if got := headerValue(t, request, sip.HeaderEvent); got != "message-summary;id=first" {
		t.Fatalf("wire Event = %q", got)
	}
	requireBody(t, request, summaryMedia, waitingPlain)
	awaitState(t, states, event.Active)
	select {
	case premature := <-first.results:
		t.Fatalf("transaction reported a final before peer response: %+v", premature)
	default:
	}
	f.ack(t, first, request)

	for _, item := range []struct {
		notifier *mwi.Notifier
		content  string
	}{
		{first.notifier, waitingEmpty},
		{second.notifier, waitingGroup},
	} {
		stored := summaryContent(item.content)
		draft := prepare(t, item.notifier, mwi.NotifyOptions{State: event.Terminated, Reason: "timeout", Content: stored})
		clear(stored.Bytes)
		clear(stored.MediaType.Type)
		requireTerminal(t, draft.Message())
		requireBody(t, draft.Message(), summaryMedia, item.content)
		draft.Release()
		for _, state := range []event.State{event.Null, event.Active} {
			reuse := prepare(t, item.notifier, mwi.NotifyOptions{State: state})
			requireBody(t, reuse.Message(), summaryMedia, item.content)
			reuse.Release()
		}
	}
	f.peer.expectQuiet(t)
	if n.Info().State != event.Active || second.notifier.Info().State != event.Null {
		t.Fatal("discarded preparation changed usage state")
	}

	alternate := &mwi.Content{MediaType: sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, Bytes: []byte("unsupported on this usage")}
	draft := prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: alternate})
	requireBody(t, draft.Message(), "text/plain", "unsupported on this usage")
	if err := n.SendNotify(t.Context(), draft, f.route); err == nil {
		t.Fatal("send accepted a type excluded by the current offer")
	}
	draft.Release()
	f.peer.expectQuiet(t)

	replacement := prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingEmpty)})
	replacement.Release()
	to := headerValue(t, initial, sip.HeaderTo)
	f.subscribe(t, "first", 11, to, "120", summaryMedia)
	f.peer.final(t, 200, "11 SUBSCRIBE")
	confirmation := f.peer.request(t, "NOTIFY")
	requireBody(t, confirmation, summaryMedia, waitingEmpty)
	f.ack(t, first, confirmation)

	f.subscribe(t, "first", 12, to, "0", summaryMedia)
	zero := f.peer.final(t, 200, "12 SUBSCRIBE")
	if headerValue(t, zero, sip.HeaderExpires) != "0" {
		t.Fatal("removal response carried a nonzero grant")
	}
	terminal := f.peer.request(t, "NOTIFY")
	requireTerminal(t, terminal)
	requireBody(t, terminal, summaryMedia, waitingEmpty)
	awaitState(t, states, event.Terminated)
	f.ack(t, first, terminal)
	f.subscribe(t, "first", 13, to, "120", summaryMedia)
	f.peer.final(t, 481, "13 SUBSCRIBE")
}

func TestMWIDefaultFetchAndApplicationEligibleSummaryReuse(t *testing.T) {
	t.Run("one-time fetch", func(t *testing.T) {
		f := newMWIServer(t, mwi.NotifierOptions{})
		usage := f.initial(t, "fetch", "0", "")
		if usage.err != nil {
			t.Fatal(usage.err)
		}
		stored := prepare(t, usage.notifier, mwi.NotifyOptions{State: event.Terminated, Reason: "timeout", Content: summaryContent(waitingGroup)})
		requireTerminal(t, stored.Message())
		stored.Release()
		f.accept(t, usage, "0")
		terminal := f.peer.request(t, "NOTIFY")
		requireTerminal(t, terminal)
		requireBody(t, terminal, summaryMedia, waitingGroup)
		f.ack(t, usage, terminal)
	})
	t.Run("one-time message details excluded on refresh and natural expiry", func(t *testing.T) {
		f := newMWIServer(t, mwi.NotifierOptions{})
		usage := f.initial(t, "new-details", "120", "")
		response := f.accept(t, usage, "120")
		to := headerValue(t, response, sip.HeaderTo)
		n := usage.notifier
		initial := f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingGroup)}))
		requireBody(t, initial, summaryMedia, waitingGroup)
		f.ack(t, usage, initial)

		// The application selects which fields to disclose for the new item.
		// Existing messages contribute to the count without details.
		const recent = waitingGroup + "\r\nFrom: <sip:caller@example.test>\r\nX-Message-Ref: new-item-41\r\n"
		update := f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(recent)}))
		requireBody(t, update, summaryMedia, recent)
		f.ack(t, usage, update)
		replacement := prepare(t, n, mwi.NotifyOptions{Content: summaryContent(waitingGroup)})
		replacement.Release()
		f.peer.expectQuiet(t)
		f.subscribe(t, "new-details", 11, to, "1", summaryMedia)
		res := f.peer.final(t, 200, "11 SUBSCRIBE")
		if actual := headerValue(t, res, sip.HeaderExpires); actual != "1" {
			t.Fatalf("short refresh grant = %q", actual)
		}
		confirmed := f.peer.request(t, "NOTIFY")
		requireBody(t, confirmed, summaryMedia, waitingGroup)
		if state := headerValue(t, confirmed, sip.HeaderSubscriptionState); !strings.HasPrefix(state, "active;") {
			t.Fatalf("refresh state = %q", state)
		}
		f.ack(t, usage, confirmed)
		terminal := f.peer.request(t, "NOTIFY")
		requireTerminal(t, terminal)
		requireBody(t, terminal, summaryMedia, waitingGroup)
		f.ack(t, usage, terminal)
	})
}

func TestMWINotifierDelegatedRefreshAndTerminalConfirmation(t *testing.T) {
	callbacks := make(chan error, 4)
	routes := make(chan event.NotifySendOptions, 1)
	ctx := t.Context()
	f := newMWIServer(t, mwi.NotifierOptions{
		OnRefresh: func(n *mwi.Notifier, ev event.RefreshEvent) event.SubscribeResponse {
			route := <-routes
			routes <- route
			opts := mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingPlain)}
			if ev.RequestedExpires == 0 {
				opts = mwi.NotifyOptions{State: event.Terminated, Reason: "timeout", Content: summaryContent(waitingEmpty)}
			}
			draft, err := n.PrepareNotify(opts)
			if err == nil {
				err = n.SendNotify(ctx, draft, route)
				if err != nil {
					draft.Release()
				}
			}
			callbacks <- err
			header, headerErr := sip.NewGenericHeader([]byte("X-MWI-Confirmation"), []byte("application"))
			if headerErr != nil {
				callbacks <- headerErr
			}
			return event.SubscribeResponse{HasExpires: true, Expires: 90, Headers: []sip.Header{header}}
		},
	})
	routes <- f.route
	usage := f.initial(t, "delegated", "120", summaryMedia)
	initial := f.accept(t, usage, "120")
	n := usage.notifier
	f.ack(t, usage, f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingGroup)})))
	to := headerValue(t, initial, sip.HeaderTo)
	for _, test := range []struct {
		seq                      int
		interval, grant, content string
	}{
		{11, "120", "90", waitingPlain},
		{12, "0", "0", waitingEmpty},
	} {
		f.subscribe(t, "delegated", test.seq, to, test.interval, summaryMedia)
		res := f.peer.final(t, 200, fmt.Sprintf("%d SUBSCRIBE", test.seq))
		if err := awaitValue(t, callbacks); err != nil {
			t.Fatalf("stage delegated confirmation: %v", err)
		}
		if headerValue(t, res, sip.HeaderExpires) != test.grant || namedHeader(res, "X-MWI-Confirmation") != "application" {
			t.Fatal("refresh response lost application metadata or constrained grant")
		}
		notify := f.peer.request(t, "NOTIFY")
		requireBody(t, notify, summaryMedia, test.content)
		if test.interval == "0" {
			requireTerminal(t, notify)
		}
		f.ack(t, usage, notify)
		f.peer.expectQuiet(t)
	}
}

func namedHeader(message *sip.Message, name string) string {
	_, h, _ := message.FindHeaderByName([]byte(name), nil, 0)
	return string(h.Value())
}

func TestMWINotifierDelegatedTimeoutAndSilentLocalTermination(t *testing.T) {
	t.Run("application timeout", func(t *testing.T) {
		expiry := make(chan *mwi.Notifier, 2)
		f := newMWIServer(t, mwi.NotifierOptions{OnTimeout: func(n *mwi.Notifier) { expiry <- n }})
		usage := f.initial(t, "timeout", "120", "")
		f.accept(t, usage, "120")
		n := usage.notifier
		f.ack(t, usage, f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingGroup)})))
		if err := n.SetTimeout(10 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if got := awaitValue(t, expiry); got != n {
			t.Fatal("timeout callback lost its usage")
		}
		f.peer.expectQuiet(t)
		terminal := f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Terminated, Reason: "timeout", Content: summaryContent(waitingEmpty)}))
		requireTerminal(t, terminal)
		requireBody(t, terminal, summaryMedia, waitingEmpty)
		f.ack(t, usage, terminal)
	})
	for _, report := range []bool{false, true} {
		t.Run(fmt.Sprintf("locally report=%t", report), func(t *testing.T) {
			states := make(chan event.StateEvent, 8)
			f := newMWIServer(t, mwi.NotifierOptions{OnState: func(_ *mwi.Notifier, ev event.StateEvent) { states <- ev }})
			usage := f.initial(t, "locally", "120", summaryMedia)
			f.accept(t, usage, "120")
			n := usage.notifier
			f.ack(t, usage, f.send(t, n, prepare(t, n, mwi.NotifyOptions{State: event.Active, Content: summaryContent(waitingGroup)})))
			awaitState(t, states, event.Active)
			n.Terminate(report)
			n.Terminate(report)
			if n.Info().State != event.Terminated {
				t.Fatalf("local ending left state %v", n.Info().State)
			}
			if report {
				awaitState(t, states, event.Terminated)
			}
			f.peer.expectQuiet(t)
			select {
			case unexpected := <-states:
				t.Fatalf("unexpected local state callback %+v", unexpected)
			default:
			}
		})
	}
}
