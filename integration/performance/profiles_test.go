package performance_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	mutexSampleFraction = 5
	blockSampleRateNS   = 100_000
	maxTraceDuration    = time.Second
	maxResourceSamples  = 64
)

type profileArtifact struct {
	Kind  string `json:"kind"`
	Phase string `json:"phase"`
	File  string `json:"file,omitempty"`
	Bytes int64  `json:"bytes"`
	Error string `json:"error,omitempty"`
}

type profileQuota struct {
	mu        sync.Mutex
	remaining int64
}

var errProfileQuota = errors.New("profile output budget exhausted")

type profileFile struct {
	quota *profileQuota
	file  *os.File
	bytes int64
	err   error
}

func (f *profileFile) Write(p []byte) (int, error) {
	f.quota.mu.Lock()
	defer f.quota.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	if int64(len(p)) > f.quota.remaining {
		f.err = errProfileQuota
		return 0, f.err
	}
	n, err := f.file.Write(p)
	f.quota.remaining -= int64(n)
	f.bytes += int64(n)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	f.err = err
	return n, err
}

type profileCapture struct {
	artifact profileArtifact
	file     *profileFile
}

type diagnostics struct {
	mu                    sync.Mutex
	start                 time.Time
	output                string
	metrics               runMetrics
	quota                 profileQuota
	previousMutexFraction int
	cpu                   *profileCapture
	trace                 *profileCapture
	stopTrace             func()
	traceTimer            *time.Timer
	profileStarted        bool
	finished              bool
}

func diagnosticsDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("profile directory must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return "", errors.New("profile directory must be private")
	}
	// The controller validates the run directory before launching children.
	// Also reject paths within the checkout containing the child workdir.
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	for dir := cwd; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			rel, err := filepath.Rel(dir, resolved)
			if err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
				return "", errors.New("profile directory must be outside the checkout")
			}
			break
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return resolved, nil
}

func startDiagnostics(req workerRequest) (*diagnostics, error) {
	d := &diagnostics{start: time.Now()}
	if !req.Plan.Profile || !req.Target {
		return d, nil
	}
	if req.Plan.MaxOutput <= 0 {
		return nil, errors.New("invalid profile budget")
	}
	output, err := diagnosticsDirectory(req.Output)
	if err != nil {
		return nil, err
	}
	d.output = output
	d.quota.remaining = req.Plan.MaxOutput / 2
	d.metrics.Captured = true
	d.metrics.MutexFraction = mutexSampleFraction
	d.metrics.BlockRateNS = blockSampleRateNS
	d.metrics.MemoryRateBytes = runtime.MemProfileRate
	d.previousMutexFraction = runtime.SetMutexProfileFraction(mutexSampleFraction)
	runtime.SetBlockProfileRate(blockSampleRateNS)
	return d, nil
}

func validPhase(phase string) bool {
	return slices.Contains([]string{"idle", "warmup", "steady", "load", "loaded", "active", "post-burst", "draining", "drain", "cutoff", "drained", "recovered", "post-close"}, phase)
}

func (d *diagnostics) Sample(phase string, counts map[string]int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return errors.New("sampling after finish")
	}
	if !validPhase(phase) || len(d.metrics.Samples) >= maxResourceSamples {
		return errors.New("invalid phase or exhausted sample budget")
	}
	// CPU profiling and tracing are scoped to the first steady window,
	// with trace independently limited to one second.
	steady := phase == "steady" || phase == "load" || phase == "loaded"
	draining := phase == "drain" || phase == "draining" || phase == "drained" || phase == "cutoff" || phase == "recovered" || phase == "post-close"
	if d.metrics.Captured && draining {
		d.stopActiveProfiles()
	}
	d.metrics.Samples = append(d.metrics.Samples, collectResources(phase, d.start, d.metrics.Captured, counts))
	if d.metrics.Captured {
		prefix := fmt.Sprintf("%02d-%s", len(d.metrics.Samples), phase)
		d.captureNamed("heap", phase, prefix)
		d.captureNamed("allocs", phase, prefix)
		d.captureNamed("goroutine", phase, prefix)
		if steady && !d.profileStarted {
			d.profileStarted = true
			d.beginActiveProfiles(phase)
		}
	}
	return nil
}

func (d *diagnostics) openCapture(kind, phase, prefix string) profileCapture {
	a := profileArtifact{Kind: kind, Phase: phase}
	name := prefix + "-" + kind + ".pprof"
	if kind == "trace" {
		name = prefix + "-trace.out"
	}
	f, err := os.OpenFile(filepath.Join(d.output, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		a.Error = "cannot create capture"
		return profileCapture{artifact: a}
	}
	a.File = name
	return profileCapture{artifact: a, file: &profileFile{quota: &d.quota, file: f}}
}

func (d *diagnostics) closeCapture(c *profileCapture, err error) {
	if c.file != nil {
		// Stop/WriteTo has joined the profile writer at this point.
		err = errors.Join(err, c.file.err, c.file.file.Close())
		c.artifact.Bytes = c.file.bytes
		if err != nil || c.artifact.Bytes == 0 {
			c.artifact.Error = "capture failed or incomplete"
			if errors.Is(err, errProfileQuota) {
				c.artifact.Error = errProfileQuota.Error()
			}
			if err := os.Remove(filepath.Join(d.output, c.artifact.File)); err == nil {
				c.artifact.File = ""
			}
		}
	}
	d.metrics.Profiles = append(d.metrics.Profiles, c.artifact)
}

func (d *diagnostics) captureNamed(kind, phase, prefix string) {
	c := d.openCapture(kind, phase, prefix)
	var err error
	if c.file != nil {
		p := pprof.Lookup(kind)
		if p == nil {
			err = errors.New("profile unavailable")
		} else {
			err = p.WriteTo(c.file, 0)
		}
	}
	d.closeCapture(&c, err)
}

func (d *diagnostics) beginActiveProfiles(phase string) {
	cpu := d.openCapture("cpu", phase, phase)
	if cpu.file != nil {
		if err := pprof.StartCPUProfile(cpu.file); err == nil {
			d.cpu = &cpu
		} else {
			d.closeCapture(&cpu, err)
		}
	} else {
		d.closeCapture(&cpu, nil)
	}
	execution := d.openCapture("trace", phase, phase)
	if execution.file != nil {
		if err := trace.Start(execution.file); err == nil {
			d.trace = &execution
			d.stopTrace = sync.OnceFunc(trace.Stop)
			d.traceTimer = time.AfterFunc(maxTraceDuration, d.stopTrace)
			return
		} else {
			d.closeCapture(&execution, err)
		}
	} else {
		d.closeCapture(&execution, nil)
	}
}

func (d *diagnostics) stopActiveProfiles() {
	if d.trace != nil {
		d.traceTimer.Stop()
		d.stopTrace()
		d.closeCapture(d.trace, nil)
		d.trace = nil
	}
	if d.cpu != nil {
		pprof.StopCPUProfile()
		d.closeCapture(d.cpu, nil)
		d.cpu = nil
	}
}

func (d *diagnostics) Finish() (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return nil, errors.New("diagnostics already finished")
	}
	d.finished = true
	var captureFailed bool
	if d.metrics.Captured {
		d.stopActiveProfiles()
		d.captureNamed("mutex", "finish", "finish")
		d.captureNamed("block", "finish", "finish")
		runtime.SetMutexProfileFraction(d.previousMutexFraction)
		runtime.SetBlockProfileRate(0)
		if !d.profileStarted {
			for _, kind := range []string{"cpu", "trace"} {
				d.metrics.Profiles = append(d.metrics.Profiles, profileArtifact{Kind: kind, Phase: "steady", Error: "phase not reached"})
			}
		}
		for _, artifact := range d.metrics.Profiles {
			captureFailed = captureFailed || artifact.Error != ""
		}
	}
	buf, err := json.Marshal(d.metrics)
	if captureFailed {
		err = errors.Join(err, errors.New("one or more profile captures failed"))
	}
	return buf, err
}
