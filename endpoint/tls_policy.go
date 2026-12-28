package endpoint

import (
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
	"github.com/sipforge/sipforge-go/transport"
)

// TLSOptions configures the version range and negotiation deadline.
type TLSOptions = transport.TLSOptions

// TLSClientOptions configures server authentication and local credentials.
type TLSClientOptions = transport.TLSClientOptions

// TLSServerOptions supplies the listener's TLS identity and client trust.
type TLSServerOptions = transport.TLSServerOptions

// TLSVerifyFunc reviews a detached local handshake snapshot.
type TLSVerifyFunc = transport.TLSVerifyFunc

// TLSClientPolicy holds one validated, immutable outgoing TLS configuration.
type TLSClientPolicy = transport.TLSClientPolicy

// NewTLSClientPolicy validates the client TLS configuration.
func NewTLSClientPolicy(options TLSClientOptions) (*TLSClientPolicy, error) {
	policy, err := transport.NewTLSClientPolicy(options)
	return policy, endpointError("configure TLS client policy", "", err)
}

func newTLSServerPolicy(options TLSServerOptions) (*socket.TLSServerPolicy, error) {
	return socket.NewTLSServerPolicy(socket.TLSServerOptions{
		TLSOptions: transportpolicy.SocketOptions(options.TLSOptions), Certificate: options.Certificate,
		ClientRoots: options.ClientRoots, RequireClientCertificate: options.RequireClientCertificate,
		Verify: transportpolicy.SocketVerify(options.Verify),
	})
}

// TLSRole identifies the local end of a negotiation.
type TLSRole = transport.TLSRole

const (
	TLSRoleClient = transport.TLSRoleClient
	TLSRoleServer = transport.TLSRoleServer
)

// TLSCertificateInfo is a bounded summary of certificate identifiers and dates.
type TLSCertificateInfo = transport.TLSCertificateInfo

// TLSVerificationStatus records independent local certificate or application failures.
type TLSVerificationStatus = transport.TLSVerificationStatus

const (
	TLSVerificationTrust       = transport.TLSVerificationTrust
	TLSVerificationIdentity    = transport.TLSVerificationIdentity
	TLSVerificationApplication = transport.TLSVerificationApplication
)

// TLSVerificationError reports a typed local verification failure.
type TLSVerificationError = transport.TLSVerificationError

// TLSInfo is a detached snapshot of one local TLS attempt.
type TLSInfo = transport.TLSInfo
