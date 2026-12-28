package endpoint

import (
	"sync"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestSIPRECActivationIsEndpointLocalAndLoggedOnce(t *testing.T) {
	active, logs := newLoggingIntegrationEndpoint(t, "siprec-active")
	ordinary, otherLogs := newLoggingIntegrationEndpoint(t, "siprec-ordinary")
	tag := []byte("siprec")
	if active.HasCapability(sip.HeaderSupported, tag) || ordinary.HasCapability(sip.HeaderSupported, tag) {
		t.Fatal("an endpoint advertised siprec before activation")
	}
	var workers sync.WaitGroup
	errs := make(chan error, 8)
	for range cap(errs) {
		workers.Go(func() {
			errs <- active.EnableSIPREC()
		})
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !active.HasCapability(sip.HeaderSupported, tag) || ordinary.HasCapability(sip.HeaderSupported, tag) {
		t.Fatal("activation changed the wrong endpoint's Supported list")
	}
	activation := loggingOperation("recording", "enable")
	count := 0
	for _, record := range logs.snapshot() {
		if activation(record) {
			count++
			if record.level != LogInfo || record.has("trace_id") {
				t.Fatalf("recording activation diagnostic = %+v", record)
			}
		}
	}
	if count != 1 {
		t.Fatalf("recording activation diagnostics = %d, want 1", count)
	}
	for _, record := range otherLogs.snapshot() {
		if activation(record) {
			t.Fatalf("unconfigured endpoint logged recording activation: %+v", record)
		}
	}
}
