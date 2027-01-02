package performance_test

import (
	"reflect"
	"testing"
	"time"
)

func TestLatencyHistogramNearestRank(t *testing.T) {
	var histogram latencyHistogram
	if result := histogram.summary(); !reflect.DeepEqual(result, latencySummary{}) {
		t.Fatalf("empty summary = %+v", result)
	}
	for i := 1; i <= 20; i++ {
		histogram.add(time.Duration(i))
	}
	want := latencySummary{Samples: 20, P50: 10, P95: 19, P99: 20}
	if result := histogram.summary(); !reflect.DeepEqual(result, want) {
		t.Fatalf("summary = %+v, want %+v", result, want)
	}
	var overflow latencyHistogram
	overflow.add(1000 * time.Nanosecond)
	overflow.add(histogramMax + 1)
	if result := overflow.summary(); !reflect.DeepEqual(result, latencySummary{Samples: 2, Overflow: 1, P50: 1023}) {
		t.Fatalf("overflow summary = %+v", result)
	}
	for _, value := range []time.Duration{0, 1, 15, 16, 31, 32, time.Millisecond, time.Second, time.Hour, histogramMax} {
		upper := bucketUpperBound(bucketIndex(value))
		if upper < value || upper-value > value/histogramSubdivisions {
			t.Errorf("bucket upper bound %v for %v", upper, value)
		}
	}
}

func TestArrivalLedgerReconcilesCohort(t *testing.T) {
	start := time.Now()
	end := start.Add(time.Second)
	l := newArrivalLedger(start, end, end.Add(time.Second), 0, 100)
	l.miss(phaseSteady, missLate, 10)
	for i := range 90 {
		a := l.begin(phaseSteady, start, start.Add(time.Microsecond))
		result := outcomeSuccess
		if i < 5 {
			result = outcomeTimedOut
		}
		l.complete(a, start.Add(time.Millisecond), result)
	}
	result := l.snapshot(paceConfig{}, false)
	c := result.Cohort
	if !c.reconciled() || c.Scheduled != 100 || c.Missed != 10 ||
		c.Attempted != 90 || c.Outcomes.Success != 85 || c.Outcomes.TimedOut != 5 {
		t.Fatalf("unreconciled cohort: %+v", c)
	}
	if result.Window.Success != 85 || result.Window.TimedOut != 5 || result.Incomplete {
		t.Fatalf("unexpected window or recovery: %+v", result)
	}
	samples := c.Latency[outcomeSuccess]
	if samples.Scheduling.Samples != 85 || samples.Exchange.Samples != 85 || samples.EndToEnd.Samples != 85 ||
		samples.Scheduling.P99 < time.Microsecond || samples.EndToEnd.P99 < time.Millisecond {
		t.Fatalf("unexpected latency observations: %+v", samples)
	}
}

func TestArrivalLedgerFlagsDuplicateAndUnknownCompletion(t *testing.T) {
	start := time.Now()
	end := start.Add(time.Second)
	l := newArrivalLedger(start, end, end.Add(time.Second), 0, 3)
	a := l.begin(phaseSteady, start, start)
	l.complete(a, start, outcomeSuccess)
	l.complete(a, start, outcomeSuccess)
	b := l.begin(phaseSteady, start, start)
	l.complete(b, start, outcomeAccountingError)
	c := l.begin(phaseSteady, start, start)
	l.complete(c, start, outcome("unknown"))
	result := l.snapshot(paceConfig{}, false).Cohort
	if result.reconciled() || result.AccountingErrors != 3 ||
		result.Outcomes.Success != 1 || result.Outcomes.Failed != 2 ||
		result.Outcomes.total() != result.Attempted {
		t.Fatalf("duplicate or unknown results were accepted: %+v", result)
	}
}

func TestArrivalLedgerCutoff(t *testing.T) {
	start := time.Now()
	end := start.Add(time.Second)
	drain := end.Add(time.Second)
	l := newArrivalLedger(start, end, drain, 0, 2)
	a := l.begin(phaseSteady, start, start)
	b := l.begin(phaseSteady, start, start)
	l.complete(a, end.Add(time.Millisecond), outcomeCanceled)
	l.complete(b, drain.Add(time.Nanosecond), outcomeSuccess)
	result := l.snapshot(paceConfig{}, false)
	if !result.Cohort.reconciled() || !result.Incomplete || result.OutstandingDrain != 1 ||
		result.Cohort.Outcomes.Unresolved != 1 || result.Cohort.Outcomes.Canceled != 1 ||
		result.Cohort.Outcomes.Success != 0 || result.DrainWindow.Canceled != 1 {
		t.Fatalf("incorrect cutoff accounting: %+v", result)
	}
}

func successfulTrial(rate int) paceResult {
	return paceResult{
		Rate: rate, Mode: "steady", Duration: time.Second,
		Cohort: cohortResult{
			Scheduled: 100, Attempted: 100, Outcomes: outcomeCounts{Success: 100},
			Latency: map[outcome]outcomeLatency{
				outcomeSuccess: {EndToEnd: latencySummary{Samples: 100, P99: time.Millisecond}},
			},
		},
	}
}

func TestClassifyStep(t *testing.T) {
	criteria := capacityCriteria{
		MaxUnsuccessfulFraction: 0.01,
		MaxP99:                  10 * time.Millisecond,
		MinimumSuccess:          10,
		MaxBacklogGrowth:        1,
	}
	tests := []struct {
		name   string
		mutate func(*paceResult)
		want   string
	}{
		{name: "passing", mutate: func(*paceResult) {}, want: stepPassing},
		{name: "fast rejection", mutate: func(r *paceResult) {
			r.Cohort.Outcomes = outcomeCounts{Success: 10, Rejected: 90}
			r.Cohort.Latency[outcomeSuccess] = outcomeLatency{EndToEnd: latencySummary{Samples: 10, P99: time.Microsecond}}
		}, want: stepFailing},
		{name: "no success", mutate: func(r *paceResult) {
			r.Cohort.Outcomes = outcomeCounts{Rejected: 100}
		}, want: stepFailing},
		{name: "generator saturation", mutate: func(r *paceResult) {
			r.Cohort.Attempted, r.Cohort.Missed, r.Cohort.MissedLate = 90, 10, 10
			r.Cohort.Outcomes.Success = 90
		}, want: stepInconclusive},
		{name: "peer capacity exhaustion", mutate: func(r *paceResult) { r.PeerCapacityFailures = 1 }, want: stepInconclusive},
		{name: "capacity exhaustion despite wire success", mutate: func(r *paceResult) { r.CapacityFailures = 1 }, want: stepFailing},
		{name: "incomplete recovery", mutate: func(r *paceResult) {
			r.Incomplete, r.OutstandingDrain = true, 1
		}, want: stepFailing},
		{name: "growth", mutate: func(r *paceResult) {
			r.OutstandingStart, r.OutstandingEnd = 1, 3
		}, want: stepFailing},
		{name: "high end to end latency", mutate: func(r *paceResult) {
			r.Cohort.Latency[outcomeSuccess] = outcomeLatency{
				Exchange: latencySummary{Samples: 100, P99: time.Microsecond},
				EndToEnd: latencySummary{Samples: 100, P99: time.Second},
			}
		}, want: stepFailing},
		{name: "diagnostic", mutate: func(r *paceResult) { r.Diagnostic = true }, want: stepInconclusive},
		{name: "fault", mutate: func(r *paceResult) { r.Fault = true }, want: stepInconclusive},
		{name: "different rate", mutate: func(r *paceResult) { r.Rate++ }, want: stepInconclusive},
		{name: "duplicate", mutate: func(r *paceResult) { r.Cohort.AccountingErrors++ }, want: stepInconclusive},
		{name: "empty", mutate: func(r *paceResult) { r.Cohort = cohortResult{} }, want: stepInconclusive},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			trials := []paceResult{successfulTrial(100), successfulTrial(100), successfulTrial(100)}
			test.mutate(&trials[2])
			result := classifyStep(criteria, trials)
			if result.Status != test.want || result.Trials != 3 {
				t.Fatalf("classification = %+v, want %s", result, test.want)
			}
			if test.name == "fast rejection" && result.Results[2].UnsuccessfulFraction != 0.9 {
				t.Fatalf("wrong failure rate: %+v", result.Results[2])
			}
		})
	}
	if result := classifyStep(criteria, []paceResult{successfulTrial(100)}); result.Status != stepInconclusive {
		t.Fatalf("a single repetition passed: %+v", result)
	}
}

func TestClassifySweep(t *testing.T) {
	criteria := capacityCriteria{MaxP99: time.Second, MinimumSuccess: 1}
	steps := []sweepStep{
		{Rate: 100, Trials: []paceResult{successfulTrial(100), successfulTrial(100), successfulTrial(100)}},
		{Rate: 200, Trials: []paceResult{successfulTrial(200), successfulTrial(200), successfulTrial(200)}},
	}
	result, err := classifySweep(criteria, steps)
	if err != nil || !result.LowerBound || result.HighestPassing != 200 || result.FirstFailing != 0 {
		t.Fatalf("all passing sweep: %+v, %v", result, err)
	}
	steps[1].Trials[2].Incomplete = true
	result, err = classifySweep(criteria, steps)
	if err != nil || result.LowerBound || result.HighestPassing != 100 || result.FirstFailing != 200 {
		t.Fatalf("failing sweep: %+v, %v", result, err)
	}
	steps[1].Rate = 100
	if _, err := classifySweep(criteria, steps); err == nil {
		t.Fatal("duplicate sweep rate accepted")
	}
}
