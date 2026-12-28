package transport

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
)

func TestWebSocketRequiredClientCertificateAndVerificationVeto(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	serverCertificate, serverTrust := webSocketTestCertificate(t, x509.ExtKeyUsageServerAuth)
	clientCertificate, clientTrust := webSocketTestCertificate(t, x509.ExtKeyUsageClientAuth)
	service, err := socket.NewIOService(socket.IOLimits{Registrations: 4, Operations: 4, Bytes: 4096}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	manager, err := socket.NewTLSHandshakes(service, 2)
	if err != nil {
		t.Fatal(err)
	}
	var httpRequests atomic.Int32
	tlsFailures := make(chan TLSInfo, 4)
	accepted := make(chan *WebSocketConn, 1)
	l, err := NewWebSocketListener(netip.MustParseAddrPort("127.0.0.1:0"), WebSocketServerOptions{
		TLS: &TLSServerOptions{Certificate: serverCertificate, ClientRoots: clientTrust, RequireClientCertificate: true},
		Authorize: func(context.Context, WebSocketUpgradeRequest) WebSocketAuthorization {
			httpRequests.Add(1)
			return WebSocketAuthorization{}
		},
	}, manager, nil, func(conn *WebSocketConn, _ TLSInfo) error {
		accepted <- conn
		return nil
	}, func(_ netip.AddrPort, info TLSInfo, _ error) { tlsFailures <- info })
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Start()
	u, err := ParseWebSocketURL("wss://" + l.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	without, err := NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: "127.0.0.1", Roots: serverTrust})
	if err != nil {
		t.Fatal(err)
	}
	if conn, _, err := DialWebSocket(ctx, u, l.LocalAddr(), WebSocketDialOptions{TLS: without}, manager); err == nil {
		_ = conn.Close()
		t.Fatal("accepted WSS with no required client certificate")
	}
	select {
	case info := <-tlsFailures:
		if info.Established || info.Verification&TLSVerificationTrust == 0 {
			t.Fatalf("missing-client-cert diagnostic = %+v", info)
		}
	case <-ctx.Done():
		t.Fatal("missing failed-accept notification")
	}

	veto, err := NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: "127.0.0.1", Roots: serverTrust, Certificate: &clientCertificate,
		Verify: func(context.Context, TLSInfo) error { return errors.New("test policy veto") },
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, info, err := DialWebSocket(ctx, u, l.LocalAddr(), WebSocketDialOptions{TLS: veto, Authorization: "Bearer example"}, manager)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("published WSS despite verification veto")
	}
	if verification, ok := errors.AsType[*TLSVerificationError](err); !ok || verification.Status&TLSVerificationApplication == 0 || info.Established {
		t.Fatalf("veto diagnostic = %+v, error = %v", info, err)
	}
	if requests := httpRequests.Load(); requests != 0 {
		t.Fatalf("HTTP authorization invoked %d times before TLS acceptance", requests)
	}

	trusted, err := NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: "127.0.0.1", Roots: serverTrust, Certificate: &clientCertificate})
	if err != nil {
		t.Fatal(err)
	}
	conn, info, err = DialWebSocket(ctx, u, l.LocalAddr(), WebSocketDialOptions{TLS: trusted}, manager)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !info.Established || info.PeerCertificate == nil || info.LocalCertificate == nil || httpRequests.Load() != 1 {
		t.Fatalf("unexpected mutual TLS result %+v, HTTP requests = %d", info, httpRequests.Load())
	}
	select {
	case peer := <-accepted:
		defer peer.Close()
	case <-ctx.Done():
		t.Fatal("missing accepted connection")
	}
}

func webSocketTestCertificate(t *testing.T, usage x509.ExtKeyUsage) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(int64(usage) + 1), Subject: pkix.Name{CommonName: "SipForge local test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}
