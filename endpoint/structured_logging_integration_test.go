package endpoint

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func newLoggingIntegrationEndpoint(t *testing.T, name string) (*Endpoint, *loggingTestSink) {
	t.Helper()
	sink := &loggingTestSink{wake: make(chan struct{}, 1)}
	e := newEndpointTest(t, Config{
		Name: name, EnableTransactions: true,
		Logging: LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	t.Cleanup(func() { _ = e.Close() })
	return e, sink
}

func loggingOperation(component, operation string) func(loggingTestRecord) bool {
	return func(record loggingTestRecord) bool {
		return record.text("component") == component && record.text("operation") == operation
	}
}

func TestStructuredLoggingInviteCompletesAndEstablishesDialog(t *testing.T) {
	e, logs := newLoggingIntegrationEndpoint(t, "logging-invite-dialog")
	peer := newInviteClientTestPeer(t, e, false)
	dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText:   []byte("<sip:sender@example.test>"),
		RemoteText:  []byte("<sip:recipient@example.test>"),
		ContactText: []byte("<sip:sender@device.example.test>"),
	})
	invite := sendDialogIdentityInvite(t, dialog, peer)
	const tag = "logging-invite-remote-tag-canary"
	dialogIdentityReply{status: 200, tag: tag, contact: "sip:recipient@contact.example.test"}.send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key,
		TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	ack, err := dialog.PrepareSuccessACK(invite.tx)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(ack)
	result, pending, err := dialog.SendSuccessACK(t.Context(), ack, peer.transport, peer.address, nil)
	if err != nil || pending || result.Err != nil {
		t.Fatalf("send ACK = %+v, %t, %v", result, pending, err)
	}
	if got := parseInviteACKFixture(t, peer.read()).Method().Kind(); got != sip.MethodAck {
		t.Fatalf("expected successful INVITE acknowledgement, got method %v", got)
	}
	snapshot := dialog.Info()
	if snapshot.State != DialogConfirmed || snapshot.Key.RemoteTag != tag || snapshot.Key.CallID == "" {
		t.Fatalf("confirmed dialog snapshot = %+v", snapshot)
	}
	logs.await(t, "INVITE success at Debug", func(record loggingTestRecord) bool {
		status, ok := record.integer("status_code")
		return record.level == LogDebug && loggingOperation("transaction", "complete")(record) &&
			record.message == "SIP transaction completed" && ok && status == 200
	})
	logs.await(t, "dialog establishment", func(record loggingTestRecord) bool {
		return record.level == LogDebug && loggingOperation("dialog", "establish")(record) &&
			record.message == "SIP dialog established"
	})
	requireLogExcludesCanaries(t, logs.snapshot(), snapshot.Key.CallID, snapshot.Key.LocalTag, snapshot.Key.RemoteTag)
}

func TestStructuredLoggingTCPFramingAndTLSVerificationFailures(t *testing.T) {
	t.Run("bad TCP frame", func(t *testing.T) {
		e, logs := newLoggingIntegrationEndpoint(t, "logging-tcp")
		listener, err := e.StartTCP(tcpEndpointTestBind, TCPListenerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var dialer net.Dialer
		peer, err := dialer.DialContext(t.Context(), "tcp", listener.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		if err := peer.SetWriteDeadline(time.Now().Add(endpointTestWait)); err != nil {
			t.Fatal(err)
		}
		const bad = "logging-bad-framing-canary"
		if _, err := io.WriteString(peer, "OPTIONS sip:receiver@example.test SIP/2.0\r\n"+
			"Content-Length: "+bad+"\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		logs.await(t, "TCP listener lifecycle", func(record loggingTestRecord) bool {
			return record.level == LogInfo && loggingOperation("transport", "listen")(record) &&
				record.text("transport") == "TCP"
		})
		logs.await(t, "TCP framing rejection", func(record loggingTestRecord) bool {
			return record.level == LogDebug && loggingOperation("sip", "frame")(record) &&
				record.message == "SIP frame rejected"
		})
		requireLogExcludesCanaries(t, logs.snapshot(), bad)
	})
	t.Run("TLS verification", func(t *testing.T) {
		server, serverLogs := newLoggingIntegrationEndpoint(t, "logging-tls-server")
		client, clientLogs := newLoggingIntegrationEndpoint(t, "logging-tls-client")
		authority := newSIPTLSAuthority(t, "logging fixture CA")
		certificate := authority.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
		options := sipTLSVersionOptions(tls.VersionTLS12)
		serverOptions := TLSServerOptions{TLSOptions: options, Certificate: certificate}
		listener := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions})
		states := make(chan sipTLSStateObservation, 8)
		startEndpointTLSTest(t, client, tcpEndpointTestBind,
			TLSListenerOptions{Server: serverOptions, StateHandler: observeSIPTLSState(states)})
		const reference = "logging-tls-reference-canary.invalid"
		policy := sipTLSClientPolicy(t, authority, TLSClientOptions{TLSOptions: options, ExpectedIdentity: reference})
		out, err := client.AcquireTLS(listener.LocalAddr(), TLSAcquireOptions{Policy: policy})
		if err != nil {
			t.Fatal(err)
		}
		defer out.Release()
		failed := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
		if failed.tls.Established || failed.tls.Verification != TLSVerificationIdentity {
			t.Fatalf("TLS verification state = %+v", failed.tls)
		}
		clientLogs.await(t, "TLS listener lifecycle", func(record loggingTestRecord) bool {
			return record.level == LogInfo && loggingOperation("transport", "listen")(record) &&
				record.text("transport") == "TLS"
		})
		match := func(record loggingTestRecord) bool {
			return record.level == LogWarn && loggingOperation("tls", "handshake")(record) &&
				record.message == "TLS verification failed"
		}
		record := clientLogs.await(t, "single classified TLS verification failure", match)
		if record.text("error") == "" {
			t.Fatal("TLS verification produced no classified error")
		}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, record := range clientLogs.snapshot() {
			if match(record) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("one TLS verification failure produced %d records", count)
		}
		requireLogExcludesCanaries(t, clientLogs.snapshot(), reference)
		requireLogExcludesCanaries(t, serverLogs.snapshot(), reference)
	})
}

func requireLogExcludesCanaries(t *testing.T, records []loggingTestRecord, canaries ...string) {
	t.Helper()
	for _, record := range records {
		for _, canary := range canaries {
			if strings.Contains(record.message, canary) || slices.ContainsFunc(record.fields, func(field LogField) bool {
				return strings.Contains(field.Key(), canary) || strings.Contains(field.StringValue(), canary)
			}) {
				t.Errorf("log record leaked %q: %+v", canary, record)
			}
		}
		for _, key := range []string{"call_id", "branch", "local_tag", "remote_tag", "request_uri", "peer", "authorization", "body"} {
			if record.has(key) {
				t.Errorf("unexpected sensitive field %q on record %+v", key, record)
			}
		}
	}
}
