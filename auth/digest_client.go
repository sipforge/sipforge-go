package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrDigestMissingChallenge indicates that no Digest challenge was supplied for the response role.
	ErrDigestMissingChallenge = errors.New("SIP Digest challenge is missing")
	// ErrInvalidDigestChallenge indicates an incomplete or inapplicable challenge.
	ErrInvalidDigestChallenge = errors.New("invalid SIP Digest challenge")
	// ErrDigestUnsupportedAlgorithm indicates that the policy does not enable the offered algorithm.
	ErrDigestUnsupportedAlgorithm = errors.New("SIP Digest algorithm is unsupported")
	// ErrDigestUnsupportedQOP indicates that the offer lacks a supported quality of protection.
	ErrDigestUnsupportedQOP = errors.New("SIP Digest quality of protection is unsupported")
	// ErrDigestUnavailableCredentials indicates that no installed credential applies.
	ErrDigestUnavailableCredentials = errors.New("SIP Digest credentials are unavailable")
	// ErrDigestRejectedCredentials indicates a rejected proof or exhausted stale retry allowance.
	ErrDigestRejectedCredentials = errors.New("SIP Digest credentials were rejected")
	// ErrInvalidDigestCredential indicates an invalid installed credential.
	ErrInvalidDigestCredential = errors.New("invalid SIP Digest credential")
	// ErrDigestNonceCapacity indicates that the client cannot track another
	// nonce or the nonce's use count is exhausted.
	ErrDigestNonceCapacity = errors.New("SIP Digest nonce capacity exhausted")
)

const (
	defaultDigestNonces       = 256
	defaultDigestStaleRetries = 1
)

// DigestCredential supplies a password or a precomputed hexadecimal HA1.
// The client copies Password. A plain credential can use "*" as its realm.
// A precomputed credential requires an exact realm and uses MD5 if Algorithm
// is zero. A nonzero Algorithm restricts a plain credential as well.
type DigestCredential struct {
	Realm     string
	Username  string
	Password  []byte
	HA1       string
	Algorithm DigestAlgorithm
}

// DigestInitialAuthorization selects the realm and algorithm for an optional
// initial origin Authorization field with an empty proof.
type DigestInitialAuthorization struct {
	Realm     string
	Algorithm DigestAlgorithm
}

// DigestClientOptions configures a client. A nil Initial leaves fresh
// requests unchanged. Zero limits select 256 tracked nonces and one stale
// replacement per prepared request.
type DigestClientOptions struct {
	Policy          DigestPolicy
	Initial         *DigestInitialAuthorization
	MaxNonces       int
	MaxStaleRetries int
}

// DigestClient owns SIP Digest credentials and nonce counts. Its zero value
// uses the default policy and limits. Serialize parent changes across a
// delegation chain. Other operations may run concurrently on independent
// prepared messages. A DigestClient must not be copied after first use.
type DigestClient struct {
	mu          sync.Mutex
	options     DigestClientOptions
	credentials []DigestCredential
	parent      *DigestClient
	nonces      map[digestNonceKey]digestNonceState
}

type digestNonceKey struct {
	role                   sip.HeaderType
	algorithm              DigestAlgorithm
	realm, identity, nonce string
}

type digestNonceState struct {
	cnonce string
	count  uint32
}

// NewDigestClient constructs an independent client with the supplied policy.
// It copies Initial when present.
func NewDigestClient(options DigestClientOptions) (*DigestClient, error) {
	if options.MaxNonces < 0 || options.MaxStaleRetries < 0 {
		return nil, errors.New("invalid SIP Digest client limits")
	}
	if initial := options.Initial; initial != nil {
		if !validDigestIdentity(initial.Realm) || initial.Realm == "*" {
			return nil, ErrInvalidDigestCredential
		}
		if !options.Policy.Supports(initial.Algorithm) {
			return nil, ErrDigestUnsupportedAlgorithm
		}
		copy := *initial
		copy.Realm = strings.Clone(initial.Realm)
		options.Initial = &copy
	}
	return &DigestClient{options: options}, nil
}

// SetCredentials replaces the client's local credential list atomically.
// Invalid input leaves the previous list in place. Nonce counts already
// used by the session remain charged to its configured limit.
func (c *DigestClient) SetCredentials(credentials []DigestCredential) error {
	if c == nil {
		return ErrInvalidDigestCredential
	}
	for _, credential := range credentials {
		if !validDigestCredential(credential) {
			return ErrInvalidDigestCredential
		}
	}
	owned := cloneDigestCredentials(credentials)
	c.mu.Lock()
	c.credentials = owned
	c.mu.Unlock()
	return nil
}

func validDigestIdentity(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for i := range len(s) {
		if s[i] < ' ' && s[i] != '\t' || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func validDigestCredential(credential DigestCredential) bool {
	if !validDigestIdentity(credential.Realm) || !validDigestIdentity(credential.Username) {
		return false
	}
	if credential.Algorithm != 0 {
		if _, ok := credential.Algorithm.Info(); !ok || credential.Algorithm.isAKA() {
			return false
		}
	}
	if credential.HA1 == "" {
		return true
	}
	if credential.Realm == "*" || len(credential.Password) != 0 {
		return false
	}
	algorithm := credential.Algorithm
	if algorithm == 0 {
		algorithm = DigestMD5
	}
	_, err := normalizeDigestHA1(algorithm, credential.HA1)
	return err == nil
}

func cloneDigestCredentials(credentials []DigestCredential) []DigestCredential {
	owned := slices.Clone(credentials)
	for i := range owned {
		owned[i].Realm = strings.Clone(owned[i].Realm)
		owned[i].Username = strings.Clone(owned[i].Username)
		owned[i].Password = slices.Clone(owned[i].Password)
		owned[i].HA1 = strings.Clone(owned[i].HA1)
	}
	return owned
}

// Clone makes a standalone client with the current effective credentials
// and policy. The clone develops its own nonce state.
func (c *DigestClient) Clone() *DigestClient {
	if c == nil {
		return nil
	}
	return &DigestClient{options: c.options, credentials: cloneDigestCredentials(c.effectiveCredentials())}
}

// SetParent delegates credential selection to parent. Passing nil restores
// the local list. An assignment that would create a cycle is rejected.
// Serialize this operation across clients in the same delegation chain.
func (c *DigestClient) SetParent(parent *DigestClient) error {
	if c == nil {
		return ErrInvalidDigestCredential
	}
	seen := map[*DigestClient]struct{}{c: {}}
	for next := parent; next != nil; {
		if _, exists := seen[next]; exists {
			return errors.New("cycle in SIP Digest credential delegation")
		}
		seen[next] = struct{}{}
		next.mu.Lock()
		p := next.parent
		next.mu.Unlock()
		next = p
	}
	c.mu.Lock()
	c.parent = parent
	c.mu.Unlock()
	return nil
}

func (c *DigestClient) effectiveCredentials() []DigestCredential {
	seen := make(map[*DigestClient]struct{})
	for next := c; next != nil; {
		if _, exists := seen[next]; exists {
			return nil
		}
		seen[next] = struct{}{}
		next.mu.Lock()
		parent, local := next.parent, next.credentials
		next.mu.Unlock()
		if parent == nil {
			return local
		}
		next = parent
	}
	return nil
}

func selectDigestCredential(credentials []DigestCredential, algorithm DigestAlgorithm, realm string) (DigestCredential, bool) {
	var wildcard DigestCredential
	for _, credential := range credentials {
		if credential.HA1 != "" {
			applies := credential.Algorithm == algorithm || credential.Algorithm == 0 && algorithm == DigestMD5
			if applies && credential.Realm == realm {
				return credential, true
			}
			continue
		}
		if credential.Algorithm != 0 && credential.Algorithm != algorithm {
			continue
		}
		if credential.Realm == "*" {
			if wildcard.Username == "" {
				wildcard = credential
			}
		} else if text.CompareFold([]byte(credential.Realm), []byte(realm)) == 0 {
			return credential, true
		}
	}
	return wildcard, wildcard.Username != ""
}

type digestAttemptInput struct {
	status               int
	challenges, existing []sip.Header
	method, target       string
	staleUses            int
}

type digestChallengeOffer struct {
	field sip.DigestField
	realm string
	nonce string
}

func digestOfferGroups(challenges []sip.Header, kind sip.HeaderType) [][]digestChallengeOffer {
	var grouped [][]digestChallengeOffer
	indices := make(map[string]int)
	for _, header := range challenges {
		field, ok := header.Digest()
		if !ok || header.Type() != kind {
			continue
		}
		realm, hasRealm := field.Parameter("realm")
		nonce, hasNonce := field.Parameter("nonce")
		if !hasRealm || !hasNonce || nonce == "" {
			continue
		}
		index, exists := indices[realm]
		if !exists {
			index = len(grouped)
			indices[realm] = index
			grouped = append(grouped, nil)
		}
		grouped[index] = append(grouped[index], digestChallengeOffer{field: field, realm: realm, nonce: nonce})
	}
	return grouped
}

func (policy DigestPolicy) selectDigestOffer(field sip.DigestField) (algorithm DigestAlgorithm, qop string, emitAlgorithm bool, err error) {
	token, emitAlgorithm := field.Parameter("algorithm")
	algorithm = DigestMD5
	if emitAlgorithm {
		algorithm, _ = policy.Lookup(token)
	}
	if !policy.Supports(algorithm) {
		return 0, "", false, ErrDigestUnsupportedAlgorithm
	}
	_, hasQOP := field.Parameter("qop")
	if !hasQOP && !emitAlgorithm && policy.LegacyNoQOP {
		return algorithm, "", false, nil
	}
	if hasQOP && !slices.ContainsFunc(field.QOPOptions(), func(option string) bool {
		return text.CompareFold([]byte(option), []byte("auth")) == 0
	}) {
		return 0, "", false, ErrDigestUnsupportedQOP
	}
	return algorithm, "auth", true, nil
}

func (c *DigestClient) prepareDigest(input digestAttemptInput, apply func([]sip.Header, bool) error) error {
	if c == nil {
		return ErrDigestUnavailableCredentials
	}
	var challengeKind, outputKind sip.HeaderType
	switch input.status {
	case 401:
		challengeKind, outputKind = sip.HeaderWWWAuthenticate, sip.HeaderAuthorization
	case 407:
		challengeKind, outputKind = sip.HeaderProxyAuthenticate, sip.HeaderProxyAuthorization
	default:
		return ErrInvalidDigestChallenge
	}
	if len(input.challenges) == 0 {
		return ErrDigestMissingChallenge
	}
	offers := digestOfferGroups(input.challenges, challengeKind)
	if len(offers) == 0 {
		return ErrInvalidDigestChallenge
	}
	credentials := c.effectiveCredentials()
	c.mu.Lock()
	defer c.mu.Unlock()
	additions := digestNonceUpdates{states: make(map[digestNonceKey]digestNonceState)}
	var headers []sip.Header
	var refused error
	staleUsed := false
	for _, realm := range offers {
		header, stale, err := c.prepareDigestRealm(input, outputKind, realm, credentials, &additions)
		switch {
		case err == nil:
			headers = append(headers, header)
			staleUsed = staleUsed || stale
		case errors.Is(err, ErrDigestUnsupportedAlgorithm), errors.Is(err, ErrDigestUnsupportedQOP), errors.Is(err, ErrDigestUnavailableCredentials):
			// A refused realm would otherwise keep its rejected proof
			// when the caller applies fields for other realms.
			if prior, _ := digestPriorProof(input.existing, outputKind, realm[0]); prior {
				return errors.Join(ErrDigestRejectedCredentials, err)
			}
			refused = preferDigestRefusal(refused, err)
		default:
			return err
		}
	}
	if len(headers) == 0 {
		return refused
	}
	if err := apply(headers, staleUsed); err != nil {
		return err
	}
	if len(additions.states) != 0 {
		if c.nonces == nil {
			c.nonces = additions.states
		} else {
			maps.Copy(c.nonces, additions.states)
		}
	}
	return nil
}

func preferDigestRefusal(current, next error) error {
	switch {
	case current == nil || errors.Is(next, ErrDigestUnavailableCredentials):
		return next
	case errors.Is(current, ErrDigestUnsupportedAlgorithm) && errors.Is(next, ErrDigestUnsupportedQOP):
		return next
	default:
		return current
	}
}

func (c *DigestClient) prepareDigestRealm(input digestAttemptInput, role sip.HeaderType, offers []digestChallengeOffer,
	credentials []DigestCredential, additions *digestNonceUpdates) (sip.Header, bool, error) {
	var refused error
	for _, offer := range offers {
		algorithm, qop, emitAlgorithm, err := c.options.Policy.selectDigestOffer(offer.field)
		if err != nil {
			refused = preferDigestRefusal(refused, err)
			continue
		}
		prior, sameNonce := digestPriorProof(input.existing, role, offer)
		stale, _ := offer.field.Stale()
		stale = stale && prior
		maxStale := c.options.MaxStaleRetries
		if maxStale == 0 {
			maxStale = defaultDigestStaleRetries
		}
		if prior && (!stale || sameNonce || input.staleUses >= maxStale) {
			return sip.Header{}, false, ErrDigestRejectedCredentials
		}
		credential, found := selectDigestCredential(credentials, algorithm, offer.realm)
		if !found {
			refused = preferDigestRefusal(refused, ErrDigestUnavailableCredentials)
			continue
		}
		var nonce digestNonceState
		if qop != "" {
			key := digestNonceKey{role: role, algorithm: algorithm, realm: offer.realm, identity: credential.Username, nonce: offer.nonce}
			nonce, err = c.stageDigestNonce(key, additions)
			if err != nil {
				return sip.Header{}, false, err
			}
		}
		proof, err := digestProof(algorithm, credential.Username, offer.realm, credential.Password, credential.HA1,
			input.method, input.target, offer.nonce, nonce.cnonce, qop, nonce.count)
		if err != nil {
			return sip.Header{}, false, err
		}
		params := []sip.DigestParameter{
			{Name: "username", Value: credential.Username}, {Name: "realm", Value: offer.realm},
			{Name: "nonce", Value: offer.nonce}, {Name: "uri", Value: input.target},
			{Name: "response", Value: proof},
		}
		if emitAlgorithm {
			info, _ := algorithm.Info()
			params = append(params, sip.DigestParameter{Name: "algorithm", Value: info.Token})
		}
		if opaque, ok := offer.field.Parameter("opaque"); ok {
			params = append(params, sip.DigestParameter{Name: "opaque", Value: opaque})
		}
		if qop != "" {
			params = append(params, sip.DigestParameter{Name: "qop", Value: qop},
				sip.DigestParameter{Name: "cnonce", Value: nonce.cnonce},
				sip.DigestParameter{Name: "nc", Value: digestNonceCount(nonce.count)})
		}
		header, err := sip.NewDigestHeader(role, params...)
		if err != nil {
			return sip.Header{}, false, ErrInvalidDigestChallenge
		}
		return header, stale, nil
	}
	return sip.Header{}, false, refused
}

func digestPriorProof(headers []sip.Header, role sip.HeaderType, offer digestChallengeOffer) (prior, sameNonce bool) {
	for _, header := range headers {
		field, ok := header.Digest()
		if !ok || header.Type() != role {
			continue
		}
		realm, _ := field.Parameter("realm")
		response, _ := field.Parameter("response")
		if response == "" || realm != offer.realm {
			continue
		}
		prior = true
		if nonce, _ := field.Parameter("nonce"); nonce == offer.nonce {
			return true, true
		}
	}
	return prior, false
}

type digestNonceUpdates struct {
	states   map[digestNonceKey]digestNonceState
	newCount int
}

func (c *DigestClient) stageDigestNonce(key digestNonceKey, additions *digestNonceUpdates) (digestNonceState, error) {
	current, ok := c.nonces[key]
	if !ok {
		limit := c.options.MaxNonces
		if limit == 0 {
			limit = defaultDigestNonces
		}
		// At most one field for each role and realm is staged per call.
		// Only previously untracked staged keys need additional capacity.
		if additions.newCount >= limit-len(c.nonces) {
			return digestNonceState{}, ErrDigestNonceCapacity
		}
		var random [16]byte
		_, _ = rand.Read(random[:])
		current.cnonce = hex.EncodeToString(random[:])
		additions.newCount++
	}
	if current.count == math.MaxUint32 {
		return digestNonceState{}, ErrDigestNonceCapacity
	}
	current.count++
	additions.states[key] = current
	return current, nil
}

func (c *DigestClient) initialDigest(target string) (sip.Header, bool, error) {
	if c == nil || c.options.Initial == nil {
		return sip.Header{}, false, nil
	}
	initial := c.options.Initial
	credential, ok := selectDigestCredential(c.effectiveCredentials(), initial.Algorithm, initial.Realm)
	if !ok {
		return sip.Header{}, false, ErrDigestUnavailableCredentials
	}
	info, _ := initial.Algorithm.Info()
	header, err := sip.NewDigestHeader(sip.HeaderAuthorization,
		sip.DigestParameter{Name: "username", Value: credential.Username},
		sip.DigestParameter{Name: "realm", Value: initial.Realm},
		sip.DigestParameter{Name: "uri", Value: target},
		sip.DigestParameter{Name: "algorithm", Value: info.Token},
		sip.DigestParameter{Name: "response", Value: ""},
	)
	if err != nil {
		return sip.Header{}, false, ErrInvalidDigestChallenge
	}
	return header, true, nil
}
