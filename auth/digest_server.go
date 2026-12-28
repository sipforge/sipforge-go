package auth

import (
	"errors"
	"strings"

	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrDigestNoAuthorization indicates that the configured realm and role
	// have no applicable Digest field.
	ErrDigestNoAuthorization = errors.New("SIP Digest authorization is unavailable")
	// ErrInvalidDigestAuthorization indicates an incomplete or invalid field.
	ErrInvalidDigestAuthorization = errors.New("invalid SIP Digest authorization")
	// ErrDigestProofMismatch indicates that the received proof differs from
	// the result computed with the supplied account credential.
	ErrDigestProofMismatch = errors.New("SIP Digest proof does not match")
)

// DigestRole determines the challenge and authorization field family.
type DigestRole uint8

const (
	DigestOrigin DigestRole = iota + 1 // Origin authentication with status 401.
	DigestProxy                        // Proxy authentication with status 407.
)

// DigestLookup carries the selected identity, algorithm and request data
// during a server credential lookup. Receive and Authorization are borrowed
// for the call. Clone or retain any request data needed afterward.
type DigestLookup struct {
	Username      string
	Realm         string
	Algorithm     DigestAlgorithm
	Receive       MessageView
	Authorization sip.Header
}

// DigestVerification is an owned snapshot for the application's nonce,
// request target and authorization policies. SuggestedStatus is a local
// recommendation. Algorithm may be zero when selection failed.
type DigestVerification struct {
	SuggestedStatus int
	Algorithm       DigestAlgorithm
	Username        string
	Realm           string
	URI             string
	Nonce           string
	CNonce          string
	NonceCount      uint32
}

// DigestServerOptions configures an origin or proxy for one realm. A zero
// Role selects DigestOrigin. Lookup runs synchronously during verification
// and must support concurrent calls if the server is shared.
type DigestServerOptions struct {
	Role   DigestRole
	Realm  string
	Policy DigestPolicy
	// Lookup supplies a password or precomputed HA1 for the selected user.
	// Empty returned Username or Realm inherits the query value.
	// A nonnil empty slice supplies an empty password. Keep returned password
	// bytes stable until Verify returns.
	Lookup func(DigestLookup) (DigestCredential, error)
}

// DigestServer attaches challenges and verifies proofs for one configured
// role and realm. Its configuration is immutable. Use NewDigestServer to
// construct it and serialize access to each supplied message.
type DigestServer struct {
	realm             string
	policy            DigestPolicy
	challengeStatus   int
	challengeKind     sip.HeaderType
	authorizationKind sip.HeaderType
	authorizationName string
	lookup            func(DigestLookup) (DigestCredential, error)
}

// NewDigestServer constructs a server with copied configuration. A nil
// lookup permits challenge attachment. Verification requires a lookup.
func NewDigestServer(options DigestServerOptions) (*DigestServer, error) {
	if !validDigestIdentity(options.Realm) {
		return nil, ErrInvalidDigestChallenge
	}
	server := &DigestServer{
		realm: strings.Clone(options.Realm), policy: options.Policy, lookup: options.Lookup,
	}
	switch options.Role {
	case 0, DigestOrigin:
		server.challengeStatus = 401
		server.challengeKind, server.authorizationKind = sip.HeaderWWWAuthenticate, sip.HeaderAuthorization
		server.authorizationName = "Authorization"
	case DigestProxy:
		server.challengeStatus = 407
		server.challengeKind, server.authorizationKind = sip.HeaderProxyAuthenticate, sip.HeaderProxyAuthorization
		server.authorizationName = "Proxy-Authorization"
	default:
		return nil, ErrInvalidDigestChallenge
	}
	return server, nil
}

func digestChallengeMethod(method sip.Method) bool {
	switch method.Kind() {
	case sip.MethodInvalid, sip.MethodAck, sip.MethodCancel:
		return false
	default:
		return true
	}
}
