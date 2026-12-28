package event

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	subscriberLimit         = 256
	subscriptionBranchLimit = 64
	subscriberDefaultWait   = 5 * time.Second
)

// NotifyEvent describes one matched notification before its response is
// submitted. Transaction is borrowed for the callback. Request is read-only
// and can be copied with Clone. Prior is the previously published state.
type NotifyEvent struct {
	Dialog       sipforge.DialogKey
	Request      sipforge.MessageView
	Transaction  *sipforge.Transaction
	Prior        State
	Subscription sip.SubscriptionStateValue
}

// NotifyResponse is the application's final NOTIFY response. The zero value
// selects 200. A body requires an applicable media range in NOTIFY Accept.
type NotifyResponse struct {
	StatusCode int
	Reason     string
	Headers    []sip.Header
	Body       *sip.Body
	// ReplaceSnapshot publishes Snapshot when a successful 2xx write
	// commits the NOTIFY. Supply independently owned, immutable data.
	// A nil Snapshot with ReplaceSnapshot set clears the slot.
	Snapshot        any
	ReplaceSnapshot bool
}

// RenewalEvent identifies the branch eligible for an application refresh.
type RenewalEvent struct {
	Dialog   sipforge.DialogKey
	Expires  uint32
	Deadline time.Time
}

type subscriberScope struct{ callID, localTag string }

type subscriptionMembership struct {
	subscriber *Subscriber
	key        sipforge.DialogKey
	event, id  string
	hasID      bool
}

type notifyIdentity struct {
	dialog    sipforge.DialogKey
	event, id string
	hasID     bool
}

func makeNotifyIdentity(key sipforge.DialogKey, field sip.EventValue) notifyIdentity {
	return notifyIdentity{dialog: key, event: string(field.Name), id: string(field.ID), hasID: field.ID != nil}
}

type subscriberBranch struct {
	claim                      notifyIdentity
	dialog                     *sipforge.Dialog
	usage                      *sipforge.DialogUsage
	identity                   sip.Header
	state                      State
	name                       string
	reason                     string
	expires                    uint32
	grant                      uint32
	hasGrant                   bool
	deadline                   time.Time
	options                    SubscribeSendOptions
	preferred                  *sipforge.Transport
	pending                    *subscribeAttempt
	notifySnapshot             any
	lastCSeq                   uint32
	hasLastCSeq                bool
	grantCSeq                  uint32
	renewal, expiry, rejected  *subscriberTimer
	renewalOffered             bool
	renewalDue, unsubscribeDue bool
}

type subscribeAttempt struct {
	key                  sipforge.DialogKey
	identity             sip.Header
	expires              uint32
	initial, outOfDialog bool
	refer                bool // Initial REFER, as distinct from SUBSCRIBE on the same usage.
	options              SubscribeSendOptions
	timerN               time.Duration

	admitted, confirmed, completed        bool
	failed                                bool
	wire                                  sipforge.TransactionKey
	cseq                                  uint32
	writtenAt, window                     time.Time
	windowClosed                          bool
	notifyDeadline                        time.Time
	cancel                                context.CancelFunc
	preferred                             *sipforge.Transport
	confirmation, branchWindow, finalWait *subscriberTimer
}

type subscribeGrant struct {
	interval  uint32
	cseq      uint32
	expiresAt time.Time
}

type subscriberTimer struct{ cancel func() }

// String returns the protocol-style name of a subscription phase.
func (s State) String() string {
	switch s {
	case Null:
		return "NULL"
	case Sent:
		return "SENT"
	case Accepted:
		return "ACCEPTED"
	case Pending:
		return "PENDING"
	case Active:
		return "ACTIVE"
	case Terminated:
		return "TERMINATED"
	default:
		return "UNKNOWN"
	}
}

func (s *Subscriber) selectedKeyLocked(key sipforge.DialogKey) sipforge.DialogKey {
	if key != (sipforge.DialogKey{}) {
		return key
	}
	if s.primary != (sipforge.DialogKey{}) {
		return s.primary
	}
	return s.key
}

func (s *Subscriber) snapshotLocked(key sipforge.DialogKey) (SubscriberInfo, bool) {
	if branch := s.branches[key]; branch != nil {
		identity, _ := branch.identity.Event()
		return SubscriberInfo{
			State: branch.state, Dialog: key, Event: identity, Expires: branch.expires,
			StateName: branch.name, Reason: branch.reason, Deadline: branch.deadline,
		}, true
	}
	if key == s.key {
		identity, _ := s.identity.Event()
		return SubscriberInfo{
			State: s.state, Dialog: key, Event: identity, Expires: s.expires,
			StateName: s.state.String(), Reason: s.reason,
		}, true
	}
	return SubscriberInfo{}, false
}

// InfoFor returns the last published subscription state for an exact branch.
func (s *Subscriber) InfoFor(key sipforge.DialogKey) (SubscriberInfo, bool) {
	if s == nil {
		return SubscriberInfo{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(s.selectedKeyLocked(key))
}

// NotifySnapshot returns the last immutable snapshot published by an
// accepted notification on the selected branch. A zero key selects the
// current usage. Treat the returned value and its backing data as read-only.
func (s *Subscriber) NotifySnapshot(key sipforge.DialogKey) any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if branch := s.branches[s.selectedKeyLocked(key)]; branch != nil {
		return branch.notifySnapshot
	}
	return nil
}

// Branches returns owned snapshots of live branches in establishment order.
func (s *Subscriber) Branches() []SubscriberInfo {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []SubscriberInfo
	for _, key := range s.order {
		if branch := s.branches[key]; branch != nil && branch.dialog != nil && branch.state != Terminated {
			snapshot, _ := s.snapshotLocked(key)
			result = append(result, snapshot)
		}
	}
	return result
}

func (s *Subscriber) publishStateLocked(key sipforge.DialogKey, branch *subscriberBranch, state State, name, reason string, response sipforge.MessageView, err error) {
	event := StateEvent{State: state, Dialog: key, Name: name, Reason: reason, Response: response, Err: err}
	if branch == nil {
		event.Previous = s.state
		s.state, s.reason = state, reason
	} else {
		event.Previous = branch.state
		branch.state, branch.name, branch.reason = state, name, reason
	}
	if s.options.OnState != nil {
		s.notifications = append(s.notifications, event)
	}
}

func (s *Subscriber) flushSubscriber() {
	s.mu.Lock()
	if s.notifying {
		s.mu.Unlock()
		return
	}
	s.notifying = true
	defer func() {
		s.notifying = false
		s.mu.Unlock()
	}()
	for len(s.notifications) > 0 {
		event := s.notifications[0]
		s.notifications[0] = StateEvent{}
		s.notifications = s.notifications[1:]
		callback := s.options.OnState
		s.mu.Unlock()
		func() {
			defer s.mu.Lock()
			callback(s, event)
		}()
	}
}

func (s *Subscriber) registerSubscriberLocked() error {
	if s.registered {
		return nil
	}
	id, _ := s.identity.Event()
	member := subscriptionMembership{
		subscriber: s, key: s.key, event: string(id.Name), id: string(id.ID),
		hasID: id.ID != nil,
	}
	service := s.service
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.closed {
		return sipforge.ErrEndpointClosed
	}
	scope := subscriberScope{s.key.CallID, s.key.LocalTag}
	count := 0
	for _, members := range service.subscribers {
		count += len(members)
	}
	if count >= subscriberLimit {
		return sipforge.ErrEndpointCapacity
	}
	for _, existing := range service.subscribers[scope] {
		if existing.key.RemoteTag == member.key.RemoteTag && existing.event == member.event &&
			existing.hasID == member.hasID && existing.id == member.id {
			return fmt.Errorf("%w: subscriber identity already exists", ErrInvalidSubscribe)
		}
	}
	if service.subscribers == nil {
		service.subscribers = make(map[subscriberScope][]subscriptionMembership)
	}
	service.subscribers[scope] = append(service.subscribers[scope], member)
	s.registered = true
	return nil
}

func (s *Subscriber) unregisterSubscriberLocked() {
	if !s.registered {
		return
	}
	service := s.service
	service.mu.Lock()
	key := subscriberScope{s.key.CallID, s.key.LocalTag}
	members := slices.DeleteFunc(service.subscribers[key], func(m subscriptionMembership) bool {
		return m.subscriber == s
	})
	if len(members) == 0 {
		delete(service.subscribers, key)
	} else {
		service.subscribers[key] = members
	}
	service.mu.Unlock()
	s.registered = false
}

// Claim a full identity before admitting a usage or proposing an adoption.
func (s *Subscriber) holdNotifyIdentityLocked(key sipforge.DialogKey, field sip.EventValue) (notifyIdentity, bool) {
	identity := makeNotifyIdentity(key, field)
	service := s.service
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.closed || service.identities[identity] != nil {
		return notifyIdentity{}, false
	}
	if service.identities == nil {
		service.identities = make(map[notifyIdentity]*Subscriber)
	}
	service.identities[identity] = s
	return identity, true
}

func (s *Subscriber) releaseNotifyIdentityLocked(identity notifyIdentity) {
	if identity.event == "" {
		return
	}
	s.service.mu.Lock()
	if s.service.identities[identity] == s {
		delete(s.service.identities, identity)
	}
	s.service.mu.Unlock()
}

func (s *Service) stopSubscribers() {
	s.mu.Lock()
	s.closed = true
	var active []*Subscriber
	for _, members := range s.subscribers {
		for _, member := range members {
			active = append(active, member.subscriber)
		}
	}
	clear(s.subscribers)
	clear(s.identities)
	notifiers := make([]*Notifier, 0, len(s.notifiers))
	for _, notifier := range s.notifiers {
		notifiers = append(notifiers, notifier)
	}
	clear(s.notifiers)
	s.mu.Unlock()
	for _, subscriber := range active {
		subscriber.Close()
	}
	for _, notifier := range notifiers {
		notifier.Close()
	}
}
