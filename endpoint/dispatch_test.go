package endpoint

import (
	"bytes"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func registerEndpointDispatchTest(t *testing.T, e *Endpoint, module Module) ModuleID {
	t.Helper()
	id, err := e.RegisterModule(module)
	if id == 0 || err != nil {
		t.Fatalf("RegisterModule(%q) = %d, %v", module.Name, id, err)
	}
	return id
}

func requireDispatchOrder(t *testing.T, actual []string, want ...string) {
	t.Helper()
	if !slices.Equal(actual, want) {
		t.Fatalf("module dispatch order = %q; want %q", actual, want)
	}
}

func TestEndpointModuleIngressLoopAndManualPositions(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	var visits []string
	record := func(label string, handled bool) func(*ReceiveContext) bool {
		return func(*ReceiveContext) bool {
			visits = append(visits, label)
			return handled
		}
	}
	registerEndpointDispatchTest(t, e, Module{Name: "A", Priority: 10, ReceiveRequest: record("A request", false)})
	startID := registerEndpointDispatchTest(t, e, Module{Name: "B", Priority: 10,
		ReceiveRequest: record("B request", true), ReceiveResponse: record("B response", false)})
	registerEndpointDispatchTest(t, e, Module{Name: "silent-position", Priority: 15})
	registerEndpointDispatchTest(t, e, Module{Name: "C", Priority: 20,
		ReceiveRequest: record("C request", false), ReceiveResponse: record("C response", true)})
	registerEndpointDispatchTest(t, e, Module{Name: "D", Priority: 30, ReceiveRequest: record("D request", true)})

	type observedLoop struct {
		clone     *ReceiveContext
		err       error
		transport *Transport
		request   bool
		count     int
		at        time.Time
	}
	observed := make(chan observedLoop, 3)
	tr := startTestLoop(t, e, func(in *ReceiveContext) {
		clone, err := in.Clone()
		observed <- observedLoop{clone, err, in.Transport(), in.Message().IsRequest(), in.DatagramSize(), in.ReceivedAt()}
	})
	out := filledLoopRequest(t, e)
	wire := encodePrepared(t, out.Message())
	then := time.Now()
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, nil)
	requireLoopInline(t, result, pending, err, wire)
	requireDispatchOrder(t, visits, "A request", "B request")
	in := endpointAwait(t, observed)
	if in.err != nil || in.clone == nil || in.transport != tr || !in.request || in.count != len(wire) || in.at.Before(then) || in.at.After(time.Now()) {
		t.Fatalf("loop observer missed reflected request or metadata: %+v", in)
	}
	defer in.clone.Release()

	twenty, thirty, aboveAll := 20, 30, 31
	for _, tc := range []struct {
		name    string
		options ReceiveDispatchOptions
		visits  []string
		handled bool
		fail    bool
	}{
		{"default", ReceiveDispatchOptions{}, []string{"A request", "B request"}, true, false},
		{"inclusive origin", ReceiveDispatchOptions{Start: startID}, []string{"B request"}, true, false},
		{"offset counts skipped module without a hook", ReceiveDispatchOptions{Start: startID, Offset: 2, MinPriority: &twenty}, []string{"C request", "D request"}, true, false},
		{"minimum priority is inclusive", ReceiveDispatchOptions{MinPriority: &thirty}, []string{"D request"}, true, false},
		{"no applicable hooks", ReceiveDispatchOptions{MinPriority: &aboveAll}, nil, false, false},
		{"negative offset", ReceiveDispatchOptions{Offset: -1}, nil, false, true},
		{"offset beyond end", ReceiveDispatchOptions{Start: startID, Offset: 99}, nil, false, true},
		{"missing origin", ReceiveDispatchOptions{Start: ModuleID(1 << 60)}, nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			visits = nil
			handled, err := e.DispatchReceive(in.clone, tc.options)
			if tc.fail != (err != nil) || handled != tc.handled {
				t.Fatalf("DispatchReceive = %t, %v", handled, err)
			}
			requireDispatchOrder(t, visits, tc.visits...)
		})
	}
	visits = nil
	response := prepareResponse(t, e, in.clone, 200, "")
	responseWire := encodePrepared(t, response.Message())
	result, pending, err = tr.Send(t.Context(), response, netip.AddrPort{}, nil)
	requireLoopInline(t, result, pending, err, responseWire)
	requireDispatchOrder(t, visits, "B response", "C response")
	responseView := endpointAwait(t, observed)
	if responseView.clone != nil {
		defer responseView.clone.Release()
	}
	if responseView.err != nil || responseView.clone == nil || responseView.request || responseView.transport != tr || responseView.count != len(responseWire) {
		t.Fatalf("loop observer missed reflected response or metadata: %+v", responseView)
	}
	endpointQuiet(t, observed)
}

func TestEndpointReceiveFrameHoldsAndCloneHaveIndependentLifetime(t *testing.T) {
	// The retained budget fits one full UDP read slab, even though its selected
	// SIP frame is much smaller. Two holds on that slab share one byte charge.
	e := newEndpointTest(t, Config{Limits: EndpointLimits{FrameHolds: 3, FrameRetentionBytes: 64 << 10}})
	defer e.Close()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	type receivedFrameState struct {
		metadata      udpIngressObservation
		original      MessageView
		clone         *ReceiveContext
		holds         []*FrameRef
		refusal       error
		badModuleData error
		err           error
	}
	frames := make(chan receivedFrameState, 4)
	var moduleID ModuleID
	moduleID = registerEndpointDispatchTest(t, e, Module{Name: "hold-parser-frame", ReceiveRequest: func(in *ReceiveContext) bool {
		state := receivedFrameState{metadata: inspectEndpointUDPIngress(in), original: in.Message()}
		if state.metadata.id == "first" {
			state.err = in.SetModuleData(moduleID, "callback-local data")
			state.badModuleData = in.SetModuleData(0, "invalid module")
			if value, found := in.ModuleData(moduleID); value != "callback-local data" || !found {
				state.err = errors.New("live receive context lost module-private data")
			}
			if state.err == nil {
				state.clone, state.err = in.Clone()
			}
		}
		want := 1
		switch state.metadata.id {
		case "first":
			want = 2
		case "third":
			want = 4 // Three independent acquisitions fit; the fourth must fail.
		}
		for range want {
			hold, err := in.HoldFrame()
			if err != nil {
				state.refusal = err
				break
			}
			state.holds = append(state.holds, hold)
		}
		frames <- state
		return true
	}})
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	type event struct {
		owner *Transport
		state TransportStateEvent
	}
	states := make(chan event, 4)
	if err := tr.SetStateHandler(func(owner *Transport, state TransportStateEvent) {
		states <- event{owner, state}
	}); err != nil {
		t.Fatal(err)
	}

	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("first"))
	first := endpointAwait(t, frames)
	if first.err != nil || first.refusal != nil || first.badModuleData == nil || first.clone == nil || len(first.holds) != 2 {
		t.Fatalf("shared frame holds and clone = %+v", first)
	}
	cloneRelease := sync.OnceFunc(first.clone.Release)
	defer cloneRelease()
	if _, present := first.clone.ModuleData(moduleID); present {
		t.Fatal("owned receive clone inherited callback-local data")
	}
	clonePeer, hasPeer := first.clone.Peer()
	if !hasPeer || clonePeer != udpEndpointTestAddr(peer) || first.clone.Transport() != tr ||
		first.clone.DatagramSize() != first.metadata.packet || !first.clone.ReceivedAt().Equal(first.metadata.received) {
		t.Fatalf("owned receive clone lost UDP metadata: %v, %t", clonePeer, hasPeer)
	}
	if first.holds[0].Message() != first.original || first.holds[1].Message() != first.original || first.clone.Message() == first.original {
		t.Fatal("two frame holds did not share the original while clone had independent message storage")
	}
	firstBytes, sharedBytes, copiedBytes := first.holds[0].FrameBytes(), first.holds[1].FrameBytes(), first.clone.FrameBytes()
	if len(firstBytes) == 0 || !bytes.Equal(firstBytes, udpIngressFixture("first")) || !bytes.Equal(firstBytes, copiedBytes) ||
		cap(firstBytes) != len(firstBytes) || len(sharedBytes) != len(firstBytes) || &firstBytes[0] != &sharedBytes[0] || &firstBytes[0] == &copiedBytes[0] {
		t.Fatal("frame holds and clone did not have the expected raw byte ownership")
	}
	readOnly, ok := first.clone.Message().(*sip.Message)
	if !ok || readOnly.SetBody(nil) == nil {
		t.Fatal("owned receive context allowed editing its concrete SIP message")
	}
	editable, err := first.clone.Message().Clone()
	if err != nil || editable.SetBody(nil) != nil {
		t.Fatalf("editable message clone failed: %v", err)
	}

	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("second"))
	second := endpointAwait(t, frames)
	if second.metadata.id != "second" || second.refusal == nil || len(second.holds) != 0 {
		t.Fatalf("separate datagram retention did not respect full backing byte charge: %+v", second)
	}
	for _, frame := range first.holds {
		if m, ok := frame.Message().(*sip.Message); !ok || !bytes.Equal(m.Body().Bytes(), []byte{'x', 0, 'y'}) ||
			string(preparedHeader(t, m, sip.HeaderCallID).Value()) != "first" {
			t.Fatal("retained frame changed after next UDP datagram reused ingress")
		}
	}
	var releases sync.WaitGroup
	for _, held := range first.holds {
		releases.Go(held.Release)
	}
	releases.Wait()

	writeEndpointUDPTest(t, peer, tr.LocalAddr(), udpIngressFixture("third"))
	third := endpointAwait(t, frames)
	if third.metadata.id != "third" || third.refusal == nil || len(third.holds) != 3 {
		t.Fatalf("released backing did not restore hold admission or count limit: %+v", third)
	}
	for _, held := range third.holds {
		defer held.Release()
	}
	if err := tr.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if got := endpointAwait(t, states); got.owner != tr || got.state != TransportStateShutdown {
		t.Fatalf("frame lifetime shutdown observation = %+v", got)
	}
	endpointQuiet(t, states)
	cloneRelease()
	if got := endpointAwait(t, states); got.owner != tr || got.state != TransportStateDestroyed {
		t.Fatalf("frame hold improperly kept the UDP transport live: %+v", got)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	m, ok := third.holds[0].Message().(*sip.Message)
	if !ok || string(preparedHeader(t, m, sip.HeaderCallID).Value()) != "third" {
		t.Fatal("frame hold did not survive transport and endpoint retirement")
	}
	endpointQuiet(t, states)
}

func dispatchHeaderValue(m *sip.Message, name string) (string, bool) {
	_, h, ok := m.FindHeaderByName([]byte(name), nil, 0)
	return string(h.Value()), ok
}

func TestEndpointUDPTransmitPhasesEditAndCountExactWire(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request bool
	}{
		{"request", true},
		{"response", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			destination := udpEndpointTestAddr(peer)
			var visits []string
			var postWire []byte
			edit := preparationHeader(t, "X-Phase", []byte("before encoding"))
			ignoredDirection := func(*SendContext) error { return errors.New("wrong transmit direction invoked") }
			inspectRoute := func(view *SendContext) error {
				got, present := view.Destination()
				if !present || got != destination || view.Transport() != tr {
					return errors.New("transmit hook did not see selected UDP transport and destination")
				}
				if m := view.Message(); m == nil || m.IsRequest() != tc.request {
					return errors.New("transmit hook did not see a prepared message of the applicable direction")
				}
				return nil
			}
			for _, module := range []struct {
				name     string
				priority int
			}{{"A", 10}, {"B", 10}, {"C", 20}} {
				pre := func(view *SendContext) error {
					visits = append(visits, module.name+" pre")
					if err := inspectRoute(view); err != nil {
						return err
					}
					if view.EncodedBytes() != nil {
						return errors.New("pre-encoding hook observed stale wire bytes")
					}
					if module.name == "C" {
						return view.Message().AppendHeader(edit)
					}
					if value, found := dispatchHeaderValue(view.Message(), "X-Phase"); !found || value != "before encoding" {
						return errors.New("later pre-encoding hook did not see earlier edit")
					}
					return nil
				}
				post := func(view *SendContext) error {
					visits = append(visits, module.name+" post")
					if err := inspectRoute(view); err != nil {
						return err
					}
					if err := view.Message().AppendHeader(edit); err == nil {
						return errors.New("post-encoding hook could edit a frozen message")
					}
					wire := view.EncodedBytes()
					if len(wire) != cap(wire) || !bytes.Contains(wire, []byte("\r\nX-Phase: before encoding\r\n")) ||
						!bytes.HasSuffix(wire, []byte("\r\n\r\nx\x00y\x00")) {
						return errors.New("post-encoding hook did not see exact counted wire bytes")
					}
					if postWire == nil {
						postWire = bytes.Clone(wire)
					} else if !bytes.Equal(postWire, wire) {
						return errors.New("encoded bytes changed during the post-encoding traversal")
					}
					return nil
				}
				candidate := Module{Name: module.name, Priority: module.priority}
				if tc.request {
					candidate.TransmitRequest, candidate.EncodedRequest = pre, post
					candidate.TransmitResponse, candidate.EncodedResponse = ignoredDirection, ignoredDirection
				} else {
					candidate.TransmitResponse, candidate.EncodedResponse = pre, post
					candidate.TransmitRequest, candidate.EncodedRequest = ignoredDirection, ignoredDirection
				}
				registerEndpointDispatchTest(t, e, candidate)
			}
			var out *SendContext
			if tc.request {
				out = filledLoopRequest(t, e)
			} else {
				incoming := parsePreparationRequest(t, e, []byte(preparationReceivedRequest), nil)
				out = prepareResponse(t, e, incoming, 200, "")
			}
			body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("octet-stream")}, []byte{'x', 0, 'y', 0})
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Message().SetBody(body); err != nil {
				t.Fatal(err)
			}
			completion := make(chan TransportSendResult, 1)
			result, pending, err := tr.Send(t.Context(), out, destination, func(_ *SendContext, result TransportSendResult) { completion <- result })
			requireLoopInline(t, result, pending, err, postWire)
			requireDispatchOrder(t, visits, "C pre", "B pre", "A pre", "C post", "B post", "A post")
			packet, from := readEndpointUDPTest(t, peer)
			if from != tr.LocalAddr() || !bytes.Equal(packet, postWire) || out.Message() != nil {
				t.Fatalf("single counted UDP output = %q from %v, caller message live %t; want %q from %v", packet, from, out.Message() != nil, postWire, tr.LocalAddr())
			}
			requireEndpointUDPQuiet(t, peer)
			endpointQuiet(t, completion)
		})
	}
}

func TestEndpointUDPTransmitVetoPreservesEditedCallerAndRetryReencodes(t *testing.T) {
	for _, phase := range []string{"pre", "post"} {
		t.Run(phase, func(t *testing.T) {
			e := newEndpointTest(t, Config{})
			defer e.Close()
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			var visits []string
			veto := errors.New("explicit veto from transmit hook")
			vetoEnabled := true
			for _, module := range []struct {
				name     string
				priority int
			}{{"A", 10}, {"B", 10}, {"C", 20}} {
				pre := func(view *SendContext) error {
					visits = append(visits, module.name+" pre")
					if module.name == "C" {
						if _, present := dispatchHeaderValue(view.Message(), "X-Edit"); !present {
							h, err := sip.NewGenericHeader([]byte("X-Edit"), []byte("first attempt"))
							if err != nil {
								return err
							}
							return view.Message().AppendHeader(h)
						}
					}
					if module.name == "B" && vetoEnabled && phase == "pre" {
						return veto
					}
					return nil
				}
				post := func(view *SendContext) error {
					visits = append(visits, module.name+" post")
					if module.name == "B" && vetoEnabled && phase == "post" {
						if !bytes.Contains(view.EncodedBytes(), []byte("X-Edit: first attempt")) {
							return errors.New("vetoing post hook did not see the first encoded attempt")
						}
						return veto
					}
					return nil
				}
				registerEndpointDispatchTest(t, e, Module{Name: module.name, Priority: module.priority, TransmitRequest: pre, EncodedRequest: post})
			}
			out := filledLoopRequest(t, e)
			original := out.Message()
			completions := make(chan TransportSendResult, 2)
			complete := func(_ *SendContext, result TransportSendResult) { completions <- result }
			result, pending, err := tr.Send(t.Context(), out, udpEndpointTestAddr(peer), complete)
			requireLoopRejected(t, out, original, result, pending, err, veto)
			if phase == "pre" {
				requireDispatchOrder(t, visits, "C pre", "B pre")
			} else {
				requireDispatchOrder(t, visits, "C pre", "B pre", "A pre", "C post", "B post")
			}
			idx, h, found := out.Message().FindHeaderByName([]byte("X-Edit"), nil, 0)
			if !found || string(h.Value()) != "first attempt" || out.EncodedBytes() != nil || out.Transport() != nil {
				t.Fatalf("veto lost prior edit or retained send-only state: %q, present %t", h.Value(), found)
			}
			requireEndpointUDPQuiet(t, peer)
			endpointQuiet(t, completions)

			vetoEnabled = false
			visits = nil
			edit := preparationHeader(t, "X-Edit", []byte("retry edit"))
			if err := out.Message().ReplaceHeader(idx, edit); err != nil {
				t.Fatal(err)
			}
			want := encodePrepared(t, out.Message())
			result, pending, err = tr.Send(t.Context(), out, udpEndpointTestAddr(peer), complete)
			requireLoopInline(t, result, pending, err, want)
			requireDispatchOrder(t, visits, "C pre", "B pre", "A pre", "C post", "B post", "A post")
			if packet, from := readEndpointUDPTest(t, peer); from != tr.LocalAddr() || !bytes.Equal(packet, want) {
				t.Fatalf("retry emitted stale wire %q from %v; want %q from %v", packet, from, want, tr.LocalAddr())
			}
			endpointQuiet(t, completions)
		})
	}
}

func TestEndpointCloseDrainsInFlightTransportStateHandlers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block TransportStateEvent
	}{
		{"explicit shutdown handler", TransportStateShutdown},
		{"final release destroy handler", TransportStateDestroyed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{})
				defer e.Close()
				var destroyed atomic.Bool
				moduleCalls := make(chan string, 2)
				registerEndpointDispatchTest(t, e, Module{Name: "teardown-observer",
					Stop: func(*Endpoint) error { moduleCalls <- "stop"; return nil },
					Unload: func(*Endpoint) error {
						if !destroyed.Load() {
							return errors.New("module unloaded before the transport destroy handler returned")
						}
						moduleCalls <- "unload"
						return nil
					},
				})
				tr := startTestLoop(t, e, nil)
				type stateCall struct {
					owner *Transport
					event TransportStateEvent
				}
				calls := make(chan stateCall, 4)
				allow := make(chan struct{})
				unblock := sync.OnceFunc(func() { close(allow) })
				var drop func()
				defer func() {
					unblock()
					if drop != nil {
						drop()
					}
				}()
				if err := tr.SetStateHandler(func(owner *Transport, event TransportStateEvent) {
					calls <- stateCall{owner, event}
					if event == tc.block {
						<-allow
					}
					if event == TransportStateDestroyed {
						destroyed.Store(true)
					}
				}); err != nil {
					t.Fatal(err)
				}
				triggerDone := make(chan error, 1)
				if tc.block == TransportStateDestroyed {
					hold := tr.Retain()
					if hold == nil {
						t.Fatal("transport could not be retained before withdrawal")
					}
					drop = sync.OnceFunc(hold.Release)
					if err := tr.Shutdown(); err != nil {
						t.Fatal(err)
					}
					if got := endpointAwait(t, calls); got != (stateCall{tr, TransportStateShutdown}) {
						t.Fatalf("initial transport state event = %+v", got)
					}
					go func() { drop(); triggerDone <- nil }()
				} else {
					go func() { triggerDone <- tr.Shutdown() }()
				}
				if got := endpointAwait(t, calls); got != (stateCall{tr, tc.block}) {
					t.Fatalf("blocked transport state event = %+v; want %v", got, tc.block)
				}
				type closeResult struct {
					err       error
					destroyed bool
				}
				closed := make(chan closeResult, 1)
				go func() {
					err := e.Close()
					closed <- closeResult{err, destroyed.Load()}
				}()
				synctest.Wait()
				if e.Parser() != nil {
					t.Fatal("endpoint close did not start while the state callback was blocked")
				}
				endpointQuiet(t, triggerDone)
				endpointQuiet(t, moduleCalls)
				endpointQuiet(t, closed)
				unblock()
				if err := endpointAwait(t, triggerDone); err != nil {
					t.Fatal(err)
				}
				if tc.block == TransportStateShutdown {
					if got := endpointAwait(t, calls); got != (stateCall{tr, TransportStateDestroyed}) {
						t.Fatalf("final transport state event = %+v", got)
					}
				}
				if closed := endpointAwait(t, closed); closed.err != nil || !closed.destroyed {
					t.Fatalf("Close returned before destroy handler or without clean module teardown: %+v", closed)
				}
				requireDispatchOrder(t, []string{endpointAwait(t, moduleCalls), endpointAwait(t, moduleCalls)}, "stop", "unload")
				endpointQuiet(t, calls)
			})
		})
	}
}

func requireSingleTrackedRelease(t *testing.T, release func()) {
	t.Helper()
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	panics := make(chan any, 2)
	for range 2 {
		go func() {
			ready <- struct{}{}
			<-start
			defer func() { panics <- recover() }()
			release()
		}()
	}
	endpointAwait(t, ready)
	endpointAwait(t, ready)
	close(start)
	var completed, trapped int
	for range 2 {
		switch value := endpointAwait(t, panics).(type) {
		case nil:
			completed++
		case string:
			if value != "sipforge: resource reference was already released or transferred" {
				t.Fatalf("release panicked outside the ownership guard: %q", value)
			}
			trapped++
		default:
			t.Fatalf("release panicked outside the ownership guard: %v", value)
		}
	}
	if completed != 1 || trapped != 1 {
		t.Fatalf("concurrent releases = %d successful and %d trapped; want one of each", completed, trapped)
	}
}

func TestEndpointConcurrentTrackedTransportReleaseAtZeroDiagnosticBudget(t *testing.T) {
	e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 0}})
	defer e.Close()
	arrivals := make(chan loopReadObservation, 1)
	tr := startTestLoop(t, e, func(in *ReceiveContext) { arrivals <- inspectLoopIngress(in) })
	released, sibling := tr.Retain(), tr.Retain()
	if released == nil || sibling == nil || released == sibling {
		t.Fatalf("transport retain returned non-independent handles: %p and %p", released, sibling)
	}
	defer sibling.Release()
	if err := tr.Shutdown(); err != nil {
		t.Fatal(err)
	}
	requireSingleTrackedRelease(t, released.Release)
	if sibling.Info() != TransportLoopDatagram.Info() {
		t.Fatal("competing releases also retired an independently retained transport")
	}
	out := filledLoopRequest(t, e)
	wire := encodePrepared(t, out.Message())
	result, pending, err := sibling.Send(t.Context(), out, netip.AddrPort{}, nil)
	requireLoopInline(t, result, pending, err, wire)
	requireLoopIngress(t, endpointAwait(t, arrivals), tr, wire)
}

func TestEndpointConcurrentTrackedReceiveCloneReleaseAtZeroDiagnosticBudget(t *testing.T) {
	e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{MaxEntries: 0}})
	defer e.Close()
	visits := make(chan *Transport, 2)
	registerEndpointDispatchTest(t, e, Module{Name: "count-live-receive-clone", ReceiveRequest: func(in *ReceiveContext) bool {
		visits <- in.Transport()
		return true
	}})
	type cloneResult struct {
		clone *ReceiveContext
		err   error
	}
	clones := make(chan cloneResult, 2)
	tr := startTestLoop(t, e, func(in *ReceiveContext) {
		for range 2 {
			clone, err := in.Clone()
			clones <- cloneResult{clone, err}
		}
	})
	out := filledLoopRequest(t, e)
	wire := encodePrepared(t, out.Message())
	result, pending, err := tr.Send(t.Context(), out, netip.AddrPort{}, nil)
	requireLoopInline(t, result, pending, err, wire)
	if got := endpointAwait(t, visits); got != tr {
		t.Fatalf("original receive transport = %v", got)
	}
	first, second := endpointAwait(t, clones), endpointAwait(t, clones)
	if first.err != nil || second.err != nil || first.clone == nil || second.clone == nil || first.clone == second.clone {
		t.Fatalf("receive clone returned non-independent handles: %+v and %+v", first, second)
	}
	defer second.clone.Release()
	if err := tr.Shutdown(); err != nil {
		t.Fatal(err)
	}
	requireSingleTrackedRelease(t, first.clone.Release)
	if second.clone.Transport() != tr || !bytes.Equal(second.clone.FrameBytes(), wire) || !second.clone.Message().IsRequest() ||
		tr.Info() != TransportLoopDatagram.Info() {
		t.Fatal("competing releases damaged the independent receive clone or its transport")
	}
	if handled, err := e.DispatchReceive(second.clone, ReceiveDispatchOptions{}); !handled || err != nil {
		t.Fatalf("redispatch from surviving receive clone = %t, %v", handled, err)
	}
	if got := endpointAwait(t, visits); got != tr {
		t.Fatalf("manual receive transport from surviving clone = %v", got)
	}
}
