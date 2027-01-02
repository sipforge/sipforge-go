package performance_test

import (
	"testing"
	"time"
)

func TestResourceMetrics(t *testing.T) {
	clock := time.Now()
	counts := map[string]int64{"frames": 2}
	sample := collectResources("idle", clock, false, counts)
	counts["frames"]++
	if sample.Counts["frames"] != 2 || sample.ElapsedNS < 0 || sample.Goroutines < 1 || sample.AllocationBytes == 0 {
		t.Fatalf("invalid sample %+v", sample)
	}
	start := resourceSample{
		ElapsedNS: 1, Allocations: 100, AllocationBytes: 2000,
		Process:      processUsage{CPUTimeNS: new(int64(100))},
		GCCPUSeconds: new(1.0),
	}
	end := resourceSample{
		ElapsedNS: 1 + int64(time.Second), Allocations: 120, AllocationBytes: 4000,
		Process:      processUsage{CPUTimeNS: new(int64(150))},
		GCCPUSeconds: new(1.5),
	}
	cost, err := calculateResourceCost(start, end, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	if *cost.CPUTimePerSuccessNS != 10 || *cost.AllocationBytesPerAttempt != 200 ||
		*cost.AllocationsPerAttempt != 2 || *cost.GCCPUSecondsDelta != 0.5 || cost.WallSeconds != 1 {
		t.Fatalf("unexpected cost %+v", cost)
	}
	// Warm-up completions can contribute to the steady window. Keep
	// attempts and completions denominators independent.
	if _, err := calculateResourceCost(start, end, 0, 1); err != nil {
		t.Fatal(err)
	}
	end.Process.CPUTimeNS = nil
	end.GCCPUSeconds = nil
	cost, err = calculateResourceCost(start, end, 0, 0)
	if err != nil || cost.CPUTimePerSuccessNS != nil || cost.AllocationBytesPerAttempt != nil || cost.GCCPUSecondsDelta != nil {
		t.Fatalf("unavailable observations %+v, %v", cost, err)
	}
	if _, err := calculateResourceCost(end, start, 1, 1); err == nil {
		t.Fatal("accepted reversed samples")
	}
}

func TestPopulationEstimate(t *testing.T) {
	idle := resourceSample{ForcedGC: true, LiveHeap: 1000, Counts: map[string]int64{"frames": 0, "connections": 1}}
	loaded := resourceSample{ForcedGC: true, LiveHeap: 2000, Counts: map[string]int64{"frames": 10, "connections": 1}}
	cost, err := estimatePopulationCost("frames", idle, loaded)
	if err != nil || cost.Composite || cost.PopulationDelta != 10 || cost.LiveHeapBytesPerUnit != 100 {
		t.Fatalf("cost %+v, %v", cost, err)
	}
	loaded.Counts["connections"]++
	cost, err = estimatePopulationCost("frames", idle, loaded)
	if err != nil || !cost.Composite {
		t.Fatalf("expected composite estimate %+v, %v", cost, err)
	}
	loaded.ForcedGC = false
	if _, err := estimatePopulationCost("frames", idle, loaded); err == nil {
		t.Fatal("accepted incompatible GC boundary")
	}
	if _, err := estimatePopulationCost("dialogs", idle, loaded); err == nil {
		t.Fatal("accepted missing population")
	}
}
