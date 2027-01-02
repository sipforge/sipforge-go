package performance_test

import (
	"context"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
	"sync"
	"testing"
	"time"
)

func testWorkloadPair(t *testing.T, p runPlan) (*workloadServer, *workloadClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	server, err := newWorkloadServer(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	client, err := newWorkloadClient(ctx, p, server.Ready())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return server, client
}

func TestWorkloadOptions(t *testing.T) {
	for _, transport := range []string{"udp", "tcp", "tls", "ws", "wss"} {
		for _, scenario := range []string{"stateless", "stateful"} {
			t.Run(transport+"/"+scenario, func(t *testing.T) {
				p := defaultPlan()
				p.Transport = transport
				p.Scenario = scenario
				server, client := testWorkloadPair(t, p)
				for i := range 3 {
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
					result := client.Run(ctx, i)
					cancel()
					if result != outcomeSuccess {
						t.Fatalf("flow %d: %s client %+v server %+v", i, result, client.Snapshot(), server.Snapshot())
					}
				}
				if got := server.Snapshot()["received_requests"]; got != 3 {
					t.Fatalf("received %d requests", got)
				}
				if got := client.Snapshot()["received_responses"]; got != 3 {
					t.Fatalf("received %d responses", got)
				}
				if transport != "udp" && server.Snapshot()["observed_stream_establishments"] != 1 {
					t.Fatalf("expected a reused stream: %+v", server.Snapshot())
				}
				if transport != "udp" && (client.Snapshot()["observed_stream_establishments"] != 1 || client.Snapshot()["observed_live_streams"] != 1) {
					t.Fatalf("expected one acquired live stream: %+v", client.Snapshot())
				}
				if scenario == "stateful" && transport == "udp" && server.Snapshot()["observed_live_server_transactions"] != 3 {
					t.Fatalf("UDP completed retention missing: %+v", server.Snapshot())
				}
			})
		}
	}
}

func TestWorkloadLoss(t *testing.T) {
	p := defaultPlan()
	p.Scenario = "stateful"
	p.DropFinal = true
	server, client := testWorkloadPair(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if result := client.Run(ctx, 0); result != outcomeSuccess {
		t.Fatalf("replayed response failed: %s client %+v server %+v", result, client.Snapshot(), server.Snapshot())
	}
	if server.Snapshot()["received_requests"] != 2 || client.Snapshot()["dropped_finals"] != 1 || client.Snapshot()["received_responses"] != 2 {
		t.Fatalf("wrong replay counts: client %+v server %+v", client.Snapshot(), server.Snapshot())
	}
}

func TestWorkloadTLSRejectsUntrusted(t *testing.T) {
	for _, transport := range []string{"tls", "wss"} {
		t.Run(transport, func(t *testing.T) {
			p := defaultPlan()
			p.Transport = transport
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			server, err := newWorkloadServer(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			ready := server.Ready()
			_, ready.CA, err = workloadIdentity()
			if err != nil {
				t.Fatal(err)
			}
			client, err := newWorkloadClient(ctx, p, ready)
			if err == nil {
				_ = client.Close()
				t.Fatal("untrusted peer accepted")
			}
			if server.Snapshot()["received_requests"] != 0 {
				t.Fatal("SIP request reached untrusted peer")
			}
		})
	}
}

func TestWorkloadCall(t *testing.T) {
	for _, transport := range []string{"udp", "tcp"} {
		t.Run(transport, func(t *testing.T) {
			p := defaultPlan()
			p.Scenario = "call"
			p.Transport = transport
			p.Hold = 20 * time.Millisecond
			p.Payload = 256
			server, client := testWorkloadPair(t, p)
			var mu sync.Mutex
			var callID string
			ackSeen, byeSeen := false, false
			if _, err := server.endpoints[0].ep.RegisterModule(sipforge.Module{Name: "call-order-test", Priority: -101,
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					mu.Lock()
					defer mu.Unlock()
					id := workloadHeader(in.Message(), "Call-ID")
					switch in.Message().Method().Kind() {
					case sip.MethodInvite:
						callID = id
					case sip.MethodAck:
						ackSeen = id == callID && callID != ""
					case sip.MethodBye:
						byeSeen = ackSeen && id == callID && server.counters.dialogs.Load() == 1
					}
					return false
				},
			}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if result := client.Run(ctx, 1); result != outcomeSuccess {
				t.Fatalf("call result: %s client %+v server %+v", result, client.Snapshot(), server.Snapshot())
			}
			if client.Snapshot()["established_calls"] != 1 || client.Snapshot()["ended_calls"] != 1 || client.Snapshot()["active_confirmed_calls"] != 0 {
				t.Fatalf("wrong call counts: %+v", client.Snapshot())
			}
			mu.Lock()
			ordered := ackSeen && byeSeen
			mu.Unlock()
			if !ordered || server.Snapshot()["established_calls"] != 1 || server.Snapshot()["ended_calls"] != 1 || server.Snapshot()["active_confirmed_calls"] != 0 {
				t.Fatalf("server call order or counts: %v, %v", ordered, server.Snapshot())
			}
		})
	}
}

func TestWorkloadSlowReader(t *testing.T) {
	p := defaultPlan()
	p.Transport = "tcp"
	p.Scenario = "slow-reader"
	server, client := testWorkloadPair(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for i := range 512 {
		id := i*8 + 1
		result := client.Run(ctx, id)
		if result != outcomeUnresolved && result != outcomeFailed {
			t.Fatalf("slow peer outcome %s", result)
		}
	}
	if result := client.Run(ctx, 0); result != outcomeSuccess {
		t.Fatalf("unrelated flow blocked: %s client %+v server %+v", result, client.Snapshot(), server.Snapshot())
	}
	if client.Snapshot()["slow_peer_writes"] == 0 {
		t.Fatal("no slow reader writes")
	}
	if err := client.ReleaseSlowPeers(); err != nil {
		t.Fatal(err)
	}
	if result := client.Run(ctx, 8); result != outcomeSuccess {
		t.Fatalf("normal flow after drain: %s", result)
	}
	if client.Snapshot()["received_responses"] != 2 {
		t.Fatalf("wrong normal response count: %+v", client.Snapshot())
	}
}

func TestWorkloadCapacityPartitions(t *testing.T) {
	for _, high := range []bool{false, true} {
		p := defaultPlan()
		p.HighCapacity = high
		if !high {
			p.Endpoints = 2
		} else {
			p.Endpoints = 1
		}
		base := workloadLimits(p)
		factor := p.Endpoints
		for _, n := range []int{2, 4} {
			p.Endpoints = n
			part := workloadLimits(p)
			if part.PendingTimers*n != base.PendingTimers*factor || part.TimerWorkers*n != base.TimerWorkers*factor || part.TransactionBytes*n != base.TransactionBytes*factor || part.TransactionReplayBytes*n != base.TransactionReplayBytes*factor || part.SocketBytes*n != base.SocketBytes*factor || part.TransportRegistrations*n != base.TransportRegistrations*factor || part.Dialogs*n != base.Dialogs*factor {
				t.Fatalf("unequal aggregate capacity: %d endpoints, high=%t", n, high)
			}
		}
	}
}

func TestWorkloadMultipleEndpoints(t *testing.T) {
	p := defaultPlan()
	p.Transport = "tcp"
	p.Endpoints = 2
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server, err := newWorkloadServer(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p.Endpoints = 1
	client, err := newWorkloadClient(ctx, p, server.Ready())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for id := range 4 {
		if got := client.Run(ctx, id); got != outcomeSuccess {
			t.Fatalf("flow %d failed: %s", id, got)
		}
	}
	if len(client.endpoints) != 1 || len(client.routes) != 2 || server.Snapshot()["observed_stream_establishments"] != 2 || client.Snapshot()["observed_live_streams"] != 2 {
		t.Fatalf("unexpected route topology: client %+v server %+v", client.Snapshot(), server.Snapshot())
	}
}

func TestWorkloadBurstPayload(t *testing.T) {
	p := defaultPlan()
	p.Transport = "tcp"
	p.Scenario = "burst"
	p.Rate = 4
	p.Duration = time.Second
	_, client := testWorkloadPair(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for id := range 4 {
		if got := client.Run(ctx, id); got != outcomeSuccess {
			t.Fatalf("flow %d failed: %s", id, got)
		}
	}
	if client.Snapshot()["large_requests"] != 2 || client.Snapshot()["small_requests"] != 2 {
		t.Fatalf("wrong burst payload counts: %+v", client.Snapshot())
	}
}

func TestWorkloadDefaultCapacityRefusal(t *testing.T) {
	p := defaultPlan()
	p.Scenario = "stateful"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server, err := newWorkloadServer(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p.HighCapacity = true
	client, err := newWorkloadClient(ctx, p, server.Ready())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for id := range 160 {
		attempt, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		result := client.Run(attempt, id)
		stop()
		if server.Snapshot()["capacity_failures"] > 0 {
			if server.Snapshot()["observed_live_server_transactions"] > 128 {
				t.Fatalf("timer population above limit: %+v", server.Snapshot())
			}
			return
		}
		if result != outcomeSuccess {
			t.Fatalf("unexpected failure before server refusal: %s client %+v server %+v", result, client.Snapshot(), server.Snapshot())
		}
	}
	t.Fatalf("no server refusal: %+v", server.Snapshot())
}

func TestWorkloadDuplicateCompletion(t *testing.T) {
	w := &workloadEndpoint{counters: new(workloadCounters)}
	pending := &workloadPending{results: make(chan outcome, 1)}
	w.deliverWireResponse(pending, outcomeSuccess)
	<-pending.results
	w.deliverWireResponse(pending, outcomeSuccess)
	if w.counters.duplicateWireResponses.Load() != 1 || w.counters.duplicateCompletions.Load() != 0 {
		t.Fatal("wire repeat confused with duplicate logical completion")
	}
	callback := w.callStateHandler(nil, make(chan invite.StateEvent, 1))
	callback(nil, invite.StateEvent{State: invite.Disconnected})
	callback(nil, invite.StateEvent{State: invite.Disconnected})
	if w.counters.duplicateCompletions.Load() != 1 {
		t.Fatal("duplicate disconnect missed")
	}
	ended := make(chan invite.StateEvent, 1)
	callback = w.callStateHandler(nil, ended)
	callback(nil, invite.StateEvent{State: invite.Disconnected})
	<-ended
	callback(nil, invite.StateEvent{State: invite.Disconnected})
	if w.counters.duplicateCompletions.Load() != 2 {
		t.Fatal("duplicate disconnect missed after consumption")
	}
	var tracker registrationCompletionTracker
	if !tracker.accept(1, false) || !tracker.accept(2, false) || !tracker.accept(3, true) || tracker.accept(3, true) || tracker.accept(4, false) {
		t.Fatal("registration callback sequence accepted a repeat or callback after removal")
	}
}
