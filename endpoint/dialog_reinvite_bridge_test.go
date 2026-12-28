package endpoint

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestReinviteRootMethodsTemplateAndExecutedCancel(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	const originalTarget = "sip:initial@contact.example.test"
	const route = "<sip:proxy.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "reinvite-peer", contact: originalTarget, recordRoute: []string{route}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	key := d.Info().Key
	type captured struct {
		tx       *Transaction
		template *InviteResponseTemplate
		err      error
	}
	incoming := make(chan captured, 2)
	finals := make(chan TransactionEvent, 2)
	var claimed atomic.Uint32
	tryingAfterClaim := make(chan bool, 2)
	cancellations := make(chan error, 2)
	methods := []sip.MethodKind{sip.MethodInvite, sip.MethodBye}
	usage, err := d.AddUsage(DialogUsageOptions{
		Methods: methods, ConfirmedOnly: true,
		Receive: func(_ *Dialog, in *ReceiveContext) bool {
			info := in.Transaction().Info()
			claimed.Store(info.CSeq)
			if info.CSeq == 57 {
				// Use the original receive scope's route to exercise the exact
				// Null-state window before the automatic 100 can be emitted.
				message, err := sip.Parse(dialogUsageWireRequest(peer, key, "CANCEL", "unexecuted", info.CSeq))
				if err == nil {
					cancel := &ReceiveContext{message: message, endpoint: in.endpoint, transport: in.transport, meta: in.meta}
					_, _, err = e.RespondToCancel(t.Context(), cancel, StatefulResponseOptions{})
				}
				cancellations <- err
			}
			return true
		},
		OnTransaction: func(dialog *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				template, err := dialog.CaptureInviteResponse(event.Receive)
				incoming <- captured{tx.Retain(), template, err}
			}
			if event.Kind == TransactionTransmit && event.StatusCode >= 200 {
				finals <- event
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()
	methods[0] = sip.MethodOptions
	localBefore := d.Info().Contact
	localAfter := preparationHeader(t, "Contact", []byte("<sip:answered@changed.example.test>"))
	registerEndpointDispatchTest(t, e, Module{
		Name: "reinvite-cancel-bridge",
		ReceiveRequest: func(in *ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodCancel {
				return false
			}
			_, _, err := e.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
			cancellations <- err
			return true
		},
		TransmitResponse: func(out *SendContext) error {
			message := out.Message()
			_, cseq, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
			seq, method, _ := cseq.CSeq()
			if method.Kind() != sip.MethodInvite {
				return nil
			}
			switch message.StatusCode() {
			case 100:
				tryingAfterClaim <- claimed.Load() == seq
			case 200:
				index, _, ok := message.FindHeaderByType(sip.HeaderContact, 0)
				if ok {
					return message.ReplaceHeader(index, localAfter)
				}
			}
			return nil
		},
	})
	for i, tc := range []struct {
		branch   string
		executed bool
	}{
		{branch: "unexecuted"},
		{branch: "executed", executed: true},
	} {
		requireCancelOK := func() {
			t.Helper()
			if err := endpointAwait(t, cancellations); err != nil {
				t.Fatal(err)
			}
			cancel := parseInviteACKFixture(t, peer.read())
			if _, method, _ := preparedHeader(t, cancel, sip.HeaderCSeq).CSeq(); cancel.StatusCode() != 200 || method.Kind() != sip.MethodCancel {
				t.Fatalf("matching CANCEL did not receive 200: %v", cancel.StatusCode())
			}
		}
		sequence := uint32(57 + i)
		wire := dialogUsageWireRequest(peer, key, "INVITE", tc.branch, sequence)
		wire = bytes.Replace(wire, []byte("Content-Length:"), []byte("Timestamp: 12345\r\nContent-Length:"), 1)
		peer.write(wire)
		if !tc.executed {
			requireCancelOK()
		}
		trying := parseInviteACKFixture(t, peer.read())
		if trying.StatusCode() != 100 {
			t.Fatalf("initial in-dialog response = %d; want 100", trying.StatusCode())
		}
		if !endpointAwait(t, tryingAfterClaim) {
			t.Fatal("automatic 100 preceded the managed re-INVITE claim")
		}
		got := endpointAwait(t, incoming)
		t.Cleanup(got.tx.Release)
		if got.err != nil || got.template == nil || got.tx.Info().CSeq != sequence {
			t.Fatalf("matched in-dialog capture = %+v", got)
		}
		prepared, err := got.template.Prepare(100, "")
		if err != nil {
			t.Fatal(err)
		}
		_, timestamp, present := prepared.Message().FindHeaderByName([]byte("Timestamp"), nil, 0)
		if !present || string(timestamp.Value()) != "12345" || preparedTag(t, prepared.Message(), sip.HeaderTo) != key.LocalTag {
			t.Fatalf("captured 100 lost tagged To or Timestamp: %s %t", timestamp.Value(), present)
		}
		prepared.Release()
		if tc.executed {
			if err := got.tx.MarkInviteExecuted(); err != nil {
				t.Fatal(err)
			}
			peer.write(dialogUsageWireRequest(peer, key, "CANCEL", tc.branch, sequence))
			requireCancelOK()
		}
		wantCode := 487
		if tc.executed {
			peer.requireQuiet()
			wantCode = 200
			response, err := got.template.Prepare(wantCode, "")
			if err != nil {
				t.Fatal(err)
			}
			defer releaseUnsentDialogUsageDraft(response)
			if _, _, present := response.Message().FindHeaderByName([]byte("Timestamp"), nil, 0); present {
				t.Fatal("captured success contains Timestamp")
			}
			contact, found, err := response.Message().RemoveHeaderByType(sip.HeaderContact, 0)
			if err != nil || !found {
				t.Fatalf("remove prepared Contact = %t, %v", found, err)
			}
			if _, _, err := got.tx.SendInviteResponse(t.Context(), response); !errors.Is(err, ErrInvalidDialogURI) || response.Message() == nil {
				t.Fatalf("managed success without Contact = %v", err)
			}
			if err := response.Message().AppendHeader(contact); err != nil {
				t.Fatal(err)
			}
			result, _, err := got.tx.SendInviteResponse(t.Context(), response)
			if err != nil || result.Err != nil {
				t.Fatalf("send executed success: result %+v, %v", result, err)
			}
		}
		response := parseInviteACKFixture(t, peer.read())
		if event := endpointAwait(t, finals); response.StatusCode() != wantCode || event.StatusCode != wantCode {
			t.Fatalf("final after CANCEL = %d, %+v; want %d", response.StatusCode(), event, wantCode)
		}
		if !tc.executed {
			requireDialogIdentityURI(t, d.Info().Target, originalTarget)
			if !bytes.Equal(d.Info().Contact.Value(), localBefore.Value()) {
				t.Fatal("failed response changed the local Contact")
			}
			if err := got.tx.MarkInviteExecuted(); !errors.Is(err, ErrTransactionState) {
				t.Fatalf("execution after canceled INVITE = %v", err)
			}
		} else {
			requireDialogIdentityURI(t, d.Info().Target, "sip:alternate@contact.example.test")
			if !bytes.Equal(d.Info().Contact.Value(), localAfter.Value()) ||
				!bytes.Equal(preparedHeader(t, response, sip.HeaderContact).Value(), localAfter.Value()) {
				t.Fatal("successful response did not retain the transmitted local Contact")
			}
		}
		requireDialogIdentityRoutes(t, d.Info(), route)
	}
}

func TestReinviteRootPendingACKRequiresSuccessAdmission(t *testing.T) {
	dialog := &dialogRecord{}
	key := transactionFixtureKey(t, TransactionServer, "INVITE", "match")
	otherKey := transactionFixtureKey(t, TransactionServer, "INVITE", "other")
	pending := &transactionRecord{
		Transaction: transaction.Transaction{Identity: transactionIdentity{Key: key}, Phase: transaction.Phase{State: TransactionProceeding}}, dialog: dialog,
		inviteServer: inviteServerState{activeStatus: 200},
	}
	accepted := &transactionRecord{Transaction: transaction.Transaction{Identity: transactionIdentity{Key: otherKey}, Phase: transaction.Phase{State: TransactionAccepted}}, dialog: dialog}
	if got, _ := dialog.matchingDialogACKLocked([]*transactionRecord{pending}, key, true); got != nil {
		t.Fatal("an unadmitted response selected a pending ACK target")
	}
	pending.inviteServer.activeFinalAdmitted = true
	if got, ambiguous := dialog.matchingDialogACKLocked([]*transactionRecord{pending}, key, true); got != pending || ambiguous {
		t.Fatal("an admitted successful final did not select its pending ACK target")
	}
	if got, ambiguous := dialog.matchingDialogACKLocked([]*transactionRecord{pending, accepted}, key, false); got != accepted || ambiguous {
		t.Fatal("an admitted pending final displaced an Accepted ACK target")
	}
	pending.inviteServer.activeStatus = 488
	if got, _ := dialog.matchingDialogACKLocked([]*transactionRecord{pending}, key, true); got != nil {
		t.Fatal("a pending unsuccessful final selected a success ACK target")
	}
}

func TestReinviteRootTargetRefreshKeepsSIPSAndDirectionOrder(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	for _, role := range []TransactionRole{TransactionClient, TransactionServer} {
		d := createClientIdentityDialog(t, e, ClientDialogOptions{
			LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
		})
		info := d.Info()
		info.State, info.Key.RemoteTag = DialogConfirmed, "secure-refresh"
		info.Routes = []sip.Header{preparationHeader(t, "Route", []byte("<sips:proxy.example.test;lr>"))}
		insecure := routeTestURI(t, []byte("sip:insecure.example.test"))
		secure := routeTestURI(t, []byte("sips:changed.example.test"))
		older := routeTestURI(t, []byte("sips:older.example.test"))
		method := preparationMethod(t, []byte("INVITE"))
		tx := &transactionRecord{
			endpoint: e, dialog: d.record,
			Transaction: transaction.Transaction{Identity: transactionIdentity{Key: transactionFixtureKey(t, role, "INVITE", "fixture"), Method: method, CSeq: 61}},
		}
		e.mu.Lock()
		err := d.record.setInfoLocked(info)
		if err == nil {
			tx.commitInviteRefreshLocked(insecure, sip.Header{})
		}
		e.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		requireDialogIdentityURI(t, d.Info().Target, "sip:service@example.test")
		e.mu.Lock()
		tx.commitInviteRefreshLocked(secure, sip.Header{})
		tx.Identity.CSeq--
		tx.commitInviteRefreshLocked(older, sip.Header{})
		local, remote := *d.record.Target(TransactionClient), *d.record.Target(TransactionServer)
		e.mu.Unlock()
		if local.Recorded() != (role == TransactionClient) || remote.Recorded() != (role == TransactionServer) {
			t.Fatalf("target refresh recorded in wrong direction: local %+v remote %+v", local, remote)
		}
		got := d.Info()
		requireDialogIdentityURI(t, got.Target, "sips:changed.example.test")
		requireDialogIdentityRoutes(t, got, "<sips:proxy.example.test;lr>")
		if got.Key != info.Key || string(got.Local.Value()) != string(info.Local.Value()) || string(got.Remote.Value()) != string(info.Remote.Value()) {
			t.Fatalf("target refresh changed dialog identity: %+v", got)
		}
	}
}

func TestReinviteRootRetirePendingInviteFromOwner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		state  TransactionState
	}{
		{name: "pending", status: 180, state: TransactionProceeding},
		{name: "accepted", status: 200, state: TransactionAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			x := newInviteClientTestTransaction(t, e, "retire-from-callback")
			seen := make(chan [2]error, 1)
			observe := x.options.OnResponse
			x.options.OnResponse = func(tx *Transaction, in *ReceiveContext) {
				observe(tx, in)
				seen <- [2]error{tx.RetirePendingInvite(), tx.RetirePendingInvite()}
			}
			request, _, _ := x.submit(t, peer)
			inviteClientTestReply(t, peer, request, tc.status, "retire-peer")
			x.requireReceived(t, TransactionCalling, tc.state, tc.status, "retire-peer")
			calls := endpointAwait(t, seen)
			if tc.state == TransactionAccepted {
				if !errors.Is(calls[0], ErrTransactionState) || !errors.Is(calls[1], ErrTransactionState) || x.tx.Info().State != TransactionAccepted {
					t.Fatalf("retirement disturbed Accepted: calls %v, state %v", calls, x.tx.Info().State)
				}
				return
			}
			if calls[0] != nil || calls[1] != nil {
				t.Fatalf("retirement from the pending owner failed: %v", calls)
			}
			x.requireState(t, endpointAwait(t, x.events), TransactionLocalTermination, TransactionProceeding, TransactionTerminated, 0)
			x.requireState(t, endpointAwait(t, x.events), TransactionLocalTermination, TransactionTerminated, TransactionDestroyed, 0)
			x.requireNoEvent(t)
		})
	}
}
