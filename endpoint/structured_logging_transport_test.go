package endpoint

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/netip"
	"sync"
	"testing"
)

type blockingTransportLogSink struct {
	loggingTestSink
	message string
	entered chan struct{}
	release chan struct{}
}

func (s *blockingTransportLogSink) Log(level LogLevel, message string, fields ...LogField) {
	if message == s.message {
		close(s.entered)
		<-s.release
	}
	s.loggingTestSink.Log(level, message, fields...)
}

func TestStructuredLoggingStreamIsReadyBeforeConnectedDiagnostic(t *testing.T) {
	peer := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = peer.Close() })
	listener := startEndpointTCPTest(t, peer, tcpEndpointTestBind, TCPListenerOptions{})
	received := make(chan struct{}, 1)
	registerEndpointDispatchTest(t, peer, Module{
		Name: "connected-diagnostic-ingress",
		ReceiveRequest: func(*ReceiveContext) bool {
			received <- struct{}{}
			return true
		},
	})
	sink := &blockingTransportLogSink{message: "transport connected", entered: make(chan struct{}), release: make(chan struct{})}
	client := newEndpointTest(t, Config{
		Logging: LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(func() {
		unblock()
		_ = client.Close()
	})
	defer unblock()
	startEndpointTCPTest(t, client, tcpEndpointTestBind, TCPListenerOptions{})
	transport, err := client.AcquireTCP(listener.LocalAddr(), TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	endpointAwait(t, sink.entered)
	out := preparedEndpointTCP(t, client, "ready-before-diagnostic")
	written := make(chan TransportSendResult, 1)
	result, pending, err := transport.Send(t.Context(), out, netip.AddrPort{}, func(_ *SendContext, result TransportSendResult) {
		written <- result
	})
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if pending {
		result = endpointAwait(t, written)
	}
	if result.Err != nil || result.Count == 0 {
		t.Fatalf("TCP send while connected writer is blocked: %+v", result)
	}
	endpointAwait(t, received)
}

func TestStructuredLoggingTLSHandshakeWriterRetainsBoundedStreamWork(t *testing.T) {
	ca := newSIPTLSAuthority(t, "logging handshake budget authority")
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	options := sipTLSVersionOptions(tls.VersionTLS12)
	serverOptions := TLSListenerOptions{Server: TLSServerOptions{TLSOptions: options, Certificate: certificate}}
	peer := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = peer.Close() })
	listener := startEndpointTLSTest(t, peer, tcpEndpointTestBind, serverOptions)
	sink := &blockingTransportLogSink{message: "TLS handshake completed", entered: make(chan struct{}), release: make(chan struct{})}
	client := newEndpointTest(t, Config{
		Limits:  EndpointLimits{TransportRegistrations: 1},
		Logging: LoggingConfig{Backend: &loggingTestBackend{sink: sink}, Level: LogDebug, Output: io.Discard},
	})
	unblock := sync.OnceFunc(func() { close(sink.release) })
	t.Cleanup(func() {
		unblock()
		_ = client.Close()
	})
	defer unblock()
	startEndpointTLSTest(t, client, tcpEndpointTestBind, serverOptions)
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: options})
	peerAddr := listener.LocalAddr()
	transport, err := client.AcquireTLS(peerAddr, TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	drop := sync.OnceFunc(transport.Release)
	defer drop()
	endpointAwait(t, sink.entered)
	if err := transport.ForceShutdown(); err != nil {
		t.Fatal(err)
	}
	drop()
	next, err := client.AcquireTLS(peerAddr, TLSAcquireOptions{Policy: policy, DisableReuse: true})
	if next != nil {
		next.Release()
	}
	if !errors.Is(err, ErrEndpointCapacity) {
		t.Fatalf("acquire while the earlier handshake diagnostic is blocked = %v, want capacity error", err)
	}
}
