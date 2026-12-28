package endpoint

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogSubscriptionBranchesUseAcceptedNotifyRoutes(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	basis := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:subscriber@example.test>"), RemoteText: []byte("<sip:watch@example.test>"),
	})
	if err := basis.SetUDPTransport(peer.transport); err != nil {
		t.Fatal(err)
	}
	options := DialogSendOptions{Peer: peer.address}
	initial := basis.Info()
	out, err := basis.PrepareInitialSubscribe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(out.Release)
	if tx, err := basis.SendRequest(t.Context(), out, options, nil); tx != nil || !errors.Is(err, ErrDialogState) {
		t.Fatalf("ordinary send on initial dialog = %v, %v", tx, err)
	}
	events := make(chan transactionIndexEvent, 16)
	subscribe, err := basis.SendInitialSubscribe(t.Context(), out, options, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscribe.Release)
	sent := parseInviteACKFixture(t, peer.read())
	if string(sent.Method().Token()) != "SUBSCRIBE" || preparedTag(t, sent, sip.HeaderTo) != "" ||
		preparedCSeq(t, sent) != initial.NextLocalCSeq || out.Message() != nil {
		t.Fatalf("unexpected admitted initial SUBSCRIBE: %s", sent.Method().Token())
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), subscribe.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	peer.write(subscriptionDialogReply(t, sent, 100, "", "", ""))
	requireTransactionIndexEvent(t, endpointAwait(t, events), subscribe.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 100)

	type notificationResult struct {
		branch *Dialog
		err    error
	}
	notified := make(chan notificationResult, 4)
	const (
		firstTarget    = "sip:first@first-device.example.test"
		secondTarget   = "sip:second@second-device.example.test"
		newFirstTarget = "sip:first@new-device.example.test"
		rejectTarget   = "sip:first@rejected-device.example.test"
		firstRoute     = "<sip:first-edge.example.test;lr>"
		secondRoute    = "<sip:second-edge.example.test;lr>"
		ignoredRoute   = "<sip:ignored-edge.example.test;lr>"
	)
	registerEndpointDispatchTest(t, e, Module{
		Name: "subscriber-notify-wire-test",
		ReceiveRequest: func(in *ReceiveContext) bool {
			if string(in.Message().Method().Token()) != "NOTIFY" {
				return false
			}
			key, err := in.DialogKey()
			if err != nil {
				notified <- notificationResult{err: err}
				return true
			}
			known := e.FindDialog(key)
			if known != nil {
				defer known.Release()
			} else if err := basis.CheckSubscriberNotify(in); err != nil {
				notified <- notificationResult{err: err}
				return true
			}
			sequence := preparedCSeq(t, in.message)
			status := 200
			if sequence == 43 {
				status = 403
			}
			var result TransportSendResult
			var pending bool
			if sequence == 42 {
				tx, registerErr := e.NewServerTransaction(in, nil)
				if registerErr != nil {
					notified <- notificationResult{err: registerErr}
					return true
				}
				defer tx.Release()
				out, responseErr := e.NewResponse(in, status, "")
				if responseErr != nil {
					notified <- notificationResult{err: responseErr}
					return true
				}
				defer out.Release()
				err = tx.FeedRequest(in)
				if err == nil {
					result, pending, err = tx.SendResponse(t.Context(), out)
				}
			} else {
				result, pending, err = e.RespondStateful(t.Context(), in, status, "", nil, nil, StatefulResponseOptions{})
			}
			if err == nil && (pending || result.Err != nil) {
				err = errors.Join(fmt.Errorf("NOTIFY response delayed or failed: pending=%v", pending), result.Err)
			}
			var branch *Dialog
			if err == nil && known == nil {
				branch, err = basis.EstablishSubscriberDialog(in)
			}
			notified <- notificationResult{branch, err}
			return true
		},
	})
	notify := func(tag string, sequence uint32, target string, status int, routes ...string) *Dialog {
		t.Helper()
		wire := fmt.Appendf(nil, "NOTIFY sip:subscriber@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s-%d\r\n"+
			"From: <sip:watch@example.test>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n"+
			"Contact: <%s>\r\nEvent: presence\r\nSubscription-State: active;expires=60\r\n",
			peer.address, tag, sequence, tag, preparedHeader(t, sent, sip.HeaderFrom).Value(), initial.Key.CallID, sequence, target)
		for _, route := range routes {
			wire = fmt.Appendf(wire, "Record-Route: %s\r\n", route)
		}
		peer.write(append(wire, "Content-Length: 0\r\n\r\n"...))
		if got := parseInviteACKFixture(t, peer.read()); got.StatusCode() != status {
			t.Fatalf("NOTIFY response = %d, want %d", got.StatusCode(), status)
		}
		result := endpointAwait(t, notified)
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.branch != nil {
			t.Cleanup(result.branch.Release)
		}
		return result.branch
	}
	first := notify("first-branch", 41, firstTarget, 200, firstRoute, secondRoute)
	if first == nil {
		t.Fatal("first accepted NOTIFY did not create its branch")
	}
	peer.write(subscriptionDialogReply(t, sent, 200, "response-only", rejectTarget, ignoredRoute))
	requireTransactionIndexEvent(t, endpointAwait(t, events), subscribe.Info().Key, TransactionReceive, TransactionProceeding, TransactionCompleted, 200)
	if info := basis.Info(); info.Key != initial.Key || info.State != DialogInitial || info.NextLocalCSeq != initial.NextLocalCSeq+1 {
		t.Fatalf("initial basis after SUBSCRIBE final = %+v from %+v", info, initial)
	}
	if found := e.FindDialog(DialogKey{CallID: initial.Key.CallID, LocalTag: initial.Key.LocalTag, RemoteTag: "response-only"}); found != nil {
		found.Release()
		t.Fatal("SUBSCRIBE response established a dialog branch")
	}
	second := notify("second-branch", 30, secondTarget, 200)
	if second == nil {
		t.Fatal("later fork with no Record-Route did not create its branch")
	}
	firstInfo, secondInfo := first.Info(), second.Info()
	if firstInfo.Key.RemoteTag != "first-branch" || secondInfo.Key.RemoteTag != "second-branch" ||
		firstInfo.NextLocalCSeq != initial.NextLocalCSeq+1 || secondInfo.NextLocalCSeq != firstInfo.NextLocalCSeq ||
		!firstInfo.HasRemoteCSeq || !secondInfo.HasRemoteCSeq || firstInfo.RemoteCSeq != 41 || secondInfo.RemoteCSeq != 30 {
		t.Fatalf("fork sequences or identities differ: first=%+v second=%+v", firstInfo, secondInfo)
	}
	requireDialogIdentityRoutes(t, firstInfo, firstRoute, secondRoute)
	requireDialogIdentityRoutes(t, secondInfo)
	requireDialogIdentityURI(t, firstInfo.Target, firstTarget)
	requireDialogIdentityURI(t, secondInfo.Target, secondTarget)
	if branch := notify("first-branch", 42, newFirstTarget, 200, ignoredRoute); branch != nil {
		t.Fatal("in-dialog NOTIFY created a second branch")
	}
	notify("first-branch", 43, rejectTarget, 403, ignoredRoute)
	requireDialogIdentityURI(t, first.Info().Target, newFirstTarget)
	requireDialogIdentityRoutes(t, first.Info(), firstRoute, secondRoute)
	requireDialogIdentityURI(t, second.Info().Target, secondTarget)
	notify("first-branch", 44, firstTarget, 200, ignoredRoute)
	requireDialogIdentityURI(t, first.Info().Target, firstTarget)

	followup, err := first.PrepareRequest(preparationMethod(t, []byte("SUBSCRIBE")), DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(followup.Release)
	tx, err := first.SendRequest(t.Context(), followup, options, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	request := parseInviteACKFixture(t, peer.read())
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	peer.write(subscriptionDialogReply(t, request, 200, "wrong-branch", rejectTarget, ""))
	if event := endpointAwait(t, events).event; !errors.Is(event.Err, ErrInvalidDialog) || event.State != TransactionCalling {
		t.Fatalf("wrong in-dialog SUBSCRIBE To tag: %+v", event)
	}
	peer.write(subscriptionDialogReply(t, request, 202, "", newFirstTarget, ignoredRoute))
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 202)
	requireDialogIdentityURI(t, first.Info().Target, newFirstTarget)
	requireDialogIdentityRoutes(t, first.Info(), firstRoute, secondRoute)
}

func TestDialogSubscriptionInitialNotifyContactSecurity(t *testing.T) {
	const (
		plainContact  = "sip:subscriber@example.test"
		secureContact = "sips:subscriber@example.test"
		plainPeer     = "sip:watch@example.test"
		securePeer    = "sips:watch@example.test"
		plainRoute    = "<sip:plain.example.test;lr>"
		secureRoute   = "<sips:secure.example.test;lr>"
	)
	for _, tt := range []struct {
		name        string
		local       string
		requestURI  string
		peer        string
		recordRoute []string
		errorText   string
	}{
		{name: "plain dialog", local: plainContact, requestURI: plainContact, peer: plainPeer},
		{name: "secure request URI", local: plainContact, requestURI: secureContact, peer: securePeer,
			recordRoute: []string{plainRoute}, errorText: "SIPS local Contact"},
		{name: "secure first record route", local: plainContact, requestURI: plainContact, peer: securePeer,
			recordRoute: []string{secureRoute, plainRoute}, errorText: "SIPS local Contact"},
		{name: "secure remote contact without routes", local: plainContact, requestURI: plainContact, peer: securePeer,
			errorText: "SIPS local Contact"},
		{name: "plain first route with secure later hop and contact", local: plainContact, requestURI: plainContact, peer: securePeer,
			recordRoute: []string{plainRoute, secureRoute}},
		{name: "secure request URI with secure contacts", local: secureContact, requestURI: secureContact, peer: securePeer},
		{name: "secure first route with secure contacts", local: secureContact, requestURI: plainContact, peer: securePeer,
			recordRoute: []string{secureRoute}},
		{name: "secure remote contact fallback with secure local contact", local: secureContact, requestURI: plainContact, peer: securePeer},
		{name: "secure branch keeps secure remote contact", local: secureContact, requestURI: secureContact, peer: plainPeer,
			errorText: "SIPS remote Contact"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			basis := createClientIdentityDialog(t, e, ClientDialogOptions{
				LocalText: []byte("<" + plainContact + ">"), RemoteText: []byte("<" + plainPeer + ">"), ContactText: []byte("<" + tt.local + ">"),
			})
			// Only the pending initial SUBSCRIBE state is relevant to address validation.
			e.mu.Lock()
			basis.record.activity.MarkSent()
			e.mu.Unlock()
			initial := basis.Info()
			wire := fmt.Appendf(nil, "NOTIFY %s SIP/2.0\r\nVia: SIP/2.0/UDP watch.example.test;branch=z9hG4bK-notify-check\r\n"+
				"From: <sip:watch@example.test>;tag=notifier\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 78 NOTIFY\r\n"+
				"Contact: <%s>\r\nEvent: presence\r\nSubscription-State: active;expires=60\r\n",
				tt.requestURI, initial.Local.Value(), initial.Key.CallID, tt.peer)
			for _, row := range tt.recordRoute {
				wire = fmt.Appendf(wire, "Record-Route: %s\r\n", row)
			}
			in := &ReceiveContext{endpoint: e, message: parseInviteACKFixture(t, append(wire, "Content-Length: 0\r\n\r\n"...))}
			check := func(err error) {
				t.Helper()
				if tt.errorText == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, ErrInvalidDialogURI) || !strings.Contains(err.Error(), tt.errorText) {
					t.Fatalf("validation error = %v, want %q", err, tt.errorText)
				}
			}
			check(basis.CheckSubscriberNotify(in))
			key, err := in.DialogKey()
			if err != nil {
				t.Fatal(err)
			}
			if found := e.FindDialog(key); found != nil {
				found.Release()
				t.Fatal("checking NOTIFY established a branch")
			}
			branch, err := basis.EstablishSubscriberDialog(in)
			if branch != nil {
				defer branch.Release()
			}
			check(err)
			if tt.errorText == "" {
				if branch == nil {
					t.Fatal("valid NOTIFY did not establish its branch")
				}
				requireDialogIdentityURI(t, branch.Info().Target, tt.peer)
				requireDialogIdentityRoutes(t, branch.Info(), tt.recordRoute...)
			} else if branch != nil {
				t.Fatal("invalid NOTIFY established a branch")
			}
		})
	}
}

func subscriptionDialogReply(t *testing.T, request *sip.Message, status int, replaceTag, contact, route string) []byte {
	t.Helper()
	to := string(preparedHeader(t, request, sip.HeaderTo).Value())
	if replaceTag != "" {
		to, _, _ = strings.Cut(to, ";tag=")
		to += ";tag=" + replaceTag
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n",
		status, sip.DefaultReasonPhrase(status), preparedHeader(t, request, sip.HeaderVia).Value(),
		preparedHeader(t, request, sip.HeaderFrom).Value(), to, preparedHeader(t, request, sip.HeaderCallID).Value(),
		preparedHeader(t, request, sip.HeaderCSeq).Value())
	if contact != "" {
		wire = fmt.Appendf(wire, "Contact: <%s>\r\n", contact)
	}
	if route != "" {
		wire = fmt.Appendf(wire, "Record-Route: %s\r\n", route)
	}
	return append(wire, "Content-Length: 0\r\n\r\n"...)
}

func TestDialogSubscriptionCancelLeavesOriginalServerTransaction(t *testing.T) {
	for _, tt := range []struct {
		name, method, finalTag string
	}{
		{name: "pending SUBSCRIBE", method: "SUBSCRIBE"},
		{name: "pending NOTIFY", method: "NOTIFY"},
		{name: "completed SUBSCRIBE", method: "SUBSCRIBE", finalTag: "local-final-tag"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			type serverRequest struct {
				tx     *Transaction
				out    *SendContext
				legacy *SendContext
				err    error
			}
			requests := make(chan serverRequest, 1)
			registerEndpointDispatchTest(t, e, Module{
				Name: "cancel-subscription-wire-test",
				ReceiveRequest: func(in *ReceiveContext) bool {
					if string(in.Message().Method().Token()) != tt.method {
						return false
					}
					tx, err := e.NewServerTransaction(in, nil)
					var out *SendContext
					var legacy *SendContext
					if err == nil {
						err = tx.FeedRequest(in)
					}
					if err == nil {
						out, err = e.NewResponse(in, 200, "")
					}
					if err == nil {
						legacy, err = e.NewResponse(in, 202, "")
					}
					requests <- serverRequest{tx, out, legacy, err}
					return true
				},
			})
			write := func(method string) {
				peer.write(fmt.Appendf(nil, "%s sip:server@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-subscription-cancel\r\n"+
					"From: <sip:client@example.test>;tag=client\r\nTo: <sip:server@example.test>\r\nCall-ID: subscription-cancel@example.test\r\n"+
					"CSeq: 90 %s\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n", method, peer.address, method))
			}
			write(tt.method)
			original := endpointAwait(t, requests)
			if original.tx != nil {
				t.Cleanup(original.tx.Release)
			}
			if original.out != nil {
				t.Cleanup(original.out.Release)
			}
			if original.legacy != nil {
				t.Cleanup(original.legacy.Release)
			}
			if original.err != nil || original.tx.Info().State != TransactionTrying {
				t.Fatalf("original request = %+v", original)
			}
			originalTag := preparedTag(t, original.out.Message(), sip.HeaderTo)
			if _, pending, err := original.tx.SendResponse(t.Context(), original.legacy); pending ||
				!errors.Is(err, ErrInvalidTransaction) || original.legacy.Message() == nil ||
				original.tx.Info().State != TransactionTrying {
				t.Fatalf("local 202 accepted or affected original transaction: pending %t, %v, state %+v", pending, err, original.tx.Info())
			}
			finishOriginal := func() {
				t.Helper()
				result, pending, err := original.tx.SendResponse(t.Context(), original.out)
				if err != nil || pending || result.Err != nil {
					t.Fatalf("original final = %+v, pending %t, %v", result, pending, err)
				}
				response := parseInviteACKFixture(t, peer.read())
				_, gotMethod, _ := preparedHeader(t, response, sip.HeaderCSeq).CSeq()
				if response.StatusCode() != 200 || string(gotMethod.Token()) != tt.method {
					t.Fatalf("original reply = %d %q, want 200 %s", response.StatusCode(), gotMethod.Token(), tt.method)
				}
			}
			beforeCancel := TransactionTrying
			if tt.finalTag != "" {
				message := original.out.Message()
				index, _, _ := message.FindHeaderByType(sip.HeaderTo, 0)
				row := preparationHeader(t, "To", []byte("<sip:server@example.test>;tag="+tt.finalTag))
				if err := message.ReplaceHeader(index, row); err != nil {
					t.Fatal(err)
				}
				originalTag = tt.finalTag
				finishOriginal()
				beforeCancel = TransactionCompleted
			}
			for range 2 {
				write("CANCEL")
				response := parseInviteACKFixture(t, peer.read())
				_, gotMethod, _ := preparedHeader(t, response, sip.HeaderCSeq).CSeq()
				if response.StatusCode() != 200 || gotMethod.Kind() != sip.MethodCancel ||
					preparedTag(t, response, sip.HeaderTo) != originalTag || original.tx.Info().State != beforeCancel {
					t.Fatalf("CANCEL result = %d %q, original %+v", response.StatusCode(), gotMethod.Token(), original.tx.Info())
				}
			}
			if beforeCancel == TransactionTrying {
				// Seeing the replay on the peer does not prove that the local
				// CANCEL lane has released the socket's write direction.
				key := original.tx.Info().Key
				key = key.WithMethod("CANCEL")
				cancel := e.FindTransaction(key)
				if cancel == nil {
					t.Fatal("CANCEL server transaction missing after response replay")
				}
				defer cancel.Release()
				e.mu.Lock()
				err := cancel.record.waitEventLaneLocked()
				e.mu.Unlock()
				if err != nil {
					t.Fatalf("wait for CANCEL response replay: %v", err)
				}
				finishOriginal()
			}
		})
	}
}
