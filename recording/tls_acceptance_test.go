package recording_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/recording"
)

type recTraceKey struct{}

type recDiagnostic struct {
	level   sipforge.LogLevel
	message string
	fields  []sipforge.LogField
}

func TestRecordingTLS12RequiredClientCertificateRejectsUnauthenticatedPeer(t *testing.T) {
	logs := &recDiagnostics{changed: make(chan struct{}, 1)}
	server, native := recEndpoint(t, sipforge.LoggingConfig{Backend: logs, Output: io.Discard, Level: sipforge.LogDebug})
	if _, err := recording.Register(native, recording.VerifyOptions{RequireRecording: true}); err != nil {
		t.Fatal(err)
	}
	pool, cert, _ := recTLSCredentials(t)
	failed := make(chan sipforge.TLSAcceptFailure, 1)
	connected := make(chan struct{}, 1)
	listener, err := server.StartTLS(recLoopback, sipforge.TLSListenerOptions{
		Server: sipforge.TLSServerOptions{
			TLSOptions:  sipforge.TLSOptions{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12},
			Certificate: cert, ClientRoots: pool, RequireClientCertificate: true,
		},
		AcceptFailed: func(failure sipforge.TLSAcceptFailure) { failed <- failure },
		StateHandler: func(_ *sipforge.Transport, event sipforge.TransportStateEvent) {
			if event == sipforge.TransportStateConnected {
				connected <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dialer := net.Dialer{Timeout: recWait}
	conn, err := tls.DialWithDialer(&dialer, "tcp4", listener.LocalAddr().String(), &tls.Config{
		RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
	})
	if err == nil {
		_ = conn.Close()
		t.Fatal("SIPREC listener accepted TLS 1.2 without the required client certificate")
	}
	refused := recAwait(t, failed)
	var trust *sipforge.TLSVerificationError
	if refused.Info.Established || refused.Info.Role != sipforge.TLSRoleServer || refused.Info.PeerCertificate != nil ||
		!errors.As(refused.Err, &trust) || trust.Status != sipforge.TLSVerificationTrust {
		t.Fatalf("server did not report missing client trust: %+v, %v", refused.Info, refused.Err)
	}
	select {
	case <-connected:
		t.Fatal("unauthenticated handshake published a connected SIP transport")
	default:
	}
	report := logs.wait(t, "tls", "handshake")
	if report.level != sipforge.LogWarn || report.message != "TLS verification failed" || report.text("error") != "tls_verification" {
		t.Fatalf("required client certificate refusal diagnostic = %+v", report)
	}
}

func (item recDiagnostic) text(key string) string {
	for _, field := range item.fields {
		if field.Key() == key {
			return field.StringValue()
		}
	}
	return ""
}

func (item recDiagnostic) status() int64 {
	for _, field := range item.fields {
		if field.Key() == "status_code" {
			return field.Int64Value()
		}
	}
	return 0
}

type recDiagnostics struct {
	mu      sync.Mutex
	records []recDiagnostic
	changed chan struct{}
}

func (sink *recDiagnostics) NewLoggingSink(sipforge.LoggingConfig) (sipforge.LoggingSink, error) {
	return sink, nil
}

func (*recDiagnostics) TraceContext(ctx context.Context) sipforge.LogTraceContext {
	trace, _ := ctx.Value(recTraceKey{}).(sipforge.LogTraceContext)
	return trace
}

func (*recDiagnostics) Enabled(sipforge.LogLevel) bool { return true }

func (sink *recDiagnostics) Log(level sipforge.LogLevel, message string, fields ...sipforge.LogField) {
	sink.mu.Lock()
	sink.records = append(sink.records, recDiagnostic{level, message, append([]sipforge.LogField(nil), fields...)})
	sink.mu.Unlock()
	select {
	case sink.changed <- struct{}{}:
	default:
	}
}

func (sink *recDiagnostics) snapshot() []recDiagnostic {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return append([]recDiagnostic(nil), sink.records...)
}

func (sink *recDiagnostics) wait(t *testing.T, component, operation string) recDiagnostic {
	t.Helper()
	deadline := time.NewTimer(recWait)
	defer deadline.Stop()
	for {
		for _, record := range sink.snapshot() {
			if record.text("component") == component && record.text("operation") == operation {
				return record
			}
		}
		select {
		case <-sink.changed:
		case <-deadline.C:
			t.Fatalf("no diagnostic for %s/%s", component, operation)
			return recDiagnostic{}
		}
	}
}

func recTLSCredentials(t *testing.T) (*x509.CertPool, tls.Certificate, tls.Certificate) {
	t.Helper()
	generate := func() *ecdsa.PrivateKey {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	create := func(template, parent *x509.Certificate, public *ecdsa.PublicKey, signer *ecdsa.PrivateKey) *x509.Certificate {
		t.Helper()
		der, err := x509.CreateCertificate(rand.Reader, template, parent, public, signer)
		if err != nil {
			t.Fatal(err)
		}
		result, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	now := time.Now()
	rootKey := generate()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "recording fixture certificate authority"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
	}
	root := create(template, template, &rootKey.PublicKey, rootKey)
	pool := x509.NewCertPool()
	pool.AddCert(root)
	issue := func(serial int64, name string, usage x509.ExtKeyUsage) tls.Certificate {
		key := generate()
		leaf := create(&x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: root.NotBefore, NotAfter: root.NotAfter,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		}, root, &key.PublicKey, rootKey)
		return tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}
	}
	return pool, issue(2, "recording-server-identity-canary", x509.ExtKeyUsageServerAuth),
		issue(3, "recording-client-identity-canary", x509.ExtKeyUsageClientAuth)
}

func TestRecordingDialogUsesMutuallyAuthenticatedTLS12AndPrivateDiagnostics(t *testing.T) {
	clientLogs := &recDiagnostics{changed: make(chan struct{}, 1)}
	serverLogs := &recDiagnostics{changed: make(chan struct{}, 1)}
	client, clientNative := recEndpoint(t, sipforge.LoggingConfig{Backend: clientLogs, Output: io.Discard, Level: sipforge.LogDebug})
	server, serverNative := recEndpoint(t, sipforge.LoggingConfig{Backend: serverLogs, Output: io.Discard, Level: sipforge.LogDebug})
	pool, serverCertificate, clientCertificate := recTLSCredentials(t)
	version := sipforge.TLSOptions{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
	connected := func(events chan<- sipforge.TLSInfo) func(*sipforge.Transport, sipforge.TransportStateEvent) {
		return func(transport *sipforge.Transport, event sipforge.TransportStateEvent) {
			if event == sipforge.TransportStateConnected {
				info, _ := transport.TLSInfo()
				events <- info
			}
		}
	}
	serverTLS, clientTLS := make(chan sipforge.TLSInfo, 1), make(chan sipforge.TLSInfo, 1)
	listener, err := server.StartTLS(recLoopback, sipforge.TLSListenerOptions{
		Server: sipforge.TLSServerOptions{
			TLSOptions: version, Certificate: serverCertificate, ClientRoots: pool, RequireClientCertificate: true,
		},
		StateHandler: connected(serverTLS),
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{
		TLSOptions: version, Roots: pool, ExpectedIdentity: "127.0.0.1", Certificate: &clientCertificate,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.StartTLS(recLoopback, sipforge.TLSListenerOptions{
		Server:        sipforge.TLSServerOptions{TLSOptions: version, Certificate: serverCertificate},
		DefaultClient: policy, StateHandler: connected(clientTLS),
	})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := client.AcquireTLS(listener.LocalAddr(), sipforge.TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Release()

	for _, expected := range []struct {
		states <-chan sipforge.TLSInfo
		role   sipforge.TLSRole
	}{
		{clientTLS, sipforge.TLSRoleClient}, {serverTLS, sipforge.TLSRoleServer},
	} {
		got := recAwait(t, expected.states)
		if !got.Established || got.Role != expected.role || got.Verification != 0 || got.Version != tls.VersionTLS12 ||
			got.PeerCertificate == nil || got.LocalCertificate == nil {
			t.Fatalf("mutually authenticated TLS 1.2 connection = %+v", got)
		}
	}

	clientTrace := sipforge.LogTraceContext{TraceID: "3465a06ec44d44eef1d240dabc2cceb7", SpanID: "3eb56d7dcc8dbcdd", TraceFlags: "01", Valid: true}
	serverTrace := sipforge.LogTraceContext{TraceID: clientTrace.TraceID, SpanID: "ec0fa68a95478e8a", TraceFlags: "01", Valid: true}
	clientCtx := context.WithValue(t.Context(), recTraceKey{}, clientTrace)
	serverCtx := context.WithValue(t.Context(), recTraceKey{}, serverTrace)
	secrets := recExchange(t, clientCtx, serverCtx, client, clientNative, server, serverNative,
		wire, listener.LocalAddr(), "sips", policy, recording.SRC, recOffer, recAnswer, recMetadata, false)

	for _, target := range []struct {
		logs  *recDiagnostics
		trace sipforge.LogTraceContext
	}{
		{clientLogs, clientTrace}, {serverLogs, serverTrace},
	} {
		activation := target.logs.wait(t, "recording", "enable")
		if activation.level != sipforge.LogInfo {
			t.Fatalf("recording activation level = %v", activation.level)
		}
		handshake := target.logs.wait(t, "tls", "handshake")
		if handshake.level != sipforge.LogDebug || handshake.message != "TLS handshake completed" {
			t.Fatalf("TLS handshake diagnostic = %+v", handshake)
		}
		outcome := target.logs.wait(t, "transaction", "complete")
		if outcome.level != sipforge.LogDebug || outcome.status() != 200 ||
			outcome.text("trace_id") != target.trace.TraceID || outcome.text("span_id") != target.trace.SpanID ||
			outcome.text("trace_flags") != target.trace.TraceFlags {
			t.Fatalf("recording transaction diagnostic = %+v", outcome)
		}
		for _, entry := range target.logs.snapshot() {
			words := []string{entry.message}
			for _, field := range entry.fields {
				words = append(words, field.Key(), field.StringValue())
			}
			for _, word := range words {
				for _, secret := range secrets {
					if secret != "" && strings.Contains(word, secret) {
						t.Fatalf("diagnostic disclosed a SIPREC privacy canary")
					}
				}
			}
		}
	}
}
