package endpoint

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

type nonInviteClientObservation struct {
	response   bool
	at         time.Time
	event      TransactionEvent
	info       TransactionInfo
	status     int
	associated bool
	callID     string
}

func nonInviteClientCapture(tx *Transaction, in *ReceiveContext) nonInviteClientObservation {
	got := nonInviteClientObservation{at: time.Now(), info: tx.Info()}
	if in != nil {
		m, _ := in.Message().(*sip.Message)
		got.status = m.StatusCode()
		got.associated = in.Transaction() == tx
		got.callID = transactionIndexCallID(in)
	}
	return got
}

func nonInviteClientOwner(events chan<- nonInviteClientObservation) TransactionHandler {
	return func(tx *Transaction, event TransactionEvent) {
		got := nonInviteClientCapture(tx, event.Receive)
		got.event = event
		events <- got
	}
}

func nonInviteClientOptions(events chan<- nonInviteClientObservation) TransactionClientOptions {
	return TransactionClientOptions{OnResponse: func(tx *Transaction, in *ReceiveContext) {
		got := nonInviteClientCapture(tx, in)
		got.response = true
		events <- got
	}}
}

func requireNonInviteClientState(t *testing.T, got nonInviteClientObservation, key TransactionKey, kind TransactionEventKind, before, state TransactionState, status int) {
	t.Helper()
	if got.response || got.event.Kind != kind || got.event.Previous != before || got.event.State != state ||
		got.event.StatusCode != status || got.info.Key != key || got.info.State != state || got.info.StatusCode != status {
		t.Fatalf("client transaction callback = %+v; want %v from %v to %v with status %d and the original key",
			got, kind, before, state, status)
	}
}

func requireNonInviteClientResponse(t *testing.T, events <-chan nonInviteClientObservation, key TransactionKey, previous, state TransactionState, status int, id string) nonInviteClientObservation {
	t.Helper()
	callback := endpointAwait(t, events)
	if !callback.response || callback.info.Key != key || callback.status != status || !callback.associated || callback.callID != id {
		t.Fatalf("first callback for status %d = %+v; want associated received response for %q", status, callback, id)
	}
	owner := endpointAwait(t, events)
	requireNonInviteClientState(t, owner, key, TransactionReceive, previous, state, status)
	if owner.event.Receive == nil || !owner.associated || owner.callID != id || owner.status != status {
		t.Fatalf("owner callback for status %d = %+v; want associated response for %q", status, owner, id)
	}
	return owner
}

func nonInviteClientResponseWire(status int, request []byte, id string) []byte {
	crlf := []byte("\r\n")
	_, requestFields, _ := bytes.Cut(request, crlf)
	topVia, _, _ := bytes.Cut(requestFields, crlf)
	response := transactionIndexResponse("OPTIONS", "unused", "127.0.0.1", id, 37)
	_, responseFields, _ := bytes.Cut(response, crlf)
	_, afterVia, _ := bytes.Cut(responseFields, crlf)
	line := []byte(fmt.Sprintf("SIP/2.0 %d %s", status, sip.DefaultReasonPhrase(status)))
	return bytes.Join([][]byte{line, topVia, afterVia}, crlf)
}

func newNonInviteClientTransaction(t *testing.T, e *Endpoint, addr netip.AddrPort, body []byte, events chan<- nonInviteClientObservation) (*Transaction, *SendContext) {
	t.Helper()
	out := statelessRequestFixture(t, e, "sip:"+addr.String(), body)
	tx, err := e.NewClientTransaction(out, nonInviteClientOwner(events))
	if tx == nil || err != nil {
		t.Fatalf("register non-INVITE client = %v, %v", tx, err)
	}
	t.Cleanup(tx.Release)
	return tx, out
}

func requireNonInviteClientWire(t *testing.T, e *Endpoint, wire []byte, branch string, sentBy PublishedAddress, protocol string, rport sip.ViaRPortState, body []byte) {
	t.Helper()
	if count, err := sip.FrameLength(wire, sip.FramingStream, sip.Limits{}); err != nil || count != len(wire) {
		t.Fatalf("client wire spans %d bytes; SIP framing selected %d bytes, %v", len(wire), count, err)
	}
	m, err := e.Parser().Parse(wire, nil)
	if err != nil || m == nil || !m.IsRequest() {
		t.Fatalf("client request wire = %q; parse = %v, %v", wire, m, err)
	}
	if gotBranch := statelessWireVia(t, wire, protocol, sentBy.Host, sentBy.Port, rport); gotBranch != branch {
		t.Errorf("wire branch = %q; want registered %q", gotBranch, branch)
	}
	if got := preparedCSeq(t, m); got != 37 || string(m.Method().Token()) != "OPTIONS" {
		t.Errorf("wire method %q CSeq %d; want OPTIONS 37", m.Method().Token(), got)
	}
	h := preparedHeader(t, m, sip.HeaderCallID)
	id, _ := h.CallID()
	if string(id) != "stateless@example.test" || !bytes.Equal(m.Body().Bytes(), body) {
		t.Fatalf("wire Call-ID %q and body %q; want stateless@example.test and %q", id, m.Body().Bytes(), body)
	}
}

func nonInviteSendUDP(t *testing.T, tx *Transaction, out *SendContext, tr *Transport, peer *net.UDPConn, ctx context.Context, options TransactionClientOptions) []byte {
	t.Helper()
	result, pending, err := tx.SendRequest(ctx, out, tr, udpEndpointTestAddr(peer), options)
	if err != nil || pending || out.Message() != nil {
		t.Fatalf("UDP transaction send = %+v, pending %t, %v; submitted owned %t", result, pending, err, out.Message() != nil)
	}
	wire, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, result, wire)
	if from != tr.LocalAddr() {
		t.Fatalf("UDP transaction request from %v, want %v", from, tr.LocalAddr())
	}
	return wire
}

func TestNonInviteClientUDPResponseOrderRetentionAndSuppression(t *testing.T) {
	for _, exchange := range []struct {
		name         string
		provisionals int
		final        int
		disableRPort bool
	}{
		{name: "final-from-calling", final: 403, disableRPort: true},
		{name: "final-after-two-provisionals", provisionals: 2, final: 200},
	} {
		t.Run(exchange.name, func(t *testing.T) {
			profile := TransactionTimers{T1: time.Second, T2: 2 * time.Second, T4: 350 * time.Millisecond, TD: 2 * time.Second}
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			addr := udpEndpointTestAddr(peer)
			sentBy := PublishedAddress{Host: "published-client.example.test", Port: 5096}
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: sentBy})
			barrier := make(chan string, 1)
			registerEndpointDispatchTest(t, e, Module{
				Name: "client-post-transaction-barrier", Priority: 10, ReceiveRequest: func(in *ReceiveContext) bool {
					barrier <- transactionIndexCallID(in)
					return true
				},
			})
			events := make(chan nonInviteClientObservation, 12)
			body := []byte{'x', 0, 'y'}
			tx, out := newNonInviteClientTransaction(t, e, addr, body, events)
			initial := tx.Info()
			held := out.Retain()
			if held == nil {
				t.Fatal("could not independently retain the prepared request")
			}
			defer held.Release()
			original := out.Message()
			ownerOptions := nonInviteClientOptions(events)
			ownerOptions.DisableRPort = exchange.disableRPort
			wire := nonInviteSendUDP(t, tx, out, tr, peer, t.Context(), ownerOptions)
			wantRPort := sip.ViaRPortBare
			if exchange.disableRPort {
				wantRPort = sip.ViaRPortAbsent
			}
			requireNonInviteClientWire(t, e, wire, initial.Branch, sentBy, "UDP", wantRPort, body)
			requireNonInviteClientState(t, statelessInlineValue(t, events), initial.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
			if held.Message() != original {
				t.Fatal("transaction consumed the separately retained prepared message")
			}
			const id = "stateless@example.test"
			reply := func(status int) {
				writeEndpointUDPTest(t, peer, tr.LocalAddr(), nonInviteClientResponseWire(status, wire, id))
			}
			state := TransactionCalling
			for range exchange.provisionals {
				reply(100)
				requireNonInviteClientResponse(t, events, initial.Key, state, TransactionProceeding, 100, id)
				state = TransactionProceeding
			}
			sentFinal := time.Now()
			reply(exchange.final)
			completed := requireNonInviteClientResponse(t, events, initial.Key, state, TransactionCompleted, exchange.final, id)
			timerK := nonInviteClientTimers(e, tx)
			startK := timerK.completeAt.Add(-profile.T4)
			if startK.Before(sentFinal) || startK.After(completed.at) || !timerK.retransmitAt.IsZero() || !timerK.timeoutAt.IsZero() {
				t.Fatalf("completed deadlines = %+v; want K armed with T4 between final send %s and owner notification %s", timerK, sentFinal, completed.at)
			}
			requireTransactionIndexHit(t, e, initial.Key, TransactionCompleted)
			reply(exchange.final)
			reply(100)
			// A later unmatched request on the same UDP reader proves both
			// matching responses above have already traversed the transaction stage.
			writeEndpointUDPTest(t, peer, tr.LocalAddr(), transactionIndexRequest(
				"OPTIONS", "z9hG4bK-client-barrier", addr.String(), "b", "", "after-duplicate", 49))
			if id := endpointAwait(t, barrier); id != "after-duplicate" {
				t.Fatalf("receive dispatch barrier = %q", id)
			}
			if got := tx.Info(); got.Key != initial.Key || got.State != TransactionCompleted || got.StatusCode != exchange.final {
				t.Fatalf("duplicate final or late 100 changed client state = %+v", got)
			}
			if now := nonInviteClientTimers(e, tx); !now.completeAt.Equal(timerK.completeAt) || !now.retransmitAt.IsZero() || !now.timeoutAt.IsZero() {
				t.Fatalf("duplicate response changed completed deadlines: initial %+v, now %+v", timerK, now)
			}
			select {
			case early := <-events:
				t.Fatalf("unexpected callback before normal K retirement = %+v", early)
			default:
			}
			terminal := endpointAwait(t, events)
			requireNonInviteClientState(t, terminal, initial.Key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, exchange.final)
			if terminal.at.Before(timerK.completeAt) {
				t.Fatalf("UDP K retired at %s before the original deadline %s", terminal.at, timerK.completeAt)
			}
			requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, exchange.final)
			requireTransactionIndexMiss(t, e, initial.Key)
			endpointQuiet(t, events)
			requireEndpointUDPQuiet(t, peer)
		})
	}
}

func readNonInviteClientStreamMessage(t *testing.T, conn *net.TCPConn) []byte {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	wire := readBufferedSIPTestMessage(t, reader)
	if reader.Buffered() != 0 {
		t.Fatalf("read %d unexpected extra stream octets after the initial request", reader.Buffered())
	}
	return wire
}

func readBufferedSIPTestMessage(t *testing.T, reader *bufio.Reader) []byte {
	t.Helper()
	var wire []byte
	var length int
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil {
			t.Fatalf("read request from stream: %v", err)
		}
		wire = append(wire, line...)
		if rest, ok := bytes.CutPrefix(line, []byte("Content-Length: ")); ok {
			length, err = strconv.Atoi(string(bytes.TrimSpace(rest)))
			if err != nil || length < 0 || length > 1024 {
				t.Fatalf("unexpected stream body length %q", rest)
			}
		}
		if bytes.Equal(line, []byte("\r\n")) {
			break
		}
		if len(wire) > 8192 {
			t.Fatal("stream request header section exceeded fixture bound")
		}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		t.Fatal(err)
	}
	return append(wire, body...)
}

func requireNonInviteClientTCPQuiet(t *testing.T, conn *net.TCPConn, interval time.Duration) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(interval)); err != nil {
		t.Fatal(err)
	}
	var octet [1]byte
	n, err := conn.Read(octet[:])
	var timeout net.Error
	if n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected stream data: %d bytes %q, error %v", n, octet[:n], err)
	}
}

func TestNonInviteClientTCPNoReplayAndZeroCompletionWait(t *testing.T) {
	timers := TransactionTimers{T1: 30 * time.Millisecond, T2: 60 * time.Millisecond, T4: 5 * time.Second, TD: 2 * time.Second}
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: timers})
	t.Cleanup(func() { _ = e.Close() })
	peer := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	addr := peer.Addr().(*net.TCPAddr).AddrPort()
	pub := PublishedAddress{Host: "reliable-client.example.test", Port: 5077}
	connected := make(chan tcpStateObservation, 8)
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{Published: pub, StateHandler: tcpStateObserver(connected)})
	tr, err := e.AcquireTCP(addr, TCPAcquireOptions{})
	if tr == nil || err != nil {
		t.Fatalf("acquire TCP for client transaction = %v, %v", tr, err)
	}
	defer tr.Release()
	raw := tcpEndpointRawAccept(t, peer)
	requireTCPState(t, connected, TransportStateConnected, StreamOutbound)
	events := make(chan nonInviteClientObservation, 8)
	body := []byte{'t', 0, 'p'}
	tx, out := newNonInviteClientTransaction(t, e, addr, body, events)
	initial := tx.Info()
	result, pending, err := tx.SendRequest(t.Context(), out, tr, netip.AddrPort{}, nonInviteClientOptions(events))
	if err != nil || (pending && result != (TransportSendResult{})) || out.Message() != nil {
		t.Fatalf("reliable client send = %+v, pending %t, %v", result, pending, err)
	}
	wire := readNonInviteClientStreamMessage(t, raw)
	requireNonInviteClientWire(t, e, wire, initial.Branch, pub, "TCP", sip.ViaRPortAbsent, body)
	requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	requireNonInviteClientTCPQuiet(t, raw, 3*timers.T1)
	const id = "stateless@example.test"
	tcpEndpointRawWrite(t, raw, nonInviteClientResponseWire(100, wire, id))
	requireNonInviteClientResponse(t, events, initial.Key, TransactionCalling, TransactionProceeding, 100, id)
	requireNonInviteClientTCPQuiet(t, raw, 3*timers.T1)
	tcpEndpointRawWrite(t, raw, nonInviteClientResponseWire(403, wire, id))
	completed := requireNonInviteClientResponse(t, events, initial.Key, TransactionProceeding, TransactionCompleted, 403, id)
	terminal := endpointAwait(t, events)
	requireNonInviteClientState(t, terminal, initial.Key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 403)
	if elapsed := terminal.at.Sub(completed.at); elapsed >= timers.T4 {
		t.Fatalf("TCP cleanup waited %s; want immediate eligibility despite configured T4=%s", elapsed, timers.T4)
	}
	requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 403)
	requireTransactionIndexMiss(t, e, initial.Key)
	requireNonInviteClientTCPQuiet(t, raw, 40*time.Millisecond)
	endpointQuiet(t, events)
}

type nonInviteClientTimerSnapshot struct {
	retransmitAt time.Time
	timeoutAt    time.Time
	completeAt   time.Time
	interval     time.Duration
	repeats      int
}

func nonInviteClientTimers(e *Endpoint, tx *Transaction) nonInviteClientTimerSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := tx.record.client
	return nonInviteClientTimerSnapshot{c.RetransmitAt, c.TimeoutAt, c.CompleteAt, c.Interval, c.Retransmissions}
}

func awaitNonInviteClientReplay(t *testing.T, e *Endpoint, tx *Transaction, repeats int) nonInviteClientTimerSnapshot {
	t.Helper()
	deadline := time.NewTimer(endpointTestWait)
	defer deadline.Stop()
	for {
		current := nonInviteClientTimers(e, tx)
		if current.repeats >= repeats {
			return current
		}
		select {
		case <-deadline.C:
			t.Fatalf("replay timer recorded %d repetitions; expected at least %d", current.repeats, repeats)
		default:
			runtime.Gosched()
		}
	}
}

func TestNonInviteClientUDPFrozenReplayAndTimerEIntervals(t *testing.T) {
	profile := TransactionTimers{T1: 60 * time.Millisecond, T2: 240 * time.Millisecond, T4: 30 * time.Millisecond, TD: 2 * time.Second}
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	addr := udpEndpointTestAddr(peer)
	events := make(chan nonInviteClientObservation, 12)
	tx, out := newNonInviteClientTransaction(t, e, addr, nil, events)
	id := tx.Info()
	counted := []byte{'e', 0, 'r', 0, 'y'}
	var writerCalls, beforeHooks, encodedHooks atomic.Int32
	body, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, sip.ApplicationBody{
		MaxBytes:    len(counted),
		HasMaxBytes: true,
		Write: func(dst []byte) (int, error) {
			if writerCalls.Add(1) != 1 {
				return 0, errors.New("client body writer invoked for replay")
			}
			if len(dst) < len(counted) {
				return 0, io.ErrShortBuffer
			}
			return copy(dst, counted), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "client-replay-hook",
		TransmitRequest: func(*SendContext) error {
			beforeHooks.Add(1)
			return nil
		},
		EncodedRequest: func(*SendContext) error {
			encodedHooks.Add(1)
			return nil
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := nonInviteSendUDP(t, tx, out, tr, peer, ctx, nonInviteClientOptions(events))
	cancel() // Protocol replay belongs to the accepted transaction.
	requireNonInviteClientState(t, statelessInlineValue(t, events), id.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	requireNonInviteClientWire(t, e, first, id.Branch, tr.PublishedAddr(), "UDP", sip.ViaRPortBare, counted)
	initial := nonInviteClientTimers(e, tx)
	if initial.interval != profile.T1 || initial.timeoutAt.Sub(initial.retransmitAt) != profile.TD-profile.T1 {
		t.Fatalf("initial protocol deadlines = %+v; want E at T1 and F at TD from one start", initial)
	}

	checkReplay := func(repeat int, expected time.Duration) nonInviteClientTimerSnapshot {
		t.Helper()
		wire, from := readEndpointUDPTest(t, peer)
		if !bytes.Equal(wire, first) || from != tr.LocalAddr() {
			t.Fatalf("repeat %d from %v = %q; want exact initial %q from %v", repeat, from, wire, first, tr.LocalAddr())
		}
		snapshot := awaitNonInviteClientReplay(t, e, tx, repeat)
		if snapshot.repeats != repeat || snapshot.interval != expected || !snapshot.timeoutAt.Equal(initial.timeoutAt) || snapshot.retransmitAt.IsZero() {
			t.Fatalf("replay %d timer state = %+v; want next interval %s and original F deadline %s", repeat, snapshot, expected, initial.timeoutAt)
		}
		return snapshot
	}
	checkReplay(1, 2*profile.T1)
	atCap := checkReplay(2, profile.T2)
	const callID = "stateless@example.test"
	reply := func(status int) {
		writeEndpointUDPTest(t, peer, tr.LocalAddr(), nonInviteClientResponseWire(status, first, callID))
	}
	reply(100)
	requireNonInviteClientResponse(t, events, id.Key, TransactionCalling, TransactionProceeding, 100, callID)
	proceeding := nonInviteClientTimers(e, tx)
	if !proceeding.timeoutAt.Equal(initial.timeoutAt) || !proceeding.retransmitAt.Equal(atCap.retransmitAt) {
		t.Fatalf("provisional moved E or F: before %+v after %+v", atCap, proceeding)
	}
	checkReplay(3, profile.T2)
	checkReplay(4, profile.T2)
	reply(200)
	requireNonInviteClientResponse(t, events, id.Key, TransactionProceeding, TransactionCompleted, 200, callID)
	requireNonInviteClientState(t, endpointAwait(t, events), id.Key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 200)
	requireNonInviteClientState(t, endpointAwait(t, events), id.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 200)
	if writerCalls.Load() != 1 || beforeHooks.Load() != 1 || encodedHooks.Load() != 1 {
		t.Fatalf("initial send and four replays invoked writer %d times, pre-hook %d times, encoded hook %d times",
			writerCalls.Load(), beforeHooks.Load(), encodedHooks.Load())
	}
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, peer)
}

func TestNonInviteClientUDPTimeoutAndRetryLimit(t *testing.T) {
	for _, test := range []struct {
		name      string
		profile   TransactionTimers
		repeats   int
		limit     int
		provision bool
	}{
		{
			name: "F-original-TD-after-provisional", profile: TransactionTimers{
				T1: 65 * time.Millisecond, T2: 250 * time.Millisecond, T4: time.Second, TD: 460 * time.Millisecond,
			}, repeats: 2, provision: true,
		},
		{
			name: "cap-two-replays-before-F", profile: TransactionTimers{
				T1: 45 * time.Millisecond, T2: 120 * time.Millisecond, T4: time.Second, TD: 900 * time.Millisecond,
			}, repeats: 2, limit: 2,
		},
		{
			name: "F-before-E-at-same-deadline", profile: TransactionTimers{
				T1: 85 * time.Millisecond, T2: 200 * time.Millisecond, T4: time.Second, TD: 85 * time.Millisecond,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: test.profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			events := make(chan nonInviteClientObservation, 10)
			tx, out := newNonInviteClientTransaction(t, e, udpEndpointTestAddr(peer), nil, events)
			initial := tx.Info()
			options := nonInviteClientOptions(events)
			options.MaxRetransmissions = test.limit
			first := nonInviteSendUDP(t, tx, out, tr, peer, t.Context(), options)
			requireNonInviteClientState(t, statelessInlineValue(t, events), initial.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
			timing := nonInviteClientTimers(e, tx)
			if timing.timeoutAt.Sub(timing.retransmitAt) != test.profile.TD-test.profile.T1 {
				t.Fatalf("original F deadline = %s; E deadline %s, expected TD %s independently of T1 %s",
					timing.timeoutAt, timing.retransmitAt, test.profile.TD, test.profile.T1)
			}
			previous := TransactionCalling
			if test.provision {
				const id = "stateless@example.test"
				writeEndpointUDPTest(t, peer, tr.LocalAddr(), nonInviteClientResponseWire(100, first, id))
				requireNonInviteClientResponse(t, events, initial.Key, TransactionCalling, TransactionProceeding, 100, id)
				if got := nonInviteClientTimers(e, tx); !got.timeoutAt.Equal(timing.timeoutAt) || !got.retransmitAt.Equal(timing.retransmitAt) {
					t.Fatalf("100 moved an existing client deadline: initial %+v, now %+v", timing, got)
				}
				previous = TransactionProceeding
			}
			for i := range test.repeats {
				wire, from := readEndpointUDPTest(t, peer)
				if !bytes.Equal(wire, first) || from != tr.LocalAddr() {
					t.Fatalf("before timeout replay %d = %q from %v; want same request", i+1, wire, from)
				}
			}
			var wantDeadline time.Time
			if test.limit != 0 {
				wantDeadline = awaitNonInviteClientReplay(t, e, tx, test.limit).retransmitAt
			} else {
				wantDeadline = timing.timeoutAt
			}
			timeout := endpointAwait(t, events)
			requireNonInviteClientState(t, timeout, initial.Key, TransactionProtocolTimer, previous, TransactionTerminated, 408)
			if timeout.event.Receive != nil || timeout.associated || timeout.at.Before(wantDeadline) {
				t.Fatalf("timeout was delivered before its due time %s or carried a response: %+v", wantDeadline, timeout)
			}
			if test.limit != 0 && !timeout.at.Before(timing.timeoutAt) {
				t.Fatalf("retry limit did not independently expire before F: timeout %s, F %s", timeout.at, timing.timeoutAt)
			}
			requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 408)
			requireTransactionIndexMiss(t, e, initial.Key)
			endpointQuiet(t, events)
			requireEndpointUDPQuiet(t, peer)
		})
	}
}

func TestNonInviteClientTCPTimeoutLeavesNoWireResponse(t *testing.T) {
	profile := TransactionTimers{T1: 20 * time.Millisecond, T2: 40 * time.Millisecond, T4: time.Second, TD: 300 * time.Millisecond}
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
	t.Cleanup(func() { _ = e.Close() })
	peer := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
	addr := peer.Addr().(*net.TCPAddr).AddrPort()
	connected := make(chan tcpStateObservation, 8)
	startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(connected)})
	tr, err := e.AcquireTCP(addr, TCPAcquireOptions{})
	if tr == nil || err != nil {
		t.Fatalf("acquire TCP for timeout fixture = %v, %v", tr, err)
	}
	defer tr.Release()
	raw := tcpEndpointRawAccept(t, peer)
	requireTCPState(t, connected, TransportStateConnected, StreamOutbound)
	events := make(chan nonInviteClientObservation, 8)
	tx, out := newNonInviteClientTransaction(t, e, addr, nil, events)
	id := tx.Info()
	if _, _, err := tx.SendRequest(t.Context(), out, tr, addr, nonInviteClientOptions(events)); err != nil {
		t.Fatal(err)
	}
	initialWire := readNonInviteClientStreamMessage(t, raw)
	requireNonInviteClientWire(t, e, initialWire, id.Branch, tr.PublishedAddr(), "TCP", sip.ViaRPortAbsent, nil)
	started := endpointAwait(t, events)
	requireNonInviteClientState(t, started, id.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	first := nonInviteClientTimers(e, tx)
	if !first.retransmitAt.IsZero() || first.timeoutAt.IsZero() {
		t.Fatalf("TCP client timers = %+v; want F only", first)
	}
	const callID = "stateless@example.test"
	tcpEndpointRawWrite(t, raw, nonInviteClientResponseWire(100, initialWire, callID))
	requireNonInviteClientResponse(t, events, id.Key, TransactionCalling, TransactionProceeding, 100, callID)
	if now := nonInviteClientTimers(e, tx); !now.timeoutAt.Equal(first.timeoutAt) || !now.retransmitAt.IsZero() {
		t.Fatalf("100 changed TCP deadline: old %+v, new %+v", first, now)
	}
	timeout := endpointAwait(t, events)
	requireNonInviteClientState(t, timeout, id.Key, TransactionProtocolTimer, TransactionProceeding, TransactionTerminated, 408)
	if timeout.at.Before(first.timeoutAt) || timeout.event.Receive != nil {
		t.Fatalf("TCP local timeout occurred before original deadline %s or had a response: %+v", first.timeoutAt, timeout)
	}
	requireNonInviteClientState(t, endpointAwait(t, events), id.Key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 408)
	requireTransactionIndexMiss(t, e, id.Key)
	endpointQuiet(t, events)
	requireNonInviteClientTCPQuiet(t, raw, 40*time.Millisecond)
}

func TestNonInviteClientTimerProfileUpdatesAndRegistrationSnapshot(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	defaults := TransactionTimers{T1: 500 * time.Millisecond, T2: 4 * time.Second, T4: 5 * time.Second, TD: 32 * time.Second}
	if got := e.TransactionTimers(); got != defaults {
		t.Fatalf("transaction timer defaults = %+v; want %+v", got, defaults)
	}
	first := TransactionTimers{T1: 120 * time.Millisecond, T2: 200 * time.Millisecond, T4: 30 * time.Millisecond, TD: 540 * time.Millisecond}
	if err := e.SetTransactionTimers(first); err != nil {
		t.Fatal(err)
	}
	if err := e.SetTransactionTimers(TransactionTimers{T1: 300 * time.Millisecond, TD: time.Second}); err == nil || e.TransactionTimers() != first {
		t.Fatalf("invalid update = %v; effective profile %+v; want unchanged %+v", err, e.TransactionTimers(), first)
	}
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	addr := udpEndpointTestAddr(peer)
	events := make(chan nonInviteClientObservation, 12)
	old, oldOut := newNonInviteClientTransaction(t, e, addr, nil, events)
	if err := e.SetTransactionTimers(TransactionTimers{T1: 160 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	second := first
	second.T1 = 160 * time.Millisecond
	if got := e.TransactionTimers(); got != second || got.TD != first.TD {
		t.Fatalf("partial timer profile update = %+v; want %+v", got, second)
	}
	if err := e.SetTransactionTimers(TransactionTimers{TD: -time.Second}); err == nil || e.TransactionTimers() != second {
		t.Fatalf("negative timer update = %v; effective profile %+v; want unaffected %+v", err, e.TransactionTimers(), second)
	}
	fresh, freshOut := newNonInviteClientTransaction(t, e, addr, nil, events)
	for _, test := range []struct {
		tr       *Transaction
		out      *SendContext
		expected TransactionTimers
	}{
		{tr: old, out: oldOut, expected: first},
		{tr: fresh, out: freshOut, expected: second},
	} {
		key := test.tr.Info().Key
		nonInviteSendUDP(t, test.tr, test.out, tr, peer, t.Context(), nonInviteClientOptions(events))
		requireNonInviteClientState(t, statelessInlineValue(t, events), key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
		timing := nonInviteClientTimers(e, test.tr)
		if timing.interval != test.expected.T1 || timing.timeoutAt.Sub(timing.retransmitAt) != test.expected.TD-test.expected.T1 {
			t.Fatalf("registered transaction timers = %+v; want captured profile %+v", timing, test.expected)
		}
		if err := test.tr.Terminate(487); err != nil {
			t.Fatal(err)
		}
		requireNonInviteClientState(t, statelessInlineValue(t, events), key, TransactionLocalTermination, TransactionCalling, TransactionTerminated, 487)
		requireNonInviteClientState(t, statelessInlineValue(t, events), key, TransactionLocalTermination, TransactionTerminated, TransactionDestroyed, 487)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.SetTransactionTimers(first); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("timer update after endpoint close = %v", err)
	}
}

func TestNonInviteClientAdmissionRejectionPreservesPreparedReference(t *testing.T) {
	for _, test := range []struct {
		name      string
		budget    int
		limit     int
		wrongCSeq bool
	}{
		{name: "negative-repeat-limit", limit: -1},
		{name: "edited-cseq-in-transmit-hook", wrongCSeq: true},
		{name: "replay-quota-before-wire", budget: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{TransactionReplayBytes: test.budget}})
			t.Cleanup(func() { _ = e.Close() })
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			events := make(chan nonInviteClientObservation, 4)
			tx, out := newNonInviteClientTransaction(t, e, udpEndpointTestAddr(peer), []byte{'x', 0}, events)
			if test.wrongCSeq {
				other := preparationHeader(t, "CSeq", []byte("38 OPTIONS"))
				registerEndpointDispatchTest(t, e, Module{Name: "edit-transaction-identity", TransmitRequest: func(view *SendContext) error {
					m := view.Message()
					index, _, present := m.FindHeaderByType(sip.HeaderCSeq, 0)
					if !present {
						return errors.New("prepared client request lost CSeq")
					}
					return m.ReplaceHeader(index, other)
				}})
			}
			original := out.Message()
			held := out.Retain()
			if held == nil {
				t.Fatal("could not obtain independent request handle")
			}
			defer held.Release()
			options := nonInviteClientOptions(events)
			options.MaxRetransmissions = test.limit
			result, pending, err := tx.SendRequest(t.Context(), out, tr, udpEndpointTestAddr(peer), options)
			if err == nil || pending || result != (TransportSendResult{}) || out.Message() != original || held.Message() != original || tx.Info().State != TransactionNull {
				t.Fatalf("rejected client send = %+v, pending %t, %v; caller owns original %t, retained owns original %t, state %v",
					result, pending, err, out.Message() == original, held.Message() == original, tx.Info().State)
			}
			endpointQuiet(t, events)
			requireEndpointUDPQuiet(t, peer)
		})
	}
}

func TestNonInviteClientReplayRejectsReplacementUDPSocket(t *testing.T) {
	profile := TransactionTimers{T1: 120 * time.Millisecond, T2: 240 * time.Millisecond, T4: time.Second, TD: 2 * time.Second}
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	originalLocal := tr.LocalAddr()
	originalPub := tr.PublishedAddr()
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	replacementLocal := udpEndpointTestAddr(replacement)
	addr := udpEndpointTestAddr(peer)
	out := statelessRequestFixture(t, e, "sip:"+addr.String(), []byte{'b', 0})
	events := make(chan nonInviteClientObservation, 8)
	restarted := make(chan error, 1)
	tx, err := e.NewClientTransaction(out, func(tx *Transaction, event TransactionEvent) {
		nonInviteClientOwner(events)(tx, event)
		if event.Kind != TransactionTransmit {
			return
		}
		// Replace the UDP binding while the initial transmit owner holds the
		// transaction lane. A due Timer E cannot replay until this returns.
		if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
			restarted <- err
			return
		}
		restarted <- tr.RestartUDP(UDPRestartOptions{Socket: replacement})
	})
	if tx == nil || err != nil {
		t.Fatalf("register replay binding transaction = %v, %v", tx, err)
	}
	defer tx.Release()
	info := tx.Info()
	options := nonInviteClientOptions(events)
	result, pending, err := tx.SendRequest(t.Context(), out, tr, addr, options)
	if err != nil || pending || out.Message() != nil {
		t.Fatalf("initial UDP transmission = %+v, pending %t, %v; submitted owned %t", result, pending, err, out.Message() != nil)
	}
	if err := statelessInlineValue(t, restarted); err != nil {
		t.Fatal(err)
	}
	if current := tr.LocalAddr(); current != replacementLocal || current == originalLocal {
		t.Fatalf("UDP restart local address = %v; want replacement %v distinct from %v", current, replacementLocal, originalLocal)
	}
	first, from := readEndpointUDPTest(t, peer)
	requireStatelessPositiveCount(t, result, first)
	requireNonInviteClientWire(t, e, first, info.Branch, originalPub, "UDP", sip.ViaRPortBare, []byte{'b', 0})
	if from != originalLocal {
		t.Fatalf("initial request came from %v; want original UDP socket %v", from, originalLocal)
	}
	requireNonInviteClientState(t, statelessInlineValue(t, events), info.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	failed := endpointAwait(t, events)
	requireNonInviteClientState(t, failed, info.Key, TransactionTransportFailure, TransactionCalling, TransactionTerminated, 0)
	if !errors.Is(failed.event.Err, ErrTransportUnavailable) || failed.event.Receive != nil {
		t.Fatalf("replay on replaced UDP binding = %+v; want local transport failure without SIP response", failed)
	}
	requireNonInviteClientState(t, endpointAwait(t, events), info.Key, TransactionTransportFailure, TransactionTerminated, TransactionDestroyed, 0)
	requireTransactionIndexMiss(t, e, info.Key)
	endpointQuiet(t, events)
	requireEndpointUDPQuiet(t, peer)
}

func TestNonInviteClientRetirementCancelsQueuedTCPRequest(t *testing.T) {
	for _, finish := range []string{"timer-F", "local-termination", "early-final"} {
		t.Run(finish, func(t *testing.T) {
			profile := TransactionTimers{T1: 40 * time.Millisecond, T2: 80 * time.Millisecond, T4: time.Second, TD: 2 * time.Second}
			if finish == "timer-F" {
				profile.TD = 150 * time.Millisecond
			}
			e := newEndpointTest(t, Config{
				EnableTransactions: true, TransactionTimers: profile,
				Limits: EndpointLimits{TransportOperations: 1},
			})
			t.Cleanup(func() { _ = e.Close() })
			peer := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
			addr := peer.Addr().(*net.TCPAddr).AddrPort()
			entered := make(chan struct{})
			unblock := make(chan struct{})
			releaseGate := sync.OnceFunc(func() { close(unblock) })
			defer releaseGate()
			startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: func(_ *Transport, event TransportStateEvent) {
				if event == TransportStateConnected {
					close(entered)
					<-unblock
				}
			}})
			tr, err := e.AcquireTCP(addr, TCPAcquireOptions{})
			if tr == nil || err != nil {
				t.Fatalf("acquire client TCP with held publication = %v, %v", tr, err)
			}
			defer tr.Release()
			raw := tcpEndpointRawAccept(t, peer)
			endpointAwait(t, entered)

			events := make(chan nonInviteClientObservation, 8)
			tx, out := newNonInviteClientTransaction(t, e, addr, []byte{'s', 0}, events)
			initial := tx.Info()
			released := make(chan struct{}, 1)
			if _, ok := out.shared.resource.AddCleanup(func() { released <- struct{}{} }); !ok {
				t.Fatal("could not observe final release of the submitted request")
			}
			result, pending, err := tx.SendRequest(t.Context(), out, tr, addr, nonInviteClientOptions(events))
			if err != nil || !pending || result != (TransportSendResult{}) || out.Message() != nil {
				t.Fatalf("request queued behind Connected hook = %+v, pending %t, %v; submitted owned %t", result, pending, err, out.Message() != nil)
			}
			requireNonInviteClientState(t, statelessInlineValue(t, events), initial.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
			endpointQuiet(t, released)

			kind, from, status := TransactionProtocolTimer, TransactionCalling, 408
			switch finish {
			case "local-termination":
				kind, status = TransactionLocalTermination, 487
				if err := tx.Terminate(status); err != nil {
					t.Fatal(err)
				}
			case "early-final":
				from, status = TransactionCompleted, 200
				wire := transactionIndexResponse("OPTIONS", initial.Branch, tr.PublishedAddr().Host, "stateless@example.test", 37)
				wire = bytes.Replace(wire, []byte("Via: SIP/2.0/UDP"), []byte("Via: SIP/2.0/TCP"), 1)
				in := transactionIndexReceived(t, e, wire)
				if !e.receiveTransaction(in) {
					t.Fatal("already matched early final was not consumed")
				}
				requireNonInviteClientResponse(t, events, initial.Key, TransactionCalling, TransactionCompleted, status, "stateless@example.test")
			}
			requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, kind, from, TransactionTerminated, status)
			requireNonInviteClientState(t, endpointAwait(t, events), initial.Key, kind, TransactionTerminated, TransactionDestroyed, status)
			requireTransactionIndexMiss(t, e, initial.Key)
			endpointAwait(t, released)

			// A second independent send proves the canceled request returned
			// its transport slot even though the TCP writer remains gated.
			followUp := preparedEndpointTCP(t, e, "request-after-retirement")
			defer func() {
				if followUp.Message() != nil {
					followUp.Release()
				}
			}()
			expected := encodePrepared(t, followUp.Message())
			capacityDeadline := time.NewTimer(endpointTestWait)
			defer capacityDeadline.Stop()
			for {
				result, pending, err = tr.Send(t.Context(), followUp, addr, nil)
				if !errors.Is(err, ErrEndpointCapacity) {
					break
				}
				select {
				case <-capacityDeadline.C:
					t.Fatal("canceled request retained its transport operation slot")
				default:
					runtime.Gosched()
				}
			}
			if err != nil || !pending || result != (TransportSendResult{}) || followUp.Message() != nil {
				t.Fatalf("follow-up admission = %+v, pending %t, %v, submitted owned %t", result, pending, err, followUp.Message() != nil)
			}
			releaseGate()
			requireEndpointTCPWire(t, raw, expected)
			requireNonInviteClientTCPQuiet(t, raw, 40*time.Millisecond)
			endpointQuiet(t, events)
			endpointQuiet(t, released)
		})
	}
}

func TestNonInviteClientInitialViaSelectionRejectsUDPGenerationChange(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	oldPublication := PublishedAddress{Host: "initial-generation.example.test", Port: 5075}
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{Published: oldPublication})
	oldLocal := tr.LocalAddr()
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	replacementLocal := udpEndpointTestAddr(replacement)
	newPublication := PublishedAddress{Host: "replacement-generation.example.test", Port: 5096}

	events := make(chan nonInviteClientObservation, 3)
	tx, out := newNonInviteClientTransaction(t, e, peerAddr, nil, events)
	record := tx.record
	request := out.Message()
	branch := tx.Info().Branch
	hold, err := record.claimClientTransactionSend()
	if err != nil {
		t.Fatal(err)
	}
	defer record.releaseEventLane(hold)
	selected, target, err := record.holdClientTransactionTransport(tr, peerAddr)
	if selected == nil || err != nil || target != peerAddr {
		t.Fatalf("initial UDP selection = %v, %v, %v", selected, target, err)
	}
	defer selected.Release()
	if got := selected.PublishedAddr(); got != oldPublication {
		t.Fatalf("initial selection publication = %+v; want %+v", got, oldPublication)
	}
	if err := writeRequestViaWithBranch(request, selected.Info(), selected.PublishedAddr(), false, []byte(branch)); err != nil {
		t.Fatal(err)
	}
	statelessWireVia(t, encodePrepared(t, request), "UDP", oldPublication.Host, oldPublication.Port, sip.ViaRPortBare)

	// Reproduce a restart after using the original publication in Via and
	// before committing the selected UDP send.
	if err := tr.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := tr.RestartUDP(UDPRestartOptions{Socket: replacement, Published: &newPublication}); err != nil {
		t.Fatal(err)
	}
	if got := tr.LocalAddr(); got != replacementLocal || got == oldLocal || tr.PublishedAddr() != newPublication {
		t.Fatalf("replacement UDP socket local=%v publication=%+v; want local=%v publication=%+v", got, tr.PublishedAddr(), replacementLocal, newPublication)
	}

	writeDone := make(chan TransportSendResult, 1)
	result, pending, replay, err := record.sendPrepared(t.Context(), out, selected, target, true, func(result TransportSendResult) { writeDone <- result })
	defer replay.release()
	if !errors.Is(err, ErrTransportUnavailable) || pending || result != (TransportSendResult{}) || replay != nil || out.Message() != request || tx.Info().State != TransactionNull {
		t.Errorf("initial send with stale UDP selection = %+v, pending %t, %v, replay=%v; prepared reference retained %t, state %v",
			result, pending, err, replay != nil, out.Message() == request, tx.Info().State)
	}
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, writeDone)
	endpointQuiet(t, events)
}
