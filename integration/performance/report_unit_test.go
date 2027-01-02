package performance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/transaction"
)

var trialSequence atomic.Int64

func sampleTrial(t *testing.T, successes int) trialResult {
	t.Helper()
	p := defaultPlan()
	p.Duration = time.Second
	p.HighCapacity = true
	m := runMetrics{Samples: []resourceSample{
		{Phase: "steady", ElapsedNS: 1},
		{Phase: "drain", ElapsedNS: 1 + int64(time.Second), Allocations: 20, AllocationBytes: 1000},
	}}
	metrics, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	pace := paceResult{Cohort: cohortResult{
		Scheduled: successes, Attempted: successes, Outcomes: outcomeCounts{Success: successes},
		Latency: map[outcome]outcomeLatency{
			outcomeSuccess: {EndToEnd: latencySummary{Samples: successes, P99: time.Millisecond}},
		},
	}, Window: outcomeCounts{Success: successes}}
	report, err := json.Marshal(pace)
	if err != nil {
		t.Fatal(err)
	}
	settings := workloadSettings{
		Limits: []sipforge.EndpointLimits{workloadLimits(p)},
		Timers: []sipforge.TransactionTimers{transaction.DefaultTimers()},
	}
	return trialResult{
		Started:    time.Unix(1700000000, trialSequence.Add(1)),
		Plan:       p,
		Controller: buildIdentity{SHA256: "controller"}, PeerBuild: buildIdentity{SHA256: "peer"},
		TargetBuild: buildIdentity{SHA256: "target", GoVersion: "go1.26.0"}, DriverHash: "driver", TargetDriverHash: "driver", PeerDriverHash: "driver",
		Server: workerResult{Metrics: metrics, Settings: settings, CPU: p.CPU, CutoffCaptured: true},
		Client: workerResult{Metrics: metrics, Report: report, Settings: settings, CPU: p.CPU, CutoffCaptured: true},
		GoOS:   "darwin", GoArch: "arm64", HostCPU: 4,
	}
}

func TestTrialReport(t *testing.T) {
	trial := sampleTrial(t, 10)
	summary := summarizeTrial(trial)
	if !summary.Valid || *summary.SuccessThroughput != 10 || *summary.SuccessEndToEndP99NS != int64(time.Millisecond) || *summary.ServerCost.AllocationsPerAttempt != 2 {
		t.Fatalf("unexpected summary %+v", summary)
	}
	trial.Error = "Authorization: Digest private-password"
	trial.Controller.Revision = "secret/path"
	trial.Plan.Output = "/secret/local/dir"
	rendered := string(markdownTrial(trial))
	for _, secret := range []string{"private-password", "secret/path", "/secret/local/dir"} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("report leaked %q", secret)
		}
	}
	if !strings.Contains(rendered, "incomplete or invalid") {
		t.Fatal("invalid run not marked")
	}
	trial.Client.Report = nil
	if summarizeTrial(trial).Valid {
		t.Fatal("accepted missing outcomes")
	}
}

func TestTrialComparison(t *testing.T) {
	base := []trialResult{sampleTrial(t, 8), sampleTrial(t, 10), sampleTrial(t, 12)}
	candidate := []trialResult{sampleTrial(t, 18), sampleTrial(t, 20), sampleTrial(t, 22), sampleTrial(t, 900)}
	for i := range candidate {
		candidate[i].TargetBuild.SHA256 = "new-target"
	}
	candidate[3].Plan.Profile = true
	c := compareTrials(base, candidate)
	if c.ThroughputChangePercent == nil || *c.ThroughputChangePercent != 100 || c.ExcludedDiagnostics != 1 || c.Base.Min != 8 || c.Base.Max != 12 || c.Candidate.Median != 20 {
		t.Fatalf("unexpected comparison %+v", c)
	}
	candidate[1].PeerBuild.SHA256 = "changed-peer"
	candidate[2].Plan.Payload = 400
	c = compareTrials(base, candidate)
	if c.ThroughputChangePercent != nil || !slices.Contains(c.Differences, "peer build") || !slices.Contains(c.Differences, "plan payload") {
		t.Fatalf("incompatible comparison %+v", c)
	}
	c = compareTrials(base, candidate[:1])
	if c.ThroughputChangePercent != nil || !slices.Contains(c.Differences, "insufficient unprofiled repetitions") {
		t.Fatalf("comparison with missing repetitions %+v", c)
	}
}

func TestReadTrialResultVersion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "trial.json")
	data, err := json.Marshal(struct {
		Version int
		Trial   trialResult
	}{measurementReportVersion, sampleTrial(t, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if results, err := readTrialResults(file); err != nil || len(results) != 1 {
		t.Fatalf("reading result %v %v", results, err)
	}
	if _, err := readTrialResults(file + string(os.PathListSeparator) + file); err == nil {
		t.Fatal("accepted repeated result file")
	}
	copied := filepath.Join(t.TempDir(), "copy.json")
	if err := os.WriteFile(copied, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTrialResults(file + string(os.PathListSeparator) + copied); err == nil {
		t.Fatal("accepted copied trial as new observation")
	}
	if err := os.WriteFile(file, []byte(`{"Version":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTrialResults(file); err == nil {
		t.Fatal("accepted unknown report version")
	}
}

func TestSweepReport(t *testing.T) {
	makeRate := func(rate int, fail bool) trialResult {
		trial := sampleTrial(t, rate)
		trial.Plan.Rate = rate
		var paced paceResult
		if err := json.Unmarshal(trial.Client.Report, &paced); err != nil {
			t.Fatal(err)
		}
		paced.Rate, paced.Mode, paced.Duration = rate, trial.Plan.Mode, trial.Plan.Duration
		trial.Client.Report, _ = json.Marshal(paced)
		if fail {
			trial.Server.Counts = map[string]int64{"capacity_failures": 1}
		}
		return trial
	}
	criteria := capacityCriteria{MaxUnsuccessfulFraction: 0.01, MaxP99: 10 * time.Millisecond, MinimumSuccess: 1, MaxBacklogGrowth: 0}
	runs := []trialResult{makeRate(10, false), makeRate(10, false), makeRate(10, false), makeRate(20, true), makeRate(20, true), makeRate(20, true)}
	report := summarizeSweep(runs, criteria)
	if report.Assessment == nil || report.Assessment.HighestPassing != 10 || report.Assessment.FirstFailing != 20 || report.Assessment.LowerBound {
		t.Fatalf("unexpected capacity sweep %+v", report)
	}
	for i := range runs[:3] {
		runs[i].Server.RecoveryIncomplete = true
	}
	report = summarizeSweep(runs[:3], criteria)
	if report.Assessment == nil || report.Assessment.FirstFailing != 10 || report.Assessment.HighestPassing != 0 {
		t.Fatalf("incomplete recovery passed %+v", report)
	}
	runs[1].Plan.Payload = 20
	report = summarizeSweep(runs[:3], criteria)
	if report.Assessment != nil || !slices.Contains(report.Differences, "plan payload") {
		t.Fatalf("incompatible workload passed %+v", report)
	}
}

func TestTrialIncompleteRecovery(t *testing.T) {
	result := sampleTrial(t, 5)
	result.Server.RecoveryIncomplete = true
	summary := summarizeTrial(result)
	if !summary.Incomplete || summary.Valid || !slices.Contains(summary.Problems, "drain incomplete") {
		t.Fatalf("unexpected recovery summary %+v", summary)
	}
}

func TestDuplicateTrialObservations(t *testing.T) {
	one := sampleTrial(t, 10)
	base := []trialResult{one, one, one}
	candidate := []trialResult{sampleTrial(t, 10), sampleTrial(t, 10), sampleTrial(t, 10)}
	c := compareTrials(base, candidate)
	if c.ThroughputChangePercent != nil || c.Base.Runs != 1 || !slices.Contains(c.Differences, "duplicate trial observation") {
		t.Fatalf("duplicate repetitions accepted %+v", c)
	}
	base = append([]trialResult{one}, sampleTrial(t, 10), sampleTrial(t, 10))
	c = compareTrials(base, append([]trialResult{one}, candidate[:2]...))
	if c.ThroughputChangePercent != nil || !slices.Contains(c.Differences, "duplicate trial observation") {
		t.Fatalf("trial reused across groups %+v", c)
	}
}

func TestEffectiveSettingsComparison(t *testing.T) {
	a, b := sampleTrial(t, 10), sampleTrial(t, 10)
	b.Server.Settings.Timers[0].T1++
	if d := trialDifferences(a, b, false); !slices.Contains(d, "server effective timers") {
		t.Fatalf("timer difference missing %v", d)
	}
	b = sampleTrial(t, 10)
	b.Server.Settings.Limits[0].PendingTimers++
	if d := trialDifferences(a, b, false); !slices.Contains(d, "server configured endpoint limits") {
		t.Fatalf("configured limit difference missing %v", d)
	}
	b = sampleTrial(t, 10)
	a.Server.Settings.ExpectedDefaults, b.Server.Settings.ExpectedDefaults = true, true
	a.Server.Settings.Limits[0], b.Server.Settings.Limits[0] = sipforge.EndpointLimits{}, sipforge.EndpointLimits{}
	if d := trialDifferences(a, b, false); len(d) != 0 {
		t.Fatalf("same revision default comparison rejected %v", d)
	}
	b.TargetBuild.SHA256 = "changed"
	if d := trialDifferences(a, b, false); !slices.Contains(d, "server effective default limits unknown across target revisions") {
		t.Fatalf("unsupported cross-revision default attribution %v", d)
	}
}

func TestDuplicateCompletionsInvalidateReport(t *testing.T) {
	trial := sampleTrial(t, 10)
	trial.Client.Counts = map[string]int64{"duplicate_completions": 1}
	if s := summarizeTrial(trial); s.Valid || !slices.Contains(s.Problems, "duplicate workload completions") {
		t.Fatalf("duplicate accepted %+v", s)
	}
	trials := []trialResult{trial, sampleTrial(t, 10), sampleTrial(t, 10)}
	for i := range trials {
		var p paceResult
		if err := json.Unmarshal(trials[i].Client.Report, &p); err != nil {
			t.Fatal(err)
		}
		p.Rate, p.Mode, p.Duration = trials[i].Plan.Rate, trials[i].Plan.Mode, trials[i].Plan.Duration
		trials[i].Client.Report, _ = json.Marshal(p)
	}
	criteria := capacityCriteria{MaxP99: time.Second, MinimumSuccess: 1}
	if s := summarizeSweep(trials, criteria); s.Assessment != nil || !slices.Contains(s.Differences, "duplicate workload completions") {
		t.Fatalf("duplicate accepted by sweep %+v", s)
	}
	trial = sampleTrial(t, 10)
	trial.Server.Counts = map[string]int64{"duplicate_completions": 1}
	if summarizeTrial(trial).Valid {
		t.Fatal("server duplicate accepted")
	}
}

func TestPeerCapacityEvidence(t *testing.T) {
	trials := []trialResult{sampleTrial(t, 10), sampleTrial(t, 10), sampleTrial(t, 10)}
	for i := range trials {
		var p paceResult
		if err := json.Unmarshal(trials[i].Client.Report, &p); err != nil {
			t.Fatal(err)
		}
		p.Rate, p.Mode, p.Duration = trials[i].Plan.Rate, trials[i].Plan.Mode, trials[i].Plan.Duration
		trials[i].Client.Report, _ = json.Marshal(p)
		trials[i].Client.Counts = map[string]int64{"capacity_failures": 1}
	}
	criteria := capacityCriteria{MaxP99: time.Second, MinimumSuccess: 1}
	s := summarizeTrial(trials[0])
	if s.Valid || s.LocalCapacityFailures != 0 || s.PeerCapacityFailures != 1 {
		t.Fatalf("peer failure attributed to target %+v", s)
	}
	report := summarizeSweep(trials, criteria)
	if report.Assessment == nil || report.Assessment.FirstFailing != 0 || report.Assessment.Steps[0].Status != stepInconclusive {
		t.Fatalf("peer refusal classified as target failing step %+v", report)
	}
}
