package endpoint

import (
	"fmt"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestMessageInDialogUsesExistingRouteWithoutContact(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	const (
		target       = "sip:recipient@contact.example.test"
		primaryRoute = "<sip:near-edge.example.test;lr>"
		secondRoute  = "<sip:far-edge.example.test;lr>"
		localContact = "<sip:sender@device.example.test>"
		payload      = "Здравствуйте\n"
	)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:sender@example.test>"), RemoteText: []byte("<sip:recipient@example.test>"),
		ContactText: []byte(localContact),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	dialogIdentityReply{
		status: 200, tag: "message-dialog-recipient", contact: target, recordRoute: []string{secondRoute, primaryRoute},
	}.send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	ack, err := dialog.PrepareSuccessACK(invite.tx)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(ack)
	result, pending, err := dialog.SendSuccessACK(t.Context(), ack, peer.transport, peer.address, nil)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send ACK = %+v, %t, %v", result, pending, err)
	}
	if received := parseInviteACKFixture(t, peer.read()); received.Method().Kind() != sip.MethodAck {
		t.Fatalf("initial INVITE acknowledgement method = %q", received.Method().Token())
	}
	before := dialog.Info()
	if before.State != DialogConfirmed || string(before.Contact.Value()) != localContact {
		t.Fatalf("dialog setup state = %v, Contact = %q", before.State, before.Contact.Value())
	}
	e.mu.Lock()
	beforeRecords := e.dialogs.Len()
	e.mu.Unlock()

	out, err := dialog.PrepareRequest(preparationMethod(t, []byte("MESSAGE")), DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	if _, contact, present := out.Message().FindHeaderByType(sip.HeaderContact, 0); present {
		t.Errorf("MESSAGE draft contains default Contact %q", contact.Value())
	}
	if got := preparedCSeq(t, out.Message()); got != before.NextLocalCSeq || dialog.Info().NextLocalCSeq != got {
		t.Fatalf("draft CSeq = %d, want the unconsumed dialog CSeq %d", got, before.NextLocalCSeq)
	}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	events := make(chan transactionIndexEvent, 16)
	tx, err := dialog.SendRequest(t.Context(), out, DialogSendOptions{Transport: peer.transport, Peer: peer.address}, transactionIndexOwner(events))
	if err != nil || tx == nil {
		t.Fatalf("send in-dialog MESSAGE = %v, %v", tx, err)
	}
	defer tx.Release()
	sent := parseInviteACKFixture(t, peer.read())
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	key := before.Key
	callID, _ := preparedHeader(t, sent, sip.HeaderCallID).CallID()
	if string(sent.Method().Token()) != "MESSAGE" || preparedCSeq(t, sent) != before.NextLocalCSeq ||
		string(callID) != key.CallID || preparedTag(t, sent, sip.HeaderFrom) != key.LocalTag || preparedTag(t, sent, sip.HeaderTo) != key.RemoteTag {
		t.Fatalf("wire MESSAGE lost dialog identity or CSeq: %+v", key)
	}
	requireDialogIdentityURI(t, sent.RequestURI(), target)
	if got, want := inviteACKValues(sent, "Route"), []string{primaryRoute, secondRoute}; !slices.Equal(got, want) {
		t.Errorf("wire MESSAGE Route = %q, want %q", got, want)
	}
	if _, contact, present := sent.FindHeaderByType(sip.HeaderContact, 0); present {
		t.Errorf("wire MESSAGE contains default Contact %q", contact.Value())
	}
	if got := sent.Body(); got == nil || string(got.Bytes()) != payload || string(got.MediaType().Type) != "text" || string(got.MediaType().Subtype) != "plain" {
		t.Fatalf("wire MESSAGE body = %v, want text/plain with %d octets", got, len(payload))
	}
	peer.write(fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d MESSAGE\r\nContent-Length: 0\r\n\r\n",
		preparedHeader(t, sent, sip.HeaderVia).Value(), preparedHeader(t, sent, sip.HeaderFrom).Value(),
		preparedHeader(t, sent, sip.HeaderTo).Value(), callID, before.NextLocalCSeq))
	final := endpointAwait(t, events)
	requireTransactionIndexEvent(t, final, tx.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	if final.event.Err != nil || !final.associated || final.callID != key.CallID {
		t.Fatalf("MESSAGE response lost transaction association: %+v", final)
	}
	associated := tx.Dialog()
	if associated == nil {
		t.Fatal("MESSAGE transaction has no dialog after its final response")
	}
	defer associated.Release()
	e.mu.Lock()
	afterRecords, registered := e.dialogs.Len(), e.dialogs.Find(key)
	e.mu.Unlock()
	if associated.record != dialog.record || registered != dialog.record || beforeRecords != afterRecords {
		t.Fatalf("MESSAGE changed the existing dialog association or record count (%d to %d)", beforeRecords, afterRecords)
	}
	after := associated.Info()
	if after.State != DialogConfirmed || after.NextLocalCSeq != before.NextLocalCSeq+1 || string(after.Contact.Value()) != localContact {
		t.Fatalf("dialog after MESSAGE has state %v, next CSeq %d, Contact %q", after.State, after.NextLocalCSeq, after.Contact.Value())
	}
	requireDialogIdentityURI(t, after.Target, target)
	requireDialogIdentityRoutes(t, after, primaryRoute, secondRoute)
}
