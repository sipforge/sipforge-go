package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func notifierSubscribeWire(protocol, sentBy, branch, fromTag string, routes ...string) []byte {
	wire := fmt.Appendf(nil, "SUBSCRIBE sip:notifier@example.test SIP/2.0\r\nVia: SIP/2.0/%s %s;branch=%s;rport\r\n"+
		"From: <sip:subscriber@example.test>;tag=%s\r\nTo: <sip:notifier@example.test>\r\n"+
		"Call-ID: notifier-dialog@example.test\r\nCSeq: 314 SUBSCRIBE\r\nContact: <sip:subscriber@client.example.test>\r\n"+
		"Event: example\r\nExpires: 60\r\n", protocol, sentBy, branch, fromTag)
	for _, row := range routes {
		wire = fmt.Appendf(wire, "Record-Route: %s\r\n", row)
	}
	return append(wire, "Content-Length: 0\r\n\r\n"...)
}

type notifierResponseCompletion struct {
	at    time.Time
	err   error
	state DialogState
}

const notifierLocalContact = "<sip:notifier@server.example.test:5085;gr>"

func TestDialogNotifierInitialSubscribeSupportsEarlyNotifyAndFinalReplay(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	peer := newInviteClientTestPeer(t, e, false)
	const (
		contact = notifierLocalContact
		first   = "<sip:edge-a.example.test:5077;lr>"
		second  = "<sip:edge-b.example.test;lr>"
	)
	wire := notifierSubscribeWire("UDP", peer.address.String(), "z9hG4bK-early-notifier", "RemoteSubscriber", first, second)
	wire = bytes.Replace(wire, []byte("From: <sip:subscriber@example.test>"), []byte("From: <sip:subscriber@example.test:5073>"), 1)
	wire = bytes.Replace(wire, []byte("To: <sip:notifier@example.test>"), []byte("To: <sip:notifier@example.test:5074>"), 1)
	peer.write(wire)
	in := statefulResponseTestReceive(t, requests)
	order := make(chan string, 2)
	events := make(chan transactionIndexEvent, 8)
	owner := transactionIndexOwner(events)
	tx, err := e.NewServerTransaction(in, func(tx *Transaction, event TransactionEvent) {
		if event.Kind == TransactionTransmit && event.StatusCode == 200 {
			order <- "transaction"
		}
		owner(tx, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	d, err := e.NewServerSubscribeDialog(in, tx, ServerDialogOptions{ContactText: []byte(contact)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	info := d.Info()
	if info.Role != TransactionServer || info.State != DialogEarly || info.Key.LocalTag == "" ||
		info.Key.RemoteTag != "RemoteSubscriber" || !info.HasRemoteCSeq || info.RemoteCSeq != 314 {
		t.Fatalf("early notifier identity = %+v", info)
	}
	requireDialogIdentityRoutes(t, info, first, second)
	requireDialogIdentityURI(t, info.Target, "sip:subscriber@client.example.test")
	exact, err := in.Clone()
	if err != nil {
		t.Fatal(err)
	}
	defer exact.Release()
	if err := d.CheckNotifierRequest(exact, tx); err != nil {
		t.Fatalf("check cloned initial SUBSCRIBE: %v", err)
	}
	for _, field := range []struct{ original, modified string }{
		{"CSeq: 314 SUBSCRIBE", "CSeq: 315 SUBSCRIBE"},
		{"Call-ID: notifier-dialog@example.test", "Call-ID: other-dialog@example.test"},
		{"tag=RemoteSubscriber", "tag=remotesubscriber"},
		{"To: <sip:notifier@example.test:5074>", "To: <sip:notifier@example.test:5074>;tag=other"},
		{"branch=z9hG4bK-early-notifier", "branch=z9hG4bK-other"},
	} {
		changed := transactionIndexReceived(t, e, bytes.Replace(wire, []byte(field.original), []byte(field.modified), 1))
		if err := d.CheckNotifierRequest(changed, tx); !errors.Is(err, ErrInvalidDialog) {
			t.Fatalf("check initial SUBSCRIBE with %q: %v", field.modified, err)
		}
	}
	other := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = other.Close() })
	if err := d.CheckNotifierRequest(transactionIndexReceived(t, other, wire), tx); !errors.Is(err, ErrInvalidDialog) {
		t.Fatalf("check initial SUBSCRIBE from another endpoint: %v", err)
	}
	if associated := tx.Dialog(); associated == nil {
		t.Fatal("initial server transaction had no dialog")
	} else {
		defer associated.Release()
		if associated.Info().Key != info.Key {
			t.Fatalf("native transaction associated with %+v", associated.Info().Key)
		}
	}

	notify, err := d.PrepareRequest(preparationMethod(t, []byte("NOTIFY")), DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer notify.Release()
	notifyEvents := make(chan transactionIndexEvent, 8)
	notifyTx, err := d.SendRequest(t.Context(), notify, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(notifyEvents))
	if err != nil {
		t.Fatal(err)
	}
	defer notifyTx.Release()
	sent := parseInviteACKFixture(t, peer.read())
	requireDialogIdentityAddress(t, preparedHeader(t, sent, sip.HeaderFrom), sip.HeaderFrom, "sip:notifier@example.test", info.Key.LocalTag)
	requireDialogIdentityAddress(t, preparedHeader(t, sent, sip.HeaderTo), sip.HeaderTo, "sip:subscriber@example.test", info.Key.RemoteTag)
	requireDialogIdentityURI(t, sent.RequestURI(), "sip:subscriber@client.example.test")
	if routes := inviteACKValues(sent, "Route"); len(routes) != 2 || routes[0] != first || routes[1] != second {
		t.Fatalf("early NOTIFY routes = %q", routes)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, notifyEvents), notifyTx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	peer.write(subscriptionDialogReply(t, sent, 200, "", "", ""))
	requireTransactionIndexEvent(t, endpointAwait(t, notifyEvents), notifyTx.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	if d.Info().State != DialogEarly {
		t.Fatal("reply to an early NOTIFY confirmed the notifier dialog")
	}

	completed := make(chan notifierResponseCompletion, 2)
	options := ServerResponseOptions{OnComplete: func(at time.Time, err error) {
		if tx.Info().State != TransactionCompleted || tx.Info().StatusCode != 200 {
			t.Errorf("completion saw transaction %+v, want completed 200", tx.Info())
		}
		order <- "completion"
		completed <- notifierResponseCompletion{at, err, d.Info().State}
	}}
	bad, err := d.PrepareSubscribeResponse(in, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Release()
	row, _, _ := bad.Message().FindHeaderByType(sip.HeaderTo, 0)
	err = bad.Message().ReplaceHeader(row, preparationHeader(t, "To", []byte("<sip:notifier@example.test>;tag=wrong")))
	if err != nil {
		t.Fatal(err)
	}
	if _, pending, err := tx.SendResponseWithOptions(t.Context(), bad, options); pending ||
		!errors.Is(err, ErrInvalidDialog) || bad.Message() == nil {
		t.Fatalf("mutated response send = pending %v, %v", pending, err)
	}
	endpointQuiet(t, completed)

	out, err := d.PrepareSubscribeResponse(in, 200, "Accepted")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	draft, err := out.Message().Clone()
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := tx.SendResponseWithOptions(t.Context(), out, options)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("initial SUBSCRIBE response = %+v, pending %v, %v", result, pending, err)
	}
	finalWire := peer.read()
	final := parseInviteACKFixture(t, finalWire)
	if final.StatusCode() != 200 || preparedTag(t, final, sip.HeaderTo) != info.Key.LocalTag ||
		string(preparedHeader(t, final, sip.HeaderContact).Value()) != contact {
		t.Fatalf("initial final = %s", finalWire)
	}
	requireDialogIdentityAddress(t, preparedHeader(t, final, sip.HeaderFrom), sip.HeaderFrom, "sip:subscriber@example.test", info.Key.RemoteTag)
	requireDialogIdentityAddress(t, preparedHeader(t, final, sip.HeaderTo), sip.HeaderTo, "sip:notifier@example.test", info.Key.LocalTag)
	if routes := inviteACKValues(final, "Record-Route"); len(routes) != 2 || routes[0] != first || routes[1] != second {
		t.Fatalf("initial response Record-Route = %q", routes)
	}
	written := endpointAwait(t, events)
	requireTransactionIndexEvent(t, written, tx.Info().Key, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
	done := endpointAwait(t, completed)
	if done.err != nil || done.at.IsZero() || done.at != written.event.TransmittedAt || done.state != DialogConfirmed {
		t.Fatalf("SUBSCRIBE response completion = %+v for transmit %+v", done, written.event)
	}
	if first, second := endpointAwait(t, order), endpointAwait(t, order); first != "completion" || second != "transaction" {
		t.Fatalf("response observer order = %q, %q", first, second)
	}
	requireTransactionIndexHit(t, e, tx.Info().Key, TransactionCompleted)
	if err := d.CheckNotifierRequest(exact, tx); !errors.Is(err, ErrDialogState) {
		t.Fatalf("check initial SUBSCRIBE after its successful final: %v", err)
	}
	for _, row := range []struct{ sent, changed string }{
		{contact, "<sip:notifier@changed.example.test:5085;gr>"},
		{first, "<sip:edge-a.example.test:5078;lr>"},
	} {
		changed := bytes.Replace(finalWire, []byte(row.sent), []byte(row.changed), 1)
		if err := tx.record.validateSubscribeDialogResponseWire(changed, draft); !errors.Is(err, ErrInvalidDialog) {
			t.Fatalf("wire change %q to %q yielded %v", row.sent, row.changed, err)
		}
	}
	peer.write(wire)
	if replay := peer.read(); !bytes.Equal(replay, finalWire) {
		t.Fatalf("duplicate SUBSCRIBE replay = %s, want exact original %s", replay, finalWire)
	}
	endpointQuiet(t, completed)

	wrongTag := bytes.Replace(wire, []byte("tag=RemoteSubscriber"), []byte("tag=remotesubscriber"), 1)
	peer.write(wrongTag)
	unmatched := statefulResponseTestReceive(t, requests)
	if unmatched.Transaction() != nil {
		t.Fatal("an altered remote tag matched the initial SUBSCRIBE transaction")
	}
	if err := tx.FeedRequest(unmatched); !errors.Is(err, ErrInvalidDialog) {
		t.Fatalf("feeding altered-tag initial SUBSCRIBE = %v", err)
	}
}

func TestDialogNotifierInitialSubscribeContactSecurity(t *testing.T) {
	const secureRoute = "<sips:trusted.example.test;lr>"
	const plainRoute = "<sip:plain.example.test;lr>"
	for _, tt := range []struct {
		name        string
		requestSIPS bool
		peerSIPS    bool
		localSIPS   bool
		routes      []string
		mismatch    bool
	}{
		{name: "secure request URI", requestSIPS: true, peerSIPS: true, routes: []string{plainRoute}, mismatch: true},
		{name: "secure request rejects insecure remote contact", requestSIPS: true, localSIPS: true, mismatch: true},
		{name: "secure top record route", routes: []string{secureRoute}, mismatch: true},
		{name: "secure contact fallback", peerSIPS: true, mismatch: true},
		{name: "plain top route overrides contact fallback", peerSIPS: true, routes: []string{plainRoute, secureRoute}},
		{name: "secure local and remote contact", requestSIPS: true, peerSIPS: true, localSIPS: true, routes: []string{secureRoute}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			wire := notifierSubscribeWire("UDP", "127.0.0.1:5090", "z9hG4bK-contact-security", "subscriber", tt.routes...)
			if tt.requestSIPS {
				wire = bytes.Replace(wire, []byte("SUBSCRIBE sip:"), []byte("SUBSCRIBE sips:"), 1)
			}
			if tt.peerSIPS {
				wire = bytes.Replace(wire, []byte("Contact: <sip:"), []byte("Contact: <sips:"), 1)
			}
			local := []byte("<sip:notifier@server.example.test;gr>")
			if tt.localSIPS {
				local = []byte("<sips:notifier@server.example.test;gr>")
			}
			in := transactionIndexReceived(t, e, wire)
			tx, err := e.NewServerTransaction(in, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Release()
			d, err := e.NewServerSubscribeDialog(in, tx, ServerDialogOptions{ContactText: local})
			if d != nil {
				defer d.Release()
			}
			if tt.mismatch {
				if d != nil || !errors.Is(err, ErrInvalidDialogURI) {
					t.Fatalf("initial dialog = %v, %v, want SIPS Contact validation", d, err)
				}
			} else if err != nil || d == nil || d.Info().State != DialogEarly {
				t.Fatalf("initial dialog = %v, %v, want an early branch", d, err)
			} else if err := d.CheckNotifierRequest(in, tx); err != nil {
				t.Fatalf("check initial SUBSCRIBE in Null: %v", err)
			}
		})
	}
}

func TestDialogNotifierRequiresExplicitContactDespitePeerToGRUU(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	wire := notifierSubscribeWire("UDP", "127.0.0.1:5090", "z9hG4bK-untrusted-gruu", "subscriber")
	wire = bytes.Replace(wire, []byte("To: <sip:notifier@example.test>"), []byte("To: <sip:arbitrary@example.test;gr=untrusted>"), 1)
	in := transactionIndexReceived(t, e, wire)
	tx, err := e.NewServerTransaction(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	branch, err := e.NewServerSubscribeDialog(in, tx, ServerDialogOptions{})
	if branch != nil {
		branch.Release()
		t.Fatal("peer-supplied To GRUU supplied the local Contact")
	}
	if !errors.Is(err, ErrInvalidDialogURI) {
		t.Fatalf("omitted Contact = %v, want invalid dialog URI", err)
	}
	explicit := preparationHeader(t, "Contact", []byte(notifierLocalContact))
	branch, err = e.NewServerSubscribeDialog(in, tx, ServerDialogOptions{Contact: explicit})
	if err != nil {
		t.Fatal(err)
	}
	defer branch.Release()
	if got := string(branch.Info().Contact.Value()); got != notifierLocalContact {
		t.Fatalf("notifier Contact = %q, want %q", got, notifierLocalContact)
	}
}

func TestDialogNotifierReliableFinalCompletionFromTryingOwner(t *testing.T) {
	for _, veto := range []bool{false, true} {
		t.Run(fmt.Sprintf("post_hook_veto_%t", veto), func(t *testing.T) {
			e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
			listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
			peer := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
			rejected := errors.New("fixture vetoes a hook-injected expiry")
			if veto {
				registerEndpointDispatchTest(t, e, Module{
					Name: "notifier-queue-veto",
					TransmitResponse: func(out *SendContext) error {
						if out.Message().StatusCode() == 200 {
							return out.Message().AppendHeader(preparationHeader(t, "Expires", []byte("999")))
						}
						return nil
					},
				})
			}
			tcpEndpointRawWrite(t, peer, notifierSubscribeWire("TCP", peer.LocalAddr().String(), "z9hG4bK-reliable-notifier", "subscriber"))
			in := statefulResponseTestReceive(t, requests)
			completed := make(chan notifierResponseCompletion, 2)
			tx, err := e.NewServerTransaction(in, func(native *Transaction, event TransactionEvent) {
				if event.Kind != TransactionReceive || event.Previous != TransactionNull {
					return
				}
				d, err := e.NewServerSubscribeDialog(event.Receive, native, ServerDialogOptions{ContactText: []byte(notifierLocalContact)})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(d.Release)
				if err := d.CheckNotifierRequest(event.Receive, native); err != nil {
					t.Fatalf("check initial SUBSCRIBE in Trying callback: %v", err)
				}
				out, err := d.PrepareSubscribeResponse(event.Receive, 200, "")
				if err != nil {
					t.Fatal(err)
				}
				defer out.Release()
				result, pending, err := native.SendResponseWithOptions(t.Context(), out, ServerResponseOptions{
					OnComplete: func(at time.Time, err error) { completed <- notifierResponseCompletion{at, err, d.Info().State} },
					ValidateResponse: func(message MessageView) error {
						if len(inviteACKValues(message, "Expires")) != 0 {
							return rejected
						}
						return nil
					},
				})
				if err != nil || !pending || result.Err != nil || out.Message() != nil {
					t.Fatalf("response in Trying callback = %+v, pending %v, %v", result, pending, err)
				}
				if err := d.CheckNotifierRequest(event.Receive, native); !errors.Is(err, ErrDialogState) {
					t.Fatalf("check initial SUBSCRIBE with queued final: %v", err)
				}
				endpointQuiet(t, completed)
			})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Release()
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			done := endpointAwait(t, completed)
			if veto {
				if !errors.Is(done.err, rejected) || !done.at.IsZero() || done.state != DialogEarly {
					t.Fatalf("deferred send failure = %+v", done)
				}
			} else {
				final := parseInviteACKFixture(t, readNonInviteClientStreamMessage(t, peer))
				if done.err != nil || done.at.IsZero() || done.state != DialogConfirmed || final.StatusCode() != 200 {
					t.Fatalf("reliable response completion = %+v, wire status = %d", done, final.StatusCode())
				}
			}
			endpointQuiet(t, completed)
		})
	}
}

func TestDialogNotifierReportsDeferredResponseRouteFailure(t *testing.T) {
	testNotifierDeferredResponse(t, false)
}

func TestDialogNotifierReportsCanceledDeferredResponseOnce(t *testing.T) {
	testNotifierDeferredResponse(t, true)
}

func testNotifierDeferredResponse(t *testing.T, terminate bool) {
	t.Helper()
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	peer := newInviteClientTestPeer(t, e, false)
	destination := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	advertised := udpEndpointTestAddr(destination)
	location := locationTestDeferred(t, e, 1)
	wire := notifierSubscribeWire("UDP", advertised.String(), "z9hG4bK-lookup-failure", "subscriber")
	peer.write(bytes.Replace(wire, []byte(";rport"), nil, 1))
	tx, in, events := nonInviteServerTestRegister(t, e, requests)
	d, err := e.NewServerSubscribeDialog(in, tx, ServerDialogOptions{ContactText: []byte(notifierLocalContact)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	out, err := d.PrepareSubscribeResponse(in, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	completed := make(chan notifierResponseCompletion, 2)
	result, pending, err := tx.SendResponseWithOptions(t.Context(), out, ServerResponseOptions{
		OnComplete: func(at time.Time, err error) { completed <- notifierResponseCompletion{at, err, d.Info().State} },
	})
	if err != nil || !pending || result.Err != nil || out.Message() != nil {
		t.Fatalf("admission while locating response route: %+v, pending %v, %v", result, pending, err)
	}
	call := endpointAwait(t, location)
	if call.target.Host != advertised.Addr().String() || call.target.Port != advertised.Port() {
		t.Fatalf("response route target = %+v, want %v", call.target, advertised)
	}
	endpointQuiet(t, completed)
	failure := errors.New("fixture route failure")
	if terminate {
		if err := tx.Terminate(500); err != nil {
			t.Fatal(err)
		}
		done := endpointAwait(t, completed)
		if !errors.Is(done.err, ErrTransactionState) || !done.at.IsZero() || done.state != DialogTerminated {
			t.Fatalf("canceled response completion = %+v", done)
		}
		call.complete(nil, failure)
		endpointQuiet(t, completed)
		return
	}
	call.complete(nil, failure)
	done := endpointAwait(t, completed)
	if !errors.Is(done.err, failure) || !done.at.IsZero() || done.state != DialogEarly {
		t.Fatalf("asynchronous failure = %+v", done)
	}
	failed := endpointAwait(t, events)
	requireTransactionIndexEvent(t, failed, tx.Info().Key, TransactionTransportFailure, TransactionTrying, TransactionTrying, 0)
	if failed.event.AttemptedStatusCode != 200 || !errors.Is(failed.event.Err, failure) {
		t.Fatalf("transaction failure = %+v", failed.event)
	}
	if err := tx.Terminate(500); err != nil {
		t.Fatal(err)
	}
	if state := d.Info().State; state != DialogTerminated {
		t.Fatalf("failed initial transaction retired with branch state %v", state)
	}
	endpointQuiet(t, completed)
}
