package transport

import (
	"crypto/tls"
	"crypto/x509"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// TLSOptions configures the version range and negotiation deadline. Zero
// bounds select TLS 1.2 through TLS 1.3. Zero timeout selects ten seconds.
// An empty cipher list delegates suite selection to Go. The cipher list
// selects supported TLS 1.2 suites.
type TLSOptions = transportpolicy.Options

// TLSClientOptions configures server authentication and local credentials.
// ExpectedIdentity is a DNS name in ASCII form or an IP literal. ServerName
// independently configures DNS SNI. An empty value or IP literal omits SNI.
// Nil Roots selects system trust. Native FIPS and BoringCrypto verification
// require compatible reference identity and SNI.
type TLSClientOptions struct {
	TLSOptions
	Roots            *x509.CertPool
	ExpectedIdentity string
	ServerName       string
	Certificate      *tls.Certificate
	Verify           TLSVerifyFunc
}

// TLSServerOptions supplies the listener's TLS identity and client trust.
// ClientRoots enables verification of optional client certificates. Requiring
// one also requires ClientRoots. Credentials and trust pool membership are
// snapshotted. Certificates already added to ClientRoots must stay immutable.
// Private keys, trust constraints and verifiers remain caller-owned and must
// support concurrent calls. Keys and trust constraints run synchronously in
// Go's TLS backend and must return in bounded time.
type TLSServerOptions struct {
	TLSOptions
	Certificate              tls.Certificate
	ClientRoots              *x509.CertPool
	RequireClientCertificate bool
	Verify                   TLSVerifyFunc
}

// TLSVerifyFunc reviews a detached local handshake snapshot before the
// transport is established. Return an error to veto the connection. The
// callback may overlap with other attempts and should return promptly when
// ctx ends. A timed-out attempt can finish while its callback is returning.
type TLSVerifyFunc = transportpolicy.VerifyFunc

// TLSClientPolicy holds one validated, immutable outgoing TLS configuration.
// Reuse the instance for acquisitions that may share a connection. Do not copy
// or replace a policy in use. Private keys, trust constraints and verifiers
// must support concurrent use. The Go backend invokes keys and trust
// constraints synchronously so they must return in bounded time.
type TLSClientPolicy transportpolicy.Client

// MatchesReferenceIdentity reports whether name is the policy's configured
// DNS or IP identity for server authentication.
func (p *TLSClientPolicy) MatchesReferenceIdentity(name string) bool {
	backend := transportpolicy.Backend((*transportpolicy.Client)(p))
	return backend != nil && backend.MatchesReference(name)
}

// NewTLSClientPolicy validates the configuration and snapshots trust pool
// membership, public credentials and the supported cipher list. Certificates
// already added to trust pools must remain immutable. A successful policy
// requires server chain and reference identity verification.
func NewTLSClientPolicy(options TLSClientOptions) (*TLSClientPolicy, error) {
	policy, err := socket.NewTLSClientPolicy(socket.TLSClientOptions{
		TLSOptions: transportpolicy.SocketOptions(options.TLSOptions), Roots: options.Roots,
		ExpectedIdentity: options.ExpectedIdentity, ServerName: options.ServerName,
		Certificate: options.Certificate, Verify: transportpolicy.SocketVerify(options.Verify),
	})
	if err != nil {
		return nil, err
	}
	return (*TLSClientPolicy)(transportpolicy.WrapClient(policy)), nil
}

// TLSRole identifies the local end of a negotiation.
type TLSRole = socket.TLSRole

const (
	TLSRoleClient TLSRole = socket.TLSRoleClient // The local endpoint initiated TLS.
	TLSRoleServer TLSRole = socket.TLSRoleServer // The local endpoint accepted TLS.
)

// TLSCertificateInfo is a bounded summary of certificate identifiers and dates.
// Its slices belong to the snapshot in which it was returned.
type TLSCertificateInfo = socket.TLSCertificateInfo

// TLSVerificationStatus records independent local certificate or application
// verification failures. Zero means no failure was reported.
type TLSVerificationStatus = socket.TLSVerificationStatus

const (
	TLSVerificationTrust       = socket.TLSVerificationTrust       // The peer chain was not trusted.
	TLSVerificationIdentity    = socket.TLSVerificationIdentity    // The peer identity did not match.
	TLSVerificationApplication = socket.TLSVerificationApplication // The configured verifier vetoed the attempt.
)

// TLSVerificationError reports a typed local verification failure and can
// unwrap to its underlying cause. The error text omits certificate contents
// and caller callback error text.
type TLSVerificationError = socket.TLSVerificationError

// TLSInfo is a detached local negotiation snapshot. AttemptID identifies the
// attempt within its owner. Established describes local publication.
type TLSInfo = transportpolicy.Snapshot
