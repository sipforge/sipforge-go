package performance_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type generatorResult struct {
	Index, InFlight, Endpoint int
	DriverHash                string
	Result                    workerResult
}

func generatorAssignment(p runPlan, index int) generatorResult {
	inFlight := p.InFlight / p.Generators
	if index < p.InFlight%p.Generators {
		inFlight++
	}
	return generatorResult{Index: index, InFlight: inFlight, Endpoint: index % p.Endpoints}
}

// Each worker has one ordered event consumer. It continues capturing results
// during retirement even after the coordinator stops processing notifications.
type parallelWorker struct {
	child      *childProcess
	driverHash string
	result     *workerResult
	trailing   bool
}

type indexedWorkerEvent struct {
	worker int // Zero is the server; generator i is worker i+1.
	event  workerEvent
	closed bool
}

type parallelController struct {
	workers  []*parallelWorker
	events   chan indexedWorkerEvent
	finished chan struct{}
	readers  sync.WaitGroup
}

func newParallelController(generators int) *parallelController {
	return &parallelController{
		workers:  make([]*parallelWorker, generators+1),
		events:   make(chan indexedWorkerEvent, 16*(generators+1)),
		finished: make(chan struct{}),
	}
}

func workerLabel(index int) string {
	if index == 0 {
		return "server"
	}
	return fmt.Sprintf("generator %d", index-1)
}

func (c *parallelController) launch(index int, binary string, request workerRequest) error {
	child, err := launchWorker(binary, request)
	if err != nil {
		return fmt.Errorf("%s launch: %w", workerLabel(index), err)
	}
	worker := &parallelWorker{child: child}
	c.workers[index] = worker
	c.readers.Go(func() {
		notify := func(event indexedWorkerEvent) {
			select {
			case c.events <- event:
			case <-c.finished:
			}
		}
		for event := range child.events {
			if worker.result != nil {
				worker.trailing = true
			}
			if event.DriverHash != "" && worker.driverHash == "" {
				worker.driverHash = event.DriverHash
			}
			if event.Result != nil {
				if worker.result == nil {
					worker.result = event.Result
				}
			}
			notify(indexedWorkerEvent{worker: index, event: event})
		}
		notify(indexedWorkerEvent{worker: index, closed: true})
	})
	return nil
}

func (c *parallelController) next(ctx context.Context) (indexedWorkerEvent, error) {
	select {
	case event := <-c.events:
		if event.event.Error != "" {
			return event, fmt.Errorf("%s: %s", workerLabel(event.worker), event.event.Error)
		}
		return event, nil
	case <-ctx.Done():
		return indexedWorkerEvent{}, ctx.Err()
	}
}

func (c *parallelController) send(index int, command workerCommand) error {
	if err := c.workers[index].child.send(command); err != nil {
		return fmt.Errorf("%s command %s: %w", workerLabel(index), command.Action, err)
	}
	return nil
}

func (c *parallelController) collect(result *trialResult) error {
	close(c.finished)
	var stops sync.WaitGroup
	failures := make([]error, len(c.workers))
	for index, worker := range c.workers {
		if worker == nil {
			continue
		}
		stops.Go(func() {
			if err := worker.child.stopWorker(true); err != nil {
				failures[index] = fmt.Errorf("%s retirement: %w", workerLabel(index), err)
			}
		})
	}
	stops.Wait()
	c.readers.Wait()
	for index, worker := range c.workers {
		if worker == nil {
			continue
		}
		if worker.trailing {
			failures[index] = errors.Join(failures[index], fmt.Errorf("%s sent events after its result", workerLabel(index)))
		}
		if index == 0 {
			result.TargetDriverHash = worker.driverHash
			if worker.result != nil {
				result.Server = *worker.result
			}
			continue
		}
		generator := &result.Generators[index-1]
		generator.DriverHash = worker.driverHash
		if worker.result != nil {
			generator.Result = *worker.result
		}
		if result.PeerDriverHash == "" {
			result.PeerDriverHash = worker.driverHash
		}
	}
	return errors.Join(failures...)
}

func runParallelTrial(ctx context.Context, p runPlan, directory, targetBinary, peerBinary string, result *trialResult) (runErr error) {
	result.Generators = make([]generatorResult, p.Generators)
	for index := range result.Generators {
		result.Generators[index] = generatorAssignment(p, index)
	}
	controller := newParallelController(p.Generators)
	defer func() {
		runErr = errors.Join(runErr, controller.collect(result))
		if runErr == nil {
			result.Client, runErr = mergeGeneratorResults(p, result.Generators)
		}
		if runErr == nil && (result.Server.Counts["duplicate_completions"] != 0 ||
			result.Client.Counts["duplicate_completions"] != 0) {
			runErr = errors.New("duplicate workload completions")
		}
	}()

	// The measured server retains the entire original resource plan.
	serverPlan := p
	serverPlan.Generators, serverPlan.GeneratorCPU = 0, 0
	serverPlan.BatchInterval = 0
	serverDirectory := filepath.Join(directory, "server")
	if err := os.Mkdir(serverDirectory, 0700); err != nil {
		return err
	}
	if err := controller.launch(0, targetBinary, workerRequest{
		Plan: serverPlan, Server: true, Target: true, Output: serverDirectory,
	}); err != nil {
		return err
	}
	server, err := controller.next(ctx)
	if err != nil {
		return err
	}
	if err := validateParallelReady(server, result.DriverHash); err != nil {
		return err
	}
	if err := server.event.Ready.validate(); err != nil {
		return err
	}
	if len(server.event.Ready.Addresses) != p.Endpoints {
		return errors.New("server listener population does not match the plan")
	}
	for _, assignment := range result.Generators {
		clientDirectory := filepath.Join(directory, fmt.Sprintf("generator-%d", assignment.Index))
		if err := os.Mkdir(clientDirectory, 0700); err != nil {
			return err
		}
		clientPlan, _ := serverAndClientPlan(serverPlan, false)
		clientPlan.CPU, clientPlan.InFlight = p.GeneratorCPU, assignment.InFlight
		ready := readyInfo{Addresses: []string{server.event.Ready.Addresses[assignment.Endpoint]}}
		if err := controller.launch(assignment.Index+1, peerBinary, workerRequest{
			Plan: clientPlan, Ready: ready, Output: clientDirectory,
			ShardIndex: assignment.Index, ShardCount: p.Generators, BatchInterval: p.BatchInterval,
		}); err != nil {
			return err
		}
	}
	ready := make([]bool, p.Generators+1)
	ready[0] = true
	for range p.Generators {
		event, err := controller.next(ctx)
		if err != nil {
			return err
		}
		if ready[event.worker] {
			return fmt.Errorf("%s repeated or premature startup event", workerLabel(event.worker))
		}
		if err := validateParallelReady(event, result.DriverHash); err != nil {
			return err
		}
		ready[event.worker] = true
	}
	result.StartUnixNS = time.Now().Add(300 * time.Millisecond).UnixNano()
	start := workerCommand{Action: "start", StartUnixNS: result.StartUnixNS}
	if err := controller.send(0, workerCommand{Action: "start"}); err != nil {
		return err
	}
	for index := 1; index <= p.Generators; index++ {
		if err := controller.send(index, start); err != nil {
			return err
		}
	}
	return controller.run(ctx, p.Generators)
}

func validateParallelReady(event indexedWorkerEvent, driverHash string) error {
	message := event.event
	if event.closed || message.Ready == nil || message.Phase != "" || message.Result != nil {
		return fmt.Errorf("%s omitted readiness", workerLabel(event.worker))
	}
	if message.DriverHash != driverHash {
		return fmt.Errorf("%s driver identity does not match controller", workerLabel(event.worker))
	}
	return nil
}

func (c *parallelController) run(ctx context.Context, generators int) error {
	phaseOrder := []string{"warmup", "loaded", "active", "draining", "cutoff", "drained"}
	nextPhase := make([]int, generators)
	completed := make([]bool, generators)
	forwarded, done := 0, 0
	cutoffPending, cutoffAcknowledged, finishing := false, false, false
	for {
		indexed, err := c.next(ctx)
		if err != nil {
			return err
		}
		event, index := indexed.event, indexed.worker
		if index == 0 {
			switch {
			case indexed.closed:
				return errors.New("server exited without result")
			case event.Ready != nil || event.DriverHash != "":
				return errors.New("unexpected server readiness event")
			case event.Phase == "cutoff" && cutoffPending && event.Result == nil:
				for worker := 1; worker <= generators; worker++ {
					if err := c.send(worker, workerCommand{Action: "phase-ack", Phase: "cutoff"}); err != nil {
						return err
					}
				}
				cutoffPending, cutoffAcknowledged = false, true
			case event.Result != nil && finishing && event.Phase == "":
				if event.Result.Error != "" || !event.Result.CutoffCaptured {
					return errors.New("server workload or diagnostic error")
				}
				return nil
			default:
				return errors.New("unexpected server phase or premature result")
			}
			continue
		}
		generator := index - 1
		if indexed.closed {
			if !completed[generator] {
				return fmt.Errorf("%s exited without result", workerLabel(index))
			}
			continue
		}
		if completed[generator] || event.Ready != nil || event.DriverHash != "" ||
			(event.Phase == "" && event.Result == nil) ||
			(event.Phase != "" && event.Result != nil) {
			return fmt.Errorf("%s invalid event", workerLabel(index))
		}
		if event.Phase != "" {
			next := nextPhase[generator]
			if next >= len(phaseOrder) || event.Phase != phaseOrder[next] ||
				(event.Phase == "drained" && !cutoffAcknowledged) {
				return fmt.Errorf("%s out-of-order driver phase", workerLabel(index))
			}
			nextPhase[generator]++
			for forwarded < len(phaseOrder) && allGeneratorsPassed(nextPhase, forwarded) {
				phase := phaseOrder[forwarded]
				if err := c.send(0, workerCommand{Action: "phase", Phase: phase}); err != nil {
					return err
				}
				forwarded++
				if phase == "cutoff" {
					cutoffPending = true
				}
			}
			continue
		}
		if nextPhase[generator] != len(phaseOrder) || event.Result.Error != "" || !event.Result.CutoffCaptured {
			return fmt.Errorf("%s incomplete workload or diagnostic error", workerLabel(index))
		}
		completed[generator] = true
		done++
		if done == generators {
			if err := c.send(0, workerCommand{Action: "finish"}); err != nil {
				return err
			}
			finishing = true
		}
	}
}

func allGeneratorsPassed(nextPhase []int, phase int) bool {
	for _, next := range nextPhase {
		if next <= phase {
			return false
		}
	}
	return true
}
