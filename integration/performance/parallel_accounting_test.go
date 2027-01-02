package performance_test

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go/transaction"
)

const generatorCPUHeadroom = 0.90

var recordedOutcomes = [...]outcome{outcomeSuccess, outcomeRejected, outcomeFailed, outcomeTimedOut, outcomeCanceled, outcomeUnresolved}

func outcomeValues(c outcomeCounts) [6]int {
	return [6]int{c.Success, c.Rejected, c.Failed, c.TimedOut, c.Canceled, c.Unresolved}
}

func boundedOutcomes(c outcomeCounts, maximum int) bool {
	for _, n := range outcomeValues(c) {
		if n < 0 || n > maximum {
			return false
		}
	}
	return c.total() <= maximum
}

func sumOutcomes(a *outcomeCounts, b outcomeCounts) {
	a.Success += b.Success
	a.Rejected += b.Rejected
	a.Failed += b.Failed
	a.TimedOut += b.TimedOut
	a.Canceled += b.Canceled
	a.Unresolved += b.Unresolved
}

// Validate observations before adding them to a destination histogram. Bucket
// indexes must identify representable durations, including the exact low bins.
func mergeLatency(destination *latencyHistogram, source latencySummary, expected int) error {
	if source.Samples != expected || source.Overflow < 0 || source.Overflow > expected ||
		len(source.Buckets) > histogramBucketCount {
		return errors.New("invalid latency sample counts")
	}
	var h latencyHistogram
	h.samples, h.overflow = source.Samples, source.Overflow
	remaining := expected - source.Overflow
	for _, bucket := range source.Buckets {
		i := bucket.Index
		if i < 0 || i > bucketIndex(histogramMax) || bucketIndex(bucketUpperBound(i)) != i ||
			bucket.Count <= 0 || bucket.Count > remaining || h.counts[i] != 0 {
			return errors.New("invalid histogram bucket")
		}
		h.counts[i] = bucket.Count
		remaining -= bucket.Count
	}
	if remaining != 0 || source.P50 != h.quantile(50) || source.P95 != h.quantile(95) || source.P99 != h.quantile(99) {
		return errors.New("histogram summary mismatch")
	}
	for i, n := range h.counts {
		destination.counts[i] += n
	}
	destination.samples += h.samples
	destination.overflow += h.overflow
	return nil
}

func mergeCohort(destination *cohortAccounting, source cohortResult, planned int) error {
	if source.Scheduled != planned || source.Attempted < 0 || source.Attempted > planned ||
		source.Missed < 0 || source.Missed > planned || source.MissedLate < 0 || source.MissedLate > planned ||
		source.MissedInFlight < 0 || source.MissedInFlight > planned || source.MissedCanceled < 0 || source.MissedCanceled > planned ||
		!boundedOutcomes(source.Outcomes, planned) || !source.reconciled() {
		return errors.New("unreconciled assigned cohort")
	}
	for kind := range source.Latency {
		if !slices.Contains(recordedOutcomes[:], kind) {
			return errors.New("unknown latency outcome")
		}
	}
	for i, kind := range recordedOutcomes {
		n := outcomeValues(source.Outcomes)[i]
		terminal := n
		if kind == outcomeUnresolved {
			terminal = 0
		}
		observed, exists := source.Latency[kind]
		if !exists && n == 0 {
			continue
		}
		h := destination.distribution(kind)
		if err := mergeLatency(&h.scheduling, observed.Scheduling, n); err != nil {
			return fmt.Errorf("%s scheduling: %w", kind, err)
		}
		if err := mergeLatency(&h.exchange, observed.Exchange, terminal); err != nil {
			return fmt.Errorf("%s exchange: %w", kind, err)
		}
		if err := mergeLatency(&h.endToEnd, observed.EndToEnd, terminal); err != nil {
			return fmt.Errorf("%s end-to-end: %w", kind, err)
		}
	}
	c := &destination.counts
	c.Scheduled += source.Scheduled
	c.Attempted += source.Attempted
	c.Missed += source.Missed
	c.MissedLate += source.MissedLate
	c.MissedInFlight += source.MissedInFlight
	c.MissedCanceled += source.MissedCanceled
	sumOutcomes(&c.Outcomes, source.Outcomes)
	return nil
}

func mergedCohort(c *cohortAccounting) cohortResult {
	result := c.counts
	result.Latency = make(map[outcome]outcomeLatency, len(c.hist))
	for kind, h := range c.hist {
		result.Latency[kind] = outcomeLatency{
			Scheduling: h.scheduling.summaryWithBuckets(true),
			Exchange:   h.exchange.summaryWithBuckets(true),
			EndToEnd:   h.endToEnd.summaryWithBuckets(true),
		}
	}
	return result
}

func parallelPlanBounded(p runPlan) bool {
	return validGeneratorCount(p.Generators) && p.GeneratorCPU > 0 && p.GeneratorCPU <= math.MaxInt/8 &&
		p.Role == "server" && p.Transport == "tcp" && slices.Contains([]string{"stateless", "stateful"}, p.Scenario) &&
		slices.Contains([]string{"steady", "step", "soak"}, p.Mode) && !p.DropFinal &&
		slices.Contains([]int{1, 2, 4}, p.Endpoints) && p.Endpoints <= p.Generators && p.Generators%p.Endpoints == 0 &&
		p.InFlight >= p.Generators && p.InFlight <= maxInFlight && p.Rate > 0 && p.Rate <= maxRate &&
		p.Warmup >= 0 && p.Warmup <= maxPlanDuration && p.Duration > 0 && p.Duration <= maxPlanDuration &&
		p.Drain > 0 && p.Drain <= maxPlanDuration && p.Warmup+p.Duration+p.Drain <= maxPlanDuration &&
		phaseSlots(p.Warmup, p.Rate)+phaseSlots(p.Duration, p.Rate) <= maxArrivals && p.CPU > 0 && p.Payload >= 0 && p.Payload <= maxMessageBytes &&
		p.Tolerance >= 0 && p.Tolerance <= time.Second && p.Hold >= 0 && p.Hold <= p.Drain && p.MaxOutput >= 2*(maxTrialOutput+(1<<20)) && p.MaxOutput <= maxOutput &&
		validBatchInterval(p.BatchInterval, p.Duration)
}

func validateParallelSettings(p runPlan, settings workloadSettings) bool {
	if len(settings.Limits) != p.Endpoints || len(settings.Timers) != p.Endpoints {
		return false
	}
	limits := workloadLimits(p)
	if settings.ExpectedDefaults != (!p.HighCapacity && p.Endpoints == 1) {
		return false
	}
	for i, limit := range settings.Limits {
		if limit != limits || settings.Timers[i] != transaction.DefaultTimers() {
			return false
		}
	}
	return true
}

func generatorInterval(raw json.RawMessage) (runMetrics, resourceSample, resourceSample, error) {
	metrics, err := decodeMetrics(raw)
	if err != nil {
		return metrics, resourceSample{}, resourceSample{}, err
	}
	phases := [...]string{"idle", "warmup", "steady", "active", "drain", "cutoff", "drained", "recovered", "post-close"}
	if len(metrics.Samples) != len(phases) {
		return metrics, resourceSample{}, resourceSample{}, errors.New("missing or repeated resource phase")
	}
	var elapsed int64
	for i, sample := range metrics.Samples {
		if sample.Phase != phases[i] || sample.ElapsedNS < elapsed {
			return metrics, resourceSample{}, resourceSample{}, errors.New("invalid resource phase order or elapsed time")
		}
		elapsed = sample.ElapsedNS
	}
	steady, drain := metrics.Samples[2], metrics.Samples[4]
	if drain.ElapsedNS <= steady.ElapsedNS || drain.AllocationBytes < steady.AllocationBytes || drain.Allocations < steady.Allocations {
		return metrics, steady, drain, errors.New("invalid steady resource interval")
	}
	return metrics, steady, drain, nil
}

// The worker publishes the same count snapshot both in its final result and
// in the pre-close cutoff sample. Missing counters cannot establish a zero.
func validateWorkerCutoff(w workerResult, metrics runMetrics, drain resourceSample, server bool) error {
	mandatory := []string{
		"capacity_failures", "duplicate_completions", "local_failures",
		"received_requests", "received_responses", "encoded_requests", "encoded_responses",
		"observed_live_server_transactions", "active_driver_flows", "active_confirmed_calls", "active_registered_flows",
		"observed_live_streams", "observed_stream_establishments",
	}
	if server {
		mandatory = append(mandatory, "fixture_active_bindings")
	} else {
		mandatory = append(mandatory, "setup_connection_count", "setup_connection_ns_total")
	}
	for _, key := range mandatory {
		if _, ok := w.Counts[key]; !ok {
			return fmt.Errorf("missing cutoff counter %s", key)
		}
	}
	for _, count := range w.Counts {
		if count < 0 {
			return errors.New("negative cutoff counter")
		}
	}
	cutoff, occurrences := resourceSample{}, 0
	for _, sample := range metrics.Samples {
		if sample.Phase == "cutoff" {
			cutoff = sample
			occurrences++
		}
	}
	if !w.CutoffCaptured || occurrences != 1 || cutoff.ElapsedNS < drain.ElapsedNS || !maps.Equal(cutoff.Counts, w.Counts) {
		return errors.New("missing or inconsistent cutoff sample")
	}
	for _, sample := range metrics.Samples {
		if sample.ElapsedNS > cutoff.ElapsedNS {
			continue
		}
		for _, key := range []string{"capacity_failures", "duplicate_completions", "local_failures", "received_requests", "received_responses", "encoded_requests", "encoded_responses", "observed_stream_establishments"} {
			if n, ok := sample.Counts[key]; ok && (n < 0 || n > w.Counts[key]) {
				return errors.New("cutoff counter precedes an observed cumulative count")
			}
		}
	}
	if w.Counts["duplicate_completions"] != 0 {
		return errors.New("duplicate workload completions")
	}
	// The supported TCP OPTIONS workloads require no retention quiet timer.
	// Derive outstanding state from the same counters used by the worker.
	outstanding := w.Counts["observed_live_server_transactions"] != 0 || w.Counts["active_driver_flows"] != 0 ||
		w.Counts["active_confirmed_calls"] != 0 || w.Counts["active_registered_flows"] != 0 || w.Counts["fixture_active_bindings"] != 0
	r := w.Recovery
	if r.RequiredQuiet != 0 || r.InferredRetention || r.ObservedOutstanding != outstanding ||
		w.RecoveryIncomplete != (r.ObservedOutstanding || r.InferredRetention) || (r.LastActivityAge != nil && *r.LastActivityAge < 0) {
		return errors.New("inconsistent cutoff recovery evidence")
	}
	return nil
}

func generatorCPUFraction(start, end resourceSample, processorCount int) *float64 {
	if start.Process.CPUTimeNS == nil || end.Process.CPUTimeNS == nil || processorCount <= 0 ||
		start.ElapsedNS < 0 || end.ElapsedNS <= start.ElapsedNS || *start.Process.CPUTimeNS < 0 ||
		*end.Process.CPUTimeNS < *start.Process.CPUTimeNS {
		return nil
	}
	return new(float64(*end.Process.CPUTimeNS-*start.Process.CPUTimeNS) / (float64(end.ElapsedNS-start.ElapsedNS) * float64(processorCount)))
}

func generatorPace(p runPlan, g generatorResult) (paceResult, error) {
	var paced paceResult
	if len(g.Result.Report) == 0 || len(g.Result.Report) > maxWireOutput || json.Unmarshal(g.Result.Report, &paced) != nil {
		return paced, errors.New("missing or malformed pace report")
	}
	if paced.Rate != p.Rate || paced.Mode != p.Mode || paced.Duration != p.Duration || paced.Diagnostic != p.Profile || paced.Fault ||
		paced.ShardIndex != g.Index || paced.ShardCount != p.Generators || paced.StartUnixNS <= 0 ||
		paced.LatencyPrecision != histogramPrecision || paced.PacingPolicy == "" || len(paced.PacingPolicy) > 160 || paced.BatchInterval != p.BatchInterval || paced.Elapsed != p.Warmup+p.Duration+p.Drain ||
		paced.LatestTerminal < 0 || paced.LatestTerminal > paced.Elapsed || (!paced.HasTerminal && paced.LatestTerminal != 0) {
		return paced, errors.New("pace parameters or phase evidence mismatch")
	}
	for _, value := range []int{paced.OutstandingStart, paced.OutstandingEnd, paced.OutstandingDrain, paced.PeakOutstanding} {
		if value < 0 || value > g.InFlight || value > paced.PeakOutstanding {
			return paced, errors.New("invalid outstanding flow count")
		}
	}
	return paced, nil
}

// mergeGeneratorResults accepts only the complete assigned worker reports. It
// never fabricates a single-process resource interval or simultaneous peak.
func mergeGeneratorResults(p runPlan, generators []generatorResult) (workerResult, error) {
	var result workerResult
	if !parallelPlanBounded(p) || len(generators) > p.Generators {
		return result, errors.New("missing or invalid generator assignments")
	}
	ordered := make([]generatorResult, p.Generators)
	seen := make([]bool, p.Generators)
	for _, g := range generators {
		if g.Index < 0 || g.Index >= p.Generators || seen[g.Index] {
			return result, fmt.Errorf("generator %d: duplicate or invalid index", g.Index)
		}
		seen[g.Index] = true
		ordered[g.Index] = g
	}
	for i, ok := range seen {
		if !ok {
			return result, fmt.Errorf("generator %d: missing worker evidence", i)
		}
	}
	var warmup, steady cohortAccounting
	merged := paceResult{Rate: p.Rate, Mode: p.Mode, Duration: p.Duration, Diagnostic: p.Profile, LatencyPrecision: histogramPrecision, ShardCount: p.Generators, BatchInterval: p.BatchInterval}
	result.Counts = make(map[string]int64)
	var headroom []string
	local := p
	local.Endpoints = 1
	local.HighCapacity = true
	for i, g := range ordered {
		w := g.Result
		expectedFlight := p.InFlight / p.Generators
		if i < p.InFlight%p.Generators {
			expectedFlight++
		}
		if g.InFlight != expectedFlight || g.Endpoint != i%p.Endpoints || g.DriverHash == "" || g.DriverHash != ordered[0].DriverHash ||
			w.CPU != p.GeneratorCPU || w.Error != "" || !w.CutoffCaptured || w.SetupDuration < 0 || !validateParallelSettings(local, w.Settings) {
			return workerResult{}, fmt.Errorf("generator %d: incomplete or incompatible worker evidence", i)
		}
		if w.Counts["setup_connection_count"] != 1 || w.Counts["observed_stream_establishments"] != 1 || w.Counts["observed_live_streams"] != 1 {
			return workerResult{}, fmt.Errorf("generator %d: missing persistent connection evidence", i)
		}
		paced, err := generatorPace(p, g)
		if err != nil {
			return workerResult{}, fmt.Errorf("generator %d: %w", i, err)
		}
		if i == 0 {
			merged.StartUnixNS, merged.PacingPolicy = paced.StartUnixNS, paced.PacingPolicy
		} else if paced.StartUnixNS != merged.StartUnixNS || paced.PacingPolicy != merged.PacingPolicy {
			return workerResult{}, fmt.Errorf("generator %d: different shared start or pacing policy", i)
		}
		if err := mergeCohort(&warmup, paced.Warmup, shardSlotCount(int(phaseSlots(p.Warmup, p.Rate)), i, p.Generators)); err != nil {
			return workerResult{}, fmt.Errorf("generator %d warm-up: %w", i, err)
		}
		if err := mergeCohort(&steady, paced.Cohort, shardSlotCount(int(phaseSlots(p.Duration, p.Rate)), i, p.Generators)); err != nil {
			return workerResult{}, fmt.Errorf("generator %d steady: %w", i, err)
		}
		var all outcomeCounts
		sumOutcomes(&all, paced.Warmup.Outcomes)
		sumOutcomes(&all, paced.Cohort.Outcomes)
		if !boundedOutcomes(paced.Window, all.total()) || !boundedOutcomes(paced.DrainWindow, all.total()) ||
			paced.OutstandingDrain != all.Unresolved || paced.HasTerminal != (all.total() > all.Unresolved) ||
			paced.Window.Unresolved != 0 || paced.DrainWindow.Unresolved != 0 ||
			paced.OutstandingStart > paced.Warmup.Attempted ||
			paced.OutstandingStart+paced.Cohort.Attempted-paced.Window.total() != paced.OutstandingEnd ||
			paced.OutstandingEnd-paced.DrainWindow.total() != paced.OutstandingDrain ||
			(all.total() > 0 && paced.PeakOutstanding == 0) {
			return workerResult{}, fmt.Errorf("generator %d: unreconciled completion windows", i)
		}
		for j, total := range outcomeValues(all) {
			if outcomeValues(paced.Window)[j]+outcomeValues(paced.DrainWindow)[j] > total {
				return workerResult{}, fmt.Errorf("generator %d: completion windows exceed cohort outcomes", i)
			}
		}
		metrics, start, end, err := generatorInterval(w.Metrics)
		if err != nil {
			return workerResult{}, fmt.Errorf("generator %d: %w", i, err)
		}
		if metrics.Captured {
			return workerResult{}, fmt.Errorf("generator %d: unexpected diagnostic capture", i)
		}
		if err := validateWorkerCutoff(w, metrics, end, false); err != nil {
			return workerResult{}, fmt.Errorf("generator %d: %w", i, err)
		}
		if int64(all.Success) > w.Counts["encoded_requests"] || int64(all.Success) > w.Counts["received_responses"] {
			return workerResult{}, fmt.Errorf("generator %d: successful outcomes exceed counted SIP exchanges", i)
		}
		if cpu := generatorCPUFraction(start, end, w.CPU); cpu == nil {
			headroom = append(headroom, fmt.Sprintf("generator %d CPU evidence unavailable", i))
		} else if *cpu > generatorCPUHeadroom {
			headroom = append(headroom, fmt.Sprintf("generator %d CPU fraction exceeds 90%%", i))
		}
		if paced.Warmup.Missed+paced.Cohort.Missed != 0 {
			headroom = append(headroom, fmt.Sprintf("generator %d missed arrivals", i))
		}
		if w.Counts["capacity_failures"] != 0 {
			headroom = append(headroom, fmt.Sprintf("generator %d capacity failures", i))
		}
		for key, value := range w.Counts {
			if value < 0 || value > math.MaxInt64-result.Counts[key] {
				return workerResult{}, fmt.Errorf("generator %d: invalid observed counter", i)
			}
			result.Counts[key] += value
		}
		merged.Elapsed = max(merged.Elapsed, paced.Elapsed)
		merged.LatestTerminal = max(merged.LatestTerminal, paced.LatestTerminal)
		merged.HasTerminal = merged.HasTerminal || paced.HasTerminal
		merged.Incomplete = merged.Incomplete || paced.Incomplete || paced.OutstandingDrain > 0
		merged.OutstandingStart += paced.OutstandingStart
		merged.OutstandingEnd += paced.OutstandingEnd
		merged.OutstandingDrain += paced.OutstandingDrain
		merged.PeakOutstandingUpperBound += paced.PeakOutstanding
		sumOutcomes(&merged.Window, paced.Window)
		sumOutcomes(&merged.DrainWindow, paced.DrainWindow)
		result.CPU += w.CPU
		result.Settings.Limits = append(result.Settings.Limits, w.Settings.Limits...)
		result.Settings.Timers = append(result.Settings.Timers, w.Settings.Timers...)
		result.Settings.ExpectedDefaults = w.Settings.ExpectedDefaults
		result.SetupDuration = max(result.SetupDuration, w.SetupDuration)
		result.RecoveryIncomplete = result.RecoveryIncomplete || w.RecoveryIncomplete || w.Recovery.InferredRetention || w.Recovery.ObservedOutstanding
		result.Recovery.InferredRetention = result.Recovery.InferredRetention || w.Recovery.InferredRetention
		result.Recovery.ObservedOutstanding = result.Recovery.ObservedOutstanding || w.Recovery.ObservedOutstanding
		result.Recovery.RequiredQuiet = max(result.Recovery.RequiredQuiet, w.Recovery.RequiredQuiet)
		if age := w.Recovery.LastActivityAge; age != nil && (result.Recovery.LastActivityAge == nil || *age < *result.Recovery.LastActivityAge) {
			result.Recovery.LastActivityAge = new(*age)
		}
	}
	merged.GeneratorHeadroomProblem = strings.Join(headroom, "; ")
	merged.PeerCapacityFailures = result.Counts["capacity_failures"]
	merged.Warmup, merged.Cohort = mergedCohort(&warmup), mergedCohort(&steady)
	result.CutoffCaptured = true
	var err error
	result.Report, err = json.Marshal(merged)
	return result, err
}

// Read explicit trials from raw worker reports every time; the stored Client
// field is a convenient derived representation, never evidence by itself.
func parallelTrialEvidence(trial trialResult) (workerResult, error) {
	p := trial.Plan
	if !parallelPlanBounded(p) || p.CPU > trial.HostCPU || p.GeneratorCPU > trial.HostCPU || trial.StartUnixNS <= 0 || trial.DriverHash == "" || trial.TargetDriverHash != trial.DriverHash || trial.PeerDriverHash != trial.DriverHash {
		return workerResult{}, errors.New("parallel plan or driver identity mismatch")
	}
	for _, g := range trial.Generators {
		if g.DriverHash != trial.DriverHash {
			return workerResult{}, fmt.Errorf("generator %d: different driver identity", g.Index)
		}
		var paced paceResult
		if json.Unmarshal(g.Result.Report, &paced) != nil || paced.StartUnixNS != trial.StartUnixNS {
			return workerResult{}, fmt.Errorf("generator %d: shared start evidence mismatch", g.Index)
		}
	}
	if trial.Server.CPU != p.CPU || !validateParallelSettings(p, trial.Server.Settings) || !trial.Server.CutoffCaptured || trial.Server.Error != "" {
		return workerResult{}, errors.New("incomplete or incompatible measured server evidence")
	}
	metrics, steady, drain, err := generatorInterval(trial.Server.Metrics)
	if err != nil {
		return workerResult{}, errors.New("invalid measured server resource interval")
	}
	if metrics.Captured != p.Profile {
		return workerResult{}, errors.New("measured server diagnostic capture does not match the plan")
	}
	if err := validateWorkerCutoff(trial.Server, metrics, drain, true); err != nil {
		return workerResult{}, fmt.Errorf("measured server: %w", err)
	}
	if steady.Counts["observed_stream_establishments"] != int64(p.Generators) || trial.Server.Counts["observed_stream_establishments"] != int64(p.Generators) ||
		trial.Server.Counts["observed_live_streams"] != int64(p.Generators) {
		return workerResult{}, errors.New("missing or incompatible measured server connection population")
	}
	merged, err := mergeGeneratorResults(p, trial.Generators)
	if err != nil {
		return workerResult{}, err
	}
	var paced paceResult
	if err := json.Unmarshal(merged.Report, &paced); err != nil {
		return workerResult{}, errors.New("invalid merged generator report")
	}
	successes := int64(paced.Warmup.Outcomes.Success + paced.Cohort.Outcomes.Success)
	if successes > trial.Server.Counts["received_requests"] || successes > trial.Server.Counts["encoded_responses"] {
		return workerResult{}, errors.New("measured server: successful outcomes exceed counted SIP exchanges")
	}
	return merged, nil
}

type generatorSummary struct {
	Index              int              `json:"index"`
	InFlight           int              `json:"in_flight"`
	Endpoint           int              `json:"endpoint"`
	DriverHash         string           `json:"driver_hash"`
	CPU                int              `json:"cpu"`
	CPUFraction        *float64         `json:"cpu_fraction,omitempty"`
	Pace               *paceResult      `json:"pace,omitempty"`
	Metrics            runMetrics       `json:"metrics"`
	Counts             map[string]int64 `json:"counts"`
	Settings           workloadSettings `json:"settings"`
	Recovery           recoveryEvidence `json:"recovery"`
	RecoveryIncomplete bool             `json:"recovery_incomplete"`
	CutoffCaptured     bool             `json:"cutoff_captured"`
	SetupDuration      time.Duration    `json:"setup_duration_ns"`
	Problems           []string         `json:"problems,omitempty"`
	Cost               *resourceCost    `json:"cost,omitempty"`
}

// Sparse bucket data stays in the original worker reports. Summaries contain
// quantiles and sample counts so a result file does not duplicate that data.
func stripBuckets(p *paceResult) {
	for _, c := range []*cohortResult{&p.Warmup, &p.Cohort} {
		for kind, latency := range c.Latency {
			latency.Scheduling.Buckets = nil
			latency.Exchange.Buckets = nil
			latency.EndToEnd.Buckets = nil
			c.Latency[kind] = latency
		}
	}
}

func summarizeGenerator(g generatorResult) generatorSummary {
	w := g.Result
	s := generatorSummary{Index: g.Index, InFlight: g.InFlight, Endpoint: g.Endpoint, DriverHash: g.DriverHash,
		CPU: w.CPU, Counts: w.Counts, Settings: w.Settings, Recovery: w.Recovery, SetupDuration: w.SetupDuration,
		RecoveryIncomplete: w.RecoveryIncomplete, CutoffCaptured: w.CutoffCaptured}
	if w.Error != "" || !w.CutoffCaptured {
		s.Problems = append(s.Problems, "missing or failed worker cutoff")
	}
	var pace paceResult
	if json.Unmarshal(w.Report, &pace) != nil || pace.ShardCount <= 0 {
		s.Problems = append(s.Problems, "missing or malformed pace report")
	} else {
		stripBuckets(&pace)
		s.Pace = &pace
		if pace.Warmup.Missed != 0 || pace.Cohort.Missed != 0 {
			s.Problems = append(s.Problems, "missed arrivals")
		}
	}
	metrics, start, end, err := generatorInterval(w.Metrics)
	s.Metrics = metrics
	if err != nil {
		s.Problems = append(s.Problems, "invalid steady resource interval")
	} else {
		s.CPUFraction = generatorCPUFraction(start, end, w.CPU)
		if s.Pace != nil {
			if cost, err := calculateResourceCost(start, end, pace.Cohort.Attempted, pace.Window.Success); err == nil {
				s.Cost = &cost
			}
		}
	}
	if s.CPUFraction == nil {
		s.Problems = append(s.Problems, "CPU evidence unavailable")
	} else if *s.CPUFraction > generatorCPUHeadroom {
		s.Problems = append(s.Problems, "CPU fraction exceeds 90%")
	}
	if w.Counts["capacity_failures"] != 0 {
		s.Problems = append(s.Problems, "capacity failures observed")
	}
	if w.Counts["duplicate_completions"] != 0 {
		s.Problems = append(s.Problems, "duplicate workload completions")
	}
	return s
}

func summarizeGenerators(trial trialResult) []generatorSummary {
	var summaries []generatorSummary
	seen := make(map[int]bool)
	for _, g := range trial.Generators {
		summaries = append(summaries, summarizeGenerator(g))
		seen[g.Index] = true
	}
	if parallelPlanBounded(trial.Plan) {
		for i := range trial.Plan.Generators {
			if !seen[i] {
				summaries = append(summaries, generatorSummary{Index: i, Problems: []string{"missing worker evidence"}})
			}
		}
	}
	slices.SortStableFunc(summaries, func(a, b generatorSummary) int { return cmp.Compare(a.Index, b.Index) })
	return summaries
}
