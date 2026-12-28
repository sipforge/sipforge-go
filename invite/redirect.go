package invite

import (
	"context"
	"errors"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// RedirectAction selects how to process an eligible SIP redirect target.
type RedirectAction uint8

const (
	RedirectStop            RedirectAction = iota // Disconnect locally without another attempt.
	RedirectFollow                                // Follow the target and keep the called To identity.
	RedirectFollowReplaceTo                       // Follow the target and replace the To identity.
	RedirectSkip                                  // Consider the next eligible target.
	RedirectDefer                                 // Wait for a later definitive decision.
)

// RedirectEvent describes a candidate. Target is an independent URI.
// Response is the optional read-only final that triggered this decision.
type RedirectEvent struct {
	Target   *sip.URI
	Response sipforge.MessageView
}

type clientRedirect struct {
	template  *sip.Message
	offer     *sdp.SessionDescription
	options   ClientSendOptions
	preferred *sipforge.Transport
	targets   redirectTargets
	recording siprec.MetadataSnapshot

	followed     bool
	decision     *redirectDecision
	lastCause    Cause
	lastResponse sipforge.MessageView
}

type redirectDecision struct {
	target    *sip.URI
	deferred  bool
	following bool
	cancel    context.CancelFunc
}

func redirectContactIsSecure(message *sip.Message) bool {
	_, row, found := message.FindHeaderByType(sip.HeaderContact, 0)
	if !found {
		return false
	}
	address, ok := row.Address()
	return ok && address.URI().Scheme() == string(sip.SchemeSIPS)
}

func (state *clientRedirect) release() {
	if state == nil {
		return
	}
	if state.decision != nil && state.decision.cancel != nil {
		state.decision.cancel()
	}
	state.preferred.Release()
}

// ResumeRedirect resolves the currently deferred target. The target can be
// followed, skipped or stopped. The next policy or state notification may
// occur synchronously.
func (s *Session) ResumeRedirect(action RedirectAction) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	if action >= RedirectDefer {
		return sipforge.ErrInvalidTransaction
	}
	r.mu.Lock()
	state := r.client.redirect
	if state == nil || state.decision == nil || !state.decision.deferred || r.state == Disconnected {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	decision := state.decision
	decision.deferred = false
	r.mu.Unlock()
	r.applyRedirectDecision(state, decision, action)
	return nil
}

func (r *sessionRecord) redirectFailure(attempt *initialClientAttempt, cause Cause, response sipforge.MessageView, receivedAt time.Time) bool {
	r.mu.Lock()
	state := r.client.redirect
	if state == nil || r.client.attempt != attempt || (r.state != Calling && r.state != Early) ||
		attempt.cancellation != nil || cause.Code >= 600 || (!state.followed && cause.Code != 302) {
		r.mu.Unlock()
		return false
	}
	r.client.attempt = nil
	currentUpdate, previousUpdate := r.detachClientUpdatesLocked()
	serverUpdate := r.update.incoming
	r.update.incoming = nil
	if serverUpdate != nil && serverUpdate.forceCode == 0 {
		serverUpdate.forceCode = 487
	}
	r.update.earlyPRACK, r.update.lostEarly = nil, nil
	r.resetSessionTimerBranchLocked()
	var finished *clientRedirect
	if errors.Is(cause.Err, sipforge.ErrEndpointClosed) {
		finished = r.stopRedirectLocked(Cause{Err: sipforge.ErrEndpointClosed}, nil)
	} else {
		if cause.Code == 302 {
			state.targets.addAt(response, receivedAt)
		}
		state.lastCause, state.lastResponse = cause, response
		finished = r.queueRedirectDecisionLocked(state, response)
	}
	r.mu.Unlock()
	cancelClientUpdates(currentUpdate, previousUpdate)
	if serverUpdate != nil {
		r.sendForcedServerUpdate(serverUpdate)
	}
	attempt.release()
	r.finishRedirectDecision(finished)
	return true
}

// queueRedirectDecisionLocked either queues the next callback or disconnects
// with the last result. A returned controller is detached and must be released
// outside the session mutex.
func (r *sessionRecord) queueRedirectDecisionLocked(state *clientRedirect, response sipforge.MessageView) *clientRedirect {
	target := state.targets.next()
	if target == nil {
		return r.stopRedirectLocked(state.lastCause, state.lastResponse)
	}
	decision := &redirectDecision{target: target}
	state.decision = decision
	r.emitLocked(func(session *Session) {
		r.mu.Lock()
		active := r.client.redirect == state && state.decision == decision && r.state != Disconnected
		r.mu.Unlock()
		if active {
			action := r.options.OnRedirect(session, RedirectEvent{Target: target.Clone(), Response: response})
			r.applyRedirectDecision(state, decision, action)
		}
	})
	return nil
}

func (r *sessionRecord) applyRedirectDecision(state *clientRedirect, decision *redirectDecision, action RedirectAction) {
	r.mu.Lock()
	if r.client.redirect != state || state.decision != decision || r.state == Disconnected {
		r.mu.Unlock()
		return
	}
	var finished *clientRedirect
	if (action == RedirectFollow || action == RedirectFollowReplaceTo) && state.targets.expired(decision.target) {
		action = RedirectSkip
	}
	switch action {
	case RedirectDefer:
		decision.deferred = true
	case RedirectSkip:
		finished = r.queueRedirectDecisionLocked(state, nil)
	case RedirectFollow, RedirectFollowReplaceTo:
		decision.following = true
		state.followed = true
	default:
		finished = r.stopRedirectLocked(defaultEndCause(Cause{}, 487), nil)
	}
	r.mu.Unlock()
	if action == RedirectFollow || action == RedirectFollowReplaceTo {
		r.followRedirect(state, decision, action == RedirectFollowReplaceTo)
		return
	}
	r.finishRedirectDecision(finished)
}

func (r *sessionRecord) stopRedirectLocked(cause Cause, response sipforge.MessageView) *clientRedirect {
	state := r.client.redirect
	r.client.redirect = nil
	r.setStateLocked(Disconnected, cause, response)
	return state
}

func (r *sessionRecord) finishRedirectDecision(finished *clientRedirect) {
	finished.release()
	r.flushNotifications()
	if finished != nil {
		r.releaseEstablishedEnd()
		r.releaseProtocol()
	}
}

func (r *sessionRecord) clearRedirect() {
	r.mu.Lock()
	state := r.client.redirect
	r.client.redirect = nil
	r.mu.Unlock()
	state.release()
}
