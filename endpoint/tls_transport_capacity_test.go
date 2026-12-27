package endpoint

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"sync"
	"testing"
)

func TestEndpointTLSVerificationCapacityIsNotAnApplicationVeto(t *testing.T) {
	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{Limits: EndpointLimits{TLSVerificationWorkers: 1}})
	defer client.Close()
	ca := newSIPTLSAuthority(t, "SIP TLS verification capacity root")
	version := sipTLSVersionOptions(tls.VersionTLS13)
	options := TLSServerOptions{
		TLSOptions:  version,
		Certificate: ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity),
	}
	listener := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: options})
	started := make(chan TLSInfo, 2)
	release := make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	defer allow()
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{
		TLSOptions: version,
		Verify: func(_ context.Context, info TLSInfo) error {
			started <- info
			<-release
			return nil
		},
	})
	states := make(chan sipTLSStateObservation, 8)
	startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{
		Server: options, DefaultClient: policy, StateHandler: observeSIPTLSState(states),
	})
	first, err := client.AcquireTLS(listener.LocalAddr(), TLSAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	inProgress := endpointAwait(t, started)
	second, err := client.AcquireTLS(listener.LocalAddr(), TLSAcquireOptions{DisableReuse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	limited := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
	if limited.transport.state != second.state || limited.tls.AttemptID == inProgress.AttemptID ||
		limited.tls.Established || limited.tls.Verification != 0 || !errors.Is(limited.stream.Err, ErrEndpointCapacity) {
		t.Fatalf("verification capacity was reported as a verifier verdict: %+v", limited)
	}
	requireSIPTLSState(t, states, TransportStateShutdown, StreamOutbound)
	endpointQuiet(t, started)

	if err := first.ForceShutdown(); err != nil {
		t.Fatal(err)
	}
	canceled := requireSIPTLSState(t, states, TransportStateDisconnected, StreamOutbound)
	if canceled.transport.state != first.state || canceled.tls.AttemptID != inProgress.AttemptID ||
		canceled.tls.Established || canceled.tls.Verification != 0 || !errors.Is(canceled.stream.Err, net.ErrClosed) {
		t.Fatalf("canceled verification was reported as a verifier verdict: %+v", canceled)
	}
	requireSIPTLSState(t, states, TransportStateShutdown, StreamOutbound)
	allow()
	endpointQuiet(t, states)
}
