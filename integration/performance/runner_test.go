package performance_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/transaction"
)

var (
	runPerformance   = flag.Bool("perf-run", false, "run the opt-in SIP performance harness")
	performancePlan  = flag.String("perf-plan", "", "optional JSON run plan; durations are integer nanoseconds")
	performanceChild = flag.Bool("perf-child", false, "internal performance worker entry point")
)

// Embedding the harness sources identifies the driver at build time, including
// when a pinned executable runs after the checkout has changed.
//
//go:embed *.go
var driverSource embed.FS

type buildIdentity struct {
	SHA256, GoVersion, MainPath, MainVersion, Revision string
	Modified, ModifiedKnown                            bool
	Settings                                           map[string]string
}

type workerRequest struct {
	Plan                   runPlan
	Server, Target         bool
	Ready                  readyInfo
	Output                 string
	Probe                  string // Used only by short process lifecycle tests.
	ShardIndex, ShardCount int
	BatchInterval          time.Duration
}

type workerResult struct {
	Report             json.RawMessage
	Metrics            json.RawMessage
	Counts             map[string]int64
	RecoveryIncomplete bool
	CutoffCaptured     bool
	Recovery           recoveryEvidence
	Settings           workloadSettings
	SetupDuration      time.Duration
	CPU                int
	Error              string
}

// These durations describe the local observation at the drain cutoff.
type recoveryEvidence struct {
	LastActivityAge     *time.Duration `json:"last_activity_age_ns,omitempty"`
	RequiredQuiet       time.Duration  `json:"required_quiet_ns"`
	ObservedOutstanding bool           `json:"observed_outstanding"`
	InferredRetention   bool           `json:"inferred_retention"`
}

type trialResult struct {
	Plan                                         runPlan
	Controller, TargetBuild, PeerBuild           buildIdentity
	DriverHash, TargetDriverHash, PeerDriverHash string
	Server, Client                               workerResult
	GoOS, GoArch                                 string
	HostCPU                                      int
	Started                                      time.Time
	Wall                                         time.Duration
	Error                                        string
	Generators                                   []generatorResult
	StartUnixNS                                  int64
}

type workerCommand struct {
	Request     *workerRequest
	Action      string
	Phase       string
	StartUnixNS int64
}

type workerEvent struct {
	Ready      *readyInfo
	DriverHash string
	Phase      string
	Result     *workerResult
	Error      string
}

func sourceIdentity() (string, error) {
	hash := sha256.New()
	files, err := driverSource.ReadDir(".")
	if err != nil {
		return "", err
	}
	for _, entry := range files {
		data, err := driverSource.ReadFile(entry.Name())
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(hash, "%s:%d\n", entry.Name(), len(data))
		_, _ = hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func executableIdentity(path string) (buildIdentity, error) {
	result := buildIdentity{Settings: make(map[string]string)}
	stat, err := os.Stat(path)
	if err != nil {
		return result, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > 1<<30 || stat.Mode().Perm()&0111 == 0 {
		return result, errors.New("invalid or oversized executable")
	}
	file, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return result, err
	}
	result.SHA256 = hex.EncodeToString(digest.Sum(nil))
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return result, err
	}
	result.GoVersion = info.GoVersion
	result.MainPath = info.Path
	result.MainVersion = info.Main.Version
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			result.Revision = setting.Value
		case "vcs.modified":
			result.ModifiedKnown = true
			result.Modified = setting.Value == "true"
		case "GOOS", "GOARCH", "GOARM64", "CGO_ENABLED", "-compiler", "-buildmode", "-race", "-trimpath":
			result.Settings[setting.Key] = setting.Value
		default:
			if !strings.HasPrefix(setting.Key, "vcs.") {
				// Build arguments can include local paths. Preserve their
				// comparability without exporting the original arguments.
				hash := sha256.Sum256([]byte(setting.Value))
				result.Settings[setting.Key] = "sha256:" + hex.EncodeToString(hash[:])
			}
		}
	}
	return result, nil
}

func encodeWire(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) >= maxWireOutput {
		return errors.New("worker message exceeds output limit")
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func scanWire(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), maxWireOutput)
	return scanner
}

type childProcess struct {
	command  *os.File
	events   chan workerEvent
	done     chan struct{}
	cmd      *exec.Cmd
	waitErr  error
	stopRead context.CancelFunc
	output   *os.File
	readDone chan struct{}
}

func launchWorker(binary string, req workerRequest) (*childProcess, error) {
	commands, control, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	events, output, err := os.Pipe()
	if err != nil {
		_ = commands.Close()
		_ = control.Close()
		return nil, err
	}
	defer commands.Close()
	defer output.Close()
	cmd := exec.Command(binary, "-test.run=^TestPerformanceChild$", "-test.timeout=0", "-perf-child")
	cmd.ExtraFiles = []*os.File{commands, output}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		_ = control.Close()
		_ = events.Close()
		return nil, err
	}
	readerContext, stopRead := context.WithCancel(context.Background())
	child := &childProcess{command: control, events: make(chan workerEvent, 16), done: make(chan struct{}), cmd: cmd,
		stopRead: stopRead, output: events, readDone: make(chan struct{})}
	go func() {
		child.waitErr = cmd.Wait()
		close(child.done)
	}()
	go func() {
		defer close(child.readDone)
		defer events.Close()
		defer close(child.events)
		scanner := scanWire(events)
		total := 0
		for scanner.Scan() {
			total += len(scanner.Bytes()) + 1
			var event workerEvent
			if total > maxWireOutput {
				select {
				case child.events <- workerEvent{Error: "worker cumulative output limit exceeded"}:
				case <-readerContext.Done():
				}
				return
			}
			if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
				event = workerEvent{Error: "invalid worker event"}
			}
			select {
			case child.events <- event:
			case <-readerContext.Done():
				return
			}
		}
		if scanner.Err() != nil {
			select {
			case child.events <- workerEvent{Error: "worker output limit or read error"}:
			case <-readerContext.Done():
			}
		}
	}()
	if err := child.send(workerCommand{Request: &req}); err != nil {
		_ = child.stop()
		return nil, err
	}
	return child, nil
}

func (c *childProcess) send(command workerCommand) error {
	// If a child is stuck in a callback, the controller retains a bounded
	// interval in which to signal cancellation before forcing process exit.
	if err := c.command.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	return encodeWire(c.command, command)
}

func (c *childProcess) next(ctx context.Context) (workerEvent, error) {
	select {
	case event, ok := <-c.events:
		if !ok {
			return event, errors.New("worker exited without result")
		}
		if event.Error != "" {
			return event, errors.New(event.Error)
		}
		return event, nil
	case <-ctx.Done():
		return workerEvent{}, ctx.Err()
	}
}

func (c *childProcess) stop() error {
	return c.stopWorker(false)
}

func (c *childProcess) stopWorker(drain bool) (err error) {
	defer func() {
		if drain {
			// A parallel controller continues consuming events during
			// shutdown, including failure results sent after cancellation.
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-c.readDone:
			case <-timer.C:
				err = errors.Join(err, errors.New("worker output did not drain"))
			}
		}
		c.stopRead()
		_ = c.output.Close()
		<-c.readDone
	}()
	_ = c.send(workerCommand{Action: "cancel"})
	_ = c.command.Close()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-c.done:
		return c.waitErr
	case <-timer.C:
		_ = c.cmd.Process.Kill()
		<-c.done
		return errors.New("worker exceeded shutdown bound and was terminated")
	}
}

func (c *childProcess) awaitReady(ctx context.Context, server bool) (workerEvent, error) {
	event, err := c.next(ctx)
	if err != nil {
		return event, err
	}
	if event.Ready == nil || event.DriverHash == "" {
		return event, errors.New("worker omitted readiness")
	}
	if server {
		err = event.Ready.validate()
	}
	return event, err
}

func serverAndClientPlan(p runPlan, server bool) (runPlan, bool) {
	target := (p.Role == "server") == server
	if !target {
		p.CPU = min(4, runtime.NumCPU())
		p.Endpoints = 1
		p.HighCapacity = true
	}
	return p, target
}

func runTrial(ctx context.Context, p runPlan, directory string) (result trialResult, runErr error) {
	if p.Tolerance == 0 {
		p.Tolerance = 2 * time.Millisecond
	}
	if p.Generators != 0 && p.GeneratorCPU == 0 {
		p.GeneratorCPU = min(2, runtime.NumCPU())
	}
	result = trialResult{Plan: p, GoOS: runtime.GOOS, GoArch: runtime.GOARCH, HostCPU: runtime.NumCPU(), Started: time.Now()}
	defer func() {
		result.Wall = time.Since(result.Started)
		if runErr != nil {
			result.Error = runErr.Error()
		}
	}()
	if err := p.validate(); err != nil {
		return result, err
	}

	current, err := os.Executable()
	if err != nil {
		return result, err
	}
	targetBinary, peerBinary := p.TargetBinary, p.PeerBinary
	if targetBinary == "" {
		targetBinary = current
	}
	if peerBinary == "" {
		peerBinary = current
	}
	// Hash and execute the same filesystem path, including a bare name
	// selected in the working directory. exec.Command must not search PATH.
	targetBinary, err = filepath.Abs(targetBinary)
	if err != nil {
		return result, err
	}
	peerBinary, err = filepath.Abs(peerBinary)
	if err != nil {
		return result, err
	}
	for _, item := range []struct {
		path string
		dest *buildIdentity
	}{
		{current, &result.Controller}, {targetBinary, &result.TargetBuild}, {peerBinary, &result.PeerBuild},
	} {
		*item.dest, err = executableIdentity(item.path)
		if err != nil {
			return result, fmt.Errorf("read executable identity: %w", err)
		}
	}
	result.DriverHash, err = sourceIdentity()
	if err != nil {
		return result, err
	}

	ctx, cancel := context.WithTimeout(ctx, p.Warmup+p.Duration+p.Drain+30*time.Second)
	defer cancel()
	if p.Generators != 0 {
		runErr = runParallelTrial(ctx, p, directory, targetBinary, peerBinary, &result)
		return result, runErr
	}
	binaryFor := func(target bool) string {
		if target {
			return targetBinary
		}
		return peerBinary
	}
	serverDirectory, clientDirectory := filepath.Join(directory, "server"), filepath.Join(directory, "client")
	if err := os.Mkdir(serverDirectory, 0700); err != nil {
		return result, err
	}
	if err := os.Mkdir(clientDirectory, 0700); err != nil {
		return result, err
	}
	serverPlan, serverTarget := serverAndClientPlan(p, true)
	server, err := launchWorker(binaryFor(serverTarget), workerRequest{Plan: serverPlan, Server: true, Target: serverTarget, Output: serverDirectory})
	if err != nil {
		return result, err
	}
	defer func() { runErr = errors.Join(runErr, server.stop()) }()
	serverReady, err := server.awaitReady(ctx, true)
	if err != nil {
		if serverReady.Result != nil {
			result.Server = *serverReady.Result
		}
		return result, fmt.Errorf("server startup: %w", err)
	}
	clientPlan, clientTarget := serverAndClientPlan(p, false)
	client, err := launchWorker(binaryFor(clientTarget), workerRequest{Plan: clientPlan, Target: clientTarget, Ready: *serverReady.Ready, Output: clientDirectory})
	if err != nil {
		return result, err
	}
	defer func() { runErr = errors.Join(runErr, client.stop()) }()
	clientReady, err := client.awaitReady(ctx, false)
	if err != nil {
		if clientReady.Result != nil {
			result.Client = *clientReady.Result
		}
		return result, fmt.Errorf("client startup: %w", err)
	}
	if serverTarget {
		result.TargetDriverHash, result.PeerDriverHash = serverReady.DriverHash, clientReady.DriverHash
	} else {
		result.TargetDriverHash, result.PeerDriverHash = clientReady.DriverHash, serverReady.DriverHash
	}
	if err := server.send(workerCommand{Action: "start"}); err != nil {
		return result, err
	}
	if err := client.send(workerCommand{Action: "start"}); err != nil {
		return result, err
	}

	// The driver owns the pacing clock. Forward its phase notifications to
	// the peer and preserve both results, even if a workload reports failure.
	phaseOrder := []string{"warmup", "loaded", "active", "draining", "cutoff", "drained"}
	nextPhase := 0
	for {
		select {
		case event, ok := <-client.events:
			if !ok {
				return result, errors.New("client exited without result")
			}
			if event.Error != "" {
				return result, errors.New(event.Error)
			}
			if event.Phase != "" {
				if nextPhase >= len(phaseOrder) || event.Phase != phaseOrder[nextPhase] {
					return result, errors.New("out-of-order driver phase")
				}
				nextPhase++
				if err := server.send(workerCommand{Action: "phase", Phase: event.Phase}); err != nil {
					return result, err
				}
				if event.Phase == "cutoff" {
					ack, err := server.next(ctx)
					if err != nil {
						return result, err
					}
					if ack.Phase != "cutoff" {
						return result, errors.New("server omitted cutoff acknowledgement")
					}
					if err := client.send(workerCommand{Action: "phase-ack", Phase: "cutoff"}); err != nil {
						return result, err
					}
				}
			}
			if event.Result != nil {
				result.Client = *event.Result
				if err := server.send(workerCommand{Action: "finish"}); err != nil {
					return result, err
				}
				serverResult, err := server.next(ctx)
				if err != nil {
					return result, err
				}
				if serverResult.Result == nil {
					return result, errors.New("server omitted result")
				}
				result.Server = *serverResult.Result
				if result.Server.Counts["duplicate_completions"] != 0 || result.Client.Counts["duplicate_completions"] != 0 {
					return result, errors.New("duplicate workload completions")
				}
				if result.Server.Error != "" || result.Client.Error != "" {
					return result, errors.New("workload or diagnostic error")
				}
				return result, nil
			}
		case event, ok := <-server.events:
			if !ok || event.Error != "" {
				return result, errors.New("server exited before client drain")
			}
			if event.Result != nil {
				result.Server = *event.Result
				return result, errors.New("server finished prematurely")
			}
		case <-ctx.Done():
			return result, ctx.Err()
		}
	}
}

func writeResult(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) >= maxTrialOutput {
		return errors.New("trial result exceeds output limit")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(data, '\n'))
	return err
}

func TestPerformance(t *testing.T) {
	if !*runPerformance {
		t.Skip("explicit -perf-run required")
	}
	plan := defaultPlan()
	if *performancePlan != "" {
		var err error
		plan, err = readPlan(*performancePlan, plan)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := plan.validate(); err != nil {
		t.Fatal(err)
	}
	directory, err := privateRunDirectory(plan.Output)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("performance artifacts: %s", directory)
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, runErr := runTrial(ctx, plan, directory)
	// Local paths are not needed to compare independently identified builds.
	result.Plan.Output, result.Plan.TargetBinary, result.Plan.PeerBinary = "", "", ""
	envelope := struct {
		Version int
		Trial   trialResult
		Summary trialSummary
	}{measurementReportVersion, result, summarizeTrial(result)}
	if err := writeResult(filepath.Join(directory, "result.json"), envelope); err != nil {
		t.Error(err)
	}
	if err := writeTrialReport(filepath.Join(directory, "report.md"), result); err != nil {
		t.Error(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
}

func TestPerformanceChild(t *testing.T) {
	if !*performanceChild {
		t.Skip("internal worker entry")
	}
	input := os.NewFile(3, "controller commands")
	output := os.NewFile(4, "worker events")
	defer input.Close()
	defer output.Close()

	scanner := scanWire(input)
	if !scanner.Scan() {
		t.Fatal("missing initial worker request")
	}
	var command workerCommand
	if err := json.Unmarshal(scanner.Bytes(), &command); err != nil || command.Request == nil {
		t.Fatal("invalid initial worker request")
	}
	request := *command.Request
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	commands := make(chan workerCommand, 16)
	go func() {
		defer cancel()
		defer close(commands)
		for scanner.Scan() {
			var entry workerCommand
			if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil || entry.Action == "cancel" {
				return
			}
			select {
			case commands <- entry:
			case <-ctx.Done():
				return
			}
		}
	}()
	var outputMu sync.Mutex
	send := func(event workerEvent) error {
		outputMu.Lock()
		defer outputMu.Unlock()
		return encodeWire(output, event)
	}
	if request.Probe != "" {
		if err := runProcessProbe(ctx, request, commands, send); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := request.Plan.validate(); err != nil {
		_ = send(workerEvent{Error: "invalid worker plan"})
		t.Fatal(err)
	}
	if err := validateWorkerShard(request); err != nil {
		_ = send(workerEvent{Error: err.Error()})
		t.Fatal(err)
	}
	if !request.Server {
		if err := request.Ready.validate(); err != nil {
			_ = send(workerEvent{Error: "invalid peer listener announcement"})
			t.Fatal(err)
		}
	}
	runtime.GOMAXPROCS(request.Plan.CPU)
	result, err := executeWorker(ctx, request, commands, send)
	if err != nil {
		result.Error = err.Error()
	}
	if err := send(workerEvent{Result: &result}); err != nil {
		t.Fatal(err)
	}
}

func validateWorkerShard(request workerRequest) error {
	p := request.Plan
	if p.Generators != 0 || p.GeneratorCPU != 0 || p.BatchInterval != 0 {
		return errors.New("worker plan contains controller generator settings")
	}
	if request.ShardCount == 0 && request.ShardIndex == 0 && request.BatchInterval == 0 {
		return nil
	}
	if !validGeneratorCount(request.ShardCount) || request.ShardIndex < 0 ||
		request.ShardIndex >= request.ShardCount || request.Server || request.Target ||
		p.Role != "server" || p.Transport != "tcp" || p.Endpoints != 1 ||
		(p.Scenario != "stateless" && p.Scenario != "stateful") ||
		p.Mode == "burst" || len(request.Ready.Addresses) != 1 || !validBatchInterval(request.BatchInterval, p.Duration) {
		return errors.New("invalid worker generator shard")
	}
	return nil
}

func waitStart(ctx context.Context, commands <-chan workerCommand) error {
	_, err := awaitStart(ctx, commands)
	return err
}

func awaitStart(ctx context.Context, commands <-chan workerCommand) (workerCommand, error) {
	select {
	case cmd, ok := <-commands:
		if !ok || cmd.Action != "start" {
			return workerCommand{}, errors.New("missing start command")
		}
		return cmd, nil
	case <-ctx.Done():
		return workerCommand{}, ctx.Err()
	}
}

func executeWorker(ctx context.Context, request workerRequest, commands <-chan workerCommand, send func(workerEvent) error) (result workerResult, workerErr error) {
	setupStarted := time.Now()
	result.CPU = runtime.GOMAXPROCS(0)
	var ready readyInfo
	var closeWorkload func() error
	var snapshot func() map[string]int64
	var flow func(context.Context, int) outcome
	var releaseSlowPeers func() error
	var lastProtocolActivity func() time.Time
	if request.Server {
		server, err := newWorkloadServer(ctx, request.Plan)
		if err != nil {
			return result, errors.New("server workload initialization failed")
		}
		ready, closeWorkload, snapshot = server.Ready(), server.Close, server.Snapshot
		lastProtocolActivity = server.LastProtocolActivity
		result.Settings = server.EffectiveSettings()
	} else {
		client, err := newWorkloadClient(ctx, request.Plan, request.Ready)
		if err != nil {
			return result, errors.New("client workload initialization failed")
		}
		closeWorkload, snapshot, flow = client.Close, client.Snapshot, client.Run
		releaseSlowPeers = client.ReleaseSlowPeers
		lastProtocolActivity = client.LastProtocolActivity
		result.Settings = client.EffectiveSettings()
	}
	result.SetupDuration = time.Since(setupStarted)
	diagnostics, err := startDiagnostics(request)
	if err != nil {
		_ = closeWorkload()
		return result, errors.New("diagnostics initialization failed")
	}
	sampleCounts := func(phase string, counts map[string]int64) {
		if err := diagnostics.Sample(phase, counts); err != nil {
			workerErr = errors.Join(workerErr, errors.New("resource sampling failed at "+phase))
		}
	}
	sample := func(phase string) { sampleCounts(phase, snapshot()) }
	captureCutoff := func() {
		cutoff := time.Now()
		result.Counts = snapshot()
		result.Recovery = observeRecovery(request, result.Settings, result.Counts, cutoff, lastProtocolActivity())
		result.RecoveryIncomplete = result.Recovery.ObservedOutstanding || result.Recovery.InferredRetention
		result.CutoffCaptured = true
		sampleCounts("cutoff", result.Counts)
	}
	defer func() {
		if !result.CutoffCaptured {
			// Failure before the cutoff has only a cleanup-time observation.
			result.Counts = snapshot()
			result.RecoveryIncomplete = true
		}
		if err := closeWorkload(); err != nil {
			workerErr = errors.Join(workerErr, errors.New("workload close failed"))
		}
		sample("post-close")
		metrics, err := diagnostics.Finish()
		result.Metrics = metrics
		if err != nil {
			workerErr = errors.Join(workerErr, errors.New("diagnostic capture failed"))
		}
	}()
	sample("idle")
	driver, err := sourceIdentity()
	if err != nil {
		return result, err
	}
	if err := send(workerEvent{Ready: &ready, DriverHash: driver}); err != nil {
		return result, err
	}
	start, err := awaitStart(ctx, commands)
	if err != nil {
		return result, err
	}
	var startAt time.Time
	if request.ShardCount > 0 {
		now := time.Now()
		delta := time.Unix(0, start.StartUnixNS).Sub(now)
		if start.StartUnixNS <= 0 || delta > 30*time.Second ||
			delta < -(request.Plan.Warmup+request.Plan.Duration+request.Plan.Drain+30*time.Second) {
			return result, errors.New("invalid shared generator start")
		}
		startAt = now.Add(delta)
	} else if start.StartUnixNS != 0 {
		return result, errors.New("unexpected shared generator start")
	}
	recordPhase := func(phase string) {
		switch phase {
		case "loaded":
			sample("steady")
		case "draining":
			if request.Plan.Scenario == "slow-reader" && releaseSlowPeers != nil {
				if err := releaseSlowPeers(); err != nil {
					workerErr = errors.Join(workerErr, errors.New("close stalled peer failed"))
				}
			}
			if request.Plan.Mode == "burst" {
				sample("post-burst")
			}
			sample("drain")
		default:
			sample(phase)
		}
	}
	if request.Server {
		for {
			select {
			case command, ok := <-commands:
				if !ok {
					return result, context.Canceled
				}
				switch command.Action {
				case "phase":
					if command.Phase == "cutoff" {
						captureCutoff()
						if err := send(workerEvent{Phase: "cutoff"}); err != nil {
							return result, err
						}
					} else {
						recordPhase(command.Phase)
					}
				case "finish":
					sample("recovered")
					return result, workerErr
				default:
					return result, errors.New("invalid server command")
				}
			case <-ctx.Done():
				return result, ctx.Err()
			}
		}
	}
	p := request.Plan
	paced, err := runPaced(ctx, paceConfig{
		Rate: p.Rate, InFlight: p.InFlight, Mode: p.Mode, Warmup: p.Warmup, Duration: p.Duration,
		Drain: p.Drain, Tolerance: p.Tolerance, Diagnostic: p.Profile, Fault: p.DropFinal || p.Mode == "burst" || p.Scenario == "slow-reader",
		ShardIndex: request.ShardIndex, ShardCount: request.ShardCount, StartAt: startAt, BatchInterval: request.BatchInterval,
		Phase: func(phase string) error {
			if err := send(workerEvent{Phase: phase}); err != nil {
				return err
			}
			if phase == "cutoff" {
				captureCutoff()
				// The driver keeps endpoints and transport holds live until
				// the peer has captured its own pre-close cutoff.
				select {
				case ack, ok := <-commands:
					if !ok || ack.Action != "phase-ack" || ack.Phase != "cutoff" {
						return errors.New("missing peer cutoff acknowledgement")
					}
				case <-ctx.Done():
					return ctx.Err()
				}
			} else {
				recordPhase(phase)
			}
			return nil
		},
	}, flow)
	report, marshalErr := json.Marshal(paced)
	result.Report = report
	workerErr = errors.Join(workerErr, marshalErr)
	sample("recovered")
	return result, errors.Join(err, workerErr)
}

func recoveryQuietWindow(request workerRequest, settings workloadSettings) time.Duration {
	p := request.Plan
	if p.Scenario != "call" && (p.Transport != "udp" || request.Server ||
		(p.Scenario != "stateful" && p.Scenario != "register" && p.Scenario != "register-auth")) {
		return 0
	}
	timers := settings.Timers
	if len(timers) == 0 {
		// The workload uses unmodified transaction defaults.
		timers = []transaction.Timers{transaction.DefaultTimers()}
	}
	var quiet time.Duration
	for _, timer := range timers {
		if p.Scenario == "call" {
			// Successful INVITE transactions retain Timer L/M even on
			// reliable transports. Latest SIP activity can also belong to
			// a subsequent BYE, so this is a conservative inference.
			quiet = max(quiet, 64*timer.T1)
			if p.Transport == "udp" {
				if request.Server {
					quiet = max(quiet, timer.TD)
				} else {
					quiet = max(quiet, timer.T4)
				}
			}
		} else {
			quiet = max(quiet, timer.T4)
		}
	}
	return quiet
}

func observeRecovery(request workerRequest, settings workloadSettings, counts map[string]int64, cutoff, lastActivity time.Time) recoveryEvidence {
	evidence := recoveryEvidence{
		RequiredQuiet: recoveryQuietWindow(request, settings),
		ObservedOutstanding: counts["observed_live_server_transactions"] != 0 ||
			counts["active_driver_flows"] != 0 || counts["active_confirmed_calls"] != 0 ||
			counts["active_registered_flows"] != 0 || counts["fixture_active_bindings"] != 0,
	}
	if !lastActivity.IsZero() {
		age := max(0, cutoff.Sub(lastActivity))
		evidence.LastActivityAge = &age
		evidence.InferredRetention = age < evidence.RequiredQuiet
	} else if evidence.RequiredQuiet > 0 {
		// Activity counters without timestamp evidence cannot establish
		// that the applicable retention interval has passed.
		evidence.InferredRetention = counts["received_requests"] != 0 ||
			counts["received_responses"] != 0 || counts["encoded_requests"] != 0 ||
			counts["encoded_responses"] != 0
	}
	return evidence
}

func runProcessProbe(ctx context.Context, request workerRequest, commands <-chan workerCommand, send func(workerEvent) error) error {
	if request.Probe == "startup-error" {
		return send(workerEvent{Error: "probe startup failed"})
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	ready := readyInfo{Addresses: []string{listener.Addr().String()}}
	if err := send(workerEvent{Ready: &ready, DriverHash: "probe"}); err != nil {
		return err
	}
	if err := waitStart(ctx, commands); err != nil {
		return err
	}
	if err := send(workerEvent{Phase: request.Probe}); err != nil {
		return err
	}
	if request.Probe == "blocked" {
		// Deliberately model a child that ignores cancellation while blocked
		// accepting a connection. The controller must terminate it.
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	<-ctx.Done()
	return nil
}
