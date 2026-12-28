package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

func TestLoopTransportTypeMetadataAndLookup(t *testing.T) {
	for _, want := range []TransportInfo{
		{Type: TransportUDP, Protocol: "UDP", Family: AddressFamilyIPv4, Datagram: true, DefaultPort: 5060},
		{Type: TransportUDP6, Protocol: "UDP", Family: AddressFamilyIPv6, Datagram: true, DefaultPort: 5060},
		{Type: TransportTCP, Protocol: "TCP", Family: AddressFamilyIPv4, Reliable: true, DefaultPort: 5060},
		{Type: TransportTCP6, Protocol: "TCP", Family: AddressFamilyIPv6, Reliable: true, DefaultPort: 5060},
		{Type: TransportTLS, Protocol: "TLS", Family: AddressFamilyIPv4, Reliable: true, Secure: true, DefaultPort: 5061},
		{Type: TransportTLS6, Protocol: "TLS", Family: AddressFamilyIPv6, Reliable: true, Secure: true, DefaultPort: 5061},
	} {
		if got := want.Type.Info(); got != want {
			t.Errorf("type %v metadata = %+v; want %+v", want.Type, got, want)
		}
	}
	local, datagram := TransportLoop.Info(), TransportLoopDatagram.Info()
	if local.Type != TransportLoop || datagram.Type != TransportLoopDatagram || local.Protocol == datagram.Protocol ||
		local.Family != AddressFamilyAny || datagram.Family != AddressFamilyAny || local.DefaultPort != 0 || datagram.DefaultPort != 0 ||
		local.Datagram || !datagram.Datagram || local.Secure || datagram.Secure {
		t.Errorf("local transport metadata did not preserve distinct types: %+v, %+v", local, datagram)
	}
	for _, tc := range []struct {
		spellings []string
		want      TransportType
	}{
		{[]string{"UDP", "udp", "uDp"}, TransportUDP},
		{[]string{"TCP", "tcp", "tCp"}, TransportTCP},
		{[]string{"TLS", "tls", "tLs"}, TransportTLS},
		{[]string{"", "UDP6", "tcp6", "TlS6", "UDP4", " TLS", "tcp\t", "quic", "tlſ"}, TransportUnspecified},
	} {
		for _, name := range tc.spellings {
			if got := transport.LookupType(name); got != tc.want {
				t.Errorf("transport.LookupType(%q) = %v; want %v", name, got, tc.want)
			}
		}
	}
}

func startTestLoop(t *testing.T, e *Endpoint, receive func(*ReceiveContext)) *Transport {
	t.Helper()
	tr, err := e.StartLoopTransport(receive)
	if tr == nil || err != nil {
		t.Fatalf("StartLoopTransport = %v, %v", tr, err)
	}
	return tr
}

func filledLoopRequest(t *testing.T, e *Endpoint) *SendContext {
	t.Helper()
	spec := preparationRequest(t)
	spec.FromText = []byte("Alice <sip:alice@example.net>;tag=loop-source")
	spec.CallIDText = []byte("loop-test@example.net")
	spec.CSeq, spec.HasCSeq = 44, true
	spec.TextBody = []byte{'a', 0, 'b', 0}
	out := preparationSend(t, e, spec)
	fillLoopRequestVia(t, out)
	return out
}

func fillLoopRequestVia(t *testing.T, out *SendContext) {
	t.Helper()
	m := out.Message()
	index, blank, found := m.FindHeaderByName([]byte("Via"), nil, 0)
	if !found || blank.Type() != sip.HeaderGeneric || len(blank.Value()) != 0 {
		t.Fatalf("prepared request lacks a blank transport Via: %q, type %v, present %t", blank.Value(), blank.Type(), found)
	}
	via := preparationHeader(t, "Via", []byte("SIP/2.0/UDP 192.0.2.9:5070;branch=z9hG4bK-loop"))
	if err := m.ReplaceHeader(index, via); err != nil {
		t.Fatal(err)
	}
}

type loopReadObservation struct {
	at        time.Time
	transport *Transport
	peer      netip.AddrPort
	hasPeer   bool
	wire      []byte
	err       error
}

func inspectLoopIngress(in *ReceiveContext) loopReadObservation {
	out := loopReadObservation{at: time.Now(), transport: in.Transport()}
	out.peer, out.hasPeer = in.Peer()
	m, ok := in.Message().(*sip.Message)
	if !ok || !m.IsRequest() {
		out.err = errors.New("loop did not deliver a received SIP request")
		return out
	}
	h, err := sip.NewGenericHeader([]byte("X-Should-Not-Edit"), []byte("borrowed"))
	if err != nil {
		out.err = err
		return out
	}
	if err := m.AppendHeader(h); err == nil {
		out.err = errors.New("loop ingress allowed a concrete message edit")
		return out
	}
	n, err := m.RequiredCapacity()
	if err != nil {
		out.err = err
		return out
	}
	buf := make([]byte, n)
	n, out.err = m.WriteToBuffer(buf)
	out.wire = buf[:n:n]
	return out
}

func requireLoopIngress(t *testing.T, event loopReadObservation, expectedTransport *Transport, wire []byte) {
	t.Helper()
	if event.err != nil || event.transport != expectedTransport || event.hasPeer || event.peer.IsValid() || !bytes.Equal(event.wire, wire) {
		t.Fatalf("loop ingress transport %p, peer %v (%t), wire %q, error %v; want transport %p and wire %q",
			event.transport, event.peer, event.hasPeer, event.wire, event.err, expectedTransport, wire)
	}
}

func requireLoopInline(t *testing.T, result TransportSendResult, pending bool, err error, wire []byte) {
	t.Helper()
	if err != nil || pending || result.Err != nil || result.Count != len(wire) {
		t.Fatalf("inline loop result = %+v, pending %t, admission error %v; want %d bytes", result, pending, err, len(wire))
	}
}

func requireLoopPending(t *testing.T, result TransportSendResult, pending bool, err error) {
	t.Helper()
	if err != nil || !pending || result.Err != nil || result.Count != 0 {
		t.Fatalf("pending loop result = %+v, pending %t, admission error %v", result, pending, err)
	}
}

func TestLoopTransportInlineReflectsCountedMessageOnSelectedRegistration(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	observed := make(chan loopReadObservation, 1)
	acceptedBeforeIngress := make(chan bool, 1)
	another := make(chan struct{}, 1)
	completions := make(chan TransportSendResult, 1)
	var out *SendContext
	selected := startTestLoop(t, e, func(in *ReceiveContext) {
		acceptedBeforeIngress <- out.Message() == nil
		observed <- inspectLoopIngress(in)
	})
	other := startTestLoop(t, e, func(*ReceiveContext) { another <- struct{}{} })
	hold := selected.Retain()
	if hold == nil || hold == selected || other == selected || selected.Info() != TransportLoopDatagram.Info() || hold.Info() != selected.Info() {
		t.Fatalf("loop startup or retention identity = selected %p, hold %p, other %p", selected, hold, other)
	}
	defer hold.Release()
	out = filledLoopRequest(t, e)
	wire := encodePrepared(t, out.Message())
	if !bytes.HasSuffix(wire, []byte("\r\n\r\na\x00b\x00")) {
		t.Fatalf("fixture did not include final counted zero: %q", wire)
	}
	result, pending, err := hold.Send(t.Context(), out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) { completions <- result })
	requireLoopInline(t, result, pending, err, wire)
	select {
	case event := <-observed:
		requireLoopIngress(t, event, selected, wire)
	default:
		t.Fatal("zero-delay ingress did not complete before send returned")
	}
	if !endpointAwait(t, acceptedBeforeIngress) || out.Message() != nil {
		t.Fatal("caller retained ownership through inline reflection")
	}
	endpointQuiet(t, another)
	endpointQuiet(t, completions)
}

func TestLoopTransportGracefulWithdrawalAndReferenceLifetime(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{TransportRegistrations: 1}})
	defer e.Close()
	observed := make(chan loopReadObservation, 2)
	startup := startTestLoop(t, e, func(in *ReceiveContext) { observed <- inspectLoopIngress(in) })
	held := startup.Retain()
	if held == nil {
		t.Fatal("registered loop refused Retain")
	}
	if another, err := e.StartLoopTransport(nil); another != nil || !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("over-budget loop registration = %v, %v", another, err)
	}
	if err := startup.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if startup.Retain() != nil || held.Retain() != nil {
		t.Fatal("graceful withdrawal allowed a new acquisition")
	}
	if another, err := e.StartLoopTransport(nil); another != nil || !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("withdrawing a held registration released its budget early: %v, %v", another, err)
	}
	out := filledLoopRequest(t, e)
	wire := encodePrepared(t, out.Message())
	result, pending, err := held.Send(t.Context(), out, netip.AddrPort{}, nil)
	requireLoopInline(t, result, pending, err, wire)
	requireLoopIngress(t, endpointAwait(t, observed), startup, wire)
	if err := held.Shutdown(); err != nil {
		t.Fatalf("repeated shutdown = %v", err)
	}
	held.Release()
	newBorrow := startTestLoop(t, e, nil)
	newHold := newBorrow.Retain()
	if newHold == nil {
		t.Fatal("newly admitted loop refused Retain")
	}
	defer newHold.Release()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if newHold.Info() != TransportLoopDatagram.Info() || newHold.Retain() != nil {
		t.Fatal("endpoint close invalidated held metadata or admitted a new hold")
	}
	if another, err := e.StartLoopTransport(nil); another != nil || !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("closed endpoint start loop = %v, %v", another, err)
	}
}

type loopSendObservation struct {
	at          time.Time
	token       int
	borrowed    *SendContext
	retained    *SendContext
	transport   *Transport
	destination netip.AddrPort
	hasPeer     bool
	wire        []byte
	wireCap     int
	result      TransportSendResult
	originalOwn bool
}

func captureLoopCompletion(events chan<- loopSendObservation, original *SendContext, token int) func(*SendContext, TransportSendResult) {
	return func(out *SendContext, result TransportSendResult) {
		destination, hasPeer := out.Destination()
		wire := out.EncodedBytes()
		events <- loopSendObservation{
			at: time.Now(), token: token, borrowed: out, retained: out.Retain(), transport: out.Transport(),
			destination: destination, hasPeer: hasPeer, wire: bytes.Clone(wire), wireCap: cap(wire),
			result: result, originalOwn: original.Message() != nil,
		}
	}
}

func requireLoopCompleted(t *testing.T, event loopSendObservation, original *SendContext, tr *Transport, wire []byte, token int) {
	t.Helper()
	if event.token != token || event.borrowed == nil || event.borrowed == original || event.retained == nil || event.originalOwn ||
		event.transport != tr || event.hasPeer || event.destination.IsValid() || event.result.Err != nil || event.result.Count != len(wire) ||
		event.wireCap != len(wire) || !bytes.Equal(event.wire, wire) {
		t.Fatalf("loop completion identity, result or counted wire = %+v; want token %d, transport %p, and %d wire bytes", event, token, tr, len(wire))
	}
}

func TestLoopTransportIndependentDelaysAndAdmissionSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name       string
		receive    time.Duration
		completion time.Duration
	}{
		{"receive only", 2 * time.Second, 0},
		{"completion only", 0, time.Second},
		{"completion before receive", 2 * time.Second, time.Second},
		{"receive before completion", time.Second, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				defer e.Close()
				receives := make(chan loopReadObservation, 3)
				completions := make(chan loopSendObservation, 3)
				tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
				if err := tr.SetLoopDelays(tc.receive, tc.completion); err != nil {
					t.Fatal(err)
				}
				out := filledLoopRequest(t, e)
				wire := encodePrepared(t, out.Message())
				start := time.Now()
				const token = 471
				result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(completions, out, token))
				if tc.completion > 0 {
					requireLoopPending(t, result, pending, err)
				} else {
					requireLoopInline(t, result, pending, err, wire)
				}
				if out.Message() != nil {
					t.Fatal("accepted send remained owned by the caller")
				}
				if prev, err := tr.SetLoopReceiveDelay(0); err != nil || prev != tc.receive {
					t.Fatalf("previous receive delay = %v, %v; want %v", prev, err, tc.receive)
				}
				if prev, err := tr.SetLoopCompletionDelay(0); err != nil || prev != tc.completion {
					t.Fatalf("previous completion delay = %v, %v; want %v", prev, err, tc.completion)
				}
				if prev, err := tr.SetLoopDiscard(true); err != nil || prev {
					t.Fatalf("initial discard = %t, %v", prev, err)
				}
				if prev, err := tr.SetLoopFailure(true); err != nil || prev {
					t.Fatalf("initial failure = %t, %v", prev, err)
				}
				for elapsed := time.Duration(0); elapsed <= 2*time.Second; elapsed += time.Second {
					if elapsed > 0 {
						time.Sleep(time.Second) // Advance synctest time to the next independent deadline.
						synctest.Wait()
					}
					if elapsed == tc.receive {
						select {
						case event := <-receives:
							requireLoopIngress(t, event, tr, wire)
							if got := event.at.Sub(start); got != elapsed {
								t.Fatalf("loop ingressed at %v instead of %v", got, elapsed)
							}
						default:
							t.Fatalf("loop ingress missing when receive deadline %v is due", elapsed)
						}
					} else {
						endpointQuiet(t, receives)
					}
					if elapsed != 0 && elapsed == tc.completion {
						select {
						case event := <-completions:
							requireLoopCompleted(t, event, out, tr, wire, token)
							defer event.retained.Release()
							if got := event.at.Sub(start); got != elapsed {
								t.Fatalf("loop completion at %v instead of %v", got, elapsed)
							}
							if event.borrowed.Message() != nil || event.retained.Message() == nil ||
								event.retained.EncodedBytes() != nil || event.retained.Transport() != nil {
								t.Fatal("borrowed completion state outlived its callback or retained message was lost")
							}
						default:
							t.Fatalf("loop completion missing when deadline %v is due", elapsed)
						}
					} else {
						endpointQuiet(t, completions)
					}
				}
			})
		})
	}
}

func TestLoopTransportDiscardAndSimulatedFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{})
		defer e.Close()
		receives := make(chan struct{}, 2)
		completions := make(chan TransportSendResult, 3)
		tr := startTestLoop(t, e, func(*ReceiveContext) { receives <- struct{}{} })
		completion := func(_ *SendContext, result TransportSendResult) { completions <- result }
		if previous, err := tr.SetLoopDiscard(true); err != nil || previous {
			t.Fatalf("enable discard = %t, %v", previous, err)
		}
		out := filledLoopRequest(t, e)
		wire := encodePrepared(t, out.Message())
		result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, completion)
		requireLoopInline(t, result, pending, err, wire)
		if out.Message() != nil {
			t.Fatal("successful discard did not transfer ownership")
		}
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
		if previous, err := tr.SetLoopDiscard(false); err != nil || !previous {
			t.Fatalf("disable discard = %t, %v", previous, err)
		}
		if previous, err := tr.SetLoopFailure(true); err != nil || previous {
			t.Fatalf("enable simulated failure = %t, %v", previous, err)
		}
		out = filledLoopRequest(t, e)
		callerMessage := out.Message()
		result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, completion)
		if err == nil || pending || result.Err != nil || result.Count != 0 || out.Message() != callerMessage {
			t.Fatalf("zero-delay simulated failure = %+v, %t, %v, caller message %p", result, pending, err, out.Message())
		}
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
		if err := tr.SetLoopDelays(time.Second, 2*time.Second); err != nil {
			t.Fatal(err)
		}
		result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, completion)
		requireLoopPending(t, result, pending, err)
		if out.Message() != nil {
			t.Fatal("deferred simulated failure did not transfer ownership")
		}
		if previous, err := tr.SetLoopFailure(false); err != nil || !previous {
			t.Fatalf("disable simulated failure = %t, %v", previous, err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
		time.Sleep(time.Second)
		synctest.Wait()
		completed := endpointAwait(t, completions)
		if completed.Err == nil || completed.Count != 0 {
			t.Fatalf("deferred failure completion = %+v", completed)
		}
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
	})
}

func requireLoopRejected(t *testing.T, out *SendContext, message *sip.Message, result TransportSendResult, pending bool, err, want error) {
	t.Helper()
	if err == nil || pending || result.Err != nil || result.Count != 0 || out.Message() != message || want != nil && !errors.Is(err, want) {
		t.Fatalf("rejected loop send = %+v, pending %t, admission error %v, caller message %p; want retained %p and cause %v",
			result, pending, err, out.Message(), message, want)
	}
}

func TestLoopTransportRejectedInputsRetainEditableMessage(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	receives := make(chan loopReadObservation, 3)
	completions := make(chan TransportSendResult, 3)
	tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
	complete := func(_ *SendContext, result TransportSendResult) { completions <- result }
	out := preparationSend(t, e, preparationRequest(t))
	m := out.Message()
	writerCalls := 0
	encoderError := errors.New("test application body refused encoding")
	media := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
	application, err := sip.NewApplicationBody(media, sip.ApplicationBody{
		MaxBytes: 32, HasMaxBytes: true,
		Write: func([]byte) (int, error) {
			writerCalls++
			return 0, encoderError
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetBody(application); err != nil {
		t.Fatal(err)
	}
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, nil)
	if writerCalls != 0 {
		t.Fatal("blank Via was not rejected before invoking the application writer")
	}
	if removed, ok, err := m.RemoveHeaderByType(sip.HeaderGeneric, 0); err != nil || !ok || string(removed.Name()) != "Via" {
		t.Fatalf("remove prepared Via placeholder = %q, present %t, %v", removed.Name(), ok, err)
	}
	result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, nil)
	if writerCalls != 0 {
		t.Fatal("absent Via reached the application writer")
	}
	compact, err := sip.NewGenericHeader([]byte("v"), []byte(" \t"))
	if err != nil {
		t.Fatal(err)
	}
	index := m.HeaderCount()
	if err := m.AppendHeader(compact); err != nil {
		t.Fatal(err)
	}
	result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, nil)
	if writerCalls != 0 {
		t.Fatal("blank compact Via reached the application writer")
	}
	malformedVia, err := sip.NewGenericHeader([]byte("v"), []byte("not-a-via"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ReplaceHeader(index, malformedVia); err != nil {
		t.Fatal(err)
	}
	result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, nil)
	if writerCalls != 0 {
		t.Fatal("malformed compact Via reached the application writer")
	}
	via := preparationHeader(t, "v", []byte("SIP/2.0/UDP 192.0.2.9:5070;branch=z9hG4bK-compact"))
	if err := m.ReplaceHeader(index, via); err != nil {
		t.Fatal(err)
	}
	for _, address := range []netip.AddrPort{
		netip.MustParseAddrPort("192.0.2.9:5060"),
		netip.AddrPortFrom(netip.Addr{}, 5060),
	} {
		result, pending, err = tr.Send(t.Context(), out, address, complete)
		requireLoopRejected(t, out, m, result, pending, err, nil)
	}
	canceled, cancel := context.WithCancelCause(t.Context())
	canceledCause := errors.New("caller canceled before admission")
	cancel(canceledCause)
	result, pending, err = tr.Send(canceled, out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, canceledCause)
	if writerCalls != 0 {
		t.Fatal("invalid address or prior cancellation reached the application writer")
	}
	result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopRejected(t, out, m, result, pending, err, encoderError)
	if writerCalls != 1 {
		t.Fatalf("late encoding failure invoked writer %d times", writerCalls)
	}
	endpointQuiet(t, receives)
	endpointQuiet(t, completions)
	if err := m.SetBody(nil); err != nil {
		t.Fatal(err)
	}
	wire := encodePrepared(t, m)
	result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, complete)
	requireLoopInline(t, result, pending, err, wire)
	requireLoopIngress(t, endpointAwait(t, receives), tr, wire)
	endpointQuiet(t, completions)
}

func TestLoopTransportTimerAdmissionRollsBackBothEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{PendingTimers: 1, TimerWorkers: 1, TransportOperations: 1}})
		defer e.Close()
		receives := make(chan loopReadObservation, 3)
		completions := make(chan TransportSendResult, 3)
		tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
		completion := func(_ *SendContext, result TransportSendResult) { completions <- result }
		if err := tr.SetLoopDelays(time.Second, 2*time.Second); err != nil {
			t.Fatal(err)
		}
		out := filledLoopRequest(t, e)
		message := out.Message()
		wire := encodePrepared(t, message)
		result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, completion)
		requireLoopRejected(t, out, message, result, pending, err, ErrEndpointCapacity)
		requireNoPendingTimers(t, e.timers)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
		if err := tr.SetLoopDelays(-time.Second, time.Second); err == nil {
			t.Fatal("negative receive delay accepted")
		}
		if old, err := tr.SetLoopReceiveDelay(0); err != nil || old != time.Second {
			t.Fatalf("invalid joint delay altered receive setting: previous %v, %v", old, err)
		}
		if old, err := tr.SetLoopCompletionDelay(time.Second); err != nil || old != 2*time.Second {
			t.Fatalf("invalid joint delay altered completion setting: previous %v, %v", old, err)
		}
		result, pending, err = tr.Send(t.Context(), out, netip.AddrPort{}, completion)
		requireLoopPending(t, result, pending, err)
		requireLoopIngress(t, endpointAwait(t, receives), tr, wire)
		time.Sleep(time.Second)
		synctest.Wait()
		if result := endpointAwait(t, completions); result.Err != nil || result.Count != len(wire) {
			t.Fatalf("retry after timer admission rejection = %+v", result)
		}
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
	})
}

func TestLoopTransportByteAndOperationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{TransportOperations: 1, TransportBytes: 1024}})
		defer e.Close()
		receives := make(chan loopReadObservation, 3)
		completions := make(chan TransportSendResult, 3)
		tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
		complete := func(_ *SendContext, result TransportSendResult) { completions <- result }
		target := filledLoopRequest(t, e)
		m := target.Message()
		calls := 0
		largeBody, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, sip.ApplicationBody{
			MaxBytes: 1024, HasMaxBytes: true,
			Write: func([]byte) (int, error) { calls++; return 0, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.SetBody(largeBody); err != nil {
			t.Fatal(err)
		}
		result, pending, err := tr.Send(t.Context(), target, netip.AddrPort{}, complete)
		requireLoopRejected(t, target, m, result, pending, err, ErrEndpointCapacity)
		if calls != 0 {
			t.Fatal("known oversized encoding reached the application writer")
		}
		if err := m.SetBody(nil); err != nil {
			t.Fatal(err)
		}
		wire := encodePrepared(t, m)
		if _, err := tr.SetLoopCompletionDelay(time.Second); err != nil {
			t.Fatal(err)
		}
		first := filledLoopRequest(t, e)
		firstWire := encodePrepared(t, first.Message())
		result, pending, err = tr.Send(t.Context(), first, netip.AddrPort{}, nil)
		requireLoopPending(t, result, pending, err)
		requireLoopIngress(t, endpointAwait(t, receives), tr, firstWire)
		result, pending, err = tr.Send(t.Context(), target, netip.AddrPort{}, complete)
		requireLoopRejected(t, target, m, result, pending, err, ErrEndpointCapacity)
		endpointQuiet(t, receives)
		endpointQuiet(t, completions)
		time.Sleep(time.Second)
		synctest.Wait()
		if _, err := tr.SetLoopCompletionDelay(0); err != nil {
			t.Fatal(err)
		}
		result, pending, err = tr.Send(t.Context(), target, netip.AddrPort{}, complete)
		requireLoopInline(t, result, pending, err, wire)
		requireLoopIngress(t, endpointAwait(t, receives), tr, wire)
		endpointQuiet(t, completions)
	})
}

func TestLoopTransportCancellationAndEndpointRetirement(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shutdown bool
	}{
		{"caller cancellation", false},
		{"endpoint close", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				defer e.Close()
				receives := make(chan struct{}, 2)
				completions := make(chan loopSendObservation, 3)
				tr := startTestLoop(t, e, func(*ReceiveContext) { receives <- struct{}{} })
				if err := tr.SetLoopDelays(time.Hour, 2*time.Hour); err != nil {
					t.Fatal(err)
				}
				hold := tr.Retain()
				if hold == nil {
					t.Fatal("could not retain loop before retirement")
				}
				defer hold.Release()
				out := filledLoopRequest(t, e)
				wire := encodePrepared(t, out.Message())
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				const token = 713
				result, pending, err := hold.Send(ctx, out, netip.AddrPort{}, captureLoopCompletion(completions, out, token))
				requireLoopPending(t, result, pending, err)
				endpointQuiet(t, receives)
				endpointQuiet(t, completions)
				cause := errors.New("test caller canceled pending send")
				if tc.shutdown {
					cause = ErrEndpointClosed
					if err := e.Close(); err != nil {
						t.Fatal(err)
					}
					if len(completions) != 1 {
						t.Fatal("endpoint close returned before delivering the pending completion")
					}
				} else {
					cancel(cause)
				}
				got := endpointAwait(t, completions)
				if got.retained != nil {
					defer got.retained.Release()
				}
				if got.token != token || got.borrowed == out || got.retained == nil || got.originalOwn || got.transport != tr ||
					got.result.Count != 0 || !errors.Is(got.result.Err, cause) || !bytes.Equal(got.wire, wire) {
					t.Fatalf("canceled loop completion = %+v, want token %d and %v", got, token, cause)
				}
				if tc.shutdown && (hold.Info() != TransportLoopDatagram.Info() || hold.Retain() != nil) {
					t.Fatal("endpoint retirement lost retained metadata or continued new acquisitions")
				}
				time.Sleep(3 * time.Hour)
				synctest.Wait()
				endpointQuiet(t, receives)
				endpointQuiet(t, completions)
			})
		})
	}
}

func TestLoopTransportCompletedSendKeepsDelayedIngress(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				defer e.Close()
				receives := make(chan loopReadObservation, 2)
				completions := make(chan TransportSendResult, 2)
				tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
				if err := tr.SetLoopDelays(2*time.Second, delay); err != nil {
					t.Fatal(err)
				}
				out := filledLoopRequest(t, e)
				wire := encodePrepared(t, out.Message())
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result, pending, err := tr.Send(ctx, out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) { completions <- result })
				if delay == 0 {
					requireLoopInline(t, result, pending, err, wire)
				} else {
					requireLoopPending(t, result, pending, err)
					time.Sleep(delay)
					synctest.Wait()
					completed := endpointAwait(t, completions)
					if completed.Err != nil || completed.Count != len(wire) {
						t.Fatalf("successful completion = %+v", completed)
					}
				}
				endpointQuiet(t, receives)
				cancel()
				time.Sleep(2*time.Second - delay)
				synctest.Wait()
				requireLoopIngress(t, endpointAwait(t, receives), tr, wire)
				endpointQuiet(t, receives)
				endpointQuiet(t, completions)
			})
		})
	}
}

func TestLoopTransportUnboundedWriterUsesOneBoundedEncoding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{TransportOperations: 2, TransportBytes: 1024}})
		defer e.Close()
		receives := make(chan loopReadObservation, 3)
		completions := make(chan loopSendObservation, 3)
		tr := startTestLoop(t, e, func(in *ReceiveContext) { receives <- inspectLoopIngress(in) })
		if _, err := tr.SetLoopCompletionDelay(time.Second); err != nil {
			t.Fatal(err)
		}
		out, other := filledLoopRequest(t, e), filledLoopRequest(t, e)
		message, otherMessage := out.Message(), other.Message()
		defer other.Release()
		calls, supplied := 0, 0
		bodyOctets := []byte{0, 'u', 0}
		body, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, sip.ApplicationBody{
			Write: func(dst []byte) (int, error) {
				calls++
				supplied = len(dst)
				result, pending, err := tr.Send(t.Context(), other, netip.AddrPort{}, nil)
				if pending || result.Err != nil || result.Count != 0 || !errors.Is(err, ErrEndpointCapacity) || other.Message() != otherMessage {
					return 0, errors.New("unbounded application writer ran without reserving the available encoding budget")
				}
				return copy(dst, bodyOctets), nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := message.SetBody(body); err != nil {
			t.Fatal(err)
		}
		const token = 41
		result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, captureLoopCompletion(completions, out, token))
		requireLoopPending(t, result, pending, err)
		if calls != 1 || supplied < len(bodyOctets) || supplied > 1024 {
			t.Fatalf("application encoding calls %d, writable body window %d", calls, supplied)
		}
		reflected := endpointAwait(t, receives)
		if reflected.err != nil || !bytes.HasSuffix(reflected.wire, []byte("\r\n\r\n\x00u\x00")) {
			t.Fatalf("unbounded writer's counted output was not reflected: %+v", reflected)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		completed := endpointAwait(t, completions)
		requireLoopCompleted(t, completed, out, tr, reflected.wire, token)
		defer completed.retained.Release()
		endpointQuiet(t, completions)
		endpointQuiet(t, receives)
	})
}

type loopReentrantStopContext struct {
	context.Context
	done      <-chan struct{}
	endpoint  *Endpoint
	installed atomic.Int32
	stopped   atomic.Int32
}

func (ctx *loopReentrantStopContext) Done() <-chan struct{} { return ctx.done }

func (ctx *loopReentrantStopContext) AfterFunc(func()) func() bool {
	ctx.installed.Add(1)
	return func() bool {
		ctx.stopped.Add(1)
		_ = ctx.endpoint.Close()
		return true
	}
}

func TestLoopTransportDoesNotAttachCallerContextAfterFunc(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shutdown bool
	}{
		{"timer completion", false},
		{"endpoint close", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			closed := make(chan struct{})
			var closeErr error
			startClose := sync.OnceFunc(func() {
				go func() {
					closeErr = e.Close()
					close(closed)
				}()
			})
			t.Cleanup(func() {
				startClose()
				select {
				case <-closed:
				case <-time.After(endpointTestWait):
					t.Error("endpoint cleanup waited on a caller context stop hook")
				}
			})
			tr := startTestLoop(t, e, nil)
			delay := time.Millisecond
			if tc.shutdown {
				delay = time.Hour
			}
			if err := tr.SetLoopDelays(delay, delay); err != nil {
				t.Fatal(err)
			}
			caller := &loopReentrantStopContext{Context: context.Background(), done: make(chan struct{}), endpoint: e}
			out := filledLoopRequest(t, e)
			wire := encodePrepared(t, out.Message())
			completions := make(chan TransportSendResult, 3)
			result, pending, err := tr.Send(caller, out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) {
				completions <- result
			})
			requireLoopPending(t, result, pending, err)
			if tc.shutdown {
				startClose()
			}
			completed := endpointAwait(t, completions)
			if tc.shutdown {
				if completed.Count != 0 || !errors.Is(completed.Err, ErrEndpointClosed) {
					t.Fatalf("shutdown completion = %+v", completed)
				}
			} else if completed.Count != len(wire) || completed.Err != nil {
				t.Fatalf("timer completion = %+v", completed)
			}
			startClose()
			endpointAwait(t, closed)
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			if installed, stopped := caller.installed.Load(), caller.stopped.Load(); installed != 0 || stopped != 0 {
				t.Fatalf("loop ran caller's AfterFunc %d times and its stop hook %d times", installed, stopped)
			}
			endpointQuiet(t, completions)
		})
	}
}

func requireNoPendingTimers(t *testing.T, s *scheduler.Scheduler) {
	t.Helper()
	n := s.Pending()
	_, atOK := s.Earliest()
	_, remainingOK := s.Remaining()
	if n != 0 || atOK || remainingOK {
		t.Fatalf("empty timer snapshot = count %d, deadline present %t, remaining present %t", n, atOK, remainingOK)
	}
}
