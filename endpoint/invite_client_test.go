package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

type inviteClientTestPeer struct {
	transport    *Transport
	address      netip.AddrPort
	read         func() []byte
	write        func([]byte)
	requireQuiet func()
}

func newInviteClientTestPeer(t *testing.T, e *Endpoint, reliable bool) inviteClientTestPeer {
	t.Helper()
	if reliable {
		listener := tcpEndpointRawListener(t, "tcp4", tcpEndpointTestBind)
		address := listener.Addr().(*net.TCPAddr).AddrPort()
		connected := make(chan tcpStateObservation, 8)
		startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{StateHandler: tcpStateObserver(connected)})
		transport, err := e.AcquireTCP(address, TCPAcquireOptions{})
		if transport == nil || err != nil {
			t.Fatalf("acquire TCP for INVITE client = %v, %v", transport, err)
		}
		t.Cleanup(transport.Release)
		raw := tcpEndpointRawAccept(t, listener)
		requireTCPState(t, connected, TransportStateConnected, StreamOutbound)
		return inviteClientTestPeer{
			transport:    transport,
			read:         func() []byte { return readNonInviteClientStreamMessage(t, raw) },
			write:        func(wire []byte) { tcpEndpointRawWrite(t, raw, wire) },
			requireQuiet: func() { requireNonInviteClientTCPQuiet(t, raw, 25*time.Millisecond) },
		}
	}
	raw := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	return inviteClientTestPeer{
		transport: transport, address: udpEndpointTestAddr(raw),
		read: func() []byte {
			wire, from := readEndpointUDPTest(t, raw)
			if from != transport.LocalAddr() {
				t.Fatalf("INVITE client packet from %v; want %v", from, transport.LocalAddr())
			}
			return wire
		},
		write:        func(wire []byte) { writeEndpointUDPTest(t, raw, transport.LocalAddr(), wire) },
		requireQuiet: func() { requireEndpointUDPQuiet(t, raw) },
	}
}

type inviteClientTestEvent struct {
	kind          TransactionEventKind
	previous      TransactionState
	info          TransactionInfo
	status        int
	err           error
	response      bool
	matched       bool
	callID, toTag string
	at            time.Time
}

func captureInviteClientTestEvent(tx *Transaction, in *ReceiveContext) inviteClientTestEvent {
	event := inviteClientTestEvent{info: tx.Info(), at: time.Now()}
	if in == nil {
		return event
	}
	event.matched = in.Transaction() == tx
	event.callID = transactionIndexCallID(in)
	if message, ok := in.Message().(*sip.Message); ok {
		event.status = message.StatusCode()
		if _, to, ok := message.FindHeaderByType(sip.HeaderTo, 0); ok {
			if addr, ok := to.Address(); ok {
				tag, _ := addr.Tag()
				event.toTag = string(tag)
			}
		}
	}
	return event
}

type inviteClientTestTransaction struct {
	tx      *Transaction
	out     *SendContext
	events  chan inviteClientTestEvent
	options InviteClientOptions
	initial TransactionInfo
	callID  string
}

func newInviteClientTestTransaction(t *testing.T, e *Endpoint, label string) inviteClientTestTransaction {
	t.Helper()
	spec := preparationRequest(t)
	spec.Method = preparationMethod(t, []byte("INVITE"))
	spec.TargetText = []byte("sip:invite-target.example.test")
	spec.CallIDText = []byte(label + "@invite-client.example.test")
	spec.CSeq, spec.HasCSeq = 81, true
	spec.TextBody = []byte{'a', 0, 'b'}
	out := preparationSend(t, e, spec)
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	events := make(chan inviteClientTestEvent, 20)
	tx, err := e.NewInviteClientTransaction(out, func(tx *Transaction, event TransactionEvent) {
		got := captureInviteClientTestEvent(tx, event.Receive)
		got.kind, got.previous, got.status, got.err = event.Kind, event.Previous, event.StatusCode, event.Err
		events <- got
	})
	if err != nil || tx == nil || out.Message() == nil {
		t.Fatalf("register INVITE client = %v, %v, caller live %t", tx, err, out.Message() != nil)
	}
	t.Cleanup(tx.Release)
	initial := tx.Info()
	if initial.State != TransactionNull || initial.Role != TransactionClient ||
		string(initial.Method.Token()) != "INVITE" || initial.CSeq != 81 || initial.Branch == "" {
		t.Fatalf("registered INVITE transaction = %+v; want Null with original identity", initial)
	}
	return inviteClientTestTransaction{
		tx: tx, out: out, events: events, initial: initial, callID: string(spec.CallIDText),
		options: InviteClientOptions{OnResponse: func(tx *Transaction, in *ReceiveContext) {
			got := captureInviteClientTestEvent(tx, in)
			got.response = true
			events <- got
		}},
	}
}

func (x inviteClientTestTransaction) requireState(t *testing.T, got inviteClientTestEvent, kind TransactionEventKind, before, state TransactionState, status int) {
	t.Helper()
	if got.response || got.kind != kind || got.previous != before || got.info.Key != x.initial.Key ||
		got.info.State != state || got.info.StatusCode != status || got.status != status {
		t.Fatalf("INVITE owner event = %+v; want %v %v → %v, status %d and original key",
			got, kind, before, state, status)
	}
}

func (x inviteClientTestTransaction) requireReceived(t *testing.T, previous, state TransactionState, status int, tag string) inviteClientTestEvent {
	t.Helper()
	got := endpointAwait(t, x.events)
	if !got.response || got.info.Key != x.initial.Key || got.info.State != state ||
		got.info.StatusCode != status || got.status != status || !got.matched || got.callID != x.callID || got.toTag != tag {
		t.Fatalf("INVITE first response callback = %+v; want %d with committed %v and To tag %q", got, status, state, tag)
	}
	event := endpointAwait(t, x.events)
	x.requireState(t, event, TransactionReceive, previous, state, status)
	if event.err != nil || !event.matched || event.callID != x.callID || event.toTag != tag {
		t.Fatalf("INVITE owner receive event = %+v; want associated %d with To tag %q", event, status, tag)
	}
	return event
}

func (x inviteClientTestTransaction) requireRetired(t *testing.T, previous TransactionState, status int, wantErr error) {
	t.Helper()
	got := endpointAwait(t, x.events)
	x.requireState(t, got, TransactionProtocolTimer, previous, TransactionTerminated, status)
	if !errors.Is(got.err, wantErr) || got.matched {
		t.Fatalf("terminal event err %v, matched %t; want %v and no receive", got.err, got.matched, wantErr)
	}
	got = endpointAwait(t, x.events)
	x.requireState(t, got, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, status)
	if !errors.Is(got.err, wantErr) || got.matched {
		t.Fatalf("destruction event err %v, matched %t; want %v and no receive", got.err, got.matched, wantErr)
	}
}

func (x inviteClientTestTransaction) requireNoEvent(t *testing.T) {
	t.Helper()
	select {
	case event := <-x.events:
		t.Fatalf("unexpected INVITE event %+v", event)
	default:
	}
}

func (x inviteClientTestTransaction) submit(t *testing.T, peer inviteClientTestPeer) (*sip.Message, []byte, inviteClientTestEvent) {
	t.Helper()
	result, pending, err := x.tx.SendInvite(t.Context(), x.out, peer.transport, peer.address, x.options)
	if err != nil || (pending && result != (TransportSendResult{})) || x.out.Message() != nil {
		t.Fatalf("send INVITE = %+v, pending %t, %v; caller live %t", result, pending, err, x.out.Message() != nil)
	}
	wire := peer.read()
	if !pending {
		requireStatelessPositiveCount(t, result, wire)
	}
	event := endpointAwait(t, x.events)
	x.requireState(t, event, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	target, err := message.RequestTargetText()
	id, _ := preparedHeader(t, message, sip.HeaderCallID).CallID()
	via, _ := preparedHeader(t, message, sip.HeaderVia).Via()
	branch, _ := via.Branch()
	if err != nil || string(target) != "sip:invite-target.example.test" || string(id) != x.callID ||
		string(branch) != x.initial.Branch || string(message.Method().Token()) != "INVITE" || preparedCSeq(t, message) != 81 ||
		!bytes.Equal(message.Body().Bytes(), []byte{'a', 0, 'b'}) {
		t.Fatalf("sent INVITE identity or body differs from preparation: %q, err %v", wire, err)
	}
	return message, wire, event
}

func inviteClientTestReply(t *testing.T, peer inviteClientTestPeer, request *sip.Message, code int, tag string) {
	t.Helper()
	to := string(preparedHeader(t, request, sip.HeaderTo).Value())
	if tag != "" {
		to += ";tag=" + tag
	}
	peer.write([]byte(fmt.Sprintf(
		"SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\nContent-Length: 0\r\n\r\n",
		code, sip.DefaultReasonPhrase(code), preparedHeader(t, request, sip.HeaderVia).Value(),
		preparedHeader(t, request, sip.HeaderFrom).Value(), to, preparedHeader(t, request, sip.HeaderCallID).Value(),
		preparedHeader(t, request, sip.HeaderCSeq).Value())))
}

func inviteClientTestProfile() TransactionTimers {
	return TransactionTimers{T1: 3 * time.Second, T2: 5 * time.Second, T4: 2 * time.Second, TD: 20 * time.Second}
}

type inviteClientTestTimers struct {
	retransmit, timeout, retain time.Time
	interval                    time.Duration
}

func (x inviteClientTestTransaction) timers() inviteClientTestTimers {
	r := x.tx.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	return inviteClientTestTimers{r.invite.RetransmitAt, r.invite.TimeoutAt, r.invite.RetainUntil, r.invite.Interval}
}

func (x inviteClientTestTransaction) expireAt(t *testing.T, now time.Time) {
	t.Helper()
	r := x.tx.record
	e := r.endpoint
	e.mu.Lock()
	if err := r.waitEventLaneLocked(); err != nil {
		e.mu.Unlock()
		t.Fatalf("claim INVITE timer test lane = %v", err)
	}
	held := r.claimEventLaneLocked()
	e.mu.Unlock()
	defer r.releaseEventLane(held)
	r.expireInviteClient(now)
}

func requireInviteClientDeadline(t *testing.T, deadline, before, after time.Time, interval time.Duration) {
	t.Helper()
	start := deadline.Add(-interval)
	if start.Before(before) || start.After(after) {
		t.Errorf("deadline %s with interval %s implies start %s outside [%s, %s]", deadline, interval, start, before, after)
	}
}

func TestInviteClientAdmissionRejectionPreservesCallerReference(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	x := newInviteClientTestTransaction(t, e, "admission")
	peer := newInviteClientTestPeer(t, e, false)
	message := x.out.Message()
	ordinary := preparationSend(t, e, preparationRequest(t))
	t.Cleanup(ordinary.Release)
	if tx, err := e.NewInviteClientTransaction(ordinary, nil); tx != nil || !errors.Is(err, ErrInvalidTransaction) {
		if tx != nil {
			t.Cleanup(tx.Release)
		}
		t.Fatalf("register OPTIONS as INVITE transaction = %v, %v", tx, err)
	}
	if tx, err := e.NewClientTransaction(x.out, nil); tx != nil || !errors.Is(err, ErrInvalidTransaction) {
		if tx != nil {
			t.Cleanup(tx.Release)
		}
		t.Fatalf("register INVITE as ordinary transaction = %v, %v", tx, err)
	}
	if _, pending, err := x.tx.SendRequest(t.Context(), x.out, peer.transport, peer.address, TransactionClientOptions{}); pending || !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("ordinary submission on INVITE handle = pending %t, %v", pending, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, pending, err := x.tx.SendInvite(ctx, x.out, peer.transport, peer.address, x.options); pending || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled INVITE submission = pending %t, %v", pending, err)
	}
	if x.out.Message() != message || x.tx.Info().State != TransactionNull {
		t.Fatal("rejected submission consumed the message or changed the transaction state")
	}
	x.requireNoEvent(t)
	peer.requireQuiet()
	sibling := x.out.Retain()
	if sibling == nil {
		t.Fatal("could not retain sibling before accepted submission")
	}
	t.Cleanup(sibling.Release)
	x.submit(t, peer)
	if sibling.Message() != message {
		t.Fatal("accepted submission consumed the sibling reference")
	}
}

func TestInviteClientCallingTimersAndUncappedUDPReplay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reliable bool
	}{
		{name: "udp"},
		{name: "tcp", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, tc.reliable)
			x := newInviteClientTestTransaction(t, e, tc.name)
			sending := time.Now()
			_, original, calling := x.submit(t, peer)
			start := x.timers()
			requireInviteClientDeadline(t, start.timeout, sending, calling.at, 64*profile.T1)

			if tc.reliable {
				if !start.retransmit.IsZero() {
					t.Fatalf("TCP Calling scheduled periodic INVITE at %s", start.retransmit)
				}
				started := start.timeout.Add(-64 * profile.T1)
				for _, step := range []time.Duration{1, 3, 7, 15} {
					x.expireAt(t, started.Add(step*profile.T1))
				}
			} else {
				if start.interval != profile.T1 || start.timeout.Sub(start.retransmit) != 63*profile.T1 {
					t.Fatalf("initial UDP Timer A/B = %+v; want A after T1 and B after 64 T1", start)
				}
				x.expireAt(t, start.retransmit.Add(-time.Nanosecond))
				peer.requireQuiet()
				current := start
				for repeat := range 4 {
					x.expireAt(t, current.retransmit)
					if replay := peer.read(); !bytes.Equal(replay, original) {
						t.Fatalf("UDP retransmission %d did not preserve the original wire image", repeat+1)
					}
					next := x.timers()
					interval := profile.T1 << (repeat + 1)
					if next.interval != interval || next.retransmit.Sub(current.retransmit) != interval ||
						!next.timeout.Equal(start.timeout) {
						t.Fatalf("after UDP retransmission %d timers = %+v; want backoff %s and original B",
							repeat+1, next, interval)
					}
					current = next
				}
			}
			x.requireNoEvent(t)
			x.expireAt(t, start.timeout)
			x.requireRetired(t, TransactionCalling, 408, ErrTransactionTimeout)
			requireTransactionIndexMiss(t, e, x.initial.Key)
			peer.requireQuiet()
			x.requireNoEvent(t)
		})
	}
}

func TestInviteClientStopKeepsOriginalConfiguredCallingDeadline(t *testing.T) {
	profile := inviteClientTestProfile()
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	x := newInviteClientTestTransaction(t, e, "stop")
	x.options.UseConfiguredTimeouts = true
	submitting := time.Now()
	_, _, calling := x.submit(t, peer)
	initial := x.timers()
	requireInviteClientDeadline(t, initial.timeout, submitting, calling.at, profile.TD)
	if initial.retransmit.IsZero() {
		t.Fatal("UDP Calling never armed Timer A")
	}
	if err := x.tx.StopInviteRetransmissions(); err != nil {
		t.Fatalf("stop INVITE retransmissions = %v", err)
	}
	for _, step := range []time.Duration{0, profile.T1, 2 * profile.T1} {
		x.expireAt(t, initial.retransmit.Add(step))
	}
	now := x.timers()
	if !now.retransmit.IsZero() || !now.timeout.Equal(initial.timeout) || x.tx.Info().State != TransactionCalling {
		t.Fatalf("stop changed Calling state or original B: before %+v, after %+v", initial, now)
	}
	x.requireNoEvent(t)
	x.expireAt(t, initial.timeout)
	x.requireRetired(t, TransactionCalling, 408, ErrTransactionTimeout)
	requireTransactionIndexMiss(t, e, x.initial.Key)
	peer.requireQuiet()
}

func TestInviteClientConfiguredCallingTimerRunsThroughEndpointScheduler(t *testing.T) {
	profile := inviteClientTestProfile()
	profile.TD = 150 * time.Millisecond
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	x := newInviteClientTestTransaction(t, e, "scheduler")
	x.options.UseConfiguredTimeouts = true
	x.submit(t, peer)
	x.requireRetired(t, TransactionCalling, 408, ErrTransactionTimeout)
	requireTransactionIndexMiss(t, e, x.initial.Key)
	peer.requireQuiet()
}

func TestInviteClientProvisionalOrderStopsCallingTimers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		responses []int
	}{
		{name: "trying-then-ringing", responses: []int{100, 180}},
		{name: "early-session-progress", responses: []int{183}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			x := newInviteClientTestTransaction(t, e, "provisional")
			request, _, _ := x.submit(t, peer)
			calling := x.timers()
			previous := TransactionCalling
			for _, status := range tc.responses {
				tag := "early-peer"
				if status == 100 {
					tag = ""
				}
				inviteClientTestReply(t, peer, request, status, tag)
				x.requireReceived(t, previous, TransactionProceeding, status, tag)
				previous = TransactionProceeding
			}
			proceeding := x.timers()
			if !proceeding.timeout.IsZero() || !proceeding.retransmit.IsZero() || !proceeding.retain.IsZero() {
				t.Fatalf("provisional left Calling timers armed: %+v", proceeding)
			}
			for _, deadline := range []time.Time{calling.retransmit, calling.timeout} {
				x.expireAt(t, deadline)
			}
			requireTransactionIndexHit(t, e, x.initial.Key, TransactionProceeding)
			x.requireNoEvent(t)
			peer.requireQuiet()
		})
	}
}

func TestInviteClientProceedingDeadlineAndEarlierFinal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		finalFirst bool
	}{
		{name: "expires"},
		{name: "final-first", finalFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			x := newInviteClientTestTransaction(t, e, "proceeding-timeout")
			request, _, _ := x.submit(t, peer)
			if err := x.tx.SetInviteProceedingTimeout(6 * time.Second); !errors.Is(err, ErrTransactionState) {
				t.Fatalf("set Proceeding deadline in Calling = %v", err)
			}
			inviteClientTestReply(t, peer, request, 180, "ringing-peer")
			x.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "ringing-peer")
			for _, invalid := range []time.Duration{0, -time.Nanosecond} {
				if err := x.tx.SetInviteProceedingTimeout(invalid); !errors.Is(err, ErrInvalidTransaction) {
					t.Fatalf("set invalid Proceeding deadline %s = %v", invalid, err)
				}
			}
			const delay = 6 * time.Second
			start := time.Now()
			if err := x.tx.SetInviteProceedingTimeout(delay); err != nil {
				t.Fatalf("set Proceeding deadline = %v", err)
			}
			deadline := x.timers().timeout
			requireInviteClientDeadline(t, deadline, start, time.Now(), delay)
			x.expireAt(t, deadline.Add(-time.Nanosecond))
			x.requireNoEvent(t)
			if tc.finalFirst {
				inviteClientTestReply(t, peer, request, 486, "busy-peer")
				x.requireReceived(t, TransactionProceeding, TransactionCompleted, 486, "busy-peer")
				requireInviteClientACK(t, peer, "busy-peer")
				completed := x.timers()
				if !completed.timeout.IsZero() || !completed.retransmit.IsZero() || !completed.retain.After(deadline) {
					t.Fatalf("first final did not cancel its Proceeding deadline: %+v", completed)
				}
				x.expireAt(t, deadline)
				x.requireNoEvent(t)
				x.expireAt(t, completed.retain)
				x.requireRetired(t, TransactionCompleted, 486, nil)
			} else {
				x.expireAt(t, deadline)
				x.requireRetired(t, TransactionProceeding, 408, ErrTransactionTimeout)
			}
			requireTransactionIndexMiss(t, e, x.initial.Key)
			peer.requireQuiet()
		})
	}
}

func requireInviteClientACK(t *testing.T, peer inviteClientTestPeer, tag string) []byte {
	t.Helper()
	wire := peer.read()
	ack, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	if method := ack.Method().Token(); string(method) != "ACK" || preparedCSeq(t, ack) != 81 || preparedTag(t, ack, sip.HeaderTo) != tag {
		t.Fatalf("transaction acknowledgement has wrong method, CSeq or To tag: %q", wire)
	}
	return wire
}

func TestInviteClientFailureACKReplayAndTimerDRetention(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reliable   bool
		configured bool
	}{
		{name: "udp-standard"},
		{name: "udp-configured", configured: true},
		{name: "tcp-standard", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, tc.reliable)
			x := newInviteClientTestTransaction(t, e, "timer-d")
			snapshot := make(chan inviteClientTestTimers, 2)
			capture := x.options.OnResponse
			x.options.OnResponse = func(tx *Transaction, in *ReceiveContext) {
				snapshot <- x.timers()
				capture(tx, in)
			}
			x.options.UseConfiguredTimeouts = tc.configured
			request, _, _ := x.submit(t, peer)
			beforeReply := time.Now()
			inviteClientTestReply(t, peer, request, 486, "timer-d-peer")
			event := x.requireReceived(t, TransactionCalling, TransactionCompleted, 486, "timer-d-peer")
			ack := requireInviteClientACK(t, peer, "timer-d-peer")
			completed := endpointAwait(t, snapshot)
			if !completed.timeout.IsZero() || !completed.retransmit.IsZero() {
				t.Fatalf("final left Calling timers armed: %+v", completed)
			}
			if tc.reliable {
				if !completed.retain.IsZero() {
					t.Fatalf("reliable Timer D inserted a protocol wait: %+v", completed)
				}
			} else {
				delay := 32 * time.Second
				if tc.configured {
					delay = profile.TD
				}
				requireInviteClientDeadline(t, completed.retain, beforeReply, event.at, delay)
				x.expireAt(t, completed.retain.Add(-time.Nanosecond))
				requireTransactionIndexHit(t, e, x.initial.Key, TransactionCompleted)
				inviteClientTestReply(t, peer, request, 486, "timer-d-peer")
				if replay := requireInviteClientACK(t, peer, "timer-d-peer"); !bytes.Equal(ack, replay) {
					t.Fatal("a repeated UDP 486 changed the transaction ACK wire bytes")
				}
				if got := x.timers(); !got.retain.Equal(completed.retain) {
					t.Fatalf("duplicate 486 extended Timer D: %s to %s", completed.retain, got.retain)
				}
				x.requireNoEvent(t)
				x.expireAt(t, completed.retain)
			}
			x.requireRetired(t, TransactionCompleted, 486, nil)
			requireTransactionIndexMiss(t, e, x.initial.Key)
			peer.requireQuiet()
			x.requireNoEvent(t)
		})
	}
}

func TestInviteClientFailureACKRecoversWhenReplayCapacityReturns(t *testing.T) {
	const replayBudget = 4096
	e := newEndpointTest(t, Config{
		EnableTransactions: true,
		TransactionTimers:  inviteClientTestProfile(),
		Limits:             EndpointLimits{TransactionReplayBytes: replayBudget},
	})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	x := newInviteClientTestTransaction(t, e, "ack-capacity")
	request, _, _ := x.submit(t, peer)

	e.mu.Lock()
	available := replayBudget - e.transactionReplayBytes
	e.mu.Unlock()
	if available <= 0 || available >= replayBudget {
		t.Fatalf("remaining replay capacity = %d; want part of %d after the INVITE", available, replayBudget)
	}
	extra, err := x.tx.record.captureTransactionReplay(peer.transport, peer.address, make([]byte, available))
	if err != nil {
		t.Fatalf("reserve remaining replay capacity: %v", err)
	}
	t.Cleanup(extra.release)

	const tag = "ack-capacity-peer"
	beforeReply := time.Now()
	inviteClientTestReply(t, peer, request, 486, tag)
	response := endpointAwait(t, x.events)
	if !response.response || !response.matched || response.info.Key != x.initial.Key ||
		response.info.State != TransactionCompleted || response.info.StatusCode != 486 || response.status != 486 || response.toTag != tag {
		t.Fatalf("first final response callback with exhausted replay capacity = %+v", response)
	}
	final := endpointAwait(t, x.events)
	x.requireState(t, final, TransactionReceive, TransactionCalling, TransactionCompleted, 486)
	if !final.matched || !errors.Is(final.err, ErrEndpointCapacity) {
		t.Fatalf("first failure receive event = %+v; want matching response and replay capacity error", final)
	}
	completed := x.timers()
	requireInviteClientDeadline(t, completed.retain, beforeReply, final.at, 32*time.Second)
	requireTransactionIndexHit(t, e, x.initial.Key, TransactionCompleted)
	peer.requireQuiet()

	extra.release()
	inviteClientTestReply(t, peer, request, 486, tag)
	requireInviteClientACK(t, peer, tag)
	x.expireAt(t, completed.retain.Add(-time.Nanosecond))
	if got := x.timers(); !got.retain.Equal(completed.retain) {
		t.Fatalf("recovered ACK changed Timer D from %s to %s", completed.retain, got.retain)
	}
	requireTransactionIndexHit(t, e, x.initial.Key, TransactionCompleted)
	x.requireNoEvent(t)
	x.expireAt(t, completed.retain)
	x.requireRetired(t, TransactionCompleted, 486, nil)
	requireTransactionIndexMiss(t, e, x.initial.Key)
	peer.requireQuiet()
	x.requireNoEvent(t)
}

func TestInviteClientAcceptedForksKeepOriginalTimerM(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reliable bool
	}{
		{name: "udp"},
		{name: "tcp", reliable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := inviteClientTestProfile()
			e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, tc.reliable)
			const barrierID = "after-invite-timer-m"
			barrier := make(chan string, 1)
			unexpected := make(chan string, 5)
			registerEndpointDispatchTest(t, e, Module{
				Name: "invite-after-matching-window", Priority: 10,
				ReceiveResponse: func(in *ReceiveContext) bool {
					unexpected <- transactionIndexCallID(in)
					return true
				},
				ReceiveRequest: func(in *ReceiveContext) bool {
					barrier <- transactionIndexCallID(in)
					return true
				},
			})
			x := newInviteClientTestTransaction(t, e, "timer-m")
			x.options.UseConfiguredTimeouts = true
			request, _, _ := x.submit(t, peer)
			state := TransactionCalling
			if tc.reliable {
				inviteClientTestReply(t, peer, request, 180, "ringing-peer")
				x.requireReceived(t, state, TransactionProceeding, 180, "ringing-peer")
				state = TransactionProceeding
			}
			beforeSuccess := time.Now()
			inviteClientTestReply(t, peer, request, 200, "first-branch")
			accepted := x.requireReceived(t, state, TransactionAccepted, 200, "first-branch")
			original := x.timers()
			requireInviteClientDeadline(t, original.retain, beforeSuccess, accepted.at, 64*profile.T1)
			if !original.timeout.IsZero() || !original.retransmit.IsZero() {
				t.Fatalf("success left Calling timers active: %+v", original)
			}
			for _, success := range []struct {
				status int
				tag    string
			}{
				{status: 200, tag: "first-branch"},
				{status: 202, tag: "forked-branch"},
			} {
				inviteClientTestReply(t, peer, request, success.status, success.tag)
				x.requireReceived(t, TransactionAccepted, TransactionAccepted, success.status, success.tag)
				if got := x.timers(); !got.retain.Equal(original.retain) {
					t.Fatalf("2xx with tag %q extended Timer M: %s to %s", success.tag, original.retain, got.retain)
				}
			}
			x.expireAt(t, original.retain.Add(-time.Nanosecond))
			requireTransactionIndexHit(t, e, x.initial.Key, TransactionAccepted)
			x.requireNoEvent(t)
			x.expireAt(t, original.retain)
			x.requireRetired(t, TransactionAccepted, 202, nil)
			requireTransactionIndexMiss(t, e, x.initial.Key)

			inviteClientTestReply(t, peer, request, 200, "too-late")
			peer.write(transactionIndexRequest("OPTIONS", "z9hG4bK-after-m", "peer.example.test", "barrier", "", barrierID, 1))
			if id := endpointAwait(t, barrier); id != barrierID {
				t.Fatalf("post-M dispatch barrier Call-ID = %q; want %q", id, barrierID)
			}
			select {
			case id := <-unexpected:
				t.Fatalf("response escaped the transaction stage after M: Call-ID %q", id)
			default:
			}
			peer.requireQuiet()
			x.requireNoEvent(t)
		})
	}
}
