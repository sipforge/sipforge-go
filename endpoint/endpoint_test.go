package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

const endpointTestWait = 3 * time.Second

func newEndpointTest(t *testing.T, cfg Config) *Endpoint {
	t.Helper()
	e, err := NewEndpoint(cfg)
	if err != nil || e == nil {
		t.Fatalf("NewEndpoint = %v, %v", e, err)
	}
	return e
}

func endpointAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(endpointTestWait):
		t.Fatal("waiting for endpoint progress timed out")
		var zero T
		return zero
	}
}

func endpointQuiet[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	select {
	case value := <-ch:
		t.Fatalf("unexpected endpoint event %+v", value)
	default:
	}
}

func endpointModuleNames(t *testing.T, e *Endpoint, want ...string) {
	t.Helper()
	mods, release := e.acquireModules()
	if release != nil {
		defer release()
	}
	names := make([]string, len(mods))
	for i, entry := range mods {
		if entry.id == 0 {
			t.Fatal("snapshot exposed an unassigned module ID")
		}
		names[i] = entry.module.Name
	}
	if !slices.Equal(names, want) {
		t.Fatalf("module snapshot = %v, want %v", names, want)
	}
}

func TestEndpointIdentityTimerOwnershipAndIsolation(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		cfg := Config{Name: "edge-probe", Limits: EndpointLimits{PendingTimers: 2, TimerWorkers: 1}}
		first := newEndpointTest(t, cfg)
		defer first.Close()
		second := newEndpointTest(t, Config{})
		defer second.Close()
		cfg.Name = "changed"
		if first.Name() != "edge-probe" || second.Name() != hostname || first.Parser() == nil || second.Parser() == nil ||
			first.timers == nil || first.timers == second.timers || first.io == nil || first.io == second.io {
			t.Fatalf("endpoint identity or services not isolated: first %q second %q", first.Name(), second.Name())
		}
		parser := first.Parser()
		var resource lifetime.Resource
		owner := requireLifetimeRef(t, &resource, "endpoint test caller")
		releaseOwner := sync.OnceFunc(func() { owner.Release() })
		defer releaseOwner()
		var canceled, fired scheduler.Entry
		events := make(chan *scheduler.Entry, 4)
		receive := func(_ *scheduler.Scheduler, entry *scheduler.Entry) { events <- entry }
		if !first.timers.Schedule(&canceled, time.Hour, &resource, receive) ||
			!first.timers.Schedule(&fired, time.Second, &resource, receive) {
			t.Fatal("endpoint did not admit its two local timers")
		}
		assertLifetimeRefs(t, &resource, 3)
		if second.timers.Cancel(&canceled) || !first.timers.Cancel(&canceled) {
			t.Fatal("timer cancellation escaped endpoint ownership")
		}
		assertLifetimeRefs(t, &resource, 2)
		time.Sleep(time.Second) // Advance fake time in this synctest bubble.
		synctest.Wait()
		if got := endpointAwait(t, events); got != &fired {
			t.Fatal("live endpoint delivered the wrong timer without polling")
		}
		assertLifetimeRefs(t, &resource, 1)
		endpointQuiet(t, events)

		var shutdown, independent scheduler.Entry
		if !first.timers.Schedule(&shutdown, time.Hour, &resource, receive) ||
			!second.timers.Schedule(&independent, 0, nil, receive) {
			t.Fatal("unable to schedule shutdown and independent work")
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		if first.Parser() != nil || shutdown.Active() || first.timers.Schedule(&shutdown, 0, nil, receive) {
			t.Fatal("closed endpoint still owns a live parser or admits timer work")
		}
		assertLifetimeRefs(t, &resource, 1)
		synctest.Wait()
		if got := endpointAwait(t, events); got != &independent {
			t.Fatal("closing one endpoint interrupted another endpoint's timers")
		}
		// Parser snapshots outlive the owning services and use only counted caller input.
		if request, err := parser.Parse([]byte("OPTIONS sip:alice@example.net SIP/2.0\r\n\r\n"), nil); err != nil || !request.IsRequest() {
			t.Fatalf("retained parser snapshot unusable after endpoint shutdown: %v", err)
		}
		endpointQuiet(t, events)
		releaseOwner()
	})
}

func TestEndpointSocketProgressSurvivesSiblingShutdown(t *testing.T) {
	first := newEndpointTest(t, Config{Name: "first"})
	defer first.Close()
	second := newEndpointTest(t, Config{Name: "second"})
	defer second.Close()
	local := netip.MustParseAddrPort("127.0.0.1:0")
	listener, err := socket.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	rx, err := second.io.RegisterUDP(listener)
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	target := listener.LocalAddr().(*net.UDPAddr).AddrPort()
	sender, err := socket.ListenUDP("udp4", local)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	from := sender.LocalAddr().(*net.UDPAddr).AddrPort()
	ctx, cancel := context.WithTimeout(context.Background(), endpointTestWait)
	defer cancel()

	var op socket.Operation
	type result struct {
		reg *socket.Registration
		op  *socket.Operation
		io  socket.IOResult
	}
	results := make(chan result, 4)
	dst := make([]byte, socket.DatagramBufferSize)
	out, pending, err := rx.ReadUDP(ctx, &op, socket.IOAsync, dst, 5, func(r *socket.Registration, operation *socket.Operation, got socket.IOResult) {
		results <- result{r, operation, got}
	})
	if err != nil || !pending || out != (socket.IOResult{}) {
		t.Fatalf("endpoint socket submission = %+v, %t, %v", out, pending, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first.io.Done():
	default:
		t.Fatal("first endpoint close returned before its socket service retired")
	}
	if reg, err := first.io.RegisterConnect(); reg != nil || err == nil {
		t.Fatalf("retired endpoint admitted new socket registration: %v, %v", reg, err)
	}
	payload := []byte("A\x00B")
	if n, err := socket.WriteDatagram(sender, payload, target); err != nil || n != len(payload) {
		t.Fatalf("loopback send = %d, %v", n, err)
	}
	event := endpointAwait(t, results)
	if event.reg != rx || event.op != &op || event.io.Err != nil || event.io.Count != len(payload) ||
		event.io.Datagram.Peer != from || !bytes.Equal(dst[:len(payload)], payload) {
		t.Fatalf("other endpoint's completion = %+v, payload %q", event, dst[:len(payload)])
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := listener.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("endpoint did not release its owned loopback socket: %v", err)
	}
	endpointQuiet(t, results)
}

func TestEndpointModuleOrderAndSynchronousExits(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{Modules: 3, ExitCallbacks: 3}})
	defer e.Close()
	var log []string
	hook := func(message string, servicesLive bool) func(*Endpoint) error {
		return func(owner *Endpoint) error {
			if owner != e {
				t.Errorf("hook %q observed endpoint %p; want %p", message, owner, e)
			} else if (owner.Parser() != nil) != servicesLive {
				t.Errorf("hook %q observed parser %p; want live = %t", message, owner.Parser(), servicesLive)
			}
			log = append(log, message)
			return nil
		}
	}
	for i, item := range []struct {
		name     string
		priority int
	}{{"A", 10}, {"B", 2}, {"C", 10}} {
		id, err := e.RegisterModule(Module{Name: item.name, Priority: item.priority,
			Load: hook("load "+item.name, true), Start: hook("start "+item.name, true),
			Stop: hook("stop "+item.name, false), Unload: hook("unload "+item.name, false)})
		if err != nil || id == 0 {
			t.Fatalf("registration %d returned %d, %v", i, id, err)
		}
	}
	endpointModuleNames(t, e, "B", "A", "C")
	if id, err := e.RegisterModule(Module{Name: "overflow"}); id != 0 || !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("module capacity refusal = %d, %v", id, err)
	}

	exit := func(name string) func(*Endpoint) {
		return func(owner *Endpoint) {
			if owner != e || owner.Parser() != nil {
				t.Errorf("exit %s received a foreign or live endpoint", name)
			}
			select {
			case <-owner.io.Done():
			default:
				t.Errorf("exit %s ran before I/O shutdown", name)
			}
			var probe scheduler.Entry
			if owner.timers.Schedule(&probe, 0, nil, func(*scheduler.Scheduler, *scheduler.Entry) {}) {
				t.Errorf("exit %s admitted timer work", name)
			}
			log = append(log, "exit "+name)
		}
	}
	exitA := exit("A")
	for _, callback := range []func(*Endpoint){exitA, exit("B"), exitA} {
		if err := e.RegisterExit(callback); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.RegisterExit(exit("over budget")); !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("exit registration capacity error = %v", err)
	}
	want := []string{"load A", "start A", "load B", "start B", "load C", "start C",
		"stop C", "stop A", "stop B", "unload C", "unload A", "unload B", "exit A", "exit B", "exit A"}
	if err := e.Close(); err != nil || !slices.Equal(log, want) {
		t.Fatalf("Close = %v, hook order %q; want %q", err, log, want)
	}
	if err := e.Close(); err != nil || !slices.Equal(log, want) {
		t.Fatalf("repeated Close invoked hooks or returned a different error: %v, %q", err, log)
	}
	if err := e.RegisterExit(exit("closed")); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("post-close exit registration = %v", err)
	}
	fresh := newEndpointTest(t, Config{})
	if err := fresh.Close(); err != nil || !slices.Equal(log, want) {
		t.Fatalf("fresh endpoint inherited previous exit registrations: %v, %q", err, log)
	}
}

func TestEndpointSetupRollbackAndStableError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// I/O validation follows timer startup. A leaked timer scheduler would
		// leave this bubble unable to finish after the constructor returns.
		bad, err := NewEndpoint(Config{Limits: EndpointLimits{SocketOperations: -1}})
		if bad != nil {
			_ = bad.Close()
		}
		var cause *EndpointError
		if bad != nil || !errors.As(err, &cause) || cause.Op == "" || cause.Err == nil || !errors.Is(err, cause.Err) {
			t.Fatalf("setup error = %v; want a retained endpoint service cause and no endpoint", err)
		}
		before := err.Error()
		fresh := newEndpointTest(t, Config{})
		if err := fresh.Close(); err != nil {
			t.Fatal(err)
		}
		if err.Error() != before || !errors.Is(err, cause.Err) {
			t.Fatal("setup error changed or lost its Go cause after fresh endpoint lifecycle")
		}
	})
}

func TestEndpointModuleLoadStartFailuresAndRemovalRetry(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{Modules: 1}})
	defer e.Close()
	const name = "recoverable"
	loadCause := errors.New("load failed")
	startCause := errors.New("start failed")
	stopCause := errors.New("stop failed")
	unloadCause := errors.New("unload failed")
	var log []string
	var loadErr, startErr, stopErr, unloadErr error
	module := Module{Name: name, Priority: -1,
		Load:   func(*Endpoint) error { log = append(log, "load"); return loadErr },
		Start:  func(*Endpoint) error { log = append(log, "start"); return startErr },
		Stop:   func(*Endpoint) error { log = append(log, "stop"); return stopErr },
		Unload: func(*Endpoint) error { log = append(log, "unload"); return unloadErr },
	}
	assertCause := func(err, want error) {
		t.Helper()
		var endpointErr *EndpointError
		if !errors.Is(err, want) || !errors.As(err, &endpointErr) || endpointErr.Module != name || endpointErr.Op == "" {
			t.Fatalf("module error = %v; want inspectable cause %v for %q", err, want, name)
		}
	}
	loadErr = loadCause
	id, err := e.RegisterModule(module)
	assertCause(err, loadCause)
	storedLoadError := err
	if id != 0 || !slices.Equal(log, []string{"load"}) {
		t.Fatalf("failed load issued ID %d or ran later hooks: %v", id, log)
	}
	endpointModuleNames(t, e)

	loadErr, startErr = nil, startCause
	id, err = e.RegisterModule(module)
	assertCause(err, startCause)
	if id != 0 || !slices.Equal(log, []string{"load", "load", "start"}) {
		t.Fatalf("failed start issued ID %d or ran teardown hooks: %v", id, log)
	}
	endpointModuleNames(t, e)

	startErr = nil
	id, err = e.RegisterModule(module)
	if err != nil || id == 0 {
		t.Fatalf("successful retry = %d, %v", id, err)
	}
	endpointModuleNames(t, e, name)
	stopErr = stopCause
	assertCause(e.RemoveModule(id), stopCause)
	endpointModuleNames(t, e, name)
	if log[len(log)-1] != "stop" {
		t.Fatalf("failed stop called unload: %v", log)
	}

	stopErr, unloadErr = nil, unloadCause
	assertCause(e.RemoveModule(id), unloadCause)
	endpointModuleNames(t, e)
	if log[len(log)-1] != "unload" {
		t.Fatalf("successful stop did not reach failing unload: %v", log)
	}
	if next, err := e.RegisterModule(Module{Name: name}); next != 0 || err == nil {
		t.Fatalf("unloaded retry state lost its reserved identity: %d, %v", next, err)
	}

	unloadErr = nil
	if err := e.RemoveModule(id); err != nil {
		t.Fatal(err)
	}
	wantLog := []string{"load", "load", "start", "load", "start", "stop", "stop", "unload", "unload"}
	if !slices.Equal(log, wantLog) {
		t.Fatalf("removal retry hook order = %q; want %q", log, wantLog)
	}
	if err := e.RemoveModule(id); err == nil {
		t.Fatal("removed module ID remained usable")
	}
	next, err := e.RegisterModule(Module{Name: name})
	if err != nil || next <= id {
		t.Fatalf("same name after removal got ID %d, %v; want new identity after %d", next, err, id)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	assertCause(storedLoadError, loadCause)
}

func TestEndpointModuleRemovalWaitsForProtectedTraversal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{})
		defer e.Close()
		var log []string
		id, err := e.RegisterModule(Module{Name: "pinned",
			Stop:   func(*Endpoint) error { log = append(log, "stop"); return nil },
			Unload: func(*Endpoint) error { log = append(log, "unload"); return nil }})
		if err != nil {
			t.Fatal(err)
		}
		mods, release := e.acquireModules()
		unpin := sync.OnceFunc(release)
		defer unpin()
		if len(mods) != 1 || mods[0].id != id {
			t.Fatal("expected pinned module in snapshot")
		}
		removed, closed := make(chan error, 1), make(chan error, 1)
		go func() { removed <- e.RemoveModule(id) }()
		synctest.Wait()
		endpointModuleNames(t, e)
		endpointQuiet(t, removed)
		if len(log) != 0 || mods[0].module.Name != "pinned" {
			t.Fatal("module teardown began during an active traversal")
		}
		go func() { closed <- e.Close() }()
		synctest.Wait()
		if e.Parser() != nil {
			t.Fatal("endpoint did not stop admission while waiting for removal")
		}
		endpointQuiet(t, removed)
		endpointQuiet(t, closed)
		unpin()
		if err := endpointAwait(t, removed); err != nil {
			t.Fatal(err)
		}
		if err := endpointAwait(t, closed); err != nil || !slices.Equal(log, []string{"stop", "unload"}) {
			t.Fatalf("concurrent Close = %v, hook sequence %v", err, log)
		}
	})
}

func TestEndpointCloseWaitsForAdmittedModuleAndRetainsFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{Modules: 2}})
		defer e.Close()
		entered, proceed := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(proceed) })
		defer unblock()
		stopCause := errors.New("shutdown stop failed")
		var log []string
		type result struct {
			id  ModuleID
			err error
		}
		registered := make(chan result, 1)
		go func() {
			id, err := e.RegisterModule(Module{Name: "pending",
				Load: func(*Endpoint) error {
					log = append(log, "load")
					close(entered)
					<-proceed
					return nil
				},
				Start:  func(*Endpoint) error { log = append(log, "start"); return nil },
				Stop:   func(*Endpoint) error { log = append(log, "stop"); return stopCause },
				Unload: func(*Endpoint) error { log = append(log, "unload"); return nil }})
			registered <- result{id, err}
		}()
		endpointAwait(t, entered)
		endpointModuleNames(t, e)
		if id, err := e.RegisterModule(Module{Name: "pending"}); id != 0 || err == nil {
			t.Fatalf("unpublished module name was not reserved: %d, %v", id, err)
		}
		closed := make(chan error, 2)
		go func() { closed <- e.Close() }()
		go func() { closed <- e.Close() }()
		synctest.Wait()
		endpointQuiet(t, closed)
		endpointQuiet(t, registered)
		if id, err := e.RegisterModule(Module{Name: "too late"}); id != 0 || !errors.Is(err, ErrEndpointClosed) {
			t.Fatalf("close did not stop registration admission: %d, %v", id, err)
		}
		unblock()
		registration := endpointAwait(t, registered)
		if registration.id == 0 || registration.err != nil {
			t.Fatalf("admitted registration did not return its identity: %+v", registration)
		}
		first, second := endpointAwait(t, closed), endpointAwait(t, closed)
		if first != second || !errors.Is(first, stopCause) || e.Close() != first || //nolint:errorlint // Repeated Close calls must return the same stored error.
			!slices.Equal(log, []string{"load", "start", "stop"}) {
			t.Fatalf("concurrent close results = (%v, %v), lifecycle calls %v", first, second, log)
		}
		var failure *EndpointError
		if !errors.As(first, &failure) || failure.Module != "pending" || failure.Op == "" {
			t.Fatalf("close lost the module failure context: %v", first)
		}
	})
}

func expectEndpointCapability(t *testing.T, e *Endpoint, kind sip.HeaderType, want ...string) {
	t.Helper()
	h, found := e.Capability(kind)
	values, typed := h.ListValues()
	if !found || !typed || h.Type() != kind || len(values) != len(want) {
		t.Fatalf("capability %d = values %q, present %t, typed %t", kind, values, found, typed)
	}
	for i := range want {
		if string(values[i]) != want[i] {
			t.Errorf("capability %d index %d = %q, want %q", kind, i, values[i], want[i])
		}
	}
}

func TestEndpointTypedCapabilitiesAndAtomicRefusal(t *testing.T) {
	e := newEndpointTest(t, Config{Limits: EndpointLimits{CapabilityItems: 2}})
	defer e.Close()
	for _, kind := range []sip.HeaderType{sip.HeaderAccept, sip.HeaderAllow, sip.HeaderSupported} {
		if _, ok := e.Capability(kind); ok || e.HasCapability(kind, []byte("example")) {
			t.Errorf("fresh endpoint returned capability %v", kind)
		}
	}
	if err := e.AddCapabilities(sip.HeaderSupported); err != nil {
		t.Fatal(err)
	}
	if _, found := e.Capability(sip.HeaderSupported); found {
		t.Error("zero entries unexpectedly published an empty bucket")
	}

	text := []byte("Example")
	id, err := e.RegisterModule(Module{Name: "supplier", Start: func(holder *Endpoint) error {
		return holder.AddCapabilities(sip.HeaderSupported, text)
	}})
	if err != nil {
		t.Fatal(err)
	}
	clear(text)
	if !e.HasCapability(sip.HeaderSupported, []byte("eXample")) || e.HasCapability(sip.HeaderSupported, []byte("exam")) ||
		e.HasCapability(sip.HeaderAllow, []byte("example")) {
		t.Fatal("membership did not compare whole tokens within the selected bucket")
	}
	if err := e.AddCapabilities(sip.HeaderSupported, []byte("two"), []byte("three")); !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("oversized capability addition = %v", err)
	}
	expectEndpointCapability(t, e, sip.HeaderSupported, "Example")
	if err := e.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS"), []byte("invalid method")); err == nil {
		t.Fatal("invalid method item accepted")
	}
	if _, found := e.Capability(sip.HeaderAllow); found {
		t.Fatal("rejected malformed addition partially published its prefix")
	}
	if err := e.AddCapabilities(sip.HeaderSupported, []byte("Two")); err != nil {
		t.Fatal(err)
	}
	if err := e.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS")); err != nil {
		t.Fatal(err)
	}
	if err := e.AddCapabilities(sip.HeaderAccept, []byte("application/example;note=\"one,two\"")); err != nil {
		t.Fatal(err)
	}
	if err := e.AddCapabilities(sip.HeaderRequire, []byte("not-endpoint-managed")); err == nil {
		t.Error("unsupported endpoint capability kind accepted")
	}
	if err := e.RemoveModule(id); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := e.Capability(sip.HeaderSupported)
	expectEndpointCapability(t, e, sip.HeaderSupported, "Example", "Two")
	expectEndpointCapability(t, e, sip.HeaderAllow, "OPTIONS")
	expectEndpointCapability(t, e, sip.HeaderAccept, "application/example;note=\"one,two\"")
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, found := e.Capability(sip.HeaderSupported); found || e.HasCapability(sip.HeaderSupported, []byte("Example")) {
		t.Fatal("capability queries still observe closed endpoint state")
	}
	if err := e.AddCapabilities(sip.HeaderSupported, []byte("closed")); !errors.Is(err, ErrEndpointClosed) {
		t.Fatalf("capability admission on closed endpoint = %v", err)
	}
	values, ok := snapshot.ListValues()
	if !ok || len(values) != 2 || string(values[0]) != "Example" || string(values[1]) != "Two" {
		t.Fatalf("retained capability snapshot changed after teardown: %q, %t", values, ok)
	}
	fresh := newEndpointTest(t, Config{})
	defer fresh.Close()
	if _, ok := fresh.Capability(sip.HeaderSupported); ok {
		t.Fatal("fresh endpoint inherited capability entries")
	}
}

func TestEndpointConfiguredHeaderParserIsLocalAndRetainable(t *testing.T) {
	malformed := errors.New("endpoint custom header value rejected")
	var diagnostics []*sip.ParseError
	registrations := []sip.HeaderParserRegistration{{
		Name: "X-Endpoint-Mode", Alias: "xe",
		Parse: func(v []byte) (sip.Header, int, error) {
			if string(v) == "bad value" {
				return sip.Header{}, 0, malformed
			}
			h, err := sip.NewGenericHeader([]byte("X-Callback"), []byte("custom value"))
			return h, len(v), err
		},
	}}
	configured := newEndpointTest(t, Config{
		HeaderParsers:   registrations,
		ParseDiagnostic: func(err *sip.ParseError) { diagnostics = append(diagnostics, err) },
	})
	defer configured.Close()
	ordinary := newEndpointTest(t, Config{})
	defer ordinary.Close()
	registrations[0] = sip.HeaderParserRegistration{}

	source := []byte("OPTIONS sip:alice@example.net SIP/2.0\r\nXE: ordinary value\r\n\r\n")
	parser := configured.Parser()
	modified := configured.Parser()
	*modified = sip.Parser{}
	fresh := configured.Parser()
	for _, tt := range []struct {
		label       string
		p           *sip.Parser
		name, value string
	}{
		{"retained snapshot", parser, "X-Endpoint-Mode", "custom value"},
		{"fresh snapshot", fresh, "X-Endpoint-Mode", "custom value"},
		{"overwritten snapshot", modified, "XE", "ordinary value"},
		{"ordinary endpoint", ordinary.Parser(), "XE", "ordinary value"},
	} {
		message, err := tt.p.Parse(source, nil)
		if err != nil {
			t.Fatalf("%s: %v", tt.label, err)
		}
		h, found := message.HeaderAt(0)
		if !found || string(h.Name()) != tt.name || string(h.WireName()) != "XE" || string(h.Value()) != tt.value {
			t.Fatalf("%s header = %q: %q, wire %q, present %t", tt.label, h.Name(), h.Value(), h.WireName(), found)
		}
	}
	source = []byte("OPTIONS sip:alice@example.net SIP/2.0\r\nXE: bad value\r\nX-Keep: present\r\n\r\n")
	message, err := parser.Parse(source, nil)
	if err != nil || message.HeaderCount() != 1 || len(diagnostics) != 1 ||
		diagnostics[0].Header != "XE" || diagnostics[0].Line != 2 || !errors.Is(diagnostics[0], malformed) {
		t.Fatalf("configured parser recovery = %d fields, %v, diagnostics %v", message.HeaderCount(), err, diagnostics)
	}
	message, err = ordinary.Parser().Parse(source, nil)
	if err != nil || message.HeaderCount() != 2 || len(diagnostics) != 1 {
		t.Fatalf("ordinary parser received foreign diagnostic or registry: %d fields, %v, diagnostics %v",
			message.HeaderCount(), err, diagnostics)
	}
	if err := configured.Close(); err != nil || configured.Parser() != nil {
		t.Fatalf("configured endpoint close = %v, live parser after close %v", err, configured.Parser())
	}
	for i, snapshot := range []*sip.Parser{parser, fresh} {
		h, _, err := snapshot.ParseHeaderValue([]byte("xe"), []byte("ordinary value"))
		if err != nil || string(h.Name()) != "X-Endpoint-Mode" || string(h.Value()) != "custom value" {
			t.Fatalf("retained parser snapshot %d after close = %q: %q, %v", i, h.Name(), h.Value(), err)
		}
	}
	h, _, err := ordinary.Parser().ParseHeaderValue([]byte("xe"), []byte("ordinary value"))
	if err != nil || string(h.Value()) != "ordinary value" || string(h.Name()) != "xe" {
		t.Fatalf("ordinary endpoint inherited custom registry: %q: %q, %v", h.Name(), h.Value(), err)
	}
}
func assertLifetimeRefs(t *testing.T, resource *lifetime.Resource, want int) {
	t.Helper()
	got := resource.RefCount()
	if got != want {
		t.Fatalf("reference count = %d, want %d", got, want)
	}
}

func requireLifetimeRef(t *testing.T, resource *lifetime.Resource, owner string) lifetime.Ref {
	t.Helper()
	ref, ok := resource.Retain(owner)
	if !ok {
		t.Fatalf("retain for %q failed", owner)
	}
	return ref
}
