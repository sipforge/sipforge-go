package auth

import "github.com/sipforge/sipforge-go/sip"

// BearerCredential supplies the named parameters for the Bearer profile.
// NewBearerClient copies these values. Keep them stable through construction.
type BearerCredential struct {
	Token, Username, Realm []byte
}

// BearerClient holds an immutable named Bearer credential for initial REGISTER
// preparation. Its zero value leaves requests unchanged. A client can prepare
// independent requests concurrently.
type BearerClient struct {
	origin               sip.Header
	initialAuthorization bool
}

// NewBearerClient copies and validates credential. Set initialAuthorization
// to enable origin Authorization during initial REGISTER preparation.
func NewBearerClient(credential BearerCredential, initialAuthorization bool) (*BearerClient, error) {
	origin, err := sip.NewBearerHeader(sip.HeaderAuthorization, sip.BearerField{
		Token: string(credential.Token), Username: string(credential.Username), Realm: string(credential.Realm),
	})
	if err != nil {
		return nil, err
	}
	return &BearerClient{origin: origin, initialAuthorization: initialAuthorization}, nil
}

// PrepareInitial applies the enabled origin Bearer credential to an editable,
// caller-owned initial REGISTER. It consolidates named origin fields for the
// same realm into one updated field at the first matching position, or appends
// a field when none match. A default client leaves the request unchanged.
// The caller retains ownership and must serialize access to the request and
// its message.
func (client *BearerClient) PrepareInitial(out *Request) error {
	if client == nil || !editableDigestRequest(out) {
		return ErrInvalidRequest
	}
	if !client.initialAuthorization {
		return nil
	}
	message := out.Message()
	if message.Method().Kind() != sip.MethodRegister {
		return ErrInvalidRequest
	}
	credential, _ := client.origin.Bearer()
	replaced := false
	for index := 0; index < message.HeaderCount(); {
		header, _ := message.HeaderAt(index)
		previous, ok := bearerFieldForRole(header, sip.HeaderAuthorization, "Authorization")
		if !ok || previous.Realm != credential.Realm {
			index++
			continue
		}
		if replaced {
			if _, _, err := message.RemoveHeaderByType(header.Type(), index); err != nil {
				return err
			}
			continue
		}
		if err := message.ReplaceHeader(index, client.origin); err != nil {
			return err
		}
		replaced = true
		index++
	}
	if replaced {
		return nil
	}
	return message.AppendHeader(client.origin)
}
