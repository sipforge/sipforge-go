package event

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type subscriberNotification struct {
	key             sipforge.DialogKey
	rejection       int
	claim           notifyIdentity
	event           sip.EventValue
	value           sip.SubscriptionStateValue
	attempt         *subscribeAttempt
	prior           State
	input           *sipforge.ReceiveContext
	snapshot        any
	replaceSnapshot bool
}

func (s *Service) receiveEventRequest(in *sipforge.ReceiveContext) bool {
	message := in.Message()
	if message == nil || !message.IsRequest() {
		return false
	}
	switch string(message.Method().Token()) {
	case "SUBSCRIBE":
		if initialSubscribe(message) {
			return s.receiveSubscribe(in)
		}
		return s.receiveInDialogSubscribe(in)
	case "NOTIFY":
		subscriber, key, field, code := s.matchNotify(in)
		if subscriber == nil {
			return s.respondUnmatchedNotify(in, code)
		}
		// An associated dialog usage handles its transaction in the native lane.
		if in.Transaction() != nil {
			return s.respondUnmatchedNotify(in, 481)
		}
		notification, code := subscriber.reserveNotify(in, key, field)
		if code != 0 {
			return s.respondUnmatchedNotify(in, code)
		}
		tx, err := s.endpoint.NewServerTransaction(in, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			subscriber.observeNotify(notification, tx, event)
		})
		if err != nil {
			subscriber.discardNotify(notification)
			return !errors.Is(err, sipforge.ErrTransactionsDisabled)
		}
		defer tx.Release()
		if err := tx.FeedRequest(in); err != nil {
			subscriber.discardNotify(notification)
			retireUnansweredNotify(tx)
		}
		return true
	default:
		return false
	}
}

func notifyEventField(message sipforge.MessageView, count int) (sip.EventValue, bool) {
	if count == 0 || count > 1 {
		return sip.EventValue{}, false
	}
	var field sip.EventValue
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !isEventFieldName(row.WireName()) {
			continue
		}
		value, ok := row.Event()
		if !ok || field.Name != nil {
			return sip.EventValue{}, false
		}
		field = value
	}
	return field, field.Name != nil
}

func (s *Service) matchNotify(in *sipforge.ReceiveContext) (*Subscriber, sipforge.DialogKey, sip.EventValue, int) {
	field, ok := notifyEventField(in.Message(), wireEventCount(in.FrameBytes()))
	if !ok {
		return nil, sipforge.DialogKey{}, field, 400
	}
	key, err := in.DialogKey()
	if err != nil {
		if s.unsolicitedNotify(in, field) {
			return nil, key, field, 0
		}
		return nil, key, field, 481
	}
	s.mu.RLock()
	_, known := s.packageLocked(string(field.Name))
	stopped := s.closed
	owner := s.identities[makeNotifyIdentity(key, field)]
	members := append([]subscriptionMembership(nil), s.subscribers[subscriberScope{key.CallID, key.LocalTag}]...)
	s.mu.RUnlock()
	if stopped {
		return nil, key, field, 0
	}
	if !known {
		return nil, key, field, 489
	}
	var adopt *Subscriber
	referAmbiguous := false
	for _, member := range members {
		if member.event != string(field.Name) || member.key.RemoteTag != "" && member.key.RemoteTag != key.RemoteTag {
			continue
		}
		sub := member.subscriber
		if owner != nil && owner != sub {
			continue
		}
		sub.mu.Lock()
		match := sub.matchNotifyLocked(key, field)
		sub.mu.Unlock()
		switch match {
		case 2:
			return sub, key, field, 0
		case 1:
			if sub.refer && adopt != nil {
				referAmbiguous = true
			}
			adopt = sub
		}
	}
	if adopt != nil && !referAmbiguous {
		return adopt, key, field, 0
	}
	return nil, key, field, 481
}

func (s *Service) unsolicitedNotify(in *sipforge.ReceiveContext, field sip.EventValue) bool {
	if in.Transaction() != nil {
		return false
	}
	s.mu.RLock()
	pkg, registered := s.packageLocked(string(field.Name))
	enabled := !s.closed && registered && pkg.UnsolicitedNotify
	s.mu.RUnlock()
	if !enabled {
		return false
	}
	key, valid := untaggedNotifyEnvelope(in)
	if !valid {
		return false
	}
	if _, valid := notificationState(in); !valid {
		return false
	}
	if tx := s.endpoint.FindTransaction(key); tx != nil {
		tx.Release()
		return false
	}
	associated := in.Dialog()
	defer associated.Release()
	return associated == nil
}

// Matching returns two for an exact identity and one for opt-in adoption.
func (s *Subscriber) matchNotifyLocked(key sipforge.DialogKey, field sip.EventValue) int {
	if s.dialog == nil || key.CallID != s.key.CallID || key.LocalTag != s.key.LocalTag {
		return 0
	}
	branch, identity := s.branches[key], s.identity
	if branch != nil {
		if branch.dialog == nil || branch.state == Terminated {
			return 0
		}
		if branch.state == Null && !subscribeDispatched(branch.pending) {
			return 0
		}
		identity = branch.identity
	} else {
		p := s.initial
		if !subscribeDispatched(p) || !p.outOfDialog || p.windowClosed || !p.window.IsZero() && !time.Now().Before(p.window) ||
			len(s.branches)+len(s.notify) >= subscriptionBranchLimit || !s.pkg.AllowForks && (len(s.branches) != 0 || len(s.notify) != 0) {
			return 0
		}
	}
	if sameSubscriptionEvent(identity, field) {
		return 2
	}
	original, _ := identity.Event()
	if s.refer && field.ID == nil && bytes.Equal(original.Name, field.Name) && s.initial != nil {
		first := s.dialog.FirstReferCSeq()
		if first == 0 || bytes.Equal(original.ID, strconv.AppendUint(nil, uint64(first), 10)) {
			return 1
		}
	}
	if s.options.OmitEventID && original.ID == nil && field.ID != nil && bytes.Equal(original.Name, field.Name) {
		return 1
	}
	return 0
}

func subscribeDispatched(p *subscribeAttempt) bool {
	return p != nil && (p.admitted || !p.writtenAt.IsZero())
}

func (s *Subscriber) attachNotifyUsageLocked(branch *subscriberBranch) error {
	method, _ := sip.BorrowMethod([]byte("NOTIFY"))
	usage, err := branch.dialog.AddUsage(sipforge.DialogUsageOptions{
		MethodToken: method,
		Receive: func(_ *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
			candidate, key, field, code := s.service.matchNotify(in)
			if candidate != s || code != 0 {
				return false
			}
			notification, code := s.reserveNotify(in, key, field)
			if code != 0 {
				// Reply in the native transaction lane after it receives the route.
				notification = &subscriberNotification{key: key, rejection: code}
			}
			s.mu.Lock()
			if s.dialog == nil {
				s.discardNotifyLocked(notification)
				s.mu.Unlock()
				return false
			}
			if s.wireNotify == nil {
				s.wireNotify = make(map[*sipforge.Transaction]*subscriberNotification)
			}
			s.wireNotify[in.Transaction()] = notification
			s.mu.Unlock()
			return true
		},
		OnTransaction: func(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			s.mu.Lock()
			notification := s.wireNotify[tx]
			s.mu.Unlock()
			if notification != nil {
				s.observeNotify(notification, tx, event)
			}
		},
	})
	branch.usage = usage
	return err
}

func (s *Subscriber) reserveNotify(in *sipforge.ReceiveContext, key sipforge.DialogKey, field sip.EventValue) (*subscriberNotification, int) {
	state, valid := notificationState(in)
	if !valid {
		return nil, 400
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.matchNotifyLocked(key, field) == 0 {
		return nil, 481
	}
	if s.notify[key] != nil {
		return nil, 500
	}
	branch := s.branches[key]
	if branch == nil && !bytes.EqualFold(state.State, []byte("terminated")) && s.dialog.CheckSubscriberNotify(in) != nil {
		return nil, 400
	}
	owned, err := in.Clone()
	if err != nil {
		return nil, 503
	}
	pending, prior := s.initial, s.state
	if branch != nil {
		pending, prior = branch.pending, branch.state
		if pending != nil && pending.writtenAt.IsZero() && (!pending.initial || !pending.admitted) {
			pending = nil
		}
		cancelSubscriberTimer(&branch.rejected)
		branch.unsubscribeDue = false
	}
	note := &subscriberNotification{key: key, event: field, value: state, attempt: pending, prior: prior, input: owned}
	claimField := field
	if s.refer {
		claimField, _ = s.identity.Event()
	}
	if branch == nil || !sameSubscriptionEvent(branch.identity, claimField) {
		claim, available := s.holdNotifyIdentityLocked(key, claimField)
		if !available {
			owned.Release()
			return nil, 481
		}
		note.claim = claim
	}
	if s.notify == nil {
		s.notify = make(map[sipforge.DialogKey]*subscriberNotification)
	}
	s.notify[key] = note
	return note, 0
}

func notificationState(in *sipforge.ReceiveContext) (sip.SubscriptionStateValue, bool) {
	message := in.Message()
	if wireFieldCount(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("Subscription-State"))
	}) > 1 {
		return sip.SubscriptionStateValue{}, false
	}
	var found sip.SubscriptionStateValue
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("Subscription-State")) {
			continue
		}
		state, ok := row.SubscriptionState()
		if !ok || found.State != nil {
			return sip.SubscriptionStateValue{}, false
		}
		found = state
	}
	return found, found.State != nil
}

func (s *Subscriber) discardNotify(note *subscriberNotification) {
	s.mu.Lock()
	s.discardNotifyLocked(note)
	s.mu.Unlock()
	s.flushSubscriber()
}

func (s *Subscriber) discardNotifyLocked(note *subscriberNotification) {
	if s.notify[note.key] == note {
		delete(s.notify, note.key)
	}
	note.input.Release()
	note.input = nil
	note.snapshot = nil
	note.replaceSnapshot = false
	s.releaseNotifyIdentityLocked(note.claim)
	note.claim = notifyIdentity{}
	if s.initial != nil && s.initial.windowClosed && s.branches[note.key] == nil {
		delete(s.grants, note.key)
		if s.dialog != nil {
			s.endEmptyInitialWindowLocked(s.initial)
		}
	}
	if p := note.attempt; s.dialog != nil && p != nil && p.completed && p.confirmed && (p.refer || p.expires != 0) {
		s.finishConfirmedAttemptLocked(p)
	}
	s.unregisterIfIdleLocked()
}

func (s *Subscriber) observeNotify(note *subscriberNotification, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	switch {
	case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
		s.answerNotify(note, tx, event.Receive)
	case event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200:
		s.mu.Lock()
		if note.input != nil && s.dialog != nil {
			if event.StatusCode < 300 {
				s.commitNotifyLocked(note, tx.Info().CSeq)
			} else if branch := s.branches[note.key]; branch != nil && branch.dialog != nil {
				s.waitAfterNotifyRejectionLocked(note.key, branch)
			}
		}
		s.discardNotifyLocked(note)
		delete(s.wireNotify, tx)
		s.mu.Unlock()
		s.flushSubscriber()
	case event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed:
		s.mu.Lock()
		delete(s.wireNotify, tx)
		s.discardNotifyLocked(note)
		s.mu.Unlock()
		s.flushSubscriber()
	case event.Kind == sipforge.TransactionTransportFailure:
		if event.AttemptedStatusCode >= 200 {
			retireUnansweredNotify(tx)
		}
	}
	if note.rejection == 0 {
		s.reportSubscriberTransaction(tx, event)
	}
}

func (s *Subscriber) answerNotify(note *subscriberNotification, tx *sipforge.Transaction, in *sipforge.ReceiveContext) {
	if note.rejection != 0 {
		s.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: note.rejection}, sip.Header{})
		return
	}
	s.mu.Lock()
	if s.dialog == nil || note.input == nil {
		s.mu.Unlock()
		s.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	branch := s.branches[note.key]
	dialog := s.dialog
	if branch != nil {
		dialog = branch.dialog
	}
	if dialog == nil {
		s.mu.Unlock()
		s.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	if p := note.attempt; p != nil && p.initial && note.prior == Null {
		s.publishSubscribeSentLocked(p, branch)
		note.prior = Sent
	}
	if p := note.attempt; p != nil && !p.refer && (p.expires != 0 || bytes.EqualFold(note.value.State, []byte("terminated"))) {
		p.confirmed = true
		s.confirmSubscribeWriteLocked(p)
		cancelSubscriberTimer(&p.confirmation)
	}
	contact := dialog.Info().Contact
	callback := s.options.OnNotify
	s.mu.Unlock()
	s.flushSubscriber()
	s.mu.Lock()
	live := s.notifyCurrentLocked(note)
	s.mu.Unlock()
	if !live {
		s.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	result := NotifyResponse{StatusCode: 200}
	if callback != nil {
		request, _ := in.Message().Clone()
		value, _ := notificationState(in)
		if request != nil {
			result = callback(s, NotifyEvent{Dialog: note.key, Request: request.ReadOnlyView(), Transaction: tx, Prior: note.prior, Subscription: value})
		}
	}
	if result.StatusCode == 0 {
		result.StatusCode = 200
	}
	if result.StatusCode < 200 || result.StatusCode > 699 || result.StatusCode == 202 || result.StatusCode == 408 {
		result = NotifyResponse{StatusCode: 500}
	}
	s.mu.Lock()
	if !s.notifyCurrentLocked(note) {
		result = NotifyResponse{StatusCode: 481}
	} else if result.StatusCode < 300 && result.ReplaceSnapshot {
		note.snapshot = result.Snapshot
		note.replaceSnapshot = true
	}
	s.mu.Unlock()
	if result.StatusCode >= 300 || branch == nil && bytes.EqualFold(note.value.State, []byte("terminated")) {
		contact = sip.Header{}
	}
	s.service.sendNotifyResponse(in, tx, result, contact)
}

func (s *Subscriber) notifyCurrentLocked(note *subscriberNotification) bool {
	if s.dialog == nil || note.input == nil {
		return false
	}
	if branch := s.branches[note.key]; branch != nil {
		return branch.dialog != nil
	}
	return note.attempt != nil && !note.attempt.failed
}

func (s *Subscriber) commitNotifyLocked(note *subscriberNotification, cseq uint32) {
	key, branch, pending := note.key, s.branches[note.key], note.attempt
	state, name, reason := Unknown, string(note.value.State), ""
	switch strings.ToLower(name) {
	case "terminated":
		state, reason = Terminated, string(note.value.Reason)
	case "active":
		state = Active
	case "pending":
		state = Pending
	}
	if branch != nil && (branch.dialog == nil || branch.hasLastCSeq && branch.lastCSeq >= cseq) {
		return
	}
	if pending != nil && pending.refer {
		if first := s.dialog.FirstReferCSeq(); first == 0 || pending.cseq < first {
			if tx := s.service.endpoint.FindTransaction(pending.wire); tx != nil {
				tx.ConfirmReferSent(note.input)
				tx.Release()
			}
		}
		pending.confirmed = true
		s.confirmSubscribeWriteLocked(pending)
		cancelSubscriberTimer(&pending.confirmation)
	}
	if branch == nil {
		if pending == nil || pending.failed {
			return
		}
		branch = &subscriberBranch{identity: s.identity, expires: pending.expires, grant: pending.expires, state: s.state}
		if s.options.KeepRequestedExpires {
			branch.expires = s.expires
		}
		if state != Terminated {
			if pending.expires == 0 && !pending.refer {
				return
			}
			dialog, err := s.dialog.EstablishSubscriberDialog(note.input)
			if err != nil {
				s.publishStateLocked(key, nil, Terminated, Terminated.String(), "dialog", nil, err)
				return
			}
			branch.dialog = dialog
			if err := s.attachNotifyUsageLocked(branch); err != nil {
				dialog.Release()
				s.publishStateLocked(key, nil, Terminated, Terminated.String(), "dialog", nil, err)
				return
			}
			branch.setRoute(pending)
		}
		s.addBranchLocked(key, branch)
	}
	branch.lastCSeq, branch.hasLastCSeq = cseq, true
	if note.claim.event != "" {
		s.releaseNotifyIdentityLocked(branch.claim)
		branch.claim, note.claim = note.claim, notifyIdentity{}
	}
	identity, _ := branch.identity.Event()
	if s.options.OmitEventID && identity.ID == nil && note.event.ID != nil {
		identity.ID = note.event.ID
		branch.identity, _ = sip.NewEventHeader(identity)
	}
	if note.replaceSnapshot {
		branch.notifySnapshot = note.snapshot
	}
	if state == Terminated {
		if pending != nil {
			cancelSubscriberTimer(&pending.finalWait)
		}
		s.terminateBranchLocked(key, branch, reason, nil, nil)
		return
	}
	s.publishStateLocked(key, branch, state, name, "", nil, nil)
	var notified time.Time
	if note.value.HasExpires && (state == Pending || state == Active) {
		received := note.input.ReceivedAt()
		notified = received.Add(time.Duration(note.value.Expires) * time.Second)
		if pending != nil && !pending.outOfDialog && (pending.notifyDeadline.IsZero() || notified.Before(pending.notifyDeadline)) {
			pending.notifyDeadline = notified
		}
		if s.refer && !branch.hasGrant {
			// The initial lease comes from NOTIFY. Refresh grants use the
			// local SUBSCRIBE sequence, independent of remote NOTIFY CSeq.
			s.applyGrantLocked(key, branch, subscriptionGrantAt(received, note.value.Expires, 0), time.Time{})
			return
		}
	}
	if grant, ok := s.grants[key]; ok {
		delete(s.grants, key)
		s.applyGrantLocked(key, branch, grant, notified)
	} else if !notified.IsZero() && (branch.deadline.IsZero() || notified.Before(branch.deadline)) {
		s.setLeaseLocked(key, branch, notified)
	}
}
