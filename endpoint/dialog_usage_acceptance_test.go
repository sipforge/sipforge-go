package endpoint

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func dialogUsageWireRequest(peer inviteClientTestPeer, key DialogKey, method, branch string, cseq uint32) []byte {
	return fmt.Appendf(nil, "%s sip:caller@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport\r\n"+
		"From: <sip:service@example.test>;tag=%s\r\nTo: <sip:caller@example.test>;tag=%s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n"+
		"Max-Forwards: 70\r\nContact: <sip:alternate@contact.example.test>\r\nRecord-Route: <sip:alternate-proxy.example.test;lr>\r\nContent-Length: 0\r\n\r\n",
		method, peer.address, branch, key.RemoteTag, key.LocalTag, key.CallID, cseq, method)
}

func TestDialogUsageIncomingSequenceAndCallbacks(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile(), ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 128}})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	const target, route = "sip:service@contact.example.test", "<sip:edge.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "usage-peer-tag", contact: target, recordRoute: []string{route}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	start := dialog.Info()
	if start.HasRemoteCSeq {
		t.Fatal("outbound dialog began with a remote CSeq")
	}

	type observation struct {
		source      string
		info        DialogInfo
		tx          TransactionInfo
		association DialogKey
		err         error
	}
	events := make(chan observation, 32)
	second, err := dialog.AddUsage(DialogUsageOptions{
		Priority: 20,
		Receive: func(d *Dialog, _ *ReceiveContext) bool {
			events <- observation{source: "second receive", info: d.Info()}
			return false
		},
		OnTransaction: func(d *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				events <- observation{source: "second Trying", info: d.Info(), tx: tx.Info()}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Release)
	first, err := dialog.AddUsage(DialogUsageOptions{
		Priority: 10,
		Receive: func(d *Dialog, in *ReceiveContext) bool {
			source := "first receive"
			if in.Message().Method().Kind() == sip.MethodAck {
				source = "ACK"
			}
			associated := in.Dialog()
			defer associated.Release()
			events <- observation{source: source, info: d.Info(), tx: in.Transaction().Info(), association: associated.Info().Key}
			return true
		},
		OnTransaction: func(d *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind != TransactionReceive || event.Previous != TransactionNull {
				return
			}
			code := 200
			if string(tx.Info().Method.Token()) == "UPDATE" {
				code = 488
			}
			out, err := e.NewResponse(event.Receive, code, "")
			if err == nil {
				defer releaseUnsentDialogUsageDraft(out)
				if tx.Info().Method.Kind() == sip.MethodInvite {
					_, _, err = tx.SendInviteResponse(t.Context(), out)
				} else {
					_, _, err = tx.SendResponse(t.Context(), out)
				}
			}
			events <- observation{source: "first Trying", info: d.Info(), tx: tx.Info(), err: err}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Release)

	checkResponse := func(wire []byte, code int, method string, cseq uint32) {
		t.Helper()
		response := parseInviteACKFixture(t, wire)
		gotCSeq, gotMethod, _ := preparedHeader(t, response, sip.HeaderCSeq).CSeq()
		if response.StatusCode() != code || gotCSeq != cseq || string(gotMethod.Token()) != method {
			t.Fatalf("response = %d [%d %s]; want %d [%d %s]\n%s", response.StatusCode(), gotCSeq, gotMethod.Token(), code, cseq, method, wire)
		}
	}
	request := func(method string, cseq uint32, branch string, code int) ([]byte, []byte, TransactionKey) {
		t.Helper()
		wire := dialogUsageWireRequest(peer, start.Key, method, branch, cseq)
		peer.write(wire)
		var key TransactionKey
		for i, source := range []string{"first receive", "first Trying", "second Trying"} {
			got := endpointAwait(t, events)
			wantState := TransactionTrying
			if i == 0 {
				wantState = TransactionNull
				key = got.tx.Key
			}
			if got.err != nil || got.source != source || got.tx.Key != key || got.tx.Role != TransactionServer || got.tx.State != wantState ||
				got.tx.CSeq != cseq || got.info.Key != start.Key || !got.info.HasRemoteCSeq || got.info.RemoteCSeq != cseq ||
				got.info.NextLocalCSeq != start.NextLocalCSeq || (i == 0 && got.association != start.Key) {
				t.Fatalf("observation %d for %d %s = %+v; want %s with state %v and dialog remote CSeq %d", i, cseq, method, got, source, wantState, cseq)
			}
		}
		response := peer.read()
		if method == "INVITE" && parseInviteACKFixture(t, response).StatusCode() == 100 {
			checkResponse(response, 100, method, cseq)
			response = peer.read()
		}
		checkResponse(response, code, method, cseq)
		return wire, response, key
	}
	wire, final, _ := request("OPTIONS", 53, "usage-first", 200)
	peer.write(wire)
	if duplicate := peer.read(); !bytes.Equal(duplicate, final) {
		t.Fatalf("duplicate OPTIONS response changed from %q to %q", final, duplicate)
	}
	request("UPDATE", 55, "usage-gap", 488)
	lower := dialogUsageWireRequest(peer, start.Key, "OPTIONS", "usage-lower", 51)
	peer.write(lower)
	failure := peer.read()
	checkResponse(failure, 500, "OPTIONS", 51)
	peer.write(lower)
	if replay := peer.read(); !bytes.Equal(failure, replay) {
		t.Fatalf("duplicate of low-CSeq OPTIONS changed from %q to %q", failure, replay)
	}
	if got := dialog.Info().RemoteCSeq; got != 55 {
		t.Fatalf("remote CSeq after rejection = %d; want 55", got)
	}
	endpointQuiet(t, events)
	request("OPTIONS", 55, "usage-equal", 200)
	requireDialogIdentityURI(t, dialog.Info().Target, target)

	_, _, reinviteKey := request("INVITE", 57, "usage-reinvite", 200)
	request("OPTIONS", 59, "usage-next", 200)
	e.mu.Lock()
	beforeACK := e.transactions.Len()
	e.mu.Unlock()
	peer.write(dialogUsageWireRequest(peer, start.Key, "ACK", "usage-ack", 57))
	seen := endpointAwait(t, events)
	if seen.source != "ACK" || seen.association != start.Key || seen.info.RemoteCSeq != 59 ||
		seen.tx.Key != reinviteKey || seen.tx.State != TransactionAccepted {
		t.Fatalf("ACK dispatch = %+v; want associated Accepted INVITE and unchanged remote CSeq 59", seen)
	}
	e.mu.Lock()
	afterACK := e.transactions.Len()
	e.mu.Unlock()
	if afterACK != beforeACK {
		t.Fatalf("ACK changed transaction count from %d to %d", beforeACK, afterACK)
	}
	info := dialog.Info()
	if info.Key != start.Key || info.RemoteCSeq != 59 || info.NextLocalCSeq != start.NextLocalCSeq {
		t.Fatalf("dialog after ACK = %+v; want original key and unchanged sequences", info)
	}
	requireDialogIdentityURI(t, info.Target, "sip:alternate@contact.example.test")
	requireDialogIdentityRoutes(t, info, route)
	endpointQuiet(t, events)
}

func TestDialogUsageOrdinaryOutgoingRepliesPreserveRoutes(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	const target, route = "sip:service@contact.example.test", "<sip:edge.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "usage-reply-peer", contact: target, recordRoute: []string{route}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	start := dialog.Info()
	localRefresh := preparationHeader(t, "Contact", []byte("<sip:caller@refreshed.example.test>"))
	registerEndpointDispatchTest(t, e, Module{
		Name: "ordinary-invite-local-contact",
		TransmitRequest: func(out *SendContext) error {
			if out.Message().Method().Kind() == sip.MethodInvite {
				index, _, _ := out.Message().FindHeaderByType(sip.HeaderContact, 0)
				return out.Message().ReplaceHeader(index, localRefresh)
			}
			return nil
		},
	})
	for _, method := range []string{"OPTIONS", "INVITE"} {
		t.Run(method, func(t *testing.T) {
			current := dialog.Info().NextLocalCSeq
			out, err := dialog.PrepareRequest(preparationMethod(t, []byte(method)), DialogRequestOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer releaseUnsentDialogUsageDraft(out)
			events := make(chan transactionIndexEvent, 16)
			tx, err := dialog.SendRequest(t.Context(), out, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(events))
			if err != nil || tx == nil {
				t.Fatalf("submit dialog %s = %v, %v", method, tx, err)
			}
			t.Cleanup(tx.Release)
			sent := parseInviteACKFixture(t, peer.read())
			state, final := TransactionCalling, TransactionCompleted
			if method == "INVITE" {
				final = TransactionAccepted
			}
			requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, state, 0)
			wantState := dialog.Info()
			if got := preparedCSeq(t, sent); got != current || wantState.NextLocalCSeq != current+1 || string(sent.Method().Token()) != method {
				t.Fatalf("wire %s CSeq %d, next dialog CSeq %d; want %d and %d", sent.Method().Token(), got, wantState.NextLocalCSeq, current, current+1)
			}
			via := preparedHeader(t, sent, sip.HeaderVia).Value()
			from := preparedHeader(t, sent, sip.HeaderFrom).Value()
			to := preparedHeader(t, sent, sip.HeaderTo).Value()
			if method == "INVITE" {
				badTo := []byte("<sip:service@example.test>;tag=foreign")
				peer.write(dialogUsageReply(via, from, badTo, start.Key.CallID, current, method))
				rejected := endpointAwait(t, events)
				if rejected.event.Err == nil || rejected.info.State != state {
					t.Fatalf("in-dialog INVITE settled on an unrelated To tag: %+v", rejected)
				}
			}
			peer.write(dialogUsageReply(via, from, to, start.Key.CallID, current, method))
			event := endpointAwait(t, events)
			requireTransactionIndexEvent(t, event, tx.Info().Key, TransactionReceive, state, final, 200)
			if event.event.Err != nil {
				t.Fatalf("matching dialog response rejected: %v", event.event.Err)
			}
			after := dialog.Info()
			if after.Key != start.Key || after.State != DialogConfirmed || after.NextLocalCSeq != current+1 {
				t.Fatalf("dialog after outgoing %s = %+v; want same confirmed branch", method, after)
			}
			requireDialogIdentityRoutes(t, after, route)
			if method == "OPTIONS" {
				requireDialogIdentityURI(t, after.Target, target)
			} else {
				requireDialogIdentityURI(t, after.Target, "sip:other@contact.example.test")
				if !bytes.Equal(after.Contact.Value(), localRefresh.Value()) ||
					!bytes.Equal(preparedHeader(t, sent, sip.HeaderContact).Value(), localRefresh.Value()) {
					t.Fatal("successful request did not retain the transmitted local Contact")
				}
				ack, err := dialog.PrepareSuccessACK(tx)
				if err != nil {
					t.Fatal(err)
				}
				defer ack.Release()
				requireDialogIdentityURI(t, ack.Message().RequestURI(), "sip:other@contact.example.test")
				if got := preparedCSeq(t, ack.Message()); got != current || dialog.Info().NextLocalCSeq != current+1 {
					t.Fatalf("re-INVITE ACK CSeq %d, want admitted %d without advancing dialog", got, current)
				}
			}
		})
	}
}

func dialogUsageReply(via, from, to []byte, id string, cseq uint32, method string) []byte {
	return fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n"+
		"Contact: <sip:other@contact.example.test>\r\nRecord-Route: <sip:unrelated.example.test;lr>\r\nContent-Length: 0\r\n\r\n",
		via, from, to, id, cseq, method)
}

func TestDialogUsageUnhandledRequestsCanReachEndpointModules(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	type moduleObservation struct {
		dialog   DialogInfo
		tx       TransactionInfo
		txDialog DialogKey
		err      error
	}
	received := make(chan moduleObservation, 8)
	registerEndpointDispatchTest(t, e, Module{
		Name:     "respond-to-unhandled-dialog-requests",
		Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			associated := in.Dialog()
			defer associated.Release()
			tx := in.Transaction()
			got := moduleObservation{dialog: associated.Info(), tx: tx.Info()}
			inspect := func(tx *Transaction) {
				held := tx.Dialog()
				defer held.Release()
				got.txDialog = held.Info().Key
			}
			if tx == nil {
				result, _, err := e.RespondStateful(t.Context(), in, 200, "", nil, nil, StatefulResponseOptions{WithTransaction: inspect})
				got.err = err
				if got.err == nil {
					got.err = result.Err
				}
			} else {
				inspect(tx)
				out, err := e.NewResponse(in, 200, "")
				if err == nil {
					defer releaseUnsentDialogUsageDraft(out)
					result, _, err := tx.SendResponse(t.Context(), out)
					got.err = err
					if got.err == nil {
						got.err = result.Err
					}
				} else {
					got.err = err
				}
			}
			received <- got
			return true
		},
	})
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	(dialogIdentityReply{status: 200, tag: "usage-unhandled-peer", contact: "sip:service@contact.example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	key := dialog.Info().Key
	probe := func(cseq uint32, wantState TransactionState) {
		t.Helper()
		peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", fmt.Sprintf("usage-unhandled-%d", cseq), cseq))
		got := endpointAwait(t, received)
		if got.err != nil || got.dialog.Key != key || got.txDialog != key || !got.dialog.HasRemoteCSeq || got.dialog.RemoteCSeq != cseq || got.tx.State != wantState {
			t.Fatalf("fallback for CSeq %d = %+v; want dialog association and transaction state %v", cseq, got, wantState)
		}
		if response := parseInviteACKFixture(t, peer.read()); response.StatusCode() != 200 {
			t.Fatalf("fallback response = %d; want 200", response.StatusCode())
		}
	}
	probe(53, 0)
	probedUsage := make(chan TransactionState, 1)
	usage, err := dialog.AddUsage(DialogUsageOptions{
		Receive: func(_ *Dialog, in *ReceiveContext) bool {
			probedUsage <- in.Transaction().Info().State
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	probe(55, TransactionTrying)
	if got := endpointAwait(t, probedUsage); got != TransactionNull {
		t.Fatalf("unhandled usage observed transaction state %v; want Null", got)
	}
	usage.Release()
	peer.write(dialogUsageWireRequest(peer, key, "OPTIONS", "usage-unhandled-lower", 51))
	if response := parseInviteACKFixture(t, peer.read()); response.StatusCode() != 500 {
		t.Fatalf("older CSeq without usages = %d; want 500", response.StatusCode())
	}
	endpointQuiet(t, received)
	endpointQuiet(t, probedUsage)
}

func releaseUnsentDialogUsageDraft(out *SendContext) {
	if out.Message() != nil {
		out.Release()
	}
}
