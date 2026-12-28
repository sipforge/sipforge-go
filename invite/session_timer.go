package invite

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	defaultTimerMinimum    = 90 * time.Second
	defaultTimerInterval   = 1800 * time.Second
	maxSessionTimerSeconds = math.MaxUint32
)

// ErrInvalidSessionTimer identifies an invalid session timer policy or
// negotiation, including an interval below the applicable minimum.
var ErrInvalidSessionTimer = errors.New("invalid SIP session timer")

// SessionTimerPolicy selects whether a session negotiates expiration.
type SessionTimerPolicy uint8

const (
	SessionTimerDisabled  SessionTimerPolicy = iota // The session does not negotiate a timer.
	SessionTimerSupported                           // Negotiate when the peer participates.
	SessionTimerRequired                            // Require peer support for the timer extension.
	SessionTimerFallback                            // Also refresh locally after initial success without negotiation.
)

// SessionRefresher identifies the refresher relative to the request that
// negotiates the timer.
type SessionRefresher uint8

const (
	SessionRefresherOpen      SessionRefresher = iota // Let the responder select the refresher.
	SessionRefresherRequester                         // The current request sender refreshes.
	SessionRefresherResponder                         // The current request receiver refreshes.
)

// SessionTimerOptions selects the timer profile for one session. Set
// Minimum and Interval to whole seconds. A zero value selects 90 and 1800
// seconds, respectively. Refresher applies to the initial outgoing proposal.
type SessionTimerOptions struct {
	Policy    SessionTimerPolicy
	Minimum   time.Duration
	Interval  time.Duration
	Refresher SessionRefresher
}

// EnableSessionTimers advertises timer support and enables UPDATE on the
// endpoint. Call it before opening sessions that negotiate timers. Repeated
// and concurrent calls are safe.
func (s *Service) EnableSessionTimers() error {
	if s == nil || s.endpoint == nil {
		return sipforge.ErrEndpointClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sipforge.ErrEndpointClosed
	}
	if s.timerEnabled.Load() {
		return nil
	}
	method, _ := sip.BorrowMethod([]byte("UPDATE"))
	if err := s.endpoint.AddExtensionCapability([]byte(timerOption), method); err != nil {
		return err
	}
	s.updateEnabled.Store(true)
	s.timerEnabled.Store(true)
	return nil
}

// StopSessionTimers stops maintenance for the rest of the session. A
// transaction already admitted can still complete, including its ACK
// and ordinary callbacks. Stopping repeatedly is safe.
func (s *Session) StopSessionTimers() error {
	r, err := s.session()
	if err != nil {
		return err
	}
	r.mu.Lock()
	update, reinvite := r.detachSessionTimerLookupsLocked()
	r.stopSessionTimersLocked()
	r.mu.Unlock()
	cancelSessionTimerLookups(update, reinvite)
	return nil
}

func (s *Service) validateSessionTimer(options SessionTimerOptions) (SessionTimerOptions, error) {
	if options.Policy > SessionTimerFallback || options.Refresher > SessionRefresherResponder {
		return SessionTimerOptions{}, ErrInvalidSessionTimer
	}
	if options.Policy != SessionTimerDisabled && !s.timerEnabled.Load() {
		return SessionTimerOptions{}, fmt.Errorf("%w: enable timers before opening the session", ErrInvalidSessionTimer)
	}
	if options.Minimum == 0 {
		options.Minimum = defaultTimerMinimum
	}
	if options.Interval == 0 {
		options.Interval = defaultTimerInterval
	}
	if options.Minimum < defaultTimerMinimum || options.Interval < options.Minimum ||
		options.Interval/time.Second > maxSessionTimerSeconds ||
		options.Minimum%time.Second != 0 || options.Interval%time.Second != 0 {
		return SessionTimerOptions{}, fmt.Errorf("%w: minimum and interval must be eligible whole seconds", ErrInvalidSessionTimer)
	}
	return options, nil
}

func (r *sessionRecord) timerRequestLocked(initial bool) timerFields {
	options := r.options.SessionTimer
	if options.Policy == SessionTimerDisabled {
		return timerFields{}
	}
	if r.timer.stopped {
		return timerFields{supported: true}
	}
	fields := timerFields{supported: true, required: options.Policy == SessionTimerRequired}
	switch {
	case initial:
		fields.minimum = max(options.Minimum, r.timer.initialMinimum)
		fields.interval = max(options.Interval, fields.minimum)
		fields.refresher = options.Refresher
	case r.timer.interval > 0:
		fields.minimum = max(options.Minimum, r.timer.minimum)
		fields.interval = max(r.timer.interval, fields.minimum)
		fields.refresher = SessionRefresherResponder
		if r.timer.local {
			fields.refresher = SessionRefresherRequester
		}
	case r.timer.minimum > 0:
		fields.minimum = max(options.Minimum, r.timer.minimum)
	}
	return fields
}

func (r *sessionRecord) serverTimerFieldsLocked(request timerFields, initial bool) (timerFields, int) {
	options := r.options.SessionTimer
	if r.timer.stopped || options.Policy == SessionTimerDisabled {
		if request.required {
			return timerFields{}, 420
		}
		return timerFields{}, 0
	}
	if options.Policy == SessionTimerRequired && !request.supported {
		return timerFields{}, 421
	}
	minimum := max(options.Minimum, request.minimum)
	if request.interval != 0 && request.interval < minimum {
		return timerFields{minimum: minimum}, 422
	}
	if request.interval == 0 {
		if !initial || (!request.supported && !request.required) {
			return timerFields{}, 0
		}
		request.interval = max(options.Interval, minimum)
	}
	role := request.refresher
	switch {
	case !request.supported:
		role = SessionRefresherResponder
	case role == SessionRefresherOpen:
		role = SessionRefresherRequester
	}
	return timerFields{
		interval:  request.interval,
		refresher: role,
		required:  request.supported,
	}, 0
}

func (r *sessionRecord) clientTimerSuccessLocked(key sipforge.DialogKey, sent timerFields, message sipforge.MessageView, at time.Time, initial bool) error {
	if !sent.supported || r.timer.stopped || key != r.dialog.Info().Key {
		return nil
	}
	answer, err := parseTimerFields(message)
	if err != nil {
		return err
	}
	if answer.minimum != 0 || (answer.required || sent.required && sent.interval != 0) && answer.interval == 0 {
		return fmt.Errorf("%w: inconsistent fields on successful refresh", ErrInvalidSessionTimer)
	}
	interval, role := answer.interval, answer.refresher
	if interval == 0 {
		if initial && r.options.SessionTimer.Policy == SessionTimerFallback {
			interval, role = sent.interval, SessionRefresherRequester
		}
	} else {
		if interval < max(defaultTimerMinimum, sent.minimum) || sent.interval != 0 && interval > sent.interval {
			return fmt.Errorf("%w: successful interval is outside the proposal", ErrInvalidSessionTimer)
		}
		if role == SessionRefresherOpen {
			if !initial {
				return fmt.Errorf("%w: successful refresh omitted refresher", ErrInvalidSessionTimer)
			}
			role = SessionRefresherRequester
		}
	}
	return r.commitSessionTimerLocked(key, interval, role == SessionRefresherRequester, at)
}

func (s *Service) advertiseSessionTimerRequest(out *sipforge.SendContext) error {
	message := out.Message()
	method := message.Method().Kind()
	if !s.timerEnabled.Load() || method == sip.MethodInvite || method == sip.MethodAck || isUpdate(message.Method()) {
		return nil
	}
	key, _, _ := invitationWireIdentity(message, false)
	r := s.sessionForWire(sessionKeyFor(key))
	if r == nil {
		return nil
	}
	defer r.release(false)
	r.mu.Lock()
	supported := r.timerRequestLocked(false).supported
	r.mu.Unlock()
	if supported {
		return writeTimerFields(message, timerFields{supported: true})
	}
	return nil
}

func (r *sessionRecord) serverTimerSuccessLocked(key sipforge.DialogKey, request, response timerFields, at time.Time, initial bool) error {
	if r.options.SessionTimer.Policy == SessionTimerDisabled || r.timer.stopped || key != r.dialog.Info().Key {
		return nil
	}
	if !initial {
		r.learnTimerMinimumLocked(key, request.minimum)
	}
	return r.commitSessionTimerLocked(key, response.interval, response.refresher == SessionRefresherResponder, at)
}

func (r *sessionRecord) learnTimerMinimumLocked(key sipforge.DialogKey, minimum time.Duration) {
	if r.state != Disconnected && !r.timer.stopped && key == r.dialog.Info().Key && key.RemoteTag != "" {
		r.timer.minimum = max(r.timer.minimum, minimum)
	}
}
