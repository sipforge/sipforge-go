package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestDialogUpdateRefreshEarlyRoutesAndReliableResponse(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, dialog, peer)
	const (
		tag                = "update-early-remote"
		earlyTarget        = "sip:early@device.example.test"
		progress           = "sip:progress@device.example.test"
		earlyRoute         = "<sip:early-edge.example.test;lr>"
		finalRoute         = "<sip:final-edge.example.test;lr>"
		newLocal           = "<sip:caller@new-device.example.test>"
		updateTarget       = "sip:other@contact.example.test"
		postUpdateProgress = "sip:progress-after-update@device.example.test"
	)
	(dialogIdentityReply{status: 180, tag: tag, contact: earlyTarget, recordRoute: []string{earlyRoute}}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 180)

	m := initial.message
	wire := fmt.Appendf(nil, "SIP/2.0 183 Session Progress\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=%s\r\nCall-ID: %s\r\nCSeq: %d INVITE\r\n"+
		"Contact: <%s>\r\nRequire: 100rel\r\nRSeq: 91\r\nRecord-Route: %s\r\nContent-Length: 0\r\n\r\n",
		preparedHeader(t, m, sip.HeaderVia).Value(), preparedHeader(t, m, sip.HeaderFrom).Value(),
		preparedHeader(t, m, sip.HeaderTo).Value(), tag, dialog.Info().Key.CallID, preparedCSeq(t, m), progress, finalRoute)
	peer.write(wire)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionProceeding, 183)
	requireDialogIdentityURI(t, dialog.Info().Target, earlyTarget)
	if err := dialog.ApplyReliableInviteResponse(initial.tx, parseInviteACKFixture(t, wire)); err != nil {
		t.Fatal(err)
	}
	requireDialogIdentityURI(t, dialog.Info().Target, progress)
	requireDialogIdentityRoutes(t, dialog.Info(), earlyRoute)
	(dialogIdentityReply{status: 180, tag: tag, contact: earlyTarget}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionProceeding, 180)
	requireDialogIdentityURI(t, dialog.Info().Target, progress)

	registerEndpointDispatchTest(t, e, Module{
		Name: "update-wire-local-contact",
		TransmitRequest: func(out *SendContext) error {
			m := out.Message()
			if string(m.Method().Token()) != "UPDATE" {
				return nil
			}
			index, _, _ := m.FindHeaderByType(sip.HeaderContact, 0)
			return m.ReplaceHeader(index, preparationHeader(t, "Contact", []byte(newLocal)))
		},
	})
	update, events, sent := sendDialogRefreshTestRequest(t, dialog, peer, "UPDATE", "")
	requireDialogIdentityURI(t, sent.RequestURI(), progress)
	peer.write(dialogUsageReply(preparedHeader(t, sent, sip.HeaderVia).Value(),
		preparedHeader(t, sent, sip.HeaderFrom).Value(), preparedHeader(t, sent, sip.HeaderTo).Value(),
		dialog.Info().Key.CallID, preparedCSeq(t, sent), "UPDATE"))
	requireTransactionIndexEvent(t, endpointAwait(t, events), update.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	requireDialogIdentityURI(t, dialog.Info().Target, updateTarget)
	requireDialogIdentityRoutes(t, dialog.Info(), earlyRoute)
	if got := string(dialog.Info().Contact.Value()); got != newLocal {
		t.Fatalf("local Contact = %q, want %q", got, newLocal)
	}

	later := bytes.Replace(wire, []byte(progress), []byte(postUpdateProgress), 1)
	overflow := bytes.Replace(later, []byte("RSeq: 91"), []byte("RSeq: 4294967296"), 1)
	if err := dialog.ApplyReliableInviteResponse(initial.tx, parseInviteACKFixture(t, overflow)); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("overflowing RSeq: %v", err)
	}
	requireDialogIdentityURI(t, dialog.Info().Target, updateTarget)
	later = bytes.Replace(later, []byte("RSeq: 91"), []byte("RSeq: 92"), 1)
	peer.write(later)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionProceeding, 183)
	if err := dialog.ApplyReliableInviteResponse(initial.tx, parseInviteACKFixture(t, later)); err != nil {
		t.Fatal(err)
	}
	requireDialogIdentityURI(t, dialog.Info().Target, postUpdateProgress)
	requireDialogIdentityRoutes(t, dialog.Info(), earlyRoute)

	(dialogIdentityReply{status: 200, tag: tag, contact: earlyTarget, recordRoute: []string{finalRoute}}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionAccepted, 200)
	requireDialogIdentityURI(t, dialog.Info().Target, postUpdateProgress)
	requireDialogIdentityRoutes(t, dialog.Info(), finalRoute)
}

func TestDialogUpdateRefreshFromInDialogRequestEvidence(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, dialog, peer)
	const oldTarget = "sip:early@device.example.test"
	const newTarget = "sip:alternate@contact.example.test"
	const strictRoute = "<sip:strict-edge.example.test>"
	(dialogIdentityReply{status: 200, tag: "update-evidence", contact: oldTarget, recordRoute: []string{strictRoute}}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)

	type ownedRequest struct {
		tx *Transaction
		in *ReceiveContext
	}
	incoming := make(chan ownedRequest, 2)
	serverResults := make(chan int, 2)
	usage, err := dialog.AddUsage(DialogUsageOptions{
		MethodToken: preparationMethod(t, []byte("UPDATE")),
		Receive:     func(*Dialog, *ReceiveContext) bool { return true },
		OnTransaction: func(_ *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				in, err := event.Receive.Clone()
				if err != nil {
					t.Error(err)
				}
				incoming <- ownedRequest{tx.Retain(), in}
			}
			if event.Kind == TransactionTransmit && event.StatusCode >= 200 {
				serverResults <- event.StatusCode
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	key := dialog.Info().Key
	peer.write(dialogUsageWireRequest(peer, key, "UPDATE", "refresh-proposal", 51))
	server := endpointAwait(t, incoming)
	defer server.tx.Release()
	defer server.in.Release()
	requireDialogIdentityURI(t, dialog.Info().Target, oldTarget)
	_, _, request := sendDialogRefreshTestRequest(t, dialog, peer, "OPTIONS", newTarget)
	requireDialogIdentityURI(t, request.RequestURI(), "sip:strict-edge.example.test")
	if routes := inviteACKValues(request, "Route"); len(routes) != 1 || routes[0] != "<"+newTarget+">" {
		t.Fatalf("strict-routed proof has routes %q", routes)
	}
	requireDialogIdentityURI(t, dialog.Info().Target, newTarget)
	out, err := e.NewResponse(server.in, 488, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	result, _, err := server.tx.SendResponse(t.Context(), out)
	if err != nil || result.Err != nil {
		t.Fatalf("reject UPDATE: %v, %v", err, result.Err)
	}
	rejected := parseInviteACKFixture(t, peer.read())
	if rejected.StatusCode() == 100 {
		rejected = parseInviteACKFixture(t, peer.read())
	}
	if rejected.StatusCode() != 488 || endpointAwait(t, serverResults) != 488 {
		t.Fatalf("incoming UPDATE response = %d, want 488", rejected.StatusCode())
	}
	requireDialogIdentityURI(t, dialog.Info().Target, newTarget)
	requireDialogIdentityRoutes(t, dialog.Info(), strictRoute)

	const proposedLocal = "<sip:caller@reachability.example.test>"
	draft, err := dialog.PrepareRequest(preparationMethod(t, []byte("UPDATE")), DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(draft)
	index, _, _ := draft.Message().FindHeaderByType(sip.HeaderContact, 0)
	if err := draft.Message().ReplaceHeader(index, preparationHeader(t, "Contact", []byte(proposedLocal))); err != nil {
		t.Fatal(err)
	}
	updates := make(chan transactionIndexEvent, 8)
	client, err := dialog.SendRequest(t.Context(), draft, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(updates))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Release()
	sent := parseInviteACKFixture(t, peer.read())
	requireTransactionIndexEvent(t, endpointAwait(t, updates), client.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	received := make(chan string, 1)
	witness, err := dialog.AddUsage(DialogUsageOptions{Method: sip.MethodOptions, Receive: func(d *Dialog, _ *ReceiveContext) bool {
		received <- string(d.Info().Contact.Value())
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer witness.Release()
	wire := dialogUsageWireRequest(peer, key, "OPTIONS", "refresh-witness", 52)
	wire = bytes.Replace(wire, []byte("OPTIONS sip:caller@example.test "), []byte("OPTIONS sip:caller@reachability.example.test "), 1)
	peer.write(wire)
	if got := endpointAwait(t, received); got != proposedLocal {
		t.Fatalf("local Contact before incoming usage = %q, want %q", got, proposedLocal)
	}
	rejection := dialogUsageReply(preparedHeader(t, sent, sip.HeaderVia).Value(), preparedHeader(t, sent, sip.HeaderFrom).Value(),
		preparedHeader(t, sent, sip.HeaderTo).Value(), key.CallID, preparedCSeq(t, sent), "UPDATE")
	peer.write(bytes.Replace(rejection, []byte("200 OK"), []byte("488 Rejected"), 1))
	requireTransactionIndexEvent(t, endpointAwait(t, updates), client.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 488)
	if got := string(dialog.Info().Contact.Value()); got != proposedLocal {
		t.Fatalf("local Contact after failed UPDATE = %q, want %q", got, proposedLocal)
	}

	const acceptedTarget = "sip:accepted@new-device.example.test"
	wire = dialogUsageWireRequest(peer, key, "UPDATE", "refresh-success", 53)
	wire = bytes.Replace(wire, []byte(newTarget), []byte(acceptedTarget), 1)
	peer.write(wire)
	server = endpointAwait(t, incoming)
	defer server.tx.Release()
	defer server.in.Release()
	requireDialogIdentityURI(t, dialog.Info().Target, newTarget)
	success, err := e.NewResponse(server.in, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(success)
	const successLocal = "<sip:caller@accepted-device.example.test>"
	if err := success.Message().AppendHeader(preparationHeader(t, "Contact", []byte(successLocal))); err != nil {
		t.Fatal(err)
	}
	result, _, err = server.tx.SendResponse(t.Context(), success)
	if err != nil || result.Err != nil {
		t.Fatalf("accept UPDATE: %v, %v", err, result.Err)
	}
	accepted := parseInviteACKFixture(t, peer.read())
	if accepted.StatusCode() == 100 {
		accepted = parseInviteACKFixture(t, peer.read())
	}
	if accepted.StatusCode() != 200 || endpointAwait(t, serverResults) != 200 {
		t.Fatalf("incoming accepted UPDATE response = %d, want 200", accepted.StatusCode())
	}
	requireDialogIdentityURI(t, dialog.Info().Target, acceptedTarget)
	requireDialogIdentityRoutes(t, dialog.Info(), strictRoute)
	if got := string(dialog.Info().Contact.Value()); got != successLocal {
		t.Fatalf("local Contact from admitted UPDATE success = %q, want %q", got, successLocal)
	}
}

func sendDialogRefreshTestRequest(t *testing.T, d *Dialog, peer inviteClientTestPeer, method, target string) (*Transaction, <-chan transactionIndexEvent, *sip.Message) {
	t.Helper()
	out, err := d.PrepareRequest(preparationMethod(t, []byte(method)), DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	if target != "" {
		if err := out.Message().SetRequestURI(routeTestURI(t, []byte(target))); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan transactionIndexEvent, 16)
	tx, err := d.SendRequest(t.Context(), out, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	sent := parseInviteACKFixture(t, peer.read())
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	return tx, events, sent
}

func TestDialogReinviteRefreshCommitsCapturedProgressBeforeError(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, d, peer)
	const route = "<sip:old-edge.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "refresh-progress", contact: "sip:old@device.example.test", recordRoute: []string{route}}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	type captured struct {
		tx       *Transaction
		template *InviteResponseTemplate
		err      error
	}
	ready := make(chan captured, 1)
	usage, err := d.AddUsage(DialogUsageOptions{
		Method:  sip.MethodInvite,
		Receive: func(*Dialog, *ReceiveContext) bool { return true },
		OnTransaction: func(dialog *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				template, err := dialog.CaptureInviteResponse(event.Receive)
				ready <- captured{tx.Retain(), template, err}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()
	peer.write(dialogUsageWireRequest(peer, d.Info().Key, "INVITE", "refresh-provisional", 75))
	r := endpointAwait(t, ready)
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.tx.Release()
	requireInviteCancelResponse(t, peer.read(), 100, sip.MethodInvite, 75)
	out, err := r.template.Prepare(183, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	for _, field := range []sip.Header{preparationHeader(t, "Require", []byte("100rel")), preparationHeader(t, "RSeq", []byte("201"))} {
		if err := out.Message().AppendHeader(field); err != nil {
			t.Fatal(err)
		}
	}
	replays := make(chan *InviteReplay, 1)
	result, _, err := r.tx.SendInviteProvisionalWithReplay(t.Context(), out, func(replay *InviteReplay, _ time.Time, _ TransactionTimers) { replays <- replay })
	if err != nil || result.Err != nil {
		t.Fatalf("send reliable progress = %v, %v", err, result.Err)
	}
	replay := endpointAwait(t, replays)
	replay.Release()
	requireInviteCancelResponse(t, peer.read(), 183, sip.MethodInvite, 75)
	requireDialogIdentityURI(t, d.Info().Target, "sip:alternate@contact.example.test")

	final, err := r.template.Prepare(488, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(final)
	result, _, err = r.tx.SendInviteResponse(t.Context(), final)
	if err != nil || result.Err != nil {
		t.Fatalf("send later final = %v, %v", err, result.Err)
	}
	requireInviteCancelResponse(t, peer.read(), 488, sip.MethodInvite, 75)
	requireDialogIdentityURI(t, d.Info().Target, "sip:alternate@contact.example.test")
	requireDialogIdentityRoutes(t, d.Info(), route)
}

func TestDialogUpdateRefreshRebuildsPreparedInitialFinalContact(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := newInviteClientTestPeer(t, e, false)
	const callID = "prepared-final-update@example.test"
	const earlyRoute = "<sip:edge.example.test;lr>"
	peer.write(fmt.Appendf(nil, "INVITE sip:service@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-early-prepared;rport\r\n"+
		"From: <sip:caller@example.test>;tag=prepared-peer\r\nTo: <sip:service@example.test>\r\nCall-ID: %s\r\nCSeq: 37 INVITE\r\n"+
		"Contact: <sip:caller@device.example.test>\r\nRecord-Route: %s\r\nContent-Length: 0\r\n\r\n",
		peer.address, callID, earlyRoute))
	in := inviteServerTransportReceive(t, requests)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
	d, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	provisional, err := d.PrepareInviteResponse(in, 180, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(provisional)
	result, _, err := tx.SendInviteResponse(t.Context(), provisional)
	if err != nil || result.Err != nil {
		t.Fatalf("send early INVITE response: %v, %v", err, result.Err)
	}
	requireInviteCancelResponse(t, peer.read(), 180, sip.MethodInvite, 37)
	final, err := d.PrepareInviteResponse(in, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(final)

	const refreshed = "<sip:service@refreshed-device.example.test>"
	registerEndpointDispatchTest(t, e, Module{
		Name: "early-update-new-local-contact",
		TransmitRequest: func(out *SendContext) error {
			m := out.Message()
			index, _, _ := m.FindHeaderByType(sip.HeaderContact, 0)
			return m.ReplaceHeader(index, preparationHeader(t, "Contact", []byte(refreshed)))
		},
	})
	update, events, sent := sendDialogRefreshTestRequest(t, d, peer, "UPDATE", "")
	peer.write(dialogUsageReply(preparedHeader(t, sent, sip.HeaderVia).Value(),
		preparedHeader(t, sent, sip.HeaderFrom).Value(), preparedHeader(t, sent, sip.HeaderTo).Value(),
		callID, preparedCSeq(t, sent), "UPDATE"))
	requireTransactionIndexEvent(t, endpointAwait(t, events), update.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	if got := string(d.Info().Contact.Value()); got != refreshed || d.Info().State != DialogEarly {
		t.Fatalf("early UPDATE Contact = %q in state %v", got, d.Info().State)
	}
	if got := string(preparedHeader(t, final.Message(), sip.HeaderContact).Value()); got == refreshed {
		t.Fatal("wire draft changed outside its submit scope")
	}
	result, _, err = tx.SendInviteResponse(t.Context(), final)
	if err != nil || result.Err != nil {
		t.Fatalf("submit previously prepared INVITE success: %v, %v", err, result.Err)
	}
	actual := requireInviteCancelResponse(t, peer.read(), 200, sip.MethodInvite, 37)
	if got := string(preparedHeader(t, actual, sip.HeaderContact).Value()); got != refreshed {
		t.Fatalf("final wire Contact = %q, want %q", got, refreshed)
	}
	requireDialogIdentityRoutes(t, d.Info(), earlyRoute)
}

func TestDialogUpdateRefreshLocalOnlyDoesNotBlockInitialFinalContact(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, d, peer)
	const tag = "update-early-local-only"
	const earlyTarget = "sip:early@device.example.test"
	const finalTarget = "sip:confirmed@device.example.test"
	(dialogIdentityReply{status: 180, tag: tag, contact: earlyTarget}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 180)

	update, events, sent := sendDialogRefreshTestRequest(t, d, peer, "UPDATE", "")
	key := d.Info().Key
	wire := dialogUsageReply(preparedHeader(t, sent, sip.HeaderVia).Value(),
		preparedHeader(t, sent, sip.HeaderFrom).Value(), preparedHeader(t, sent, sip.HeaderTo).Value(),
		key.CallID, preparedCSeq(t, sent), "UPDATE")
	peer.write(bytes.Replace(wire, []byte("Contact: <sip:other@contact.example.test>\r\n"), nil, 1))
	requireTransactionIndexEvent(t, endpointAwait(t, events), update.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	requireDialogIdentityURI(t, d.Info().Target, earlyTarget)
	(dialogIdentityReply{status: 200, tag: tag, contact: finalTarget}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionAccepted, 200)
	requireDialogIdentityURI(t, d.Info().Target, finalTarget)
}

func TestDialogUpdateRefreshRebuildsPreparedReinviteFinalContact(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	initial := sendDialogIdentityInvite(t, d, peer)
	const route = "<sip:edge.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "refresh-during-reinvite", contact: "sip:old@device.example.test", recordRoute: []string{route}}).send(t, peer, initial)
	requireTransactionIndexEvent(t, endpointAwait(t, initial.events), initial.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	type capture struct {
		tx       *Transaction
		template *InviteResponseTemplate
		err      error
	}
	ready := make(chan capture, 1)
	usage, err := d.AddUsage(DialogUsageOptions{
		Method:  sip.MethodInvite,
		Receive: func(*Dialog, *ReceiveContext) bool { return true },
		OnTransaction: func(dialog *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				template, err := dialog.CaptureInviteResponse(event.Receive)
				ready <- capture{tx.Retain(), template, err}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	key := d.Info().Key
	peer.write(dialogUsageWireRequest(peer, key, "INVITE", "refresh-pending-final", 75))
	reinvite := endpointAwait(t, ready)
	defer reinvite.tx.Release()
	if reinvite.err != nil {
		t.Fatal(reinvite.err)
	}
	requireInviteCancelResponse(t, peer.read(), 100, sip.MethodInvite, 75)
	final, err := reinvite.template.Prepare(200, "")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(final)

	entered := make(chan struct{})
	unblock := make(chan struct{})
	var blocked atomic.Bool
	const refreshed = "<sip:caller@update-live.example.test>"
	registerEndpointDispatchTest(t, e, Module{
		Name: "reinvite-final-contact-before-admission",
		TransmitRequest: func(out *SendContext) error {
			m := out.Message()
			if string(m.Method().Token()) != "UPDATE" {
				return nil
			}
			index, _, _ := m.FindHeaderByType(sip.HeaderContact, 0)
			return m.ReplaceHeader(index, preparationHeader(t, "Contact", []byte(refreshed)))
		},
		TransmitResponse: func(out *SendContext) error {
			if out.Message().StatusCode() == 200 && blocked.CompareAndSwap(false, true) {
				close(entered)
				<-unblock
			}
			return nil
		},
	})
	finalResults := make(chan error, 1)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		result, _, err := reinvite.tx.SendInviteResponse(t.Context(), final)
		finalResults <- errors.Join(err, result.Err)
	}()
	defer func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
		<-joined
	}()
	endpointAwait(t, entered)

	update, events, sent := sendDialogRefreshTestRequest(t, d, peer, "UPDATE", "")
	peer.write(dialogUsageReply(preparedHeader(t, sent, sip.HeaderVia).Value(),
		preparedHeader(t, sent, sip.HeaderFrom).Value(), preparedHeader(t, sent, sip.HeaderTo).Value(),
		key.CallID, preparedCSeq(t, sent), "UPDATE"))
	requireTransactionIndexEvent(t, endpointAwait(t, events), update.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	if got := string(d.Info().Contact.Value()); got != refreshed {
		t.Fatalf("local UPDATE contact = %q, want %q", got, refreshed)
	}
	close(unblock)
	if err := endpointAwait(t, finalResults); !errors.Is(err, ErrInvalidDialog) || final.Message() == nil {
		t.Fatalf("admission allowed stale re-INVITE final or lost its draft: %v", err)
	}
	result, _, err := reinvite.tx.SendInviteResponse(t.Context(), final)
	if err != nil || result.Err != nil {
		t.Fatalf("retry re-INVITE success with current Contact: %v, %v", err, result.Err)
	}
	actual := requireInviteCancelResponse(t, peer.read(), 200, sip.MethodInvite, 75)
	if got := string(preparedHeader(t, actual, sip.HeaderContact).Value()); got != refreshed {
		t.Fatalf("re-INVITE final Contact = %q, want %q", got, refreshed)
	}
	requireDialogIdentityRoutes(t, d.Info(), route)
}

func TestDialogUpdateRefreshSurvivesOlderAdmittedInviteWriteCompletion(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	info := d.Info()
	info.State, info.Key.RemoteTag = DialogConfirmed, "late-invite-write"
	earlier := preparationHeader(t, "Contact", []byte("<sip:caller@older.example.test>"))
	later := preparationHeader(t, "Contact", []byte("<sip:caller@latest.example.test>"))
	reinvite := &transactionRecord{
		endpoint:    e,
		dialog:      d.record,
		Transaction: transaction.Transaction{Identity: transactionIdentity{Key: transactionFixtureKey(t, TransactionServer, "INVITE", "fixture"), CSeq: 75}},
	}
	update := &transactionRecord{
		endpoint:    e,
		dialog:      d.record,
		Transaction: transaction.Transaction{Identity: transactionIdentity{Key: transactionFixtureKey(t, TransactionClient, "UPDATE", "fixture"), CSeq: 8}},
	}
	e.mu.Lock()
	err := d.record.setInfoLocked(info)
	if err == nil {
		err = reinvite.reserveDialogServerRefreshLocked(earlier)
	}
	if err == nil {
		err = update.commitDialogRefreshLocked(d.record, nil, later)
	}
	reinvite.commitDialogServerRefreshLocked()
	e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Info().Contact.Value(); !bytes.Equal(got, later.Value()) {
		t.Fatalf("local Contact after older write completed = %q, want %q", got, later.Value())
	}
}
