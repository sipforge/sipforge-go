package socket

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// TLSRole identifies the local end of a handshake.
type TLSRole uint8

const (
	TLSRoleClient TLSRole = iota + 1
	TLSRoleServer
)

// TLSVerifyFunc receives a detached, unestablished handshake snapshot. Return
// an error to veto local establishment. The callback has no access to the
// connection and should return promptly when its context is canceled. The
// attempt can complete while the canceled callback is still returning.
type TLSVerifyFunc func(context.Context, TLSInfo) error

// TLSCertificateInfo summarizes one certificate without retaining its raw DER
// or public key. Display strings retain at most 1024 bytes. DNSNames and
// IPAddresses belong to this snapshot and each retains at most 32 names. Each
// DNS entry retains at most 254 bytes, including a possible final dot.
type TLSCertificateInfo struct {
	Subject, Issuer, SerialNumber string
	NotBefore, NotAfter           time.Time
	DNSNames                      []string
	IPAddresses                   []netip.Addr
}

// TLSInfo is a local snapshot of configured policy and observed negotiation.
// AttemptID is stable for the attempt within its handshake manager. Configured
// bounds and cipher choices are distinct from the negotiated Version and
// CipherSuite. Certificate summaries are nil until a certificate is observed
// or selected. Established records the local publication decision.
type TLSInfo struct {
	AttemptID                         uint64
	Role                              TLSRole
	Local, Peer                       netip.AddrPort
	MinVersion, MaxVersion            uint16
	CipherSuites                      []uint16
	HandshakeTimeout                  time.Duration
	PartialWrites                     bool
	CallbackPolicy                    ActiveCallbackPolicy
	Version, CipherSuite              uint16
	ServerName                        string
	LocalCertificate, PeerCertificate *TLSCertificateInfo
	Verification                      TLSVerificationStatus
	Established                       bool

	serverChainVerified bool
}

// TLSVerificationStatus is a set of independently observable failure flags.
// A zero status indicates that no verification failure was observed.
type TLSVerificationStatus uint8

const (
	TLSVerificationTrust TLSVerificationStatus = 1 << iota
	TLSVerificationIdentity
	TLSVerificationApplication
)

// Messages writes descriptions for set flags up to the length of dst and
// returns the number of entries written.
func (s TLSVerificationStatus) Messages(dst []string) int {
	var n int
	for _, flag := range [...]TLSVerificationStatus{TLSVerificationTrust, TLSVerificationIdentity, TLSVerificationApplication} {
		if n == len(dst) {
			break
		}
		if s&flag != 0 {
			dst[n] = tlsVerificationMessage(flag)
			n++
		}
	}
	return n
}

// TLSVerificationError reports a local verification failure. Its text omits
// certificate contents, configured identities and callback error text. Err is
// available through Unwrap for callers that need the underlying cause.
type TLSVerificationError struct {
	Status TLSVerificationStatus
	Err    error
}

func (e *TLSVerificationError) Error() string { return tlsVerificationMessage(e.Status) }
func (e *TLSVerificationError) Unwrap() error { return e.Err }

func tlsVerificationMessage(status TLSVerificationStatus) string {
	switch status {
	case TLSVerificationTrust:
		return "TLS peer certificate trust verification failed"
	case TLSVerificationIdentity:
		return "TLS peer service identity verification failed"
	case TLSVerificationApplication:
		return "TLS application verification failed"
	default:
		return "TLS verification failed"
	}
}

func certificateSummary(cert *x509.Certificate) *TLSCertificateInfo {
	if cert == nil {
		return nil
	}
	const maxNames = 32
	const maxDisplay = 1024
	info := &TLSCertificateInfo{
		Subject:   boundedTLSDisplay(cert.Subject.String(), maxDisplay),
		Issuer:    boundedTLSDisplay(cert.Issuer.String(), maxDisplay),
		NotBefore: cert.NotBefore,
		NotAfter:  cert.NotAfter,
	}
	if cert.SerialNumber != nil {
		info.SerialNumber = boundedTLSDisplay(cert.SerialNumber.String(), maxDisplay)
	}
	for _, name := range cert.DNSNames[:min(len(cert.DNSNames), maxNames)] {
		info.DNSNames = append(info.DNSNames, boundedTLSDisplay(name, 254))
	}
	for _, ip := range cert.IPAddresses[:min(len(cert.IPAddresses), maxNames)] {
		if addr, ok := netip.AddrFromSlice(ip); ok {
			info.IPAddresses = append(info.IPAddresses, addr)
		}
	}
	return info
}

func boundedTLSDisplay(value string, limit int) string {
	if len(value) > limit {
		for limit > 0 && !utf8.RuneStart(value[limit]) {
			limit--
		}
		value = value[:limit]
	}
	return strings.Clone(value)
}

func (info *TLSCertificateInfo) clone() *TLSCertificateInfo {
	if info == nil {
		return nil
	}
	copy := *info
	copy.DNSNames = slices.Clone(info.DNSNames)
	copy.IPAddresses = slices.Clone(info.IPAddresses)
	return &copy
}

func (info TLSInfo) clone() TLSInfo {
	info.CipherSuites = slices.Clone(info.CipherSuites)
	info.LocalCertificate = info.LocalCertificate.clone()
	info.PeerCertificate = info.PeerCertificate.clone()
	return info
}

func (info *TLSInfo) recordConnectionState(state tls.ConnectionState) {
	if state.Version != 0 {
		info.Version = state.Version
	}
	if state.CipherSuite != 0 {
		info.CipherSuite = state.CipherSuite
	}
	if state.ServerName != "" {
		info.ServerName = boundedTLSDisplay(state.ServerName, 253)
	}
	if len(state.PeerCertificates) != 0 && info.PeerCertificate == nil {
		info.PeerCertificate = certificateSummary(state.PeerCertificates[0])
	}
}

func (info *TLSInfo) recordHandshakeError(err error) error {
	// crypto/tls returns policy errors and its certificate error directly.
	// Other errors can describe caller work and remain opaque to settlement.
	switch failure := err.(type) { //nolint:errorlint // Match the direct TLS errors without traversing application wrappers.
	case *TLSVerificationError:
		info.Verification |= failure.Status
		return err
	case *tls.CertificateVerificationError:
		if len(failure.UnverifiedCertificates) != 0 && info.PeerCertificate == nil {
			info.PeerCertificate = certificateSummary(failure.UnverifiedCertificates[0])
		}
		if _, ok := failure.Err.(x509.HostnameError); ok { //nolint:errorlint // crypto/tls provides the direct hostname error.
			return info.recordVerificationError(TLSVerificationIdentity, err)
		}
		return info.recordVerificationError(TLSVerificationTrust, err)
	}
	return err
}

func (info *TLSInfo) recordVerificationError(status TLSVerificationStatus, err error) error {
	if err == nil {
		return nil
	}
	info.Verification |= status
	return &TLSVerificationError{Status: status, Err: err}
}

func (info *TLSInfo) recordApplicationError(err error) error {
	return info.recordVerificationError(TLSVerificationApplication, err)
}
