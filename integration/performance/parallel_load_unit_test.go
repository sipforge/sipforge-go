package performance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/transaction"
)

func TestParallelGeneratorPlanBounds(t *testing.T) {
	legacy := defaultPlan()
	if err := legacy.validate(); err != nil {
		t.Fatalf("legacy plan: %v", err)
	}
	base := defaultPlan()
	base.Transport, base.Generators, base.Endpoints, base.InFlight = "tcp", 4, 2, 9
	for _, n := range []int{1, 2, 4, 8} {
		for _, scenario := range []string{"stateless", "stateful"} {
			for _, mode := range []string{"steady", "step", "soak"} {
				p := base
				p.Generators, p.Endpoints, p.Scenario, p.Mode = n, min(n, 4), scenario, mode
				if err := p.validate(); err != nil {
					t.Fatalf("valid plan %d generators, %d endpoints, %s/%s: %v", n, p.Endpoints, scenario, mode, err)
				}
			}
		}
	}
	for name, mutate := range map[string]func(*runPlan){
		"negative generators": func(p *runPlan) { p.Generators = -1 },
		"unsupported count":   func(p *runPlan) { p.Generators = 3 },
		"above limit":         func(p *runPlan) { p.Generators = 16 },
		"endpoint topology":   func(p *runPlan) { p.Generators, p.Endpoints = 2, 4 },
		"in-flight shares":    func(p *runPlan) { p.InFlight = 3 },
		"negative peer CPU":   func(p *runPlan) { p.GeneratorCPU = -1 },
		"oversized peer CPU":  func(p *runPlan) { p.GeneratorCPU = runtime.NumCPU() + 1 },
		"client target":       func(p *runPlan) { p.Role = "client" },
		"UDP":                 func(p *runPlan) { p.Transport = "udp" },
		"TLS":                 func(p *runPlan) { p.Transport = "tls" },
		"other scenario":      func(p *runPlan) { p.Scenario = "call" },
		"burst":               func(p *runPlan) { p.Mode = "burst" },
	} {
		t.Run(name, func(t *testing.T) {
			p := base
			mutate(&p)
			if err := p.validate(); err == nil {
				t.Fatal("accepted invalid parallel plan")
			}
		})
	}
	for _, cpu := range []int{0, 1, runtime.NumCPU()} {
		p := base
		p.GeneratorCPU = cpu
		if err := p.validate(); err != nil {
			t.Fatalf("valid generator CPU choice %d: %v", cpu, err)
		}
	}
}

func TestParallelShardSlotCounts(t *testing.T) {
	for _, count := range []int{1, 2, 4, 8} {
		for total := range 50 {
			want := make([]int, count)
			for id := range total {
				want[id%count]++
			}
			var sum int
			for index, expected := range want {
				got := shardSlotCount(total, index, count)
				if got != expected {
					t.Fatalf("%d slots / %d shards, index %d = %d, want %d", total, count, index, got, expected)
				}
				sum += got
			}
			if sum != total {
				t.Fatalf("partitioned %d/%d slots", sum, total)
			}
		}
	}
}

type parallelArrivalObservation struct {
	shard, id int
	at        time.Time
}

type parallelPaceObservation struct {
	shard  int
	result paceResult
	err    error
}

func TestParallelShardPacingUsesSharedOriginAndGlobalIDs(t *testing.T) {
	for _, count := range []int{1, 2, 4, 8} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now().Add(100 * time.Millisecond)
				warmup, duration, drain := 475*time.Millisecond, 800*time.Millisecond, 80*time.Millisecond
				arrivals := make(chan parallelArrivalObservation, 10)
				results := make(chan parallelPaceObservation, count)
				var wg sync.WaitGroup
				for index := range count {
					wg.Go(func() {
						cfg := paceConfig{Rate: 7, Warmup: warmup, Duration: duration, Drain: drain,
							Tolerance: time.Millisecond, InFlight: 1, Mode: "steady", waitArrival: waitUntil,
							ShardIndex: index, ShardCount: count, StartAt: start}
						result, err := runPaced(t.Context(), cfg, func(_ context.Context, id int) outcome {
							arrivals <- parallelArrivalObservation{index, id, time.Now()}
							return outcomeSuccess
						})
						results <- parallelPaceObservation{index, result, err}
					})
				}
				wg.Wait()
				close(arrivals)
				close(results)
				// These are the ten aggregate slots at 7/s, with a new pacing
				// origin at the steady boundary and four warmup slots.
				offsets := []time.Duration{0, 142857142, 285714285, 428571428,
					warmup, warmup + 142857142, warmup + 285714285, warmup + 428571428, warmup + 571428571, warmup + 714285714}
				seen := make(map[int]bool)
				for a := range arrivals {
					if a.id < 0 || a.id >= len(offsets) || seen[a.id] {
						t.Fatalf("unexpected or duplicate global arrival %+v", a)
					}
					seen[a.id] = true
					phaseID := a.id
					if phaseID >= 4 {
						phaseID -= 4
					}
					if a.shard != phaseID%count || !a.at.Equal(start.Add(offsets[a.id])) {
						t.Fatalf("arrival %d shard %d at %v; want shard %d at %v", a.id, a.shard, a.at, phaseID%count, start.Add(offsets[a.id]))
					}
				}
				if len(seen) != len(offsets) {
					t.Fatalf("observed %d/%d unique slots", len(seen), len(offsets))
				}
				var warm, steady int
				for got := range results {
					p := got.result
					if got.err != nil || p.Incomplete || !p.Warmup.reconciled() || !p.Cohort.reconciled() || p.Warmup.Missed != 0 || p.Cohort.Missed != 0 || p.ShardIndex != got.shard || p.ShardCount != count || p.StartUnixNS != start.UnixNano() || p.PeakOutstanding > 1 {
						t.Fatalf("shard %d result = %+v, %v", got.shard, p, got.err)
					}
					warm += p.Warmup.Outcomes.Success
					steady += p.Cohort.Outcomes.Success
				}
				if warm != 4 || steady != 6 || !time.Now().Equal(start.Add(warmup+duration+drain)) {
					t.Fatalf("shared schedule warmup=%d steady=%d cutoff=%v", warm, steady, time.Now())
				}
			})
		})
	}
}

func TestParallelShardMissesDoNotBurstOrShiftOtherShards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().Add(100 * time.Millisecond)
		warmup := 100 * time.Millisecond
		arrivals := make(chan parallelArrivalObservation, 11)
		results := make(chan parallelPaceObservation, 2)
		var wg sync.WaitGroup
		for index := range 2 {
			wg.Go(func() {
				cfg := paceConfig{Rate: 10, Warmup: warmup, Duration: time.Second, Drain: 100 * time.Millisecond,
					Tolerance: 75 * time.Millisecond, InFlight: 1, Mode: "steady", waitArrival: waitUntil,
					ShardIndex: index, ShardCount: 2, StartAt: start,
					Phase: func(phase string) error {
						if index == 1 && phase == "loaded" {
							time.Sleep(350 * time.Millisecond) // advances the controlled clock only
						}
						return nil
					},
				}
				result, err := runPaced(t.Context(), cfg, func(_ context.Context, id int) outcome {
					arrivals <- parallelArrivalObservation{index, id, time.Now()}
					return outcomeSuccess
				})
				results <- parallelPaceObservation{index, result, err}
			})
		}
		wg.Wait()
		close(arrivals)
		close(results)
		byShard := [2][]int{}
		for a := range arrivals {
			byShard[a.shard] = append(byShard[a.shard], a.id)
			want := start
			if a.id > 0 {
				want = want.Add(warmup + time.Duration(a.id-1)*100*time.Millisecond)
			}
			if a.id == 4 {
				want = want.Add(50 * time.Millisecond)
			}
			if !a.at.Equal(want) {
				t.Fatalf("arrival %d at %v; want %v", a.id, a.at, want)
			}
		}
		for index, want := range [2][]int{{0, 1, 3, 5, 7, 9}, {4, 6, 8, 10}} {
			if !slices.Equal(byShard[index], want) {
				t.Fatalf("shard %d arrivals = %v; want %v", index, byShard[index], want)
			}
		}
		for got := range results {
			if got.err != nil || !got.result.Cohort.reconciled() || got.result.Cohort.MissedLate != got.shard || got.result.Cohort.Outcomes.Success != 5-got.shard {
				t.Fatalf("shard %d late result = %+v, %v", got.shard, got.result, got.err)
			}
		}
	})
}

func parallelTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parallelTestPace(t *testing.T, raw json.RawMessage) paceResult {
	t.Helper()
	var p paceResult
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func parallelTestGenerators(t *testing.T) (runPlan, []generatorResult) {
	t.Helper()
	p := defaultPlan()
	p.Transport, p.Generators, p.GeneratorCPU, p.InFlight = "tcp", 2, 1, 5
	p.Rate, p.Duration, p.Warmup, p.HighCapacity, p.CPU = 19, time.Second, 0, true, 1
	generators := make([]generatorResult, 2)
	for i, count := range []int{10, 9} {
		var scheduling, exchange latencyHistogram
		for range count {
			scheduling.add(0)
			exchange.add(time.Duration(8 + i*16))
		}
		latencies := outcomeLatency{Scheduling: scheduling.summaryWithBuckets(true), Exchange: exchange.summaryWithBuckets(true), EndToEnd: exchange.summaryWithBuckets(true)}
		pace := paceResult{
			Rate: p.Rate, Mode: p.Mode, Duration: p.Duration, Elapsed: p.Duration + p.Drain,
			ShardIndex: i, ShardCount: 2, StartUnixNS: 1700000000000000000,
			PacingPolicy: "timer", LatencyPrecision: histogramPrecision,
			Cohort: cohortResult{Scheduled: count, Attempted: count, Outcomes: outcomeCounts{Success: count}, Latency: map[outcome]outcomeLatency{outcomeSuccess: latencies}},
			Window: outcomeCounts{Success: count}, PeakOutstanding: 1, HasTerminal: true, LatestTerminal: p.Duration - time.Millisecond,
		}
		counts := parallelTestFinalCounts(false)
		counts["setup_connection_count"], counts["setup_connection_ns_total"] = 1, 1
		counts["observed_stream_establishments"], counts["observed_live_streams"] = 1, 1
		counts["received_responses"], counts["encoded_requests"] = int64(count), int64(count)
		metrics := parallelTestMetrics(p, counts)
		worker := workerResult{CPU: 1, Report: parallelTestJSON(t, pace), Metrics: parallelTestJSON(t, metrics), CutoffCaptured: true,
			Counts:   counts,
			Settings: workloadSettings{Limits: []sipforge.EndpointLimits{workloadLimits(p)}, Timers: []sipforge.TransactionTimers{transaction.DefaultTimers()}, ExpectedDefaults: false},
		}

		generators[i] = generatorResult{Index: i, Endpoint: 0, InFlight: 3 - i, DriverHash: "fixture-driver", Result: worker}
	}
	return p, generators
}

func TestParallelMergeRecomputesQuantilesFromUnequalDistributions(t *testing.T) {
	p, generators := parallelTestGenerators(t)
	merged, err := mergeGeneratorResults(p, generators)
	if err != nil {
		t.Fatal(err)
	}
	pace := parallelTestPace(t, merged.Report)
	latency := pace.Cohort.Latency[outcomeSuccess].EndToEnd
	if !pace.Cohort.reconciled() || pace.Cohort.Scheduled != 19 || pace.Window.Success != 19 || latency.Samples != 19 || latency.P50 != 8 || latency.P95 != 24 || latency.P99 != 24 || latency.Overflow != 0 || pace.GeneratorEvidenceProblem != "" || pace.GeneratorHeadroomProblem != "" {
		t.Fatalf("merged result = %+v; latency = %+v", pace, latency)
	}
	if pace.PeakOutstanding != 0 || pace.PeakOutstandingUpperBound != 2 || merged.Counts["setup_connection_count"] != 2 || merged.Counts["received_responses"] != 19 {
		t.Fatalf("aggregate independent peaks/counts = %+v, %+v", pace, merged.Counts)
	}
	// The slow shard has eight 24ns observations and one overflow. The
	// merged 95th and 99th ranks are outside the bounded distribution.
	workerPace := parallelTestPace(t, generators[1].Result.Report)
	var overflow latencyHistogram
	for range 8 {
		overflow.add(24)
	}
	overflow.add(histogramMax + 1)
	outcome := workerPace.Cohort.Latency[outcomeSuccess]
	outcome.Exchange, outcome.EndToEnd = overflow.summaryWithBuckets(true), overflow.summaryWithBuckets(true)
	workerPace.Cohort.Latency[outcomeSuccess] = outcome
	generators[1].Result.Report = parallelTestJSON(t, workerPace)
	merged, err = mergeGeneratorResults(p, generators)
	if err != nil {
		t.Fatal(err)
	}
	latency = parallelTestPace(t, merged.Report).Cohort.Latency[outcomeSuccess].EndToEnd
	if latency.Samples != 19 || latency.Overflow != 1 || latency.P50 != 8 || latency.P95 != 0 || latency.P99 != 0 {
		t.Fatalf("merged overflow evidence = %+v", latency)
	}
}

func TestParallelMergeRejectsMalformedOrMissingEvidence(t *testing.T) {
	for name, mutate := range map[string]func([]generatorResult, *paceResult) []generatorResult{
		"missing shard":             func(g []generatorResult, _ *paceResult) []generatorResult { return g[:1] },
		"duplicate index":           func(g []generatorResult, _ *paceResult) []generatorResult { g[1].Index = 0; return g },
		"incorrect in-flight share": func(g []generatorResult, _ *paceResult) []generatorResult { g[1].InFlight++; return g },
		"wrong endpoint":            func(g []generatorResult, _ *paceResult) []generatorResult { g[1].Endpoint++; return g },
		"missing identity":          func(g []generatorResult, _ *paceResult) []generatorResult { g[1].DriverHash = ""; return g },
		"different identity":        func(g []generatorResult, _ *paceResult) []generatorResult { g[1].DriverHash = "other"; return g },
		"missing cutoff": func(g []generatorResult, _ *paceResult) []generatorResult {
			g[1].Result.CutoffCaptured = false
			return g
		},
		"wrong origin":              func(g []generatorResult, p *paceResult) []generatorResult { p.StartUnixNS++; return g },
		"incorrect scheduled slots": func(g []generatorResult, p *paceResult) []generatorResult { p.Cohort.Scheduled++; return g },
		"missing latency samples": func(g []generatorResult, p *paceResult) []generatorResult {
			l := p.Cohort.Latency[outcomeSuccess]
			l.EndToEnd.Samples--
			p.Cohort.Latency[outcomeSuccess] = l
			return g
		},
		"invalid bucket index": func(g []generatorResult, p *paceResult) []generatorResult {
			l := p.Cohort.Latency[outcomeSuccess]
			l.EndToEnd.Buckets[0].Index = histogramBucketCount
			p.Cohort.Latency[outcomeSuccess] = l
			return g
		},
		"negative bucket count": func(g []generatorResult, p *paceResult) []generatorResult {
			l := p.Cohort.Latency[outcomeSuccess]
			l.EndToEnd.Buckets[0].Count = -1
			p.Cohort.Latency[outcomeSuccess] = l
			return g
		},
		"duplicate bucket": func(g []generatorResult, p *paceResult) []generatorResult {
			l := p.Cohort.Latency[outcomeSuccess]
			l.EndToEnd.Buckets = append(l.EndToEnd.Buckets, l.EndToEnd.Buckets[0])
			p.Cohort.Latency[outcomeSuccess] = l
			return g
		},
		"false percentile": func(g []generatorResult, p *paceResult) []generatorResult {
			l := p.Cohort.Latency[outcomeSuccess]
			l.EndToEnd.P99++
			p.Cohort.Latency[outcomeSuccess] = l
			return g
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, generators := parallelTestGenerators(t)
			pace := parallelTestPace(t, generators[1].Result.Report)
			generators = mutate(generators, &pace)
			if len(generators) == 2 {
				generators[1].Result.Report = parallelTestJSON(t, pace)
			}
			merged, err := mergeGeneratorResults(p, generators)
			if err == nil {
				got := parallelTestPace(t, merged.Report)
				if got.GeneratorEvidenceProblem == "" {
					t.Fatalf("malformed generator evidence accepted: %+v", got)
				}
			}
		})
	}
}

func TestParallelGeneratorHeadroomPreventsSaturationAttribution(t *testing.T) {
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	for _, tc := range []struct {
		name string
		cpu  *int64
		want string
	}{
		{"below limit", new(int64(100 * time.Millisecond)), stepPassing},
		{"exact limit", new(int64(900 * time.Millisecond)), stepPassing},
		{"above limit", new(int64(901 * time.Millisecond)), stepInconclusive},
		{"missing CPU", nil, stepInconclusive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, g := parallelTestGenerators(t)
			metrics, err := decodeMetrics(g[1].Result.Metrics)
			if err != nil {
				t.Fatal(err)
			}
			metrics.Samples[4].Process.CPUTimeNS = tc.cpu
			g[1].Result.Metrics = parallelTestJSON(t, metrics)
			merged, err := mergeGeneratorResults(p, g)
			if err != nil {
				t.Fatal(err)
			}
			pace := parallelTestPace(t, merged.Report)
			if tc.want == stepInconclusive {
				// Even a target-side capacity failure is inconclusive while
				// generator evidence cannot support capacity attribution.
				pace.CapacityFailures = 1
				if !strings.Contains(pace.GeneratorHeadroomProblem, "1") {
					t.Fatalf("headroom warning must identify generator 1: %q", pace.GeneratorHeadroomProblem)
				}
			}
			if got := assessTrial(criteria, pace); got.Status != tc.want {
				t.Fatalf("classification = %+v; want %s", got, tc.want)
			}
		})
	}
}

func parallelTestMetrics(p runPlan, counts map[string]int64) runMetrics {
	const steady = int64(10)
	drain := steady + int64(p.Duration)
	cutoff := drain + int64(p.Drain)
	return runMetrics{Samples: []resourceSample{
		{Phase: "idle", ElapsedNS: 1},
		{Phase: "warmup", ElapsedNS: 2},
		{Phase: "steady", ElapsedNS: steady, Process: processUsage{CPUTimeNS: new(int64(0))}},
		{Phase: "active", ElapsedNS: steady + int64(p.Duration/2)},
		{Phase: "drain", ElapsedNS: drain, Process: processUsage{CPUTimeNS: new(int64(100 * time.Millisecond))}, Allocations: 20, AllocationBytes: 1000},
		{Phase: "cutoff", ElapsedNS: cutoff, Counts: counts},
		{Phase: "drained", ElapsedNS: cutoff + 1},
		{Phase: "recovered", ElapsedNS: cutoff + 2},
		{Phase: "post-close", ElapsedNS: cutoff + 3},
	}}
}

// A complete cutoff snapshot includes observed zero values. Absence of one
// of these observations cannot establish that the corresponding count was zero.
func parallelTestFinalCounts(server bool) map[string]int64 {
	counts := map[string]int64{
		"capacity_failures": 0, "duplicate_completions": 0, "local_failures": 0,
		"received_requests": 0, "received_responses": 0, "encoded_requests": 0, "encoded_responses": 0,
		"observed_live_server_transactions": 0, "active_driver_flows": 0,
		"active_confirmed_calls": 0, "active_registered_flows": 0,
		"observed_live_streams": 0, "observed_stream_establishments": 0,
	}
	if server {
		counts["fixture_active_bindings"] = 0
	} else {
		counts["setup_connection_count"], counts["setup_connection_ns_total"] = 0, 0
	}
	return counts
}

func parallelTestSnapshot(t *testing.T, w *workerResult, counts map[string]int64) {
	t.Helper()
	metrics, err := decodeMetrics(w.Metrics)
	if err != nil {
		t.Fatal(err)
	}
	for i := range metrics.Samples {
		if metrics.Samples[i].Phase == "cutoff" {
			metrics.Samples[i].Counts = counts
			w.Metrics = parallelTestJSON(t, metrics)
			w.Counts = counts
			return
		}
	}
	t.Fatal("fixture lacks cutoff resource sample")
}

func parallelTestTrial(t *testing.T) trialResult {
	t.Helper()
	p, g := parallelTestGenerators(t)
	trial := sampleTrial(t, 19)
	trial.Plan = p
	trial.StartUnixNS = parallelTestPace(t, g[0].Result.Report).StartUnixNS
	trial.DriverHash, trial.PeerDriverHash, trial.TargetDriverHash = g[0].DriverHash, g[0].DriverHash, g[0].DriverHash
	trial.Generators = g
	trial.Server.CPU = p.CPU
	counts := parallelTestFinalCounts(true)
	counts["observed_stream_establishments"], counts["observed_live_streams"] = int64(p.Generators), int64(p.Generators)
	counts["received_requests"], counts["encoded_responses"] = int64(p.Rate), int64(p.Rate)
	metrics := parallelTestMetrics(p, counts)
	metrics.Samples[2].Counts = map[string]int64{"observed_stream_establishments": int64(p.Generators)}
	trial.Server.Counts = counts
	trial.Server.Metrics = parallelTestJSON(t, metrics)
	trial.Server.Settings = workloadSettings{Limits: []sipforge.EndpointLimits{workloadLimits(p)}, Timers: []sipforge.TransactionTimers{transaction.DefaultTimers()}, ExpectedDefaults: false}
	merged, err := mergeGeneratorResults(p, g)
	if err != nil {
		t.Fatal(err)
	}
	trial.Client = merged
	return trial
}

func TestParallelMissingWorkerRetainsAvailableEvidence(t *testing.T) {
	trial := parallelTestTrial(t)
	if summary := summarizeTrial(trial); !summary.Valid {
		t.Fatalf("complete fixture invalid: %v", summary.Problems)
	}
	// Even a complete cached aggregate is insufficient after a worker's
	// original evidence disappears; the surviving worker remains visible.
	trial.Generators = trial.Generators[:1]
	summary := summarizeTrial(trial)
	if summary.Valid || !summary.Incomplete || len(summary.Generators) != 2 || summary.Generators[0].Pace == nil || summary.Generators[1].Pace != nil || summary.Generators[1].Index != 1 || !slices.Contains(summary.Generators[1].Problems, "missing worker evidence") {
		t.Fatalf("missing worker summary = %+v", summary)
	}
}

func TestParallelInconclusiveHighStepPreservesCapacityLowerBound(t *testing.T) {
	p, g := parallelTestGenerators(t)
	merged, err := mergeGeneratorResults(p, g)
	if err != nil {
		t.Fatal(err)
	}
	good := parallelTestPace(t, merged.Report)
	bad := good
	bad.Rate = good.Rate * 2
	bad.GeneratorHeadroomProblem = "generator 1 CPU fraction exceeds 90%"
	bad.CapacityFailures = 1
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	assessment, err := classifySweep(criteria, []sweepStep{{Rate: good.Rate, Trials: []paceResult{good, good, good}}, {Rate: bad.Rate, Trials: []paceResult{bad, bad, bad}}})
	if err != nil || assessment.HighestPassing != good.Rate || assessment.FirstFailing != 0 || !assessment.LowerBound || len(assessment.Steps) != 2 || assessment.Steps[1].Status != stepInconclusive {
		t.Fatalf("generator-limited upper step assessment = %+v, %v", assessment, err)
	}
}

func TestParallelMissingFinalServerCountsCannotTurnFailureIntoPassing(t *testing.T) {
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	for _, tc := range []struct {
		name, counter    string
		removeAll        bool
		removeFromCutoff bool
	}{
		{name: "capacity counter", counter: "capacity_failures"},
		{name: "capacity counter from both views", counter: "capacity_failures", removeFromCutoff: true},
		{name: "duplicate counter from both views", counter: "duplicate_completions", removeFromCutoff: true},
		{name: "all final counters", counter: "capacity_failures", removeAll: true},
		{name: "all final and cutoff counters", counter: "capacity_failures", removeAll: true, removeFromCutoff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trials []trialResult
			for range 3 {
				trial := parallelTestTrial(t)
				trial.Server.Counts[tc.counter] = 1
				parallelTestSnapshot(t, &trial.Server, trial.Server.Counts)
				if summary := summarizeTrial(trial); summary.Valid {
					t.Fatalf("target with recorded %s accepted as valid", tc.counter)
				}
				trials = append(trials, trial)
			}
			before := summarizeSweep(trials, criteria)
			if tc.counter == "capacity_failures" && (before.Assessment == nil || before.Assessment.FirstFailing != trials[0].Plan.Rate) {
				t.Fatalf("complete failing observations did not establish the failing step: %+v", before)
			}
			// Simulate omitted fields from all saved reports. The previous
			// cached aggregate still contains successful generator cohorts.
			for i := range trials {
				server := &trials[i].Server
				if tc.removeAll {
					server.Counts = nil
				} else {
					delete(server.Counts, tc.counter)
				}
				if tc.removeFromCutoff {
					parallelTestSnapshot(t, server, server.Counts)
				}
				if summary := summarizeTrial(trials[i]); summary.Valid || !summary.Incomplete {
					t.Fatalf("missing final server counts accepted: %+v", summary)
				}
			}
			after := summarizeSweep(trials, criteria)
			if a := after.Assessment; a != nil {
				if a.HighestPassing != 0 || a.HighestRepeatablyPassing != 0 || a.FirstFailing != 0 || a.LowerBound || len(a.Steps) != 1 || a.Steps[0].Status != stepInconclusive {
					t.Fatalf("missing server evidence produced a capacity claim: %+v", a)
				}
			} else if len(after.Differences) == 0 {
				t.Fatalf("missing evidence was not reported: %+v", after)
			}
		})
	}
}

func TestParallelRecoveryEvidenceMustMatchCutoffCounters(t *testing.T) {
	for name, mutate := range map[string]func(*workerResult){
		"outstanding flag without counted work": func(w *workerResult) { w.Recovery.ObservedOutstanding = true; w.RecoveryIncomplete = true },
		"inferred TCP retention":                func(w *workerResult) { w.Recovery.InferredRetention = true; w.RecoveryIncomplete = true },
		"missing incomplete flag":               func(w *workerResult) { w.Counts["active_driver_flows"] = 1; w.Recovery.ObservedOutstanding = true },
		"missing observed outstanding flag":     func(w *workerResult) { w.Counts["active_driver_flows"] = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			for _, server := range []bool{false, true} {
				trial := parallelTestTrial(t)
				w := &trial.Generators[1].Result
				if server {
					w = &trial.Server
				}
				mutate(w)
				parallelTestSnapshot(t, w, w.Counts)
				if _, err := parallelTrialEvidence(trial); err == nil {
					t.Fatalf("inconsistent recovery accepted (server = %t)", server)
				}
				if summary := summarizeTrial(trial); summary.Valid || !summary.Incomplete {
					t.Fatalf("inconsistent recovery summary accepted (server = %t): %+v", server, summary)
				}
			}
		})
	}
}

func TestParallelCapacityBoundPreservesPassingStepAfterInconclusiveGap(t *testing.T) {
	p, g := parallelTestGenerators(t)
	merged, err := mergeGeneratorResults(p, g)
	if err != nil {
		t.Fatal(err)
	}
	base := parallelTestPace(t, merged.Report)
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	for _, tc := range []struct {
		name                string
		statuses            []string
		consecutive, actual int
	}{
		{"inconclusive then passing", []string{stepInconclusive, stepPassing}, 0, 40},
		{"passing then inconclusive then passing", []string{stepPassing, stepInconclusive, stepPassing}, 20, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps []sweepStep
			for i, status := range tc.statuses {
				p := base
				p.Rate = (i + 1) * 20
				if status == stepInconclusive {
					p.GeneratorHeadroomProblem = "generator 1 missed arrivals"
				}
				steps = append(steps, sweepStep{Rate: p.Rate, Trials: []paceResult{p, p, p}})
			}
			a, err := classifySweep(criteria, steps)
			if err != nil || a.HighestPassing != tc.consecutive || a.HighestRepeatablyPassing != tc.actual || a.FirstFailing != 0 || !a.LowerBound || len(a.Steps) != len(tc.statuses) {
				t.Fatalf("assessment with generator-limited gap = %+v, %v; want consecutive %d and measured lower bound %d", a, err, tc.consecutive, tc.actual)
			}
			for i, status := range tc.statuses {
				if a.Steps[i].Status != status {
					t.Fatalf("step %d = %s; want %s", i, a.Steps[i].Status, status)
				}
			}
		})
	}
}

func TestParallelBatchPlanValidation(t *testing.T) {
	p := defaultPlan()
	p.BatchInterval = time.Millisecond
	if p.validate() == nil {
		t.Fatal("legacy plan accepted parallel microbatch scheduling")
	}
	p.Transport, p.Generators = "tcp", 2
	for _, interval := range []time.Duration{0, time.Millisecond, 4 * time.Millisecond, 10 * time.Millisecond} {
		p.BatchInterval = interval
		if err := p.validate(); err != nil {
			t.Fatalf("valid interval %v: %v", interval, err)
		}
	}
	for _, interval := range []time.Duration{-time.Nanosecond, time.Millisecond - 1, 10*time.Millisecond + 1} {
		p.BatchInterval = interval
		if err := p.validate(); err == nil {
			t.Fatalf("accepted invalid interval %v", interval)
		}
	}
	p.BatchInterval, p.Duration = 10*time.Millisecond, 19*time.Millisecond
	if p.validate() == nil {
		t.Fatal("accepted duration shorter than two batch intervals")
	}
	p.Duration = 20 * time.Millisecond
	if err := p.validate(); err != nil {
		t.Fatalf("valid duration at minimum: %v", err)
	}
	p.MaxOutput = (34 << 20) - 1
	if p.validate() == nil {
		t.Fatal("accepted output budget below explicit-plan bound")
	}
	p.MaxOutput = 34 << 20
	if err := p.validate(); err != nil {
		t.Fatalf("valid output budget at bound: %v", err)
	}
}

func TestParallelMicrobatchesPreserveFractionalSlotsAndSharedOrigin(t *testing.T) {
	for _, n := range []int{2, 4} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now().Add(100 * time.Millisecond)
				warmup, duration, interval := 11*time.Millisecond, 14*time.Millisecond, 4*time.Millisecond
				// At 650/s the warmup has eight slots and the steady window
				// has ten. The 4ms cadence places global phase indices
				// 0–2, 3–5, 6–7, and (steady only) 8–9 in successive batches.
				// The short last batches have widths 3ms and 2ms, so the
				// nonzero shards must use smaller offsets in those batches.
				offsets := []time.Duration{0, 0, 0, 4, 4, 4, 8, 8, 11, 11, 11, 15, 15, 15, 19, 19, 23, 23}
				arrivals := make(chan parallelArrivalObservation, len(offsets))
				results := make(chan parallelPaceObservation, n)
				var wg sync.WaitGroup
				for index := range n {
					wg.Go(func() {
						cfg := paceConfig{Rate: 650, Warmup: warmup, Duration: duration, Drain: 10 * time.Millisecond,
							Tolerance: time.Millisecond, InFlight: 4, Mode: "steady", waitArrival: waitUntil,
							ShardIndex: index, ShardCount: n, StartAt: start, BatchInterval: interval}
						p, err := runPaced(t.Context(), cfg, func(_ context.Context, id int) outcome {
							arrivals <- parallelArrivalObservation{index, id, time.Now()}
							return outcomeSuccess
						})
						results <- parallelPaceObservation{index, p, err}
					})
				}
				wg.Wait()
				close(arrivals)
				close(results)
				seen := make(map[int]bool)
				for a := range arrivals {
					if a.id < 0 || a.id >= len(offsets) || seen[a.id] {
						t.Fatalf("duplicate or out-of-range arrival %+v", a)
					}
					seen[a.id] = true
					phaseID := a.id
					phaseEnd := warmup
					if phaseID >= 8 {
						phaseID -= 8
						phaseEnd += duration
					}
					batchStart := offsets[a.id] * time.Millisecond
					width := min(interval, phaseEnd-batchStart)
					wantShard := phaseID % n
					wantOffset := batchStart + width*time.Duration(wantShard)/time.Duration(n)
					if a.shard != wantShard || !a.at.Equal(start.Add(wantOffset)) {
						t.Fatalf("arrival %+v; want shard %d offset %v (batch width %v)", a, wantShard, wantOffset, width)
					}
				}
				if len(seen) != len(offsets) {
					t.Fatalf("observed %d/%d arrivals", len(seen), len(offsets))
				}
				var warm, steady int
				for got := range results {
					p := got.result
					if got.err != nil || p.Incomplete || p.BatchInterval != interval || p.Warmup.Missed != 0 || p.Cohort.Missed != 0 || !p.Warmup.reconciled() || !p.Cohort.reconciled() {
						t.Fatalf("batch shard %d result = %+v, %v", got.shard, p, got.err)
					}
					warm += p.Warmup.Scheduled
					steady += p.Cohort.Scheduled
				}
				if warm != 8 || steady != 10 {
					t.Fatalf("global warmup/steady slots %d/%d", warm, steady)
				}
			})
		})
	}
}

func TestParallelLateMicrobatchSkippedWithoutCatchup(t *testing.T) {
	for _, tc := range []struct {
		name                string
		waitFrom, waitUntil time.Duration
		missed              []int
		delayed             []int
	}{
		{name: "after global boundary, before own boundary", waitFrom: 2 * time.Millisecond, waitUntil: 5 * time.Millisecond, delayed: []int{1, 3}},
		{name: "after next own full batch starts", waitFrom: 2 * time.Millisecond, waitUntil: 7 * time.Millisecond, missed: []int{1, 3}, delayed: []int{5, 7}},
		{name: "after next own partial batch starts", waitFrom: 10 * time.Millisecond, waitUntil: 13*time.Millisecond + 500*time.Microsecond, missed: []int{9, 11}, delayed: []int{13}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now().Add(100 * time.Millisecond)
				arrivals := make(chan parallelArrivalObservation, 14)
				results := make(chan parallelPaceObservation, 2)
				var wg sync.WaitGroup
				for index := range 2 {
					wg.Go(func() {
						cfg := paceConfig{Rate: 1000, Duration: 14 * time.Millisecond, Drain: 10 * time.Millisecond,
							Tolerance: 10 * time.Millisecond, InFlight: 4, Mode: "steady", ShardIndex: index, ShardCount: 2, StartAt: start,
							BatchInterval: 4 * time.Millisecond,
							waitArrival: func(ctx context.Context, due time.Time) error {
								if index == 1 && due.Equal(start.Add(tc.waitFrom)) {
									due = start.Add(tc.waitUntil)
								}
								return waitUntil(ctx, due)
							},
						}
						p, err := runPaced(t.Context(), cfg, func(_ context.Context, id int) outcome {
							arrivals <- parallelArrivalObservation{index, id, time.Now()}
							return outcomeSuccess
						})
						results <- parallelPaceObservation{index, p, err}
					})
				}
				wg.Wait()
				close(arrivals)
				close(results)
				seen := make(map[int]bool)
				for a := range arrivals {
					if a.id < 0 || a.id >= 14 || a.shard != a.id%2 || seen[a.id] || slices.Contains(tc.missed, a.id) {
						t.Fatalf("unexpected arrival, possibly late catch-up: %+v", a)
					}
					seen[a.id] = true
					// Own deadlines are 0,4,8,12ms for shard zero and
					// 2,6,10,13ms for shard one (last width is 2ms).
					due := time.Duration(a.id/4) * 4 * time.Millisecond
					if a.shard == 1 {
						if due == 12*time.Millisecond {
							due += time.Millisecond
						} else {
							due += 2 * time.Millisecond
						}
					}
					if slices.Contains(tc.delayed, a.id) {
						due = tc.waitUntil
					}
					if !a.at.Equal(start.Add(due)) {
						t.Fatalf("arrival %d at %v; want offset %v", a.id, a.at, due)
					}
				}
				if len(seen) != 14-len(tc.missed) {
					t.Fatalf("observed %d arrivals; want %d", len(seen), 14-len(tc.missed))
				}
				for got := range results {
					wantMisses := 0
					if got.shard == 1 {
						wantMisses = len(tc.missed)
					}
					if got.err != nil || !got.result.Cohort.reconciled() || got.result.Cohort.MissedLate != wantMisses || got.result.Cohort.MissedInFlight != 0 || got.result.Cohort.Outcomes.Success != 7-wantMisses {
						t.Fatalf("late batch result for shard %d = %+v, %v", got.shard, got.result, got.err)
					}
				}
			})
		})
	}
}

// Add a completed warm-up arrival to each shard, before the steady window.
// This makes it possible to distinguish checking steady success alone from
// checking every successful exchange represented in the raw reports.
func parallelTestTrialWithWarmup(t *testing.T) trialResult {
	t.Helper()
	trial := parallelTestTrial(t)
	trial.Plan.Warmup = 100 * time.Millisecond // two aggregate slots at 19/s
	var zero, latency latencyHistogram
	zero.add(0)
	latency.add(8)
	for i := range trial.Generators {
		g := &trial.Generators[i].Result
		pace := parallelTestPace(t, g.Report)
		pace.Warmup = cohortResult{Scheduled: 1, Attempted: 1, Outcomes: outcomeCounts{Success: 1}, Latency: map[outcome]outcomeLatency{
			outcomeSuccess: {Scheduling: zero.summaryWithBuckets(true), Exchange: latency.summaryWithBuckets(true), EndToEnd: latency.summaryWithBuckets(true)},
		}}
		pace.Elapsed += trial.Plan.Warmup
		g.Report = parallelTestJSON(t, pace)
		g.Counts["encoded_requests"]++
		g.Counts["received_responses"]++
		g.Metrics = parallelTestJSON(t, parallelTestMetrics(trial.Plan, g.Counts))
	}
	trial.Server.Counts["received_requests"] += 2
	trial.Server.Counts["encoded_responses"] += 2
	metrics := parallelTestMetrics(trial.Plan, trial.Server.Counts)
	metrics.Samples[2].Counts = map[string]int64{"observed_stream_establishments": int64(trial.Plan.Generators)}
	trial.Server.Metrics = parallelTestJSON(t, metrics)
	merged, err := parallelTrialEvidence(trial)
	if err != nil {
		t.Fatalf("warm-up fixture: %v", err)
	}
	trial.Client = merged
	return trial
}

func TestParallelCutoffRequiresLiveConnectionsAndSuccessfulExchangeEvidence(t *testing.T) {
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	for _, tc := range []struct {
		name, counter      string
		server, steadyOnly bool
	}{
		{name: "generator lost stream at cutoff", counter: "observed_live_streams"},
		{name: "server lost streams at cutoff", server: true, counter: "observed_live_streams"},
		{name: "generator zero sent requests", counter: "encoded_requests"},
		{name: "generator zero received responses", counter: "received_responses"},
		{name: "server zero received requests", server: true, counter: "received_requests"},
		{name: "server zero sent responses", server: true, counter: "encoded_responses"},
		{name: "generator omitted warmup sent requests", counter: "encoded_requests", steadyOnly: true},
		{name: "generator omitted warmup received responses", counter: "received_responses", steadyOnly: true},
		{name: "server omitted warmup received requests", server: true, counter: "received_requests", steadyOnly: true},
		{name: "server omitted warmup sent responses", server: true, counter: "encoded_responses", steadyOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trials []trialResult
			for range 3 {
				trial := parallelTestTrialWithWarmup(t)
				if s := summarizeTrial(trial); !s.Valid {
					t.Fatalf("complete fixture invalid: %v", s.Problems)
				}
				w := &trial.Generators[1].Result
				if tc.server {
					w = &trial.Server
				}
				var count int64
				if tc.steadyOnly {
					if tc.server {
						count = int64(trial.Plan.Rate)
					} else {
						count = int64(parallelTestPace(t, w.Report).Cohort.Outcomes.Success)
					}
				}
				w.Counts[tc.counter] = count
				// Both final and pre-close snapshots agree, and all required
				// keys remain present. Invalid observations must nevertheless
				// not corroborate the successful SIP exchanges or topology.
				parallelTestSnapshot(t, w, w.Counts)
				if _, err := parallelTrialEvidence(trial); err == nil {
					t.Fatal("accepted inconsistent counted evidence")
				}
				if s := summarizeTrial(trial); s.Valid || !s.Incomplete {
					t.Fatalf("inconsistent counted evidence treated as valid: %+v", s)
				}
				trials = append(trials, trial)
			}
			sweep := summarizeSweep(trials, criteria)
			if a := sweep.Assessment; a != nil {
				if len(a.Steps) != 1 || a.Steps[0].Status != stepInconclusive || a.HighestRepeatablyPassing != 0 || a.FirstFailing != 0 || a.LowerBound {
					t.Fatalf("inconsistent counted evidence produced capacity claim: %+v", a)
				}
			} else if len(sweep.Differences) == 0 {
				t.Fatal("missing reason for invalid sweep")
			}
		})
	}
}

func TestParallelSweepReportsCadenceAndTargetTopology(t *testing.T) {
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 50 * time.Millisecond, MinimumSuccess: 10, MaxBacklogGrowth: 10}
	for _, tc := range []struct {
		name      string
		interval  time.Duration
		endpoints int
	}{{"uniform, one endpoint", 0, 1}, {"microbatch, one endpoint", 4 * time.Millisecond, 1}, {"microbatch, two endpoints", 4 * time.Millisecond, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			var trials []trialResult
			for range 3 {
				trial := parallelTestTrial(t)
				trial.Plan.BatchInterval, trial.Plan.Endpoints = tc.interval, tc.endpoints
				trial.Server.Settings.Limits = make([]sipforge.EndpointLimits, tc.endpoints)
				trial.Server.Settings.Timers = make([]sipforge.TransactionTimers, tc.endpoints)
				for i := range tc.endpoints {
					trial.Server.Settings.Limits[i] = workloadLimits(trial.Plan)
					trial.Server.Settings.Timers[i] = transaction.DefaultTimers()
				}
				for i := range trial.Generators {
					g := &trial.Generators[i]
					g.Endpoint = i % tc.endpoints
					pace := parallelTestPace(t, g.Result.Report)
					pace.BatchInterval = tc.interval
					g.Result.Report = parallelTestJSON(t, pace)
				}
				trials = append(trials, trial)
			}
			report := summarizeSweep(trials, criteria)
			if report.Assessment == nil || !report.Assessment.LowerBound || len(report.Differences) != 0 || report.Plan == nil {
				t.Fatalf("compatible sweep missing evaluation or topology: %+v", report)
			}
			p := report.Plan
			if p.BatchInterval != tc.interval || p.Endpoints != tc.endpoints || p.Generators != 2 || p.GeneratorCPU != 1 || p.CPU != 1 {
				t.Fatalf("sweep topology = %+v; want interval %v, endpoints %d, two generators with one CPU each and one target CPU", p, tc.interval, tc.endpoints)
			}
			var serialized struct{ Plan map[string]json.RawMessage }
			if err := json.Unmarshal(parallelTestJSON(t, report), &serialized); err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]int64{
				"batch_interval_ns": int64(tc.interval), "endpoints": int64(tc.endpoints), "generators": 2, "generator_cpu": 1, "target_cpu": 1,
			} {
				if got := string(serialized.Plan[key]); got != fmt.Sprint(value) {
					t.Fatalf("sweep JSON plan %s = %q; want %d", key, got, value)
				}
			}
			markdown := markdownSweep(report)
			for _, want := range []string{fmt.Sprintf("Target GOMAXPROCS 1, endpoints %d", tc.endpoints), "Explicit generators 2, GOMAXPROCS per generator 1", fmt.Sprintf("planned batch interval %s", tc.interval)} {
				if !strings.Contains(markdown, want) {
					t.Fatalf("Markdown sweep omitted %q: %s", want, markdown)
				}
			}
		})
	}
}
