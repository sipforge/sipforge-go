package endpoint

import (
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/transaction"
)

func TestTransactionDiagnosticPriorityPreservesTerminalEvidence(t *testing.T) {
	var diagnostics transactionDiagnostics
	for sequence := uint64(1); sequence <= 8; sequence++ {
		diagnostics.appendDiagnostic(transactionDiagnostic{
			sequence: sequence, component: "dialog", operation: "terminate",
			level: LogDebug, message: "SIP dialog terminated",
		})
	}
	diagnostics.appendDiagnostic(transactionDiagnostic{
		sequence: 9, component: "transaction", operation: "complete", terminal: true,
		level: LogDebug, message: "SIP transaction completed", status: 486,
	})
	diagnostics.appendDiagnostic(transactionDiagnostic{
		sequence: 10, component: "routing", operation: "locate",
		level: LogWarn, message: "SIP location failed", category: "capacity",
	})
	diagnostics.appendDiagnostic(transactionDiagnostic{
		sequence: 11, component: "transaction", operation: "complete", terminal: true,
		level: LogError, message: "SIP transaction failed", category: "local_failure",
	})
	diagnostics.appendDiagnostic(transactionDiagnostic{
		sequence: 12, component: "transaction", operation: "replay",
		level: LogDebug, message: "SIP transaction response replayed",
	})
	var sequences []uint64
	for _, entry := range diagnostics.events {
		sequences = append(sequences, entry.sequence)
	}
	want := []uint64{4, 5, 6, 7, 8, 9, 10, 11}
	if !slices.Equal(sequences, want) {
		t.Fatalf("diagnostic sequences = %v, want %v", sequences, want)
	}
}

func TestTransactionDiagnosticChildLanePreservesDistinctMethodAndTrace(t *testing.T) {
	endpoint, sink := newLoggingIntegrationEndpoint(t, "logging-child-lane")
	parent := &transactionRecord{endpoint: endpoint, Transaction: transaction.Transaction{Identity: transactionIdentity{Key: transactionFixtureKey(t, TransactionClient, "INVITE", "fixture")}}}
	child := &transactionRecord{endpoint: endpoint, Transaction: transaction.Transaction{Identity: transactionIdentity{Key: transactionFixtureKey(t, TransactionClient, "CANCEL", "fixture")}}}
	endpoint.mu.Lock()
	parentHold := parent.claimEventLaneLocked()
	childHold := child.claimEventLaneLocked()
	endpoint.mu.Unlock()
	parentTrace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingParentSpanID, TraceFlags: "01", Valid: true}
	childTrace := LogTraceContext{TraceID: loggingParentTraceID, SpanID: loggingChildSpanID, TraceFlags: "00", Valid: true}
	parent.setDiagnosticTrace(parentTrace)
	child.setDiagnosticTrace(childTrace)
	change := TransactionEvent{Kind: TransactionTransmit, Previous: TransactionNull, State: TransactionCalling}
	parent.recordTransactionDiagnostic(change)
	child.recordTransactionDiagnostic(change)
	child.releaseEventLaneTo(childHold, parent)
	for _, record := range sink.snapshot() {
		if record.text("method") == "CANCEL" {
			parent.releaseEventLane(parentHold)
			t.Fatal("CANCEL record was written while the INVITE still owned its lane")
		}
	}
	parent.releaseEventLane(parentHold)
	invite := sink.await(t, "released INVITE record", func(record loggingTestRecord) bool {
		return record.text("method") == "INVITE"
	})
	requireLoggingTrace(t, invite, parentTrace)
	cancel := sink.await(t, "released CANCEL record", func(record loggingTestRecord) bool {
		return record.text("method") == "CANCEL"
	})
	requireLoggingTrace(t, cancel, childTrace)
}
