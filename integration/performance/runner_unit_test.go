package performance_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanBounds(t *testing.T) {
	valid := defaultPlan()
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	for name, modify := range map[string]func(*runPlan){
		"negative rate":       func(p *runPlan) { p.Rate = -1 },
		"zero rate":           func(p *runPlan) { p.Rate = 0 },
		"overflow rate":       func(p *runPlan) { p.Rate = math.MaxInt },
		"overflow duration":   func(p *runPlan) { p.Duration = time.Duration(math.MaxInt64) },
		"overflow arrivals":   func(p *runPlan) { p.Rate = maxRate; p.Duration = time.Hour },
		"oversized output":    func(p *runPlan) { p.MaxOutput = maxOutput + 1 },
		"unbounded in flight": func(p *runPlan) { p.InFlight = maxInFlight + 1 },
		"oversized payload":   func(p *runPlan) { p.Payload = maxMessageBytes + 1 },
		"invalid transport":   func(p *runPlan) { p.Transport = "example.net" },
		"invalid loss":        func(p *runPlan) { p.DropFinal = true },
		"hold exceeds drain":  func(p *runPlan) { p.Hold = p.Drain + time.Second },
		"maximum endpoints":   func(p *runPlan) { p.Endpoints = 17 },
	} {
		t.Run(name, func(t *testing.T) {
			p := valid
			modify(&p)
			if p.validate() == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}

func TestPlanRejectsDestinationAndOversize(t *testing.T) {
	for _, address := range []string{"192.0.2.1:5060", "example.net:5060", "127.0.0.1:0", "[::]:1234", "0.0.0.0:1234"} {
		if (readyInfo{Addresses: []string{address}}).validate() == nil {
			t.Fatalf("unsafe address accepted: %s", address)
		}
	}
	for _, address := range []string{"127.0.0.1:5060", "[::1]:5060"} {
		if err := (readyInfo{Addresses: []string{address}}).validate(); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	for _, input := range []string{
		`{"Destination":"192.0.2.1:5060"}`, `{} {}`, `{}` + strings.Repeat(" ", 64<<10),
	} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPlan(path, defaultPlan()); err == nil {
			t.Fatal("unsafe or malformed plan accepted")
		}
	}
	var out bytes.Buffer
	if err := encodeWire(&out, strings.Repeat("x", maxWireOutput)); err == nil || out.Len() != 0 {
		t.Fatalf("oversized command: error=%v, bytes=%d", err, out.Len())
	}
}

func TestPrivateRunDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := privateRunDirectory(cwd); err == nil {
		t.Fatal("output accepted inside checkout")
	}
	dir, err := privateRunDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0700 {
		t.Fatalf("output permissions %o", got)
	}
}

func testProbe(t *testing.T, mode string) *childProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child, err := launchWorker(executable, workerRequest{Probe: mode})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-child.done:
		default:
			_ = child.stop()
		}
	})
	return child
}

func TestWorkerStartupFailure(t *testing.T) {
	child := testProbe(t, "startup-error")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := child.awaitReady(ctx, true); err == nil {
		t.Fatal("worker startup failure omitted")
	}
	if err := child.stop(); err != nil {
		t.Fatal(err)
	}
}

func testWorkerSocketReleased(t *testing.T, address string) {
	t.Helper()
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("worker socket still bound: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerCancellation(t *testing.T) {
	child := testProbe(t, "ready")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	event, err := child.awaitReady(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.send(workerCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	ready, err := child.next(ctx)
	if err != nil || ready.Phase != "ready" {
		t.Fatalf("ready worker: phase=%q error=%v", ready.Phase, err)
	}
	if err := child.stop(); err != nil {
		t.Fatal(err)
	}
	testWorkerSocketReleased(t, event.Ready.Addresses[0])
}

func TestWorkerParentTimeout(t *testing.T) {
	child := testProbe(t, "blocked")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	event, err := child.awaitReady(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.send(workerCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	blocked, err := child.next(ctx)
	if err != nil || blocked.Phase != "blocked" {
		t.Fatalf("blocked worker: phase=%q error=%v", blocked.Phase, err)
	}
	// The listener is already blocked. An expired controller deadline cannot
	// wait for its result, and shutdown must forcibly reap the process.
	expired, cancelExpired := context.WithCancel(t.Context())
	cancelExpired()
	if _, err := child.next(expired); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected parent timeout, got %v", err)
	}
	if err := child.stop(); err == nil {
		t.Fatal("missing forced retirement error")
	}
	testWorkerSocketReleased(t, event.Ready.Addresses[0])
}

func TestIndependentExecutableIdentity(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	first, err := executableIdentity(executable)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.SHA256) != 64 || first.GoVersion == "" {
		t.Fatalf("incomplete executable identity: %+v", first)
	}
	copyPath := filepath.Join(t.TempDir(), "peer.test")
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, data, 0700); err != nil {
		t.Fatal(err)
	}
	second, err := executableIdentity(copyPath)
	if err != nil || first.SHA256 != second.SHA256 {
		t.Fatalf("copied peer identity mismatch: %v", err)
	}
	child, err := launchWorker(copyPath, workerRequest{Probe: "startup-error"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.stop() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := child.awaitReady(ctx, true); err == nil {
		t.Fatal("independent peer worker omitted expected failure")
	}
}

func TestWorkerPartialStartupFailure(t *testing.T) {
	server := testProbe(t, "ready")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	event, err := server.awaitReady(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	peer := testProbe(t, "startup-error")
	if _, err := peer.awaitReady(ctx, false); err == nil {
		t.Fatal("peer startup should fail")
	}
	if err := peer.stop(); err != nil {
		t.Fatal(err)
	}
	// The listening child has not started processing traffic yet. The same
	// controller cleanup used by runTrial must release its socket.
	_ = server.stop()
	testWorkerSocketReleased(t, event.Ready.Addresses[0])
}

func TestRecoveryClassification(t *testing.T) {
	request := workerRequest{Server: true, Plan: defaultPlan()}
	cutoff := time.Now()
	observe := func(counts map[string]int64, age time.Duration) recoveryEvidence {
		return observeRecovery(request, workloadSettings{}, counts, cutoff, cutoff.Add(-age))
	}
	if got := observe(map[string]int64{"observed_live_server_transactions": 2}, 100*time.Second); !got.ObservedOutstanding {
		t.Fatal("observed retained server transactions omitted")
	}
	if got := observe(map[string]int64{"observed_live_streams": 1}, time.Second); got.ObservedOutstanding || got.InferredRetention {
		t.Fatal("persistent idle stream incorrectly counted as outstanding flow")
	}
	for _, counter := range []string{"active_registered_flows", "fixture_active_bindings"} {
		if got := observe(map[string]int64{counter: 1}, time.Second); !got.ObservedOutstanding {
			t.Fatalf("outstanding registration counter %s omitted", counter)
		}
	}
	request.Server = false
	request.Plan.Scenario = "stateful"
	for name, age := range map[string]time.Duration{
		"short drain":           time.Second,
		"late final":            time.Second,
		"activity raced cutoff": -time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			request.Plan.Drain = 40 * time.Second // Nominal drain alone proves nothing.
			got := observe(map[string]int64{"received_responses": 1}, age)
			if !got.InferredRetention || got.RequiredQuiet != 5*time.Second || got.LastActivityAge == nil {
				t.Fatalf("missed inferred retention: %+v", got)
			}
		})
	}
	if got := observe(map[string]int64{"received_responses": 1}, 5*time.Second); got.InferredRetention {
		t.Fatal("elapsed Timer K incorrectly identified as outstanding")
	}
	missing := observeRecovery(request, workloadSettings{}, map[string]int64{"received_responses": 1}, cutoff, time.Time{})
	if !missing.InferredRetention || missing.LastActivityAge != nil {
		t.Fatal("missing timestamp incorrectly established retention expiry")
	}

	request.Plan.Transport = "tcp"
	request.Plan.Scenario = "call"
	for _, server := range []bool{false, true} {
		request.Server = server
		if got := observe(map[string]int64{"received_responses": 1}, 20*time.Second); !got.InferredRetention || got.RequiredQuiet != 32*time.Second {
			t.Fatalf("reliable INVITE retention ignored (server %t): %+v", server, got)
		}
		if got := observe(map[string]int64{"received_responses": 1}, 33*time.Second); got.InferredRetention {
			t.Fatalf("elapsed reliable INVITE retention classified as outstanding (server %t): %+v", server, got)
		}
	}
	request.Plan.Scenario = "register-auth"
	if got := observe(map[string]int64{"received_responses": 1}, time.Millisecond); got.InferredRetention {
		t.Fatal("invented retention for reliable registration")
	}
}
