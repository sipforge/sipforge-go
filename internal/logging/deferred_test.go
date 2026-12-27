package logging

import (
	"context"
	"strings"
	"testing"
)

type deferredTestSink struct {
	enabled int
	count   int
	first   Field
}

func (s *deferredTestSink) Enabled(Level) bool {
	s.enabled++
	return true
}

func (s *deferredTestSink) Log(_ Level, _ string, fields ...Field) {
	if s.count == 0 {
		for _, field := range fields {
			if field.Key() == "outcome" {
				s.first = field
				break
			}
		}
	}
	s.count++
}

func TestDeferredBoundsRecordsAndReleasesAStableSnapshot(t *testing.T) {
	sink := new(deferredTestSink)
	logger := Logger{state: &loggerState{sink: sink, level: Debug}}
	batch := new(Deferred)
	trace := TraceContext{
		TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), TraceFlags: "01", Valid: true,
	}
	ctx := WithDeferred(WithCapturedTrace(context.Background(), trace), batch)
	if DeferredFrom(ctx) != batch || CapturedTrace(ctx) != trace {
		t.Fatal("owned diagnostic context lost its batch or trace")
	}
	fields := []Field{String("outcome", "cached")}
	batch.LogCaptured(logger, trace, Debug, "dns", "cache_hit", "DNS subscription completed", fields...)
	fields[0] = String("outcome", "replaced")
	for range maxDeferredRecords {
		batch.LogCaptured(logger, trace, Debug, "dns", "cache_hit", "DNS subscription completed")
	}
	if sink.enabled != 0 || sink.count != 0 {
		t.Fatalf("batch consulted sink before release: %+v", sink)
	}
	batch.Release()
	batch.Release()
	if sink.count != maxDeferredRecords || sink.first.StringValue() != "cached" {
		t.Fatalf("release count = %d, first record = %v", sink.count, sink.first)
	}
	batch.LogCaptured(logger, trace, Debug, "dns", "query_complete", "DNS subscription completed")
	if sink.count != maxDeferredRecords+1 {
		t.Fatalf("released batch failed to emit: %d", sink.count)
	}
}
