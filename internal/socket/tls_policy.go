package socket

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/fips140"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"
)

// TLSOptions selects TLS 1.2 and 1.3, permitted TLS 1.2 cipher suites and the
// handshake deadline. Zero bounds select TLS 1.2 through 1.3. Zero timeout
// selects ten seconds. Whole-data sends are the default and force serialized
// callbacks. Go selects TLS 1.3 suites and orders TLS 1.2 suites.
// Go FIPS and BoringCrypto profiles accept only ECDHE AES-GCM for explicit
// TLS 1.2 cipher choices. An empty list delegates suite selection to Go.
type TLSOptions struct {
	MinVersion, MaxVersion uint16
	CipherSuites           []uint16
	HandshakeTimeout       time.Duration
	PartialWrites          bool
	CallbackPolicy         ActiveCallbackPolicy
}

// TLSClientOptions configures outgoing authentication. ExpectedIdentity is a
// DNS name in ASCII form or an IP literal. ServerName independently selects
// DNS SNI. An empty value or IP literal omits SNI. Nil Roots uses system trust.
// A configured certificate's private key and Verify remain caller-owned.
// Go FIPS and BoringCrypto backends require SNI to agree with the reference
// identity, so their native TLS chain verification stays in effect.
type TLSClientOptions struct {
	TLSOptions
	Roots            *x509.CertPool
	ExpectedIdentity string
	ServerName       string
	Certificate      *tls.Certificate
	Verify           TLSVerifyFunc
}

// TLSServerOptions configures an incoming TLS identity and client trust.
// ClientRoots enables verification of optional client certificates. Requiring
// client certificates also requires a trust pool. The private key and Verify
// remain caller-owned.
type TLSServerOptions struct {
	TLSOptions
	Certificate              tls.Certificate
	ClientRoots              *x509.CertPool
	RequireClientCertificate bool
	Verify                   TLSVerifyFunc
}

type tlsPolicyOptions struct {
	minVersion, maxVersion uint16
	cipherSuites           []uint16
	timeout                time.Duration
	partialWrites          bool
	callbackPolicy         ActiveCallbackPolicy
}

// TLSClientPolicy holds immutable outgoing TLS configuration. Create it with
// NewTLSClientPolicy. A shared private key, trust constraint or verifier must
// support concurrent calls and remain valid while the policy is used. Roots
// membership is snapshotted. Certificates supplied to roots through AddCert
// or AddCertWithConstraint must remain immutable.
// Go invokes the signing key and trust constraints synchronously. They must
// return in bounded time because cancellation waits for them to return.
type TLSClientPolicy struct {
	tlsPolicyOptions
	roots              *x509.CertPool
	identity           tlsIdentity
	serverName         string
	certificate        *tls.Certificate
	verify             TLSVerifyFunc
	nativeVerification bool
}

// TLSServerPolicy holds immutable incoming TLS configuration. Create it with
// NewTLSServerPolicy. A shared private key, trust constraint or verifier must
// support concurrent calls and remain valid while the policy is used. Client
// root membership is snapshotted. Certificates supplied through AddCert or
// AddCertWithConstraint must remain immutable.
// Go invokes the signing key and trust constraints synchronously. They must
// return in bounded time because cancellation waits for them to return.
type TLSServerPolicy struct {
	tlsPolicyOptions
	certificate              *tls.Certificate
	clientRoots              *x509.CertPool
	requireClientCertificate bool
	verify                   TLSVerifyFunc
}

// NewTLSClientPolicy validates and freezes an outgoing authentication policy.
func NewTLSClientPolicy(options TLSClientOptions) (*TLSClientPolicy, error) {
	common, err := normalizeTLSOptions(options.TLSOptions)
	if err != nil {
		return nil, err
	}
	identity, ok := parseTLSIdentity(options.ExpectedIdentity)
	if !ok {
		return nil, &TLSVerificationError{
			Status: TLSVerificationIdentity,
			Err:    errors.New("TLS client requires a valid DNS or IP reference identity"),
		}
	}
	var serverName string
	if options.ServerName != "" {
		name, ok := parseTLSIdentity(options.ServerName)
		if !ok {
			return nil, errors.New("invalid TLS server name indication")
		}
		serverName = name.dns
	}
	nativeVerification := nativeTLSVerificationRequired()
	if nativeVerification && !identity.permitsNativeVerification(serverName) {
		return nil, errors.New("TLS backend requires native verification with matching reference identity and server name indication")
	}
	var certificate *tls.Certificate
	if options.Certificate != nil {
		certificate, err = cloneTLSCertificate(*options.Certificate)
		if err != nil {
			return nil, err
		}
	}
	return &TLSClientPolicy{
		tlsPolicyOptions:   common,
		roots:              cloneTLSRoots(options.Roots),
		identity:           identity,
		serverName:         serverName,
		certificate:        certificate,
		verify:             options.Verify,
		nativeVerification: nativeVerification,
	}, nil
}

// NewTLSServerPolicy validates and freezes an incoming authentication policy.
func NewTLSServerPolicy(options TLSServerOptions) (*TLSServerPolicy, error) {
	common, err := normalizeTLSOptions(options.TLSOptions)
	if err != nil {
		return nil, err
	}
	if options.RequireClientCertificate && options.ClientRoots == nil {
		return nil, errors.New("required TLS client certificates need a client trust pool")
	}
	certificate, err := cloneTLSCertificate(options.Certificate)
	if err != nil {
		return nil, err
	}
	return &TLSServerPolicy{
		tlsPolicyOptions:         common,
		certificate:              certificate,
		clientRoots:              cloneTLSRoots(options.ClientRoots),
		requireClientCertificate: options.RequireClientCertificate,
		verify:                   options.Verify,
	}, nil
}

func cloneTLSRoots(roots *x509.CertPool) *x509.CertPool {
	if roots == nil {
		return nil
	}
	return roots.Clone()
}

func normalizeTLSOptions(options TLSOptions) (tlsPolicyOptions, error) {
	minVersion, maxVersion := options.MinVersion, options.MaxVersion
	if minVersion == 0 {
		minVersion = tls.VersionTLS12
	}
	if maxVersion == 0 {
		maxVersion = tls.VersionTLS13
	}
	if minVersion < tls.VersionTLS12 || maxVersion > tls.VersionTLS13 || minVersion > maxVersion {
		return tlsPolicyOptions{}, errors.New("unsupported TLS version range")
	}
	var cipherSuites []uint16
	if len(options.CipherSuites) != 0 {
		if minVersion == tls.VersionTLS13 {
			return tlsPolicyOptions{}, errors.New("TLS 1.2 cipher suites require TLS 1.2 in the version range")
		}
		supported := tls.CipherSuites()
		restrictSuites := nativeTLSVerificationRequired()
		for _, id := range options.CipherSuites {
			if !slices.ContainsFunc(supported, func(suite *tls.CipherSuite) bool {
				return suite.ID == id && slices.Contains(suite.SupportedVersions, tls.VersionTLS12)
			}) {
				return tlsPolicyOptions{}, errors.New("unsupported TLS 1.2 cipher suite")
			}
			if restrictSuites && !nativeTLS12CipherSuite(id) {
				return tlsPolicyOptions{}, errors.New("TLS backend profile does not permit " + tls.CipherSuiteName(id))
			}
		}
		cipherSuites = slices.Clone(options.CipherSuites)
	}
	if options.HandshakeTimeout < 0 {
		return tlsPolicyOptions{}, errors.New("negative TLS handshake timeout")
	}
	timeout := options.HandshakeTimeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	callbackPolicy := options.CallbackPolicy
	if callbackPolicy > ConcurrentActiveCallbacks {
		return tlsPolicyOptions{}, errors.New("invalid TLS callback policy")
	}
	if !options.PartialWrites {
		callbackPolicy = SerialActiveCallbacks
	}
	return tlsPolicyOptions{
		minVersion:     minVersion,
		maxVersion:     maxVersion,
		cipherSuites:   cipherSuites,
		timeout:        timeout,
		partialWrites:  options.PartialWrites,
		callbackPolicy: callbackPolicy,
	}, nil
}

func nativeTLSVerificationRequired() bool { return fips140.Enabled() || tlsBoringCrypto }

func nativeTLS12CipherSuite(id uint16) bool {
	// This is the intersection of crypto/tls.CipherSuites with the Go 1.25
	// FIPS and BoringCrypto FIPS TLS 1.2 suite sets.
	switch id {
	case tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:
		return true
	default:
		return false
	}
}

func (p *TLSClientPolicy) valid() bool { return p != nil && p.minVersion != 0 && p.identity.valid() }

func (p *TLSServerPolicy) valid() bool { return p != nil && p.minVersion != 0 && p.certificate != nil }

func (p *TLSClientPolicy) hasClientCertificate() bool { return p.certificate != nil }

func (options *tlsPolicyOptions) baseConfig() *tls.Config {
	return &tls.Config{
		MinVersion:             options.minVersion,
		MaxVersion:             options.maxVersion,
		CipherSuites:           options.cipherSuites,
		SessionTicketsDisabled: true,
	}
}

func (options *tlsPolicyOptions) baseInfo(role TLSRole, local, peer netip.AddrPort) TLSInfo {
	return TLSInfo{
		Role:             role,
		Local:            local,
		Peer:             peer,
		MinVersion:       options.minVersion,
		MaxVersion:       options.maxVersion,
		CipherSuites:     options.cipherSuites,
		HandshakeTimeout: options.timeout,
		PartialWrites:    options.partialWrites,
		CallbackPolicy:   options.callbackPolicy,
	}
}

func (p *TLSClientPolicy) newInfo(local, peer netip.AddrPort) TLSInfo {
	info := p.baseInfo(TLSRoleClient, local, peer)
	info.ServerName = p.serverName
	return info
}

func (p *TLSServerPolicy) newInfo(local, peer netip.AddrPort) TLSInfo {
	return p.baseInfo(TLSRoleServer, local, peer)
}

func (p *TLSClientPolicy) config(info *TLSInfo) *tls.Config {
	config := p.baseConfig()
	config.ServerName = p.serverName
	if p.nativeVerification {
		config.RootCAs = p.roots
		if p.identity.ip.IsValid() {
			// Go verifies this IP identity while omitting the SNI extension.
			config.ServerName = p.identity.ip.String()
		}
	} else {
		// Go otherwise uses ServerName both for SNI and for identity validation.
		// Replace that combined check with mandatory x509 chain verification in
		// VerifyConnection, followed by the independent reference identity check.
		config.InsecureSkipVerify = true
	}
	var allowClientCertificate bool
	config.VerifyConnection = func(state tls.ConnectionState) error {
		info.recordConnectionState(state)
		if err := p.verifyChain(state); err != nil {
			return info.recordVerificationError(TLSVerificationTrust, err)
		}
		info.serverChainVerified = true
		if p.certificate != nil {
			if err := p.verifyIdentity(info, state); err != nil {
				return err
			}
			allowClientCertificate = true
		}
		return nil
	}
	if p.certificate != nil {
		config.GetClientCertificate = func(request *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if !allowClientCertificate {
				return nil, info.recordVerificationError(TLSVerificationIdentity, errors.New("TLS server identity was not verified before client certificate selection"))
			}
			if err := request.Context().Err(); err != nil {
				return nil, err
			}
			if err := request.SupportsCertificate(p.certificate); err != nil {
				return &tls.Certificate{}, nil
			}
			info.LocalCertificate = certificateSummary(p.certificate.Leaf)
			return p.certificate, nil
		}
	}
	return config
}

func (p *TLSServerPolicy) config(info *TLSInfo) *tls.Config {
	config := p.baseConfig()
	if p.certificate != nil {
		config.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			info.LocalCertificate = certificateSummary(p.certificate.Leaf)
			return p.certificate, nil
		}
	}
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		info.ServerName = boundedTLSDisplay(hello.ServerName, 253)
		return nil, nil
	}
	if p.clientRoots != nil {
		config.ClientCAs = p.clientRoots
		config.ClientAuth = tls.VerifyClientCertIfGiven
	}
	config.VerifyConnection = func(state tls.ConnectionState) error {
		info.recordConnectionState(state)
		// Go verifies any presented chain for client-auth usage before this
		// callback. Enforce absence here to expose a typed trust failure.
		if p.requireClientCertificate && len(state.PeerCertificates) == 0 {
			return info.recordVerificationError(TLSVerificationTrust, errors.New("TLS peer did not present a required client certificate"))
		}
		return nil
	}
	return config
}

func (p *TLSClientPolicy) verifyChain(state tls.ConnectionState) error {
	if p.nativeVerification {
		if len(state.VerifiedChains) == 0 {
			return errors.New("TLS backend supplied no verified server certificate chain")
		}
		return nil
	}
	chain := state.PeerCertificates
	if len(chain) == 0 {
		return errors.New("TLS peer did not present a server certificate")
	}
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{
		Roots:         p.roots,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return err
}

func (p *TLSClientPolicy) verifyIdentity(info *TLSInfo, state tls.ConnectionState) error {
	if !info.serverChainVerified {
		return info.recordVerificationError(TLSVerificationTrust, errors.New("TLS server certificate chain was not verified"))
	}
	if len(state.PeerCertificates) != 0 && p.identity.matches(state.PeerCertificates[0]) {
		return nil
	}
	return info.recordVerificationError(TLSVerificationIdentity, errors.New("TLS server certificate has no matching subject alternative name"))
}

type tlsIdentity struct {
	dns string
	ip  netip.Addr
}

// MatchesReference reports whether name is the policy's configured identity.
func (p *TLSClientPolicy) MatchesReference(name string) bool {
	id, ok := parseTLSIdentity(name)
	return p != nil && ok && id.ip == p.identity.ip && strings.EqualFold(id.dns, p.identity.dns)
}

func (id tlsIdentity) valid() bool { return id.dns != "" || id.ip.IsValid() }

func (id tlsIdentity) permitsNativeVerification(serverName string) bool {
	if id.ip.IsValid() {
		return serverName == ""
	}
	return strings.EqualFold(id.dns, serverName)
}

func parseTLSIdentity(name string) (tlsIdentity, bool) {
	name = strings.TrimSuffix(name, ".")
	if addr, err := netip.ParseAddr(name); err == nil {
		if addr.Zone() != "" {
			return tlsIdentity{}, false
		}
		return tlsIdentity{ip: addr}, true
	}
	if validTLSDNSName(name) {
		return tlsIdentity{dns: name}, true
	}
	return tlsIdentity{}, false
}

func (id tlsIdentity) matches(cert *x509.Certificate) bool {
	if id.ip.IsValid() {
		for _, candidate := range cert.IPAddresses {
			if addr, ok := netip.AddrFromSlice(candidate); ok && addr == id.ip {
				return true
			}
		}
		return false
	}
	var names []string
	for _, candidate := range cert.DNSNames {
		candidate = strings.TrimSuffix(candidate, ".")
		if suffix, wildcard := strings.CutPrefix(candidate, "*."); wildcard {
			if !strings.Contains(suffix, ".") || !validTLSDNSName(suffix) {
				continue
			}
		} else if !validTLSDNSName(candidate) {
			continue
		}
		names = append(names, candidate)
	}
	// Give Go only valid SAN patterns. The synthetic certificate contains no
	// subject name and filters out wildcards shorter than this profile allows.
	return len(names) != 0 && (&x509.Certificate{DNSNames: names}).VerifyHostname(id.dns) == nil
}

func validTLSDNSName(name string) bool {
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			b := label[i]
			if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '-' {
				return false
			}
		}
	}
	return true
}

func cloneTLSCertificate(source tls.Certificate) (*tls.Certificate, error) {
	if len(source.Certificate) == 0 {
		return nil, errors.New("TLS credential requires a certificate chain")
	}
	signer, ok := source.PrivateKey.(crypto.Signer)
	if !ok || (reflect.ValueOf(signer).Kind() == reflect.Pointer && reflect.ValueOf(signer).IsNil()) {
		return nil, errors.New("TLS credential requires a signing key")
	}
	if !validTLSBuiltinSigningKey(signer) {
		return nil, errors.New("TLS credential has an invalid signing key")
	}
	owned := &tls.Certificate{
		Certificate:                  cloneTLSCertificateBytes(source.Certificate),
		PrivateKey:                   signer,
		SupportedSignatureAlgorithms: slices.Clone(source.SupportedSignatureAlgorithms),
		OCSPStaple:                   bytes.Clone(source.OCSPStaple),
		SignedCertificateTimestamps:  cloneTLSCertificateBytes(source.SignedCertificateTimestamps),
	}
	for i, der := range owned.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, errors.New("invalid TLS credential certificate")
		}
		if i == 0 {
			owned.Leaf = cert
		}
	}
	key, err := marshalTLSCredentialPublicKey(signer.Public())
	if err != nil {
		return nil, errors.New("unsupported TLS credential public key")
	}
	certKey, err := x509.MarshalPKIXPublicKey(owned.Leaf.PublicKey)
	if err != nil || !bytes.Equal(key, certKey) {
		return nil, errors.New("TLS credential key does not match the certificate")
	}
	return owned, nil
}

func validTLSBuiltinSigningKey(signer crypto.Signer) bool {
	switch key := signer.(type) {
	case *rsa.PrivateKey:
		return key.N != nil && key.D != nil && key.N.Sign() > 0 && key.D.Sign() > 0 && key.Validate() == nil
	case *ecdsa.PrivateKey:
		//nolint:staticcheck // Reject incomplete legacy signer values before passing them to crypto/ecdsa.
		if key.X == nil || key.Y == nil || key.D == nil || key.D.Sign() <= 0 {
			return false
		}
		private, err := key.ECDH()
		if err != nil {
			return false
		}
		public, err := key.PublicKey.Bytes()
		return err == nil && bytes.Equal(private.PublicKey().Bytes(), public)
	case ed25519.PrivateKey:
		return validTLSEd25519Key(key)
	case *ed25519.PrivateKey:
		return key != nil && validTLSEd25519Key(*key)
	default:
		return true
	}
}

func validTLSEd25519Key(key ed25519.PrivateKey) bool {
	return len(key) == ed25519.PrivateKeySize && bytes.Equal(key, ed25519.NewKeyFromSeed(key.Seed()))
}

func marshalTLSCredentialPublicKey(key crypto.PublicKey) ([]byte, error) {
	var valid bool
	switch key := key.(type) {
	case *rsa.PublicKey:
		valid = key != nil && key.N != nil && key.N.Sign() > 0 && key.E >= 3
	case *ecdsa.PublicKey:
		//nolint:staticcheck // Legacy signer implementations can supply incomplete coordinates.
		valid = key != nil && key.Curve != nil && key.X != nil && key.Y != nil
	case ed25519.PublicKey:
		valid = len(key) == ed25519.PublicKeySize
	}
	if !valid {
		return nil, errors.New("invalid TLS credential public key")
	}
	return x509.MarshalPKIXPublicKey(key)
}

func cloneTLSCertificateBytes(source [][]byte) [][]byte {
	owned := slices.Clone(source)
	for i, data := range owned {
		owned[i] = bytes.Clone(data)
	}
	return owned
}
