package endpoint

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/netip"
	"testing"
)

func TestStatelessSelectedTLSRequiresOutboundPeerAndPolicy(t *testing.T) {
	ca := newSIPTLSAuthority(t, "stateless TLS selection test authority")
	version := sipTLSVersionOptions(tls.VersionTLS13)
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	serverOptions := TLSServerOptions{TLSOptions: version, Certificate: certificate}
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: version})
	// An equivalent configuration created separately has a different identity.
	conflict := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: version})

	server := newEndpointTest(t, Config{})
	defer server.Close()
	client := newEndpointTest(t, Config{})
	defer client.Close()
	serverFrames := make(chan *ReceiveContext, 4)
	t.Cleanup(func() {
		// Both endpoints have finished delivering frames by this point.
		close(serverFrames)
		for captured := range serverFrames {
			if captured != nil {
				captured.Release()
			}
		}
	})
	registerEndpointDispatchTest(t, server, Module{Name: "stateless TLS request capture", ReceiveRequest: func(in *ReceiveContext) bool {
		clone, err := in.Clone()
		if err != nil {
			t.Errorf("clone TLS request: %v", err)
		}
		serverFrames <- clone
		return true
	}})
	type frame struct {
		wire      []byte
		transport *transportState
	}
	clientFrames := make(chan frame, 4)
	captureClientFrame := func(in *ReceiveContext) bool {
		clientFrames <- frame{wire: bytes.Clone(in.FrameBytes()), transport: in.Transport().state}
		return true
	}
	registerEndpointDispatchTest(t, client, Module{
		Name: "stateless TLS response capture", ReceiveRequest: captureClientFrame, ReceiveResponse: captureClientFrame,
	})

	listener := startEndpointTLSTest(t, server, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions})
	factory := startEndpointTLSTest(t, client, tcpEndpointTestBind, TLSListenerOptions{Server: serverOptions})
	serverAddr := listener.LocalAddr()
	outbound, err := client.AcquireTLS(serverAddr, TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	defer outbound.Release()
	awaitSIPTLSWriterIdle(t, client, outbound)

	requireRawRejection := func(e *Endpoint, tr *Transport, destination netip.AddrPort, policy *TLSClientPolicy, marker string) {
		t.Helper()
		done := make(chan TransportSendResult, 1)
		wire := sipTLSTestWire(marker, nil)
		result, pending, err := e.SendRaw(t.Context(), wire, destination, RawSendOptions{
			Transport: tr, TLSClientPolicy: policy,
		}, func(result TransportSendResult) { done <- result })
		if !errors.Is(err, ErrTransportUnavailable) || pending || result != (TransportSendResult{}) {
			t.Fatalf("%s raw submission = %+v, pending %t, %v", marker, result, pending, err)
		}
		endpointQuiet(t, done)
	}
	requireRequestRejection := func(e *Endpoint, tr *Transport, peer netip.AddrPort, policy *TLSClientPolicy, marker string) {
		t.Helper()
		out := statelessRequestFixture(t, e, "sips:"+peer.String(), []byte(marker))
		done := make(chan StatelessResult, 2)
		result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{
			Transport: tr, TLSClientPolicy: policy,
		}, func(_ *SendContext, result StatelessResult) bool {
			done <- result
			return true
		})
		if err != nil || pending || !errors.Is(result.Err, ErrTransportUnavailable) || result.Count != 0 || out.Message() != nil {
			t.Fatalf("%s request submission = %+v, pending %t, admission error %v, owned %t", marker, result, pending, err, out.Message() != nil)
		}
		completion := statelessInlineValue(t, done)
		if completion.TransportSendResult != result || completion.CanContinue || completion.Candidate.Address != peer {
			t.Fatalf("%s request completion = %+v", marker, completion)
		}
		endpointQuiet(t, done)
	}

	requireRawRejection(client, outbound, serverAddr, conflict, "conflicting-policy-raw")
	requireRequestRejection(client, outbound, serverAddr, conflict, "conflicting-policy-request")
	requireRawRejection(client, outbound, factory.LocalAddr(), policy, "wrong-peer-raw")

	// The matching-policy marker must be the first message on the selected
	// stream. The rejected requests and raw frames would otherwise precede it.
	marker := []byte("selected-outbound-marker")
	request := statelessRequestFixture(t, client, "sips:"+serverAddr.String(), marker)
	result, pending, err := client.SendRequest(t.Context(), request, StatelessOptions{
		Transport: outbound, TLSClientPolicy: policy,
	}, nil)
	if err != nil || pending || result.Err != nil || request.Message() != nil {
		t.Fatalf("matching selected request = %+v, pending %t, admission error %v, owned %t", result, pending, err, request.Message() != nil)
	}
	in := endpointAwait(t, serverFrames)
	if in == nil {
		t.Fatal("could not retain request on selected TLS connection")
	}
	defer in.Release()
	wire := in.FrameBytes()
	requireStatelessPositiveCount(t, result, wire)
	if !bytes.HasSuffix(wire, marker) {
		t.Fatalf("first frame on selected TLS connection = %q; want marker %q", wire, marker)
	}
	inbound := in.Transport()
	stream, known := inbound.StreamInfo()
	if !known || stream.Direction != StreamInbound || stream.Peer != outbound.LocalAddr() {
		t.Fatalf("selected request arrived on %+v, known %t; want inbound peer %v", stream, known, outbound.LocalAddr())
	}
	awaitSIPTLSWriterIdle(t, server, inbound)
	requireRawRejection(server, inbound, stream.Peer, nil, "inbound-raw")
	requireRequestRejection(server, inbound, stream.Peer, nil, "inbound-request")

	// The inbound connection is still eligible for its own immediate response.
	route, err := in.ResponseRoute()
	if err != nil || route.ImmediatePeer != stream.Peer {
		t.Fatalf("response route = %+v, %v; want peer %v", route, err, stream.Peer)
	}
	response := prepareResponse(t, server, in, 200, "OK")
	defer func() {
		if response.Message() != nil {
			response.Release()
		}
	}()
	result, pending, err = server.SendResponse(t.Context(), response, in, ResponseSendOptions{
		StatelessOptions: StatelessOptions{Transport: inbound}, Route: &route,
	}, nil)
	if err != nil || pending || result.Err != nil || response.Message() != nil {
		t.Fatalf("immediate inbound response = %+v, pending %t, admission error %v, owned %t", result, pending, err, response.Message() != nil)
	}
	received := endpointAwait(t, clientFrames)
	requireStatelessPositiveCount(t, result, received.wire)
	if received.transport != outbound.state || !bytes.HasPrefix(received.wire, []byte("SIP/2.0 200 OK\r\n")) {
		t.Fatalf("first return frame on selected TLS connection = %q on expected stream %t", received.wire, received.transport == outbound.state)
	}
	endpointQuiet(t, serverFrames)
	endpointQuiet(t, clientFrames)
}
