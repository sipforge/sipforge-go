package endpoint

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func transactionClientFixture(t *testing.T, e *Endpoint, target, branch string) *SendContext {
	t.Helper()
	out := statelessRequestFixture(t, e, target, nil)
	if branch != "" {
		m := out.Message()
		index, _, present := m.FindHeaderByName([]byte("Via"), nil, 0)
		if !present {
			t.Fatal("prepared client request has no Via row")
		}
		h := preparationHeader(t, "Via", []byte("SIP/2.0/UDP client.example.test:5073;branch="+branch+";rport"))
		if err := m.ReplaceHeader(index, h); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func transactionIndexRequest(method, branch, sentBy, fromTag, toTag, callID string, cseq uint32) []byte {
	to := "<sip:server@example.test>"
	if toTag != "" {
		to += ";tag=" + toTag
	}
	return []byte(fmt.Sprintf(
		"%s sip:server@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=%s;rport\r\n"+
			"From: <sip:client@example.test>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n",
		method, sentBy, branch, fromTag, to, callID, cseq, method))
}

func transactionIndexResponse(method, branch, sentBy, callID string, cseq uint32) []byte {
	return []byte(fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP %s;branch=%s;received=192.0.2.9;rport=5096\r\n"+
			"From: <sip:client@example.test>;tag=origin\r\nTo: <sip:server@example.test>;tag=answer\r\n"+
			"Call-ID: %s\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n", sentBy, branch, callID, cseq, method))
}

func transactionIndexReceived(t *testing.T, e *Endpoint, wire []byte) *ReceiveContext {
	t.Helper()
	in, err := e.parseReceiveContext(wire, nil)
	if err != nil || in == nil || in.Message() == nil {
		t.Fatalf("parse transaction fixture = %v, %v", in, err)
	}
	return in
}

func transactionIndexCallID(in *ReceiveContext) string {
	if in == nil || in.Message() == nil {
		return ""
	}
	m, _ := in.Message().(*sip.Message)
	_, h, _ := m.FindHeaderByType(sip.HeaderCallID, 0)
	id, _ := h.CallID()
	return string(id)
}

type transactionIndexEvent struct {
	event      TransactionEvent
	info       TransactionInfo
	associated bool
	callID     string
}

func transactionIndexOwner(events chan<- transactionIndexEvent) TransactionHandler {
	return func(tx *Transaction, event TransactionEvent) {
		events <- transactionIndexEvent{
			event: event, info: tx.Info(), associated: event.Receive != nil && event.Receive.Transaction() == tx,
			callID: transactionIndexCallID(event.Receive),
		}
	}
}

func requireTransactionIndexInfo(t *testing.T, info TransactionInfo, role TransactionRole, state TransactionState, cseq uint32, branch string) {
	t.Helper()
	if info.Role != role || info.State != state || !info.Method.Equal(preparationMethod(t, []byte("OPTIONS"))) ||
		info.CSeq != cseq || info.Branch != branch || info.Key == (TransactionKey{}) {
		t.Fatalf("transaction info = %+v; want role %v state %v OPTIONS CSeq %d branch %q", info, role, state, cseq, branch)
	}
}

func requireTransactionIndexEvent(t *testing.T, got transactionIndexEvent, key TransactionKey, kind TransactionEventKind, before, state TransactionState, status int) {
	t.Helper()
	if got.event.Kind != kind || got.event.Previous != before || got.event.State != state || got.event.StatusCode != status ||
		got.info.Key != key || got.info.State != state || got.info.StatusCode != status {
		t.Fatalf("transaction callback = %+v; want %v %v to %v with status %d and matching identity",
			got, kind, before, state, status)
	}
}

func requireTransactionIndexMiss(t *testing.T, e *Endpoint, key TransactionKey) {
	t.Helper()
	if result := e.FindTransaction(key); result != nil {
		defer result.Release()
		t.Fatalf("unexpected retained lookup result %+v", result.Info())
	}
	if e.WithTransaction(key, func(found *Transaction) { t.Errorf("unexpected scoped lookup result %+v", found.Info()) }) {
		t.Fatal("scoped lookup reported an unexpected hit")
	}
}

func requireTransactionIndexHit(t *testing.T, e *Endpoint, key TransactionKey, state TransactionState) {
	t.Helper()
	found := e.FindTransaction(key)
	if found == nil {
		t.Fatal("expected an owned transaction lookup")
	}
	defer found.Release()
	if got := found.Info(); got.Key != key || got.State != state {
		t.Fatalf("owned transaction lookup = %+v; want key match and state %v", got, state)
	}
	called := false
	if !e.WithTransaction(key, func(found *Transaction) {
		called = true
		if got := found.Info(); got.Key != key || got.State != state {
			t.Errorf("scoped transaction lookup = %+v; want key match and state %v", got, state)
		}
	}) || !called {
		t.Fatal("expected a synchronous scoped transaction lookup")
	}
}

func TestTransactionIndexClientRegistrationAndFreshEndpoint(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	events := make(chan transactionIndexEvent, 16)
	branches := make(map[string]bool)
	keys := make([]TransactionKey, 0, 3)
	transactions := make([]*Transaction, 0, 3)
	// One legacy token proves that a supplied branch is retained verbatim.
	for _, supplied := range []string{"", "", "Supplied-Client-Branch"} {
		out := transactionClientFixture(t, e, "sip:"+udpEndpointTestAddr(peer).String(), supplied)
		m := out.Message()
		tx, err := e.NewClientTransaction(out, transactionIndexOwner(events))
		if tx == nil || err != nil || out.Message() != m {
			t.Fatalf("register client transaction = %v, %v; caller owns prepared request %t", tx, err, out.Message() == m)
		}
		defer tx.Release()
		transactions = append(transactions, tx)
		info := tx.Info()
		want := supplied
		if want == "" {
			want = info.Branch
			if !strings.HasPrefix(want, "z9hG4bK") || len(want) <= len("z9hG4bK") || branches[want] {
				t.Fatalf("generated client branch %q is missing or duplicates an existing branch", want)
			}
		}
		branches[want] = true
		requireTransactionIndexInfo(t, info, TransactionClient, TransactionNull, 37, want)
		rowIndex, top, ok := m.FindHeaderByType(sip.HeaderVia, 0)
		via, typed := top.Via()
		branch, branched := via.Branch()
		if !ok || rowIndex != 0 || !typed || !branched || string(branch) != want {
			t.Fatalf("prepared top Via at %d = %q; want visible branch %q", rowIndex, top.Value(), want)
		}
		if supplied != "" && string(via.SentByHost()) != "client.example.test" {
			t.Fatalf("supplied Via sent-by changed: %q", via.SentByHost())
		}
		keys = append(keys, info.Key)
		requireTransactionIndexHit(t, e, info.Key, TransactionNull)
	}
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, peer)
	for _, tx := range transactions {
		if err := tx.Terminate(487); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := newEndpointTest(t, Config{EnableTransactions: true})
	defer fresh.Close()
	for _, key := range keys {
		requireTransactionIndexMiss(t, fresh, key)
	}
}

func TestTransactionIndexServerFeedSynchronousOwnerAndAssociation(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	moduleEvents := make(chan string, 2)
	registerEndpointDispatchTest(t, e, Module{
		Name: "server-feed-observer",
		ReceiveRequest: func(in *ReceiveContext) bool {
			moduleEvents <- transactionIndexCallID(in)
			return false
		},
	})
	const branch = "z9hG4bK-direct"
	original := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", branch, "client.example.test:5071", "f", "", "direct", 27))
	wrong := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-other", "client.example.test:5071", "f", "", "direct", 27))
	events := make(chan transactionIndexEvent, 6)
	tx, err := e.NewServerTransaction(original, transactionIndexOwner(events))
	if tx == nil || err != nil {
		t.Fatalf("register server transaction = %v, %v", tx, err)
	}
	defer tx.Release()
	info := tx.Info()
	requireTransactionIndexInfo(t, info, TransactionServer, TransactionNull, 27, branch)
	endpointQuiet(t, events)
	if original.Transaction() != nil {
		t.Fatal("server registration leaked a transaction association into the receive scope")
	}
	if err := tx.FeedRequest(wrong); err == nil {
		t.Fatal("server accepted a feed carrying the wrong transaction branch")
	}
	endpointQuiet(t, events)
	if err := tx.FeedRequest(original); err != nil {
		t.Fatal(err)
	}
	got := statelessInlineValue(t, events)
	requireTransactionIndexEvent(t, got, info.Key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if got.event.Receive != original || !got.associated || got.callID != "direct" || original.Transaction() != nil {
		t.Fatalf("server initial feed association = %+v; receive context no longer associated %t", got, original.Transaction() == nil)
	}
	endpointQuiet(t, moduleEvents)
	endpointQuiet(t, events)
	requireTransactionIndexHit(t, e, info.Key, TransactionTrying)
}

func TestTransactionIndexWireMatchingAndModuleDisposition(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	registered, releaseModules := e.acquireModules()
	if len(registered) != 1 {
		releaseModules()
		t.Fatalf("fresh transaction endpoint has %d published modules; want its transaction receive stage", len(registered))
	}
	stage := registered[0].id
	releaseModules()
	if err := e.RemoveModule(stage); err == nil {
		t.Fatal("public module removal disabled the endpoint's transaction receive stage")
	}
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	type observation struct {
		id         string
		request    bool
		associated bool
	}
	earlier := make(chan observation, 8)
	later := make(chan observation, 8)
	record := func(events chan<- observation, request bool) func(*ReceiveContext) bool {
		return func(in *ReceiveContext) bool {
			events <- observation{transactionIndexCallID(in), request, in.Transaction() != nil}
			return false
		}
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "before-transaction-index", Priority: -10,
		ReceiveRequest: record(earlier, true), ReceiveResponse: record(earlier, false),
	})
	registerEndpointDispatchTest(t, e, Module{
		Name: "after-transaction-index", Priority: 10,
		ReceiveRequest: record(later, true), ReceiveResponse: record(later, false),
	})
	const clientBranch = "z9hG4bK-client-case"
	const serverBranch = "z9hG4bK-server-case"
	clientEvents := make(chan transactionIndexEvent, 8)
	serverEvents := make(chan transactionIndexEvent, 8)
	out := transactionClientFixture(t, e, "sip:"+udpEndpointTestAddr(peer).String(), clientBranch)
	client, err := e.NewClientTransaction(out, transactionIndexOwner(clientEvents))
	if client == nil || err != nil {
		t.Fatalf("register client transaction = %v, %v", client, err)
	}
	defer client.Release()
	serverInput := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", serverBranch, "Client.example.test", "serve", "", "server-call", 27))
	server, err := e.NewServerTransaction(serverInput, transactionIndexOwner(serverEvents))
	if server == nil || err != nil {
		t.Fatalf("register server transaction = %v, %v", server, err)
	}
	defer server.Release()
	clientKey, serverKey := client.Info().Key, server.Info().Key
	if clientKey == serverKey {
		t.Fatal("client and server transaction identities must be distinct")
	}

	send := func(wire []byte, id string, request bool) {
		t.Helper()
		writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
		if got := endpointAwait(t, earlier); got != (observation{id: id, request: request}) {
			t.Fatalf("early module event = %+v; want %q request=%t before association", got, id, request)
		}
	}
	expectLater := func(id string) {
		t.Helper()
		if got := endpointAwait(t, later); got != (observation{id: id, request: true}) {
			t.Fatalf("late module event = %+v; want unassociated request %q", got, id)
		}
	}
	send(transactionIndexRequest("OPTIONS", serverBranch, "CLIENT.example.TEST:5060", "serve", "", "server-call", 27), "server-call", true)
	first := endpointAwait(t, serverEvents)
	requireTransactionIndexEvent(t, first, serverKey, TransactionReceive, TransactionNull, TransactionTrying, 0)
	if first.callID != "server-call" || !first.associated {
		t.Fatalf("server wire receive lacked its scoped association: %+v", first)
	}
	// Case and the default port still match the server key. A repeat in
	// Trying stops at the transaction stage without another owner event.
	send(transactionIndexRequest("OPTIONS", "z9hG4bK-server-CASE", "client.example.test", "serve", "", "server-call", 27), "server-call", true)
	reply := transactionIndexResponse("OPTIONS", "z9hG4bK-client-CASE", "ignored-sent-by.example.test:5098", "client-reply", 37)
	send(reply, "client-reply", false)
	got := endpointAwait(t, clientEvents)
	if got.event.Kind != TransactionReceive || got.event.Previous != TransactionNull || got.event.State != TransactionNull ||
		got.event.StatusCode != 200 || got.info.StatusCode != 0 ||
		got.info.Key != clientKey || got.callID != "client-reply" || !got.associated {
		t.Fatalf("client wire receive = %+v; want unchanged Null with associated matching response", got)
	}

	for _, wrong := range []struct {
		method, branch, id string
	}{
		{method: "REGISTER", branch: clientBranch, id: "wrong-cseq-method"},
		{method: "options", branch: clientBranch, id: "wrong-cseq-method-case"},
		{method: "OPTIONS", branch: "z9hG4bK-client-other", id: "wrong-branch"},
		{method: "OPTIONS", branch: serverBranch, id: "opposite-role"},
	} {
		send(transactionIndexResponse(wrong.method, wrong.branch, "client.example.test", wrong.id, 37), wrong.id, false)
	}
	// The single UDP reader dispatches in packet order. The next request in
	// the late module therefore also proves that the responses were consumed.
	for _, wrong := range []struct {
		method, branch, sentBy, id string
	}{
		{method: "OPTIONS", branch: serverBranch, sentBy: "different.example.test", id: "wrong-sent-by"},
		{method: "OPTIONS", branch: serverBranch, sentBy: "client.example.test:5099", id: "wrong-port"},
		{method: "REGISTER", branch: serverBranch, sentBy: "client.example.test", id: "wrong-request-method"},
		{method: "options", branch: serverBranch, sentBy: "client.example.test", id: "wrong-request-method-case"},
		{method: "OPTIONS", branch: "z9hG4bK-fresh-request", sentBy: "client.example.test", id: "new-request"},
	} {
		send(transactionIndexRequest(wrong.method, wrong.branch, wrong.sentBy, "serve", "", wrong.id, 27), wrong.id, true)
		expectLater(wrong.id)
	}
	endpointQuiet(t, clientEvents)
	endpointQuiet(t, serverEvents)
	endpointQuiet(t, later)

	in := transactionIndexReceived(t, e, reply)
	opts := preparationMethod(t, []byte("OPTIONS"))
	register := preparationMethod(t, []byte("REGISTER"))
	for _, test := range []struct {
		role  TransactionRole
		token sip.Method
		match bool
	}{
		{role: TransactionClient, token: opts, match: true},
		{role: TransactionServer, token: opts},
		{role: TransactionClient, token: register},
	} {
		key, err := in.TransactionKey(test.role, test.token)
		if err != nil {
			t.Fatalf("derive lookup role %v method %q: %v", test.role, test.token.Token(), err)
		}
		if test.match {
			if key != clientKey {
				t.Fatalf("derived matching client key differs from the stored key: %v vs %v", key, clientKey)
			}
			requireTransactionIndexHit(t, e, key, TransactionNull)
		} else {
			requireTransactionIndexMiss(t, e, key)
		}
	}
	requireTransactionIndexHit(t, e, serverKey, TransactionTrying)
}

func TestTransactionIndexBareEndpointPassesUnmatchedResponse(t *testing.T) {
	e := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	delivered := make(chan string, 2)
	registerEndpointDispatchTest(t, e, Module{Name: "bare-response-observer", Priority: 10, ReceiveResponse: func(in *ReceiveContext) bool {
		delivered <- transactionIndexCallID(in)
		return false
	}})
	owner := make(chan transactionIndexEvent, 2)
	out := transactionClientFixture(t, e, "sip:"+udpEndpointTestAddr(peer).String(), "")
	original := out.Message()
	if tx, err := e.NewClientTransaction(out, transactionIndexOwner(owner)); tx != nil || !errors.Is(err, ErrTransactionsDisabled) || out.Message() != original {
		t.Fatalf("bare endpoint client registration = %v, %v; prepared message held %t", tx, err, out.Message() == original)
	}
	in := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-bare-server", "client.example.test", "f", "", "bare-request", 27))
	if tx, err := e.NewServerTransaction(in, transactionIndexOwner(owner)); tx != nil || !errors.Is(err, ErrTransactionsDisabled) {
		t.Fatalf("bare endpoint server registration = %v, %v", tx, err)
	}
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), transactionIndexResponse("OPTIONS", "z9hG4bK-no-match", "client.example.test", "unmatched-bare", 37))
	if id := endpointAwait(t, delivered); id != "unmatched-bare" {
		t.Fatalf("bare response disposition delivered %q", id)
	}
	endpointQuiet(t, owner)
}

func TestTransactionIndexMergedQueriesAndOwnedKey(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	const firstBranch = "z9hG4bK-merge-first"
	firstWire := transactionIndexRequest("OPTIONS", firstBranch, "Original.example.test", "merged-origin", "", "merge-call", 42)
	first := transactionIndexReceived(t, e, firstWire)
	serverA, err := e.NewServerTransaction(first, nil)
	if serverA == nil || err != nil {
		t.Fatalf("first related transaction = %v, %v", serverA, err)
	}
	defer serverA.Release()
	keyA, err := first.TransactionKey(TransactionServer, preparationMethod(t, []byte("OPTIONS")))
	if err != nil || keyA != serverA.Info().Key {
		t.Fatalf("derived server key = %v, %v; want registered key", keyA, err)
	}
	clear(firstWire)
	requireTransactionIndexHit(t, e, keyA, TransactionNull)

	const branchB = "z9hG4bK-merge-second"
	second := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", branchB, "other.example.test:5073", "merged-origin", "", "merge-call", 42))
	serverB, err := e.NewServerTransaction(second, nil)
	if serverB == nil || err != nil {
		t.Fatalf("second related transaction = %v, %v", serverB, err)
	}
	defer serverB.Release()
	keyB := serverB.Info().Key
	for _, test := range []struct {
		name, method, branch, sentBy, fromTag, toTag, id string
		cseq                                             uint32
		want                                             TransactionKey
	}{
		{name: "third-path", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "merge-call", cseq: 42, want: keyA},
		{name: "from-tag-case-folded", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "MERGED-Origin", id: "merge-call", cseq: 42, want: keyA},
		{name: "retransmission-first", method: "OPTIONS", branch: firstBranch, sentBy: "ORIGINAL.example.test:5060", fromTag: "merged-origin", id: "merge-call", cseq: 42},
		{name: "retransmission-second", method: "OPTIONS", branch: branchB, sentBy: "other.example.test:5073", fromTag: "merged-origin", id: "merge-call", cseq: 42},
		{name: "to-tagged", method: "OPTIONS", branch: "z9hG4bK-tagged", sentBy: "third.example.test", fromTag: "merged-origin", toTag: "dialog", id: "merge-call", cseq: 42},
		{name: "other-call-id", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "unrelated-call", cseq: 42},
		{name: "call-id-case-sensitive", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "MERGE-CALL", cseq: 42},
		{name: "other-from-tag", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "other-origin", id: "merge-call", cseq: 42},
		{name: "other-cseq", method: "OPTIONS", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "merge-call", cseq: 41},
		{name: "other-method", method: "REGISTER", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "merge-call", cseq: 42},
		{name: "method-case-sensitive", method: "options", branch: "z9hG4bK-third", sentBy: "third.example.test", fromTag: "merged-origin", id: "merge-call", cseq: 42},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := transactionIndexReceived(t, e, transactionIndexRequest(test.method, test.branch, test.sentBy, test.fromTag, test.toTag, test.id, test.cseq))
			got := e.FindMergedRequest(in)
			if got == nil {
				if test.want != (TransactionKey{}) {
					t.Fatal("missing an owned merge result")
				}
				return
			}
			defer got.Release()
			if got.Info().Key != test.want {
				t.Fatalf("merge result = %+v; want key %v", got.Info(), test.want)
			}
		})
	}
	if err := serverA.Terminate(481); err != nil {
		t.Fatal(err)
	}
	third := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-third", "third.example.test", "merged-origin", "", "merge-call", 42))
	got := e.FindMergedRequest(third)
	if got == nil {
		t.Fatal("removing the first merge candidate hid the second")
	}
	defer got.Release()
	if got.Info().Key != keyB {
		t.Fatalf("merged index returned a retired candidate: %+v", got.Info())
	}
}

func TestTransactionIndexScopedLookupPinsThroughLocalRetirement(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	events := make(chan transactionIndexEvent, 6)
	out := transactionClientFixture(t, e, "sip:"+udpEndpointTestAddr(peer).String(), "")
	tx, err := e.NewClientTransaction(out, transactionIndexOwner(events))
	if tx == nil || err != nil {
		t.Fatalf("register client transaction = %v, %v", tx, err)
	}
	dropOriginal := sync.OnceFunc(tx.Release)
	defer dropOriginal()
	key := tx.Info().Key
	cleanups := make(chan struct{}, 2)
	if _, ok := tx.record.resource.AddCleanup(func() { cleanups <- struct{}{} }); !ok {
		t.Fatal("could not attach a final reference observer")
	}
	retained := e.FindTransaction(key)
	if retained == nil {
		t.Fatal("could not obtain a retained transaction")
	}
	dropRetained := sync.OnceFunc(retained.Release)
	defer dropRetained()

	entered := make(chan TransactionInfo, 1)
	borrowedAfter := make(chan TransactionInfo, 1)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	finished := make(chan bool, 1)
	go func() {
		finished <- e.WithTransaction(key, func(view *Transaction) {
			entered <- view.Info()
			<-unblock
			borrowedAfter <- view.Info()
		})
	}()
	if got := endpointAwait(t, entered); got.State != TransactionNull || got.Key != key {
		t.Fatalf("scoped transaction start = %+v", got)
	}
	terminated := make(chan error, 1)
	go func() { terminated <- tx.Terminate(487) }()
	if err := endpointAwait(t, terminated); err != nil {
		t.Fatal(err)
	}
	for i, transition := range [][2]TransactionState{
		{TransactionNull, TransactionTerminated},
		{TransactionTerminated, TransactionDestroyed},
	} {
		got := statelessInlineValue(t, events)
		requireTransactionIndexEvent(t, got, key, TransactionLocalTermination, transition[0], transition[1], 487)
		if got.event.Receive != nil || got.associated {
			t.Fatalf("local event %d carried receive association: %+v", i, got)
		}
	}
	requireTransactionIndexMiss(t, e, key)
	if got := retained.Info(); got.Key != key || got.State != TransactionDestroyed || got.StatusCode != 487 {
		t.Fatalf("retained lookup after removal = %+v", got)
	}
	dropOriginal()
	dropRetained()
	endpointQuiet(t, cleanups)
	release()
	if got := endpointAwait(t, borrowedAfter); got.Key != key || got.State != TransactionDestroyed || got.StatusCode != 487 {
		t.Fatalf("borrow after registry retirement = %+v", got)
	}
	if !endpointAwait(t, finished) {
		t.Fatal("original scoped lookup reported a miss")
	}
	endpointAwait(t, cleanups)
	endpointQuiet(t, cleanups)
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, peer)
}

func TestTransactionIndexDelayedRetirementAndEndpointClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true})
		defer e.Close()
		stopped := make(chan struct{}, 1)
		registerEndpointDispatchTest(t, e, Module{Name: "transaction-close-probe", Stop: func(*Endpoint) error {
			stopped <- struct{}{}
			return nil
		}})
		events := make(chan transactionIndexEvent, 8)
		bound := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-timer", "timer.example.test", "source", "", "timer-call", 51))
		tx, err := e.NewServerTransaction(bound, transactionIndexOwner(events))
		if tx == nil || err != nil {
			t.Fatalf("register timed transaction = %v, %v", tx, err)
		}
		defer tx.Release()
		key := tx.Info().Key
		if err := tx.FeedRequest(bound); err != nil {
			t.Fatal(err)
		}
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
		if err := tx.TerminateAfter(0, 503); !errors.Is(err, ErrInvalidTransaction) {
			t.Fatalf("schedule with zero delay = %v", err)
		}
		if err := tx.TerminateAfter(time.Second, 503); err != nil {
			t.Fatal(err)
		}
		if err := tx.TerminateAfter(2*time.Second, 504); !errors.Is(err, ErrTransactionState) {
			t.Fatalf("second pending retirement = %v", err)
		}
		requireTransactionIndexHit(t, e, key, TransactionTrying)
		time.Sleep(time.Second - time.Nanosecond) // Advance fake time up to the deadline.
		synctest.Wait()
		endpointQuiet(t, events)
		requireTransactionIndexHit(t, e, key, TransactionTrying)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionTrying, TransactionTerminated, 503)
		requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 503)
		requireTransactionIndexMiss(t, e, key)
		if info := tx.Info(); info.State != TransactionDestroyed || info.StatusCode != 503 {
			t.Fatalf("timer's retained state = %+v", info)
		}
		endpointQuiet(t, events)

		shutdownEvents := make(chan transactionIndexEvent, 4)
		out := transactionClientFixture(t, e, "sip:127.0.0.1", "z9hG4bK-close")
		shutdown, err := e.NewClientTransaction(out, transactionIndexOwner(shutdownEvents))
		if shutdown == nil || err != nil {
			t.Fatalf("register closing transaction = %v, %v", shutdown, err)
		}
		defer shutdown.Release()
		shutdownKey := shutdown.Info().Key
		if err := shutdown.TerminateAfter(time.Hour, 604); err != nil {
			t.Fatal(err)
		}
		endpointQuiet(t, shutdownEvents)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		requireTransactionIndexEvent(t, statelessInlineValue(t, shutdownEvents), shutdownKey, TransactionEndpointShutdown, TransactionNull, TransactionTerminated, 0)
		requireTransactionIndexEvent(t, statelessInlineValue(t, shutdownEvents), shutdownKey, TransactionEndpointShutdown, TransactionTerminated, TransactionDestroyed, 0)
		endpointAwait(t, stopped)
		requireTransactionIndexMiss(t, e, shutdownKey)
		time.Sleep(time.Hour)
		synctest.Wait()
		endpointQuiet(t, shutdownEvents)
	})
}

func TestTransactionIndexDelayedServerRetirementSendsNothing(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	captured := statelessReceiveFixture(t, e)
	wire := transactionIndexRequest("OPTIONS", "z9hG4bK-delayed-wire", udpEndpointTestAddr(peer).String(), "wire", "", "delayed-wire", 53)
	writeEndpointUDPTest(t, peer, tr.LocalAddr(), wire)
	in := endpointAwait(t, captured)
	if in == nil {
		t.Fatal("could not retain network request for server transaction")
	}
	defer in.Release()
	events := make(chan transactionIndexEvent, 6)
	tx, err := e.NewServerTransaction(in, transactionIndexOwner(events))
	if tx == nil || err != nil {
		t.Fatalf("register UDP server transaction = %v, %v", tx, err)
	}
	defer tx.Release()
	key := tx.Info().Key
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, statelessInlineValue(t, events), key, TransactionReceive, TransactionNull, TransactionTrying, 0)
	retained := e.FindTransaction(key)
	if retained == nil {
		t.Fatal("could not retain the UDP server transaction by key")
	}
	defer retained.Release()
	if err := tx.TerminateAfter(time.Millisecond, 503); err != nil {
		t.Fatal(err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionTimerTermination, TransactionTrying, TransactionTerminated, 503)
	requireTransactionIndexEvent(t, endpointAwait(t, events), key, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 503)
	requireTransactionIndexMiss(t, e, key)
	if info := retained.Info(); info.Key != key || info.State != TransactionDestroyed || info.StatusCode != 503 {
		t.Fatalf("retained server transaction after retirement = %+v", info)
	}
	requireEndpointUDPQuiet(t, peer)
}

func TestTransactionIndexCapacityAndDuplicateLeaveRequestUntouched(t *testing.T) {
	const target = "sip:127.0.0.1"
	e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{Transactions: 1}})
	t.Cleanup(func() { _ = e.Close() })
	first := transactionClientFixture(t, e, target, "z9hG4bK-duplicate-client")
	live, err := e.NewClientTransaction(first, nil)
	if live == nil || err != nil {
		t.Fatalf("first transaction registration = %v, %v", live, err)
	}
	defer live.Release()
	duplicate := transactionClientFixture(t, e, target, "z9hG4bK-DUPLICATE-client")
	dupMessage := duplicate.Message()
	if tx, err := e.NewClientTransaction(duplicate, nil); tx != nil || !errors.Is(err, ErrTransactionExists) || duplicate.Message() != dupMessage {
		t.Fatalf("duplicate registration = %v, %v; prepared message held %t", tx, err, duplicate.Message() == dupMessage)
	}
	prepareNew := transactionClientFixture(t, e, target, "")
	before := prepareNew.Message()
	_, via, ok := before.FindHeaderByName([]byte("Via"), nil, 0)
	if !ok || len(via.Value()) != 0 {
		t.Fatal("prepared request should have a blank Via")
	}
	if tx, err := e.NewClientTransaction(prepareNew, nil); tx != nil || !errors.Is(err, ErrEndpointCapacity) || prepareNew.Message() != before {
		t.Fatalf("full registry admission = %v, %v; prepared message held %t", tx, err, prepareNew.Message() == before)
	}
	if _, via, ok := before.FindHeaderByName([]byte("Via"), nil, 0); !ok || via.Type() != sip.HeaderGeneric || len(via.Value()) != 0 {
		t.Fatalf("capacity rejection mutated Via: %q, present %t", via.Value(), ok)
	}
	if err := live.Terminate(487); err != nil {
		t.Fatal(err)
	}
	if live.Info().State != TransactionDestroyed {
		t.Fatal("retained original handle lost destroyed state")
	}
	next, err := e.NewClientTransaction(prepareNew, nil)
	if next == nil || err != nil || next.Info().State != TransactionNull {
		t.Fatalf("retry after registry removal = %v, %v", next, err)
	}
	defer next.Release()

	small := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{TransactionBytes: 1}})
	defer small.Close()
	tooLarge := transactionClientFixture(t, small, target, "")
	unchanged := tooLarge.Message()
	if tx, err := small.NewClientTransaction(tooLarge, nil); tx != nil || !errors.Is(err, ErrEndpointCapacity) || tooLarge.Message() != unchanged {
		t.Fatalf("tiny index byte budget admission = %v, %v; prepared message held %t", tx, err, tooLarge.Message() == unchanged)
	}
	if _, via, ok := unchanged.FindHeaderByName([]byte("Via"), nil, 0); !ok || via.Type() != sip.HeaderGeneric || len(via.Value()) != 0 {
		t.Fatalf("byte capacity rejection mutated Via: %q, present %t", via.Value(), ok)
	}
}

func TestTransactionIndexBusyOwnerDoesNotBlockIndependentRetirement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{TimerWorkers: 1}})
		defer e.Close()
		firstIn := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-timer-blocked", "first.example.test", "from-a", "", "a", 61))
		insideOwner := make(chan struct{})
		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()
		firstEvents := make(chan transactionIndexEvent, 4)
		first, err := e.NewServerTransaction(firstIn, func(tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive {
				close(insideOwner)
				<-unblock
				return
			}
			transactionIndexOwner(firstEvents)(tx, event)
		})
		if first == nil || err != nil {
			t.Fatalf("register first transaction = %v, %v", first, err)
		}
		defer first.Release()
		secondEvents := make(chan transactionIndexEvent, 4)
		secondRequest := transactionClientFixture(t, e, "sip:127.0.0.1", "z9hG4bK-other-timer")
		second, err := e.NewClientTransaction(secondRequest, transactionIndexOwner(secondEvents))
		if second == nil || err != nil {
			t.Fatalf("register second transaction = %v, %v", second, err)
		}
		defer second.Release()
		firstKey, secondKey := first.Info().Key, second.Info().Key
		feed := make(chan error, 1)
		feeding := first.Retain()
		if feeding == nil {
			t.Fatal("could not retain first transaction for concurrent feed")
		}
		go func() {
			defer feeding.Release()
			feed <- feeding.FeedRequest(firstIn)
		}()
		endpointAwait(t, insideOwner)
		if err := first.TerminateAfter(time.Second, 503); err != nil {
			t.Fatal(err)
		}
		if err := second.TerminateAfter(2*time.Second, 487); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second) // Advance fake time until the first timer is due.
		synctest.Wait()
		endpointQuiet(t, firstEvents)
		requireTransactionIndexHit(t, e, firstKey, TransactionTrying)
		if err := first.TerminateAfter(time.Hour, 604); !errors.Is(err, ErrTransactionState) {
			t.Fatalf("second schedule while first retirement is already due = %v", err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		requireTransactionIndexEvent(t, statelessInlineValue(t, secondEvents), secondKey, TransactionTimerTermination, TransactionNull, TransactionTerminated, 487)
		requireTransactionIndexEvent(t, statelessInlineValue(t, secondEvents), secondKey, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 487)
		requireTransactionIndexMiss(t, e, secondKey)
		requireTransactionIndexHit(t, e, firstKey, TransactionTrying)
		endpointQuiet(t, firstEvents)
		endpointQuiet(t, feed)
		release()
		if err := endpointAwait(t, feed); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		requireTransactionIndexEvent(t, statelessInlineValue(t, firstEvents), firstKey, TransactionTimerTermination, TransactionTrying, TransactionTerminated, 503)
		requireTransactionIndexEvent(t, statelessInlineValue(t, firstEvents), firstKey, TransactionTimerTermination, TransactionTerminated, TransactionDestroyed, 503)
		requireTransactionIndexMiss(t, e, firstKey)
	})
}

func TestNonInviteProtocolTimerBusyOwnerDoesNotBlockIndependentTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{
			EnableTransactions: true,
			Limits:             EndpointLimits{TimerWorkers: 1},
			TransactionTimers:  TransactionTimers{TD: time.Second},
		})
		defer e.Close()
		entered, unblock := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()

		newClient := func(branch string, owner TransactionHandler) *Transaction {
			t.Helper()
			out := transactionClientFixture(t, e, "sip:127.0.0.1", branch)
			tx, err := e.NewClientTransaction(out, owner)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tx.Release)
			return tx
		}
		firstEvents := make(chan transactionIndexEvent, 4)
		first := newClient("z9hG4bK-protocol-busy", func(tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionTransmit {
				close(entered)
				<-unblock
				return
			}
			transactionIndexOwner(firstEvents)(tx, event)
		})
		secondEvents := make(chan transactionIndexEvent, 4)
		second := newClient("z9hG4bK-protocol-independent", transactionIndexOwner(secondEvents))

		// Isolate the protocol scheduler from network timing. The transport
		// admission boundary is exercised separately on real TCP and UDP.
		acceptReliable := func(record *transactionRecord) {
			e.mu.Lock()
			hold := record.claimEventLaneLocked()
			e.mu.Unlock()
			defer record.releaseEventLane(hold)
			record.startNonInviteClient(nil, false, nil, TransactionClientOptions{}, nil, nil)
		}
		go acceptReliable(first.record)
		endpointAwait(t, entered)
		acceptReliable(second.record)
		secondKey := second.Info().Key
		requireTransactionIndexEvent(t, statelessInlineValue(t, secondEvents), secondKey, TransactionTransmit, TransactionNull, TransactionCalling, 0)
		time.Sleep(time.Second) // Advance fake time to both F deadlines.
		synctest.Wait()
		e.mu.Lock()
		due := first.record.Lane.TimerDue()
		e.mu.Unlock()
		if !due {
			t.Fatal("busy lane did not retain its due protocol timer")
		}
		endpointQuiet(t, firstEvents)
		requireTransactionIndexEvent(t, statelessInlineValue(t, secondEvents), secondKey, TransactionProtocolTimer, TransactionCalling, TransactionTerminated, 408)
		requireTransactionIndexEvent(t, statelessInlineValue(t, secondEvents), secondKey, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 408)
		release()
		synctest.Wait()
		firstKey := first.Info().Key
		requireTransactionIndexEvent(t, statelessInlineValue(t, firstEvents), firstKey, TransactionProtocolTimer, TransactionCalling, TransactionTerminated, 408)
		requireTransactionIndexEvent(t, statelessInlineValue(t, firstEvents), firstKey, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 408)
	})
}

func TestTransactionIndexCloseJoinsReceivedOwnerBeforeTeardown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{EnableTransactions: true})
		defer e.Close()
		type retirementOrder struct {
			event TransactionEventKind
			state TransactionState
			stop  bool
		}
		order := make(chan retirementOrder, 4)
		registerEndpointDispatchTest(t, e, Module{Name: "transaction-close-order", Stop: func(*Endpoint) error {
			order <- retirementOrder{stop: true}
			return nil
		}})
		in := transactionIndexReceived(t, e, transactionIndexRequest("OPTIONS", "z9hG4bK-join-owner", "source.example.test", "from", "", "join", 71))
		entered := make(chan struct{})
		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()
		tx, err := e.NewServerTransaction(in, func(_ *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive {
				close(entered)
				<-unblock
				return
			}
			order <- retirementOrder{event: event.Kind, state: event.State}
		})
		if tx == nil || err != nil {
			t.Fatalf("register transaction to retire during Close = %v, %v", tx, err)
		}
		defer tx.Release()
		key := tx.Info().Key
		held := tx.Retain()
		if held == nil {
			t.Fatal("could not retain transaction for concurrent feed")
		}
		fed := make(chan error, 1)
		go func() {
			defer held.Release()
			fed <- held.FeedRequest(in)
		}()
		endpointAwait(t, entered)
		closed := make(chan error, 1)
		go func() { closed <- e.Close() }()
		synctest.Wait()
		if e.Parser() != nil {
			t.Fatal("closing endpoint still admits parser access")
		}
		requireTransactionIndexMiss(t, e, key)
		endpointQuiet(t, order)
		endpointQuiet(t, closed)
		release()
		if err := endpointAwait(t, fed); err != nil {
			t.Fatal(err)
		}
		if err := endpointAwait(t, closed); err != nil {
			t.Fatal(err)
		}
		for _, want := range []retirementOrder{
			{event: TransactionEndpointShutdown, state: TransactionTerminated},
			{event: TransactionEndpointShutdown, state: TransactionDestroyed},
			{stop: true},
		} {
			if got := statelessInlineValue(t, order); got != want {
				t.Fatalf("endpoint shutdown event ordered as %+v; want %+v", got, want)
			}
		}
		if got := tx.Info(); got.Key != key || got.State != TransactionDestroyed || got.StatusCode != 0 {
			t.Fatalf("retained state after endpoint Close = %+v", got)
		}
		endpointQuiet(t, order)
	})
}

// transactionFixtureKey uses a typed Via so fabricated state fixtures share
// the same comparable key representation as native transaction registration.
func transactionFixtureKey(t *testing.T, role TransactionRole, method, suffix string) TransactionKey {
	t.Helper()
	m := preparationMethod(t, []byte(method))
	row := preparationHeader(t, "Via", []byte("SIP/2.0/UDP fixture.example.test;branch=z9hG4bK-"+suffix))
	via, ok := row.Via()
	if !ok {
		t.Fatal("transaction fixture has no typed Via")
	}
	key, _, err := transaction.DeriveKey(via, role, m)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
