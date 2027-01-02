package performance_test

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"runtime"
	"runtime/metrics"
	"time"
)

type processUsage struct {
	CPUTimeNS    *int64  `json:"cpu_time_ns,omitempty"`
	Resident     *uint64 `json:"resident_bytes,omitempty"`
	PeakResident *uint64 `json:"peak_resident_bytes,omitempty"`
}

type resourceSample struct {
	Phase           string           `json:"phase"`
	ElapsedNS       int64            `json:"elapsed_ns"`
	ForcedGC        bool             `json:"forced_gc"`
	Process         processUsage     `json:"process"`
	HeapAllocated   uint64           `json:"heap_allocated_bytes"`
	LiveHeap        uint64           `json:"live_heap_bytes_after_last_gc"`
	HeapObjects     uint64           `json:"heap_objects"`
	AllocationBytes uint64           `json:"allocation_bytes_total"`
	Allocations     uint64           `json:"allocation_objects_total"`
	Goroutines      int              `json:"goroutines"`
	GCCount         uint32           `json:"gc_count_total"`
	GCPauseNS       uint64           `json:"gc_pause_ns_total"`
	GCCPUSeconds    *float64         `json:"estimated_gc_cpu_seconds_total,omitempty"`
	Counts          map[string]int64 `json:"observed_counts,omitempty"`
}

func collectResources(phase string, start time.Time, forceGC bool, counts map[string]int64) resourceSample {
	if forceGC {
		runtime.GC()
	}
	p := sampleProcessUsage()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s := resourceSample{
		Phase: phase, ElapsedNS: time.Since(start).Nanoseconds(), ForcedGC: forceGC,
		Process: p, HeapAllocated: mem.HeapAlloc, HeapObjects: mem.HeapObjects,
		AllocationBytes: mem.TotalAlloc, Allocations: mem.Mallocs,
		Goroutines: runtime.NumGoroutine(), GCCount: mem.NumGC, GCPauseNS: mem.PauseTotalNs,
		Counts: maps.Clone(counts),
	}
	metricsSamples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}, {Name: "/cpu/classes/gc/total:cpu-seconds"}}
	metrics.Read(metricsSamples)
	if metricsSamples[0].Value.Kind() == metrics.KindUint64 {
		s.LiveHeap = metricsSamples[0].Value.Uint64()
	}
	if metricsSamples[1].Value.Kind() == metrics.KindFloat64 {
		s.GCCPUSeconds = new(metricsSamples[1].Value.Float64())
	}
	return s
}

type resourceCost struct {
	CPUTimePerSuccessNS       *float64 `json:"cpu_time_per_success_ns,omitempty"`
	AllocationBytesPerAttempt *float64 `json:"allocation_bytes_per_attempt,omitempty"`
	AllocationsPerAttempt     *float64 `json:"allocations_per_attempt,omitempty"`
	GCCPUSecondsDelta         *float64 `json:"estimated_gc_cpu_seconds_delta,omitempty"`
	WallSeconds               float64  `json:"wall_seconds"`
}

// Only monotonic deltas within a matched process/phase are comparable.
// An unavailable observation or an empty denominator is represented by nil.
func calculateResourceCost(start, end resourceSample, attempts, successes int) (resourceCost, error) {
	if end.ElapsedNS <= start.ElapsedNS || end.Allocations < start.Allocations || end.AllocationBytes < start.AllocationBytes ||
		attempts < 0 || successes < 0 {
		return resourceCost{}, errors.New("invalid resource interval or counts")
	}
	c := resourceCost{WallSeconds: float64(end.ElapsedNS-start.ElapsedNS) / float64(time.Second)}
	if attempts > 0 {
		c.AllocationsPerAttempt = new(float64(end.Allocations-start.Allocations) / float64(attempts))
		c.AllocationBytesPerAttempt = new(float64(end.AllocationBytes-start.AllocationBytes) / float64(attempts))
	}
	if successes > 0 && start.Process.CPUTimeNS != nil && end.Process.CPUTimeNS != nil && *end.Process.CPUTimeNS >= *start.Process.CPUTimeNS {
		c.CPUTimePerSuccessNS = new(float64(*end.Process.CPUTimeNS-*start.Process.CPUTimeNS) / float64(successes))
	}
	if start.GCCPUSeconds != nil && end.GCCPUSeconds != nil && *end.GCCPUSeconds >= *start.GCCPUSeconds {
		c.GCCPUSecondsDelta = new(*end.GCCPUSeconds - *start.GCCPUSeconds)
	}
	return c, nil
}

type populationCost struct {
	Resource             string  `json:"resource"`
	PopulationDelta      int64   `json:"population_delta"`
	LiveHeapBytesPerUnit float64 `json:"live_heap_bytes_per_unit"`
	Composite            bool    `json:"composite"`
}

// Estimate one incremental live heap cost across explicit, observed live
// populations. Each sample must follow a GC. Do not equate this quantity
// with allocations/op or the endpoint's managed memory budget.
func estimatePopulationCost(resource string, idle, loaded resourceSample) (populationCost, error) {
	before, beforeOK := idle.Counts[resource]
	after, afterOK := loaded.Counts[resource]
	if !beforeOK || !afterOK || before < 0 || after <= before || !idle.ForcedGC || !loaded.ForcedGC {
		return populationCost{}, errors.New("missing or incomparable population")
	}
	result := populationCost{
		Resource: resource, PopulationDelta: after - before,
		LiveHeapBytesPerUnit: (float64(loaded.LiveHeap) - float64(idle.LiveHeap)) / float64(after-before),
	}
	for name, count := range loaded.Counts {
		if name != resource && count != idle.Counts[name] {
			result.Composite = true
		}
	}
	for name, count := range idle.Counts {
		if name != resource && count != loaded.Counts[name] {
			result.Composite = true
		}
	}
	return result, nil
}

type runMetrics struct {
	Samples         []resourceSample  `json:"samples"`
	Profiles        []profileArtifact `json:"profiles,omitempty"`
	Captured        bool              `json:"diagnostic"`
	MutexFraction   int               `json:"mutex_sample_fraction,omitempty"`
	BlockRateNS     int               `json:"block_sample_rate_ns,omitempty"`
	MemoryRateBytes int               `json:"memory_sample_rate_bytes,omitempty"`
}

func decodeMetrics(raw json.RawMessage) (runMetrics, error) {
	var metrics runMetrics
	if len(raw) == 0 {
		return metrics, errors.New("missing metrics")
	}
	if err := json.Unmarshal(raw, &metrics); err != nil {
		return runMetrics{}, err
	}
	if len(metrics.Samples) == 0 {
		return runMetrics{}, errors.New("missing samples")
	}
	return metrics, nil
}

func (m runMetrics) phase(name string) (resourceSample, bool) {
	for _, sample := range m.Samples {
		if sample.Phase == name {
			return sample, true
		}
	}
	return resourceSample{}, false
}

func validMetricValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
