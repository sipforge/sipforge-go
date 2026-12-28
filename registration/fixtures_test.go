package registration

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

const endpointTestWait = 3 * time.Second

var udpEndpointTestBind = netip.MustParseAddrPort("127.0.0.1:0")
var tcpEndpointTestBind = netip.MustParseAddrPort("127.0.0.1:0")

const (
	continuationRealm  = "deferred.example.test"
	continuationNonce  = "deferred-fixture-nonce"
	continuationUser   = "deferred-user"
	continuationSecret = "public-deferred-fixture"
	sipTLSIdentity     = "voice.sip.example.test"
	sipTLSCipher       = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256
)

type statefulRequestFixture struct {
	endpoint    *sipforge.Endpoint
	transport   *sipforge.Transport
	first, next *net.UDPConn
	barrier     <-chan string
}

type sipTLSAuthority struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

func newEndpointTest(t *testing.T, cfg sipforge.Config) *sipforge.Endpoint {
	t.Helper()
	e, err := sipforge.NewEndpoint(cfg)
	if err != nil || e == nil {
		t.Fatalf("sipforge.NewEndpoint = %v, %v", e, err)
	}
	return e
}

func endpointAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(endpointTestWait):
		t.Fatal("waiting for endpoint progress timed out")
		var zero T
		return zero
	}
}

func endpointQuiet[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	select {
	case value := <-ch:
		t.Fatalf("unexpected endpoint event %+v", value)
	default:
	}
}

func registerEndpointDispatchTest(t *testing.T, e *sipforge.Endpoint, module sipforge.Module) sipforge.ModuleID {
	t.Helper()
	id, err := e.RegisterModule(module)
	if id == 0 || err != nil {
		t.Fatalf("RegisterModule(%q) = %d, %v", module.Name, id, err)
	}
	return id
}

func udpEndpointTestSocket(t *testing.T, network string, bind netip.AddrPort) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(bind))
	if err != nil {
		if network == "udp6" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT)) {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func udpEndpointTestAddr(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

func startEndpointUDPTest(t *testing.T, e *sipforge.Endpoint, bind netip.AddrPort, options sipforge.UDPOptions) *sipforge.Transport {
	t.Helper()
	tr, err := e.StartUDP(bind, options)
	if err != nil || tr == nil {
		t.Fatalf("StartUDP(%v) = %v, %v", bind, tr, err)
	}
	return tr
}

func writeEndpointUDPTest(t *testing.T, peer *net.UDPConn, dst netip.AddrPort, wire []byte) {
	t.Helper()
	if n, err := peer.WriteToUDPAddrPort(wire, dst); err != nil || n != len(wire) {
		t.Fatalf("loopback UDP write to %v = %d, %v; want %d bytes", dst, n, err, len(wire))
	}
}

func readEndpointUDPTest(t *testing.T, peer *net.UDPConn) ([]byte, netip.AddrPort) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
		t.Fatal(err)
	}
	dst := make([]byte, 65536)
	n, from, err := peer.ReadFromUDPAddrPort(dst)
	if err != nil {
		t.Fatalf("local UDP peer did not receive its datagram: %v", err)
	}
	return dst[:n:n], from
}

func requireEndpointUDPQuiet(t *testing.T, peer *net.UDPConn) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var bytes [64]byte
	n, from, err := peer.ReadFromUDPAddrPort(bytes[:])
	var timeout net.Error
	if n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unintended datagram: %d bytes from %v, error %v, data %q", n, from, err, bytes[:n])
	}
}

func requireNonInviteServerUDPQuietUntil(t *testing.T, peer *net.UDPConn, until time.Time) {
	t.Helper()
	if err := peer.SetReadDeadline(until); err != nil {
		t.Fatal(err)
	}
	var packet [256]byte
	n, _, err := peer.ReadFromUDPAddrPort(packet[:])
	var timeout net.Error
	if n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("unexpected UDP response %q, read error %v", packet[:n], err)
	}
}

func preparationHeader(tb testing.TB, name string, value []byte) sip.Header {
	tb.Helper()
	header, n, err := sip.ParseHeaderValue([]byte(name), value)
	if err != nil || n != len(value) {
		tb.Fatalf("parse %s = %d, %v", name, n, err)
	}
	return header
}

func preparedHeader(t *testing.T, m *sip.Message, kind sip.HeaderType) sip.Header {
	t.Helper()
	_, h, ok := m.FindHeaderByType(kind, 0)
	if !ok {
		t.Fatalf("prepared message missing header type %d", kind)
	}
	return h
}

func preparedCSeq(t *testing.T, m *sip.Message) uint32 {
	t.Helper()
	h := preparedHeader(t, m, sip.HeaderCSeq)
	n, method, ok := h.CSeq()
	if !ok || !m.Method().Equal(method) {
		t.Fatalf("prepared CSeq = %d %q; request method %q", n, method.Token(), m.Method().Token())
	}
	return n
}

func requireDialogIdentityURI(t *testing.T, got *sip.URI, want string) {
	t.Helper()
	var text [512]byte
	if got == nil {
		t.Fatalf("dialog URI is absent; want %q", want)
	}
	n, err := got.WriteToBuffer(text[:], sip.SIPURIWriteOptions{})
	if err != nil || string(text[:n]) != want {
		t.Fatalf("dialog URI = %q, %v; want %q", text[:n], err, want)
	}
}

func statelessWireVia(t *testing.T, wire []byte, expectedProtocol, expectedHost string, expectedPort uint16, rport sip.ViaRPortState) string {
	t.Helper()
	_, remainder, ok := bytes.Cut(wire, []byte("\r\n"))
	if !ok {
		t.Fatalf("SIP packet first line missing from %q", wire)
	}
	topLine, _, ok := bytes.Cut(remainder, []byte("\r\n"))
	value, okVia := bytes.CutPrefix(topLine, []byte("Via: "))
	if !ok || !okVia {
		t.Fatalf("SIP packet top Via missing from %q", wire)
	}
	h := preparationHeader(t, "Via", value)
	via, typed := h.Via()
	branch, branded := via.Branch()
	port, hasPort := via.SentByPort()
	state, _ := via.RPort()
	if !typed || !branded || !bytes.HasPrefix(branch, []byte("z9hG4bK")) || len(branch) <= len("z9hG4bK") ||
		string(via.Transport()) != expectedProtocol || string(via.SentByHost()) != expectedHost || !hasPort || port != expectedPort || state != rport {
		t.Fatalf("top Via = %q; want %s %s:%d with generated branch and rport state %d", value, expectedProtocol, expectedHost, expectedPort, rport)
	}
	return string(branch)
}

func inviteACKValues(m sipforge.MessageView, name string) []string {
	var values []string
	for i := range m.HeaderCount() {
		row, _ := m.HeaderAt(i)
		if strings.EqualFold(string(row.Name()), name) {
			values = append(values, string(row.Value()))
		}
	}
	return values
}

func requireForwardValues(t *testing.T, message sipforge.MessageView, name string, want ...string) {
	t.Helper()
	if got := inviteACKValues(message, name); !slices.Equal(got, want) {
		t.Fatalf("%s values = %q; want %q", name, got, want)
	}
}

func transactionIndexRequest(method, branch, sentBy, fromTag, toTag, callID string, cseq uint32) []byte {
	to := "<sip:server@example.test>"
	if toTag != "" {
		to += ";tag=" + toTag
	}
	return []byte(fmt.Sprintf(
		"%s sip:server@example.test SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=%s;rport\r\n"+
			"From: <sip:client@example.test>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n",
		method, sentBy, branch, fromTag, to, callID, cseq, method))
}

func transactionIndexCallID(in *sipforge.ReceiveContext) string {
	if in == nil || in.Message() == nil {
		return ""
	}
	m, _ := in.Message().(*sip.Message)
	_, h, _ := m.FindHeaderByType(sip.HeaderCallID, 0)
	id, _ := h.CallID()
	return string(id)
}

func newStatefulRequestFixture(t *testing.T, timers sipforge.TransactionTimers) statefulRequestFixture {
	t.Helper()
	e := newEndpointTest(t, sipforge.Config{EnableTransactions: true, TransactionTimers: timers})
	t.Cleanup(func() { _ = e.Close() })
	first := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	next := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, sipforge.UDPOptions{})
	barrier := make(chan string, 4)
	registerEndpointDispatchTest(t, e, sipforge.Module{
		Name: "stateful-request-ingress-barrier", Priority: 10, ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			barrier <- transactionIndexCallID(in)
			return true
		},
	})
	return statefulRequestFixture{endpoint: e, transport: tr, first: first, next: next, barrier: barrier}
}

func (f statefulRequestFixture) installCandidates(t *testing.T, ordered ...*net.UDPConn) <-chan sipforge.RouteTarget {
	t.Helper()
	targets := make(chan sipforge.RouteTarget, 5)
	candidates := make([]sipforge.LocationCandidate, 0, len(ordered))
	for i, peer := range ordered {
		candidates = append(candidates, sipforge.LocationCandidate{
			Name: "loopback-candidate-" + strconv.Itoa(i), Address: udpEndpointTestAddr(peer), Transport: sipforge.TransportUDP,
		})
	}
	if err := f.endpoint.SetLocationProvider(func(_ context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		targets <- target
		complete(candidates, nil)
	}); err != nil {
		t.Fatal(err)
	}
	return targets
}

func (f statefulRequestFixture) drainIngress(t *testing.T, peer *net.UDPConn) {
	t.Helper()
	const id = "barrier-after-stateful-response"
	writeEndpointUDPTest(t, peer, f.transport.LocalAddr(), transactionIndexRequest(
		"OPTIONS", "z9hG4bK-stateful-barrier", udpEndpointTestAddr(peer).String(), "stateful", "", id, 42))
	if got := endpointAwait(t, f.barrier); got != id {
		t.Fatalf("receive dispatch barrier = %q; want %q", got, id)
	}
}

func testDigestFields(t *testing.T, m *sip.Message, kind sip.HeaderType) []sip.DigestField {
	t.Helper()
	var fields []sip.DigestField
	for index := range m.HeaderCount() {
		header, _ := m.HeaderAt(index)
		if header.Type() == kind {
			field, ok := header.Digest()
			if !ok {
				t.Fatalf("header %s has a Digest role without parameters", header.Name())
			}
			fields = append(fields, field)
		}
	}
	return fields
}

func testDigestField(t *testing.T, m *sip.Message, kind sip.HeaderType) sip.DigestField {
	t.Helper()
	fields := testDigestFields(t, m, kind)
	if len(fields) != 1 {
		t.Fatalf("message has %d fields of type %d, want one", len(fields), kind)
	}
	return fields[0]
}

func testDigestValue(t *testing.T, field sip.DigestField, name string) string {
	t.Helper()
	value, present := field.Parameter(name)
	if !present {
		t.Errorf("Digest field is missing %q", name)
	}
	return value
}

func testDigestEqual(t *testing.T, field sip.DigestField, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got := testDigestValue(t, field, name); got != value {
			t.Errorf("Digest field %s = %q; want %q", name, got, value)
		}
	}
}

func referenceDigestHex(algorithm auth.DigestAlgorithm, value string) string {
	switch algorithm {
	case auth.DigestMD5:
		sum := md5.Sum([]byte(value))
		return hex.EncodeToString(sum[:])
	case auth.DigestSHA256:
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	case auth.DigestSHA512256:
		sum := sha512.Sum512_256([]byte(value))
		return hex.EncodeToString(sum[:])
	default:
		panic("unknown Digest test algorithm")
	}
}

func requireReferenceDigestProof(t *testing.T, field sip.DigestField, algorithm auth.DigestAlgorithm, username, realm, password, method, uri, nonce string, legacy bool) {
	t.Helper()
	first := referenceDigestHex(algorithm, strings.Join([]string{username, realm, password}, ":"))
	second := referenceDigestHex(algorithm, method+":"+uri)
	data := []string{first, nonce}
	if !legacy {
		count, cnonce := testDigestValue(t, field, "nc"), testDigestValue(t, field, "cnonce")
		if cnonce == "" || len(count) != 8 {
			t.Fatalf("proof carried nonce %q and count %q", cnonce, count)
		}
		data = append(data, count, cnonce, "auth")
	}
	data = append(data, second)
	want := referenceDigestHex(algorithm, strings.Join(data, ":"))
	testDigestEqual(t, field, map[string]string{
		"username": username, "realm": realm, "nonce": nonce, "uri": uri, "response": want,
	})
}

func continuationCredential() auth.DigestCredential {
	return auth.DigestCredential{Realm: continuationRealm, Username: continuationUser, Password: []byte(continuationSecret)}
}

func continuationOffer() string {
	return fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=SHA-256, qop="auth"`, continuationRealm, continuationNonce)
}

func newSIPTLSAuthority(t *testing.T, subject string) sipTLSAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: subject},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return sipTLSAuthority{cert, key}
}

func (ca sipTLSAuthority) trust() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(ca.certificate)
	return roots
}

func (ca sipTLSAuthority) issue(t *testing.T, serial int64, usage x509.ExtKeyUsage, names ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "local SIP TLS fixture"},
		NotBefore: ca.certificate.NotBefore, NotAfter: ca.certificate.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, DNSNames: names,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.certificate, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
}

func sipTLSVersionOptions(version uint16) sipforge.TLSOptions {
	options := sipforge.TLSOptions{MinVersion: version, MaxVersion: version}
	if version == tls.VersionTLS12 {
		options.CipherSuites = []uint16{sipTLSCipher}
	}
	return options
}

func sipTLSClientPolicy(t *testing.T, ca sipTLSAuthority, options sipforge.TLSClientOptions) *sipforge.TLSClientPolicy {
	t.Helper()
	if options.ExpectedIdentity == "" {
		options.ExpectedIdentity = sipTLSIdentity
	}
	if options.ServerName == "" {
		options.ServerName = options.ExpectedIdentity // Required by native verification profiles.
	}
	if options.Roots == nil {
		options.Roots = ca.trust()
	}
	policy, err := sipforge.NewTLSClientPolicy(options)
	if policy == nil || err != nil {
		t.Fatalf("sipforge.NewTLSClientPolicy = %v, %v", policy, err)
	}
	return policy
}

func startEndpointTLSTest(t *testing.T, e *sipforge.Endpoint, bind netip.AddrPort, options sipforge.TLSListenerOptions) *sipforge.TLSListener {
	t.Helper()
	l, err := e.StartTLS(bind, options)
	if l == nil || err != nil {
		t.Fatalf("StartTLS(%v) = %v, %v", bind, l, err)
	}
	return l
}

// registrationIngress observes a counted packet through a private loopback
// endpoint. The callback converts borrowed input into owned test evidence.
func registrationIngress[T any](t *testing.T, wire []byte, observe func(*sipforge.ReceiveContext) T) T {
	t.Helper()
	endpoint := newEndpointTest(t, sipforge.Config{})
	t.Cleanup(func() { _ = endpoint.Close() })
	result := make(chan T, 1)
	capture := func(in *sipforge.ReceiveContext) bool {
		result <- observe(in)
		return true
	}
	registerEndpointDispatchTest(t, endpoint, sipforge.Module{
		Name: "registration-fixture-ingress", ReceiveRequest: capture, ReceiveResponse: capture,
	})
	transport := startEndpointUDPTest(t, endpoint, udpEndpointTestBind, sipforge.UDPOptions{})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), wire)
	return endpointAwait(t, result)
}
