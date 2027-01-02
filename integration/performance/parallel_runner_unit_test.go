package performance_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParallelGeneratorAssignmentsPreserveAggregateBound(t *testing.T) {
	for _, n := range []int{1, 2, 4, 8} {
		for _, endpoints := range []int{1, 2, 4} {
			if n%endpoints != 0 {
				continue
			}
			for _, limit := range []int{n, n + 1, n*3 - 1, maxInFlight} {
				if limit < n {
					continue
				}
				p := defaultPlan()
				p.Generators, p.Endpoints, p.InFlight = n, endpoints, limit
				want := make([]int, n)
				for slot := range limit {
					want[slot%n]++
				}
				var total int
				for i := range n {
					got := generatorAssignment(p, i)
					if got.Index != i || got.Endpoint != i%endpoints || got.InFlight != want[i] || got.InFlight <= 0 {
						t.Fatalf("assignment %d of %d, limit %d, endpoints %d = %+v; want share %d", i, n, limit, endpoints, got, want[i])
					}
					total += got.InFlight
				}
				if total != p.InFlight {
					t.Fatalf("allocated %d/%d in-flight slots", total, p.InFlight)
				}
			}
		}
	}
}

type parallelFakeCommands struct {
	input  *os.File
	reader *bufio.Reader
}

func parallelFakeWorker(t *testing.T, c *parallelController, index int) parallelFakeCommands {
	t.Helper()
	input, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close(); _ = output.Close() })
	c.workers[index] = &parallelWorker{child: &childProcess{command: output}}
	return parallelFakeCommands{input, bufio.NewReader(input)}
}

func (f parallelFakeCommands) requireCommand(t *testing.T, action, phase string) {
	t.Helper()
	if err := f.input.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := f.reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var got workerCommand
	if err := json.Unmarshal(line, &got); err != nil || got.Action != action || got.Phase != phase {
		t.Fatalf("command = %+v, %v; want action %q phase %q", got, err, action, phase)
	}
}

func (f parallelFakeCommands) requireQuiet(t *testing.T) {
	t.Helper()
	if err := f.input.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if line, err := f.reader.ReadBytes('\n'); len(line) != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("premature command %q, error %v", line, err)
	}
}

func TestParallelControllerPhaseBarrierAndCutoffAcknowledgement(t *testing.T) {
	c := newParallelController(2)
	// Use direct event handoffs so an event is delivered only when the
	// controller has processed the previously delivered event.
	c.events = make(chan indexedWorkerEvent)
	server, first, second := parallelFakeWorker(t, c, 0), parallelFakeWorker(t, c, 1), parallelFakeWorker(t, c, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.run(ctx, 2) }()
	send := func(index int, event workerEvent) {
		t.Helper()
		select {
		case c.events <- indexedWorkerEvent{worker: index, event: event}:
		case err := <-done:
			t.Fatalf("controller terminated prematurely: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, phase := range []string{"warmup", "loaded", "active", "draining", "cutoff"} {
		send(1, workerEvent{Phase: phase})
	}
	server.requireQuiet(t)
	first.requireQuiet(t)
	second.requireQuiet(t)
	for _, phase := range []string{"warmup", "loaded", "active", "draining", "cutoff"} {
		send(2, workerEvent{Phase: phase})
		server.requireCommand(t, "phase", phase)
	}
	// Even when every generator reached cutoff, neither can close until
	// the server captures its own cutoff and acknowledges it.
	first.requireQuiet(t)
	second.requireQuiet(t)
	send(0, workerEvent{Phase: "cutoff"})
	first.requireCommand(t, "phase-ack", "cutoff")
	second.requireCommand(t, "phase-ack", "cutoff")
	send(1, workerEvent{Phase: "drained"})
	send(1, workerEvent{Result: &workerResult{CutoffCaptured: true}})
	server.requireQuiet(t)
	send(2, workerEvent{Phase: "drained"})
	server.requireCommand(t, "phase", "drained")
	send(2, workerEvent{Result: &workerResult{CutoffCaptured: true}})
	server.requireCommand(t, "finish", "")
	send(0, workerEvent{Result: &workerResult{CutoffCaptured: true}})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestParallelControllerReapsWorkersAfterStartupFailure(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := newParallelController(2)
	result := trialResult{Generators: []generatorResult{{Index: 0}, {Index: 1}}}
	collected := false
	defer func() {
		if !collected {
			_ = c.collect(&result)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var addresses []string
	for index, probe := range []string{"ready", "blocked"} {
		if err := c.launch(index, executable, workerRequest{Probe: probe}); err != nil {
			t.Fatal(err)
		}
		ready, err := c.next(ctx)
		if err != nil || ready.worker != index || ready.event.Ready == nil {
			t.Fatalf("worker %d readiness = %+v, %v", index, ready, err)
		}
		addresses = append(addresses, ready.event.Ready.Addresses[0])
		if err := c.send(index, workerCommand{Action: "start"}); err != nil {
			t.Fatal(err)
		}
		started, err := c.next(ctx)
		if err != nil || started.worker != index || started.event.Phase != probe {
			t.Fatalf("worker %d startup = %+v, %v", index, started, err)
		}
	}
	if err := c.launch(2, executable, workerRequest{Probe: "startup-error"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.next(ctx); err == nil || !strings.Contains(err.Error(), "generator 1") {
		t.Fatalf("missing generator-specific startup failure: %v", err)
	}
	err = c.collect(&result)
	collected = true
	if err == nil || !strings.Contains(err.Error(), "generator 0") {
		t.Fatalf("missing blocked generator forced retirement: %v", err)
	}
	for i, worker := range c.workers {
		select {
		case <-worker.child.done:
			if worker.child.cmd.ProcessState == nil {
				t.Fatalf("worker %d has no reaped process state", i)
			}
		default:
			t.Fatalf("worker %d remained running", i)
		}
	}
	for _, address := range addresses {
		testWorkerSocketReleased(t, address)
	}
	if result.Generators[0].DriverHash != "probe" || len(result.Generators[0].Result.Report) != 0 || len(result.Generators[1].Result.Report) != 0 {
		t.Fatalf("missing result evidence was discarded or invented: %+v", result.Generators)
	}
}

func TestParallelTCPShortTrials(t *testing.T) {
	for _, tc := range []struct {
		generators, endpoints int
		scenario              string
		cpu                   int
	}{{1, 1, "stateless", 0}, {2, 1, "stateful", 1}, {4, 2, "stateless", 1}} {
		t.Run(fmt.Sprintf("%d-generators/%d-endpoints/%s", tc.generators, tc.endpoints, tc.scenario), func(t *testing.T) {
			p := defaultPlan()
			p.Transport, p.Scenario = "tcp", tc.scenario
			p.Generators, p.Endpoints, p.GeneratorCPU, p.InFlight = tc.generators, tc.endpoints, tc.cpu, 9
			p.CPU, p.HighCapacity = 1, true
			p.Rate, p.Warmup, p.Duration, p.Drain, p.Tolerance = 4, 300*time.Millisecond, time.Second, 600*time.Millisecond, 200*time.Millisecond
			if tc.generators == 1 {
				p.Warmup = 0
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			result, err := runTrial(ctx, p, t.TempDir())
			if err != nil {
				t.Fatalf("parallel run failed: %v; result error %q", err, result.Error)
			}
			if result.Error != "" || len(result.Generators) != tc.generators || result.StartUnixNS == 0 || !result.Server.CutoffCaptured || result.TargetDriverHash != result.DriverHash || result.PeerDriverHash != result.DriverHash {
				t.Fatalf("incomplete topology or identity evidence: %+v", result)
			}
			cpu := tc.cpu
			if cpu == 0 {
				cpu = min(2, runtime.NumCPU())
			}
			if result.Plan.GeneratorCPU != cpu || result.Server.CPU != p.CPU || len(result.Server.Settings.Limits) != tc.endpoints || result.Server.Counts["observed_stream_establishments"] != int64(tc.generators) || result.Server.Counts["observed_live_streams"] != int64(tc.generators) {
				t.Fatalf("target resource or connection evidence = %+v", result.Server)
			}
			for _, limit := range result.Server.Settings.Limits {
				if limit != workloadLimits(p) {
					t.Fatal("target endpoint limits changed with generator count")
				}
			}
			var totalInflight, warmup, steady, attempts, misses, successes int
			for i, g := range result.Generators {
				expectedShare := p.InFlight / tc.generators
				if i < p.InFlight%tc.generators {
					expectedShare++
				}
				if g.Index != i || g.Endpoint != i%tc.endpoints || g.InFlight != expectedShare || g.DriverHash != result.DriverHash || g.Result.CPU != cpu || !g.Result.CutoffCaptured || g.Result.Counts["setup_connection_count"] != 1 || g.Result.Counts["observed_live_streams"] != 1 || g.Result.Counts["duplicate_completions"] != 0 {
					t.Fatalf("generator %d evidence = %+v", i, g)
				}
				pace := parallelTestPace(t, g.Result.Report)
				if pace.ShardIndex != i || pace.ShardCount != tc.generators || pace.StartUnixNS != result.StartUnixNS || !pace.Cohort.reconciled() || !pace.Warmup.reconciled() || pace.PeakOutstanding > g.InFlight {
					t.Fatalf("generator %d accounting = %+v", i, pace)
				}
				if pace.Cohort.Scheduled != 4/tc.generators || (pace.Cohort.Outcomes.Success == 0 && pace.Warmup.Outcomes.Success == 0 && pace.Cohort.Missed == 0) {
					t.Fatalf("generator %d failed its assigned schedule: %+v", i, pace)
				}
				metrics, err := decodeMetrics(g.Result.Metrics)
				if err != nil {
					t.Fatal(err)
				}
				for _, phase := range []string{"steady", "active", "drain", "cutoff", "post-close"} {
					if _, present := metrics.phase(phase); !present {
						t.Fatalf("generator %d missing %q evidence", i, phase)
					}
				}
				totalInflight += g.InFlight
				warmup += pace.Warmup.Scheduled
				steady += pace.Cohort.Scheduled
				attempts += pace.Cohort.Attempted
				misses += pace.Cohort.Missed
				successes += pace.Cohort.Outcomes.Success
			}
			merged := parallelTestPace(t, result.Client.Report)
			expectedWarmup := 2
			if p.Warmup == 0 {
				expectedWarmup = 0
			}
			if totalInflight != p.InFlight || warmup != expectedWarmup || steady != 4 || !merged.Cohort.reconciled() || !merged.Warmup.reconciled() || merged.Cohort.Attempted != attempts || merged.Cohort.Missed != misses || merged.Cohort.Outcomes.Success != successes || merged.Warmup.Scheduled != warmup || merged.Cohort.Scheduled != steady || successes == 0 {
				t.Fatalf("aggregate report = %+v; shares %d warmup %d steady %d attempts %d misses %d successes %d", merged, totalInflight, warmup, steady, attempts, misses, successes)
			}
			totalSuccess := merged.Cohort.Outcomes.Success + merged.Warmup.Outcomes.Success
			if result.Server.Counts["received_requests"] < int64(totalSuccess) || result.Client.Counts["received_responses"] < int64(totalSuccess) || result.Client.Counts["setup_connection_count"] != int64(tc.generators) {
				t.Fatalf("missing TCP exchanges: server counts %v, client counts %v, successes %d", result.Server.Counts, result.Client.Counts, totalSuccess)
			}
			summary := summarizeTrial(result)
			if len(summary.Generators) != tc.generators || !slices.EqualFunc(summary.Generators, result.Generators, func(s generatorSummary, g generatorResult) bool {
				return s.Index == g.Index && s.InFlight == g.InFlight && s.Endpoint == g.Endpoint && s.CPU == cpu && s.Pace != nil
			}) {
				t.Fatal("summary omitted individual generator evidence")
			}
		})
	}
}

func TestParallelComparisonDistinguishesGeneratorTopology(t *testing.T) {
	a := defaultPlan()
	a.Transport, a.Generators, a.GeneratorCPU = "tcp", 4, 1
	for _, tc := range []struct {
		name   string
		mutate func(*runPlan)
	}{
		{"generator", func(p *runPlan) { p.Generators = 2 }},
		{"generator", func(p *runPlan) { p.GeneratorCPU = 2 }},
		{"endpoint", func(p *runPlan) { p.Endpoints = 2 }},
		{"batch", func(p *runPlan) { p.BatchInterval = time.Millisecond }},
		{"generator", func(p *runPlan) { p.Generators, p.GeneratorCPU = 0, 0 }},
	} {
		b := a
		tc.mutate(&b)
		if d := planDifferences(a, b); !slices.ContainsFunc(d, func(s string) bool { return strings.Contains(strings.ToLower(s), tc.name) }) {
			t.Fatalf("topology difference %q omitted: %v", tc.name, d)
		}
	}
}

func TestParallelTrialSchemaPreservesV1LegacyReader(t *testing.T) {
	legacy := sampleTrial(t, 5)
	// Use the original shape: the parallel topology and common-start fields
	// did not exist in v1 reports.
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(parallelTestJSON(t, legacy), &payload); err != nil {
		t.Fatal(err)
	}
	delete(payload, "Generators")
	delete(payload, "StartUnixNS")
	var plan map[string]json.RawMessage
	if err := json.Unmarshal(payload["Plan"], &plan); err != nil {
		t.Fatal(err)
	}
	delete(plan, "Generators")
	delete(plan, "GeneratorCPU")
	delete(plan, "BatchInterval")
	payload["Plan"] = parallelTestJSON(t, plan)
	file := filepath.Join(t.TempDir(), "legacy.json")
	write := func() {
		t.Helper()
		data := parallelTestJSON(t, struct {
			Version int
			Trial   map[string]json.RawMessage
		}{1, payload})
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	got, err := readTrialResults(file)
	if err != nil || len(got) != 1 || got[0].Plan.Generators != 0 || !summarizeTrial(got[0]).Valid {
		t.Fatalf("v1 legacy read = %v, %v", got, err)
	}
	plan["Generators"] = json.RawMessage("2")
	payload["Plan"] = parallelTestJSON(t, plan)
	write()
	if _, err := readTrialResults(file); err == nil {
		t.Fatal("read explicit parallel topology using v1 evidence schema")
	}
	delete(plan, "Generators")
	plan["BatchInterval"] = json.RawMessage("2000000")
	payload["Plan"] = parallelTestJSON(t, plan)
	write()
	if _, err := readTrialResults(file); err == nil {
		t.Fatal("read planned batch cadence using v1 evidence schema")
	}
}
