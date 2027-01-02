package performance_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

const (
	maxRate         = 100_000
	maxArrivals     = 10_000_000
	maxInFlight     = 4_096
	maxMessageBytes = 32 << 10
	minOutput       = 4 << 20
	maxOutput       = 512 << 20
	maxWireOutput   = 1 << 20
	maxPlanDuration = 2 * time.Hour
)

type runPlan struct {
	Role, Transport, Scenario, Mode          string
	Rate, InFlight, CPU, Endpoints, Payload  int
	Warmup, Duration, Drain, Hold, Tolerance time.Duration
	HighCapacity, Profile, DropFinal         bool
	Output, PeerBinary, TargetBinary         string
	MaxOutput                                int64
	Generators, GeneratorCPU                 int
	BatchInterval                            time.Duration
}

func defaultPlan() runPlan {
	return runPlan{
		Role: "server", Transport: "udp", Scenario: "stateless", Mode: "steady",
		Rate: 5, InFlight: 32, CPU: min(runtime.NumCPU(), 4), Endpoints: 1,
		Duration: 2 * time.Second, Drain: 2 * time.Second, Tolerance: 10 * time.Millisecond,
		MaxOutput: 64 << 20,
	}
}

func (p runPlan) validate() error {
	if !slices.Contains([]string{"server", "client"}, p.Role) {
		return errors.New("invalid measured role")
	}
	if !slices.Contains([]string{"udp", "tcp", "tls", "ws", "wss"}, p.Transport) {
		return errors.New("invalid transport")
	}
	if !slices.Contains([]string{"stateless", "stateful", "call", "register", "register-auth", "slow-reader", "burst"}, p.Scenario) {
		return errors.New("invalid workload")
	}
	if !slices.Contains([]string{"steady", "step", "burst", "soak"}, p.Mode) {
		return errors.New("invalid arrival mode")
	}
	if p.Rate < 1 || p.Rate > maxRate || p.InFlight < 1 || p.InFlight > maxInFlight ||
		p.CPU < 1 || p.CPU > runtime.NumCPU() || !slices.Contains([]int{1, 2, 4}, p.Endpoints) || p.Endpoints > p.InFlight {
		return errors.New("rate, concurrency, CPU or endpoint count outside bounds")
	}
	if p.Generators == 0 {
		if p.GeneratorCPU != 0 || p.BatchInterval != 0 {
			return errors.New("generator CPU and batch cadence require an explicit generator count")
		}
	} else if !validGeneratorCount(p.Generators) ||
		p.GeneratorCPU < 0 || p.GeneratorCPU > runtime.NumCPU() ||
		p.Generators%p.Endpoints != 0 || p.InFlight < p.Generators ||
		p.Role != "server" || p.Transport != "tcp" ||
		(p.Scenario != "stateless" && p.Scenario != "stateful") || p.Mode == "burst" {
		return errors.New("parallel generators require bounded TCP server OPTIONS plans")
	}
	if p.Duration <= 0 || p.Duration > maxPlanDuration || p.Warmup < 0 || p.Warmup > maxPlanDuration ||
		p.Drain <= 0 || p.Drain > maxPlanDuration || p.Hold < 0 || p.Hold > p.Drain ||
		p.Tolerance < 0 || p.Tolerance > time.Second {
		return errors.New("invalid run duration or scheduling tolerance")
	}
	if p.Warmup+p.Duration+p.Drain > maxPlanDuration {
		return errors.New("run wall duration outside bounds")
	}
	if !validBatchInterval(p.BatchInterval, p.Duration) {
		return errors.New("invalid planned generator batch interval")
	}
	if phaseSlots(p.Warmup, p.Rate)+phaseSlots(p.Duration, p.Rate) > maxArrivals {
		return errors.New("arrival count outside bounds")
	}
	if p.Payload < 0 || p.Payload > maxMessageBytes || p.MaxOutput < minOutput || p.MaxOutput > maxOutput {
		return errors.New("payload or output outside bounds")
	}
	// Profiles reserve half the output budget. Leave the other half for
	// the bounded aggregate result and its Markdown report.
	if p.Generators != 0 && p.MaxOutput < 2*(maxTrialOutput+(1<<20)) {
		return errors.New("parallel trial output budget is too small")
	}
	if p.DropFinal && (p.Transport != "udp" || p.Scenario != "stateful") {
		return errors.New("loss injection requires stateful UDP OPTIONS")
	}
	if p.Scenario == "slow-reader" && (p.Transport != "tcp" || p.Role != "server") {
		return errors.New("slow reader requires a TCP server workload")
	}
	if p.Scenario == "call" && p.Transport != "udp" && p.Transport != "tcp" {
		return errors.New("call workload requires UDP or TCP")
	}
	return nil
}

func validGeneratorCount(count int) bool {
	return slices.Contains([]int{1, 2, 4, 8}, count)
}

func validBatchInterval(interval, duration time.Duration) bool {
	return interval == 0 || (interval >= time.Millisecond && interval <= 10*time.Millisecond && duration >= 2*interval)
}

// readyInfo carries only controller-created loopback destinations and fixture
// public certificate material. It is never accepted from an execution plan.
type readyInfo struct {
	Addresses []string
	CA        []byte
}

func (r readyInfo) validate() error {
	if len(r.Addresses) < 1 || len(r.Addresses) > 16 || len(r.CA) > 64<<10 {
		return errors.New("invalid listener announcement")
	}
	for _, address := range r.Addresses {
		peer, err := netip.ParseAddrPort(address)
		if err != nil || !peer.Addr().IsLoopback() || peer.Port() == 0 {
			return errors.New("listener must use a loopback address and nonzero port")
		}
	}
	return nil
}

func readPlan(path string, p runPlan) (runPlan, error) {
	info, err := os.Stat(path)
	if err != nil {
		return p, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return p, errors.New("plan exceeds input bound or is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return p, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return p, errors.New("plan must contain exactly one JSON object")
	}
	return p, p.validate()
}

func repoRoot(from string) string {
	for directory := from; ; directory = filepath.Dir(directory) {
		if _, err := os.Stat(filepath.Join(directory, "openspec", "config.yaml")); err == nil {
			return directory
		}
		if filepath.Dir(directory) == directory {
			return ""
		}
	}
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func privateRunDirectory(base string) (string, error) {
	if base == "" {
		base = os.TempDir()
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	_, source, _, _ := runtime.Caller(0)
	for _, origin := range []string{cwd, filepath.Dir(source), base} {
		if root := repoRoot(origin); root != "" && within(root, base) {
			return "", errors.New("performance artifacts must be outside the checkout")
		}
	}
	directory, err := os.MkdirTemp(base, "sipforge-perf-")
	if err != nil {
		return "", fmt.Errorf("create private run directory: %w", err)
	}
	return directory, nil
}
