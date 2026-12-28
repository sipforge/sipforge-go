package endpoint

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/sipforge/sipforge-go/sip"
)

func TestSendContextIndependentReferencesOutliveEndpoint(t *testing.T) {
	e := newEndpointTest(t, Config{})
	defer e.Close()
	out := preparationSend(t, e, preparationRequest(t))
	shared := out.shared
	m := out.Message()
	retained := out.Retain()
	if retained == nil || retained == out || retained.Message() != m {
		t.Fatalf("Retain = %v; want an independent handle to the same message", retained)
	}
	out.Release()
	if out.Message() != nil || out.Retain() != nil || retained.Message() != m || shared.message != m {
		t.Fatal("releasing the first handle retired the sibling or left the released handle live")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	h := preparationHeader(t, "X-After-Shutdown", []byte("still editable"))
	if err := retained.Message().AppendHeader(h); err != nil {
		t.Fatal(err)
	}
	if _, got, ok := retained.Message().FindHeaderByName([]byte("X-After-Shutdown"), nil, 0); !ok || string(got.Value()) != "still editable" {
		t.Fatalf("detached prepared message edit = %q, %t", got.Value(), ok)
	}
	retained.Release()
	if shared.message != nil || retained.Message() != nil || retained.Retain() != nil {
		t.Fatal("final reference release did not clear message storage")
	}
}

func TestEndpointRejectsOversizedReferenceStackConfiguration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, err := NewEndpoint(Config{Name: "diagnostic-limit", ReferenceDiagnostics: &ReferenceDiagnosticsOptions{
			MaxEntries: 1,
			StackDepth: math.MaxInt,
		}})
		if e != nil {
			_ = e.Close()
		}
		var configErr *EndpointError
		if e != nil || !errors.As(err, &configErr) || !strings.Contains(configErr.Op, "reference diagnostics") ||
			configErr.Err == nil || !errors.Is(err, configErr.Err) {
			t.Fatalf("oversized reference stack configuration = endpoint %v, error %v", e, err)
		}
	})
}

func releasePreparedAndCatch(out *SendContext) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	out.Release()
	return panicked
}

func TestSendContextDiagnosticBudgetsPreserveOwnershipTrap(t *testing.T) {
	for _, tc := range []struct {
		name       string
		limit      int
		wantLogged int
		wantOmit   int
	}{
		{"zero", 0, 0, 2},
		{"full", 1, 1, 1},
		{"spare", 3, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reports []ReferenceReport
			e := newEndpointTest(t, Config{ReferenceDiagnostics: &ReferenceDiagnosticsOptions{
				MaxEntries: tc.limit,
				StackDepth: 3,
				Report:     func(report ReferenceReport) { reports = append(reports, report) },
			}})
			defer e.Close()
			out := preparationSend(t, e, preparationRequest(t))
			retained, released := out.Retain(), out.Retain()
			if retained == nil || released == nil {
				t.Fatal("diagnostic capacity affected actual ownership")
			}
			shared := out.shared
			start := make(chan struct{})
			results := make(chan bool, 2)
			for range 2 {
				go func() {
					<-start
					results <- releasePreparedAndCatch(released)
				}()
			}
			close(start)
			first, second := endpointAwait(t, results), endpointAwait(t, results)
			if first == second || out.Message() == nil || retained.Message() != out.Message() {
				t.Fatalf("concurrent release results = (%t, %t), surviving sibling = %v", first, second, retained.Message())
			}
			if err := e.Close(); err != nil || len(reports) != 1 {
				t.Fatalf("close = %v, reports = %v", err, reports)
			}
			report := reports[0]
			if report.Omitted != tc.wantOmit || len(report.References) != tc.wantLogged {
				t.Fatalf("report with budget %d contains %d records and %d omitted; want %d records and %d omitted",
					tc.limit, len(report.References), report.Omitted, tc.wantLogged, tc.wantOmit)
			}
			var seenID, generation uint64
			for i, record := range report.References {
				if record.Kind != "send" || record.Owner == "" || record.Generation == 0 || record.ID == 0 ||
					len(record.Stack) == 0 || len(record.Stack) > 3 {
					t.Fatalf("record %d is missing bounded ownership information: %+v", i, record)
				}
				if i == 0 {
					seenID, generation = record.ID, record.Generation
				} else if record.ID == seenID || record.Generation != generation {
					t.Fatalf("retained record lost resource identity or reused acquisition ID: %+v", record)
				}
			}
			if !releasePreparedAndCatch(released) {
				t.Fatal("retiring endpoint disabled the repeated-release trap")
			}
			out.Release()
			retained.Release()
			if shared.message != nil || len(report.References) != tc.wantLogged || report.Omitted != tc.wantOmit {
				t.Fatal("final releases did not clear message or changed the close snapshot")
			}
			if err := e.Close(); err != nil || len(reports) != 1 {
				t.Fatalf("repeated close = %v, reports = %d", err, len(reports))
			}
		})
	}
}

func TestSendContextDiagnosticReportReentersClosedEndpoint(t *testing.T) {
	var e *Endpoint
	var kept *SendContext
	var order []string
	reports := make(chan ReferenceReport, 1)
	e = newEndpointTest(t, Config{Name: "reentrant", ReferenceDiagnostics: &ReferenceDiagnosticsOptions{
		MaxEntries: 3,
		Report: func(report ReferenceReport) {
			order = append(order, "report")
			if e.Name() != "reentrant" || e.Parser() != nil {
				t.Error("report ran before the endpoint stopped parser admission")
			}
			if err := e.AddCapabilities(sip.HeaderSupported, []byte("late")); !errors.Is(err, ErrEndpointClosed) {
				t.Errorf("report's reentrant capability update = %v", err)
			}
			borrow := kept.Retain()
			if borrow == nil || borrow.Message() != kept.Message() {
				t.Error("report could not retain an independently owned reference")
			} else {
				borrow.Release()
			}
			reports <- report
		},
	}})
	kept = preparationSend(t, e, preparationRequest(t))
	defer kept.Release()
	if _, err := e.RegisterModule(Module{Name: "retire", Unload: func(*Endpoint) error {
		order = append(order, "unload")
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	if err := e.RegisterExit(func(*Endpoint) { order = append(order, "exit") }); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	report := endpointAwait(t, reports)
	if err := endpointAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"unload", "report", "exit"}) || len(report.References) != 1 || report.Omitted != 0 {
		t.Fatalf("report order = %q, snapshot = %+v", order, report)
	}
}
