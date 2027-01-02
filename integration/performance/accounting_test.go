package performance_test

import (
	"fmt"
	"math"
	"math/bits"
	"sync"
	"time"
)

type outcome string

const (
	outcomeSuccess         outcome = "success"
	outcomeRejected        outcome = "rejected"
	outcomeFailed          outcome = "failed"
	outcomeTimedOut        outcome = "timed_out"
	outcomeCanceled        outcome = "canceled"
	outcomeUnresolved      outcome = "unresolved"
	outcomeAccountingError outcome = "accounting_error"
)

type outcomeCounts struct {
	Success    int `json:"success"`
	Rejected   int `json:"rejected"`
	Failed     int `json:"failed"`
	TimedOut   int `json:"timed_out"`
	Canceled   int `json:"canceled"`
	Unresolved int `json:"unresolved"`
}

func (c *outcomeCounts) add(value outcome) bool {
	switch value {
	case outcomeSuccess:
		c.Success++
	case outcomeRejected:
		c.Rejected++
	case outcomeFailed:
		c.Failed++
	case outcomeTimedOut:
		c.TimedOut++
	case outcomeCanceled:
		c.Canceled++
	case outcomeUnresolved:
		c.Unresolved++
	default:
		return false
	}
	return true
}

func (c outcomeCounts) valid() bool {
	return c.Success >= 0 && c.Rejected >= 0 && c.Failed >= 0 &&
		c.TimedOut >= 0 && c.Canceled >= 0 && c.Unresolved >= 0
}

func (c outcomeCounts) total() int {
	return c.Success + c.Rejected + c.Failed + c.TimedOut + c.Canceled + c.Unresolved
}

const (
	histogramMax = 24 * time.Hour
	// At most 16 buckets per binary order of magnitude; zero has its own
	// bucket. The bucket width is at most 1/16 of its lower bound for
	// durations of at least 16 ns. Values below 32 ns are represented exactly.
	histogramSubdivisions = 16
	histogramBucketCount  = 1 + histogramSubdivisions*64
	histogramPrecision    = "Nanoseconds, nearest-rank upper bounds, at most 1/16 relative bucket width; overflow above 24h"
)

type latencyHistogram struct {
	counts   [histogramBucketCount]int
	samples  int
	overflow int
}

type latencySummary struct {
	Samples  int             `json:"samples"`
	Overflow int             `json:"overflow"`
	P50      time.Duration   `json:"p50_ns"`
	P95      time.Duration   `json:"p95_ns"`
	P99      time.Duration   `json:"p99_ns"`
	Buckets  []latencyBucket `json:"buckets,omitempty"`
}

type latencyBucket struct {
	Index int `json:"index"`
	Count int `json:"count"`
}

func bucketIndex(value time.Duration) int {
	if value == 0 {
		return 0
	}
	exponent := bits.Len64(uint64(value)) - 1
	base := uint64(1) << exponent
	width := max(uint64(1), base/histogramSubdivisions)
	return 1 + exponent*histogramSubdivisions + int((uint64(value)-base)/width)
}

func bucketUpperBound(index int) time.Duration {
	if index == 0 {
		return 0
	}
	exponent := (index - 1) / histogramSubdivisions
	sub := (index - 1) % histogramSubdivisions
	base := uint64(1) << exponent
	width := max(uint64(1), base/histogramSubdivisions)
	return min(histogramMax, time.Duration(base+uint64(sub+1)*width-1))
}

func (h *latencyHistogram) add(value time.Duration) {
	h.samples++
	if value < 0 || value > histogramMax {
		h.overflow++
		return
	}
	h.counts[bucketIndex(value)]++
}

// quantile returns the nearest-rank upper bound. An empty distribution or a
// rank beyond the recorded range returns zero; Samples and Overflow identify
// those cases. A genuine zero-duration observation is representable.
func (h *latencyHistogram) quantile(percent int) time.Duration {
	if h.samples == 0 {
		return 0
	}
	rank := int((int64(h.samples)*int64(percent) + 99) / 100)
	for index, count := range h.counts {
		rank -= count
		if rank <= 0 {
			return bucketUpperBound(index)
		}
	}
	return 0
}

func (h *latencyHistogram) summary() latencySummary {
	return latencySummary{
		Samples: h.samples, Overflow: h.overflow,
		P50: h.quantile(50), P95: h.quantile(95), P99: h.quantile(99),
	}
}

func (h *latencyHistogram) summaryWithBuckets(include bool) latencySummary {
	s := h.summary()
	if include {
		for i, count := range h.counts {
			if count != 0 {
				s.Buckets = append(s.Buckets, latencyBucket{Index: i, Count: count})
			}
		}
	}
	return s
}

type outcomeLatency struct {
	Scheduling latencySummary `json:"scheduling"`
	Exchange   latencySummary `json:"exchange"`
	EndToEnd   latencySummary `json:"end_to_end"`
}

type latencyDistributions struct {
	scheduling latencyHistogram
	exchange   latencyHistogram
	endToEnd   latencyHistogram
}

type cohortResult struct {
	Scheduled        int                        `json:"scheduled"`
	Missed           int                        `json:"missed"`
	MissedLate       int                        `json:"missed_late"`
	MissedInFlight   int                        `json:"missed_in_flight"`
	MissedCanceled   int                        `json:"missed_canceled"`
	Attempted        int                        `json:"attempted"`
	Outcomes         outcomeCounts              `json:"outcomes"`
	AccountingErrors int                        `json:"accounting_errors"`
	Latency          map[outcome]outcomeLatency `json:"latency"`
}

func (c cohortResult) reconciled() bool {
	return c.Scheduled >= 0 && c.Missed >= 0 && c.Attempted >= 0 &&
		c.MissedLate >= 0 && c.MissedInFlight >= 0 && c.MissedCanceled >= 0 &&
		c.Outcomes.valid() &&
		c.Scheduled == c.Missed+c.Attempted &&
		c.Missed == c.MissedLate+c.MissedInFlight+c.MissedCanceled &&
		c.Attempted == c.Outcomes.total() &&
		c.AccountingErrors == 0
}

type paceResult struct {
	BatchInterval             time.Duration `json:"batch_interval_ns,omitempty"`
	ShardIndex                int           `json:"shard_index,omitempty"`
	ShardCount                int           `json:"shard_count,omitempty"`
	StartUnixNS               int64         `json:"start_unix_ns,omitempty"`
	PeakOutstandingUpperBound int           `json:"peak_outstanding_upper_bound,omitempty"`
	GeneratorEvidenceProblem  string        `json:"generator_evidence_problem,omitempty"`
	GeneratorHeadroomProblem  string        `json:"generator_headroom_problem,omitempty"`
	Rate                      int           `json:"rate"`
	Elapsed                   time.Duration `json:"elapsed_ns"`
	LatestTerminal            time.Duration `json:"latest_terminal_ns"`
	HasTerminal               bool          `json:"has_terminal"`
	Mode                      string        `json:"mode"`
	Duration                  time.Duration `json:"duration_ns"`
	Diagnostic                bool          `json:"diagnostic"`
	Fault                     bool          `json:"fault"`
	Warmup                    cohortResult  `json:"warmup"`
	Cohort                    cohortResult  `json:"cohort"`
	Window                    outcomeCounts `json:"window_completions"`
	DrainWindow               outcomeCounts `json:"drain_completions"`
	OutstandingStart          int           `json:"outstanding_start"`
	OutstandingEnd            int           `json:"outstanding_end"`
	OutstandingDrain          int           `json:"outstanding_drain"`
	PeakOutstanding           int           `json:"peak_outstanding"`
	Incomplete                bool          `json:"incomplete"`
	LatencyPrecision          string        `json:"latency_precision"`
	PeerCapacityFailures      int64         `json:"peer_capacity_failures"`
	CapacityFailures          int64         `json:"local_capacity_failures"`
	PacingPolicy              string        `json:"pacing_policy"`
}

type arrivalPhase int

const (
	phaseWarmup arrivalPhase = iota
	phaseSteady
)

type missReason int

const (
	missLate missReason = iota
	missInFlight
	missCanceled
)

type cohortAccounting struct {
	counts cohortResult
	hist   map[outcome]*latencyDistributions
}

// Each attempt token belongs to one ledger. Its done state is guarded by
// that ledger's mutex, including duplicate terminal notifications.
type arrivalAttempt struct {
	phase                arrivalPhase
	scheduled, attempted time.Time
	done                 bool
}

type arrivalLedger struct {
	mu sync.Mutex

	cohorts        [2]cohortAccounting
	active         map[*arrivalAttempt]struct{}
	steadyStart    time.Time
	steadyEnd      time.Time
	drainEnd       time.Time
	latestTerminal time.Time

	window, drainWindow            outcomeCounts
	startBacklog, endBacklog, peak int
	frozen                         bool
}

func newArrivalLedger(start, end, drainEnd time.Time, warmupCount, steadyCount int) *arrivalLedger {
	l := &arrivalLedger{
		steadyStart: start, steadyEnd: end, drainEnd: drainEnd,
		active: make(map[*arrivalAttempt]struct{}),
	}
	l.cohorts[phaseWarmup].counts.Scheduled = warmupCount
	l.cohorts[phaseSteady].counts.Scheduled = steadyCount
	return l
}

func (l *arrivalLedger) miss(phase arrivalPhase, reason missReason, count int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozen {
		return
	}
	c := &l.cohorts[phase].counts
	c.Missed += count
	switch reason {
	case missLate:
		c.MissedLate += count
	case missInFlight:
		c.MissedInFlight += count
	case missCanceled:
		c.MissedCanceled += count
	}
}

func (l *arrivalLedger) begin(phase arrivalPhase, scheduled, attempted time.Time) *arrivalAttempt {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozen {
		return nil
	}
	a := &arrivalAttempt{phase: phase, scheduled: scheduled, attempted: attempted}
	l.active[a] = struct{}{}
	l.cohorts[phase].counts.Attempted++
	if attempted.Before(l.steadyStart) {
		l.startBacklog++
	}
	if attempted.Before(l.steadyEnd) {
		l.endBacklog++
	}
	l.peak = max(l.peak, len(l.active))
	return a
}

func (l *arrivalLedger) complete(a *arrivalAttempt, terminal time.Time, value outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozen {
		return
	}
	c := &l.cohorts[a.phase]
	if a.done {
		c.counts.AccountingErrors++
		return
	}
	a.done = true
	// A worker can return while the pacer joins after its drain deadline.
	// Keep it unresolved at the measurement cutoff in that case.
	if !terminal.Before(l.drainEnd) {
		return
	}
	delete(l.active, a)

	if terminal.Before(a.attempted) || a.attempted.Before(a.scheduled) {
		c.counts.AccountingErrors++
		value = outcomeFailed
	}
	if !c.counts.Outcomes.add(value) {
		c.counts.AccountingErrors++
		value = outcomeFailed
		c.counts.Outcomes.add(value)
	}
	if a.attempted.Before(l.steadyStart) && terminal.Before(l.steadyStart) {
		l.startBacklog--
	}
	if a.attempted.Before(l.steadyEnd) && terminal.Before(l.steadyEnd) {
		l.endBacklog--
	}
	if !terminal.Before(l.steadyStart) {
		switch {
		case terminal.Before(l.steadyEnd):
			l.window.add(value)
		case !terminal.After(l.drainEnd):
			l.drainWindow.add(value)
		}
	}
	h := c.distribution(value)
	h.scheduling.add(a.attempted.Sub(a.scheduled))
	if value != outcomeUnresolved {
		if terminal.After(l.latestTerminal) {
			l.latestTerminal = terminal
		}
		h.exchange.add(terminal.Sub(a.attempted))
		h.endToEnd.add(terminal.Sub(a.scheduled))
	}
}

func (c *cohortAccounting) distribution(value outcome) *latencyDistributions {
	if c.hist == nil {
		c.hist = make(map[outcome]*latencyDistributions)
	}
	h := c.hist[value]
	if h == nil {
		h = new(latencyDistributions)
		c.hist[value] = h
	}
	return h
}

func (l *arrivalLedger) cutoff(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if at.Before(l.drainEnd) {
		l.drainEnd = at
	}
}

func (l *arrivalLedger) snapshot(cfg paceConfig, incomplete bool) paceResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frozen = true
	for a := range l.active {
		c := &l.cohorts[a.phase]
		c.counts.Outcomes.Unresolved++
		// Scheduling delay is known even without a terminal result. End
		// to end and exchange latencies remain unobserved.
		c.distribution(outcomeUnresolved).scheduling.add(a.attempted.Sub(a.scheduled))
	}
	for i := range l.cohorts {
		c := &l.cohorts[i]
		c.counts.Latency = make(map[outcome]outcomeLatency, len(c.hist))
		for value, h := range c.hist {
			c.counts.Latency[value] = outcomeLatency{
				Scheduling: h.scheduling.summaryWithBuckets(cfg.ShardCount > 0),
				Exchange:   h.exchange.summaryWithBuckets(cfg.ShardCount > 0),
				EndToEnd:   h.endToEnd.summaryWithBuckets(cfg.ShardCount > 0),
			}
		}
	}
	origin := l.steadyStart.Add(-cfg.Warmup)
	var latestTerminal time.Duration
	hasTerminal := !l.latestTerminal.IsZero()
	if hasTerminal {
		latestTerminal = l.latestTerminal.Sub(origin)
	}
	var startUnixNS int64
	if cfg.ShardCount > 0 {
		startUnixNS = cfg.StartAt.UnixNano()
	}
	return paceResult{
		ShardIndex: cfg.ShardIndex, ShardCount: cfg.ShardCount, StartUnixNS: startUnixNS, BatchInterval: cfg.BatchInterval,
		Rate: cfg.Rate, Mode: cfg.Mode, Duration: cfg.Duration,
		Elapsed: l.drainEnd.Sub(origin), LatestTerminal: latestTerminal, HasTerminal: hasTerminal,
		Diagnostic: cfg.Diagnostic, Fault: cfg.Fault,
		Warmup: l.cohorts[phaseWarmup].counts,
		Cohort: l.cohorts[phaseSteady].counts,
		Window: l.window, DrainWindow: l.drainWindow,
		OutstandingStart: l.startBacklog, OutstandingEnd: l.endBacklog,
		OutstandingDrain: len(l.active), PeakOutstanding: l.peak,
		Incomplete: incomplete || len(l.active) != 0 ||
			l.cohorts[phaseWarmup].counts.Outcomes.Unresolved != 0 || l.cohorts[phaseSteady].counts.Outcomes.Unresolved != 0,
		LatencyPrecision: histogramPrecision,
	}
}

type capacityCriteria struct {
	MaxUnsuccessfulFraction float64       `json:"max_unsuccessful_fraction"`
	MaxP99                  time.Duration `json:"max_p99_ns"`
	MinimumSuccess          int           `json:"minimum_success"`
	MaxBacklogGrowth        int           `json:"max_backlog_growth"`
}

const (
	stepPassing      = "passing"
	stepFailing      = "failing"
	stepInconclusive = "inconclusive"
)

type trialAssessment struct {
	Status               string  `json:"status"`
	Reason               string  `json:"reason"`
	UnsuccessfulFraction float64 `json:"unsuccessful_fraction"`
}

type stepAssessment struct {
	Status  string            `json:"status"`
	Reason  string            `json:"reason"`
	Trials  int               `json:"trials"`
	Results []trialAssessment `json:"results"`
}

func (c capacityCriteria) valid() bool {
	return !math.IsNaN(c.MaxUnsuccessfulFraction) &&
		c.MaxUnsuccessfulFraction >= 0 && c.MaxUnsuccessfulFraction <= 1 &&
		c.MaxP99 > 0 && c.MinimumSuccess > 0 && c.MaxBacklogGrowth >= 0
}

func assessTrial(criteria capacityCriteria, trial paceResult) trialAssessment {
	c := trial.Cohort
	a := trialAssessment{}
	if c.Scheduled > 0 {
		a.UnsuccessfulFraction = float64(c.Scheduled-c.Outcomes.Success) / float64(c.Scheduled)
	}
	switch {
	case trial.Diagnostic || trial.Fault || trial.Mode == "burst":
		a.Status, a.Reason = stepInconclusive, "Diagnostic, fault, or burst run"
	case trial.GeneratorEvidenceProblem != "":
		a.Status, a.Reason = stepInconclusive, trial.GeneratorEvidenceProblem
	case trial.GeneratorHeadroomProblem != "":
		a.Status, a.Reason = stepInconclusive, trial.GeneratorHeadroomProblem
	case c.Scheduled <= 0 || !c.reconciled() || !trial.Warmup.reconciled():
		a.Status, a.Reason = stepInconclusive, "Empty or unreconciled arrival cohort"
	case c.Missed != 0 || trial.Warmup.Missed != 0:
		a.Status, a.Reason = stepInconclusive, "Generator missed arrivals"
	case trial.PeerCapacityFailures != 0:
		a.Status, a.Reason = stepInconclusive, "Peer capacity failure observed"
	case trial.CapacityFailures != 0:
		a.Status, a.Reason = stepFailing, "Local capacity failure observed"
	case a.UnsuccessfulFraction > criteria.MaxUnsuccessfulFraction:
		a.Status, a.Reason = stepFailing, "Unsuccessful fraction exceeds limit"
	case c.Outcomes.Success < criteria.MinimumSuccess:
		a.Status, a.Reason = stepFailing, "Insufficient successful observations"
	case trial.Incomplete || trial.OutstandingDrain > 0 || c.Outcomes.Unresolved > 0:
		a.Status, a.Reason = stepFailing, "Incomplete recovery"
	case trial.OutstandingEnd-trial.OutstandingStart > criteria.MaxBacklogGrowth:
		a.Status, a.Reason = stepFailing, "Outstanding work grew beyond limit"
	default:
		h := c.Latency[outcomeSuccess].EndToEnd
		switch {
		case h.Samples != c.Outcomes.Success || h.Overflow != 0:
			a.Status, a.Reason = stepInconclusive, "Incomplete successful latency distribution"
		case h.P99 > criteria.MaxP99:
			a.Status, a.Reason = stepFailing, "Successful end-to-end p99 exceeds limit"
		default:
			a.Status, a.Reason = stepPassing, "All declared criteria met"
		}
	}
	return a
}

func classifyStep(criteria capacityCriteria, trials []paceResult) stepAssessment {
	a := stepAssessment{Status: stepPassing, Reason: "All repetitions met the criteria", Trials: len(trials)}
	if !criteria.valid() {
		a.Status, a.Reason = stepInconclusive, "Missing or invalid capacity criteria"
		return a
	}
	if len(trials) < 3 {
		a.Status, a.Reason = stepInconclusive, "At least three independent repetitions required"
		return a
	}
	first := trials[0]
	for _, trial := range trials {
		result := assessTrial(criteria, trial)
		if trial.Rate != first.Rate || trial.Mode != first.Mode || trial.Duration != first.Duration || trial.BatchInterval != first.BatchInterval {
			result.Status, result.Reason = stepInconclusive, "Repetitions use different arrival parameters"
		}
		a.Results = append(a.Results, result)
		// A generator-limited or otherwise untrustworthy repetition prevents
		// attributing the step to endpoint saturation.
		if result.Status == stepInconclusive {
			a.Status, a.Reason = result.Status, result.Reason
		} else if result.Status == stepFailing && a.Status != stepInconclusive {
			a.Status, a.Reason = result.Status, result.Reason
		}
	}
	return a
}

type sweepStep struct {
	Rate   int
	Trials []paceResult
}

type sweepAssessment struct {
	HighestRepeatablyPassing int              `json:"highest_repeatably_passing_rate"`
	HighestPassing           int              `json:"highest_consecutive_passing_rate"`
	FirstFailing             int              `json:"first_failing_rate"`
	LowerBound               bool             `json:"lower_bound"`
	Steps                    []stepAssessment `json:"steps"`
}

func classifySweep(criteria capacityCriteria, steps []sweepStep) (sweepAssessment, error) {
	var a sweepAssessment
	previousRate := 0
	consecutive := true
	for _, step := range steps {
		if step.Rate <= previousRate {
			return sweepAssessment{}, fmt.Errorf("sweep rates must be strictly increasing")
		}
		previousRate = step.Rate
		result := classifyStep(criteria, step.Trials)
		for _, trial := range step.Trials {
			if trial.Rate != step.Rate {
				return sweepAssessment{}, fmt.Errorf("trial rate does not match sweep step %d", step.Rate)
			}
		}
		a.Steps = append(a.Steps, result)
		if result.Status == stepPassing {
			a.HighestRepeatablyPassing = step.Rate
			if consecutive {
				a.HighestPassing = step.Rate
			}
		} else {
			consecutive = false
		}
		if result.Status == stepFailing && a.FirstFailing == 0 {
			a.FirstFailing = step.Rate
		}
	}
	a.LowerBound = a.HighestRepeatablyPassing != 0 && a.FirstFailing == 0
	return a, nil
}
