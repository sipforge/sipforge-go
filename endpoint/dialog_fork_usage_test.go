package endpoint

import (
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogIdentityEarlyForkClaimPersistsThroughSuccessRepeats(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	type observation struct {
		source  string
		info    DialogInfo
		claimed bool
		err     error
	}
	observed := make(chan observation, 16)
	const primary, external, automatic, late = "tag-primary", "tag-external", "tag-automatic", "tag-late"
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
		OnEarlyFork: func(parent *Dialog, in *ReceiveContext) {
			if responseToTag(in.message) == external {
				branch, err := parent.Fork(in)
				defer branch.Release()
				observed <- observation{"early hook", branch.Info(), in.InviteForkClaimed(), err}
			}
		},
		OnFork: func(parent *Dialog, in *ReceiveContext) {
			branch := in.Dialog()
			var err error
			if responseToTag(in.message) == late {
				branch.Release()
				branch, err = parent.Fork(in)
			}
			defer branch.Release()
			observed <- observation{"success hook", branch.Info(), in.InviteForkClaimed(), err}
		},
	})
	out, err := d.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	events := make(chan transactionIndexEvent, 16)
	tx, err := d.NewInviteTransaction(out, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{
		OnResponse: func(_ *Transaction, in *ReceiveContext) {
			branch := in.Dialog()
			var err error
			if responseToTag(in.message) == automatic && branch.Info().Key.RemoteTag != automatic {
				branch.Release()
				branch, err = d.Fork(in)
			}
			defer branch.Release()
			observed <- observation{"response observer", branch.Info(), in.InviteForkClaimed(), err}
		},
	})
	if err != nil || pending || result.Err != nil {
		t.Fatalf("submit initial INVITE: %+v, pending %t, %v", result, pending, err)
	}
	invite := dialogIdentityInvite{message: parseInviteACKFixture(t, peer.read()), tx: tx}
	check := func(source, tag string, state DialogState, claimed bool) {
		t.Helper()
		got := endpointAwait(t, observed)
		if got.source != source || got.info.Key.RemoteTag != tag || got.info.State != state || got.claimed != claimed || got.err != nil {
			t.Fatalf("observation %+v; want %s %s %v claim %t", got, source, tag, state, claimed)
		}
	}
	send := func(code int, tag string) {
		t.Helper()
		(dialogIdentityReply{status: code, tag: tag, contact: "sip:" + tag + "@contact.example.test"}).send(t, peer, invite)
	}
	send(180, primary)
	check("response observer", primary, DialogEarly, false)
	send(180, external)
	check("early hook", external, DialogEarly, true)
	check("response observer", external, DialogEarly, true)
	send(180, external)
	check("response observer", external, DialogEarly, true)
	send(183, automatic)
	check("response observer", automatic, DialogEarly, false)
	send(200, external)
	check("success hook", external, DialogConfirmed, true)
	check("response observer", external, DialogConfirmed, true)
	send(200, external)
	check("response observer", external, DialogConfirmed, true)
	send(200, automatic)
	check("success hook", automatic, DialogConfirmed, false)
	check("response observer", automatic, DialogConfirmed, false)
	send(200, late)
	check("success hook", late, DialogConfirmed, true)
	check("response observer", late, DialogConfirmed, true)
	if got := d.Info(); got.Key.RemoteTag != primary || got.State != DialogEarly {
		t.Fatalf("fork mutated originating branch: %+v", got)
	}
}

func TestDialogUsageFilteredTryingKeepsDispatchOwner(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	(dialogIdentityReply{status: 200, tag: "filtered-usage-tag", contact: "sip:service@contact.example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	options := make(chan bool, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "ordinary-options-passthrough",
		ReceiveRequest: func(in *ReceiveContext) bool {
			options <- in.Message().Method().Kind() == sip.MethodOptions && in.Transaction() == nil
			return true
		},
	})
	received := make(chan TransactionInfo, 1)
	unblock := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(unblock)
		}
	}()
	type tryingEvent struct {
		info TransactionInfo
		free bool
		err  error
	}
	trying := make(chan tryingEvent, 1)
	usage, err := d.AddUsage(DialogUsageOptions{
		Method: sip.MethodBye,
		Receive: func(_ *Dialog, in *ReceiveContext) bool {
			received <- in.Transaction().Info()
			<-unblock
			return true
		},
		OnTransaction: func(dialog *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind != TransactionReceive || event.Previous != TransactionNull {
				return
			}
			free := dialog.record.receiveMu.TryLock()
			if free {
				dialog.record.receiveMu.Unlock()
			}
			out, err := e.NewResponse(event.Receive, 200, "")
			if err == nil {
				defer releaseUnsentDialogUsageDraft(out)
				_, _, err = tx.SendResponse(t.Context(), out)
			}
			trying <- tryingEvent{tx.Info(), free, err}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()
	key := d.Info().Key
	peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "z9hG4bK-filtered-options", 27))
	if !endpointAwait(t, options) {
		t.Fatal("BYE usage forced transaction creation for OPTIONS")
	}
	peer.write(dialogUsageWireRequest(peer, key, "BYE", "z9hG4bK-filtered-bye", 28))
	start := endpointAwait(t, received)
	usage.Release()
	close(unblock)
	released = true
	got := endpointAwait(t, trying)
	if start.State != TransactionNull || got.info.State != TransactionTrying || got.info.Key != start.Key || !got.free || got.err != nil {
		t.Fatalf("filtered Trying %+v does not own original request %+v", got, start)
	}
	response := parseInviteACKFixture(t, peer.read())
	if response.StatusCode() != 200 {
		t.Fatalf("filtered BYE response = %d", response.StatusCode())
	}
}
