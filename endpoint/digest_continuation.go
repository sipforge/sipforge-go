package endpoint

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ErrDigestContinuationUnavailable indicates that a continuation is absent,
// has not been accepted, or has already been consumed.
var ErrDigestContinuationUnavailable = errors.New("SIP Digest continuation is unavailable")

// DigestChallengeHandler observes a 401 or 407 during SendContext.HandleDigestChallenge. Return
// true to defer processing. The request and response are borrowed for the
// callback. Retain the request and clone the response for later use.
// Treat both messages as read-only within the callback.
type DigestChallengeHandler func(*auth.DigestClient, *DigestContinuation, *SendContext, MessageView) bool

// DigestContinuationOptions configures optional application challenge handling.
type DigestContinuationOptions struct {
	// Handler can decline to allow synchronous preparation.
	Handler DigestChallengeHandler
	// Submit admits the renewed request as a fresh transaction. It takes one
	// reference on a nil return and leaves it with Resume on error. Use the
	// owner context when sending to cover concurrent cancellation.
	Submit func(*SendContext) error
	// Abandoned, if set, observes successful abandonment with the challenge
	// status. It runs synchronously during Abandon and takes no send reference.
	Abandoned func(status int)
}

// DigestContinuation is a single-use decision for one deferred challenge.
// Call Resume or Abandon after an accepting HandleDigestChallenge returns, while
// the sending owner is live. Concurrent calls and copies share one admission.
// The zero value is unavailable.
type DigestContinuation struct {
	pending *atomic.Pointer[digestContinuation]
}

type digestContinuation struct {
	client    *auth.DigestClient
	owner     context.Context
	request   *sendState
	identity  [sha256.Size]byte
	status    int
	response  [sha256.Size]byte
	submit    func(*SendContext) error
	abandoned func(int)
}

// HandleDigestChallenge offers the response to an optional synchronous handler.
// The response must belong to out. Serialize access to out and its retained
// references and keep both inputs valid throughout the call. A nil or
// declining handler returns the ordinary PrepareDigest result. A handler that
// accepts requires Submit and returns nil, nil with an armed continuation.
// The caller still owns out in every case.
func (out *SendContext) HandleDigestChallenge(owner context.Context, client *auth.DigestClient, challenge MessageView, opts DigestContinuationOptions) (*SendContext, error) {
	const op = "handle SIP Digest challenge"
	if owner == nil || client == nil || !editableDigestRequest(out) {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	if err := context.Cause(owner); err != nil {
		return nil, endpointError(op, "", err)
	}
	if challenge == nil {
		return nil, endpointError(op, "", ErrDigestMissingChallenge)
	}
	status := challenge.StatusCode()
	if status != 401 && status != 407 {
		return nil, endpointError(op, "", ErrInvalidDigestChallenge)
	}
	if challenge.IsRequest() || !transaction.RetryableMethod(out.Message().Method()) {
		return nil, endpointError(op, "", ErrInvalidDigestChallenge)
	}
	if opts.Handler == nil {
		return out.PrepareDigest(client, challenge)
	}

	request := out.shared
	identity, identityErr := digestRequestFingerprint(out.Message())
	pending := new(atomic.Pointer[digestContinuation])
	if !opts.Handler(client, &DigestContinuation{pending: pending}, out, challenge) {
		return out.PrepareDigest(client, challenge)
	}
	if opts.Submit == nil {
		return nil, endpointError(op, "", fmt.Errorf("%w: no submission function", ErrDigestContinuationUnavailable))
	}
	if identityErr != nil {
		return nil, endpointError(op, "", identityErr)
	}
	pending.Store(&digestContinuation{
		client: client, owner: owner, request: request, identity: identity, status: status,
		response: digestChallengeFingerprint(status, challenge),
		submit:   opts.Submit, abandoned: opts.Abandoned,
	})
	return nil, nil
}

// Resume consumes the continuation before validating the owner context,
// retained request and unchanged response copy. The method, transmitted
// Request-URI, Call-ID and CSeq must still match those of the challenged
// request. Resume prepares credentials, increments CSeq and submits a second
// reference. The caller retains its reference and any changes already applied
// if submission fails. On acceptance, access the message only as permitted
// by the sending owner.
func (token *DigestContinuation) Resume(out *SendContext, challenge MessageView) error {
	const op = "resume SIP Digest challenge"
	continuation, err := token.consume()
	if err != nil {
		return endpointError(op, "", err)
	}
	if !editableDigestRequest(out) || out.shared != continuation.request {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	message := out.Message()
	identity, err := digestRequestFingerprint(message)
	if err != nil {
		return endpointError(op, "", fmt.Errorf("%w: request target: %w", ErrInvalidTransaction, err))
	}
	if identity != continuation.identity {
		return endpointError(op, "", fmt.Errorf("%w: challenged request identity changed", ErrInvalidTransaction))
	}
	if challenge == nil || challenge.IsRequest() || challenge.StatusCode() != continuation.status ||
		digestChallengeFingerprint(continuation.status, challenge) != continuation.response {
		return endpointError(op, "", ErrInvalidDigestChallenge)
	}
	next, err := transaction.NextRetryCSeq(message)
	if err != nil {
		return endpointError(op, "", err)
	}
	prepared, err := out.PrepareDigest(continuation.client, challenge)
	if err != nil {
		return err
	}

	// Restoring the route or replacing a Digest header can shift CSeq's index.
	index, _, _ := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	if err := message.ReplaceHeader(index, next); err != nil {
		prepared.Release()
		return endpointError(op, "", err)
	}
	if err := context.Cause(continuation.owner); err != nil {
		prepared.Release()
		return endpointError(op, "", err)
	}
	if err := continuation.submit(prepared); err != nil {
		prepared.Release()
		return endpointError(op, "", err)
	}
	return nil
}

// Abandon consumes a deferred challenge without preparing or sending a
// request. It reports the owner cancellation cause if the owner has stopped.
func (token *DigestContinuation) Abandon() error {
	const op = "abandon SIP Digest challenge"
	continuation, err := token.consume()
	if err != nil {
		return endpointError(op, "", err)
	}
	if continuation.abandoned != nil {
		continuation.abandoned(continuation.status)
	}
	return nil
}

func (token *DigestContinuation) consume() (*digestContinuation, error) {
	if token == nil || token.pending == nil {
		return nil, ErrDigestContinuationUnavailable
	}
	continuation := token.pending.Swap(nil)
	if continuation == nil {
		return nil, ErrDigestContinuationUnavailable
	}
	if err := context.Cause(continuation.owner); err != nil {
		return nil, err
	}
	return continuation, nil
}

func digestRequestFingerprint(message *sip.Message) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	target, err := message.RequestTargetText()
	if err != nil {
		return sum, err
	}
	digest := sha256.New()
	writeDigestFingerprintPart(digest, message.Method().Token())
	writeDigestFingerprintPart(digest, target)
	for index := range message.HeaderCount() {
		row, _ := message.HeaderAt(index)
		name := row.WireName()
		if text.CompareFold(name, []byte("CSeq")) == 0 ||
			text.CompareFold(name, []byte("Call-ID")) == 0 ||
			text.CompareFold(name, []byte("i")) == 0 {
			// Keep malformed and repeated rows distinguishable. CSeq validation
			// belongs to Resume so a failed submission still spends the token.
			writeDigestFingerprintPart(digest, name)
			writeDigestFingerprintPart(digest, row.Value())
		}
	}
	digest.Sum(sum[:0])
	return sum, nil
}

func digestChallengeFingerprint(status int, response MessageView) [sha256.Size]byte {
	digest := sha256.New()
	var code [8]byte
	binary.BigEndian.PutUint64(code[:], uint64(status))
	digest.Write(code[:])
	for index := range response.HeaderCount() {
		row, _ := response.HeaderAt(index)
		writeDigestFingerprintPart(digest, row.WireName())
		writeDigestFingerprintPart(digest, row.Value())
	}
	var sum [sha256.Size]byte
	digest.Sum(sum[:0])
	return sum
}

func writeDigestFingerprintPart(digest hash.Hash, data []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(data)))
	digest.Write(length[:])
	digest.Write(data)
}
