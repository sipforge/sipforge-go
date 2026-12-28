package auth

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/base64"
	"io"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/internal/milenage"
	"github.com/sipforge/sipforge-go/sip"
)

type akaNetworkToken struct {
	rand, autn [16]byte
}

// decodeAKANonce reads the RFC 3310 RAND and AUTN and validates any optional
// server data without retaining another copy of that data.
func decodeAKANonce(nonce string) (akaNetworkToken, error) {
	var token akaNetworkToken
	if len(nonce) < base64.StdEncoding.EncodedLen(32) || len(nonce)%4 != 0 || strings.ContainsAny(nonce, "\r\n") {
		return token, ErrInvalidDigestChallenge
	}
	// The streaming decoder must see padding only at the end of the token.
	if padding := strings.IndexByte(nonce, '='); padding >= 0 && padding < len(nonce)-2 {
		return token, ErrInvalidDigestChallenge
	}
	reader := base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(nonce))
	var prefix [32]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return token, ErrInvalidDigestChallenge
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return token, ErrInvalidDigestChallenge
	}
	copy(token.rand[:], prefix[:16])
	copy(token.autn[:], prefix[16:])
	return token, nil
}

type akaPreparation struct {
	offer         akaOffer
	credential    akaCredential
	authenticated milenage.Result
	template      sip.Header
	stale         bool
}

func (prepared *akaPreparation) authorization(method sip.Method, target string, role sip.HeaderType) (sip.Header, error) {
	var response string
	var err error
	if prepared.credential.respond != nil {
		response, err = prepared.credential.respond(AKAPrepareInput{
			Challenge:     prepared.offer.header.Clone(),
			Authorization: prepared.template.Clone(),
			Method:        method.Clone(),
			Credential:    slices.Clone(prepared.credential.data),
		})
	} else {
		response, err = prepared.computeResponse(method, target)
	}
	if err != nil {
		return sip.Header{}, err
	}
	if len(response) != 2*md5.Size {
		return sip.Header{}, ErrInvalidDigestAuthorization
	}
	field, _ := prepared.template.Digest()
	params := field.Parameters()
	for index := range params {
		if params[index].Name == "response" {
			params[index].Value = response
		}
	}
	header, err := sip.NewDigestHeader(role, params...)
	if err != nil {
		return sip.Header{}, ErrInvalidDigestAuthorization
	}
	return header, nil
}

func (prepared *akaPreparation) computeResponse(method sip.Method, target string) (string, error) {
	credential := &prepared.credential
	token := &prepared.authenticated
	if err := credential.acceptSequence(token.Sequence); err != nil {
		return "", err
	}
	password := token.RES[:]
	if prepared.offer.algorithm == DigestAKAv2MD5 {
		// RFC 4169 Section 2.1 defines the AKAv2 password as Base64 of
		// HMAC-MD5 over the password label, keyed with RES || IK || CK.
		var secret [40]byte
		copy(secret[:8], token.RES[:])
		copy(secret[8:24], token.IK[:])
		copy(secret[24:], token.CK[:])
		prf := hmac.New(md5.New, secret[:])
		_, _ = io.WriteString(prf, "http-digest-akav2-password")
		var sum [md5.Size]byte
		password = base64.StdEncoding.AppendEncode(nil, prf.Sum(sum[:0]))
	}
	return digestProof(DigestMD5, credential.username, prepared.offer.realm, password, "",
		string(method.Token()), target, prepared.offer.nonce, "", "", 0)
}
