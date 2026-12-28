package auth

import (
	"crypto/fips140"
	"errors"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/internal/authrequest"
	"github.com/sipforge/sipforge-go/internal/milenage"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// AKAPrepareInput supplies independent copies of the selected challenge,
// authorization template, request method and installed callback data.
// Authorization contains an empty response parameter.
type AKAPrepareInput struct {
	Challenge, Authorization sip.Header
	Method                   sip.Method
	Credential               []byte
}

// AKACredential configures one exact realm and username. Use either the
// built-in 16-byte Key and OPc with AcceptSequence, or Respond with optional
// Data. AcceptSequence must atomically validate and persist the authenticated
// sequence for the subscriber. Respond owns authentication and freshness
// validation for its credential and returns a 32-character lowercase
// hexadecimal Digest response. Callbacks for independent requests may run
// concurrently.
type AKACredential struct {
	Realm, Username string
	Key, OPc        []byte
	AcceptSequence  func([6]byte) error
	Data            []byte
	Respond         func(AKAPrepareInput) (string, error)
}

// AKAClient prepares the explicitly enabled no-qop mobile SIP AKA profile.
// It has no credentials in its zero value. A constructed client can prepare
// independent messages concurrently. Its credentials are immutable.
type AKAClient struct {
	credentials map[string]akaCredential
}

type akaCredential struct {
	username       string
	key, opc       [16]byte
	acceptSequence func([6]byte) error
	data           []byte
	respond        func(AKAPrepareInput) (string, error)
}

// NewAKAClient validates and copies credentials, with one credential per
// realm. Keep inputs stable until it returns. Use Supports to check whether
// the runtime permits the AKA algorithms.
func NewAKAClient(credentials ...AKACredential) (*AKAClient, error) {
	client := &AKAClient{credentials: make(map[string]akaCredential, len(credentials))}
	for _, credential := range credentials {
		if !validDigestIdentity(credential.Realm) || credential.Realm == "*" || !validDigestIdentity(credential.Username) {
			return nil, ErrInvalidDigestCredential
		}
		if _, duplicate := client.credentials[credential.Realm]; duplicate {
			return nil, ErrInvalidDigestCredential
		}
		owned := akaCredential{username: strings.Clone(credential.Username)}
		if credential.Respond != nil {
			if len(credential.Key) != 0 || len(credential.OPc) != 0 || credential.AcceptSequence != nil {
				return nil, ErrInvalidDigestCredential
			}
			owned.data = slices.Clone(credential.Data)
			owned.respond = credential.Respond
		} else {
			if len(credential.Key) != len(owned.key) || len(credential.OPc) != len(owned.opc) ||
				credential.AcceptSequence == nil || len(credential.Data) != 0 {
				return nil, ErrInvalidDigestCredential
			}
			copy(owned.key[:], credential.Key)
			copy(owned.opc[:], credential.OPc)
			owned.acceptSequence = credential.AcceptSequence
		}
		client.credentials[strings.Clone(credential.Realm)] = owned
	}
	return client, nil
}

// Supports reports whether this client has configured credentials and the
// running Go process permits the specified AKA algorithm. Prepare checks
// credential availability for the selected realm.
func (client *AKAClient) Supports(algorithm DigestAlgorithm) bool {
	return client != nil && len(client.credentials) != 0 && algorithm.isAKA() && !fips140.Enabled()
}

// Prepare applies the selected AKA credentials to the caller's prepared
// request for its matching 401 or 407. Keep both inputs valid and serialize
// access to the request and its message. All built-in network tokens are
// authenticated before providers run. Providers
// run without locks. An authentication or provider error leaves the request
// unchanged. A later callback error in another realm leaves any side effects
// already committed by earlier callbacks in place.
func (client *AKAClient) Prepare(out *Request, challenge MessageView) error {
	if client == nil || !editableDigestRequest(out) {
		return ErrInvalidRequest
	}
	if challenge == nil {
		return ErrDigestMissingChallenge
	}
	message := out.Message()
	method := message.Method()
	if challenge.IsRequest() || !digestChallengeMethod(method) {
		return ErrInvalidDigestChallenge
	}
	if err := authrequest.CheckRoute(out); err != nil {
		return err
	}
	kind, name, err := digestChallengeRole(challenge.StatusCode())
	if err != nil {
		return err
	}
	challenges := collectDigestFields(challenge, kind, name)
	if len(challenges) == 0 {
		if hasBearerChallenge(challenge, kind, name) {
			return ErrDigestUnsupportedScheme
		}
		return ErrDigestMissingChallenge
	}
	offers, err := selectAKAOffers(challenges)
	if err != nil {
		return err
	}
	if fips140.Enabled() {
		return ErrDigestUnsupportedAlgorithm
	}
	targetText, err := message.RequestTargetText()
	if err != nil {
		return err
	}
	target := string(targetText)
	role, roleName := sip.HeaderAuthorization, "Authorization"
	if kind == sip.HeaderProxyAuthenticate {
		role, roleName = sip.HeaderProxyAuthorization, "Proxy-Authorization"
	}
	existing := collectDigestFields(message, role, roleName)
	staged := make([]akaPreparation, 0, len(offers))
	var stale bool
	for _, offer := range offers {
		prepared, err := client.preflightAKA(offer, role, target, existing, authrequest.StaleUses(out))
		if err == ErrDigestUnavailableCredentials { //nolint:errorlint // A joined rejection for a prior proof must still fail the attempt.
			continue
		}
		if err != nil {
			return err
		}
		staged = append(staged, prepared)
		stale = stale || prepared.stale
	}
	if len(staged) == 0 {
		return ErrDigestUnavailableCredentials
	}
	fields := make([]sip.Header, 0, len(staged))
	for index := range staged {
		field, err := staged[index].authorization(method, target, role)
		if err != nil {
			return err
		}
		fields = append(fields, field)
	}
	return applyPreparedDigestRenewal(out, fields, stale)
}

type akaOffer struct {
	digestChallengeOffer
	header    sip.Header
	algorithm DigestAlgorithm
}

// selectAKAOffers keeps the first offer for each realm's preferred version.
// A selected AKA v2 offer must pass validation without falling back to v1.
func selectAKAOffers(headers []sip.Header) ([]akaOffer, error) {
	var offers []akaOffer
	indices := make(map[string]int)
	for _, header := range headers {
		field, _ := header.Digest()
		token, _ := field.Parameter("algorithm")
		var algorithm DigestAlgorithm
		switch {
		case text.CompareFold([]byte(token), []byte("AKAv1-MD5")) == 0:
			algorithm = DigestAKAv1MD5
		case text.CompareFold([]byte(token), []byte("AKAv2-MD5")) == 0:
			algorithm = DigestAKAv2MD5
		default:
			continue
		}
		realm, _ := field.Parameter("realm")
		if !validDigestIdentity(realm) || realm == "*" {
			return nil, ErrInvalidDigestChallenge
		}
		nonce, _ := field.Parameter("nonce")
		offer := akaOffer{header: header, algorithm: algorithm, digestChallengeOffer: digestChallengeOffer{field: field, realm: realm, nonce: nonce}}
		if index, exists := indices[realm]; exists {
			if algorithm == DigestAKAv2MD5 && offers[index].algorithm == DigestAKAv1MD5 {
				offers[index] = offer
			}
			continue
		}
		indices[realm] = len(offers)
		offers = append(offers, offer)
	}
	if len(offers) == 0 {
		return nil, ErrDigestUnsupportedAlgorithm
	}
	return offers, nil
}

func (client *AKAClient) preflightAKA(offer akaOffer, role sip.HeaderType, target string, existing []sip.Header, staleUses int) (akaPreparation, error) {
	var zero akaPreparation
	prior, sameNonce := digestPriorProof(existing, role, offer.digestChallengeOffer)
	credential, ok := client.credentials[offer.realm]
	if !ok {
		if prior {
			return zero, errors.Join(ErrDigestRejectedCredentials, ErrDigestUnavailableCredentials)
		}
		return zero, ErrDigestUnavailableCredentials
	}
	if _, qop := offer.field.Parameter("qop"); qop {
		return zero, ErrDigestUnsupportedQOP
	}
	stale, _ := offer.field.Stale()
	if prior && (!stale || sameNonce || staleUses >= defaultDigestStaleRetries) {
		return zero, ErrDigestRejectedCredentials
	}
	network, err := decodeAKANonce(offer.nonce)
	if err != nil {
		return zero, err
	}
	algorithm, _ := offer.algorithm.Info()
	params := []sip.DigestParameter{
		{Name: "username", Value: credential.username},
		{Name: "realm", Value: offer.realm},
		{Name: "nonce", Value: offer.nonce},
		{Name: "uri", Value: target},
		{Name: "algorithm", Value: algorithm.Token},
		{Name: "response"},
	}
	if opaque, ok := offer.field.Parameter("opaque"); ok {
		params = append(params, sip.DigestParameter{Name: "opaque", Value: opaque})
	}
	template, err := sip.NewDigestHeader(role, params...)
	if err != nil {
		return zero, ErrInvalidDigestChallenge
	}
	prepared := akaPreparation{offer: offer, credential: credential, template: template, stale: prior && stale}
	if credential.respond == nil {
		authenticated, err := milenage.Authenticate(credential.key, credential.opc, network.rand, network.autn)
		if err != nil {
			return zero, ErrInvalidDigestChallenge
		}
		prepared.authenticated = authenticated
	}
	return prepared, nil
}
