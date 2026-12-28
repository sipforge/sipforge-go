package dns

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
)

func TestServiceInitialCloseDoesNotNotifyRejectedSubmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := NewResolver(ResolverConfig{})
		if err != nil {
			t.Fatal(err)
		}
		events := make(chan ServiceResult, 1)
		s := registerProvisionalServiceTest(t, r, events)
		closed := make(chan error, 1)
		go func() { closed <- r.CloseWithNotification() }()
		synctest.Wait()
		notifiedBeforeAdmission := len(events) != 0
		closedBeforeAdmission := len(closed) != 0
		_, err = r.submitServicePacket(s.ctx, "_service._udp.test", func(QueryResult) {
			t.Error("rejected DNS submission notified")
		})
		s.rejectInitial()
		if !errors.Is(err, ErrResolverClosed) {
			t.Fatalf("initial rejection = %v", err)
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if notifiedBeforeAdmission || closedBeforeAdmission {
			t.Fatal("notifying Close did not wait for provisional admission")
		}
		select {
		case got := <-events:
			t.Fatalf("rejected service unexpectedly notified: %+v", got)
		default:
		}
	})
}

func TestServiceInitialCancellationWinsAfterNativeAdmission(t *testing.T) {
	r, err := NewResolver(ResolverConfig{Settings: DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "_service._udp.test"
	if err := r.Insert(&Packet{Flags: FlagResponse | uint16(RCodeNameError),
		Questions: []Question{{Name: owner, Type: TypeSRV, Class: ClassIN}}}, true); err != nil {
		t.Fatal(err)
	}
	events := make(chan ServiceResult, 1)
	s := registerProvisionalServiceTest(t, r, events)
	request := serviceRequest{owner: owner, base: "test", baseOwner: "test"}
	child, submitErr := r.submitServicePacket(s.ctx, owner, func(result QueryResult) {
		s.receiveInitial(request, result)
	})
	if submitErr != nil {
		s.rejectInitial()
		t.Fatal(submitErr)
	}
	won := s.finish(ServiceResult{Err: context.Canceled}, true, "service_cancel")
	notifiedBeforeAdmission := len(events) != 0
	s.acceptInitial(request, child)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if child != nil || !won || notifiedBeforeAdmission {
		t.Fatal("service failed to stage cancellation across synchronous native admission")
	}
	select {
	case outcome := <-events:
		if outcome.Endpoints != nil || !errors.Is(outcome.Err, context.Canceled) {
			t.Fatalf("outcome = %+v, want cancellation without endpoints", outcome)
		}
	default:
		t.Fatal("admitted service did not deliver staged cancellation")
	}
	if s.Cancel(true) || len(events) != 0 {
		t.Fatal("admitted service completed a second time")
	}
}

func TestServiceCloseClaimsAllAggregatesBeforeNotifying(t *testing.T) {
	peer := exchangeTestPeer(t)
	settings := DefaultSettings()
	settings.Servers = []netip.AddrPort{peer.LocalAddr().(*net.UDPAddr).AddrPort()}
	settings.RetryDelay = time.Minute
	r, err := NewResolver(ResolverConfig{Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	type observation struct {
		result        ServiceResult
		canceledOther bool
	}
	var first, second atomic.Pointer[ServiceQuery]
	events := make(chan observation, 2)
	observeClose := func(other *atomic.Pointer[ServiceQuery]) func(ServiceResult) {
		return func(result ServiceResult) {
			events <- observation{result: result, canceledOther: other.Load().Cancel(false)}
		}
	}
	q, err := r.ResolveService(t.Context(), "_service._udp.", "first.test", 5060, ServiceOptions{}, observeClose(&second))
	if err != nil || q == nil {
		t.Fatalf("first service did not start: %v", err)
	}
	first.Store(q)
	q, err = r.ResolveService(t.Context(), "_service._udp.", "second.test", 5060, ServiceOptions{}, observeClose(&first))
	if err != nil || q == nil {
		t.Fatalf("second service did not start: %v", err)
	}
	second.Store(q)
	if err := r.CloseWithNotification(); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("close notified %d of 2 services", len(events))
	}
	for range 2 {
		got := <-events
		if got.canceledOther || got.result.Endpoints != nil || !errors.Is(got.result.Err, context.Canceled) {
			t.Fatalf("close notification = %+v, canceled another service = %t", got.result, got.canceledOther)
		}
	}
}

func TestServiceInlineReturnWaitsForConcurrentCancellationCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := &serviceCacheGate{childStarted: make(chan struct{}), releaseChild: make(chan struct{})}
		r, err := NewResolver(ResolverConfig{
			Settings: DefaultSettings(), Logging: LoggingConfig{Level: logging.Debug, Backend: gate, Output: io.Discard},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		const owner, target = "_service._udp.test", "target.test"
		for _, answer := range []Record{
			{Name: owner, Type: TypeSRV, Class: ClassIN, SRV: SRVData{Port: 5060, Target: target}},
			{Name: target, Type: TypeA, Class: ClassIN, Address: netip.MustParseAddr("192.0.2.1")},
		} {
			if err := r.Insert(&Packet{Flags: FlagResponse, Answers: []Record{answer}}, true); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events := make(chan ServiceResult, 1)
		releaseCallback := make(chan struct{})
		type admission struct {
			handle *ServiceQuery
			err    error
		}
		returned := make(chan admission, 1)
		go func() {
			handle, err := r.ResolveService(ctx, "_service._udp.", "test", 5060, ServiceOptions{}, func(result ServiceResult) {
				events <- result
				<-releaseCallback
			})
			returned <- admission{handle: handle, err: err}
		}()
		<-gate.childStarted
		cancel()
		outcome := <-events
		close(gate.releaseChild)
		synctest.Wait()
		returnedDuringCallback := len(returned) != 0
		close(releaseCallback)
		got := <-returned
		if returnedDuringCallback || got.handle != nil || got.err != nil {
			t.Fatalf("inline admission returned during callback=%t, handle=%v, error=%v", returnedDuringCallback, got.handle, got.err)
		}
		if outcome.Endpoints != nil || !errors.Is(outcome.Err, context.Canceled) {
			t.Fatalf("inline cancellation result = %+v", outcome)
		}
	})
}

type serviceCacheGate struct {
	hits         atomic.Int32
	childStarted chan struct{}
	releaseChild chan struct{}
}

func (g *serviceCacheGate) NewLoggingSink(logging.Config) (logging.Sink, error) { return g, nil }
func (*serviceCacheGate) TraceContext(context.Context) logging.TraceContext {
	return logging.TraceContext{}
}
func (*serviceCacheGate) Enabled(logging.Level) bool { return true }

func (g *serviceCacheGate) Log(_ logging.Level, _ string, fields ...logging.Field) {
	for _, field := range fields {
		if field.Key() == "operation" && field.StringValue() == "cache_hit" && g.hits.Add(1) == 2 {
			close(g.childStarted)
			<-g.releaseChild
			return
		}
	}
}

func registerProvisionalServiceTest(t *testing.T, r *Resolver, events chan<- ServiceResult) *ServiceQuery {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s := &ServiceQuery{resolver: r, ctx: ctx, cancel: cancel, retired: make(chan struct{}), starting: true, resources: serviceResources{
		callback: func(result ServiceResult) { events <- result },
	}}
	if err := r.registerService(s); err != nil {
		cancel()
		t.Fatal(err)
	}
	return s
}

func TestServicePrefixRequiresUnescapedTerminalDot(t *testing.T) {
	for _, prefix := range []string{"", ".", "_service._udp", `_service._udp\.`} {
		if _, _, err := prepareServiceRequest(prefix, "test", 5060, ServiceOptions{}); !errors.Is(err, ErrInvalidName) {
			t.Fatalf("prefix %q was accepted: %v", prefix, err)
		}
	}
	const prefix, domain = `_ser\.vice._udp.`, `E\..test.`
	name, request, err := prepareServiceRequest(prefix, domain, 5060, ServiceOptions{})
	if err != nil || name != prefix+domain || request.owner != `_ser\046vice._udp.E\046.test` ||
		request.base != domain || request.baseOwner != `E\046.test` {
		t.Fatalf("wire name %q, canonical owner %q, base %q, err %v", name, request.owner, request.baseOwner, err)
	}
}
