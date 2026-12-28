package transaction

import (
	"slices"

	"github.com/sipforge/sipforge-go/sip"
)

// State describes the observable phase of a registered or retained transaction.
type State uint8

const (
	Null       State = iota + 1 // Registered, awaiting initial input.
	Trying                      // The server received the initial request.
	Terminated                  // Local termination claimed the transaction.
	Destroyed                   // Registry ownership has retired.
	Calling                     // The client sent its initial request.
	Proceeding                  // A provisional response was sent or received.
	Completed                   // A final response was sent or received.
	Accepted                    // An INVITE transaction retains a successful outcome.
	Confirmed                   // A server matched the ACK to an INVITE failure.
)

// EventKind identifies the input or local action that triggered a transition.
type EventKind uint8

const (
	Receive          EventKind = iota + 1 // A SIP input matched.
	LocalTermination                      // The caller terminated the transaction.
	TimerTermination                      // A scheduled local termination fired.
	EndpointShutdown                      // The endpoint retired the transaction.
	Transmit                              // An initial request or response was sent.
	ProtocolTimer                         // A SIP protocol timer expired.
	TransportFailure                      // Local delivery failed.
)

// Info is a value snapshot of transaction identity and state. Method is
// immutable. Key can be used after the handle is gone.
type Info struct {
	Key        Key
	Role       Role
	State      State
	Method     sip.Method
	CSeq       uint32
	Branch     string
	StatusCode int
}

// Phase tracks the state and status published before a transaction callback.
// The transaction owner serializes its reads and writes.
type Phase struct {
	State  State
	Status int
}

// Transition publishes the next outcome and returns the previous state.
func (p *Phase) Transition(next State, status int) State {
	previous := p.State
	p.State, p.Status = next, status
	return previous
}

// Unanswered reports whether a server in this phase can still send a final response.
func (p Phase) Unanswered() bool {
	return p.State == Null || p.State == Trying || p.State == Proceeding
}

// Lane orders timer work, protocol completions and retirement for one
// transaction. The transaction owner serializes access and runs selected
// callbacks outside its lock. Its zero value is idle.
type Lane struct {
	active      bool
	generation  uint64
	protocolDue bool
	retirement  Retirement
	actions     []Action
}

// Retirement is a retirement request waiting for the current callback to finish.
type Retirement struct {
	Kind       EventKind
	Status     int
	Unanswered bool
}

// Action is endpoint work admitted behind an active owner. The owner calls Run
// on selection or Discard when the work is withdrawn, if non-nil.
type Action struct {
	Run     func()
	Discard func()
}

// Active reports whether an owner currently holds the lane.
func (l *Lane) Active() bool { return l.active }

// Claim marks the idle lane active after the caller has reserved its hold.
func (l *Lane) Claim() { l.active = true }

// Release marks the lane idle when the caller has dropped its hold.
func (l *Lane) Release() { l.active = false }

// ResetTimer advances the timer generation and clears pending expiry.
func (l *Lane) ResetTimer() uint64 {
	l.generation++
	l.protocolDue = false
	return l.generation
}

// Generation identifies the currently armed timer.
func (l *Lane) Generation() uint64 { return l.generation }

// TimerDue reports whether expiry was handed off to the lane.
func (l *Lane) TimerDue() bool { return l.protocolDue }

// DeferTimer records an expiry handed off to the active lane.
func (l *Lane) DeferTimer() { l.protocolDue = true }

// Retiring reports whether retirement was handed off to the lane.
func (l *Lane) Retiring() bool { return l.retirement.Kind != 0 }

// PendingRetirement returns retirement handed off to the lane, if any.
func (l *Lane) PendingRetirement() Retirement { return l.retirement }

// DeferRetirement records retirement handed off to the active lane.
func (l *Lane) DeferRetirement(request Retirement) { l.retirement = request }

// Enqueue appends an already admitted action behind the active owner.
func (l *Lane) Enqueue(action Action) { l.actions = append(l.actions, action) }

// TakeActions detaches pending actions for disposal by the caller.
func (l *Lane) TakeActions() []Action {
	actions := l.actions
	l.actions = nil
	return actions
}

// Next selects the next retirement, timer expiry or admitted action. A
// conditional retirement waits for pending writes that could answer the
// server. If it is already answered, the retirement is consumed.
func (l *Lane) Next(unanswered bool) (retirement Retirement, timer bool, run func()) {
	switch {
	case l.Retiring() && (!l.retirement.Unanswered || (!l.protocolDue && len(l.actions) == 0)):
		retirement, l.retirement = l.retirement, Retirement{}
		if retirement.Unanswered && !unanswered {
			return Retirement{}, false, nil
		}
		return retirement, false, nil
	case l.protocolDue:
		l.protocolDue = false
		return Retirement{}, true, nil
	case len(l.actions) != 0:
		run := l.actions[0].Run
		l.actions = slices.Delete(l.actions, 0, 1)
		return Retirement{}, false, run
	default:
		return Retirement{}, false, nil
	}
}

// Transaction owns the wire identity and changing phase and work of one live
// transaction. Its owner serializes access and handles I/O, scheduling and
// lifetime. Do not copy a Transaction after admitting work.
type Transaction struct {
	Identity Identity
	Phase    Phase
	Lane     Lane
}

// Info snapshots the current phase and immutable identity.
func (t *Transaction) Info() Info {
	id := t.Identity
	return Info{Key: id.Key, Role: id.Key.Role(), State: t.Phase.State,
		Method: id.Method, CSeq: id.CSeq, Branch: id.Branch, StatusCode: t.Phase.Status}
}

// IsInviteClient reports whether the transaction sends an INVITE.
func (t *Transaction) IsInviteClient() bool {
	return t.Identity.Key.Role() == ClientRole && t.Identity.Method.Kind() == sip.MethodInvite
}

// IsInviteServer reports whether the transaction receives an INVITE.
func (t *Transaction) IsInviteServer() bool {
	return t.Identity.Key.Role() == ServerRole && t.Identity.Method.Kind() == sip.MethodInvite
}

// AcceptsInviteACK reports whether an INVITE server can receive a correlated ACK.
func (t *Transaction) AcceptsInviteACK() bool {
	return t.IsInviteServer() &&
		(t.Phase.State == Completed || t.Phase.State == Confirmed || t.Phase.State == Accepted)
}

// BeginReceive publishes Trying for the initial request and returns the
// previous phase. Response-specific transitions happen after validation.
func (t *Transaction) BeginReceive(request bool) State {
	previous := t.Phase.State
	if previous == Null && request {
		t.Phase.State = Trying
	}
	return previous
}
