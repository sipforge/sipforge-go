package auth

import (
	"crypto/subtle"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// Verify checks one applicable SIP Digest proof and returns a suggested
// response status. Verification performs no network I/O. The application
// applies its nonce, replay, URI and authorization policy before accepting a
// request. Keep in and its underlying message valid throughout the call.
// ACK and CANCEL are outside verification. They receive no suggested status.
func (server *DigestServer) Verify(in MessageView) (DigestVerification, error) {
	var result DigestVerification
	if server == nil || server.realm == "" {
		return result, ErrInvalidDigestAuthorization
	}
	if in == nil || !in.IsRequest() {
		return result, ErrInvalidDigestAuthorization
	}
	method := in.Method()
	if !digestChallengeMethod(method) {
		return result, ErrInvalidDigestAuthorization
	}
	result.SuggestedStatus = server.challengeStatus
	header, field, found := server.selectAuthorization(in)
	if !found {
		return result, ErrDigestNoAuthorization
	}
	input, err := server.verificationInput(field, method)
	if err != nil {
		return result, err
	}

	result = input.DigestVerification
	result.SuggestedStatus = 403
	if server.lookup == nil {
		return result, ErrDigestUnavailableCredentials
	}
	credential, err := server.lookup(DigestLookup{
		Username: result.Username, Realm: result.Realm, Algorithm: result.Algorithm,
		Receive: in, Authorization: header,
	})
	if err != nil {
		return result, err
	}
	if !verificationCredentialMatches(result, credential) {
		return result, ErrInvalidDigestCredential
	}
	expected, err := digestProof(result.Algorithm, result.Username, result.Realm, credential.Password, credential.HA1,
		string(method.Token()), result.URI, result.Nonce, result.CNonce, input.qop, result.NonceCount)
	if err != nil {
		return result, err
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(input.proof)) != 1 {
		return result, ErrDigestProofMismatch
	}
	result.SuggestedStatus = 200
	return result, nil
}

func (server *DigestServer) selectAuthorization(message MessageView) (sip.Header, sip.DigestField, bool) {
	for index := range message.HeaderCount() {
		row, _ := message.HeaderAt(index)
		header, ok := digestFieldForRole(row, server.authorizationKind, server.authorizationName)
		if !ok {
			continue
		}
		field, _ := header.Digest()
		if realm, _ := field.Parameter("realm"); realm == server.realm {
			return header, field, true
		}
	}
	return sip.Header{}, sip.DigestField{}, false
}

type digestVerificationInput struct {
	DigestVerification
	proof, qop string
}

func (server *DigestServer) verificationInput(field sip.DigestField, method sip.Method) (digestVerificationInput, error) {
	algorithm := DigestMD5
	token, hasAlgorithm := field.Parameter("algorithm")
	if hasAlgorithm {
		algorithm, _ = server.policy.Lookup(token)
	}
	if !server.policy.Supports(algorithm) {
		return digestVerificationInput{}, ErrDigestUnsupportedAlgorithm
	}
	info, _ := algorithm.Info()
	username, _ := field.Parameter("username")
	nonce, _ := field.Parameter("nonce")
	proof, _ := field.Parameter("response")
	uri, _ := field.Parameter("uri")
	userhash, _ := field.Parameter("userhash")
	_, extendedUsername := field.Parameter("username*")
	if !validDigestIdentity(username) || nonce == "" || len(proof) != info.HexSize ||
		strings.EqualFold(userhash, "true") || extendedUsername || !validDigestRequestURI(method, uri) {
		return digestVerificationInput{}, ErrInvalidDigestAuthorization
	}
	qop, cnonce, count, err := server.verificationQOP(field, hasAlgorithm)
	if err != nil {
		return digestVerificationInput{}, err
	}
	return digestVerificationInput{
		DigestVerification: DigestVerification{
			Algorithm: algorithm, Username: username, Realm: server.realm,
			URI: uri, Nonce: nonce, CNonce: cnonce, NonceCount: count,
		},
		proof: proof, qop: qop,
	}, nil
}

func validDigestRequestURI(method sip.Method, value string) bool {
	if strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	target, err := sip.ParseURI([]byte(value), sip.URIParseOptions{})
	if err != nil {
		return false
	}
	// Use the message layer's Request-URI grammar. Proof calculation still
	// uses the authorization field's exact decoded target text.
	_, err = sip.NewRequest(method, target)
	return err == nil
}

func (server *DigestServer) verificationQOP(field sip.DigestField, hasAlgorithm bool) (qop, cnonce string, count uint32, err error) {
	qop, supplied := field.Parameter("qop")
	cnonce, hasCNonce := field.Parameter("cnonce")
	nc, hasCount := field.Parameter("nc")
	if !supplied {
		if server.policy.LegacyNoQOP && !hasAlgorithm && !hasCNonce && !hasCount {
			return "", "", 0, nil
		}
		qop = "auth"
	}
	if text.CompareFold([]byte(qop), []byte("auth")) != 0 {
		return "", "", 0, ErrDigestUnsupportedQOP
	}
	parsed, err := strconv.ParseUint(nc, 16, 32)
	if cnonce == "" || strings.IndexFunc(cnonce, func(r rune) bool { return r > 0x7f }) >= 0 ||
		len(nc) != 8 || err != nil || parsed == 0 {
		return "", "", 0, ErrInvalidDigestAuthorization
	}
	return qop, cnonce, uint32(parsed), nil
}

func verificationCredentialMatches(result DigestVerification, credential DigestCredential) bool {
	if credential.Password == nil && credential.HA1 == "" {
		return false
	}
	if credential.Username == "" {
		credential.Username = result.Username
	}
	if credential.Realm == "" {
		credential.Realm = result.Realm
	}
	if credential.HA1 != "" && credential.Algorithm == 0 {
		credential.Algorithm = DigestMD5
	}
	return credential.Username == result.Username && credential.Realm == result.Realm &&
		(credential.Algorithm == 0 || credential.Algorithm == result.Algorithm) && validDigestCredential(credential)
}
