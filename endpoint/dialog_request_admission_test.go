package endpoint

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogRequestAdmissionAndTransportSelection(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	var veto atomic.Bool
	rejected := errors.New("reject first OPTIONS before wire admission")
	registerEndpointDispatchTest(t, e, Module{Name: "dialog-test-veto", EncodedRequest: func(out *SendContext) error {
		if string(out.Message().Method().Token()) == "OPTIONS" && veto.Swap(false) {
			return rejected
		}
		return nil
	}})
	raw := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	first := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: PublishedAddress{Host: "first.example.test", Port: 5090}})
	second := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: PublishedAddress{Host: "second.example.test", Port: 5091}})
	peer := inviteClientTestPeer{
		transport: first,
		address:   udpEndpointTestAddr(raw),
		read: func() []byte {
			wire, _ := readEndpointUDPTest(t, raw)
			return wire
		},
		write: func(wire []byte) { writeEndpointUDPTest(t, raw, first.LocalAddr(), wire) },
	}
	const contact = "<sip:local@contact.example.test>"
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:local@example.test>"), RemoteText: []byte("<sip:remote@example.test>"), ContactText: []byte(contact),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	const target, route = "sip:remote@target.example.test", "<sip:edge.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "remote-admission", contact: target, recordRoute: []string{route}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	initial := d.Info()
	method := preparationMethod(t, []byte("OPTIONS"))
	draft, err := d.PrepareRequest(method, DialogRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(draft.Release)
	if got := preparedCSeq(t, draft.Message()); got != initial.NextLocalCSeq {
		t.Fatalf("automatic draft CSeq %d, want %d", got, initial.NextLocalCSeq)
	}
	requireDialogIdentityAddress(t, preparedHeader(t, draft.Message(), sip.HeaderFrom), sip.HeaderFrom, "sip:local@example.test", initial.Key.LocalTag)
	requireDialogIdentityAddress(t, preparedHeader(t, draft.Message(), sip.HeaderTo), sip.HeaderTo, "sip:remote@example.test", initial.Key.RemoteTag)
	requireDialogIdentityURI(t, draft.Message().RequestURI(), target)
	if got := inviteACKValues(draft.Message(), "Route"); len(got) != 1 || got[0] != route {
		t.Fatalf("draft Route = %q, want %q", got, route)
	}
	override := PublishedAddress{Host: "dialog-override.example.test", Port: 5092}
	held := second.Retain()
	if held == nil {
		t.Fatal("could not retain second UDP transport for selection")
	}
	bindErr, viaErr := d.SetUDPTransport(held), d.SetViaSentBy(held, override)
	held.Release()
	if err := errors.Join(bindErr, viaErr); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		selected, source *Transport
		via              PublishedAddress
	}{
		{nil, second, override},
		{first, first, first.PublishedAddr()},
		{nil, second, second.PublishedAddr()},
	} {
		if i == 2 {
			if err := d.SetViaSentBy(nil, PublishedAddress{}); err != nil {
				t.Fatal(err)
			}
		}
		next := initial.NextLocalCSeq + uint32(i)
		out, err := d.PrepareRequest(method, DialogRequestOptions{CSeq: 19, HasCSeq: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if out.Message() != nil {
				out.Release()
			}
		})
		if draft, state := preparedCSeq(t, out.Message()), d.Info().NextLocalCSeq; draft != 19 || state != next {
			t.Fatalf("explicit draft CSeq %d, dialog CSeq %d, want 19 and %d", draft, state, next)
		}
		sibling := out.Retain()
		if sibling == nil {
			t.Fatal("could not retain dialog request")
		}
		t.Cleanup(sibling.Release)
		options := DialogSendOptions{Transport: tc.selected, Peer: peer.address}
		if i == 0 {
			veto.Store(true)
			if tx, err := d.SendRequest(t.Context(), out, options, nil); tx != nil || !errors.Is(err, rejected) {
				if tx != nil {
					tx.Release()
				}
				t.Fatalf("vetoed request transaction = %v, %v, want the hook error", tx, err)
			}
			if out.Message() == nil || d.Info().NextLocalCSeq != next {
				t.Fatal("veto consumed the request or advanced the sequence")
			}
			requireEndpointUDPQuiet(t, raw)
		}
		requireDialogRequestAdmission(t, d, out, sibling, options, initial.Key, next, func(tx *Transaction) {
			wire, from := readEndpointUDPTest(t, raw)
			if from != tc.source.LocalAddr() {
				t.Fatalf("dialog source = %v, want %v", from, tc.source.LocalAddr())
			}
			if branch := statelessWireVia(t, wire, "UDP", tc.via.Host, tc.via.Port, sip.ViaRPortBare); branch != tx.Info().Branch {
				t.Fatalf("wire branch = %q, want transaction branch %q", branch, tx.Info().Branch)
			}
			if got := preparedCSeq(t, parseInviteACKFixture(t, wire)); got != next || tx.Info().CSeq != next {
				t.Fatalf("wire and registered CSeq = %d and %d, want %d", got, tx.Info().CSeq, next)
			}
		})
		if got := string(d.Info().Contact.Value()); got != contact {
			t.Fatalf("local Contact = %q after transport selection, want %q", got, contact)
		}
	}
}

func requireDialogRequestAdmission(t *testing.T, d *Dialog, out, sibling *SendContext, options DialogSendOptions, key DialogKey, next uint32, verifyWire func(*Transaction)) {
	t.Helper()
	type admission struct {
		key   DialogKey
		cseq  uint32
		owned bool
	}
	notified := make(chan admission, 1)
	tx, err := d.SendRequest(t.Context(), out, options, func(tx *Transaction, event TransactionEvent) {
		if event.Kind != TransactionTransmit {
			return
		}
		association := tx.Dialog()
		defer association.Release()
		info := association.Info()
		notified <- admission{info.Key, info.NextLocalCSeq, out.Message() != nil}
	})
	if err != nil || tx == nil {
		t.Fatalf("send ordinary dialog request = %v, %v", tx, err)
	}
	defer tx.Release()
	if got := endpointAwait(t, notified); got.key != key || got.cseq != next+1 || got.owned {
		t.Fatalf("inline notification = %+v, want retained dialog, incremented CSeq and consumed reference", got)
	}
	if out.Message() != nil || sibling.Message() == nil {
		t.Fatal("acceptance did not consume exactly the submitted reference")
	}
	association := sibling.Dialog()
	if got := association.Info().Key; got != key {
		association.Release()
		t.Fatalf("retained SendContext dialog = %+v, want %+v", got, key)
	}
	association.Release()
	verifyWire(tx)
	if err := tx.Terminate(0); err != nil {
		t.Fatal(err)
	}
}
