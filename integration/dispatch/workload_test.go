package dispatch_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

type dispatchWireMessage struct {
	data             []byte
	id, cseq, method string
	status, charge   int
}

// Construct and encode through the same public codec for all shapes.
func makeDispatchWire(t testing.TB, id int, method string, sequence, status int) dispatchWireMessage {
	t.Helper()
	idText := "trial-" + strconv.Itoa(id) + "@example.net"
	cseq := fmt.Sprintf("%d %s", sequence, method)
	to := "<sip:server@example.net>"
	if status != 0 || method == "ACK" || method == "BYE" {
		to += ";tag=server"
	}
	branch := fmt.Sprintf("z9hG4bK-%d-%s", id, method)
	line := method + " sip:server@example.net SIP/2.0"
	maxForwards := "Max-Forwards: 70\r\n"
	var contact string
	wireMethod := method
	if status != 0 {
		line = fmt.Sprintf("SIP/2.0 %d OK", status)
		wireMethod = ""
		maxForwards = ""
		if method == "INVITE" {
			contact = "Contact: <sip:server@example.net>\r\n"
		}
	} else if method == "INVITE" {
		contact = "Contact: <sip:client@127.0.0.1:5060>\r\n"
	}
	input := fmt.Sprintf("%s\r\nVia: SIP/2.0/UDP 127.0.0.1:5060;branch=%s\r\n%sFrom: <sip:client@example.net>;tag=client\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		line, branch, maxForwards, to, idText, cseq, contact)
	message, err := sip.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, size)
	n, err := message.WriteToBuffer(dst)
	if err != nil {
		t.Fatal(err)
	}
	return dispatchWireMessage{dst[:n:n], idText, cseq, wireMethod, status, cap(dst)}
}

func checkDispatchWire(frame []byte, expected dispatchWireMessage, scratch *sip.Scratch) error {
	var parser sip.Parser
	message, err := parser.Parse(frame, scratch)
	if err != nil {
		return err
	}
	_, id, hasID := message.FindHeaderByName([]byte("Call-ID"), []byte("i"), 0)
	_, cseq, hasCSeq := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	if !hasID || !hasCSeq || string(id.Value()) != expected.id || string(cseq.Value()) != expected.cseq ||
		message.StatusCode() != expected.status || string(message.Method().Token()) != expected.method {
		return fmt.Errorf("unexpected dispatch frame: id %q CSeq %q method %q status %d",
			id.Value(), cseq.Value(), message.Method().Token(), message.StatusCode())
	}
	return nil
}

func makeDispatchOptions(t testing.TB, id int) []dispatchWireMessage {
	return []dispatchWireMessage{makeDispatchWire(t, id, "OPTIONS", 1, 0), makeDispatchWire(t, id, "OPTIONS", 1, 200)}
}

func makeDispatchCall(t testing.TB, id int) []dispatchWireMessage {
	return []dispatchWireMessage{
		makeDispatchWire(t, id, "INVITE", 1, 0), makeDispatchWire(t, id, "INVITE", 1, 200),
		makeDispatchWire(t, id, "ACK", 1, 0), makeDispatchWire(t, id, "BYE", 2, 0), makeDispatchWire(t, id, "BYE", 2, 200),
	}
}

func offerDispatchFlow(d *dispatchTrial, key int, frames []dispatchWireMessage, finish func(error)) bool {
	next := 0
	var flowError error
	events := make([]dispatchTrialEvent, len(frames))
	for index, frame := range frames {
		events[index] = dispatchTrialEvent{charge: frame.charge, run: func(scratch *sip.Scratch) {
			if index != next && flowError == nil {
				flowError = fmt.Errorf("out-of-order event %d, want %d", index, next)
			}
			next++
			if err := checkDispatchWire(frame.data, frame, scratch); err != nil && flowError == nil {
				flowError = err
			}
			if index == len(frames)-1 {
				finish(flowError)
			}
		}}
	}
	return d.offer(key, events...)
}

func TestDispatchExperimentIsolationAndReplay(t *testing.T) {
	for _, shape := range dispatchTrialShapes {
		t.Run(shape.name, func(t *testing.T) {
			d := requireDispatchTrial(t, shape, true)
			sched, err := scheduler.New(8, 1)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(sched.Close)
			entered := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			x := make(chan string, 4)
			var terminal int
			if !d.offer(0, dispatchTrialEvent{charge: 4096, run: func(*sip.Scratch) {
				close(entered)
				<-release
				x <- "response"
				terminal++
			}}) {
				t.Fatal("blocked owner was rejected")
			}
			awaitDispatchTrial(t, entered, "blocked callback entry")
			if !d.offer(0, dispatchTrialEvent{run: func(*sip.Scratch) {
				x <- "duplicate"
				if terminal == 0 {
					terminal++
				}
			}},
				dispatchTrialEvent{run: func(*sip.Scratch) {
					x <- "timeout"
					if terminal == 0 {
						terminal++
					}
				}}) {
				t.Fatal("related events were rejected")
			}

			type observation struct {
				at  time.Time
				err error
			}
			y := make(chan observation, 1)
			timerDone := make(chan time.Time, 1)
			queued := make(chan bool, 1)
			fixtures := makeDispatchOptions(t, 2)
			begin := time.Now()
			if !offerDispatchFlow(d, 2, fixtures, func(err error) { y <- observation{time.Now(), err} }) {
				t.Fatal("unrelated flow was rejected")
			}
			var independent, later, hold scheduler.Entry
			holdElapsed := make(chan struct{})
			if !sched.Schedule(&later, time.Hour, nil, func(*scheduler.Scheduler, *scheduler.Entry) { t.Error("later timer fired") }) ||
				!sched.Schedule(&hold, 20*time.Millisecond, nil, func(*scheduler.Scheduler, *scheduler.Entry) { close(holdElapsed) }) ||
				!sched.Schedule(&independent, 0, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
					queued <- d.offer(4, dispatchTrialEvent{due: begin, run: func(*sip.Scratch) { timerDone <- time.Now() }})
				}) {
				t.Fatal("independent deadline was rejected")
			}
			if !awaitDispatchTrial(t, queued, "earlier deadline made ready") {
				t.Fatal("could not queue independent timer")
			}
			if shape.workers == 1 {
				awaitDispatchTrial(t, holdElapsed, "comparison barrier interval")
				noDispatchTrialEvent(t, y, "unrelated delivery on single stalled worker")
				noDispatchTrialEvent(t, timerDone, "timer delivery on single stalled worker")
				unblock()
			}
			response := awaitDispatchTrial(t, y, "unrelated OPTIONS response")
			timerAt := awaitDispatchTrial(t, timerDone, "unrelated timer callback")
			if response.err != nil {
				t.Fatal(response.err)
			}
			if shape.workers > 1 {
				noDispatchTrialEvent(t, x, "related callback while original callback is held")
				awaitDispatchTrial(t, holdElapsed, "comparison barrier interval")
				unblock()
			}
			for _, want := range []string{"response", "duplicate", "timeout"} {
				if got := awaitDispatchTrial(t, x, "serial owner transition"); got != want {
					t.Fatalf("transition order got %q want %q", got, want)
				}
			}
			if !sched.Cancel(&later) {
				t.Fatal("later timer cancellation failed")
			}
			d.waitIdle(t)
			if terminal != 1 {
				t.Fatalf("expected one terminal transition, got %d", terminal)
			}
			stats := d.result()
			assertDispatchTrialDrained(t, stats)
			t.Logf("response=%v timer=%v while barrier was held=%t peak charged=%d",
				response.at.Sub(begin), timerAt.Sub(begin), shape.workers > 1, stats.peakBytes)
		})
	}
}

func TestDispatchExperimentOptionsRetryAndCachedReply(t *testing.T) {
	for _, shape := range []dispatchTrialShape{dispatchTrialShapes[0], dispatchTrialShapes[2], dispatchTrialShapes[4]} {
		t.Run(shape.name, func(t *testing.T) {
			d := requireDispatchTrial(t, shape, false)
			sched, err := scheduler.New(8, 1)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(sched.Close)
			frames := makeDispatchOptions(t, 0)
			result := make(chan error, 4)
			var cached []byte
			var requests, completions int
			checkResponse := func(s *sip.Scratch) {
				if err := checkDispatchWire(cached, frames[1], s); err != nil {
					result <- err
					return
				}
				if completions == 0 {
					completions++
				}
			}
			request := dispatchTrialEvent{charge: frames[0].charge, run: func(s *sip.Scratch) {
				if err := checkDispatchWire(frames[0].data, frames[0], s); err != nil {
					result <- err
					return
				}
				requests++
				if cached == nil {
					// Drop the first final response after recording the
					// exact encoded bytes for duplicate request replay.
					cached = frames[1].data
					return
				}
				if !d.offer(0, dispatchTrialEvent{charge: frames[1].charge, run: checkResponse},
					dispatchTrialEvent{charge: frames[1].charge, run: checkResponse},
					dispatchTrialEvent{run: func(*sip.Scratch) { result <- nil }}) {
					result <- errors.New("cached response rejected")
				}
			}}
			if !d.offer(0, request) {
				t.Fatal("initial request rejected")
			}
			var retry scheduler.Entry
			if !sched.Schedule(&retry, time.Millisecond, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
				if !d.offer(0, request) {
					result <- errors.New("retransmission rejected")
				}
			}) {
				t.Fatal("could not start automatic retry")
			}
			if err := awaitDispatchTrial(t, result, "cached retransmission"); err != nil {
				t.Fatal(err)
			}
			d.waitIdle(t)
			if requests != 2 || completions != 1 {
				t.Fatalf("requests %d completions %d, want two and one", requests, completions)
			}
			assertDispatchTrialDrained(t, d.result())
		})
	}
}

func TestDispatchExperimentLocalUDPOptions(t *testing.T) {
	for _, shape := range []dispatchTrialShape{dispatchTrialShapes[0], dispatchTrialShapes[2], dispatchTrialShapes[4]} {
		t.Run(shape.name, func(t *testing.T) {
			d := requireDispatchTrial(t, shape, true)
			server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			service, err := socket.NewIOService(socket.IOLimits{Registrations: 1, Operations: 2, Bytes: trialBytes}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			reg, err := service.RegisterUDP(client)
			if err != nil {
				t.Fatal(err)
			}
			const count = 24
			type transaction struct {
				owner  int
				frames []dispatchWireMessage
			}
			transactions := make([]transaction, count)
			for i := range count {
				transactions[i] = transaction{i, makeDispatchOptions(t, i)}
			}
			var registrations sync.Map
			exits := make(chan error, 1)
			var goroutines sync.WaitGroup
			goroutines.Go(func() {
				buf := make([]byte, 2048)
				for {
					n, peer, err := server.ReadFromUDPAddrPort(buf)
					if err != nil {
						exits <- err
						return
					}
					frame := slices.Clone(buf[:n])
					packet, err := sip.Parse(frame)
					if err != nil {
						exits <- err
						return
					}
					_, header, ok := packet.FindHeaderByName([]byte("Call-ID"), nil, 0)
					value, published := registrations.Load(string(header.Value()))
					if !ok || !published {
						exits <- errors.New("UDP transaction was not published before sending")
						return
					}
					tx := value.(transaction)
					if !d.offer(tx.owner, dispatchTrialEvent{charge: cap(frame), run: func(s *sip.Scratch) {
						if err := checkDispatchWire(frame, tx.frames[0], s); err != nil {
							t.Error(err)
							return
						}
						if _, err := server.WriteToUDPAddrPort(tx.frames[1].data, peer); err != nil {
							t.Error(err)
						}
					}}) {
						exits <- errors.New("UDP queue unexpectedly full")
						return
					}
				}
			})
			defer func() {
				if err := server.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					t.Errorf("close UDP server: %v", err)
				}
				goroutines.Wait()
			}()
			ctx, cancel := context.WithTimeout(t.Context(), trialWait)
			defer cancel()
			var inlineCallbacks atomic.Int32
			complete := func(*socket.Registration, *socket.Operation, socket.IOResult) { inlineCallbacks.Add(1) }
			var send, receive socket.Operation
			start := time.Now()
			for _, tx := range transactions {
				request := tx.frames[0]
				registrations.Store(request.id, tx)
				result, pending, err := reg.WriteUDP(ctx, &send, socket.IOInline, request.data, netip.AddrPort{}, complete)
				if err != nil || pending || send.Pending() || result.Err != nil || result.Count != len(request.data) {
					t.Fatalf("unexpected native inline send: result %+v, pending %t, admission error %v", result, pending, err)
				}
			}
			buf := make([]byte, socket.DatagramBufferSize)
			for range count {
				result, pending, err := reg.ReadUDP(ctx, &receive, socket.IOInline, buf, 2048, complete)
				if err != nil || pending || receive.Pending() || result.Err != nil {
					t.Fatalf("unexpected native inline receive: result %+v, pending %t, admission error %v", result, pending, err)
				}
				n := result.Count
				res, err := sip.Parse(buf[:n:n])
				if err != nil {
					t.Fatal(err)
				}
				_, h, ok := res.FindHeaderByName([]byte("Call-ID"), nil, 0)
				id := string(h.Value())
				value, published := registrations.LoadAndDelete(id)
				if !ok || !published {
					t.Fatalf("unmatched or repeated UDP response %q", id)
				}
				tx := value.(transaction)
				var scratch sip.Scratch
				if err := checkDispatchWire(buf[:n:n], tx.frames[1], &scratch); err != nil {
					t.Fatal(err)
				}
			}
			d.waitIdle(t)
			if err := server.Close(); err != nil {
				t.Fatalf("close UDP server: %v", err)
			}
			if err := awaitDispatchTrial(t, exits, "UDP reader close"); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("UDP reader error %v", err)
			}
			if err := reg.Close(); err != nil {
				t.Fatal(err)
			}
			awaitDispatchTrial(t, reg.Done(), "UDP registration retirement")
			if callbacks := inlineCallbacks.Load(); callbacks != 0 {
				t.Fatalf("native inline operations invoked %d callbacks", callbacks)
			}
			registrations.Range(func(key, _ any) bool {
				t.Errorf("retained UDP transaction %v", key)
				return true
			})
			stats := d.result()
			assertDispatchTrialDrained(t, stats)
			t.Logf("local UDP OPTIONS %d/%d in %v, queue delay %v", count, count, time.Since(start), trialPercentiles(stats.queueDelay))
		})
	}
}

func TestDispatchExperimentCancellationAndStartup(t *testing.T) {
	if d, err := newDispatchTrial(dispatchTrialShape{"broken", 1, 0, 1}, false); err == nil || d != nil {
		t.Fatal("invalid startup unexpectedly left an endpoint")
	}
	for _, accept := range []bool{false, true} {
		t.Run(strconv.FormatBool(accept), func(t *testing.T) {
			d := requireDispatchTrial(t, dispatchTrialShapes[2], false)
			entered, permit := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(permit) })
			defer release()
			var terminal atomic.Int32
			if !d.offer(0, dispatchTrialEvent{charge: 512, run: func(*sip.Scratch) {
				close(entered)
				<-permit
				terminal.CompareAndSwap(0, 1)
			}}) {
				t.Fatal("handshake decision was not admitted")
			}
			awaitDispatchTrial(t, entered, "simulated handshake decision")
			if !accept && !terminal.CompareAndSwap(0, 2) {
				t.Fatal("cancellation lost while decision was held")
			}
			closed := make(chan struct{})
			go func() { d.close(); close(closed) }()
			awaitDispatchTrial(t, d.pools[0].stopping, "shutdown admission closed")
			noDispatchTrialEvent(t, closed, "shutdown before handshake callback returned")
			release()
			awaitDispatchTrial(t, closed, "shutdown waiting for handshake callback")
			want := int32(1)
			if !accept {
				want = 2
			}
			if terminal.Load() != want || d.offer(1, dispatchTrialEvent{run: func(*sip.Scratch) {}}) {
				t.Fatal("late handshake decision changed terminal outcome or close accepted more work")
			}
			assertDispatchTrialDrained(t, d.result())
		})
	}

	t.Run("cancel queued expiry before claim", func(t *testing.T) {
		d := requireDispatchTrial(t, dispatchTrialShapes[0], false)
		entered, unblock := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()
		if !d.offer(0, dispatchTrialEvent{run: func(*sip.Scratch) { close(entered); <-unblock }}) {
			t.Fatal("could not block owner")
		}
		awaitDispatchTrial(t, entered, "blocking handler")
		sched, err := scheduler.New(4, 1)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sched.Close)
		var entry scheduler.Entry
		var token atomic.Bool
		token.Store(true)
		queued := make(chan bool, 1)
		called := make(chan struct{}, 1)
		if !sched.Schedule(&entry, 0, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
			queued <- d.offer(1, dispatchTrialEvent{run: func(*sip.Scratch) {
				if token.CompareAndSwap(true, false) {
					called <- struct{}{}
				}
			}})
		}) || !awaitDispatchTrial(t, queued, "timer delivery queue") {
			t.Fatal("expiry could not become ready")
		}
		if !token.CompareAndSwap(true, false) {
			t.Fatal("timer claimed before cancellation")
		}
		release()
		d.waitIdle(t)
		noDispatchTrialEvent(t, called, "canceled queued expiry")
		assertDispatchTrialDrained(t, d.result())
	})
}

func TestDispatchExperimentFrameAccounting(t *testing.T) {
	for _, shape := range dispatchTrialShapes {
		t.Run(shape.name, func(t *testing.T) {
			d := requireDispatchTrial(t, shape, false)
			budget := trialBytes / shape.shards
			held := make([]byte, budget-512)
			entered, permit := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(permit) })
			defer release()
			if !d.offer(0, dispatchTrialEvent{charge: cap(held), run: func(*sip.Scratch) {
				close(entered)
				<-permit
				runtime.KeepAlive(held)
			}}) {
				t.Fatal("could not admit held frame")
			}
			awaitDispatchTrial(t, entered, "held frame in callback")
			refused := make([]byte, 513)
			if d.offer(0, dispatchTrialEvent{charge: cap(refused), run: func(*sip.Scratch) {
				runtime.KeepAlive(refused)
				t.Error("over-budget frame invoked a callback")
			}}) {
				t.Fatal("admitted a frame above byte capacity with a callback active")
			}
			accepted := make([]byte, 512)
			if !d.offer(0, dispatchTrialEvent{charge: cap(accepted), run: func(*sip.Scratch) {
				runtime.KeepAlive(accepted)
			}}) {
				t.Fatal("exact remaining byte capacity was refused")
			}
			stats := d.result()
			if stats.peakBytes != budget || stats.queued != 1 || stats.charged != budget || stats.rejected != 1 {
				t.Fatalf("charged %d, peak %d, queued %d, rejected %d, budget %d", stats.charged, stats.peakBytes, stats.queued, stats.rejected, budget)
			}
			release()
			d.waitIdle(t)
			assertDispatchTrialDrained(t, d.result())
		})
	}
}

func trialPercentiles(samples []time.Duration) [3]time.Duration {
	if len(samples) == 0 {
		return [3]time.Duration{}
	}
	slices.Sort(samples)
	index := func(p int) int { return (p*len(samples)+99)/100 - 1 }
	return [3]time.Duration{samples[index(50)], samples[index(95)], samples[index(99)]}
}

func BenchmarkDispatchExperiment(b *testing.B) {
	previous := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(previous)
	for _, shape := range dispatchTrialShapes {
		b.Run(shape.name, func(b *testing.B) {
			for _, rate := range []int{500, 1000, 1500, 2000} {
				b.Run(strconv.Itoa(rate)+"/steady", func(b *testing.B) {
					fixtures := makeDispatchTrialFlows(b, rate/4)
					for b.Loop() {
						runDispatchMeasurement(b, shape, fixtures, rate, false)
					}
				})
			}
			b.Run("burst", func(b *testing.B) {
				fixtures := makeDispatchTrialFlows(b, 512)
				for b.Loop() {
					runDispatchMeasurement(b, shape, fixtures, 0, true)
				}
			})
		})
	}
}

func makeDispatchTrialFlows(t testing.TB, eventCount int) [][]dispatchWireMessage {
	t.Helper()
	fixtures := make([][]dispatchWireMessage, 0, eventCount/2)
	for eventsLeft := eventCount; eventsLeft != 0; {
		i := len(fixtures)
		var flow []dispatchWireMessage
		switch {
		case eventsLeft == 5 || i%5 == 4 && (eventsLeft == 7 || eventsLeft >= 9):
			flow = makeDispatchCall(t, i)
		case eventsLeft >= 2:
			flow = makeDispatchOptions(t, i)
		default:
			t.Fatalf("cannot fill trial event window: %d event left of %d", eventsLeft, eventCount)
			return nil
		}
		fixtures = append(fixtures, flow)
		eventsLeft -= len(flow)
	}
	return fixtures
}

func runDispatchMeasurement(b *testing.B, shape dispatchTrialShape, fixtures [][]dispatchWireMessage, rate int, burst bool) {
	b.Helper()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	beforeGoroutines := runtime.NumGoroutine()
	d, err := newDispatchTrial(shape, true)
	if err != nil {
		b.Fatal(err)
	}
	defer d.close()
	timer, err := scheduler.New(trialQueue, 1)
	if err != nil {
		b.Fatal(err)
	}
	defer timer.Close()
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	if burst {
		count := shape.shards * shape.workers
		blocked := make(chan struct{}, count)
		for i := range count {
			held := make([]byte, 8192)
			if !d.offer(i, dispatchTrialEvent{charge: cap(held), run: func(*sip.Scratch) {
				blocked <- struct{}{}
				<-release
				runtime.KeepAlive(held)
			}}) {
				b.Fatal("failed to hold saturated worker")
			}
		}
		for range count {
			awaitDispatchTrial(b, blocked, "worker saturation")
		}
	}
	start := time.Now()
	numTimers := 24
	if burst {
		numTimers = 8
	}
	entries := make([]scheduler.Entry, numTimers)
	timerOffers := make(chan bool, numTimers)
	for i := range entries {
		delay := time.Duration(i+1) * 9 * time.Millisecond
		if burst {
			delay = 0
		}
		due := time.Now().Add(delay)
		if !timer.Schedule(&entries[i], delay, nil, func(*scheduler.Scheduler, *scheduler.Entry) {
			timerOffers <- d.offer(len(fixtures)+trialOwners+i, dispatchTrialEvent{due: due, run: func(*sip.Scratch) {}})
		}) {
			b.Fatal("timer workload was rejected by scheduler")
		}
	}
	noTimerDrops := true
	if burst {
		for range entries {
			noTimerDrops = awaitDispatchTrial(b, timerOffers, "saturated timer enqueue") && noTimerDrops
		}
	}
	var optDone, callDone atomic.Int64
	flowErrors := make(chan error, len(fixtures))
	type offeredResult struct {
		at                                               time.Time
		events, options, calls, rejected, peakGoroutines int
	}
	offerDone := make(chan offeredResult, 1)
	go func() {
		var result offeredResult
		result.peakGoroutines = runtime.NumGoroutine()
		for i, frames := range fixtures {
			if !burst {
				due := start.Add(time.Duration(result.events) * time.Second / time.Duration(rate))
				if wait := time.Until(due); wait > 0 {
					time.Sleep(wait)
				}
			}
			isCall := len(frames) == 5
			if isCall {
				result.calls++
			} else {
				result.options++
			}
			if !offerDispatchFlow(d, trialOwners+i, frames, func(err error) {
				if err != nil {
					flowErrors <- err
					return
				}
				if isCall {
					callDone.Add(1)
				} else {
					optDone.Add(1)
				}
			}) {
				result.rejected++
			}
			result.events += len(frames)
			if i%32 == 0 {
				result.peakGoroutines = max(result.peakGoroutines, runtime.NumGoroutine())
			}
		}
		if !burst {
			if wait := time.Until(start.Add(time.Duration(result.events) * time.Second / time.Duration(rate))); wait > 0 {
				time.Sleep(wait)
			}
		}
		result.at = time.Now()
		offerDone <- result
	}()
	offered := awaitDispatchTrial(b, offerDone, "independent offered traffic")
	if !burst {
		for range entries {
			noTimerDrops = awaitDispatchTrial(b, timerOffers, "periodic timer enqueue") && noTimerDrops
		}
	}
	unblock()
	d.waitIdle(b)
	finished := time.Now()
	select {
	case err := <-flowErrors:
		b.Fatal(err)
	default:
	}
	d.close()
	timer.Close()
	stats := d.result()
	assertDispatchTrialDrained(b, stats)
	options, calls := optDone.Load(), callDone.Load()
	if int(options+calls)+offered.rejected != len(fixtures) {
		b.Fatalf("unaccounted flows: %d budget, %d options, %d calls, %d refused", len(fixtures), options, calls, offered.rejected)
	}
	queue, lag := trialPercentiles(stats.queueDelay), trialPercentiles(stats.timerLag)
	if burst {
		if offered.rejected == 0 {
			b.Fatal("saturated trial did not refuse excess load")
		}
	} else if rate == 500 && shape.workers > 1 {
		if stats.rejected != 0 || !noTimerDrops || int(options+calls)*100 < 95*len(fixtures) ||
			queue[2] > 50*time.Millisecond || lag[2] > 50*time.Millisecond {
			b.Fatalf("500/s trial budget failed: %d options + %d calls of %d, drops %d, queue p99 %v, timer p99 %v",
				options, calls, len(fixtures), stats.rejected, queue[2], lag[2])
		}
	}
	runtime.ReadMemStats(&memAfter)
	offerTime, completeTime := offered.at.Sub(start).Seconds(), finished.Sub(start).Seconds()
	b.Logf("trial=%s target_frame_events/s=%d burst=%t offered_frame_events=%d offered_frame_events/s=%.1f options=%d/%d calls=%d/%d offered_options/s=%.1f completed_options/s=%.1f offered_calls/s=%.1f completed_calls/s=%.1f queue_p50/p95/p99=%v timer_p50/p95/p99=%v queue_samples=%d timer_samples=%d goroutines_before/peak/after=%d/%d/%d allocations=%d alloc_bytes=%d sum_shard_peak_depth=%d sum_shard_peak_owners=%d sum_shard_peak_charged_bytes=%d dropped_flows=%d dropped_events=%d post_drain=%d/%d/%d",
		shape.name, rate, burst, offered.events, float64(offered.events)/offerTime, options, offered.options, calls, offered.calls, float64(offered.options)/offerTime, float64(options)/completeTime,
		float64(offered.calls)/offerTime, float64(calls)/completeTime, queue, lag, len(stats.queueDelay), len(stats.timerLag),
		beforeGoroutines, offered.peakGoroutines, runtime.NumGoroutine(), memAfter.Mallocs-memBefore.Mallocs,
		memAfter.TotalAlloc-memBefore.TotalAlloc, stats.peakDepth, stats.peakOwners, stats.peakBytes, offered.rejected, stats.rejected,
		stats.queued, stats.active, stats.charged)
	b.ReportMetric(float64(options)/completeTime, "options/s")
	b.ReportMetric(float64(calls)/completeTime, "calls/s")
	b.ReportMetric(float64(queue[2].Nanoseconds()), "queue-p99-ns")
	b.ReportMetric(float64(lag[2].Nanoseconds()), "timer-p99-ns")
}
