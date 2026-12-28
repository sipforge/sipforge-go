package endpoint

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func requireDialogIdentityURI(t *testing.T, got *sip.URI, want string) {
	t.Helper()
	var text [512]byte
	if got == nil {
		t.Fatalf("dialog URI is absent; want %q", want)
	}
	n, err := got.WriteToBuffer(text[:], sip.SIPURIWriteOptions{})
	if err != nil || string(text[:n]) != want {
		t.Fatalf("dialog URI = %q, %v; want %q", text[:n], err, want)
	}
}

func requireDialogIdentityAddress(t *testing.T, field sip.Header, kind sip.HeaderType, uri, tag string) {
	t.Helper()
	address, ok := field.Address()
	if !ok || field.Type() != kind {
		t.Fatalf("dialog address %q is type %v; want %v", field.Value(), field.Type(), kind)
	}
	requireDialogIdentityURI(t, address.URI(), uri)
	if got, present := address.Tag(); string(got) != tag || present != (tag != "") {
		t.Fatalf("dialog %s tag = %q, %t; want %q", field.Name(), got, present, tag)
	}
}

func requireDialogIdentityRoutes(t *testing.T, info DialogInfo, want ...string) {
	t.Helper()
	if len(info.Routes) != len(want) {
		t.Fatalf("dialog %v has %d routes; want %q", info.Key, len(info.Routes), want)
	}
	for i, row := range info.Routes {
		if row.Type() != sip.HeaderRoute || string(row.Value()) != want[i] {
			t.Errorf("dialog Route[%d] = %q %q; want Route %q", i, row.Name(), row.Value(), want[i])
		}
	}
}

func requireDialogIdentityLookup(t *testing.T, e *Endpoint, key DialogKey, state DialogState) *Dialog {
	t.Helper()
	found := e.FindDialog(key)
	if found == nil {
		t.Fatalf("dialog key %+v not found", key)
	}
	t.Cleanup(found.Release)
	if info := found.Info(); info.Key != key || info.State != state {
		t.Fatalf("lookup %+v resolved %+v; want dialog state %v", key, info, state)
	}
	return found
}

func createClientIdentityDialog(t *testing.T, e *Endpoint, opts ClientDialogOptions) *Dialog {
	t.Helper()
	d, err := e.NewClientDialog(opts)
	if err != nil || d == nil {
		t.Fatalf("create client dialog = %v, %v", d, err)
	}
	t.Cleanup(d.Release)
	return d
}

func TestDialogIdentityClientConstructionOwnsInputAndDefaults(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	const local, remote = "sip:alice@example.test", "sip:bob@example.test"
	const contact, target = "sips:device@edge.example.test;transport=tcp", "sip:destination@next.example.test;transport=udp"
	localBytes := []byte("Alice <" + local + ">")
	remoteBytes := []byte("Bob <" + remote + ">")
	contactBytes := []byte("<" + contact + ">;q=0.25")
	targetBytes := []byte(target)
	typedTarget, err := sip.ParseURI(targetBytes, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	explicit := createClientIdentityDialog(t, e, ClientDialogOptions{
		Local: preparationHeader(t, "From", localBytes), RemoteText: remoteBytes,
		Contact: preparationHeader(t, "Contact", contactBytes), Target: typedTarget,
	})
	for _, input := range [][]byte{localBytes, remoteBytes, contactBytes, targetBytes} {
		clear(input)
	}
	defaulted := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<" + local + ">"), RemoteText: []byte("<" + remote + ">"),
	})
	first, second := explicit.Info(), defaulted.Info()
	if first.Key.CallID == second.Key.CallID || first.Key.LocalTag == second.Key.LocalTag {
		t.Fatalf("client dialogs share identity: %+v and %+v", first.Key, second.Key)
	}
	for _, tc := range []struct {
		info            DialogInfo
		contact, target string
	}{
		{first, contact, target}, {second, local, remote},
	} {
		info := tc.info
		if info.Key.CallID == "" || info.Key.LocalTag == "" || info.Key.RemoteTag != "" ||
			info.Role != TransactionClient || info.State != DialogInitial || info.HasRemoteCSeq {
			t.Fatalf("unexpected initial client dialog %+v", info)
		}
		requireDialogIdentityAddress(t, info.Local, sip.HeaderFrom, local, info.Key.LocalTag)
		requireDialogIdentityAddress(t, info.Remote, sip.HeaderTo, remote, "")
		requireDialogIdentityAddress(t, info.Contact, sip.HeaderContact, tc.contact, "")
		requireDialogIdentityURI(t, info.Target, tc.target)
	}
	if got := string(first.Contact.Value()); got != "<"+contact+">;q=0.25" {
		t.Errorf("explicit Contact value = %q; want its URI and field parameters", got)
	}
}

func TestDialogIdentityClientRejectsEachInvalidURIPosition(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	for _, position := range []string{"local", "remote", "contact", "target"} {
		t.Run(position, func(t *testing.T) {
			opts := ClientDialogOptions{
				LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
				ContactText: []byte("<sip:source@example.test>"), TargetText: []byte("sip:destination@example.test"),
			}
			switch position {
			case "local":
				opts.LocalText = []byte("<sip:user@[]>")
			case "remote":
				opts.RemoteText = []byte("<sip:user@[]>")
			case "contact":
				opts.ContactText = []byte("<sip:user@[]>")
			case "target":
				opts.TargetText = []byte("sip:user@[]")
			}
			d, err := e.NewClientDialog(opts)
			if d != nil {
				d.Release()
			}
			if d != nil || !errors.Is(err, ErrInvalidDialogURI) {
				t.Fatalf("create with invalid %s = %v, %v; want invalid URI and no dialog", position, d, err)
			}
		})
	}
}

type dialogIdentityInvite struct {
	message *sip.Message
	tx      *Transaction
	events  chan transactionIndexEvent
}

func sendDialogIdentityInvite(t *testing.T, d *Dialog, peer inviteClientTestPeer) dialogIdentityInvite {
	t.Helper()
	out, err := d.PrepareInvite()
	if err != nil || out == nil {
		t.Fatalf("prepare dialog INVITE = %v, %v", out, err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	info := d.Info()
	if got := preparedCSeq(t, out.Message()); got != info.NextLocalCSeq || got == 0 {
		t.Fatalf("prepared INVITE CSeq = %d; want current dialog CSeq %d", got, info.NextLocalCSeq)
	}
	if target, err := out.Message().RequestTargetText(); err != nil || len(target) == 0 {
		t.Fatalf("prepared INVITE target = %q, %v", target, err)
	}
	wantRoutes := make([]string, len(info.Routes))
	for i, route := range info.Routes {
		wantRoutes[i] = string(route.Value())
	}
	if got := inviteACKValues(out.Message(), "Route"); !slices.Equal(got, wantRoutes) {
		t.Fatalf("prepared INVITE routes = %q; want %q", got, wantRoutes)
	}
	events := make(chan transactionIndexEvent, 16)
	tx, err := d.NewInviteTransaction(out, transactionIndexOwner(events))
	if err != nil || tx == nil {
		t.Fatalf("register dialog INVITE = %v, %v", tx, err)
	}
	t.Cleanup(tx.Release)
	result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{})
	if err != nil || pending || result.Err != nil || out.Message() != nil {
		t.Fatalf("send dialog INVITE = %+v, pending %t, %v, caller owns %t", result, pending, err, out.Message() != nil)
	}
	sent := parseInviteACKFixture(t, peer.read())
	id, _ := preparedHeader(t, sent, sip.HeaderCallID).CallID()
	if string(id) != info.Key.CallID || preparedTag(t, sent, sip.HeaderFrom) != info.Key.LocalTag ||
		preparedTag(t, sent, sip.HeaderTo) != "" || preparedCSeq(t, sent) != info.NextLocalCSeq ||
		d.Info().NextLocalCSeq != info.NextLocalCSeq+1 {
		t.Fatalf("sent INVITE identity or sequence differs from initial dialog: %q, %+v", encodePrepared(t, sent), info.Key)
	}
	if got := inviteACKValues(sent, "Route"); !slices.Equal(got, wantRoutes) {
		t.Fatalf("sent INVITE routes = %q; want %q", got, wantRoutes)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	return dialogIdentityInvite{sent, tx, events}
}

type dialogIdentityReply struct {
	status      int
	tag         string
	contact     string
	recordRoute []string
	alter       string
}

func (reply dialogIdentityReply) send(t *testing.T, peer inviteClientTestPeer, invite dialogIdentityInvite) {
	t.Helper()
	request := invite.message
	from := string(preparedHeader(t, request, sip.HeaderFrom).Value())
	to := string(preparedHeader(t, request, sip.HeaderTo).Value())
	id := string(preparedHeader(t, request, sip.HeaderCallID).Value())
	sequence := preparedCSeq(t, request)
	if reply.tag != "" {
		to += ";tag=" + reply.tag
	}
	switch reply.alter {
	case "Call-ID":
		id = "unrelated-dialog@example.test"
	case "From tag":
		from = "<sip:caller@example.test>;tag=unrelated-from"
	case "CSeq":
		sequence++
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d INVITE\r\n",
		reply.status, sip.DefaultReasonPhrase(reply.status), preparedHeader(t, request, sip.HeaderVia).Value(), from, to, id, sequence)
	if reply.contact != "" {
		wire = fmt.Appendf(wire, "Contact: <%s>\r\n", reply.contact)
	}
	for _, row := range reply.recordRoute {
		wire = fmt.Appendf(wire, "Record-Route: %s\r\n", row)
	}
	peer.write(append(wire, "Content-Length: 0\r\n\r\n"...))
}

func requireDialogIdentityRejectedResponse(t *testing.T, invite dialogIdentityInvite, current TransactionState, received, previousStatus int) {
	t.Helper()
	got := endpointAwait(t, invite.events)
	if got.event.Kind != TransactionReceive || got.event.Previous != current || got.event.State != current ||
		got.event.StatusCode != received || !errors.Is(got.event.Err, ErrInvalidDialog) ||
		got.info.Key != invite.tx.Info().Key || got.info.State != current || got.info.StatusCode != previousStatus {
		t.Fatalf("unmatched %d dialog response delivered %+v; want local identity error with unchanged %v/%d",
			received, got, current, previousStatus)
	}
}

func TestDialogIdentityClientTryingEarlyAndConfirmationReplaceRoutes(t *testing.T) {
	const (
		initialA = "<sip:start-a.example.test;lr>"
		initialB = "<sip:start-b.example.test;lr>"
		earlyA   = "<sip:early-a.example.test;lr>;edge=a"
		earlyB   = "<sip:early-b.example.test;lr>;edge=b"
		finalA   = "<sip:final-c.example.test;lr>;edge=c"
		finalB   = "<sip:final-d.example.test;lr>;edge=d"
		initial  = "sip:initial@example.test"
		early    = "sip:early@remote.example.test;transport=udp"
		final    = "sip:confirmed@remote.example.test;transport=udp"
	)
	for _, tc := range []struct {
		name              string
		replyRoutes, want []string
	}{
		{name: "replace", replyRoutes: []string{finalA, finalB}, want: []string{finalB, finalA}},
		{name: "clear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			d := createClientIdentityDialog(t, e, ClientDialogOptions{
				LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"), TargetText: []byte(initial),
			})
			a, b := []byte(initialA), []byte(initialB)
			rows := []sip.Header{preparationHeader(t, "Route", a), preparationHeader(t, "Route", b)}
			if err := d.SetInitialRoutes(rows...); err != nil {
				t.Fatal(err)
			}
			clear(a)
			clear(b)
			clear(rows)
			requireDialogIdentityRoutes(t, d.Info(), initialA, initialB)
			invite := sendDialogIdentityInvite(t, d, peer)
			if target, err := invite.message.RequestTargetText(); err != nil || string(target) != initial {
				t.Fatalf("INVITE Request-URI = %q, %v; want initial target %q", target, err, initial)
			}
			if err := d.SetInitialRoutes(); err == nil {
				t.Fatal("initial route mutation succeeded after INVITE submission")
			}
			key, sentCSeq := d.Info().Key, d.Info().NextLocalCSeq
			assertInitial := func() {
				t.Helper()
				info := d.Info()
				if info.Key != key || info.Key.RemoteTag != "" || info.State != DialogInitial {
					t.Fatalf("unmatched or Trying response established dialog %+v", info)
				}
				requireDialogIdentityURI(t, info.Target, initial)
				requireDialogIdentityRoutes(t, info, initialA, initialB)
			}
			(dialogIdentityReply{status: 100}).send(t, peer, invite)
			requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 100)
			assertInitial()
			for _, field := range []string{"Call-ID", "From tag", "CSeq"} {
				(dialogIdentityReply{status: 180, tag: "irrelevant-tag", contact: early, recordRoute: []string{earlyA, earlyB}, alter: field}).send(t, peer, invite)
				requireDialogIdentityRejectedResponse(t, invite, TransactionProceeding, 180, 100)
				assertInitial()
			}
			const tag = "first-early-branch"
			key.RemoteTag = tag
			(dialogIdentityReply{status: 180, tag: tag, contact: early, recordRoute: []string{earlyA, earlyB}}).send(t, peer, invite)
			requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionProceeding, 180)
			info := requireDialogIdentityLookup(t, e, key, DialogEarly).Info()
			requireDialogIdentityURI(t, info.Target, early)
			requireDialogIdentityRoutes(t, info, earlyB, earlyA)
			if info.NextLocalCSeq != sentCSeq || info.HasRemoteCSeq {
				t.Errorf("early dialog lost local sequence history: %+v", info)
			}
			// Usage support advances these fields while a branch is early.
			// Supply that state under the registry lock for confirmation.
			advancedLocal, learnedRemote := sentCSeq+7, uint32(54)
			e.mu.Lock()
			d.record.Info.NextLocalCSeq = advancedLocal
			d.record.Info.RemoteCSeq = learnedRemote
			d.record.Info.HasRemoteCSeq = true
			e.mu.Unlock()

			(dialogIdentityReply{status: 200, tag: tag, contact: final, recordRoute: tc.replyRoutes}).send(t, peer, invite)
			requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionProceeding, TransactionAccepted, 200)
			assertConfirmed := func() {
				t.Helper()
				got := d.Info()
				if got.State != DialogConfirmed || got.Key != key || got.NextLocalCSeq != advancedLocal ||
					!got.HasRemoteCSeq || got.RemoteCSeq != learnedRemote {
					t.Fatalf("confirmed dialog identity or sequence = %+v", got)
				}
				requireDialogIdentityURI(t, got.Target, final)
				requireDialogIdentityRoutes(t, got, tc.want...)
			}
			assertConfirmed()
			(dialogIdentityReply{status: 200, tag: tag, contact: "sip:repeat@ignored.example.test", recordRoute: []string{earlyA}}).send(t, peer, invite)
			requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionAccepted, TransactionAccepted, 200)
			assertConfirmed()
		})
	}
}

func TestDialogIdentityClientRejectsSIPSContactOnSIPInvite(t *testing.T) {
	const secureContact = "<sips:device@secure.example.test>"
	for _, tc := range []struct {
		name, route string
		rewrite     bool
	}{
		{name: "without-route"},
		{name: "sip-loose-route", route: "<sip:edge.example.test;lr>"},
		{name: "sip-strict-route", route: "<sip:edge.example.test>"},
		{name: "transmit-hook", route: "<sip:edge.example.test;lr>", rewrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			hookCalls := make(chan struct{}, 1)
			opts := ClientDialogOptions{
				LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
			}
			if tc.rewrite {
				field := preparationHeader(t, "Contact", []byte(secureContact))
				registerEndpointDispatchTest(t, e, Module{
					Name: "dialog-client-change-contact", TransmitRequest: func(out *SendContext) error {
						index, _, _ := out.Message().FindHeaderByType(sip.HeaderContact, 0)
						hookCalls <- struct{}{}
						return out.Message().ReplaceHeader(index, field)
					},
				})
			} else {
				opts.ContactText = []byte(secureContact)
			}
			peer := newInviteClientTestPeer(t, e, false)
			d := createClientIdentityDialog(t, e, opts)
			if tc.route != "" {
				if err := d.SetInitialRoutes(preparationHeader(t, "Route", []byte(tc.route))); err != nil {
					t.Fatal(err)
				}
			}
			out, err := d.PrepareInvite()
			if err != nil || out == nil {
				t.Fatalf("prepare initial INVITE = %v, %v", out, err)
			}
			t.Cleanup(func() {
				if out.Message() != nil {
					out.Release()
				}
			})
			events := make(chan transactionIndexEvent, 8)
			tx, err := d.NewInviteTransaction(out, transactionIndexOwner(events))
			if err != nil || tx == nil {
				t.Fatalf("register initial INVITE = %v, %v", tx, err)
			}
			t.Cleanup(tx.Release)
			before := d.Info()
			result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{})
			if !errors.Is(err, ErrInvalidDialogURI) || result != (TransportSendResult{}) || pending || out.Message() == nil {
				t.Fatalf("submit SIP INVITE with SIPS Contact = %+v, pending %t, %v, caller owns %t; want invalid URI and no transfer",
					result, pending, err, out.Message() != nil)
			}
			if tc.rewrite {
				endpointAwait(t, hookCalls)
			}
			if got := d.Info(); got.Key != before.Key || got.State != DialogInitial || got.NextLocalCSeq != before.NextLocalCSeq {
				t.Fatalf("rejected INVITE changed initial dialog from %+v to %+v", before, got)
			}
			if tx.Info().State != TransactionNull {
				t.Fatalf("rejected INVITE advanced transaction to %+v", tx.Info())
			}
			endpointQuiet(t, events)
			peer.requireQuiet()
		})
	}
}

func TestDialogIdentityClientUnmatchedFinalPreservesTransaction(t *testing.T) {
	const contact = "sip:answer@remote.example.test"
	for _, stage := range []string{"calling", "proceeding"} {
		for _, badStatus := range []int{200, 486} {
			t.Run(fmt.Sprintf("%s/%d", stage, badStatus), func(t *testing.T) {
				e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
				t.Cleanup(func() { _ = e.Close() })
				peer := newInviteClientTestPeer(t, e, false)
				d := createClientIdentityDialog(t, e, ClientDialogOptions{
					LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
				})
				invite := sendDialogIdentityInvite(t, d, peer)
				key := invite.tx.Info().Key
				state, status := TransactionCalling, 0
				if stage == "proceeding" {
					(dialogIdentityReply{status: 100}).send(t, peer, invite)
					requireTransactionIndexEvent(t, endpointAwait(t, invite.events), key, TransactionReceive, TransactionCalling, TransactionProceeding, 100)
					if err := invite.tx.SetInviteProceedingTimeout(inviteClientTestProfile().TD); err != nil {
						t.Fatal(err)
					}
					state, status = TransactionProceeding, 100
				}
				deadline := inviteCancelProtocolDeadline(t, invite.tx)
				for _, field := range []string{"Call-ID", "From tag", "CSeq"} {
					(dialogIdentityReply{status: badStatus, tag: "unmatched-tag", contact: contact, alter: field}).send(t, peer, invite)
					requireDialogIdentityRejectedResponse(t, invite, state, badStatus, status)
					if got := inviteCancelProtocolDeadline(t, invite.tx); !got.Equal(deadline) {
						t.Fatalf("unmatched %d changed the existing INVITE deadline from %v to %v", badStatus, deadline, got)
					}
					if got := d.Info(); got.State != DialogInitial || got.Key.RemoteTag != "" {
						t.Fatalf("unmatched %d changed dialog to %+v", badStatus, got)
					}
				}
				peer.requireQuiet()
				const goodTag = "matching-final"
				(dialogIdentityReply{status: 200, tag: goodTag, contact: contact}).send(t, peer, invite)
				requireTransactionIndexEvent(t, endpointAwait(t, invite.events), key, TransactionReceive, state, TransactionAccepted, 200)
				if got := d.Info(); got.State != DialogConfirmed || got.Key.RemoteTag != goodTag {
					t.Fatalf("valid final after unrelated finals established %+v; want confirmed %q", got, goodTag)
				}
				requireDialogIdentityURI(t, d.Info().Target, contact)
			})
		}
	}
}

func TestDialogIdentityClientConfirmsSeparateSuccessfulForks(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	type forkResult struct {
		dialog *Dialog
		parent DialogInfo
		err    error
	}
	forks := make(chan forkResult, 4)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
		OnFork: func(parent *Dialog, in *ReceiveContext) {
			branch, err := parent.Fork(in)
			forks <- forkResult{branch, parent.Info(), err}
		},
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	const (
		tagA   = "branch-A"
		tagB   = "branch-B"
		uriA   = "sip:a@contact-a.example.test"
		uriB   = "sip:b@contact-b.example.test"
		routeA = "<sip:route-a.example.test;lr>"
		routeB = "<sip:route-b.example.test;lr>"
		routeC = "<sip:route-c.example.test;lr>"
	)
	(dialogIdentityReply{status: 200, tag: tagA, contact: uriA, recordRoute: []string{routeA, routeB}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	keyA := d.Info().Key
	if keyA.RemoteTag != tagA {
		t.Fatalf("direct successful INVITE resolved remote tag %q; want %q", keyA.RemoteTag, tagA)
	}
	endpointQuiet(t, forks)
	(dialogIdentityReply{status: 200, tag: tagB, contact: uriB, recordRoute: []string{routeC, routeA}}).send(t, peer, invite)
	result := endpointAwait(t, forks)
	if result.err != nil || result.dialog == nil || result.parent.Key != keyA {
		t.Fatalf("fork callback result = %+v; want owned fork from original branch", result)
	}
	t.Cleanup(result.dialog.Release)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionAccepted, TransactionAccepted, 200)
	keyB := keyA
	keyB.RemoteTag = tagB
	if got := result.dialog.Info(); got.Key != keyB || got.State != DialogConfirmed {
		t.Fatalf("owned branch = %+v; want confirmed %+v", got, keyB)
	}
	a := requireDialogIdentityLookup(t, e, keyA, DialogConfirmed).Info()
	b := requireDialogIdentityLookup(t, e, keyB, DialogConfirmed).Info()
	requireDialogIdentityURI(t, a.Target, uriA)
	requireDialogIdentityRoutes(t, a, routeB, routeA)
	requireDialogIdentityURI(t, b.Target, uriB)
	requireDialogIdentityRoutes(t, b, routeA, routeC)
	(dialogIdentityReply{status: 200, tag: tagB, contact: "sip:duplicate@different.example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionAccepted, TransactionAccepted, 200)
	endpointQuiet(t, forks)
	requireDialogIdentityURI(t, result.dialog.Info().Target, uriB)
	requireDialogIdentityRoutes(t, result.dialog.Info(), routeA, routeC)
}

func TestDialogIdentityServerAssociationAndEstablishingResponses(t *testing.T) {
	const (
		callID    = "Wire-Dialog-UserA@example.test"
		remoteTag = "Remote-Server-Dialog-Tag"
		local     = "sip:service@example.test"
		remote    = "sip:caller@example.test"
		target    = "sip:device@remote.example.test;transport=udp"
		contact   = "sips:device@local.example.test;transport=tcp"
		recordA   = "<sip:rr-a.example.test;transport=udp;lr>;edge=a"
		recordB   = "<sip:rr-b.example.test;lr>;edge=b"
	)
	for _, tc := range []struct {
		name, supplied, contactURI string
	}{
		{name: "default-contact", contactURI: local},
		{name: "explicit-contact", supplied: "<" + contact + ">;q=0.25", contactURI: contact},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			wire := fmt.Appendf(nil, "INVITE %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-dialog-server;rport\r\n"+
				"From: Caller <%s>;tag=%s\r\nTo: Service <%s>\r\nCall-ID: %s\r\nCSeq: 37 INVITE\r\nMax-Forwards: 70\r\n"+
				"Contact: <%s>;expires=1200\r\nRecord-Route: %s, %s\r\nContent-Length: 0\r\n\r\n",
				local, udpEndpointTestAddr(peer), remote, remoteTag, local, callID, target, recordA, recordB)
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), wire)
			in := inviteServerTransportReceive(t, requests)
			events := make(chan transactionIndexEvent, 16)
			states := make(chan DialogInfo, 16)
			owner := transactionIndexOwner(events)
			tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(tx *Transaction, event TransactionEvent) {
				if event.Kind == TransactionTransmit {
					var info DialogInfo
					if active := tx.Dialog(); active != nil {
						info = active.Info()
						active.Release()
					}
					states <- info
				}
				owner(tx, event)
			})
			var opts ServerDialogOptions
			if tc.supplied != "" {
				opts.ContactText = []byte(tc.supplied)
			}
			d, err := e.NewServerDialog(in, tx, opts)
			if err != nil || d == nil {
				t.Fatalf("create server dialog = %v, %v", d, err)
			}
			t.Cleanup(d.Release)
			clear(opts.ContactText)
			info := d.Info()
			key := info.Key
			if key.CallID != callID || key.RemoteTag != remoteTag || key.LocalTag == "" || key.LocalTag == remoteTag ||
				info.State != DialogInitial || info.Role != TransactionServer || !info.HasRemoteCSeq || info.RemoteCSeq != 37 {
				t.Fatalf("created server dialog = %+v; want incoming Call-ID, From tag and CSeq with generated local tag", info)
			}
			requireDialogIdentityAddress(t, info.Local, sip.HeaderTo, local, key.LocalTag)
			requireDialogIdentityAddress(t, info.Remote, sip.HeaderFrom, remote, remoteTag)
			requireDialogIdentityAddress(t, info.Contact, sip.HeaderContact, tc.contactURI, "")
			requireDialogIdentityURI(t, info.Target, target)
			requireDialogIdentityRoutes(t, info, recordA, recordB)
			for _, linked := range []*Dialog{in.Dialog(), tx.Dialog()} {
				if linked == nil {
					t.Fatal("original request or transaction has no dialog association")
				}
				got := linked.Info().Key
				linked.Release()
				if got != key {
					t.Fatalf("associated dialog identity = %+v; want %+v", got, key)
				}
			}
			cloned, err := in.Clone()
			if err != nil || cloned == nil {
				t.Fatalf("clone initial INVITE = %v, %v", cloned, err)
			}
			t.Cleanup(cloned.Release)
			if associated := cloned.Dialog(); associated != nil {
				associated.Release()
				t.Fatal("independent receive clone retained a scoped dialog association")
			}
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)

			prepare := func(code int) *SendContext {
				t.Helper()
				out, err := d.PrepareInviteResponse(in, code, "")
				if err != nil || out == nil {
					t.Fatalf("prepare server dialog response %d = %v, %v", code, out, err)
				}
				t.Cleanup(func() {
					if out.Message() != nil {
						out.Release()
					}
				})
				return out
			}
			bad := prepare(183)
			index, _, _ := bad.Message().FindHeaderByType(sip.HeaderTo, 0)
			badTo := preparationHeader(t, "To", []byte("<"+local+">;tag=wrong-dialog"))
			if err := bad.Message().ReplaceHeader(index, badTo); err != nil {
				t.Fatal(err)
			}
			if _, pending, err := tx.SendInviteResponse(t.Context(), bad); err == nil || pending || bad.Message() == nil {
				t.Fatalf("send provisional with unrelated To tag = pending %t, %v, caller owns %t; want refusal", pending, err, bad.Message() != nil)
			}
			if got := d.Info().State; got != DialogInitial {
				t.Fatalf("preparation or rejection changed dialog state to %v", got)
			}
			requireEndpointUDPQuiet(t, peer)

			before := TransactionTrying
			for _, response := range []struct {
				code   int
				tx     TransactionState
				dialog DialogState
			}{
				{100, TransactionProceeding, DialogInitial},
				{183, TransactionProceeding, DialogEarly},
				{200, TransactionAccepted, DialogConfirmed},
			} {
				out := prepare(response.code)
				result, pending, err := tx.SendInviteResponse(t.Context(), out)
				if err != nil || result.Err != nil || pending || out.Message() != nil {
					t.Fatalf("send dialog response %d = %+v, pending %t, %v, caller owns %t", response.code, result, pending, err, out.Message() != nil)
				}
				got := requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), response.code, sip.MethodInvite, 37)
				inviteServerTransportEvent(t, tx, events, TransactionTransmit, before, response.tx, response.code)
				before = response.tx
				if snapshot := endpointAwait(t, states); snapshot.Key != key || snapshot.State != response.dialog || snapshot.RemoteCSeq != 37 {
					t.Fatalf("dialog state visible in %d owner callback = %+v; want %+v in %v", response.code, snapshot, key, response.dialog)
				}
				if response.code == 100 {
					if tag := preparedTag(t, got, sip.HeaderTo); tag != "" {
						t.Fatalf("100 Trying To tag = %q; want original absent tag", tag)
					}
					continue
				}
				if tag := preparedTag(t, got, sip.HeaderTo); tag != key.LocalTag {
					t.Errorf("wire %d To tag = %q; want %q", response.code, tag, key.LocalTag)
				}
				if tag := preparedTag(t, got, sip.HeaderFrom); tag != remoteTag {
					t.Errorf("wire %d From tag = %q; want %q", response.code, tag, remoteTag)
				}
				if field := preparedHeader(t, got, sip.HeaderContact); string(field.Value()) != string(info.Contact.Value()) {
					t.Errorf("wire %d Contact = %q; want %q", response.code, field.Value(), info.Contact.Value())
				}
				if values := inviteACKValues(got, "Record-Route"); !slices.Equal(values, []string{recordA, recordB}) {
					t.Errorf("wire %d Record-Route = %q; want %q then %q", response.code, values, recordA, recordB)
				}
			}
			requireDialogIdentityLookup(t, e, key, DialogConfirmed)

			options := fmt.Appendf(nil, "OPTIONS %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-dialog-options;rport\r\n"+
				"From: <%s>;tag=%s\r\nTo: <%s>;tag=%s\r\nCall-ID: %s\r\nCSeq: 38 OPTIONS\r\nContent-Length: 0\r\n\r\n",
				local, udpEndpointTestAddr(peer), remote, remoteTag, local, key.LocalTag, callID)
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), options)
			incoming := inviteServerTransportReceive(t, requests)
			if got, err := incoming.DialogKey(); err != nil || got != key {
				t.Fatalf("incoming OPTIONS dialog identity = %+v, %v; want %+v", got, err, key)
			}
			for _, wrong := range []DialogKey{
				{CallID: strings.ToLower(callID), LocalTag: key.LocalTag, RemoteTag: remoteTag},
				{CallID: callID, LocalTag: "wrong-local", RemoteTag: remoteTag},
				{CallID: callID, LocalTag: key.LocalTag, RemoteTag: strings.ToLower(remoteTag)},
				{CallID: callID, LocalTag: remoteTag, RemoteTag: key.LocalTag},
			} {
				if found := e.FindDialog(wrong); found != nil {
					found.Release()
					t.Errorf("dialog lookup accepted wrong identity %+v", wrong)
				}
			}
		})
	}
}

func TestDialogIdentityServerRequiresSIPSContactForSecureEstablishment(t *testing.T) {
	const toURI = "sip:service@example.test"
	const secureContact = "sips:device@secure.example.test"
	for _, tc := range []struct {
		name, target, contact, routes string
	}{
		{name: "request-uri", target: "sips:service@example.test", contact: "sip:caller@example.test"},
		{name: "top-record-route", target: toURI, contact: "sip:caller@example.test", routes: "Record-Route: <sips:edge.example.test;lr>, <sip:other.example.test;lr>\r\n"},
		{name: "contact-without-record-route", target: toURI, contact: "sips:caller@example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, explicit := range []bool{false, true} {
				label := "default"
				if explicit {
					label = "explicit"
				}
				t.Run(label, func(t *testing.T) {
					e := newEndpointTest(t, Config{EnableTransactions: true})
					t.Cleanup(func() { _ = e.Close() })
					wire := fmt.Appendf(nil, "INVITE %s SIP/2.0\r\nVia: SIP/2.0/TLS flow.example.test:5061;branch=z9hG4bK-sips-dialog\r\n"+
						"From: <sip:caller@example.test>;tag=secure-caller\r\nTo: <%s>\r\nCall-ID: sips-dialog@example.test\r\n"+
						"CSeq: 37 INVITE\r\nContact: <%s>\r\n%sContent-Length: 0\r\n\r\n", tc.target, toURI, tc.contact, tc.routes)
					in := transactionIndexReceived(t, e, wire)
					tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
					var opts ServerDialogOptions
					wantContact := toURI
					if explicit {
						opts.ContactText = []byte("<" + secureContact + ">;q=0.25")
						wantContact = secureContact
					}
					d, err := e.NewServerDialog(in, tx, opts)
					if err != nil || d == nil {
						t.Fatalf("create server dialog for secure request = %v, %v", d, err)
					}
					t.Cleanup(d.Release)
					requireDialogIdentityAddress(t, d.Info().Contact, sip.HeaderContact, wantContact, "")
					for _, code := range []int{183, 200} {
						out, err := d.PrepareInviteResponse(in, code, "")
						if out != nil {
							t.Cleanup(out.Release)
						}
						if !explicit {
							if out != nil || !errors.Is(err, ErrInvalidDialogURI) {
								t.Fatalf("prepare %d with plain default Contact = %v, %v; want invalid URI", code, out, err)
							}
							continue
						}
						if err != nil || out == nil {
							t.Fatalf("prepare secure %d Contact = %v, %v", code, out, err)
						}
						row := preparedHeader(t, out.Message(), sip.HeaderContact)
						requireDialogIdentityAddress(t, row, sip.HeaderContact, secureContact, "")
						if got := string(row.Value()); got != string(opts.ContactText) {
							t.Errorf("prepared secure %d Contact = %q; want %q", code, got, opts.ContactText)
						}
					}
					if got := d.Info().State; got != DialogInitial {
						t.Fatalf("response preparation changed dialog state to %v", got)
					}
				})
			}
		})
	}
}
