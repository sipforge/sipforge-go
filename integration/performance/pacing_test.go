package performance_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
)

const (
	maxPaceRate     = 1_000_000
	maxPaceInflight = 100_000
	maxPaceArrivals = 100_000_000
)

type paceConfig struct {
	Rate          int                `json:"rate"`
	Warmup        time.Duration      `json:"warmup_ns"`
	Duration      time.Duration      `json:"duration_ns"`
	Drain         time.Duration      `json:"drain_ns"`
	Tolerance     time.Duration      `json:"tolerance_ns"`
	InFlight      int                `json:"in_flight"`
	Mode          string             `json:"mode"`
	Diagnostic    bool               `json:"diagnostic"`
	Fault         bool               `json:"fault"`
	Phase         func(string) error `json:"-"`
	ShardIndex    int                `json:"-"`
	ShardCount    int                `json:"-"`
	StartAt       time.Time          `json:"-"`
	BatchInterval time.Duration      `json:"-"`
	waitArrival   func(context.Context, time.Time) error
}

func normalizePaceConfig(cfg paceConfig) (paceConfig, error) {
	if cfg.Rate <= 0 || cfg.Rate > maxPaceRate ||
		cfg.InFlight <= 0 || cfg.InFlight > maxPaceInflight ||
		cfg.Duration <= 0 || cfg.Duration > histogramMax ||
		cfg.Warmup < 0 || cfg.Warmup > histogramMax ||
		cfg.Drain < 0 || cfg.Drain > histogramMax ||
		cfg.Tolerance < 0 || cfg.Tolerance > time.Second {
		return paceConfig{}, fmt.Errorf("invalid pacing limits")
	}
	if cfg.Warmup+cfg.Duration+cfg.Drain > histogramMax {
		return paceConfig{}, fmt.Errorf("pacing duration exceeds %v", histogramMax)
	}
	switch cfg.ShardCount {
	case 0:
		if cfg.ShardIndex != 0 || !cfg.StartAt.IsZero() || cfg.BatchInterval != 0 {
			return paceConfig{}, errors.New("legacy pace must use its local start")
		}
	case 1, 2, 4, 8:
		if cfg.ShardIndex < 0 || cfg.ShardIndex >= cfg.ShardCount || cfg.StartAt.IsZero() || cfg.Mode == "burst" {
			return paceConfig{}, errors.New("invalid paced shard or shared start")
		}
	default:
		return paceConfig{}, errors.New("invalid pacing shard count")
	}
	if !validBatchInterval(cfg.BatchInterval, cfg.Duration) {
		return paceConfig{}, errors.New("invalid paced batch interval")
	}
	if phaseSlots(cfg.Warmup, cfg.Rate)+phaseSlots(cfg.Duration, cfg.Rate) > maxPaceArrivals {
		return paceConfig{}, fmt.Errorf("pacing arrival budget exceeds %d", maxPaceArrivals)
	}
	if cfg.Tolerance == 0 {
		cfg.Tolerance = 2 * time.Millisecond
	}
	if cfg.Mode == "" {
		cfg.Mode = "steady"
	}
	switch cfg.Mode {
	case "steady", "step", "stepped", "soak", "burst":
		return cfg, nil
	default:
		return paceConfig{}, fmt.Errorf("unknown pacing mode")
	}
}

// phaseSlots includes arrivals at the phase origin and excludes its end.
// Split the arithmetic into seconds and fractional seconds to avoid
// overflowing a duration when multiplying by requests per second.
func phaseSlots(duration time.Duration, rate int) int64 {
	whole, remainder := duration/time.Second, duration%time.Second
	return int64(whole)*int64(rate) +
		(int64(remainder)*int64(rate)+int64(time.Second)-1)/int64(time.Second)
}

// shardSlotCount partitions the original arrival sequence without rounding
// each generator's rate or phase duration independently.
func shardSlotCount(total, index, count int) int {
	count = max(1, count)
	if total <= index {
		return 0
	}
	return 1 + (total-1-index)/count
}

func pacedSlotOffset(index, rate, shard, count int, phaseDuration, batch time.Duration) time.Duration {
	offset := slotOffset(index, rate)
	if batch != 0 {
		group := offset / batch * batch
		return staggeredBatchStart(group, phaseDuration, batch, shard, count)
	}
	return offset
}

// Spread independent processes across each planned batch interval. Scale the
// offset in the last partial interval so every assigned batch starts within
// the phase, including plans with fractional arrival counts.
func staggeredBatchStart(group, duration, batch time.Duration, shard, count int) time.Duration {
	width := min(batch, duration-group)
	return group + width*time.Duration(shard)/time.Duration(count)
}

func slotOffset(index, rate int) time.Duration {
	return time.Duration(index/rate)*time.Second +
		time.Duration(index%rate)*time.Second/time.Duration(rate)
}

// latestSlot finds the last slot with a rounded-down nanosecond offset no
// later than elapsed. For valid inputs the fractional product cannot
// overflow int64.
func latestSlot(elapsed time.Duration, rate int) int {
	whole, remainder := elapsed/time.Second, elapsed%time.Second
	return int(int64(whole)*int64(rate) +
		((int64(remainder)+1)*int64(rate)-1)/int64(time.Second))
}

func waitUntil(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	wait := time.Until(deadline)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

// High-rate arrivals need sub-millisecond timing on hosts whose timer wake
// latency is larger than an arrival interval. Use ordinary timers for long
// waits and yield near each deadline. This cost belongs to the driver and
// appears in the measured client's profile. Controlled-clock tests inject
// timer waits so the simulated clock can advance while all tasks are blocked.
const arrivalYieldWindow = 2 * time.Millisecond
const arrivalYieldRate = 500
const sharedLoadedLead = 10 * time.Millisecond

func waitArrivalDeadline(ctx context.Context, deadline time.Time) error {
	if err := waitUntil(ctx, deadline.Add(-arrivalYieldWindow)); err != nil {
		return err
	}
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		runtime.Gosched()
	}
	return ctx.Err()
}

// Parallel generators share the host with the measured server. Yielding on
// every clock read can consume scheduler CPU on additional threads. Poll the
// deadline in short bounded batches and yield between them so a peer can
// spend its remaining parallelism on the admitted SIP flows.
func waitShardedArrivalDeadline(ctx context.Context, deadline time.Time) error {
	return waitShardedDeadline(ctx, deadline, arrivalYieldWindow)
}

func waitShardedDeadline(ctx context.Context, deadline time.Time, lead time.Duration) error {
	if err := waitUntil(ctx, deadline.Add(-lead)); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		for range 64 {
			if !time.Now().Before(deadline) {
				return ctx.Err()
			}
		}
		runtime.Gosched()
	}
}

type pacedDriver struct {
	cfg    paceConfig
	ledger *arrivalLedger
	flow   func(context.Context, int) outcome
	slots  chan struct{}
	wg     sync.WaitGroup
}

func (d *pacedDriver) runPhase(ctx context.Context, phase arrivalPhase, start, end time.Time, count, idBase int, burst bool) error {
	stride := max(1, d.cfg.ShardCount)
	shard := d.cfg.ShardIndex
	batch := d.cfg.BatchInterval
	phaseDuration := end.Sub(start)
	for index := 0; index < count; index++ {
		due := start
		if !burst {
			due = start.Add(pacedSlotOffset(index*stride+shard, d.cfg.Rate, shard, stride, phaseDuration, batch))
		}
		if err := d.cfg.waitArrival(ctx, due); err != nil {
			d.ledger.miss(phase, missCanceled, count-index)
			return err
		}
		now := time.Now()
		if !now.Before(end) {
			d.ledger.miss(phase, missLate, count-index)
			break
		}
		if !burst {
			// Skip earlier due slots in one operation. This prevents a delayed
			// generator from releasing a backlog as a catch-up burst.
			latest := min(count-1, (latestSlot(now.Sub(start), d.cfg.Rate)-shard)/stride)
			if batch != 0 {
				// Miss every slot assigned to an earlier batch. Within the
				// current shard batch all its slots are offered together.
				elapsed := now.Sub(start)
				batchOrigin := elapsed / batch * batch
				if batchOrigin > 0 && elapsed < staggeredBatchStart(batchOrigin, phaseDuration, batch, shard, stride) {
					batchOrigin -= batch
				}
				first := int(phaseSlots(batchOrigin, d.cfg.Rate))
				latest = (first + stride - 1 - shard) / stride
				if latest >= count {
					d.ledger.miss(phase, missLate, count-index)
					break
				}
			}
			if latest > index {
				d.ledger.miss(phase, missLate, latest-index)
				index = latest
				due = start.Add(pacedSlotOffset(index*stride+shard, d.cfg.Rate, shard, stride, phaseDuration, batch))
				if due.After(now) {
					// A sparse schedule can have no slots in the current batch.
					// Return to the ordinary deadline wait for the next arrival.
					index--
					continue
				}
			}
			if now.Sub(due) > d.cfg.Tolerance {
				d.ledger.miss(phase, missLate, 1)
				continue
			}
		}

		select {
		case d.slots <- struct{}{}:
			id := idBase + index*stride + shard
			nextDue := end
			if batch != 0 {
				group := slotOffset(index*stride+shard, d.cfg.Rate) / batch * batch
				if nextGroup := group + batch; nextGroup < phaseDuration {
					nextDue = start.Add(staggeredBatchStart(nextGroup, phaseDuration, batch, shard, stride))
				}
			} else if !burst && index+1 < count {
				nextDue = start.Add(slotOffset((index+1)*stride+shard, d.cfg.Rate))
			}
			d.wg.Go(func() {
				defer func() { <-d.slots }()
				if ctx.Err() != nil {
					d.ledger.miss(phase, missCanceled, 1)
					return
				}
				attempted := time.Now()
				if !attempted.Before(nextDue) || (!burst && attempted.Sub(due) > d.cfg.Tolerance) {
					d.ledger.miss(phase, missLate, 1)
					return
				}
				a := d.ledger.begin(phase, due, attempted)
				value := d.flow(ctx, id)
				d.ledger.complete(a, time.Now(), value)
			})
		default:
			d.ledger.miss(phase, missInFlight, 1)
		}
	}
	if d.cfg.ShardCount != 0 && count != 0 {
		return d.cfg.waitArrival(ctx, end)
	}
	return waitUntil(ctx, end)
}

func (d *pacedDriver) phase(name string) error {
	if d.cfg.Phase == nil {
		return nil
	}
	return d.cfg.Phase(name)
}

// runSteadyPhase takes one midpoint observation concurrently with the
// arrival loop. Waiting for the observation before draining keeps callbacks
// serialized with the boundary samples. Diagnostic captures may still
// perturb the measured process, so those runs remain separately identified.
func (d *pacedDriver) runSteadyPhase(ctx context.Context, start, end time.Time, count, idBase int) error {
	if d.cfg.Phase == nil {
		return d.runPhase(ctx, phaseSteady, start, end, count, idBase, d.cfg.Mode == "burst")
	}

	observationCtx, stopObservation := context.WithCancel(ctx)
	defer stopObservation()
	observed := make(chan error, 1)
	go func() {
		if err := waitUntil(observationCtx, start.Add(end.Sub(start)/2)); err != nil {
			// A canceled run already reports interruption through the
			// arrival loop.
			observed <- nil
			return
		}
		if !time.Now().Before(end) {
			observed <- fmt.Errorf("active resource observation missed the steady window")
			return
		}
		observed <- d.phase("active")
	}()

	err := d.runPhase(ctx, phaseSteady, start, end, count, idBase, d.cfg.Mode == "burst")
	if err != nil {
		stopObservation()
	}
	return errors.Join(err, <-observed)
}

// runPaced runs a bounded set of concurrent synchronous flow functions. Each
// flow must honor cancellation and return one terminal outcome. The caller
// owns the separate process timeout for a worker or peer that cannot join.
// Warmup and steady arrival cohorts retain their own terminal observations,
// even for replies delivered during a subsequent window.
//
// Stepped sweeps call this function once per independent step. Burst mode
// offers all steady arrivals together. Normal steady and soak modes use the
// same independent fixed-rate schedule.
func runPaced(ctx context.Context, cfg paceConfig, flow func(context.Context, int) outcome) (paceResult, error) {
	cfg, err := normalizePaceConfig(cfg)
	if err != nil {
		return paceResult{}, err
	}
	if flow == nil {
		return paceResult{}, fmt.Errorf("missing paced flow")
	}

	policy := "timer"
	if cfg.waitArrival == nil {
		cfg.waitArrival = waitUntil
		if cfg.BatchInterval != 0 {
			lead := min(750*time.Microsecond, cfg.BatchInterval/2)
			cfg.waitArrival = func(ctx context.Context, deadline time.Time) error {
				return waitShardedDeadline(ctx, deadline, lead)
			}
			policy = fmt.Sprintf("timer and bounded clock-poll batches with scheduler yields within %s", lead)
		} else if cfg.Rate >= arrivalYieldRate*max(1, cfg.ShardCount) {
			cfg.waitArrival = waitArrivalDeadline
			policy = "timer and scheduler yield within 2ms at >=500 arrivals/s"
			if cfg.ShardCount != 0 {
				cfg.waitArrival = waitShardedArrivalDeadline
				policy = "timer and bounded clock-poll batches with scheduler yields within 2ms at >=500 arrivals/s per generator"
			}
		}
	} else {
		policy = "injected wait"
	}

	if cfg.ShardCount != 0 {
		policy += "; interleaved shared-start shards"
	}
	if cfg.BatchInterval != 0 {
		policy += fmt.Sprintf("; staggered planned batches every %s", cfg.BatchInterval)
	}
	warmupSlots := int(phaseSlots(cfg.Warmup, cfg.Rate))
	steadySlots := int(phaseSlots(cfg.Duration, cfg.Rate))
	warmupCount := shardSlotCount(warmupSlots, cfg.ShardIndex, cfg.ShardCount)
	steadyCount := shardSlotCount(steadySlots, cfg.ShardIndex, cfg.ShardCount)
	// Establish the clock origin after idle observations. Without warmup,
	// the loaded hook is also an idle boundary and can be taken beforehand.
	if cfg.Phase != nil {
		err = cfg.Phase("warmup")
		if err == nil && cfg.Warmup == 0 {
			// With a shared origin, capture the pre-load sample shortly before
			// the first arrival rather than including the entire startup lead.
			if cfg.ShardCount != 0 {
				err = waitUntil(ctx, cfg.StartAt.Add(-sharedLoadedLead))
			}
			if err == nil {
				err = cfg.Phase("loaded")
			}
		}
	}
	start := time.Now()
	if cfg.ShardCount != 0 {
		start = cfg.StartAt
	}
	steadyStart := start.Add(cfg.Warmup)
	steadyEnd := steadyStart.Add(cfg.Duration)
	drainEnd := steadyEnd.Add(cfg.Drain)

	d := pacedDriver{
		cfg:    cfg,
		ledger: newArrivalLedger(steadyStart, steadyEnd, drainEnd, warmupCount, steadyCount),
		flow:   flow, slots: make(chan struct{}, cfg.InFlight),
	}
	flowCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if err == nil && (cfg.Warmup != 0 || cfg.ShardCount == 0) {
		err = d.runPhase(flowCtx, phaseWarmup, start, steadyStart, warmupCount, 0, false)
	} else if err != nil {
		d.ledger.miss(phaseWarmup, missCanceled, warmupCount)
	}
	if err == nil && cfg.Warmup > 0 {
		err = d.phase("loaded")
	}
	if err == nil {
		err = d.runSteadyPhase(flowCtx, steadyStart, steadyEnd, steadyCount, warmupSlots)
	} else {
		d.ledger.miss(phaseSteady, missCanceled, steadyCount)
	}

	if err == nil {
		err = d.phase("draining")
	}
	if err == nil {
		err = waitUntil(flowCtx, drainEnd)
	}

	// Freeze the measurement cutoff before cancellation. Joining workers
	// may finish additional flows, but post-deadline results remain unresolved
	// for this measurement.
	d.ledger.cutoff(time.Now())
	if err == nil {
		err = d.phase("cutoff")
	}
	cancel()
	d.wg.Wait()
	result := d.ledger.snapshot(cfg, err != nil)
	result.PacingPolicy = policy
	if err == nil {
		err = d.phase("drained")
		if err != nil {
			result.Incomplete = true
		}
	}
	if !result.Warmup.reconciled() || !result.Cohort.reconciled() {
		result.Incomplete = true
	}
	return result, err
}
