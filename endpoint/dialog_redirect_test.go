package endpoint

import (
	"errors"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogPrepareRedirectInviteKeepsLogicalTemplateAndFreshIdentity(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte(`"Original" <sip:called@example.test>;purpose=fixture`),
		OnFork: func(*Dialog, *ReceiveContext) {}, OnEarlyFork: func(*Dialog, *ReceiveContext) {},
	})
	const logicalRoute = "<sip:initial-proxy.example.test;lr>"
	if err := d.SetInitialRoutes(preparationHeader(t, "Route", []byte(logicalRoute))); err != nil {
		t.Fatal(err)
	}
	out, err := d.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	for _, field := range []struct{ name, value string }{
		{"Authorization", "Bearer fixture-origin"}, {"Proxy-Authorization", "Bearer fixture-proxy"}, {"Subject", "original invitation"},
	} {
		if err := out.Message().AppendHeader(preparationHeader(t, field.name, []byte(field.value))); err != nil {
			t.Fatal(err)
		}
	}
	index, _, _ := out.Message().FindHeaderByType(sip.HeaderMaxForwards, 0)
	if err := out.Message().ReplaceHeader(index, preparationHeader(t, "Max-Forwards", []byte("41"))); err != nil {
		t.Fatal(err)
	}
	body, err := sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, []byte("original body"))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	template, err := out.Message().Clone()
	if err != nil {
		t.Fatal(err)
	}
	if err := template.AppendHeader(preparationHeader(t, "v", []byte("SIP/2.0/UDP old.example.test;branch=z9hG4bK-older"))); err != nil {
		t.Fatal(err)
	}
	events := make(chan transactionIndexEvent, 16)
	tx, err := d.NewInviteTransaction(out, transactionIndexOwner(events))
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{})
	if err != nil || pending || result.Err != nil {
		t.Fatalf("initial send = %+v, pending %t, %v", result, pending, err)
	}
	invite := dialogIdentityInvite{message: parseInviteACKFixture(t, peer.read()), tx: tx}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	(dialogIdentityReply{status: 180, tag: "previous", contact: "sip:early@example.test", recordRoute: []string{"<sip:early-proxy.example.test;lr>"}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 180)
	(dialogIdentityReply{status: 302, tag: "previous", contact: "sip:late@example.test"}).send(t, peer, invite)
	if ack := parseInviteACKFixture(t, peer.read()); ack.Method().Kind() != sip.MethodAck {
		t.Fatal("original 302 was not acknowledged")
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionCompleted, 302)
	if d.Info().State != DialogTerminated {
		t.Fatalf("redirecting branch remained live: %+v", d.Info())
	}
	target, err := sip.ParseURI([]byte("sip:redirect%2Fuser@example.test;method=BYE;transport=udp;x=a%2Fb"), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	next, retry, err := d.PrepareRedirectInvite(template, target, true)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	defer releaseUnsentDialogUsageDraft(retry)
	got := retry.Message()
	const expectedTarget = "sip:redirect%2Fuser@example.test;transport=udp;x=a%2Fb"
	if raw, err := got.RequestTargetText(); err != nil || string(raw) != expectedTarget {
		t.Fatalf("redirect target = %q, %v; want %q", raw, err, expectedTarget)
	}
	if to := preparedHeader(t, got, sip.HeaderTo); string(to.Value()) != "<sip:redirect%2Fuser@example.test;x=a%2Fb>" {
		t.Fatalf("replacement To = %q", to.Value())
	}
	if gotCSeq := preparedCSeq(t, got); gotCSeq != tx.Info().CSeq+1 || next.Info().NextLocalCSeq != gotCSeq {
		t.Fatalf("redirect CSeq = %d, dialog %+v", gotCSeq, next.Info())
	}
	for _, kind := range []sip.HeaderType{sip.HeaderFrom, sip.HeaderCallID, sip.HeaderContact, sip.HeaderMaxForwards} {
		if actual, want := preparedHeader(t, got, kind).Value(), preparedHeader(t, template, kind).Value(); string(actual) != string(want) {
			t.Fatalf("redirect header %v = %q; want %q", kind, actual, want)
		}
	}
	if routes := inviteACKValues(got, "Route"); !slices.Equal(routes, []string{logicalRoute}) ||
		string(got.Body().Bytes()) != "original body" ||
		len(inviteACKValues(got, "Authorization")) != 0 || len(inviteACKValues(got, "Proxy-Authorization")) != 0 ||
		!slices.Equal(inviteACKValues(got, "Subject"), []string{"original invitation"}) {
		t.Fatal("redirect did not preserve the logical Route, body and Subject or remove both credentials")
	}
	if vias := inviteACKValues(got, "Via"); len(vias) != 1 || vias[0] != "" || next.record.onFork == nil || next.record.onEarlyFork == nil {
		t.Fatal("redirect kept old Via or lost application fork callbacks")
	}
	retryTx, err := next.NewInviteTransaction(retry, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer retryTx.Release()
	if branch := retryTx.Info().Branch; branch == "" || branch == tx.Info().Branch {
		t.Fatalf("redirect Via branch = %q; original %q", branch, tx.Info().Branch)
	}
	third, again, err := next.PrepareRedirectInvite(template, target, false)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Release()
	defer again.Release()
	if got, want := string(preparedHeader(t, again.Message(), sip.HeaderTo).Value()), string(preparedHeader(t, template, sip.HeaderTo).Value()); got != want {
		t.Fatalf("ordinary follow To = %q; want original %q", got, want)
	}
	if seq := preparedCSeq(t, again.Message()); seq != retryTx.Info().CSeq+1 {
		t.Fatalf("third attempt sequence = %d; previous %d", seq, retryTx.Info().CSeq)
	}
}

func TestDialogPrepareRedirectInviteRejectsQueryAndSIPSDowngrade(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sips:caller@example.test>"), RemoteText: []byte("<sips:called@example.test>"),
	})
	original, err := d.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	defer original.Release()
	for _, candidate := range []string{"sip:target@example.test", "sips:target@example.test?Subject=unsolicited"} {
		target, err := sip.ParseURI([]byte(candidate), sip.URIParseOptions{})
		if err != nil {
			t.Fatal(err)
		}
		next, out, err := d.PrepareRedirectInvite(original.Message(), target, false)
		if !errors.Is(err, ErrInvalidDialogURI) || next != nil || out != nil {
			next.Release()
			out.Release()
			t.Fatalf("candidate %q = dialog %p output %p error %v", candidate, next, out, err)
		}
	}
}
