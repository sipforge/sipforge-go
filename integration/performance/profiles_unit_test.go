package performance_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func diagnosticRequest(t *testing.T) workerRequest {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return workerRequest{Plan: runPlan{Profile: true, MaxOutput: 16 << 20}, Target: true, Output: directory}
}

func TestDiagnosticCaptures(t *testing.T) {
	request := diagnosticRequest(t)
	d, err := startDiagnostics(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !d.finished {
			_, _ = d.Finish()
		}
	})
	if err := d.Sample("idle", map[string]int64{"frames": 0}); err != nil {
		t.Fatal(err)
	}
	if err := d.Sample("steady", map[string]int64{"frames": 1}); err != nil {
		t.Fatal(err)
	}
	// A short CPU workload ensures the capture sees active execution.
	// This is an ordinary unit test, independent of the SIP load runner.
	deadline := time.Now().Add(20 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		default:
		}
	}
	for _, phase := range []string{"active", "post-burst", "drain", "cutoff", "recovered", "post-close"} {
		if err := d.Sample(phase, map[string]int64{"frames": 0}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := d.Finish()
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := decodeMetrics(data)
	if err != nil || len(metrics.Samples) != 8 || !metrics.Captured {
		t.Fatalf("diagnostic report %+v, %v", metrics, err)
	}
	kinds := make(map[string]bool)
	var activeHeap bool
	for _, artifact := range metrics.Profiles {
		if artifact.Error != "" || artifact.File == "" || filepath.Base(artifact.File) != artifact.File {
			t.Fatalf("bad profile artifact %+v", artifact)
		}
		kinds[artifact.Kind] = true
		activeHeap = activeHeap || artifact.Kind == "heap" && artifact.Phase == "active"
		file, err := os.Open(filepath.Join(request.Output, artifact.File))
		if err != nil {
			t.Fatal(err)
		}
		if artifact.Kind == "trace" {
			var header [16]byte
			_, err = io.ReadFull(file, header[:])
			if err != nil || !bytes.HasPrefix(header[:], []byte("go 1.")) {
				_ = file.Close()
				t.Fatalf("invalid trace %q: %v", header, err)
			}
		} else {
			reader, err := gzip.NewReader(file)
			if err != nil {
				_ = file.Close()
				t.Fatal(err)
			}
			n, err := io.Copy(io.Discard, reader)
			if closeErr := reader.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			if err != nil || n == 0 {
				_ = file.Close()
				t.Fatalf("invalid profile %s: %v", artifact.Kind, err)
			}
		}
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}
	if !activeHeap {
		t.Fatal("heap capture during active load missing")
	}
	for _, kind := range []string{"heap", "allocs", "cpu", "goroutine", "mutex", "block", "trace"} {
		if !kinds[kind] {
			t.Fatalf("missing capture %s", kind)
		}
	}
}

func TestDiagnosticBudgetAndMissingPhase(t *testing.T) {
	request := diagnosticRequest(t)
	d, err := startDiagnostics(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !d.finished {
			_, _ = d.Finish()
		}
	})
	d.quota.remaining = 1
	if err := d.Sample("idle", nil); err != nil {
		t.Fatal(err)
	}
	data, err := d.Finish()
	if err == nil {
		t.Fatal("expected incomplete capture error")
	}
	metrics, err := decodeMetrics(data)
	if err != nil {
		t.Fatal(err)
	}
	var exhausted, missing bool
	for _, p := range metrics.Profiles {
		exhausted = exhausted || p.Error == errProfileQuota.Error()
		missing = missing || p.Error == "phase not reached"
	}
	if !exhausted || !missing {
		t.Fatalf("missing diagnostics evidence: %+v", metrics.Profiles)
	}
	entries, err := os.ReadDir(request.Output)
	if err != nil || len(entries) != 0 {
		t.Fatalf("incomplete captures were retained: %+v, %v", entries, err)
	}
	if err := d.Sample("recovered", nil); err == nil {
		t.Fatal("sample accepted after finish")
	}
}

func TestProfileQuota(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "quota")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	q := &profileQuota{remaining: 4}
	p := &profileFile{quota: q, file: file}
	if n, err := p.Write([]byte("abcd")); n != 4 || err != nil {
		t.Fatalf("first write %d %v", n, err)
	}
	if n, err := p.Write([]byte("e")); n != 0 || !errors.Is(err, errProfileQuota) {
		t.Fatalf("exhausted write %d %v", n, err)
	}
	st, err := file.Stat()
	if err != nil || st.Size() != 4 {
		t.Fatalf("budget exceeded %v %v", st, err)
	}
}

func TestUnprofiledMetrics(t *testing.T) {
	d, err := startDiagnostics(workerRequest{Plan: runPlan{Profile: true}, Target: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Sample("idle", nil); err != nil {
		t.Fatal(err)
	}
	raw, err := d.Finish()
	if err != nil {
		t.Fatal(err)
	}
	result, err := decodeMetrics(raw)
	if err != nil || result.Captured || len(result.Profiles) > 0 || result.Samples[0].ForcedGC {
		t.Fatalf("peer was profiled %+v, %v", result, err)
	}
}
