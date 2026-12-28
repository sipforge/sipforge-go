package websocket_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/transport"
)

func testIdentity(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	caPublic, caPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "local WebSocket test root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, caPublic, caPrivate)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		DNSNames:     []string{name},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certificate, err := x509.CreateCertificate(rand.Reader, leafTemplate, ca, public, caPrivate)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return tls.Certificate{Certificate: [][]byte{certificate, caDER}, PrivateKey: private}, roots
}

func TestWebSocketSecureCertificateAndAddressSelection(t *testing.T) {
	const service = "edge.example.test"
	certificate, roots := testIdentity(t, service)
	server := newEndpoint(t, sipforge.Config{})
	ws, err := server.StartWS(loopback, endpoint.WSListenerOptions{TCPListenerOptions: sipforge.TCPListenerOptions{
		Published: sipforge.PublishedAddress{Host: "ws.example.test", Port: 80},
	}})
	if err != nil {
		t.Fatal(err)
	}
	serverNames := make(chan string, 4)
	listener, err := server.StartWSS(loopback, endpoint.WSSListenerOptions{
		WSListenerOptions: endpoint.WSListenerOptions{TCPListenerOptions: sipforge.TCPListenerOptions{
			Published: sipforge.PublishedAddress{Host: service, Port: 443},
		}},
		Server: sipforge.TLSServerOptions{
			Certificate: certificate,
			Verify: func(_ context.Context, info transport.TLSInfo) error {
				publish(t, serverNames, info.ServerName)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ws.LocalAddr().Port() == 0 || listener.LocalAddr().Port() == 0 || ws.LocalAddr() == listener.LocalAddr() ||
		ws.PublishedAddr() != (sipforge.PublishedAddress{Host: "ws.example.test", Port: 80}) ||
		listener.PublishedAddr() != (sipforge.PublishedAddress{Host: service, Port: 443}) {
		t.Fatalf("listeners did not preserve distinct bounds and publications: WS=%s/%+v WSS=%s/%+v",
			ws.LocalAddr(), ws.PublishedAddr(), listener.LocalAddr(), listener.PublishedAddr())
	}
	if invalid, err := server.StartWSS(loopback, endpoint.WSSListenerOptions{}); err == nil || invalid != nil {
		t.Fatalf("listener without TLS credentials = %v, %v", invalid, err)
	}
	if conflict, err := server.StartWS(listener.LocalAddr(), endpoint.WSListenerOptions{}); err == nil || conflict != nil {
		t.Fatalf("conflicting WS listener = %v, %v", conflict, err)
	}

	requests := make(chan receivedRequest, 4)
	register(t, server, sipforge.Module{Name: "secure-wire", ReceiveRequest: captureRequest(t, requests)})
	client := newEndpoint(t, sipforge.Config{})
	locations := make(chan sipforge.RouteTarget, 4)
	address := listener.LocalAddr()
	if err := client.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		publish(t, locations, target)
		if target.Host != service && target.Host != address.Addr().String() && target.Host != "mismatch.example.test" {
			done(nil, fmt.Errorf("unexpected location target %q", target.Host))
			return
		}
		done([]sipforge.LocationCandidate{{Address: address, Name: "different.example.test", Transport: transport.WSS}}, nil)
	}); err != nil {
		t.Fatal(err)
	}

	makePolicy := func(t *testing.T, host string, pool *x509.CertPool) *transport.TLSClientPolicy {
		t.Helper()
		policy, err := transport.NewTLSClientPolicy(transport.TLSClientOptions{Roots: pool, ExpectedIdentity: host, ServerName: host})
		if err != nil {
			t.Fatal(err)
		}
		return policy
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()

	policy := makePolicy(t, service, roots)
	target := "sips:" + service + ";transport=ws"
	result := sendRequest(t, client, newRequest(t, client, target, "OPTIONS"), sipforge.StatelessOptions{TLSClientPolicy: policy})
	if loc := await(t, locations, "automatic WSS lookup"); loc.ReferenceHost != service || loc.Port != 0 || loc.Transport.Type != transport.WSS {
		t.Fatalf("automatic WSS target = %+v", loc)
	}
	if got := await(t, serverNames, "TLS server name"); got != service {
		t.Fatalf("SNI = %q, want original authority %q", got, service)
	}
	received := await(t, requests, "automatically routed WSS request")
	requireRequest(t, received, "WSS", target, transport.StreamInbound, result.Count)
	if info, ok := received.context.Transport().TLSInfo(); !ok || !info.Established || info.Role != transport.TLSRoleServer {
		t.Fatalf("inbound TLS snapshot = %+v, available=%t", info, ok)
	}

	conn, err := client.AcquireWebSocket(ctx, "wss://"+address.String()+"/", endpoint.WebSocketAcquireOptions{
		TLSClientPolicy: makePolicy(t, address.Addr().String(), roots),
	})
	if err != nil {
		t.Fatalf("acquire WSS using IP certificate identity: %v", err)
	}
	defer conn.Release()
	if loc := await(t, locations, "explicit WSS URL lookup"); loc.ReferenceHost != address.Addr().String() || loc.Port != address.Port() {
		t.Fatalf("IP TLS target = %+v", loc)
	}
	if got := await(t, serverNames, "TLS handshake to an IP literal"); got != "" {
		t.Fatalf("IP-literal WSS sent SNI %q", got)
	}
	if info, ok := conn.TLSInfo(); !ok || !info.Established || info.Role != transport.TLSRoleClient {
		t.Fatalf("outbound TLS snapshot = %+v, available=%t", info, ok)
	}

	const differentSIPDomain = "sip:alice@example.org"
	result = sendRequest(t, client, newRequest(t, client, differentSIPDomain, "OPTIONS"), sipforge.StatelessOptions{Transport: conn})
	requireRequest(t, await(t, requests, "WSS request sent through explicit URL"), "WSS", differentSIPDomain, transport.StreamInbound, result.Count)
	select {
	case loc := <-locations:
		t.Fatalf("pinned SIP request performed unexpected lookup %+v", loc)
	default:
	}

	url := "wss://" + net.JoinHostPort(service, strconv.Itoa(int(address.Port()))) + "/"
	for _, tt := range []struct {
		name string
		url  string
		host string
		pool *x509.CertPool
		want transport.TLSVerificationStatus
	}{
		{"untrusted issuer", url, service, x509.NewCertPool(), transport.TLSVerificationTrust},
		{"wrong identity", "wss://" + net.JoinHostPort("mismatch.example.test", strconv.Itoa(int(address.Port()))) + "/", "mismatch.example.test", roots, transport.TLSVerificationIdentity},
	} {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := client.AcquireWebSocket(ctx, tt.url, endpoint.WebSocketAcquireOptions{TLSClientPolicy: makePolicy(t, tt.host, tt.pool)})
			if loc := await(t, locations, "rejected WSS lookup"); loc.Host != tt.host {
				t.Fatalf("lookup host = %q, want %q", loc.Host, tt.host)
			}
			if conn != nil {
				conn.Release()
				t.Fatal("unverified connection was published")
			}
			verification, ok := errors.AsType[*transport.TLSVerificationError](err)
			if !ok || verification.Status&tt.want == 0 {
				t.Fatalf("verification = %v, want typed status %v", err, tt.want)
			}
		})
	}
}
