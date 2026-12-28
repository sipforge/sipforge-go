package endpoint

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogUsageAutomaticTryingBeforeReceiveReturns(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := establishDialogForTrafficTest(t, e, peer)
	entered := make(chan TransactionInfo, 1)
	trying := make(chan TransactionEvent, 1)
	completed := make(chan error, 1)
	resume := make(chan struct{})
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	usage, err := dialog.AddUsage(DialogUsageOptions{
		Receive: func(_ *Dialog, in *ReceiveContext) bool {
			entered <- in.Transaction().Info()
			<-resume
			return true
		},
		OnTransaction: func(_ *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind != TransactionReceive || event.Previous != TransactionNull {
				return
			}
			// Strip the callback-scoped receive pointer before publishing the event.
			summary := event
			summary.Receive = nil
			trying <- summary
			out, err := e.NewResponse(event.Receive, 200, "")
			if err == nil {
				defer releaseUnsentDialogUsageDraft(out)
				_, _, err = tx.SendInviteResponse(t.Context(), out)
			}
			completed <- err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	peer.write(dialogUsageWireRequest(peer, dialog.Info().Key, "INVITE", "usage-blocked-reinvite", 20))
	initial := endpointAwait(t, entered)
	if initial.State != TransactionNull || initial.CSeq != 20 {
		t.Fatalf("blocked receive began with transaction %+v; want Null and CSeq 20", initial)
	}
	first := parseInviteACKFixture(t, peer.read())
	if seq, method, _ := preparedHeader(t, first, sip.HeaderCSeq).CSeq(); first.StatusCode() != 100 || seq != 20 || method.Kind() != sip.MethodInvite {
		t.Fatalf("first response for blocked receive = %d, CSeq %d %s; want 100, CSeq 20 INVITE", first.StatusCode(), seq, method.Token())
	}
	tx := e.FindTransaction(initial.Key)
	if tx == nil {
		t.Fatal("blocked receive transaction disappeared from the registry")
	}
	defer tx.Release()
	if got := tx.Info().State; got != TransactionNull {
		t.Fatalf("automatic response changed the observable transaction state to %v during receive; want Null", got)
	}
	endpointQuiet(t, trying)
	close(resume)
	if event := endpointAwait(t, trying); event.State != TransactionTrying || event.Err != nil {
		t.Fatalf("released receive yielded %+v; want Trying", event)
	}
	if err := endpointAwait(t, completed); err != nil {
		t.Fatal(err)
	}
	final := parseInviteACKFixture(t, peer.read())
	if seq, method, _ := preparedHeader(t, final, sip.HeaderCSeq).CSeq(); final.StatusCode() != 200 || seq != 20 || method.Kind() != sip.MethodInvite {
		t.Fatalf("final response = %d, CSeq %d %s; want 200, CSeq 20 INVITE", final.StatusCode(), seq, method.Token())
	}
}

func establishDialogForTrafficTest(t *testing.T, e *Endpoint, peer inviteClientTestPeer) *Dialog {
	t.Helper()
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	(dialogIdentityReply{status: 200, tag: "usage-traffic-peer", contact: "sip:service@contact.example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	return dialog
}

func TestDialogUsageReceiveUnderTransactionCapacity(t *testing.T) {
	e := newEndpointTest(t, Config{
		EnableTransactions: true, TransactionTimers: inviteClientTestProfile(),
		Limits: EndpointLimits{Transactions: 1}, ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 64},
	})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	received := make(chan uint32, 8)
	registerEndpointDispatchTest(t, e, Module{
		Name: "observe-dialog-when-transactions-full", Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			for index := range in.Message().HeaderCount() {
				header, _ := in.Message().HeaderAt(index)
				if header.Type() == sip.HeaderCSeq {
					seq, _, _ := header.CSeq()
					received <- seq
					break
				}
			}
			return true
		},
	})
	dialog := establishDialogForTrafficTest(t, e, peer)
	key := dialog.Info().Key
	peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "usage-full-newer", 53))
	if got := endpointAwait(t, received); got != 53 {
		t.Fatalf("downstream CSeq = %d; want 53", got)
	}
	if info := dialog.Info(); !info.HasRemoteCSeq || info.RemoteCSeq != 53 {
		t.Fatalf("higher CSeq not stored: %+v", info)
	}
	peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "usage-full-lower", 51))
	response := parseInviteACKFixture(t, peer.read())
	if seq, method, _ := preparedHeader(t, response, sip.HeaderCSeq).CSeq(); response.StatusCode() != 500 || seq != 51 || method.Kind() != sip.MethodOptions {
		t.Fatalf("response at quota = %d, CSeq %d %s; want 500, CSeq 51 OPTIONS", response.StatusCode(), seq, method.Token())
	}
	endpointQuiet(t, received)
	if info := dialog.Info(); info.RemoteCSeq != 53 {
		t.Fatalf("older CSeq changed remote counter: %+v", info)
	}
	usageCalls := make(chan struct{}, 1)
	usage, err := dialog.AddUsage(DialogUsageOptions{
		Receive: func(*Dialog, *ReceiveContext) bool {
			usageCalls <- struct{}{}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "usage-full-overloaded", 55))
	overload := parseInviteACKFixture(t, peer.read())
	if seq, method, _ := preparedHeader(t, overload, sip.HeaderCSeq).CSeq(); overload.StatusCode() != 503 || seq != 55 || method.Kind() != sip.MethodOptions {
		t.Fatalf("overload response = %d, CSeq %d %s; want 503, CSeq 55 OPTIONS", overload.StatusCode(), seq, method.Token())
	}
	if info := dialog.Info(); info.RemoteCSeq != 55 {
		t.Fatalf("overload must preserve the newer remote counter: %+v", info)
	}
	endpointQuiet(t, received)
	endpointQuiet(t, usageCalls)
}

func TestDialogUsageCrossTransactionResponseReturnsBusy(t *testing.T) {
	for _, method := range []string{"OPTIONS", "INVITE"} {
		t.Run(method, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile(), ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 128}})
			// A regression can leave the UDP callback waiting on its own
			// lane. Keep the failing test bounded even if Close would wait.
			blocked := false
			t.Cleanup(func() {
				if !blocked {
					_ = e.Close()
				}
			})
			peer := newInviteClientTestPeer(t, e, false)
			dialog := establishDialogForTrafficTest(t, e, peer)
			type earlierResponse struct {
				tx  *Transaction
				out *SendContext
				err error
			}
			type submission struct {
				result  TransportSendResult
				pending bool
				err     error
			}
			submit := func(tx *Transaction, out *SendContext) submission {
				var sent submission
				if tx.Info().Method.Kind() == sip.MethodInvite {
					sent.result, sent.pending, sent.err = tx.SendInviteResponse(t.Context(), out)
				} else {
					sent.result, sent.pending, sent.err = tx.SendResponse(t.Context(), out)
				}
				return sent
			}
			prepared := make(chan earlierResponse, 1)
			probe := make(chan earlierResponse, 1)
			denied := make(chan submission, 1)
			ownResponse := make(chan submission, 1)
			ownTransmitted := make(chan struct{}, 1)
			usage, err := dialog.AddUsage(DialogUsageOptions{
				Receive: func(_ *Dialog, in *ReceiveContext) bool {
					if in.Transaction().Info().CSeq == 55 {
						first := <-probe
						denied <- submit(first.tx, first.out)
					}
					return true
				},
				OnTransaction: func(_ *Dialog, tx *Transaction, event TransactionEvent) {
					if tx.Info().CSeq == 55 && event.Kind == TransactionTransmit && event.StatusCode == 200 {
						ownTransmitted <- struct{}{}
					}
					if event.Kind != TransactionReceive || event.Previous != TransactionNull {
						return
					}
					out, err := e.NewResponse(event.Receive, 200, "")
					if tx.Info().CSeq == 53 {
						prepared <- earlierResponse{tx.Retain(), out, err}
					} else if err != nil {
						ownResponse <- submission{err: err}
					} else {
						defer releaseUnsentDialogUsageDraft(out)
						ownResponse <- submit(tx, out)
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(usage.Release)
			key := dialog.Info().Key
			peer.write(dialogUsageWireRequest(peer, key, method, "usage-busy-first", 53))
			first := endpointAwait(t, prepared)
			defer func() {
				if !blocked {
					first.tx.Release()
					releaseUnsentDialogUsageDraft(first.out)
				}
			}()
			if first.err != nil || first.out == nil || first.tx == nil {
				t.Fatalf("prepare earlier response = %v, %v, %v", first.tx, first.out, first.err)
			}
			if method == "INVITE" {
				if trying := parseInviteACKFixture(t, peer.read()); trying.StatusCode() != 100 {
					t.Fatalf("initial re-INVITE response = %d; want 100", trying.StatusCode())
				}
			}
			probe <- first
			blocked = true
			peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "usage-busy-second", 55))
			got := endpointAwait(t, denied)
			blocked = false
			if !errors.Is(got.err, ErrTransactionState) || got.pending || first.out.Message() == nil {
				t.Fatalf("cross-transaction submission = %+v, owned %t; want busy refusal and retained draft", got, first.out.Message() != nil)
			}
			if got := endpointAwait(t, ownResponse); got.err != nil || !got.pending {
				t.Fatalf("same-transaction outcome = %+v; want queued response", got)
			}
			second := parseInviteACKFixture(t, peer.read())
			if seq, _, _ := preparedHeader(t, second, sip.HeaderCSeq).CSeq(); second.StatusCode() != 200 || seq != 55 {
				t.Fatalf("queued response = %d, CSeq %d; want 200 for CSeq 55", second.StatusCode(), seq)
			}
			// Receiving the local datagram does not imply the owner's
			// transmit callback has returned or released the dialog lane.
			endpointAwait(t, ownTransmitted)
			dialog.record.receiveMu.Lock()
			dialog.record.receiveMu.Unlock() //nolint:staticcheck // Acquiring the lane waits for the callback to release it.
			if retried := submit(first.tx, first.out); retried.err != nil || retried.result.Err != nil || retried.pending {
				t.Fatalf("retry earlier response after usage returned = %+v", retried)
			}
			retry := parseInviteACKFixture(t, peer.read())
			if seq, _, _ := preparedHeader(t, retry, sip.HeaderCSeq).CSeq(); retry.StatusCode() != 200 || seq != 53 {
				t.Fatalf("retry response = %d, CSeq %d; want 200 for CSeq 53", retry.StatusCode(), seq)
			}
		})
	}
}
