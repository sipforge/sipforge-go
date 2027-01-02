package performance_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const measurementReportVersion = 2
const maxTrialOutput = 16 << 20

type trialSummary struct {
	Generators            []generatorSummary `json:"generators,omitempty"`
	AggregatePace         *paceResult        `json:"aggregate_pace,omitempty"`
	Valid                 bool               `json:"valid"`
	Diagnostic            bool               `json:"diagnostic"`
	Scheduled             int                `json:"scheduled"`
	Attempted             int                `json:"attempted"`
	Missed                int                `json:"missed"`
	Outcomes              outcomeCounts      `json:"outcomes"`
	PeerCapacityFailures  int64              `json:"peer_capacity_failures"`
	LocalCapacityFailures int64              `json:"local_capacity_failures"`
	SuccessEndToEndP99NS  *int64             `json:"success_end_to_end_p99_ns,omitempty"`
	SuccessThroughput     *float64           `json:"successful_completions_per_second,omitempty"`
	UnsuccessfulFraction  *float64           `json:"unsuccessful_fraction,omitempty"`
	ServerMetrics         runMetrics         `json:"server_metrics"`
	ClientMetrics         runMetrics         `json:"client_metrics"`
	ServerCost            *resourceCost      `json:"server_cost,omitempty"`
	ClientCost            *resourceCost      `json:"client_cost,omitempty"`
	Incomplete            bool               `json:"incomplete"`
	Problems              []string           `json:"problems,omitempty"`
}

func observedCapacityFailures(trial trialResult) (target, peer int64) {
	server := trial.Server.Counts["capacity_failures"]
	client := trial.Client.Counts["capacity_failures"]
	if trial.Plan.Role == "client" {
		return client, server
	}
	return server, client
}

func duplicateCompletions(trial trialResult) bool {
	return trial.Server.Counts["duplicate_completions"] != 0 || trial.Client.Counts["duplicate_completions"] != 0
}

func summarizeTrial(trial trialResult) trialSummary {
	s := trialSummary{Diagnostic: trial.Plan.Profile}
	if trial.Plan.Generators != 0 {
		s.Generators = summarizeGenerators(trial)
		merged, err := parallelTrialEvidence(trial)
		trial.Client = merged
		if err != nil {
			s.Incomplete = true
			s.Problems = append(s.Problems, err.Error())
		}
	}
	s.LocalCapacityFailures, s.PeerCapacityFailures = observedCapacityFailures(trial)
	measured, peer := s.LocalCapacityFailures, s.PeerCapacityFailures
	if duplicateCompletions(trial) {
		s.Problems = append(s.Problems, "duplicate workload completions")
	}
	if peer != 0 {
		s.Problems = append(s.Problems, "peer capacity failures observed")
	}
	if measured != 0 {
		s.Problems = append(s.Problems, "measured role capacity failures observed")
	}
	if trial.Error != "" || trial.Server.Error != "" || trial.Client.Error != "" {
		s.Problems = append(s.Problems, "run or worker failed")
	}
	var pace paceResult
	if err := json.Unmarshal(trial.Client.Report, &pace); err != nil {
		s.Problems = append(s.Problems, "missing or invalid client outcome data")
	} else {
		cohort := pace.Cohort
		s.Scheduled, s.Attempted, s.Missed, s.Outcomes = cohort.Scheduled, cohort.Attempted, cohort.Missed, cohort.Outcomes
		s.Incomplete = s.Incomplete || pace.Incomplete || pace.OutstandingDrain > 0 || trial.Server.RecoveryIncomplete || trial.Client.RecoveryIncomplete
		if trial.Plan.Generators != 0 {
			if pace.GeneratorHeadroomProblem != "" {
				s.Problems = append(s.Problems, pace.GeneratorHeadroomProblem)
			}
			stripBuckets(&pace)
			s.AggregatePace = &pace
		}
		if s.Incomplete {
			s.Problems = append(s.Problems, "drain incomplete")
		}
		if cohort.AccountingErrors != 0 || cohort.Scheduled != cohort.Missed+cohort.Attempted ||
			cohort.Attempted != cohort.Outcomes.Success+cohort.Outcomes.Rejected+cohort.Outcomes.Failed+cohort.Outcomes.TimedOut+cohort.Outcomes.Canceled+cohort.Outcomes.Unresolved {
			s.Problems = append(s.Problems, "accounting mismatch")
		}
		if cohort.Scheduled > 0 && cohort.Outcomes.Success >= 0 && cohort.Outcomes.Success <= cohort.Scheduled {
			s.UnsuccessfulFraction = new(float64(cohort.Scheduled-cohort.Outcomes.Success) / float64(cohort.Scheduled))
		}
		if trial.Plan.Duration > 0 {
			s.SuccessThroughput = new(float64(pace.Window.Success) / trial.Plan.Duration.Seconds())
		}
		latency := cohort.Latency[outcomeSuccess].EndToEnd
		if latency.Samples > 0 && latency.Overflow == 0 {
			s.SuccessEndToEndP99NS = new(latency.P99.Nanoseconds())
		}
		for _, role := range []struct {
			name    string
			raw     json.RawMessage
			metrics *runMetrics
			cost    **resourceCost
		}{
			{"server", trial.Server.Metrics, &s.ServerMetrics, &s.ServerCost},
			{"client", trial.Client.Metrics, &s.ClientMetrics, &s.ClientCost},
		} {
			// Explicit generator metrics belong to individual processes.
			if trial.Plan.Generators != 0 && role.name == "client" {
				continue
			}
			value, err := decodeMetrics(role.raw)
			if err != nil {
				s.Problems = append(s.Problems, role.name+" metrics unavailable")
				continue
			}
			*role.metrics = value
			start, hasStart := value.phase("steady")
			end, hasEnd := value.phase("drain")
			if !hasStart || !hasEnd {
				s.Problems = append(s.Problems, role.name+" steady metrics interval unavailable")
				continue
			}
			// Denominators describe the steady measurement window, where
			// completions can belong to the preceding warm-up cohort. The
			// allocation denominator is the steady arrival attempt count.
			// Process CPU per completion is an aggregate cost observation.
			cost, err := calculateResourceCost(start, end, cohort.Attempted, pace.Window.Success)
			if err != nil {
				s.Problems = append(s.Problems, role.name+" steady resource interval invalid")
				continue
			}
			*role.cost = &cost
		}
	}
	s.Valid = len(s.Problems) == 0
	return s
}

func reportBuildLine(out *bytes.Buffer, name string, build buildIdentity) {
	// Build metadata may include shell arguments or local source paths.
	// Use a hash to identify the exact binary and restrict this human-facing
	// summary to revision and the toolchain identifier.
	dirty := "unavailable"
	if build.ModifiedKnown {
		dirty = fmt.Sprintf("%t", build.Modified)
	}
	fmt.Fprintf(out, "- %s SHA-256 `%s`, revision `%s`, toolchain `%s`, dirty %s\n",
		name, safeReportToken(build.SHA256), safeReportToken(build.Revision), safeReportToken(build.GoVersion), dirty)
}

// Restrict source-controlled metadata shown in summaries to identifiers.
// Build hashes, Go versions and revisions use this limited alphabet.
func safeReportToken(value string) string {
	if len(value) == 0 {
		return "unavailable"
	}
	if len(value) > 160 {
		return "omitted"
	}
	for _, c := range value {
		allowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-+_", c)
		if !allowed {
			return "omitted"
		}
	}
	return value
}

func displayMetric[T ~int64 | ~uint64 | ~float64](value *T) string {
	if value == nil {
		return "unavailable"
	}
	return fmt.Sprintf("%v", *value)
}

func markdownTrial(trial trialResult) []byte {
	summary := summarizeTrial(trial)
	if trial.Plan.Generators != 0 {
		trial.Client, _ = parallelTrialEvidence(trial)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "# SIP load trial\n\nReport version %d.\n\n", measurementReportVersion)
	if summary.Diagnostic {
		fmt.Fprintln(&out, "Diagnostic run. Timings are excluded from baseline comparisons.")
	} else {
		fmt.Fprintln(&out, "Unprofiled run.")
	}
	if !summary.Valid {
		fmt.Fprintln(&out, "\nThe trial has incomplete or invalid evidence.")
		for _, problem := range summary.Problems {
			fmt.Fprintf(&out, "- %s\n", problem)
		}
	}
	p := trial.Plan
	fmt.Fprintf(&out, "\n## Workload\n\n- Role %s, transport %s, scenario %s, mode %s\n- Rate %d/s, in-flight bound %d, target GOMAXPROCS %d, endpoints %d\n- Warm-up %s, steady %s, drain limit %s, hold %s, scheduling tolerance %s\n- Payload %d bytes, increased capacity %t, drop final %t\n- Host %s/%s with %d logical CPUs\n",
		safeReportToken(p.Role), safeReportToken(p.Transport), safeReportToken(p.Scenario), safeReportToken(p.Mode),
		p.Rate, p.InFlight, p.CPU, p.Endpoints, p.Warmup, p.Duration, p.Drain, p.Hold, p.Tolerance,
		p.Payload, p.HighCapacity, p.DropFinal, safeReportToken(trial.GoOS), safeReportToken(trial.GoArch), trial.HostCPU)
	if p.Generators != 0 {
		fmt.Fprintf(&out, "- Independent generators %d, GOMAXPROCS per generator %d, planned batch interval %s; shared start %d ns\n", p.Generators, p.GeneratorCPU, p.BatchInterval, trial.StartUnixNS)
	}
	reportBuildLine(&out, "Controller", trial.Controller)
	reportBuildLine(&out, "Target", trial.TargetBuild)
	reportBuildLine(&out, "Peer", trial.PeerBuild)
	fmt.Fprintf(&out, "- Driver hash `%s`, target driver `%s`, peer driver `%s`\n", safeReportToken(trial.DriverHash), safeReportToken(trial.TargetDriverHash), safeReportToken(trial.PeerDriverHash))
	if p.Generators == 0 {
		fmt.Fprintf(&out, "- Server initialization %s, client initialization and acquisition %s\n", trial.Server.SetupDuration, trial.Client.SetupDuration)
	} else {
		fmt.Fprintf(&out, "- Server initialization %s\n", trial.Server.SetupDuration)
	}
	workers := []struct {
		name   string
		result workerResult
	}{{"Server", trial.Server}}
	if p.Generators == 0 {
		workers = append(workers, struct {
			name   string
			result workerResult
		}{"Client", trial.Client})
	} else {
		for _, g := range trial.Generators {
			workers = append(workers, struct {
				name   string
				result workerResult
			}{fmt.Sprintf("Generator %d", g.Index), g.Result})
		}
	}
	for _, worker := range workers {
		fmt.Fprintf(&out, "\n- %s effective GOMAXPROCS %d\n", worker.name, worker.result.CPU)
		if worker.result.Settings.ExpectedDefaults {
			fmt.Fprintln(&out, "  - Default endpoint limits requested. Numeric effective limits are not exposed by the public API.")
		}
		for i, limits := range worker.result.Settings.Limits {
			if data, err := json.Marshal(limits); err == nil {
				fmt.Fprintf(&out, "  - Endpoint %d configured limits `%s`\n", i+1, data)
			}
		}
		for i, timers := range worker.result.Settings.Timers {
			fmt.Fprintf(&out, "  - Endpoint %d effective timers T1=%s T2=%s T4=%s TD=%s\n", i+1, timers.T1, timers.T2, timers.T4, timers.TD)
		}
		recovery := worker.result.Recovery
		age := "unavailable"
		if recovery.LastActivityAge != nil {
			age = recovery.LastActivityAge.String()
		}
		fmt.Fprintf(&out, "  - Recovery cutoff captured %t, observed outstanding %t, inferred retention %t, age since activity %s, required quiet %s\n", worker.result.CutoffCaptured, recovery.ObservedOutstanding, recovery.InferredRetention, age, recovery.RequiredQuiet)
	}

	fmt.Fprintf(&out, "\n## Outcomes\n\n| Scheduled | Missed | Attempted | Success | Rejected | Failed | Timed out | Canceled | Unresolved |\n|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n| %d | %d | %d | %d | %d | %d | %d | %d | %d |\n",
		summary.Scheduled, summary.Missed, summary.Attempted, summary.Outcomes.Success, summary.Outcomes.Rejected, summary.Outcomes.Failed, summary.Outcomes.TimedOut, summary.Outcomes.Canceled, summary.Outcomes.Unresolved)
	fmt.Fprintf(&out, "\n- Steady completions/s %s\n- Eventual unsuccessful fraction %s\n- Successful cohort p99 scheduled-to-result latency (ns) %s\n- Observed measured-role capacity failures %d\n- Observed peer capacity failures %d\n",
		displayMetric(summary.SuccessThroughput), displayMetric(summary.UnsuccessfulFraction), displayMetric(summary.SuccessEndToEndP99NS), summary.LocalCapacityFailures, summary.PeerCapacityFailures)
	var pace paceResult
	if json.Unmarshal(trial.Client.Report, &pace) == nil {
		if p.Generators != 0 {
			fmt.Fprintf(&out, "\n- Sum of individual outstanding peaks (upper bound) %d\n", pace.PeakOutstandingUpperBound)
		}
		fmt.Fprintln(&out, "\n| Outcome | Timing | Samples | p50 (ns) | p95 (ns) | p99 (ns) | Overflow |")
		fmt.Fprintln(&out, "|---|---|---:|---:|---:|---:|---:|")
		for _, kind := range slices.Sorted(maps.Keys(pace.Cohort.Latency)) {
			distribution := pace.Cohort.Latency[kind]
			for _, row := range []struct {
				name string
				h    latencySummary
			}{
				{"scheduled-to-attempt", distribution.Scheduling},
				{"attempt-to-result", distribution.Exchange},
				{"scheduled-to-result", distribution.EndToEnd},
			} {
				fmt.Fprintf(&out, "| %s | %s | %d | %d | %d | %d | %d |\n", safeReportToken(string(kind)), row.name, row.h.Samples, row.h.P50.Nanoseconds(), row.h.P95.Nanoseconds(), row.h.P99.Nanoseconds(), row.h.Overflow)
			}
		}
	}
	type resources struct {
		name   string
		m      runMetrics
		c      *resourceCost
		counts map[string]int64
	}
	roles := []resources{{"Server", summary.ServerMetrics, summary.ServerCost, trial.Server.Counts}}
	if p.Generators == 0 {
		roles = append(roles, resources{"Client", summary.ClientMetrics, summary.ClientCost, trial.Client.Counts})
	} else {
		fmt.Fprintln(&out, "\n## Independent generator outcomes\n\nCPU fraction is the steady process CPU delta divided by its actual sample interval and GOMAXPROCS. Composite client resource and peak statistics are omitted.")
		fmt.Fprintln(&out, "\n| Generator | Endpoint | In-flight | CPU fraction | Setup time | Scheduled | Attempted | Missed | Success | Rejected | Failed | Timed out | Canceled | Unresolved | p99 (ns) |\n|---:|---:|---:|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
		for _, g := range summary.Generators {
			if g.Pace == nil {
				fmt.Fprintf(&out, "| %d | %d | %d | %s | %s | unavailable | unavailable | unavailable | unavailable | unavailable | unavailable | unavailable | unavailable | unavailable | unavailable |\n", g.Index, g.Endpoint, g.InFlight, displayMetric(g.CPUFraction), g.SetupDuration)
			} else {
				c := g.Pace.Cohort
				h := c.Latency[outcomeSuccess].EndToEnd
				var p99 *int64
				if h.Samples > 0 && h.Overflow == 0 {
					p99 = new(h.P99.Nanoseconds())
				}
				fmt.Fprintf(&out, "| %d | %d | %d | %s | %s | %d | %d | %d | %d | %d | %d | %d | %d | %d | %s |\n", g.Index, g.Endpoint, g.InFlight, displayMetric(g.CPUFraction), g.SetupDuration, c.Scheduled, c.Attempted, c.Missed, c.Outcomes.Success, c.Outcomes.Rejected, c.Outcomes.Failed, c.Outcomes.TimedOut, c.Outcomes.Canceled, c.Outcomes.Unresolved, displayMetric(p99))
			}
			roles = append(roles, resources{fmt.Sprintf("Generator %d", g.Index), g.Metrics, g.Cost, g.Counts})
		}
		for _, g := range summary.Generators {
			for _, problem := range g.Problems {
				fmt.Fprintf(&out, "\n- Generator %d %s\n", g.Index, problem)
			}
			if g.Pace != nil {
				fmt.Fprintf(&out, "\n- Generator %d warm-up planned %d, missed %d; observed peak %d, outstanding at steady start/end/cutoff %d/%d/%d\n", g.Index, g.Pace.Warmup.Scheduled, g.Pace.Warmup.Missed, g.Pace.PeakOutstanding, g.Pace.OutstandingStart, g.Pace.OutstandingEnd, g.Pace.OutstandingDrain)
				fmt.Fprintln(&out, "\n| Outcome | Timing | Samples | p50 (ns) | p95 (ns) | p99 (ns) | Overflow |\n|---|---|---:|---:|---:|---:|---:|")
				for _, kind := range slices.Sorted(maps.Keys(g.Pace.Cohort.Latency)) {
					h := g.Pace.Cohort.Latency[kind]
					for _, row := range []struct {
						name string
						h    latencySummary
					}{{"scheduled-to-attempt", h.Scheduling}, {"attempt-to-result", h.Exchange}, {"scheduled-to-result", h.EndToEnd}} {
						fmt.Fprintf(&out, "| %s | %s | %d | %d | %d | %d | %d |\n", safeReportToken(string(kind)), row.name, row.h.Samples, row.h.P50.Nanoseconds(), row.h.P95.Nanoseconds(), row.h.P99.Nanoseconds(), row.h.Overflow)
					}
				}
			}
		}
	}
	for _, role := range roles {
		fmt.Fprintf(&out, "\n## %s resources\n\n| Phase | Wall elapsed (ns) | Heap allocated (B) | Live heap after last GC (B) | Total allocations (objects) | Total allocated (B) | Goroutines | GC count | GC pause total (ns) | CPU total (ns) | RSS (B) | Peak RSS (B) |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n", role.name)
		for _, sample := range role.m.Samples {
			fmt.Fprintf(&out, "| %s | %d | %d | %d | %d | %d | %d | %d | %d | %s | %s | %s |\n",
				safeReportToken(sample.Phase), sample.ElapsedNS, sample.HeapAllocated, sample.LiveHeap, sample.Allocations,
				sample.AllocationBytes, sample.Goroutines, sample.GCCount, sample.GCPauseNS,
				displayMetric(sample.Process.CPUTimeNS), displayMetric(sample.Process.Resident), displayMetric(sample.Process.PeakResident))
		}
		if role.c != nil {
			fmt.Fprintf(&out, "\n- Process CPU per steady completion (ns) %s\n- Allocations per steady attempt %s\n- Allocation bytes per steady attempt %s\n- Estimated GC CPU seconds in steady interval %s\n",
				displayMetric(role.c.CPUTimePerSuccessNS), displayMetric(role.c.AllocationsPerAttempt), displayMetric(role.c.AllocationBytesPerAttempt), displayMetric(role.c.GCCPUSecondsDelta))
		}
		fmt.Fprintln(&out, "\nObserved counters by phase.")
		for _, sample := range role.m.Samples {
			fmt.Fprintf(&out, "- %s", safeReportToken(sample.Phase))
			for _, name := range slices.Sorted(maps.Keys(sample.Counts)) {
				fmt.Fprintf(&out, " %s=%d", safeReportToken(name), sample.Counts[name])
			}
			fmt.Fprintln(&out)
		}
		for _, name := range slices.Sorted(maps.Keys(role.counts)) {
			fmt.Fprintf(&out, "- Final observed %s %d\n", safeReportToken(name), role.counts[name])
		}
		for _, p := range role.m.Profiles {
			if p.Error != "" {
				fmt.Fprintf(&out, "- Profile %s at %s failed\n", safeReportToken(p.Kind), safeReportToken(p.Phase))
			} else {
				fmt.Fprintf(&out, "- Profile %s at %s captured in `%s/%s` (%d bytes)\n", safeReportToken(p.Kind), safeReportToken(p.Phase), strings.ToLower(role.name), safeReportToken(p.File), p.Bytes)
			}
		}
	}
	return out.Bytes()
}

func writeTrialReport(path string, trial trialResult) error {
	data := markdownTrial(trial)
	if len(data) > 1<<20 {
		return errors.New("Markdown report exceeds output bound")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

type measurementSpread struct {
	Runs             int `json:"runs"`
	Min, Median, Max float64
}

func summarizeSpread(values []float64) (measurementSpread, error) {
	if len(values) < 1 {
		return measurementSpread{}, errors.New("missing values")
	}
	for _, value := range values {
		if !validMetricValue(value) || value < 0 {
			return measurementSpread{}, errors.New("invalid measurement")
		}
	}
	ordered := slices.Clone(values)
	slices.Sort(ordered)
	median := ordered[len(ordered)/2]
	if len(ordered)%2 == 0 {
		median = ordered[len(ordered)/2-1]/2 + median/2
	}
	return measurementSpread{Runs: len(ordered), Min: ordered[0], Median: median, Max: ordered[len(ordered)-1]}, nil
}

type trialComparison struct {
	Base, Candidate             measurementSpread
	BaseBuilds, CandidateBuilds []string
	ThroughputChangePercent     *float64 `json:"throughput_change_percent,omitempty"`
	Differences                 []string `json:"incompatible_differences,omitempty"`
	ExcludedDiagnostics         int      `json:"excluded_diagnostic_runs"`
}

func planDifferences(a, b runPlan) []string {
	var differences []string
	for _, field := range []struct {
		name  string
		equal bool
	}{
		{"role", a.Role == b.Role}, {"transport", a.Transport == b.Transport},
		{"scenario", a.Scenario == b.Scenario}, {"mode", a.Mode == b.Mode},
		{"rate", a.Rate == b.Rate}, {"in-flight limit", a.InFlight == b.InFlight},
		{"CPU", a.CPU == b.CPU}, {"endpoint count", a.Endpoints == b.Endpoints},
		{"generator count", a.Generators == b.Generators}, {"generator CPU", a.GeneratorCPU == b.GeneratorCPU}, {"planned batch interval", a.BatchInterval == b.BatchInterval},
		{"payload", a.Payload == b.Payload}, {"warm-up", a.Warmup == b.Warmup},
		{"duration", a.Duration == b.Duration}, {"drain limit", a.Drain == b.Drain},
		{"hold", a.Hold == b.Hold}, {"scheduling tolerance", a.Tolerance == b.Tolerance},
		{"capacity", a.HighCapacity == b.HighCapacity}, {"profile", a.Profile == b.Profile},
		{"loss injection", a.DropFinal == b.DropFinal}, {"output bound", a.MaxOutput == b.MaxOutput},
	} {
		if !field.equal {
			differences = append(differences, "plan "+field.name)
		}
	}
	return differences
}

func trialDifferences(a, b trialResult, withinRevision bool) []string {
	result := planDifferences(a.Plan, b.Plan)
	compareClients := true
	if a.Plan.Generators != 0 || b.Plan.Generators != 0 {
		var ae, be error
		a.Client, ae = parallelTrialEvidence(a)
		b.Client, be = parallelTrialEvidence(b)
		compareClients = ae == nil && be == nil
	}
	if a.PeerBuild.SHA256 == "" || a.PeerBuild.SHA256 != b.PeerBuild.SHA256 {
		result = append(result, "peer build")
	}
	if a.Controller.SHA256 == "" || a.Controller.SHA256 != b.Controller.SHA256 {
		result = append(result, "controller build")
	}
	if a.DriverHash == "" || a.DriverHash != b.DriverHash ||
		a.TargetDriverHash == "" || a.TargetDriverHash != b.TargetDriverHash ||
		a.PeerDriverHash == "" || a.PeerDriverHash != b.PeerDriverHash {
		result = append(result, "workload driver")
	}
	if a.TargetBuild.GoVersion != b.TargetBuild.GoVersion || !maps.Equal(a.TargetBuild.Settings, b.TargetBuild.Settings) {
		result = append(result, "target toolchain or build settings")
	}
	if withinRevision && (a.TargetBuild.SHA256 == "" || a.TargetBuild.SHA256 != b.TargetBuild.SHA256) {
		result = append(result, "target build within repetition set")
	}
	for _, role := range []struct {
		name string
		a, b workerResult
	}{
		{"server", a.Server, b.Server}, {"client", a.Client, b.Client},
	} {
		if role.name == "client" && !compareClients {
			continue
		}
		as, bs := role.a.Settings, role.b.Settings
		if role.a.CPU <= 0 || role.a.CPU != role.b.CPU {
			result = append(result, role.name+" effective CPU")
		}
		if len(as.Limits) == 0 || len(bs.Limits) == 0 || len(as.Limits) != len(as.Timers) || len(bs.Limits) != len(bs.Timers) {
			result = append(result, role.name+" missing effective settings")
		} else {
			if as.ExpectedDefaults != bs.ExpectedDefaults || !slices.Equal(as.Limits, bs.Limits) {
				result = append(result, role.name+" configured endpoint limits")
			}
			if !slices.Equal(as.Timers, bs.Timers) {
				result = append(result, role.name+" effective timers")
			}
			measured := a.Plan.Role == role.name
			if measured && (as.ExpectedDefaults || bs.ExpectedDefaults) && a.TargetBuild.SHA256 != b.TargetBuild.SHA256 {
				result = append(result, role.name+" effective default limits unknown across target revisions")
			}
		}
	}
	if a.GoOS != b.GoOS || a.GoArch != b.GoArch || a.HostCPU != b.HostCPU {
		result = append(result, "host environment")
	}
	return result
}

// Compare identities using the serialized start instant and build hashes.
// time.Time can contain monotonic metadata locally, so canonicalize it.
type trialIdentity struct {
	Started                                                    string
	Target, Peer, Controller, Driver, TargetDriver, PeerDriver string
}

func markTrial(seen map[trialIdentity]struct{}, trial trialResult) string {
	id := trialIdentity{
		Started: trial.Started.UTC().Format(time.RFC3339Nano),
		Target:  trial.TargetBuild.SHA256, Peer: trial.PeerBuild.SHA256, Controller: trial.Controller.SHA256,
		Driver: trial.DriverHash, TargetDriver: trial.TargetDriverHash, PeerDriver: trial.PeerDriverHash,
	}
	if trial.Started.IsZero() || id.Target == "" || id.Peer == "" || id.Controller == "" || id.Driver == "" || id.TargetDriver == "" || id.PeerDriver == "" {
		return "missing trial identity"
	}
	if _, duplicate := seen[id]; duplicate {
		return "duplicate trial observation"
	}
	seen[id] = struct{}{}
	return ""
}

// Compare revision groups with the same controller, peer and driver. Profiled
// samples never enter the spread. A changed input is reported by field name.
func compareTrials(base, candidate []trialResult) trialComparison {
	var compare trialComparison
	var anchors [2]*trialResult
	seen := make(map[trialIdentity]struct{})
	for i, trials := range [][]trialResult{base, candidate} {
		var values []float64
		builds := make(map[string]struct{})
		for _, trial := range trials {
			builds[fmt.Sprintf("target %s, peer %s, driver %s", trial.TargetBuild.SHA256, trial.PeerBuild.SHA256, trial.DriverHash)] = struct{}{}
			if problem := markTrial(seen, trial); problem != "" {
				compare.Differences = append(compare.Differences, problem)
				continue
			}
			if trial.Plan.Profile {
				compare.ExcludedDiagnostics++
				continue
			}
			if anchors[i] == nil {
				anchors[i] = &trial
			} else {
				compare.Differences = append(compare.Differences, trialDifferences(*anchors[i], trial, true)...)
			}
			summary := summarizeTrial(trial)
			if !summary.Valid || summary.SuccessThroughput == nil || summary.Missed > 0 || summary.Scheduled == 0 {
				compare.Differences = append(compare.Differences, "incomplete or invalid baseline repetition")
				continue
			}
			values = append(values, *summary.SuccessThroughput)
		}
		spread, err := summarizeSpread(values)
		if len(values) < 3 || err != nil {
			compare.Differences = append(compare.Differences, "insufficient unprofiled repetitions")
		}
		if i == 0 {
			compare.Base = spread
			compare.BaseBuilds = slices.Sorted(maps.Keys(builds))
		} else {
			compare.Candidate = spread
			compare.CandidateBuilds = slices.Sorted(maps.Keys(builds))
		}
	}
	if anchors[0] != nil && anchors[1] != nil {
		compare.Differences = append(compare.Differences, trialDifferences(*anchors[0], *anchors[1], false)...)
	}
	slices.Sort(compare.Differences)
	compare.Differences = slices.Compact(compare.Differences)
	if len(compare.Differences) == 0 && compare.Base.Median > 0 {
		compare.ThroughputChangePercent = new(100 * (compare.Candidate.Median/compare.Base.Median - 1))
	}
	return compare
}

func markdownComparison(compare trialComparison) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# SIP load revision comparison\n\n| Group | Runs | Minimum/s | Median/s | Maximum/s |\n|---|---:|---:|---:|---:|\n| Base | %d | %.3f | %.3f | %.3f |\n| Candidate | %d | %.3f | %.3f | %.3f |\n",
		compare.Base.Runs, compare.Base.Min, compare.Base.Median, compare.Base.Max,
		compare.Candidate.Runs, compare.Candidate.Min, compare.Candidate.Median, compare.Candidate.Max)
	fmt.Fprintf(&out, "\nDiagnostic runs excluded %d.\n", compare.ExcludedDiagnostics)
	for _, build := range compare.BaseBuilds {
		fmt.Fprintf(&out, "\n- Base build %s\n", build)
	}
	for _, build := range compare.CandidateBuilds {
		fmt.Fprintf(&out, "\n- Candidate build %s\n", build)
	}
	if compare.ThroughputChangePercent != nil {
		fmt.Fprintf(&out, "\nMedian throughput change %.2f%%.\n", *compare.ThroughputChangePercent)
	}
	for _, difference := range compare.Differences {
		fmt.Fprintf(&out, "\n- Incompatible or insufficient evidence (%s)\n", difference)
	}
	return out.String()
}

var (
	compareBase      = flag.String("perf-compare-base", "", "baseline result.json paths separated by the OS path-list separator")
	compareCandidate = flag.String("perf-compare-candidate", "", "candidate result.json paths separated by the OS path-list separator")
)

func readTrialResults(paths string) ([]trialResult, error) {
	names := filepath.SplitList(paths)
	if len(names) == 0 || len(names) > 64 {
		return nil, errors.New("comparison requires between 1 and 64 paths per group")
	}
	results := make([]trialResult, 0, len(names))
	seen := make(map[trialIdentity]struct{})
	for _, name := range names {
		file, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() || stat.Size() > maxTrialOutput {
			_ = file.Close()
			return nil, errors.New("invalid or oversized trial file")
		}
		var envelope struct {
			Version int
			Trial   trialResult
		}
		decoder := json.NewDecoder(io.LimitReader(file, maxTrialOutput))
		err = decoder.Decode(&envelope)
		if err == nil {
			var extra any
			if extraErr := decoder.Decode(&extra); !errors.Is(extraErr, io.EOF) {
				err = errors.New("expected exactly one trial")
			}
		}
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		legacy := envelope.Version == 1 && envelope.Trial.Plan.Generators == 0 && envelope.Trial.Plan.GeneratorCPU == 0 && envelope.Trial.Plan.BatchInterval == 0 && len(envelope.Trial.Generators) == 0 && envelope.Trial.StartUnixNS == 0
		if envelope.Version != measurementReportVersion && !legacy {
			return nil, errors.New("unsupported trial schema version")
		}
		if envelope.Trial.Plan.Generators == 0 && (len(envelope.Trial.Generators) > 0 || envelope.Trial.StartUnixNS != 0 || envelope.Trial.Plan.GeneratorCPU != 0 || envelope.Trial.Plan.BatchInterval != 0) {
			return nil, errors.New("unexpected parallel evidence in legacy plan")
		}
		if problem := markTrial(seen, envelope.Trial); problem != "" {
			return nil, errors.New(problem)
		}
		results = append(results, envelope.Trial)
	}
	return results, nil
}

func TestPerformanceCompare(t *testing.T) {
	if *compareBase == "" && *compareCandidate == "" {
		t.Skip("explicit revision comparison required")
	}
	base, err := readTrialResults(*compareBase)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := readTrialResults(*compareCandidate)
	if err != nil {
		t.Fatal(err)
	}
	result := compareTrials(base, candidate)
	directory, err := privateRunDirectory("")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(struct {
		Version    int
		Comparison trialComparison
	}{measurementReportVersion, result}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "comparison.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "comparison.md"), []byte(markdownComparison(result)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("comparison artifacts: %s", directory)
}

// Keep the common sweep configuration self-contained without carrying local
// executable paths or output directories. Offered rates vary by step.
type sweepTopology struct {
	Role          string        `json:"role"`
	Transport     string        `json:"transport"`
	Scenario      string        `json:"scenario"`
	Mode          string        `json:"mode"`
	CPU           int           `json:"target_cpu"`
	Endpoints     int           `json:"endpoints"`
	Generators    int           `json:"generators"`
	GeneratorCPU  int           `json:"generator_cpu"`
	InFlight      int           `json:"in_flight"`
	Payload       int           `json:"payload_bytes"`
	Warmup        time.Duration `json:"warmup_ns"`
	Duration      time.Duration `json:"duration_ns"`
	Drain         time.Duration `json:"drain_ns"`
	Hold          time.Duration `json:"hold_ns"`
	Tolerance     time.Duration `json:"tolerance_ns"`
	BatchInterval time.Duration `json:"batch_interval_ns"`
	HighCapacity  bool          `json:"high_capacity"`
	DropFinal     bool          `json:"drop_final"`
	MaxOutput     int64         `json:"max_output_bytes"`
}

func commonSweepPlan(p runPlan) sweepTopology {
	return sweepTopology{
		Role: p.Role, Transport: p.Transport, Scenario: p.Scenario, Mode: p.Mode,
		CPU: p.CPU, Endpoints: p.Endpoints, Generators: p.Generators, GeneratorCPU: p.GeneratorCPU,
		InFlight: p.InFlight, Payload: p.Payload, Warmup: p.Warmup, Duration: p.Duration, Drain: p.Drain,
		Hold: p.Hold, Tolerance: p.Tolerance, BatchInterval: p.BatchInterval, HighCapacity: p.HighCapacity,
		DropFinal: p.DropFinal, MaxOutput: p.MaxOutput,
	}
}

type capacitySweepReport struct {
	Plan                *sweepTopology   `json:"plan,omitempty"`
	Criteria            capacityCriteria `json:"criteria"`
	Rates               []int            `json:"rates"`
	Assessment          *sweepAssessment `json:"assessment,omitempty"`
	Differences         []string         `json:"incompatible_differences,omitempty"`
	ExcludedDiagnostics int              `json:"excluded_diagnostic_runs"`
}

func summarizeSweep(trials []trialResult, criteria capacityCriteria) capacitySweepReport {
	report := capacitySweepReport{Criteria: criteria}
	var anchor *trialResult
	byRate := make(map[int][]paceResult)
	seen := make(map[trialIdentity]struct{})
	for _, trial := range trials {
		if problem := markTrial(seen, trial); problem != "" {
			report.Differences = append(report.Differences, problem)
			continue
		}
		if trial.Plan.Profile {
			report.ExcludedDiagnostics++
			continue
		}
		if anchor == nil {
			anchor = &trial
		} else {
			differences := trialDifferences(*anchor, trial, true)
			for _, difference := range differences {
				if difference != "plan rate" {
					report.Differences = append(report.Differences, difference)
				}
			}
		}
		var pace paceResult
		if trial.Plan.Generators != 0 {
			merged, err := parallelTrialEvidence(trial)
			trial.Client = merged
			if err != nil || trial.Error != "" {
				reason := "parallel trial failed"
				if err != nil {
					reason = err.Error()
				}
				pace = paceResult{Rate: trial.Plan.Rate, Mode: trial.Plan.Mode, Duration: trial.Plan.Duration, BatchInterval: trial.Plan.BatchInterval, GeneratorEvidenceProblem: reason}
				byRate[trial.Plan.Rate] = append(byRate[trial.Plan.Rate], pace)
				continue
			}
		}
		if err := json.Unmarshal(trial.Client.Report, &pace); err != nil || pace.Rate != trial.Plan.Rate || pace.Mode != trial.Plan.Mode || pace.Duration != trial.Plan.Duration || trial.Error != "" || trial.Server.Error != "" || trial.Client.Error != "" {
			report.Differences = append(report.Differences, "invalid worker evidence")
			continue
		}
		if duplicateCompletions(trial) {
			report.Differences = append(report.Differences, "duplicate workload completions")
			continue
		}
		if trial.Server.RecoveryIncomplete || trial.Client.RecoveryIncomplete {
			pace.Incomplete = true
		}
		pace.CapacityFailures, pace.PeerCapacityFailures = observedCapacityFailures(trial)
		byRate[trial.Plan.Rate] = append(byRate[trial.Plan.Rate], pace)
	}
	report.Rates = slices.Sorted(maps.Keys(byRate))
	slices.Sort(report.Differences)
	report.Differences = slices.Compact(report.Differences)
	if !criteria.valid() {
		report.Differences = append(report.Differences, "missing or invalid capacity criteria")
	}
	if len(report.Rates) == 0 {
		report.Differences = append(report.Differences, "no unprofiled workload evidence")
	}
	if len(report.Differences) > 0 {
		return report
	}
	var steps []sweepStep
	for _, rate := range report.Rates {
		steps = append(steps, sweepStep{Rate: rate, Trials: byRate[rate]})
	}
	assessment, err := classifySweep(criteria, steps)
	if err != nil {
		report.Differences = append(report.Differences, "invalid sweep rate order")
		return report
	}
	report.Assessment = &assessment
	if anchor != nil {
		report.Plan = new(commonSweepPlan(anchor.Plan))
	}
	return report
}

func markdownSweep(report capacitySweepReport) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# SIP capacity sweep\n\n- Maximum unsuccessful fraction %g\n- Maximum successful end-to-end p99 %s\n- Minimum success samples %d\n- Maximum backlog growth %d\n- Diagnostic runs excluded %d\n",
		report.Criteria.MaxUnsuccessfulFraction, report.Criteria.MaxP99, report.Criteria.MinimumSuccess, report.Criteria.MaxBacklogGrowth, report.ExcludedDiagnostics)
	if p := report.Plan; p != nil {
		fmt.Fprintf(&out, "\n## Common configured workload\n\n- Role %s, transport %s, scenario %s, mode %s\n- Target GOMAXPROCS %d, endpoints %d, in-flight bound %d\n- Explicit generators %d, GOMAXPROCS per generator %d, planned batch interval %s\n- Warm-up %s, steady %s, drain limit %s, hold %s, scheduling tolerance %s\n- Payload %d bytes, increased capacity %t, drop final %t, output bound %d bytes\n", safeReportToken(p.Role), safeReportToken(p.Transport), safeReportToken(p.Scenario), safeReportToken(p.Mode), p.CPU, p.Endpoints, p.InFlight, p.Generators, p.GeneratorCPU, p.BatchInterval, p.Warmup, p.Duration, p.Drain, p.Hold, p.Tolerance, p.Payload, p.HighCapacity, p.DropFinal, p.MaxOutput)
	}
	for _, difference := range report.Differences {
		fmt.Fprintf(&out, "- Incompatible or insufficient evidence (%s)\n", difference)
	}
	if a := report.Assessment; a != nil {
		fmt.Fprintln(&out, "\n| Offered flows/s | Repetitions | Classification | Reason |")
		fmt.Fprintln(&out, "|---:|---:|---|---|")
		for i, step := range a.Steps {
			fmt.Fprintf(&out, "| %d | %d | %s | %s |\n", report.Rates[i], step.Trials, step.Status, step.Reason)
		}
		fmt.Fprintf(&out, "\nHighest consecutive passing rate %d/s. Highest repeatably passing rate %d/s. First failing rate %d/s (zero means no failing step observed).\n", a.HighestPassing, a.HighestRepeatablyPassing, a.FirstFailing)
		if a.LowerBound {
			fmt.Fprintln(&out, "No valid failing step was observed. The highest repeatably passing rate is a lower bound.")
		}
	}
	return out.String()
}

var (
	sweepResults          = flag.String("perf-sweep-results", "", "result.json paths separated by the OS path-list separator")
	sweepMaxUnsuccessful  = flag.Float64("perf-sweep-max-unsuccessful", -1, "maximum unsuccessful fraction in [0,1]")
	sweepMaxP99           = flag.Duration("perf-sweep-max-p99", 0, "maximum scheduled-to-success p99")
	sweepMinSuccess       = flag.Int("perf-sweep-min-success", 0, "minimum successful samples per repetition")
	sweepMaxBacklogGrowth = flag.Int("perf-sweep-max-backlog-growth", -1, "maximum outstanding flow increase during the steady window")
)

func TestPerformanceSweep(t *testing.T) {
	if *sweepResults == "" {
		t.Skip("explicit capacity sweep results required")
	}
	criteria := capacityCriteria{
		MaxUnsuccessfulFraction: *sweepMaxUnsuccessful,
		MaxP99:                  *sweepMaxP99,
		MinimumSuccess:          *sweepMinSuccess,
		MaxBacklogGrowth:        *sweepMaxBacklogGrowth,
	}
	if !criteria.valid() {
		t.Fatal("explicit valid sweep criteria required")
	}
	trials, err := readTrialResults(*sweepResults)
	if err != nil {
		t.Fatal(err)
	}
	report := summarizeSweep(trials, criteria)
	dir, err := privateRunDirectory("")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(struct {
		Version int
		Sweep   capacitySweepReport
	}{measurementReportVersion, report}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sweep.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sweep.md"), []byte(markdownSweep(report)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("sweep artifacts: %s", dir)
}
