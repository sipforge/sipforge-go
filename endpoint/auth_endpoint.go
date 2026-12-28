package endpoint

import (
	"errors"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/internal/authrequest"
	"github.com/sipforge/sipforge-go/sip"
)

// The endpoint Digest adapter uses the algorithm and credential contracts
// defined by auth.
type (
	DigestAlgorithm        = auth.DigestAlgorithm
	DigestAlgorithmInfo    = auth.DigestAlgorithmInfo
	DigestPolicy           = auth.DigestPolicy
	DigestCredential       = auth.DigestCredential
	DigestRole             = auth.DigestRole
	DigestVerification     = auth.DigestVerification
	DigestChallengeOptions = auth.DigestChallengeOptions
)

const (
	DigestMD5       = auth.DigestMD5
	DigestSHA256    = auth.DigestSHA256
	DigestSHA512256 = auth.DigestSHA512256
	DigestAKAv1MD5  = auth.DigestAKAv1MD5
	DigestAKAv2MD5  = auth.DigestAKAv2MD5
	DigestOrigin    = auth.DigestOrigin
	DigestProxy     = auth.DigestProxy
)

var (
	ErrDigestMissingChallenge       = auth.ErrDigestMissingChallenge
	ErrInvalidDigestChallenge       = auth.ErrInvalidDigestChallenge
	ErrDigestUnsupportedAlgorithm   = auth.ErrDigestUnsupportedAlgorithm
	ErrDigestUnsupportedQOP         = auth.ErrDigestUnsupportedQOP
	ErrDigestUnavailableCredentials = auth.ErrDigestUnavailableCredentials
	ErrDigestRejectedCredentials    = auth.ErrDigestRejectedCredentials
	ErrInvalidDigestCredential      = auth.ErrInvalidDigestCredential
	ErrDigestUnsupportedScheme      = auth.ErrDigestUnsupportedScheme
	ErrDigestNoAuthorization        = auth.ErrDigestNoAuthorization
	ErrInvalidDigestAuthorization   = auth.ErrInvalidDigestAuthorization
	ErrDigestProofMismatch          = auth.ErrDigestProofMismatch
)

// PrepareDigest renews a caller-owned request for the matching 401 or 407.
// Success returns a second reference to the same send. Keep both inputs valid
// and serialize access to the request across all handles.
func (out *SendContext) PrepareDigest(client *auth.DigestClient, challenge MessageView) (*SendContext, error) {
	const op = "prepare SIP Digest authorization"
	if client == nil || !editableDigestRequest(out) {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	if err := client.Prepare(bindAuthRequest(out), challenge); err != nil {
		if errors.Is(err, auth.ErrDigestNonceCapacity) {
			err = ErrEndpointCapacity
		}
		return nil, endpointError(op, "", err)
	}
	return out.Retain(), nil
}

// PrepareInitialDigest applies configured initial authorization. The caller
// keeps ownership and serializes access across all handles to this request.
func (out *SendContext) PrepareInitialDigest(client *auth.DigestClient) error {
	const op = "prepare initial SIP Digest authorization"
	if client == nil || !editableDigestRequest(out) {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	return endpointError(op, "", client.PrepareInitial(bindAuthRequest(out)))
}

// PrepareAKA applies AKA authorization for the request's matching 401 or 407.
// Success returns a second reference. Keep both inputs valid and serialize
// access across handles to the request.
func (out *SendContext) PrepareAKA(client *auth.AKAClient, challenge MessageView) (*SendContext, error) {
	const op = "prepare SIP AKA authorization"
	if client == nil || !editableDigestRequest(out) {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	if err := client.Prepare(bindAuthRequest(out), challenge); err != nil {
		return nil, endpointError(op, "", err)
	}
	return out.Retain(), nil
}

// PrepareInitialBearer applies the configured Bearer credential to an initial
// REGISTER. The caller owns the prepared message and serializes access to it.
func (out *SendContext) PrepareInitialBearer(client *auth.BearerClient) error {
	const op = "prepare initial SIP Bearer authorization"
	if client == nil || !editableDigestRequest(out) {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	err := client.PrepareInitial(bindAuthRequest(out))
	if errors.Is(err, auth.ErrInvalidRequest) {
		err = ErrInvalidTransaction
	}
	return endpointError(op, "", err)
}

// DigestLookup carries the borrowed endpoint context and selected authorization
// during one credential lookup.
type DigestLookup struct {
	Username      string
	Realm         string
	Algorithm     DigestAlgorithm
	Receive       *ReceiveContext
	Authorization sip.Header
}

// DigestServerOptions configures an origin or proxy for one realm. A zero
// role selects the origin. Lookup runs synchronously during verification.
type DigestServerOptions struct {
	Role   DigestRole
	Realm  string
	Policy DigestPolicy
	// Lookup supplies a password or precomputed HA1. Empty returned Username
	// or Realm inherits the query value. A nonnil empty slice supplies an
	// empty password. Keep password bytes stable until Verify returns.
	// Support concurrent calls when sharing the server.
	Lookup func(DigestLookup) (DigestCredential, error)
}

// DigestServer attaches challenges and verifies credentials on endpoint
// messages. Its configuration is immutable.
type DigestServer struct {
	engine *auth.DigestServer
}

// NewDigestServer copies configuration for one realm. A nil credential
// lookup permits challenges and makes verification unavailable.
func NewDigestServer(options DigestServerOptions) (*DigestServer, error) {
	config := auth.DigestServerOptions{Role: options.Role, Realm: options.Realm, Policy: options.Policy}
	if lookup := options.Lookup; lookup != nil {
		config.Lookup = func(query auth.DigestLookup) (DigestCredential, error) {
			return lookup(DigestLookup{
				Username: query.Username, Realm: query.Realm, Algorithm: query.Algorithm,
				Receive: query.Receive.(authReceiveView).in, Authorization: query.Authorization,
			})
		}
	}
	server, err := auth.NewDigestServer(config)
	if err != nil {
		return nil, err
	}
	return &DigestServer{engine: server}, nil
}

// AttachChallenge appends a Digest offer to an editable, prepared response.
// An error leaves the response and its ownership unchanged.
func (server *DigestServer) AttachChallenge(out *SendContext, options DigestChallengeOptions) error {
	const op = "attach SIP Digest challenge"
	if server == nil || !out.ownedEditable() {
		return endpointError(op, "", ErrInvalidDigestChallenge)
	}
	return endpointError(op, "", server.engine.AttachChallenge(out.Message(), options))
}

// Verify checks the selected Digest proof and yields a suggested SIP status.
// The caller owns nonce, replay, URI and authorization policies.
func (server *DigestServer) Verify(in *ReceiveContext) (DigestVerification, error) {
	const op = "verify SIP Digest authorization"
	if server == nil {
		return DigestVerification{}, endpointError(op, "", ErrInvalidDigestAuthorization)
	}
	var view auth.MessageView
	if message := in.Message(); message != nil {
		view = authReceiveView{MessageView: message, in: in}
	}
	result, err := server.engine.Verify(view)
	return result, endpointError(op, "", err)
}

type authReceiveView struct {
	MessageView
	in *ReceiveContext
}

func editableDigestRequest(out *SendContext) bool {
	return out.ownedEditable() && out.Message().IsRequest()
}

func bindAuthRequest(out *SendContext) *auth.Request {
	return authrequest.Bind(out.Message(), &out.shared.digestStaleUses, func() error {
		if rewrite := out.shared.strictRoute.Rewrite(); rewrite != nil && !rewrite.Intact() {
			return ErrRouteChanged
		}
		return nil
	}, func() error {
		_, err := out.RestoreRequestRoute()
		return err
	})
}
