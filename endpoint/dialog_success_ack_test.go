package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogUsageSuccessACKForSeparateBranches(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	credentials := []struct{ name, value string }{
		{"Authorization", inviteACKTestOrigin},
		{"Proxy-Authorization", inviteACKTestProxy},
		{"Authorization", "Bearer public-opaque.fixture"},
	}
	var headers []sip.Header
	for _, credential := range credentials {
		headers = append(headers, preparationHeader(t, credential.name, []byte(credential.value)))
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "add-emitted-invite-credentials",
		TransmitRequest: func(out *SendContext) error {
			if out.Message().Method().Kind() == sip.MethodInvite {
				for _, field := range headers {
					if err := out.Message().AppendHeader(field); err != nil {
						return err
					}
				}
			}
			return nil
		},
	})
	type forkResult struct {
		dialog *Dialog
		err    error
	}
	forks := make(chan forkResult, 4)
	original := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
		OnFork: func(parent *Dialog, in *ReceiveContext) {
			fork, err := parent.Fork(in)
			forks <- forkResult{fork, err}
		},
	})
	invite := sendDialogIdentityInvite(t, original, peer)
	const (
		remoteA = "sip:a@contact-a.example.test"
		remoteB = "sip:b@contact-b.example.test"
		strict  = "sip:strict.example.test"
		looseA  = "<sip:loose-a.example.test;lr>"
		looseB  = "<sip:loose-b.example.test;lr>"
	)
	replyA := dialogIdentityReply{status: 200, tag: "ack-A", contact: remoteA, recordRoute: []string{looseB, looseA}}
	replyB := dialogIdentityReply{status: 200, tag: "ack-B", contact: remoteB, recordRoute: []string{looseB, "<" + strict + ">"}}
	replyA.send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	replyB.send(t, peer, invite)
	fork := endpointAwait(t, forks)
	if fork.err != nil || fork.dialog == nil {
		t.Fatalf("fork for accepted branch = %v, %v", fork.dialog, fork.err)
	}
	t.Cleanup(fork.dialog.Release)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionAccepted, TransactionAccepted, 200)

	e.mu.Lock()
	startTxCount := e.transactions.Len()
	e.mu.Unlock()
	branches := map[string]bool{invite.tx.Info().Branch: true}
	for index, tc := range []struct {
		dialog *Dialog
		reply  dialogIdentityReply
		target string
		routes []string
	}{
		{original, replyA, remoteA, []string{looseA, looseB}},
		{fork.dialog, replyB, strict, []string{looseB, "<" + remoteB + ">"}},
		{original, replyA, remoteA, []string{looseA, looseB}},
	} {
		if index == 2 {
			tc.reply.send(t, peer, invite)
			requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionAccepted, TransactionAccepted, 200)
		}
		key := tc.dialog.Info().Key
		next := tc.dialog.Info().NextLocalCSeq
		out, err := tc.dialog.PrepareSuccessACK(invite.tx)
		if err != nil || out == nil {
			t.Fatalf("prepare success ACK for %q = %v, %v", tc.reply.tag, out, err)
		}
		t.Cleanup(func() {
			if out.Message() != nil {
				out.Release()
			}
		})
		result, pending, err := tc.dialog.SendSuccessACK(t.Context(), out, peer.transport, peer.address, nil)
		if err != nil || pending || result.Err != nil || out.Message() != nil {
			t.Fatalf("send ACK for %q = %+v, %t, %v, owned %t", tc.reply.tag, result, pending, err, out.Message() != nil)
		}
		wire := peer.read()
		ack := parseInviteACKFixture(t, wire)
		pub := peer.transport.PublishedAddr()
		branch := statelessWireVia(t, wire, "UDP", pub.Host, pub.Port, sip.ViaRPortBare)
		if branches[branch] {
			t.Fatalf("success ACK for %q reused Via branch %q", tc.reply.tag, branch)
		}
		branches[branch] = true
		cseq, method, ok := preparedHeader(t, ack, sip.HeaderCSeq).CSeq()
		id, _ := preparedHeader(t, ack, sip.HeaderCallID).CallID()
		if !ok || method.Kind() != sip.MethodAck || ack.Method().Kind() != sip.MethodAck ||
			cseq != preparedCSeq(t, invite.message) || string(id) != key.CallID ||
			preparedTag(t, ack, sip.HeaderFrom) != key.LocalTag || preparedTag(t, ack, sip.HeaderTo) != tc.reply.tag {
			t.Fatalf("incorrect success ACK identity for branch %q: %q", tc.reply.tag, wire)
		}
		requireDialogIdentityURI(t, ack.RequestURI(), tc.target)
		if got := inviteACKValues(ack, "Route"); !slices.Equal(got, tc.routes) {
			t.Fatalf("ACK routes for branch %q = %q; want %q", tc.reply.tag, got, tc.routes)
		}
		for _, name := range []string{"Authorization", "Proxy-Authorization"} {
			if got, want := inviteACKValues(ack, name), inviteACKValues(invite.message, name); len(want) == 0 || !slices.Equal(got, want) {
				t.Fatalf("ACK %s for %q = %q; want transmitted INVITE values %q", name, tc.reply.tag, got, want)
			}
		}
		if info := tc.dialog.Info(); info.Key != key || info.NextLocalCSeq != next {
			t.Fatalf("ACK advanced or switched dialog: %+v", info)
		}
	}
	e.mu.Lock()
	endTxCount := e.transactions.Len()
	e.mu.Unlock()
	if endTxCount != startTxCount {
		t.Fatalf("ACK changed transaction count from %d to %d", startTxCount, endTxCount)
	}
}

func TestDialogUsageSuccessACKRejectsRoutingEditsAndCanRetry(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile(), ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 128}})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	type mutation struct {
		name  string
		apply func(*sip.Message) error
	}
	edit := func(kind sip.HeaderType, value func(sip.Header) []byte) func(*sip.Message) error {
		return func(message *sip.Message) error {
			index, previous, found := message.FindHeaderByType(kind, 0)
			if !found {
				return fmt.Errorf("test ACK missing header type %v", kind)
			}
			replacement, _, err := sip.ParseHeaderValue(previous.Name(), value(previous))
			if err != nil {
				return err
			}
			return message.ReplaceHeader(index, replacement)
		}
	}
	changePartyURI := func(previous sip.Header) []byte {
		address, _ := previous.Address()
		tag, _ := address.Tag()
		return fmt.Appendf(nil, "<sip:other@changed.example.test>;tag=%s", tag)
	}
	editRoute := edit(sip.HeaderRoute, func(sip.Header) []byte { return []byte("<sip:changed-route.example.test;lr>") })
	mutations := []mutation{
		{"request-target", replaceDialogACKTarget},
		{"route", editRoute},
		{"from-uri", edit(sip.HeaderFrom, changePartyURI)},
		{"to-uri", edit(sip.HeaderTo, changePartyURI)},
	}
	var hook atomic.Int32
	hookApplied := make(chan error, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "mutate-success-ack-routing",
		TransmitRequest: func(out *SendContext) error {
			if mode := hook.Load(); mode > 0 && out.Message().Method().Kind() == sip.MethodAck {
				err := mutations[mode-1].apply(out.Message())
				hookApplied <- err
				return err
			}
			return nil
		},
	})
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	const target = "sip:service@contact.example.test"
	const route = "<sip:ack-route.example.test;lr>"
	(dialogIdentityReply{status: 200, tag: "ack-routing-peer", contact: target, recordRoute: []string{route}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	start := d.Info()

	for index, change := range mutations {
		for _, hookEdit := range []bool{false, true} {
			mode := "caller"
			if hookEdit {
				mode = "transmit"
			}
			t.Run(mode+"/"+change.name, func(t *testing.T) {
				out, err := d.PrepareSuccessACK(invite.tx)
				if err != nil {
					t.Fatal(err)
				}
				defer releaseUnsentDialogUsageDraft(out)
				original, err := out.Message().Clone()
				if err != nil {
					t.Fatal(err)
				}
				if hookEdit {
					hook.Store(int32(index) + 1)
				} else if err := change.apply(out.Message()); err != nil {
					t.Fatal(err)
				}
				_, pending, denied := d.SendSuccessACK(t.Context(), out, peer.transport, peer.address, nil)
				hook.Store(0)
				if hookEdit {
					if err := endpointAwait(t, hookApplied); err != nil {
						t.Fatalf("hook mutation failed: %v", err)
					}
				}
				if denied == nil || pending || out.Message() == nil {
					t.Fatalf("send ACK after %s mutation = pending %t, %v, owned %t; want pre-admission refusal", change.name, pending, denied, out.Message() != nil)
				}
				peer.requireQuiet()

				// Replace the rejected test mutation by the separately cloned
				// original, while keeping exactly the same SendContext reference.
				out.shared.message = original
				payload := []byte{'a', 0, 'b'}
				body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("sdp")}, payload)
				if err != nil {
					t.Fatal(err)
				}
				if err := out.Message().SetBody(body); err != nil {
					t.Fatal(err)
				}
				result, pending, err := d.SendSuccessACK(t.Context(), out, peer.transport, peer.address, nil)
				if err != nil || pending || result.Err != nil || out.Message() != nil {
					t.Fatalf("corrected ACK = %+v, pending %t, %v, owned %t", result, pending, err, out.Message() != nil)
				}
				sent := parseInviteACKFixture(t, peer.read())
				requireDialogIdentityURI(t, sent.RequestURI(), target)
				if !slices.Equal(inviteACKValues(sent, "Route"), []string{route}) || !bytes.Equal(sent.Body().Bytes(), payload) {
					t.Fatalf("corrected ACK route or body changed: %q, %q", inviteACKValues(sent, "Route"), sent.Body().Bytes())
				}
				if got := d.Info().NextLocalCSeq; got != start.NextLocalCSeq {
					t.Fatalf("retry advanced dialog CSeq to %d; want %d", got, start.NextLocalCSeq)
				}
			})
		}
	}
}

// Use the public strict-routing edit to produce a different Request-URI while
// restoring the original Route row. This isolates the Request-URI assertion.
func replaceDialogACKTarget(message *sip.Message) error {
	index, original, found := message.FindHeaderByType(sip.HeaderRoute, 0)
	if !found {
		return errors.New("test ACK has no Route")
	}
	strict, _, err := sip.ParseHeaderValue([]byte("Route"), []byte("<sip:changed-target.example.test>"))
	if err != nil {
		return err
	}
	if err := message.ReplaceHeader(index, strict); err != nil {
		return err
	}
	if err := message.AppendHeader(original); err != nil {
		return err
	}
	if _, err := message.RewriteStrictRoute(); err != nil {
		return err
	}
	last, _, found := message.FindHeaderByType(sip.HeaderRoute, index+1)
	if !found {
		return errors.New("strict-routing test rewrite did not append the previous target")
	}
	_, _, err = message.RemoveHeaderByType(sip.HeaderRoute, last)
	return err
}
