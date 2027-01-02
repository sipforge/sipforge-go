package performance_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPacingBoundsAndFractionalSlots(t *testing.T) {
	cfg := paceConfig{Rate: 3, Duration: time.Second, InFlight: 1}
	for _, test := range []struct {
		index int
		want  time.Duration
	}{
		{0, 0}, {1, 333333333 * time.Nanosecond}, {2, 666666666 * time.Nanosecond},
	} {
		offset := slotOffset(test.index, 3)
		if offset != test.want || latestSlot(offset, 3) != test.index {
			t.Fatalf("slot %d: offset=%v latest=%d", test.index, offset, latestSlot(offset, 3))
		}
	}
	for _, test := range []struct {
		duration time.Duration
		want     int64
	}{
		{0, 0}, {time.Second, 3}, {time.Nanosecond, 1},
		{333333333 * time.Nanosecond, 1}, {333333334 * time.Nanosecond, 2},
	} {
		if got := phaseSlots(test.duration, 3); got != test.want {
			t.Errorf("phaseSlots(%v, 3) = %d, want %d", test.duration, got, test.want)
		}
	}
	cases := []func(*paceConfig){
		func(c *paceConfig) { c.Rate = 0 },
		func(c *paceConfig) { c.Rate = maxPaceRate + 1 },
		func(c *paceConfig) { c.InFlight = 0 },
		func(c *paceConfig) { c.Duration = 0 },
		func(c *paceConfig) { c.Rate, c.Duration = maxPaceRate, time.Hour },
		func(c *paceConfig) { c.Mode = "unknown" },
	}
	for i, mutate := range cases {
		invalid := cfg
		mutate(&invalid)
		if _, err := normalizePaceConfig(invalid); err == nil {
			t.Errorf("invalid case %d accepted", i)
		}
	}
}

func TestPacingSkipsLateSlotsInsteadOfBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var ids []int
		var times []time.Time
		var loaded time.Time
		cfg := paceConfig{
			Rate: 10, Warmup: 100 * time.Millisecond, Duration: time.Second,
			Drain: 100 * time.Millisecond, Tolerance: 75 * time.Millisecond,
			InFlight: 2, Mode: "steady", waitArrival: waitUntil,
			Phase: func(phase string) error {
				if phase == "loaded" {
					loaded = time.Now()
					time.Sleep(350 * time.Millisecond)
				}
				return nil
			},
		}
		result, err := runPaced(t.Context(), cfg, func(_ context.Context, id int) outcome {
			mu.Lock()
			defer mu.Unlock()
			if id > 0 {
				ids = append(ids, id)
				times = append(times, time.Now())
			}
			return outcomeSuccess
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Cohort.MissedLate != 3 || result.Cohort.Outcomes.Success != 7 || !result.Cohort.reconciled() {
			t.Fatalf("late cohort = %+v", result.Cohort)
		}
		if want := []int{4, 5, 6, 7, 8, 9, 10}; !slices.Equal(ids, want) {
			t.Fatalf("launched IDs %v, want %v", ids, want)
		}
		for index, at := range times {
			want := loaded.Add(time.Duration(index+3) * 100 * time.Millisecond)
			if index == 0 {
				want = want.Add(50 * time.Millisecond)
			}
			if !at.Equal(want) {
				t.Errorf("arrival %d at %v, want %v", ids[index], at, want)
			}
		}
	})
}

func TestPacingIndependentArrivalAndBoundedInflight(t *testing.T) {
	for _, mode := range []string{"steady", "step", "soak"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := paceConfig{
					Rate: 10, Duration: time.Second, Drain: 500 * time.Millisecond,
					InFlight: 2, Mode: mode, waitArrival: waitUntil,
				}
				start := time.Now()
				var active, peak atomic.Int64
				result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
					count := active.Add(1)
					for {
						seen := peak.Load()
						if count <= seen || peak.CompareAndSwap(seen, count) {
							break
						}
					}
					defer active.Add(-1)
					if err := waitUntil(ctx, time.Now().Add(250*time.Millisecond)); err != nil {
						return outcomeCanceled
					}
					return outcomeSuccess
				})
				if err != nil {
					t.Fatal(err)
				}
				if !result.Cohort.reconciled() || result.Cohort.MissedInFlight != 3 ||
					result.Cohort.Outcomes.Success != 7 || result.PeakOutstanding != 2 || peak.Load() != 2 ||
					active.Load() != 0 || result.Incomplete {
					t.Fatalf("unexpected bounded run result: %+v", result)
				}
				if elapsed := time.Since(start); elapsed != cfg.Duration+cfg.Drain {
					t.Fatalf("drain finished at %v", elapsed)
				}
			})
		})
	}
}

func TestPacingBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := paceConfig{
			Rate: 10, Duration: time.Second, Drain: 100 * time.Millisecond,
			InFlight: 3, Mode: "burst", waitArrival: waitUntil,
		}
		start := time.Now()
		result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
			if !time.Now().Equal(start) {
				t.Error("burst slot did not launch at burst origin")
			}
			if err := waitUntil(ctx, time.Now().Add(100*time.Millisecond)); err != nil {
				return outcomeCanceled
			}
			return outcomeSuccess
		})
		if err != nil || !result.Cohort.reconciled() || result.Cohort.MissedInFlight != 7 ||
			result.Cohort.Outcomes.Success != 3 || result.PeakOutstanding != 3 {
			t.Fatalf("burst result = %+v, %v", result, err)
		}
	})
}

func TestPacingArrivalCohortAcrossPhaseBoundaries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := paceConfig{
			Rate: 10, Warmup: 100 * time.Millisecond, Duration: 100 * time.Millisecond,
			Drain: 300 * time.Millisecond, InFlight: 2, waitArrival: waitUntil,
		}
		result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
			if err := waitUntil(ctx, time.Now().Add(150*time.Millisecond)); err != nil {
				return outcomeCanceled
			}
			return outcomeSuccess
		})
		if err != nil || !result.Warmup.reconciled() || !result.Cohort.reconciled() ||
			result.Warmup.Outcomes.Success != 1 || result.Cohort.Outcomes.Success != 1 ||
			result.Window.Success != 1 || result.DrainWindow.Success != 1 ||
			result.OutstandingStart != 1 || result.OutstandingEnd != 1 ||
			result.OutstandingDrain != 0 || result.Incomplete {
			t.Fatalf("phase boundary result = %+v, %v", result, err)
		}
	})
}

func TestPacingDrainCutoffAndCancellation(t *testing.T) {
	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cfg := paceConfig{
				Rate: 1, Duration: time.Second, Drain: time.Second, InFlight: 1,
				waitArrival: waitUntil,
			}
			result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
				<-ctx.Done()
				return outcomeCanceled
			})
			if err != nil || !result.Cohort.reconciled() || !result.Incomplete ||
				result.Cohort.Outcomes.Unresolved != 1 || result.OutstandingDrain != 1 ||
				result.Cohort.Outcomes.Canceled != 0 {
				t.Fatalf("cutoff result = %+v, %v", result, err)
			}
		})
	})
	t.Run("cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cfg := paceConfig{
				Rate: 10, Duration: time.Second, Drain: time.Second, InFlight: 4,
				waitArrival: waitUntil,
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				time.Sleep(250 * time.Millisecond)
				cancel()
			}()
			result, err := runPaced(ctx, cfg, func(ctx context.Context, _ int) outcome {
				<-ctx.Done()
				return outcomeCanceled
			})
			if !errors.Is(err, context.Canceled) || !result.Cohort.reconciled() || !result.Incomplete ||
				result.Cohort.MissedCanceled != 7 || result.Cohort.Attempted != 3 ||
				result.Cohort.Outcomes.Canceled+result.Cohort.Outcomes.Unresolved != 3 {
				t.Fatalf("canceled result = %+v, %v", result, err)
			}
		})
	})
}

func TestPacingActiveObservationDoesNotStallArrivalSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var phases []string
		var active atomic.Int64
		var arrivalsMu sync.Mutex
		var arrivals []time.Time
		cfg := paceConfig{
			Rate: 4, Duration: time.Second, Drain: time.Second, InFlight: 4,
			waitArrival: waitUntil,
			Phase: func(phase string) error {
				phases = append(phases, phase)
				if phase == "active" {
					if time.Since(start) != 500*time.Millisecond || active.Load() == 0 {
						t.Errorf("active sample at %v with %d active flows", time.Since(start), active.Load())
					}
					// The measurement callback itself spans a scheduled
					// arrival at t=750 ms.
					time.Sleep(400 * time.Millisecond)
				}
				if phase == "cutoff" && time.Since(start) != 2*time.Second {
					t.Errorf("cutoff at %v", time.Since(start))
				}
				return nil
			},
		}
		result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
			active.Add(1)
			defer active.Add(-1)
			arrivalsMu.Lock()
			arrivals = append(arrivals, time.Now())
			arrivalsMu.Unlock()
			if err := waitUntil(ctx, time.Now().Add(650*time.Millisecond)); err != nil {
				return outcomeCanceled
			}
			return outcomeSuccess
		})
		wantPhases := []string{"warmup", "loaded", "active", "draining", "cutoff", "drained"}
		if !slices.Equal(phases, wantPhases) {
			t.Fatalf("phase sequence %v, want %v", phases, wantPhases)
		}
		if err != nil || !result.Cohort.reconciled() || result.Cohort.Outcomes.Success != 4 ||
			result.Cohort.Missed != 0 || result.Incomplete ||
			!result.HasTerminal || result.LatestTerminal != 1400*time.Millisecond ||
			result.Elapsed != 2*time.Second {
			t.Fatalf("midpoint observation result = %+v, %v", result, err)
		}
		for index, at := range arrivals {
			if want := start.Add(time.Duration(index) * 250 * time.Millisecond); !at.Equal(want) {
				t.Errorf("arrival %d at %v, want %v", index, at, want)
			}
		}
	})
}

func TestPacingCutoffPrecedesCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var canceled atomic.Bool
		var cutoff bool
		cfg := paceConfig{
			Rate: 1, Duration: time.Second, Drain: time.Second, InFlight: 1,
			waitArrival: waitUntil,
			Phase: func(phase string) error {
				if phase == "cutoff" {
					cutoff = true
					if canceled.Load() {
						t.Error("flow canceled before cutoff observation")
					}
				}
				return nil
			},
		}
		result, err := runPaced(t.Context(), cfg, func(ctx context.Context, _ int) outcome {
			<-ctx.Done()
			canceled.Store(true)
			return outcomeCanceled
		})
		if err != nil || !cutoff || !canceled.Load() || !result.Incomplete ||
			result.Cohort.Outcomes.Unresolved != 1 || result.HasTerminal {
			t.Fatalf("cutoff result = %+v, %v", result, err)
		}
	})
}
