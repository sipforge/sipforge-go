package event

import (
	"fmt"
	"math"
	"strconv"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

// DigestClient returns the publication client's own Digest session, including
// while credential selection is delegated. A nil client returns nil.
func (p *PublicationClient) DigestClient() *auth.DigestClient {
	if p == nil {
		return nil
	}
	return p.digest
}

// SetDigestParent delegates credential selection to a live Digest session.
// Passing nil restores local credentials. Serialize parent changes across
// all sessions in a delegation chain, as with auth.DigestClient.SetParent.
func (p *PublicationClient) SetDigestParent(parent *auth.DigestClient) error {
	if p == nil {
		return ErrPublicationClosed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.digest == nil {
		return ErrPublicationClosed
	}
	return p.digest.SetParent(parent)
}

// The caller holds draft through preparation and owns the returned reference.
// The retained message still has the route used on the challenged wire.
func (p *PublicationClient) preparePublicationDigest(draft *PublicationRequest, challenge sipforge.MessageView) (*PublicationRequest, error) {
	digest := p.DigestClient()
	if digest == nil {
		return nil, auth.ErrDigestUnavailableCredentials
	}
	if draft == nil || draft.client != p || draft.Message() == nil {
		return nil, ErrInvalidPublication
	}
	message := draft.Message()
	if err := checkPublicationIdentity(draft, message); err != nil {
		return nil, err
	}
	if draft.cseq >= math.MaxInt32 {
		return nil, fmt.Errorf("%w: PUBLISH CSeq is exhausted", ErrInvalidPublication)
	}
	next := draft.cseq + 1
	value := strconv.AppendUint(nil, uint64(next), 10)
	value = append(value, " PUBLISH"...)
	sequence, _, err := sip.ParseHeaderValue([]byte("CSeq"), value)
	if err != nil {
		return nil, err
	}

	// Digest uses the transmitted Request-URI before restoring strict routing
	// and clearing the top Via branch for the next native transaction.
	out, err := draft.out.PrepareDigest(digest, challenge)
	if err != nil {
		return nil, err
	}
	index, _, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
	if err := message.ReplaceHeader(index, sequence); err != nil {
		out.Release()
		return nil, err
	}
	retry := *draft
	retry.out = out
	retry.cseq = next
	return &retry, nil
}
