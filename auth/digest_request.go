package auth

import (
	"errors"

	"github.com/sipforge/sipforge-go/internal/authrequest"
	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// ErrDigestUnsupportedScheme indicates that the applicable challenge offers
// Bearer without a Digest offer.
var ErrDigestUnsupportedScheme = errors.New("SIP Digest renewal does not support the offered authentication scheme")

// Prepare updates a caller-owned request with Digest credentials for a 401
// or 407. The challenge must belong to the attempted send. Keep both inputs
// valid throughout the call and serialize all access to the request.
// Success replaces existing Digest and named Bearer credentials for each
// selected role and realm, then clears the top Via branch for the retry.
// An applicable Bearer-only challenge reports ErrDigestUnsupportedScheme.
func (client *DigestClient) Prepare(out *Request, challenge MessageView) error {
	if client == nil || !editableDigestRequest(out) {
		return ErrInvalidRequest
	}
	if challenge == nil {
		return ErrDigestMissingChallenge
	}
	if err := authrequest.CheckRoute(out); err != nil {
		return err
	}
	status := challenge.StatusCode()
	kind, name, err := digestChallengeRole(status)
	if err != nil {
		return err
	}
	challenges := collectDigestFields(challenge, kind, name)
	if len(challenges) == 0 && hasBearerChallenge(challenge, kind, name) {
		return ErrDigestUnsupportedScheme
	}
	message := out.Message()
	target, err := message.RequestTargetText()
	if err != nil {
		return err
	}
	input := digestAttemptInput{
		status: status, challenges: challenges,
		existing: collectDigestFields(message, sip.HeaderAuthorization, "Authorization"),
		method:   string(message.Method().Token()), target: string(target), staleUses: authrequest.StaleUses(out),
	}
	input.existing = append(input.existing, collectDigestFields(message, sip.HeaderProxyAuthorization, "Proxy-Authorization")...)
	return client.prepareDigest(input, func(fields []sip.Header, stale bool) error {
		return applyPreparedDigestRenewal(out, fields, stale)
	})
}

func applyPreparedDigestRenewal(out *Request, fields []sip.Header, stale bool) error {
	message := out.Message()
	if err := message.ClearTopViaBranch(); err != nil {
		return err
	}
	if err := authrequest.RestoreRoute(out); err != nil {
		return err
	}
	if err := applyDigestFields(message, fields, true); err != nil {
		return err
	}
	if stale {
		authrequest.RecordStaleUse(out)
	}
	return nil
}

// PrepareInitial applies the configured initial origin authorization
// preference to a caller-owned request. A default client leaves it alone.
// Serialize access to the request and its message during preparation.
func (client *DigestClient) PrepareInitial(out *Request) error {
	if client == nil || !editableDigestRequest(out) {
		return ErrInvalidRequest
	}
	target, err := out.Message().RequestTargetText()
	if err != nil {
		return err
	}
	field, present, err := client.initialDigest(string(target))
	if err == nil && present {
		err = applyDigestFields(out.Message(), []sip.Header{field}, false)
	}
	return err
}

func editableDigestRequest(out *Request) bool {
	message := out.Message()
	// ReadOnlyView returns the original only when it is already read-only.
	return message.IsRequest() && message.ReadOnlyView() != message
}

func digestChallengeRole(status int) (sip.HeaderType, string, error) {
	switch status {
	case 401:
		return sip.HeaderWWWAuthenticate, "WWW-Authenticate", nil
	case 407:
		return sip.HeaderProxyAuthenticate, "Proxy-Authenticate", nil
	default:
		return sip.HeaderInvalid, "", ErrInvalidDigestChallenge
	}
}

func collectDigestFields(message MessageView, kind sip.HeaderType, name string) []sip.Header {
	var fields []sip.Header
	for index := range message.HeaderCount() {
		header, _ := message.HeaderAt(index)
		if field, ok := digestFieldForRole(header, kind, name); ok {
			fields = append(fields, field)
		}
	}
	return fields
}

func digestFieldForRole(header sip.Header, kind sip.HeaderType, name string) (sip.Header, bool) {
	field, ok := authenticationFieldForRole(header, kind, name)
	if !ok {
		return sip.Header{}, false
	}
	_, digest := field.Digest()
	return field, digest
}

func bearerFieldForRole(header sip.Header, kind sip.HeaderType, name string) (sip.BearerField, bool) {
	field, ok := authenticationFieldForRole(header, kind, name)
	if !ok {
		return sip.BearerField{}, false
	}
	return field.Bearer()
}

func hasBearerChallenge(message MessageView, kind sip.HeaderType, name string) bool {
	for index := range message.HeaderCount() {
		header, _ := message.HeaderAt(index)
		if _, ok := bearerFieldForRole(header, kind, name); ok {
			return true
		}
	}
	return false
}

func authenticationFieldForRole(header sip.Header, kind sip.HeaderType, name string) (sip.Header, bool) {
	if header.Type() == kind {
		return header, true
	}
	if header.Type() != sip.HeaderGeneric || text.CompareFold(header.Name(), []byte(name)) != 0 {
		return sip.Header{}, false
	}
	field, err := requestfields.Parse([]byte(name), header.Value())
	if err != nil || field.Type() != kind {
		return sip.Header{}, false
	}
	return field, true
}

func applyDigestFields(message *sip.Message, fields []sip.Header, replaceBearer bool) error {
	for index := message.HeaderCount() - 1; index >= 0; index-- {
		header, _ := message.HeaderAt(index)
		for _, replacement := range fields {
			old, ok := authenticationFieldForRole(header, replacement.Type(), string(replacement.Name()))
			if !ok {
				continue
			}
			previous, hasDigest := old.Digest()
			bearer, hasBearer := old.Bearer()
			if !hasDigest && (!replaceBearer || !hasBearer) {
				continue
			}
			oldRealm := bearer.Realm
			if hasDigest {
				oldRealm, _ = previous.Parameter("realm")
			}
			next, _ := replacement.Digest()
			newRealm, _ := next.Parameter("realm")
			if oldRealm == newRealm {
				if _, _, err := message.RemoveHeaderByType(header.Type(), index); err != nil {
					return err
				}
				break
			}
		}
	}
	for _, field := range fields {
		if err := message.AppendHeader(field); err != nil {
			return err
		}
	}
	return nil
}

// IsDigestAuthorization reports whether header is an origin or proxy
// authorization field carrying Digest credentials. It also recognizes a
// generic field with the corresponding name and a valid Digest value.
func IsDigestAuthorization(header sip.Header) bool {
	if _, ok := digestFieldForRole(header, sip.HeaderAuthorization, "Authorization"); ok {
		return true
	}
	_, ok := digestFieldForRole(header, sip.HeaderProxyAuthorization, "Proxy-Authorization")
	return ok
}
