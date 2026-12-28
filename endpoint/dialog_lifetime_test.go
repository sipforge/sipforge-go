package endpoint

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogRegistryRetainsThroughTransactionAndLookup(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	peer := newInviteServerTestPeer(t, e, false)
	const id = "Mixed-Case@dialog.example.test"
	wire := peer.request("INVITE", "z9hG4bK-dialog-lifetime", "", id, "", 27)
	wire = bytes.Replace(wire, []byte(";tag=invite-server-fixture"), []byte(";tag=Peer-Exact"), 1)
	wire = bytes.Replace(wire, []byte("\r\nContent-Length:"), []byte("\r\nContact: <sip:remote@127.0.0.1>\r\nContent-Length:"), 1)
	peer.write(wire)
	in := requireInviteServerCoreRequest(t, requests, "INVITE", id)
	t.Cleanup(in.Release)
	destroyed := make(chan DialogKey, 1)
	tx, err := e.NewInviteServerTransaction(in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(tx *Transaction, event TransactionEvent) {
		if event.State == TransactionDestroyed {
			d := tx.Dialog()
			if d == nil {
				destroyed <- DialogKey{}
				return
			}
			defer d.Release()
			destroyed <- d.Info().Key
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	dialog, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil || dialog == nil {
		t.Fatalf("create server dialog = %v, %v", dialog, err)
	}
	t.Cleanup(func() { dialog.Release() })
	key := dialog.Info().Key
	if key.CallID != id || key.RemoteTag != "Peer-Exact" || key.LocalTag == "" {
		t.Fatalf("server dialog key = %+v", key)
	}
	for _, other := range []DialogKey{
		{CallID: "mixed-case@dialog.example.test", LocalTag: key.LocalTag, RemoteTag: key.RemoteTag},
		{CallID: id, LocalTag: key.LocalTag, RemoteTag: "peer-exact"},
		{CallID: id, LocalTag: key.RemoteTag, RemoteTag: key.LocalTag},
	} {
		if found := e.FindDialog(other); found != nil {
			found.Release()
			t.Fatalf("inexact dialog identity matched: %+v", other)
		}
	}
	const unrelatedID = "other-call@dialog.example.test"
	peer.write(bytes.Replace(wire, []byte(id), []byte(unrelatedID), 1))
	unrelated := requireInviteServerCoreRequest(t, requests, "INVITE", unrelatedID)
	t.Cleanup(unrelated.Release)
	if err := tx.FeedRequest(unrelated); !errors.Is(err, ErrInvalidDialog) || tx.Info().State != TransactionNull {
		t.Fatalf("same-branch request with wrong Call-ID advanced the server dialog: %+v, %v", tx.Info(), err)
	}
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	out, err := dialog.PrepareInviteResponse(in, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	result, pending, err := tx.SendInviteResponse(t.Context(), out)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send establishment response = %+v, pending %t, %v", result, pending, err)
	}
	if message, err := sip.Parse(peer.read()); err != nil || message.StatusCode() != 200 {
		t.Fatalf("server establishment wire = %v, %v", message, err)
	}
	dialog.Release()
	dialog = nil
	lookup := e.FindDialog(key)
	if lookup == nil || lookup.Info().State != DialogConfirmed {
		t.Fatal("pending accepted transaction did not retain the confirmed dialog")
	}
	t.Cleanup(func() { lookup.Release() })
	if err := tx.Terminate(200); err != nil {
		t.Fatal(err)
	}
	if got := endpointAwait(t, destroyed); got != key {
		t.Fatalf("dialog through transaction destruction = %+v, want %+v", got, key)
	}
	if tx.Dialog() != nil || in.Transaction() != nil {
		t.Fatal("retired transaction retained a scoped dialog association")
	}
	if !e.WithDialog(key, func(borrow *Dialog) {
		lookup.Release()
		lookup = nil
		if got := borrow.Info().Key; got != key {
			t.Fatalf("borrowed lookup lost its protected dialog: %+v", got)
		}
	}) {
		t.Fatal("retained lookup did not keep the dialog indexed after transaction cleanup")
	}
	if found := e.FindDialog(key); found != nil {
		found.Release()
		t.Fatal("last temporary hold released while dialog remained indexed")
	}
}

func TestDialogRegistryChargesFullOwnedTargetAndRollsBackUpdate(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{DialogBytes: 1024}})
	t.Cleanup(func() { _ = e.Close() })
	options := ClientDialogOptions{LocalText: []byte("<sip:local@example.test>"), RemoteText: []byte("<sip:remote@example.test>")}
	largeTarget := []byte("sip:remote@example.test?Subject=" + strings.Repeat("a", 4096))
	large := options
	large.TargetText = largeTarget
	if d, err := e.NewClientDialog(large); d != nil || !errors.Is(err, ErrEndpointCapacity) {
		if d != nil {
			d.Release()
		}
		t.Fatalf("dialog with oversized retained URI headers = %v, %v", d, err)
	}
	d, err := e.NewClientDialog(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	target, err := sip.ParseURI(largeTarget, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := d.Info()
	proposed := before
	proposed.Key.RemoteTag = "uncommitted"
	proposed.State = DialogEarly
	proposed.Target = target
	e.mu.Lock()
	err = d.record.setInfoLocked(proposed)
	e.mu.Unlock()
	if after := d.Info(); !errors.Is(err, ErrEndpointCapacity) || after.Key != before.Key || after.State != before.State ||
		!after.Target.Match(before.Target, sip.SIPURIMatchOptions{}) {
		t.Fatalf("denied branch update changed the snapshot from %+v to %+v, err %v", before, after, err)
	}
	if d := e.FindDialog(proposed.Key); d != nil {
		d.Release()
		t.Fatal("denied branch update changed the dialog index")
	}
}

func TestServerDialogOwnsOriginalToHeaderName(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	const request = "INVITE sip:local@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 127.0.0.1:5061;branch=z9hG4bK-dialog-to-storage\r\n" +
		"From: <sip:remote@example.test>;tag=peer\r\nTo: <sip:local@example.test>\r\n" +
		"Contact: <sip:remote@127.0.0.1>\r\nCall-ID: dialog-to-storage@example.test\r\n" +
		"CSeq: 27 INVITE\r\nContent-Length: 0\r\n\r\n"
	input := []byte(request)
	message, err := sip.Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	in := &ReceiveContext{message: message, endpoint: e}
	tx, err := e.NewInviteServerTransaction(in, InviteServerOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Release)
	dialog, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	in.message = nil
	clear(input)
	if got := string(dialog.Info().Local.WireName()); got != "To" {
		t.Fatalf("dialog Local header name after receive storage reuse = %q; want To", got)
	}
	copy, err := sip.Parse([]byte(request))
	if err != nil {
		t.Fatal(err)
	}
	out, err := dialog.PrepareInviteResponse(&ReceiveContext{message: copy, endpoint: e}, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(out.Release)
	if wire := encodePrepared(t, out.Message()); !bytes.Contains(wire, []byte("\r\nTo: <sip:local@example.test>;tag=")) {
		t.Fatalf("establishment response lost its To header identity: %q", wire)
	}
}

func TestServerDialogRefusesLateBindingAfterWrongInitialRequest(t *testing.T) {
	const request = "INVITE sip:local@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 127.0.0.1:5061;branch=z9hG4bK-dialog-late-bind\r\n" +
		"From: <sip:remote@example.test>;tag=peer\r\nTo: <sip:local@example.test>\r\n" +
		"Contact: <sip:remote@127.0.0.1>\r\nCall-ID: dialog-late-bind@example.test\r\n" +
		"CSeq: 27 INVITE\r\nContent-Length: 0\r\n\r\n"
	for _, change := range []struct{ name, old, next string }{
		{"From tag", ";tag=peer", ";tag=other"},
		{"CSeq", "CSeq: 27", "CSeq: 28"},
	} {
		t.Run(change.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			original := transactionIndexReceived(t, e, []byte(request))
			other := transactionIndexReceived(t, e, []byte(strings.Replace(request, change.old, change.next, 1)))
			tx, err := e.NewInviteServerTransaction(original, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tx.Release)
			// Ordinary transaction matching uses the Via key. Binding a
			// dialog later must also account for the original party identity.
			if err := tx.FeedRequest(other); err != nil {
				t.Fatal(err)
			}
			d, err := e.NewServerDialog(original, tx, ServerDialogOptions{})
			if d != nil {
				d.Release()
			}
			if d != nil || err == nil || tx.Dialog() != nil || original.Dialog() != nil {
				t.Fatalf("late dialog binding after mismatched first request = %v, %v", d, err)
			}
		})
	}
}

func TestDialogRegistryBoundsAndSnapshotAfterClose(t *testing.T) {
	options := ClientDialogOptions{LocalText: []byte("<sip:local@example.test>"), RemoteText: []byte("<sip:remote@example.test>")}
	e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{Dialogs: 1}})
	t.Cleanup(func() { _ = e.Close() })
	first, err := e.NewClientDialog(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Release() })
	if next, err := e.NewClientDialog(options); next != nil || !errors.Is(err, ErrEndpointCapacity) {
		if next != nil {
			next.Release()
		}
		t.Fatalf("exhausted dialog count = %v, %v", next, err)
	}
	first.Release()
	first, err = e.NewClientDialog(options)
	if err != nil {
		t.Fatalf("released dialog count was not available: %v", err)
	}
	before := first.Info()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	after := first.Info()
	if after.Key != before.Key || after.Target == nil {
		t.Fatalf("snapshot after endpoint close = %+v, original %+v", after, before)
	}
	limited := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{DialogBytes: 16}})
	t.Cleanup(func() { _ = limited.Close() })
	if d, err := limited.NewClientDialog(options); d != nil || !errors.Is(err, ErrEndpointCapacity) {
		if d != nil {
			d.Release()
		}
		t.Fatalf("exhausted dialog byte budget = %v, %v", d, err)
	}
}
