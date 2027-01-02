package performance_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

var workloadBind = netip.MustParseAddrPort("127.0.0.1:0")
var workloadClock = time.Now()

type workloadSettings struct {
	Limits           []sipforge.EndpointLimits
	Timers           []sipforge.TransactionTimers
	ExpectedDefaults bool
}

type workloadCounters struct {
	requestsRX, responsesRX, encodedRequests, encodedResponses                                                          atomic.Int64
	capacityFailures, failures, duplicateCompletions, unmatchedResponses                                                atomic.Int64
	finalsDropped, liveTransactions, retiredTransactions, activeFlows                                                   atomic.Int64
	connections, establishedConnections                                                                                 atomic.Int64
	dialogs, establishedCalls, endedCalls                                                                               atomic.Int64
	registrations, challenges, refreshes, deregistrations, liveRegistrations                                            atomic.Int64
	duplicateWireResponses, challengeReplies, lastActivity, slowWrites, slowWriteFailures, largeRequests, smallRequests atomic.Int64
}

func (c *workloadCounters) snapshot() map[string]int64 {
	return map[string]int64{
		"received_requests": c.requestsRX.Load(), "received_responses": c.responsesRX.Load(),
		"encoded_requests": c.encodedRequests.Load(), "encoded_responses": c.encodedResponses.Load(),
		"capacity_failures": c.capacityFailures.Load(), "local_failures": c.failures.Load(),
		"duplicate_completions": c.duplicateCompletions.Load(), "duplicate_wire_responses": c.duplicateWireResponses.Load(), "unmatched_responses": c.unmatchedResponses.Load(),
		"dropped_finals": c.finalsDropped.Load(), "observed_live_server_transactions": c.liveTransactions.Load(),
		"observed_retired_server_transactions": c.retiredTransactions.Load(), "active_driver_flows": c.activeFlows.Load(),
		"observed_live_streams": c.connections.Load(), "observed_stream_establishments": c.establishedConnections.Load(),
		"active_confirmed_calls": c.dialogs.Load(), "established_calls": c.establishedCalls.Load(), "ended_calls": c.endedCalls.Load(),
		"challenge_replies": c.challengeReplies.Load(), "active_registered_flows": c.liveRegistrations.Load(), "registrations": c.registrations.Load(), "challenges": c.challenges.Load(), "refreshes": c.refreshes.Load(),
		"deregistrations":  c.deregistrations.Load(),
		"slow_peer_writes": c.slowWrites.Load(), "slow_peer_write_failures": c.slowWriteFailures.Load(),
		"large_requests": c.largeRequests.Load(), "small_requests": c.smallRequests.Load(),
	}
}

func (c *workloadCounters) markActivity() {
	now := time.Since(workloadClock).Nanoseconds()
	for previous := c.lastActivity.Load(); now > previous; previous = c.lastActivity.Load() {
		if c.lastActivity.CompareAndSwap(previous, now) {
			return
		}
	}
}

func (c *workloadCounters) lastProtocolActivity() time.Time {
	if n := c.lastActivity.Load(); n != 0 {
		return workloadClock.Add(time.Duration(n))
	}
	return time.Time{}
}

func (c *workloadCounters) error(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, endpoint.ErrEndpointCapacity) {
		c.capacityFailures.Add(1)
	} else {
		c.failures.Add(1)
	}
}

func (c *workloadCounters) state(_ *sipforge.Transport, event sipforge.TransportStateEvent) {
	switch event {
	case sipforge.TransportStateConnected:
		c.connections.Add(1)
		c.establishedConnections.Add(1)
	case sipforge.TransportStateDisconnected:
		c.connections.Add(-1)
	}
}

type workloadPending struct {
	results   chan outcome
	dropped   atomic.Bool
	delivered atomic.Bool
}

type workloadShared struct {
	pending        sync.Map // string Call-ID -> *workloadPending, bounded by the in-flight plan
	service        *invite.Service
	registrationMu sync.Mutex
	bindings       map[string]loadBinding
}

type workloadEndpoint struct {
	ep        *sipforge.Endpoint
	transport *sipforge.Transport
	peer      netip.AddrPort
	local     netip.AddrPort
	uri       string
	policy    *sipforge.TLSClientPolicy
	counters  *workloadCounters
	shared    *workloadShared
	slow      *workloadSlowPeer
	limits    sipforge.EndpointLimits
}

type workloadServer struct {
	endpoints []*workloadEndpoint
	counters  *workloadCounters
	ready     readyInfo
}

type workloadClient struct {
	endpoints         []*workloadEndpoint
	routes            []*workloadEndpoint
	counters          *workloadCounters
	plan              runPlan
	acquiredStreams   int64
	setupConnectionNS int64
	closed            bool
}

func workloadLimits(p runPlan) sipforge.EndpointLimits {
	// All these values describe an aggregate role budget. For default runs
	// with one endpoint the library supplies its actual defaults.
	if !p.HighCapacity && p.Endpoints == 1 {
		return sipforge.EndpointLimits{}
	}
	n := p.Endpoints
	factor := 1
	if p.HighCapacity {
		factor = 32
	}
	return sipforge.EndpointLimits{
		Modules: 32 / n, ExitCallbacks: 32 / n, CapabilityItems: 32 / n,
		PendingTimers: 128 * factor / n, TimerWorkers: max(1, 4/n),
		SocketRegistrations: 64 * factor / n, SocketOperations: 128 * factor / n, SocketBytes: (8 << 20) * factor / n,
		TransportRegistrations: 64 * factor / n, TransportOperations: 128 * factor / n, TransportBytes: (8 << 20) * factor / n,
		FrameHolds: 128 * factor / n, FrameRetentionBytes: (8 << 20) * factor / n, StreamReadBytes: (8 << 20) * factor / n,
		TLSVerificationWorkers: max(1, 8/n), LocationRequests: 128 * factor / n, LocationCandidates: 64,
		StatelessOperations: 128 * factor / n, Transactions: 1024 * factor / n, TransactionBytes: (2 << 20) * factor / n,
		TransactionReplayBytes: (8 << 20) * factor / n, Dialogs: 1024 * factor / n, DialogBytes: (2 << 20) * factor / n,
	}
}

func newWorkloadEndpoint(p runPlan, counters *workloadCounters) (*workloadEndpoint, error) {
	ep, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: p.Scenario != "stateless" && p.Scenario != "burst" && p.Scenario != "slow-reader",
		Limits:             workloadLimits(p),
	})
	if err != nil {
		return nil, err
	}
	w := &workloadEndpoint{ep: ep, counters: counters, shared: new(workloadShared), limits: workloadLimits(p)}
	if p.Scenario == "call" {
		w.shared.service, err = invite.NewService(ep)
		if err != nil {
			return nil, errors.Join(err, ep.Close())
		}
	}
	return w, nil
}

func (w *workloadEndpoint) observe(p runPlan) error {
	_, err := w.ep.RegisterModule(sipforge.Module{
		Name: "performance-observer", Priority: -100,
		ReceiveRequest: func(_ *sipforge.ReceiveContext) bool {
			w.counters.markActivity()
			w.counters.requestsRX.Add(1)
			return false
		},
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			w.counters.markActivity()
			w.counters.responsesRX.Add(1)
			if p.DropFinal && in.Message().StatusCode() >= 200 {
				if v, ok := w.shared.pending.Load(workloadHeader(in.Message(), "Call-ID")); ok {
					if !v.(*workloadPending).dropped.Swap(true) {
						w.counters.finalsDropped.Add(1)
						return true
					}
				}
			}
			return false
		},
		EncodedRequest: func(*sipforge.SendContext) error {
			w.counters.markActivity()
			w.counters.encodedRequests.Add(1)
			return nil
		},
		EncodedResponse: func(*sipforge.SendContext) error {
			w.counters.markActivity()
			w.counters.encodedResponses.Add(1)
			return nil
		},
	})
	return err
}

func workloadHeader(message sipforge.MessageView, name string) string {
	for i := range message.HeaderCount() {
		h, ok := message.HeaderAt(i)
		if ok && bytes.EqualFold(h.WireName(), []byte(name)) {
			return string(h.Value())
		}
	}
	return ""
}

func workloadURI(address netip.AddrPort, kind string) string {
	switch kind {
	case "tcp":
		return "sip:load@" + address.String() + ";transport=tcp"
	case "tls":
		return "sips:load@" + address.String() + ";transport=tcp"
	case "ws":
		return "sip:load@" + address.String() + ";transport=ws"
	case "wss":
		return "sips:load@" + address.String() + ";transport=ws"
	default:
		return "sip:load@" + address.String()
	}
}

func (w *workloadEndpoint) listen(p runPlan, cert tls.Certificate) error {
	var err error
	switch p.Transport {
	case "udp":
		var t *sipforge.Transport
		t, err = w.ep.StartUDP(workloadBind, sipforge.UDPOptions{})
		if err == nil {
			w.local = t.LocalAddr()
			w.transport = t
		}
	case "tcp":
		l, e := w.ep.StartTCP(workloadBind, sipforge.TCPListenerOptions{StateHandler: w.counters.state})
		err = e
		if err == nil {
			w.local = l.LocalAddr()
		}
	case "tls":
		l, e := w.ep.StartTLS(workloadBind, sipforge.TLSListenerOptions{Server: sipforge.TLSServerOptions{Certificate: cert}, DefaultClient: w.policy, StateHandler: w.counters.state})
		err = e
		if err == nil {
			w.local = l.LocalAddr()
		}
	case "ws":
		l, e := w.ep.StartWS(workloadBind, endpoint.WSListenerOptions{TCPListenerOptions: sipforge.TCPListenerOptions{StateHandler: w.counters.state}})
		err = e
		if err == nil {
			w.local = l.LocalAddr()
		}
	case "wss":
		l, e := w.ep.StartWSS(workloadBind, endpoint.WSSListenerOptions{Server: sipforge.TLSServerOptions{Certificate: cert}, WSListenerOptions: endpoint.WSListenerOptions{TCPListenerOptions: sipforge.TCPListenerOptions{StateHandler: w.counters.state}}})
		err = e
		if err == nil {
			w.local = l.LocalAddr()
		}
	default:
		err = errors.New("unsupported workload transport")
	}
	return err
}

func (w *workloadEndpoint) serve(ctx context.Context, p runPlan) error {
	var slowBody *sip.Body
	if p.Scenario == "slow-reader" {
		var err error
		slowBody, err = sip.NewBody(sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}, bytes.Repeat([]byte{'a'}, max(32<<10, p.Payload)))
		if err != nil {
			return err
		}
	}
	_, err := w.ep.RegisterModule(sipforge.Module{Name: "performance-responder", Priority: 100, ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		switch {
		case p.Scenario == "call":
			return w.respondCall(ctx, in, p)
		case strings.HasPrefix(p.Scenario, "register"):
			return w.respondRegistration(ctx, in, p)
		}
		if in.Message().Method().Kind() != sip.MethodOptions {
			return false
		}
		if p.Scenario == "stateful" {
			var live, errorSeen atomic.Bool
			reportError := func(err error) {
				if err != nil && !errorSeen.Swap(true) {
					w.counters.error(err)
				}
			}
			result, pending, err := w.ep.RespondStateful(ctx, in, 200, "", nil, nil, sipforge.StatefulResponseOptions{OnEvent: func(_ *sipforge.Transaction, e sipforge.TransactionEvent) {
				if e.State == sipforge.TransactionTrying && !live.Swap(true) {
					w.counters.liveTransactions.Add(1)
				}
				if e.State == sipforge.TransactionDestroyed && live.Swap(false) {
					w.counters.liveTransactions.Add(-1)
					w.counters.retiredTransactions.Add(1)
				}
				reportError(e.Err)
			}})
			if err != nil {
				reportError(err)
			} else if !pending {
				reportError(result.Err)
			}
		} else {
			var body *sip.Body
			if slowBody != nil && strings.HasPrefix(workloadHeader(in.Message(), "Call-ID"), "slow-") {
				body = slowBody
			}
			_, _, err := w.ep.Respond(ctx, in, 200, "", nil, body, sipforge.ResponseSendOptions{}, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
				w.counters.error(result.Err)
				return false
			})
			w.counters.error(err)
		}
		return true
	}})
	return err
}

func newWorkloadServer(ctx context.Context, p runPlan) (server *workloadServer, err error) {
	server = &workloadServer{counters: new(workloadCounters)}
	owner := server
	defer func() {
		if err != nil {
			err = errors.Join(err, owner.Close())
		}
	}()
	var cert tls.Certificate
	if p.Transport == "tls" || p.Transport == "wss" {
		cert, server.ready.CA, err = workloadIdentity()
		if err != nil {
			return nil, err
		}
	}
	for range p.Endpoints {
		w, e := newWorkloadEndpoint(p, server.counters)
		if e != nil {
			return nil, e
		}
		server.endpoints = append(server.endpoints, w)
		if e = w.observe(p); e != nil {
			return nil, e
		}
		if e = w.listen(p, cert); e != nil {
			return nil, e
		}
		if e = w.serve(ctx, p); e != nil {
			return nil, e
		}
		server.ready.Addresses = append(server.ready.Addresses, w.local.String())
	}
	return server, nil
}

func (s *workloadServer) Ready() readyInfo { return s.ready }
func (s *workloadServer) Snapshot() map[string]int64 {
	counts := s.counters.snapshot()
	now := time.Now()
	var live int64
	for _, w := range s.endpoints {
		w.shared.registrationMu.Lock()
		for key, entry := range w.shared.bindings {
			if now.Before(entry.expires) {
				live++
			} else {
				delete(w.shared.bindings, key)
			}
		}
		w.shared.registrationMu.Unlock()
	}
	counts["fixture_active_bindings"] = live
	return counts
}
func (s *workloadServer) Close() error {
	var err error
	for _, w := range s.endpoints {
		err = errors.Join(err, w.ep.Close())
		w.shared.registrationMu.Lock()
		clear(w.shared.bindings)
		w.shared.registrationMu.Unlock()
	}
	return err
}

func (w *workloadEndpoint) acquire(ctx context.Context, p runPlan, address string) error {
	peer, err := netip.ParseAddrPort(address)
	if err != nil || peer.Port() == 0 || peer.Addr() != workloadBind.Addr() {
		return errors.New("invalid loopback workload peer")
	}
	w.peer = peer
	w.uri = workloadURI(peer, p.Transport)
	switch p.Transport {
	case "udp":
		return nil
	case "tcp":
		w.transport, err = w.ep.AcquireTCP(peer, sipforge.TCPAcquireOptions{})
	case "tls":
		w.transport, err = w.ep.AcquireTLS(peer, sipforge.TLSAcquireOptions{Policy: w.policy})
	case "ws", "wss":
		w.transport, err = w.ep.AcquireWebSocket(ctx, p.Transport+"://"+peer.String()+"/", endpoint.WebSocketAcquireOptions{TLSClientPolicy: w.policy})
	default:
		err = errors.New("unsupported workload transport")
	}
	if err != nil {
		return err
	}
	// The TCP/TLS acquisition may publish a connecting transport. Confirm
	// establishment before measurement or report the setup failure.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		info, ok := w.transport.StreamInfo()
		if !ok {
			return errors.New("workload stream unavailable")
		}
		switch info.State {
		case sipforge.StreamConnected:
			return nil
		case sipforge.StreamDisconnected:
			return fmt.Errorf("workload stream setup failed: %w", info.Err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func newWorkloadClient(ctx context.Context, p runPlan, ready readyInfo) (client *workloadClient, err error) {
	client = &workloadClient{plan: p, counters: new(workloadCounters)}
	owner := client
	defer func() {
		if err != nil {
			err = errors.Join(err, owner.Close())
		}
	}()
	if len(ready.Addresses) == 0 {
		return nil, errors.New("workload server has no listeners")
	}
	var cert tls.Certificate
	var policy *sipforge.TLSClientPolicy
	if p.Transport == "tls" || p.Transport == "wss" {
		policy, err = workloadTLSPolicy(ready.CA)
		if err != nil {
			return nil, err
		}
		if p.Transport == "tls" {
			cert, _, err = workloadIdentity()
			if err != nil {
				return nil, err
			}
		}
	}
	for range p.Endpoints {
		w, e := newWorkloadEndpoint(p, client.counters)
		if e != nil {
			return nil, e
		}
		client.endpoints = append(client.endpoints, w)
		w.policy = policy
		if e = w.observe(p); e != nil {
			return nil, e
		}
		if p.Transport != "ws" && p.Transport != "wss" {
			if e = w.listen(p, cert); e != nil {
				return nil, e
			}
		}
		_, e = w.ep.RegisterModule(sipforge.Module{Name: "performance-stateless-results", Priority: 100, ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			if p.Scenario != "stateless" && p.Scenario != "burst" && p.Scenario != "slow-reader" {
				return false
			}
			v, ok := w.shared.pending.Load(workloadHeader(in.Message(), "Call-ID"))
			if !ok {
				w.counters.unmatchedResponses.Add(1)
				return true
			}
			if in.Message().StatusCode() < 200 {
				return true
			}
			result := outcomeFailed
			if in.Message().StatusCode() == 200 && workloadHeader(in.Message(), "CSeq") == "1 OPTIONS" {
				result = outcomeSuccess
			}
			w.deliverWireResponse(v.(*workloadPending), result)
			return true
		}})
		if e != nil {
			return nil, e
		}
	}
	for i := range max(p.Endpoints, len(ready.Addresses)) {
		base := client.endpoints[i%p.Endpoints]
		route := *base
		// For non-UDP transports, acquisition returns an owned handle.
		if p.Transport != "udp" {
			route.transport = nil
		}
		client.routes = append(client.routes, &route)
		started := time.Now()
		if e := route.acquire(ctx, p, ready.Addresses[i%len(ready.Addresses)]); e != nil {
			return nil, e
		}
		if p.Transport != "udp" {
			client.acquiredStreams++
			client.setupConnectionNS += time.Since(started).Nanoseconds()
		}
		if p.Scenario == "slow-reader" {
			route.slow, err = newWorkloadSlowPeer(ctx, route.peer)
			if err != nil {
				return nil, err
			}
		}
	}
	return client, nil
}

func (c *workloadClient) Close() error {
	c.closed = true
	err := c.ReleaseSlowPeers()
	for _, w := range c.routes {
		if w.transport != nil && c.plan.Transport != "udp" {
			w.transport.Release()
		}
	}
	for _, w := range c.endpoints {
		err = errors.Join(err, w.ep.Close())
	}
	return err
}

func (c *workloadClient) Snapshot() map[string]int64 {
	counts := c.counters.snapshot()
	// Outbound acquisitions do not all deliver state callbacks through
	// a listener. Inspect the held route's actual state at sample time.
	var live int64
	if !c.closed && c.plan.Transport != "udp" {
		for _, w := range c.routes {
			if stream, ok := w.transport.StreamInfo(); ok && stream.State == sipforge.StreamConnected {
				live++
			}
		}
	}
	counts["observed_live_streams"] = live
	counts["observed_stream_establishments"] = c.acquiredStreams
	counts["setup_connection_count"] = c.acquiredStreams
	counts["setup_connection_ns_total"] = c.setupConnectionNS
	return counts
}

func (c *workloadClient) Run(ctx context.Context, id int) outcome {
	w := c.routes[id%len(c.routes)]
	w.counters.activeFlows.Add(1)
	defer w.counters.activeFlows.Add(-1)
	switch c.plan.Scenario {
	case "call":
		return w.runCall(ctx, id, c.plan)
	case "register", "register-auth":
		return w.runRegistration(ctx, id, c.plan)
	case "slow-reader":
		if id%8 != 0 {
			return w.slow.send(ctx, id, w.counters)
		}
		return w.runOptions(ctx, id, c.plan)
	default:
		return w.runOptions(ctx, id, c.plan)
	}
}

func workloadFailure(err error, admission bool) outcome {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return outcomeTimedOut
	case errors.Is(err, context.Canceled):
		return outcomeCanceled
	case admission || errors.Is(err, endpoint.ErrEndpointCapacity):
		return outcomeRejected
	default:
		return outcomeFailed
	}
}

func (w *workloadEndpoint) deliver(pending *workloadPending, result outcome) {
	if pending.delivered.Swap(true) {
		w.counters.duplicateCompletions.Add(1)
		return
	}
	pending.results <- result
}

func (w *workloadEndpoint) deliverWireResponse(pending *workloadPending, result outcome) {
	if pending.delivered.Swap(true) {
		w.counters.duplicateWireResponses.Add(1)
		return
	}
	pending.results <- result
}

func (w *workloadEndpoint) runOptions(ctx context.Context, id int, p runPlan) outcome {
	callID := fmt.Sprintf("flow-%d@performance.test", id)
	pending := &workloadPending{results: make(chan outcome, 1)}
	w.shared.pending.Store(callID, pending)
	defer w.shared.pending.Delete(callID)
	method, _ := sip.BorrowMethod([]byte("OPTIONS"))
	spec := sipforge.RequestSpec{Method: method, TargetText: []byte(w.uri), FromText: []byte("<sip:driver@127.0.0.1>"), ToText: []byte("<" + w.uri + ">"), CallIDText: []byte(callID), CSeq: 1, HasCSeq: true}
	payload := p.Payload
	if p.Scenario == "burst" {
		// In the first half of the arrival sequence use a large payload;
		// the remaining slots use small messages. For a paced run this
		// exercises small traffic after the high-water mark.
		half := int((phaseSlots(p.Warmup, p.Rate) + phaseSlots(p.Duration, p.Rate)) / 2)
		if id < half {
			payload = max(8<<10, payload)
			w.counters.largeRequests.Add(1)
		} else {
			payload = 16
			w.counters.smallRequests.Add(1)
		}
	}
	if payload > 0 {
		spec.TextBody = bytes.Repeat([]byte{'a'}, payload)
	}
	out, err := w.ep.NewRequest(spec)
	if err != nil {
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	opts := sipforge.StatelessOptions{Transport: w.transport, TLSClientPolicy: w.policy}
	if p.Scenario == "stateful" {
		_, err = w.ep.SendStatefulRequest(ctx, out, sipforge.StatefulRequestOptions{StatelessOptions: opts}, func(_ *sipforge.Transaction, e sipforge.TransactionEvent) {
			result := outcomeFailed
			switch {
			case e.Err != nil:
				w.counters.error(e.Err)
				result = workloadFailure(e.Err, false)
			case e.StatusCode == 408:
				result = outcomeTimedOut
			case e.StatusCode == 200 && e.Receive != nil && workloadHeader(e.Receive.Message(), "Call-ID") == callID && workloadHeader(e.Receive.Message(), "CSeq") == "1 OPTIONS":
				result = outcomeSuccess
			}
			w.deliver(pending, result)
		})
	} else {
		_, _, err = w.ep.SendRequest(ctx, out, opts, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
			if result.Err != nil {
				w.counters.error(result.Err)
				w.deliver(pending, workloadFailure(result.Err, false))
			}
			return false
		})
	}
	if err != nil {
		out.Release()
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	select {
	case result := <-pending.results:
		return result
	case <-ctx.Done():
		return workloadFailure(ctx.Err(), false)
	}
}

func workloadEffectiveSettings(endpoints []*workloadEndpoint) workloadSettings {
	var settings workloadSettings
	for _, w := range endpoints {
		settings.Limits = append(settings.Limits, w.limits)
		settings.Timers = append(settings.Timers, w.ep.TransactionTimers())
		if w.limits == (sipforge.EndpointLimits{}) {
			settings.ExpectedDefaults = true
		}
	}
	return settings
}

func (s *workloadServer) EffectiveSettings() workloadSettings {
	return workloadEffectiveSettings(s.endpoints)
}
func (c *workloadClient) EffectiveSettings() workloadSettings {
	return workloadEffectiveSettings(c.endpoints)
}
func (s *workloadServer) LastProtocolActivity() time.Time {
	return s.counters.lastProtocolActivity()
}
func (c *workloadClient) LastProtocolActivity() time.Time {
	return c.counters.lastProtocolActivity()
}
