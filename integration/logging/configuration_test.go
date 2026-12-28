package logging_test

import (
	"errors"
	"io"
	"testing"

	"github.com/sipforge/sipforge-go"
)

func TestStructuredLoggingInvalidEndpointConfiguration(t *testing.T) {
	failure := errors.New("logging sink construction rejected")
	for _, test := range []struct {
		name      string
		level     sipforge.LogLevel
		writer    io.Writer
		createErr error
		wantCall  int64
	}{
		{"missing output", sipforge.LogInfo, nil, nil, 0},
		{"invalid level", sipforge.LogLevel(127), io.Discard, nil, 0},
		{"sink construction failure", sipforge.LogInfo, io.Discard, failure, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			sink := new(loggingTestSink)
			backend := &loggingTestBackend{sink: sink, err: test.createErr}
			e, err := sipforge.NewEndpoint(sipforge.Config{Logging: sipforge.LoggingConfig{
				Backend: backend, Output: test.writer, Level: test.level,
			}})
			if e != nil {
				_ = e.Close()
				t.Fatal("invalid configuration started an endpoint")
			}
			if err == nil || test.createErr != nil && (!errors.Is(err, test.createErr) || err == test.createErr) { //nolint:errorlint // The constructor must wrap the backend failure.
				t.Fatalf("configuration error = %v, want wrapped %v", err, test.createErr)
			}
			if got := backend.calls.Load(); got != test.wantCall || len(sink.snapshot()) != 0 {
				t.Fatalf("constructor calls = %d, want %d; endpoint must emit no startup record", got, test.wantCall)
			}
		})
	}
}
