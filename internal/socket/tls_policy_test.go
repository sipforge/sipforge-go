package socket

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const handshakeReference = "voice.example.test"

const handshakeCipher = tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256

type handshakeCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newHandshakeCA(t *testing.T, name string) handshakeCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return handshakeCA{cert: cert, key: key}
}

func (ca handshakeCA) roots() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	return roots
}

func (ca handshakeCA) issue(t *testing.T, serial int64, usage x509.ExtKeyUsage, commonName string, names []string, ips []net.IP) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    ca.cert.NotBefore,
		NotAfter:     ca.cert.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		DNSNames:     names,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func tls12HandshakeOptions() TLSOptions {
	return TLSOptions{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{handshakeCipher}}
}

func TestTLSPolicyValidation(t *testing.T) {
	ca := newHandshakeCA(t, "policy root")
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "policy server", []string{handshakeReference}, nil)
	for _, tc := range []struct {
		name string
		opts TLSOptions
	}{
		{"old version", TLSOptions{MinVersion: tls.VersionTLS11}},
		{"future version", TLSOptions{MaxVersion: tls.VersionTLS13 + 1}},
		{"reversed range", TLSOptions{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS12}},
		{"unknown cipher", TLSOptions{CipherSuites: []uint16{0xffff}}},
		{"TLS 1.3 cipher selection", TLSOptions{CipherSuites: []uint16{tls.TLS_AES_128_GCM_SHA256}}},
		{"negative timeout", TLSOptions{HandshakeTimeout: -time.Second}},
		{"invalid callback policy", TLSOptions{CallbackPolicy: ActiveCallbackPolicy(255)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if p, err := NewTLSClientPolicy(TLSClientOptions{TLSOptions: tc.opts, ExpectedIdentity: handshakeReference, ServerName: handshakeReference, Roots: ca.roots()}); p != nil || err == nil {
				t.Fatalf("NewTLSClientPolicy = %v, %v", p, err)
			}
			if p, err := NewTLSServerPolicy(TLSServerOptions{TLSOptions: tc.opts, Certificate: cert}); p != nil || err == nil {
				t.Fatalf("NewTLSServerPolicy = %v, %v", p, err)
			}
		})
	}
	for _, tc := range []struct{ name, identity, serverName string }{
		{"absent identity", "", ""},
		{"malformed reference", "https://voice.example.test/", ""},
		{"malformed SNI", handshakeReference, "name with spaces.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if p, err := NewTLSClientPolicy(TLSClientOptions{ExpectedIdentity: tc.identity, ServerName: tc.serverName, Roots: ca.roots()}); p != nil || err == nil {
				t.Fatalf("invalid TLS name configuration returned %v, %v", p, err)
			}
		})
	}
	if p, err := NewTLSServerPolicy(TLSServerOptions{Certificate: cert, RequireClientCertificate: true}); p != nil || err == nil {
		t.Fatalf("required client cert without roots returned %v, %v", p, err)
	}
	if p, err := NewTLSServerPolicy(TLSServerOptions{}); p != nil || err == nil {
		t.Fatalf("server without credentials returned %v, %v", p, err)
	}
	mismatched := cert
	mismatched.PrivateKey = ca.key
	if p, err := NewTLSServerPolicy(TLSServerOptions{Certificate: mismatched}); p != nil || err == nil {
		t.Fatalf("mismatched server key returned %v, %v", p, err)
	}
}

func TestTLSPolicyRejectsMalformedBuiltinSigningKeys(t *testing.T) {
	ca := newHandshakeCA(t, "credential validation root")
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "local identity", []string{handshakeReference}, nil)
	badECDSA := *cert.PrivateKey.(*ecdsa.PrivateKey)
	badECDSA.D = nil //nolint:staticcheck // Exercise a malformed signer whose public key still matches.
	var nilEd25519 ed25519.PrivateKey
	for _, tc := range []struct {
		name string
		key  any
	}{
		{"missing key", nil},
		{"nil RSA", (*rsa.PrivateKey)(nil)},
		{"incomplete RSA", &rsa.PrivateKey{}},
		{"nil ECDSA", (*ecdsa.PrivateKey)(nil)},
		{"incomplete ECDSA", &badECDSA},
		{"nil Ed25519", ed25519.PrivateKey(nil)},
		{"short Ed25519", ed25519.PrivateKey{1}},
		{"pointer to nil Ed25519", &nilEd25519},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cert
			candidate.PrivateKey = tc.key
			if p, err := NewTLSServerPolicy(TLSServerOptions{Certificate: candidate}); p != nil || err == nil {
				t.Fatalf("NewTLSServerPolicy returned %v, %v for a malformed signing key", p, err)
			}
			if p, err := NewTLSClientPolicy(TLSClientOptions{
				ExpectedIdentity: handshakeReference, ServerName: handshakeReference,
				Roots: ca.roots(), Certificate: &candidate,
			}); p != nil || err == nil {
				t.Fatalf("NewTLSClientPolicy returned %v, %v for a malformed signing key", p, err)
			}
		})
	}
}

func TestTLSPolicyFIPSRejectsNonApprovedCipherSuites(t *testing.T) {
	if !nativeTLSVerificationRequired() {
		t.Skip("requires a restricted native TLS backend profile")
	}
	ca := newHandshakeCA(t, "FIPS cipher root")
	cert := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, "FIPS local identity", []string{handshakeReference}, nil)
	const nonFIPS = tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256
	for _, tc := range []struct {
		name   string
		suites []uint16
		valid  bool
	}{
		{"AES-GCM", []uint16{handshakeCipher}, true},
		{"ChaCha20", []uint16{nonFIPS}, false},
		{"mixed", []uint16{handshakeCipher, nonFIPS}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := tls12HandshakeOptions()
			options.CipherSuites = tc.suites
			server, err := NewTLSServerPolicy(TLSServerOptions{TLSOptions: options, Certificate: cert})
			if (server != nil) != tc.valid || (err == nil) != tc.valid {
				t.Fatalf("FIPS server policy = %v, %v; want valid = %t", server, err, tc.valid)
			}
			client, err := NewTLSClientPolicy(TLSClientOptions{
				TLSOptions: options, ExpectedIdentity: handshakeReference, ServerName: handshakeReference, Roots: ca.roots(),
			})
			if (client != nil) != tc.valid || (err == nil) != tc.valid {
				t.Fatalf("FIPS client policy = %v, %v; want valid = %t", client, err, tc.valid)
			}
		})
	}
}

func TestTLSCertificateDiagnosticBoundsPreserveFullIdentityMatching(t *testing.T) {
	const matchingIP = "192.0.2.8"
	longText := strings.Repeat("界", 500)
	dns := slices.Repeat([]string{"other.example.test"}, 33)
	dns[0], dns[32] = longText, handshakeReference
	ips := slices.Repeat([]net.IP{net.ParseIP("192.0.2.1").To4()}, 33)
	ips[32] = net.ParseIP(matchingIP).To4()
	serial, _ := new(big.Int).SetString(strings.Repeat("9", 1100), 10)
	cert := &x509.Certificate{
		Subject: pkix.Name{CommonName: longText}, Issuer: pkix.Name{CommonName: longText},
		SerialNumber: serial, DNSNames: dns, IPAddresses: ips,
	}
	snapshot := certificateSummary(cert)
	for _, text := range []string{snapshot.Subject, snapshot.Issuer, snapshot.SerialNumber} {
		if len(text) == 0 || len(text) > 1024 || !utf8.ValidString(text) {
			t.Fatalf("certificate display field has invalid UTF-8 or length %d", len(text))
		}
	}
	if len(snapshot.DNSNames) != 32 || len(snapshot.IPAddresses) != 32 ||
		len(snapshot.DNSNames[0]) > 254 || !utf8.ValidString(snapshot.DNSNames[0]) ||
		slices.Contains(snapshot.DNSNames, handshakeReference) || slices.Contains(snapshot.IPAddresses, netip.MustParseAddr(matchingIP)) {
		t.Fatalf("certificate SAN snapshot exceeded its display bounds: %d DNS names, %d IP addresses", len(snapshot.DNSNames), len(snapshot.IPAddresses))
	}
	for _, reference := range []string{handshakeReference, matchingIP} {
		id, ok := parseTLSIdentity(reference)
		if !ok || !id.matches(cert) {
			t.Fatalf("identity %q was omitted from actual matching after diagnostic truncation", reference)
		}
	}
}
