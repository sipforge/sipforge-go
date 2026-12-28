package recording_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/recording"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRecordingSnapshotUpdatePreservesMetadataOn491Retry(t *testing.T) {
	logs := &recDiagnostics{changed: make(chan struct{}, 1)}
	endpoint, native := recEndpoint(t, sipforge.LoggingConfig{Backend: logs, Level: sipforge.LogDebug, Output: io.Discard})
	responses := make(chan int, 2)
	peer := recOpenUpdatePeer(t, endpoint, native, recording.UpdateOptions{}, invite.SessionOptions{
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			info := tx.Info()
			if info.Role == sipforge.TransactionClient && string(info.Method.Token()) == "UPDATE" &&
				event.Kind == sipforge.TransactionReceive && event.StatusCode >= 200 {
				responses <- event.StatusCode
			}
		},
	})
	const reason = "restore baseline after <restart> & reconnect"
	request, err := peer.session.PrepareSnapshotRequest(reason)
	if err != nil {
		t.Fatal(err)
	}
	expected := bytes.Clone(request.Message().Body().Bytes())
	trace := sipforge.LogTraceContext{TraceID: "447700112233445566778899aabbccdd", SpanID: "44221100ffeeddcc", TraceFlags: "01", Valid: true}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), recTraceKey{}, trace))
	defer cancel()
	if err := peer.session.SendUpdate(ctx, request, invite.UpdateOptions{RetryOn491: true}); err != nil {
		request.Release()
		t.Fatal(err)
	}
	reply := func(message *sip.Message, code int) {
		peer.send(t, fmt.Appendf(nil, "SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\n"+
			"Call-ID: %s\r\nCSeq: %s\r\nContact: <%s>;+sip.src\r\nContent-Length: 0\r\n\r\n",
			code, sip.DefaultReasonPhrase(code), recField(message, "Via"), recField(message, "From"), recField(message, "To"),
			peer.callID, recField(message, "CSeq"), peer.ownContact))
		if got := recAwait(t, responses); got != code {
			t.Fatalf("UPDATE transaction received %d, want %d", got, code)
		}
	}
	check := func(message *sip.Message) (uint32, string) {
		t.Helper()
		if string(message.Method().Token()) != "UPDATE" || recField(message, "Call-ID") != peer.callID ||
			!strings.HasSuffix(recField(message, "Contact"), ">;+sip.srs") {
			t.Fatalf("expected an in-dialog UPDATE with the SRS Contact: %q, %q, %q",
				message.Method().Token(), recField(message, "Call-ID"), recField(message, "Contact"))
		}
		if got := recField(message, "Content-Type"); got != "application/rs-metadata+xml" {
			t.Fatalf("UPDATE Content-Type = %q", got)
		}
		if got := recField(message, "Content-Disposition"); got != "recording-session" {
			t.Fatalf("UPDATE Content-Disposition = %q", got)
		}
		body := message.Body().Bytes()
		if !bytes.Equal(body, expected) {
			t.Fatalf("UPDATE metadata bytes = %q, want %q", body, expected)
		}
		if got, err := recording.ParseSnapshotRequest(body); err != nil || got != reason {
			t.Fatalf("UPDATE snapshot reason = %q, err = %v", got, err)
		}
		_, cseq, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
		sequence, method, ok := cseq.CSeq()
		if !ok || string(method.Token()) != "UPDATE" {
			t.Fatalf("UPDATE CSeq = %q", cseq.Value())
		}
		_, via, _ := message.FindHeaderByType(sip.HeaderVia, 0)
		hop, _ := via.Via()
		branch, ok := hop.Branch()
		if !ok || len(branch) == 0 {
			t.Fatalf("UPDATE Via has no branch: %q", via.Value())
		}
		return sequence, string(branch)
	}

	first := recPeerMessage(t, peer.conn, false)
	firstSeq, firstBranch := check(first)
	reply(first, 491)
	cancel()
	second := recPeerMessage(t, peer.conn, false)
	secondSeq, secondBranch := check(second)
	if secondSeq != firstSeq+1 || secondBranch == firstBranch {
		t.Fatalf("retry transaction moved from (%d, %q) to (%d, %q)", firstSeq, firstBranch, secondSeq, secondBranch)
	}
	for _, field := range []string{"From", "To", "Contact"} {
		if recField(first, field) != recField(second, field) {
			t.Fatalf("retry changed %s", field)
		}
	}
	reply(second, 200)
	recUnchangedDescriptions(t, peer.session)
	deadline := time.NewTimer(recWait)
	defer deadline.Stop()
	for {
		for _, record := range logs.snapshot() {
			if record.text("operation") == "complete" && record.text("component") == "transaction" &&
				record.text("method") == "UPDATE" && record.text("role") == "client" && record.status() == 200 {
				if record.text("trace_id") != trace.TraceID || record.text("span_id") != trace.SpanID {
					t.Fatalf("restored UPDATE lost its caller trace: %+v", record)
				}
				return
			}
		}
		select {
		case <-logs.changed:
		case <-deadline.C:
			t.Fatal("no retry completion diagnostic")
		}
	}
}
