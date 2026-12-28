package dispatch_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

const (
	trialQueue  = 128
	trialOwners = 128
	trialBytes  = 256 << 10
	trialWait   = 2 * time.Second
)

type dispatchTrialShape struct {
	name                   string
	shards, workers, batch int
}

var dispatchTrialShapes = []dispatchTrialShape{
	{"A", 1, 1, 1},
	{"B-2x1", 1, 2, 1},
	{"B-4x1", 1, 4, 1},
	{"B-4x4", 1, 4, 4},
	{"C", 2, 2, 1},
}

type dispatchTrialEvent struct {
	charge   int
	due      time.Time
	queuedAt time.Time
	run      func(*sip.Scratch)
}

type dispatchTrialOwner struct {
	key    int
	events []dispatchTrialEvent
}

type dispatchTrialStats struct {
	attempted, rejected, completed   int
	peakDepth, peakOwners, peakBytes int
	queued, active, charged          int
	queueDelay, timerLag             []time.Duration
}

type dispatchTrialPool struct {
	mu        sync.Mutex
	readyCond *sync.Cond
	wg        sync.WaitGroup
	idle      chan struct{}
	stopping  chan struct{}
	closing   bool

	queueLimit, ownerLimit, byteLimit, batch int
	owners                                   map[int]*dispatchTrialOwner
	ready                                    []*dispatchTrialOwner
	recordSamples                            bool
	stats                                    dispatchTrialStats
}

type dispatchTrial struct {
	pools []*dispatchTrialPool
}

func newDispatchTrial(shape dispatchTrialShape, samples bool) (*dispatchTrial, error) {
	if shape.shards < 1 || trialQueue%shape.shards != 0 || shape.workers < 1 || shape.batch < 1 {
		return nil, fmt.Errorf("invalid dispatch trial shape %+v", shape)
	}
	d := &dispatchTrial{pools: make([]*dispatchTrialPool, shape.shards)}
	for i := range d.pools {
		p := &dispatchTrialPool{
			owners:        make(map[int]*dispatchTrialOwner),
			queueLimit:    trialQueue / shape.shards,
			ownerLimit:    trialOwners / shape.shards,
			byteLimit:     trialBytes / shape.shards,
			batch:         shape.batch,
			idle:          make(chan struct{}),
			stopping:      make(chan struct{}),
			recordSamples: samples,
		}
		close(p.idle)
		p.readyCond = sync.NewCond(&p.mu)
		if samples {
			p.stats.queueDelay = make([]time.Duration, 0, 4096/shape.shards)
			p.stats.timerLag = make([]time.Duration, 0, 128/shape.shards)
		}
		d.pools[i] = p
		for range shape.workers {
			p.wg.Go(p.run)
		}
	}
	return d, nil
}

func requireDispatchTrial(t testing.TB, shape dispatchTrialShape, samples bool) *dispatchTrial {
	t.Helper()
	d, err := newDispatchTrial(shape, samples)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	return d
}

func (d *dispatchTrial) offer(key int, events ...dispatchTrialEvent) bool {
	p := d.pools[key%len(d.pools)]
	p.mu.Lock()
	defer p.mu.Unlock()
	var charge int
	for _, event := range events {
		charge += event.charge
	}
	p.stats.attempted += len(events)
	owner := p.owners[key]
	if p.closing || len(events) > p.queueLimit-p.stats.queued ||
		charge > p.byteLimit-p.stats.charged || (owner == nil && len(p.owners) == p.ownerLimit) {
		p.stats.rejected += len(events)
		return false
	}
	if len(events) == 0 {
		return true
	}

	now := time.Now()
	if owner == nil {
		if len(p.owners) == 0 {
			p.idle = make(chan struct{})
		}
		owner = &dispatchTrialOwner{key: key}
		p.owners[key] = owner
		p.ready = append(p.ready, owner)
	}
	for _, event := range events {
		event.queuedAt = now
		owner.events = append(owner.events, event)
	}
	p.stats.queued += len(events)
	p.stats.charged += charge
	p.stats.peakDepth = max(p.stats.peakDepth, p.stats.queued)
	p.stats.peakOwners = max(p.stats.peakOwners, len(p.owners))
	p.stats.peakBytes = max(p.stats.peakBytes, p.stats.charged)
	p.readyCond.Signal()
	return true
}

func (p *dispatchTrialPool) run() {
	var scratch sip.Scratch
	for {
		p.mu.Lock()
		for len(p.ready) == 0 && !p.closing {
			p.readyCond.Wait()
		}
		if len(p.ready) == 0 {
			p.mu.Unlock()
			return
		}
		owner := p.ready[0]
		p.ready[0] = nil
		p.ready = p.ready[1:]
		for n := 0; n < p.batch && len(owner.events) > 0; n++ {
			event := owner.events[0]
			owner.events[0] = dispatchTrialEvent{}
			owner.events = owner.events[1:]
			p.stats.queued--
			p.mu.Unlock()

			start := time.Now()
			event.run(&scratch)
			// A parse borrows its frame through scratch. Drop that borrow
			// before releasing the corresponding frame's byte charge.
			scratch = sip.Scratch{}

			p.mu.Lock()
			p.stats.completed++
			p.stats.charged -= event.charge
			if p.recordSamples {
				p.stats.queueDelay = append(p.stats.queueDelay, start.Sub(event.queuedAt))
				if !event.due.IsZero() {
					p.stats.timerLag = append(p.stats.timerLag, start.Sub(event.due))
				}
			}
		}
		if len(owner.events) == 0 {
			delete(p.owners, owner.key)
			if len(p.owners) == 0 {
				close(p.idle)
			}
		} else {
			p.ready = append(p.ready, owner)
			p.readyCond.Signal()
		}
		p.mu.Unlock()
	}
}

func (d *dispatchTrial) close() {
	for _, p := range d.pools {
		p.mu.Lock()
		if !p.closing {
			p.closing = true
			close(p.stopping)
			p.readyCond.Broadcast()
		}
		p.mu.Unlock()
	}
	for _, p := range d.pools {
		p.wg.Wait()
	}
}

func (d *dispatchTrial) waitIdle(t testing.TB) {
	t.Helper()
	for _, p := range d.pools {
		p.mu.Lock()
		idle := p.idle
		p.mu.Unlock()
		awaitDispatchTrial(t, idle, "dispatch drain")
	}
}

func (d *dispatchTrial) result() dispatchTrialStats {
	var combined dispatchTrialStats
	for _, p := range d.pools {
		p.mu.Lock()
		s := p.stats
		combined.attempted += s.attempted
		combined.rejected += s.rejected
		combined.completed += s.completed
		combined.peakBytes += s.peakBytes
		combined.peakDepth += s.peakDepth
		combined.peakOwners += s.peakOwners
		combined.queued += s.queued
		combined.active += len(p.owners)
		combined.charged += s.charged
		combined.queueDelay = append(combined.queueDelay, s.queueDelay...)
		combined.timerLag = append(combined.timerLag, s.timerLag...)
		p.mu.Unlock()
	}
	return combined
}

func awaitDispatchTrial[T any](t testing.TB, ch <-chan T, name string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(trialWait):
		t.Fatalf("timed out waiting for %s", name)
		var zero T
		return zero
	}
}

func noDispatchTrialEvent[T any](t testing.TB, ch <-chan T, name string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("unexpected %s", name)
	default:
	}
}

func assertDispatchTrialDrained(t testing.TB, stats dispatchTrialStats) {
	t.Helper()
	if stats.completed+stats.rejected != stats.attempted || stats.queued != 0 || stats.active != 0 || stats.charged != 0 {
		t.Fatalf("undrained or unaccounted trial: offered %d completed %d refused %d queued %d active %d bytes %d",
			stats.attempted, stats.completed, stats.rejected, stats.queued, stats.active, stats.charged)
	}
	if stats.peakDepth > trialQueue || stats.peakOwners > trialOwners || stats.peakBytes > trialBytes {
		t.Fatalf("trial exceeded bounds: queue %d owners %d bytes %d", stats.peakDepth, stats.peakOwners, stats.peakBytes)
	}
}
