package auth

import (
	"crypto/rand"
	"errors"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// DigestChallengeOptions supplies the parameters of one Digest offer. A zero
// Algorithm selects SHA-256. Empty Nonce and Opaque generate independent
// random values. An empty QOP list offers auth.
type DigestChallengeOptions struct {
	Algorithm DigestAlgorithm
	Nonce     string
	Opaque    string
	QOP       []string
	Stale     bool
}

// AttachChallenge appends one Digest challenge to a caller-owned response for
// the server's role. The response must have a single valid CSeq and refer to
// a method other than ACK or CANCEL. Call it in preference order to offer
// several algorithms for the same realm. A matching algorithm already present
// for that realm is refused. Serialize access to the response. An error
// leaves it unchanged.
func (server *DigestServer) AttachChallenge(message *sip.Message, options DigestChallengeOptions) error {
	if server == nil || message == nil {
		return ErrInvalidDigestChallenge
	}
	if server.challengeStatus == 0 || message.StatusCode() != server.challengeStatus {
		return ErrInvalidDigestChallenge
	}
	sequence, err := challengeCSeq(message)
	if err != nil {
		return ErrInvalidDigestChallenge
	}
	_, method, ok := sequence.CSeq()
	if !ok || !digestChallengeMethod(method) {
		return ErrInvalidDigestChallenge
	}

	algorithm := options.Algorithm
	if algorithm == 0 {
		algorithm = DigestSHA256
	}
	if !server.policy.Supports(algorithm) {
		return ErrDigestUnsupportedAlgorithm
	}
	info, _ := algorithm.Info()
	_, name, err := digestChallengeRole(server.challengeStatus)
	if err != nil {
		return err
	}
	if server.alreadyOffersDigestAlgorithm(message, name, info.Token) {
		return ErrInvalidDigestChallenge
	}

	nonce, opaque := options.Nonce, options.Opaque
	if nonce == "" {
		nonce = rand.Text()
	}
	if opaque == "" {
		opaque = rand.Text()
	}
	qop := "auth"
	if len(options.QOP) > 0 {
		qop = strings.Join(options.QOP, ",")
	}
	field, err := sip.NewDigestHeader(server.challengeKind,
		sip.DigestParameter{Name: "realm", Value: server.realm},
		sip.DigestParameter{Name: "nonce", Value: nonce},
		sip.DigestParameter{Name: "opaque", Value: opaque},
		sip.DigestParameter{Name: "algorithm", Value: info.Token},
		sip.DigestParameter{Name: "qop", Value: qop},
		sip.DigestParameter{Name: "stale", Value: strconv.FormatBool(options.Stale)},
	)
	if err != nil {
		return errors.Join(ErrInvalidDigestChallenge, err)
	}
	return message.AppendHeader(field)
}

func (server *DigestServer) alreadyOffersDigestAlgorithm(message *sip.Message, name, token string) bool {
	for index := range message.HeaderCount() {
		header, _ := message.HeaderAt(index)
		header, ok := digestFieldForRole(header, server.challengeKind, name)
		if !ok {
			continue
		}
		field, _ := header.Digest()
		realm, _ := field.Parameter("realm")
		if realm != server.realm {
			continue
		}
		algorithm, present := field.Parameter("algorithm")
		if !present {
			algorithm = "MD5"
		}
		if text.CompareFold([]byte(algorithm), []byte(token)) == 0 {
			return true
		}
	}
	return false
}

func challengeCSeq(message *sip.Message) (sip.Header, error) {
	name := []byte("CSeq")
	index, header, present := message.FindHeaderByName(name, nil, 0)
	if !present {
		return sip.Header{}, ErrInvalidDigestChallenge
	}
	if _, _, duplicate := message.FindHeaderByName(name, nil, index+1); duplicate {
		return sip.Header{}, ErrInvalidDigestChallenge
	}
	if header.Type() == sip.HeaderCSeq {
		return header, nil
	}
	return requestfields.Parse(name, header.Value())
}
