package endpoint

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestForwardSIPAndSIPSKeepResourceSchemeThroughTransmit(t *testing.T) {
	ca := newSIPTLSAuthority(t, "forwarded SIPS certificate authority")
	version := sipTLSVersionOptions(tls.VersionTLS12)
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	serverOptions := TLSListenerOptions{Server: TLSServerOptions{TLSOptions: version, Certificate: certificate}}
	policy := sipTLSClientPolicy(t, ca, TLSClientOptions{TLSOptions: version})

	server := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = server.Close() })
	requests := make(chan *sip.Message, 2)
	registerEndpointDispatchTest(t, server, Module{Name: "observe-forwarded-sips", ReceiveRequest: func(in *ReceiveContext) bool {
		copy, err := in.message.Clone()
		if err != nil {
			t.Errorf("clone forwarded request: %v", err)
		}
		requests <- copy
		return true
	}})
	serverAddr := startEndpointTLSTest(t, server, tcpEndpointTestBind, serverOptions).LocalAddr()
	client := newEndpointTest(t, Config{})
	t.Cleanup(func() { _ = client.Close() })
	target := "sips:" + serverAddr.String()
	plainTarget := "sip:" + serverAddr.String()
	plain, err := sip.ParseURI([]byte(plainTarget), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var edit atomic.Pointer[sip.URI]
	registerEndpointDispatchTest(t, client, Module{Name: "edit-forwarded-sips-target", TransmitRequest: func(out *SendContext) error {
		if target := edit.Swap(nil); target != nil {
			return out.Message().SetRequestURI(target)
		}
		return nil
	}})
	startEndpointTLSTest(t, client, tcpEndpointTestBind, serverOptions)
	flow, err := client.AcquireTLS(serverAddr, TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(flow.Release)
	awaitSIPTLSWriterIdle(t, client, flow)

	vias := "Via: SIP/2.0/TLS original.example.test:5061;branch=z9hG4bK-forward-sips\r\n"
	source := parseInviteACKFixture(t, forwardRequestFixture(target, vias, "5", false))
	input := &ReceiveContext{endpoint: client, message: source}
	if out, err := client.PrepareForwardRequest(input, ForwardRequestOptions{Target: plain}); out != nil || !errors.Is(err, ErrInvalidRoute) {
		out.Release()
		t.Fatalf("plain replacement target = %v, %v; want invalid route", out, err)
	}

	submit := func(source *sip.Message) StatelessResult {
		t.Helper()
		input := &ReceiveContext{endpoint: client, message: source}
		out, err := client.PrepareForwardRequest(input, ForwardRequestOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if out.Message() != nil {
				out.Release()
			}
		}()
		done := make(chan StatelessResult, 1)
		_, _, err = client.SendRequest(t.Context(), out, StatelessOptions{Transport: flow, TLSClientPolicy: policy},
			func(_ *SendContext, result StatelessResult) bool {
				done <- result
				return false
			})
		if err != nil || out.Message() != nil {
			t.Fatalf("submit forwarded SIPS = %v, caller owns %t", err, out.Message() != nil)
		}
		return endpointAwait(t, done)
	}

	edit.Store(plain)
	if result := submit(source); !errors.Is(result.Err, ErrInvalidRoute) || result.Count != 0 {
		t.Fatalf("edited SIPS target send = %+v; want invalid route before wire submission", result)
	}
	if result := submit(source); result.Err != nil || result.Count == 0 {
		t.Fatalf("unchanged SIPS target send = %+v", result)
	}
	requireDialogIdentityURI(t, endpointAwait(t, requests).RequestURI(), target)
	requireDialogIdentityURI(t, source.RequestURI(), target)

	loose := parseInviteACKFixture(t, forwardRequestFixture(plainTarget, vias, "5", false))
	if err := loose.AppendHeader(preparationHeader(t, "Route", []byte("<"+target+";lr>"))); err != nil {
		t.Fatal(err)
	}
	edit.Store(source.RequestURI())
	if result := submit(loose); !errors.Is(result.Err, ErrInvalidRoute) || result.Count != 0 {
		t.Fatalf("edited SIP target send = %+v; want invalid route before wire submission", result)
	}
	if result := submit(loose); result.Err != nil || result.Count == 0 {
		t.Fatalf("SIP target with loose SIPS route = %+v", result)
	}
	requireDialogIdentityURI(t, endpointAwait(t, requests).RequestURI(), plainTarget)

	strict := parseInviteACKFixture(t, forwardRequestFixture(plainTarget, vias, "5", false))
	if err := strict.AppendHeader(preparationHeader(t, "Route", []byte("<"+target+">"))); err != nil {
		t.Fatal(err)
	}
	edit.Store(plain)
	if result := submit(strict); !errors.Is(result.Err, ErrInvalidRoute) || result.Count != 0 {
		t.Fatalf("edited strict SIPS hop send = %+v; want invalid route before wire submission", result)
	}
	if result := submit(strict); result.Err != nil || result.Count == 0 {
		t.Fatalf("SIP resource with strict SIPS route = %+v", result)
	}
	request := endpointAwait(t, requests)
	requireDialogIdentityURI(t, request.RequestURI(), target)
	requireForwardValues(t, request, "Route", "<"+plainTarget+">")
	endpointQuiet(t, requests)
}
