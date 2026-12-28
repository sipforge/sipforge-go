package zerolog_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/logging/zerolog"
	"github.com/sipforge/sipforge-go/sip"
	"go.opentelemetry.io/otel/trace"
)

func TestAdapterStructuredJSONAndThresholds(t *testing.T) {
	levels := []struct {
		level sipforge.LogLevel
		name  string
	}{
		{sipforge.LogDebug, "debug"}, {sipforge.LogInfo, "info"},
		{sipforge.LogWarn, "warn"}, {sipforge.LogError, "error"},
	}
	for i, minimum := range levels {
		t.Run(minimum.name, func(t *testing.T) {
			var out bytes.Buffer
			backend := zerolog.Backend()
			sink, err := backend.NewLoggingSink(sipforge.LoggingConfig{
				Backend: backend, Level: minimum.level, Output: &out,
			})
			if err != nil {
				t.Fatal(err)
			}
			for j, candidate := range levels {
				if got := sink.Enabled(candidate.level); got != (j >= i) {
					t.Fatalf("enabled %s at %s = %t", candidate.name, minimum.name, got)
				}
				sink.Log(candidate.level, "local signaling complete",
					sipforge.LogString("component", "transaction"),
					sipforge.LogString("endpoint", "fixture"),
					sipforge.LogString("operation", "complete"),
					sipforge.LogBool("complete", true),
					sipforge.LogInt64("delta", -9),
					sipforge.LogUint64("count", 1<<63+7),
					sipforge.LogDuration("elapsed", 125*time.Microsecond),
					sipforge.LogErrorCategory("error", "transport-write"),
					sipforge.LogString("trace_id", "00112233445566778899aabbccddeeff"),
					sipforge.LogString("span_id", "0102030405060708"),
					sipforge.LogString("trace_flags", "01"),
				)
			}
			wire := out.String()
			if !strings.HasSuffix(wire, "\n") {
				t.Fatalf("missing JSON record boundary in %q", wire)
			}
			lines := strings.Split(strings.TrimSuffix(wire, "\n"), "\n")
			if len(lines) != len(levels)-i {
				t.Fatalf("got %d JSON records, want %d", len(lines), len(levels)-i)
			}
			for j, line := range lines {
				decoder := json.NewDecoder(strings.NewReader(line))
				decoder.UseNumber()
				var got map[string]any
				if err := decoder.Decode(&got); err != nil {
					t.Fatalf("record %q: %v", line, err)
				}
				want := map[string]any{
					"level": levels[i+j].name, "msg": "local signaling complete",
					"component": "transaction", "endpoint": "fixture", "operation": "complete",
					"complete": true, "delta": json.Number("-9"), "count": json.Number("9223372036854775815"),
					"elapsed": json.Number("125000"), "error": "transport-write",
					"trace_id": "00112233445566778899aabbccddeeff", "span_id": "0102030405060708", "trace_flags": "01",
				}
				for key, value := range want {
					if got[key] != value {
						t.Errorf("%s = %#v, want %#v", key, got[key], value)
					}
				}
				if len(got) != len(want)+1 {
					t.Errorf("unexpected fields in %s", line)
				}
				stamp, ok := got["time"].(string)
				if !ok {
					t.Fatalf("time = %#v", got["time"])
				}
				instant, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil || !strings.HasSuffix(stamp, "Z") || instant.IsZero() {
					t.Fatalf("invalid UTC record time %q: %v", stamp, err)
				}
			}
		})
	}
}

func TestAdapterExtractsCurrentChildSpan(t *testing.T) {
	var traceID trace.TraceID
	var parentID, childID trace.SpanID
	if _, err := hex.Decode(traceID[:], []byte("00112233445566778899aabbccddeeff")); err != nil {
		t.Fatal(err)
	}
	copy(parentID[:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	copy(childID[:], []byte{0xab, 0xcd, 0xef, 4, 5, 6, 7, 8})
	backend := zerolog.Backend()
	parent := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: parentID,
	}))
	child := trace.ContextWithSpanContext(parent, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: childID, TraceFlags: trace.FlagsSampled,
	}))
	invalid := trace.ContextWithSpanContext(child, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, TraceFlags: trace.FlagsSampled,
	}))
	for _, test := range []struct {
		name string
		ctx  context.Context
		want sipforge.LogTraceContext
	}{
		{"parent", parent, sipforge.LogTraceContext{
			Valid: true, TraceID: "00112233445566778899aabbccddeeff", SpanID: "0102030405060708", TraceFlags: "00",
		}},
		{"child", child, sipforge.LogTraceContext{
			Valid: true, TraceID: "00112233445566778899aabbccddeeff", SpanID: "abcdef0405060708", TraceFlags: "01",
		}},
		{"invalid child", invalid, sipforge.LogTraceContext{}},
		{"absent", t.Context(), sipforge.LogTraceContext{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := backend.TraceContext(test.ctx); got != test.want {
				t.Errorf("trace = %+v, want %+v", got, test.want)
			}
		})
	}
}

type adapterWriter struct {
	write  func([]byte) (int, error)
	closed atomic.Bool
}

func (w *adapterWriter) Write(p []byte) (int, error) { return w.write(p) }
func (w *adapterWriter) Close() error {
	w.closed.Store(true)
	return nil
}

func TestAdapterSerializesConcurrentWrites(t *testing.T) {
	const packets = 64
	var active, overlapped atomic.Bool
	var out bytes.Buffer
	w := &adapterWriter{write: func(p []byte) (int, error) {
		if !active.CompareAndSwap(false, true) {
			overlapped.Store(true)
			return 0, errors.New("concurrent write")
		}
		defer active.Store(false)
		return out.Write(p)
	}}
	backend := zerolog.Backend()
	sink, err := backend.NewLoggingSink(sipforge.LoggingConfig{Backend: backend, Output: w})
	if err != nil {
		t.Fatal(err)
	}
	var start sync.WaitGroup
	start.Add(1)
	var workers sync.WaitGroup
	for i := range packets {
		workers.Go(func() {
			start.Wait()
			sink.Log(sipforge.LogInfo, "concurrent event", sipforge.LogInt64("index", int64(i)))
		})
	}
	start.Done()
	workers.Wait()
	if overlapped.Load() {
		t.Error("writer calls overlapped")
	}
	indexes := make(map[int]bool, packets)
	decoder := json.NewDecoder(bytes.NewReader(out.Bytes()))
	for {
		var entry struct {
			Index int `json:"index"`
		}
		err := decoder.Decode(&entry)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || indexes[entry.Index] || entry.Index < 0 || entry.Index >= packets {
			t.Fatalf("unexpected record index %d, error %v", entry.Index, err)
		}
		indexes[entry.Index] = true
	}
	if len(indexes) != packets {
		t.Fatalf("wrote %d unique records, want %d", len(indexes), packets)
	}
}

func TestAdapterWriterFailuresAreObservational(t *testing.T) {
	for _, test := range []struct {
		name string
		fail func([]byte) (int, error)
	}{
		{"error", func([]byte) (int, error) { return 0, errors.New("sink-canary") }},
		{"short", func(p []byte) (int, error) { return len(p) - 1, nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var writes atomic.Int64
			writer := &adapterWriter{write: func(p []byte) (int, error) {
				writes.Add(1)
				return test.fail(p)
			}}
			e, err := sipforge.NewEndpoint(sipforge.Config{
				Name:    fmt.Sprintf("logging-%s", test.name),
				Logging: sipforge.LoggingConfig{Backend: zerolog.Backend(), Output: writer},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if got := writes.Load(); got != 2 || writer.closed.Load() {
				t.Fatalf("writer calls = %d, closed = %t; want one startup, one closure and caller ownership", got, writer.closed.Load())
			}
		})
	}
}

func TestAdapterWriterFailurePreservesUDPCompletion(t *testing.T) {
	var writes atomic.Int64
	writer := &adapterWriter{write: func([]byte) (int, error) {
		writes.Add(1)
		return 0, errors.New("observer-only sink failure")
	}}
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		Logging: sipforge.LoggingConfig{
			Backend: zerolog.Backend(), Output: writer, Level: sipforge.LogDebug,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	local := netip.MustParseAddrPort("127.0.0.1:0")
	selected, err := endpoint.StartUDP(local, sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Release()
	peer, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(local))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := endpoint.NewRequest(sipforge.RequestSpec{
		Method: method, TargetText: []byte("sip:" + peer.LocalAddr().String()),
		FromText: []byte("<sip:sender@example.test>"), ToText: []byte("<sip:recipient@example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	completion := make(chan sipforge.StatelessResult, 1)
	_, _, err = endpoint.SendRequest(t.Context(), out, sipforge.StatelessOptions{Transport: selected},
		func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
			completion <- result
			return false
		})
	if err != nil {
		t.Fatal(err)
	}
	var packet [2048]byte
	n, _, err := peer.ReadFromUDPAddrPort(packet[:])
	if err != nil || n <= 0 {
		t.Fatalf("read a local SIP packet: %d bytes, %v", n, err)
	}
	select {
	case got := <-completion:
		if got.Err != nil || got.Count != n {
			t.Fatalf("UDP completion = %+v, want successful %d-byte write", got, n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("UDP completion was lost")
	}
	if got := writes.Load(); got < 2 {
		t.Fatalf("configured failing writer attempted only %d writes", got)
	}
}
