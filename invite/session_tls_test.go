package invite_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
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
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func sessionTLSIdentity(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Local INVITE TLS test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(trusted)

	// Place the authenticated name past the diagnostic certificate summary.
	names := make([]string, 0, 33)
	for i := range 32 {
		names = append(names, fmt.Sprintf("other-%d.example.test", i))
	}
	names = append(names, name)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: names,
	}
	der, err = x509.CreateCertificate(rand.Reader, leaf, trusted, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey}, roots
}

func TestInitialClientACKReusesVerifiedTLSFlow(t *testing.T) {
	const host = "voice.example.test"
	const cipher = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256
	certificate, roots := sessionTLSIdentity(t, host)
	profile := sipforge.TLSOptions{
		MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{cipher},
	}
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{
		TLSOptions: profile, Roots: roots, ExpectedIdentity: host, ServerName: host,
	})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	factory, err := endpoint.StartTLS(sessionLoopback, sipforge.TLSListenerOptions{
		Server: sipforge.TLSServerOptions{TLSOptions: profile, Certificate: certificate},
	})
	if err != nil {
		t.Fatal(err)
	}

	listener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(sessionLoopback))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	routes := make(chan sipforge.RouteTarget, 4)
	err = endpoint.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		routes <- target
		complete([]sipforge.LocationCandidate{{Address: address, Transport: sipforge.TransportTLS}}, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	selected, err := endpoint.AcquireTLS(address, sipforge.TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(selected.Release)

	if err := listener.SetDeadline(time.Now().Add(sessionTestWait)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	secure := tls.Server(conn, &tls.Config{
		MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
		CipherSuites: []uint16{cipher}, Certificates: []tls.Certificate{certificate},
	})
	peer := sessionTCPPeer{conn: secure, reader: bufio.NewReader(secure)}

	contact := "sips:callee@" + net.JoinHostPort(host, strconv.Itoa(int(address.Port())))
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte("<sips:caller@example.test>"), RemoteText: []byte("<sips:callee@" + host + ">"),
		ContactText: []byte("<sips:caller@" + factory.LocalAddr().String() + ">"),
		TargetText:  []byte(contact),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	states := make(chan invite.StateEvent, 8)
	session, err := service.NewClient(dialog, invite.SessionOptions{
		OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Release() })

	out, err := session.PrepareInvite(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	result, pending, err := session.SendInvite(t.Context(), out, selected, address, invite.ClientSendOptions{})
	if err != nil {
		out.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	_, initial := peer.read(t, time.Now().Add(sessionTestWait))
	if initial.Method().Kind() != sip.MethodInvite {
		t.Fatalf("first request method = %s, want INVITE", initial.Method().Token())
	}
	sessionState(t, states, invite.Null, invite.Calling)

	// One certificate SAN is valid for this peer but was not the reference
	// name authenticated by this client policy.
	other, err := endpoint.AcquireTLS(address, sipforge.TLSAcquireOptions{
		Selected: selected, ReferenceIdentity: "other-0.example.test",
	})
	other.Release()
	if !errors.Is(err, sipforge.ErrUnsuitableTransport) {
		t.Fatalf("selected reference mismatch = %v, want ErrUnsuitableTransport", err)
	}

	const remoteTag = "tls-success"
	success := sessionResponse(initial, 200, "OK", remoteTag, contact, sessionAnswer)
	peer.write(t, success)
	route := sessionEvent(t, routes)
	if route.ReferenceHost != host || !route.RequireSecure {
		t.Fatalf("ACK next hop = %+v, want authenticated secure host %q", route, host)
	}
	sessionState(t, states, invite.Calling, invite.Connecting)
	wire, ack := peer.read(t, time.Now().Add(sessionTestWait))
	sessionACKIdentity(t, ack, initial, remoteTag)
	sessionBody(t, ack, "")
	sessionState(t, states, invite.Connecting, invite.Confirmed)

	peer.write(t, success)
	replay, _ := peer.read(t, time.Now().Add(sessionTestWait))
	if !bytes.Equal(replay, wire) {
		t.Fatalf("ACK replay changed bytes:\n%s\nwant:\n%s", replay, wire)
	}
	sessionNoEvent(t, routes)
	sessionNoEvent(t, states)
}
