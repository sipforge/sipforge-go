package event

import (
	"bytes"
	"context"
	"math"
	"net/netip"
	"strconv"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (s *Subscriber) reserveSubscribe(out *sipforge.SendContext, options SubscribeSendOptions, refer bool) (*subscribeAttempt, *sipforge.Dialog, error) {
	dialog := out.Dialog()
	if dialog == nil {
		return nil, nil, sipforge.ErrInvalidDialog
	}
	var field sip.EventValue
	var expires uint32
	var valid bool
	if refer {
		var cseq uint32
		cseq, valid = subscriberReferCSeq(out.Message())
		field = sip.EventValue{Name: []byte("refer"), ID: strconv.AppendUint(nil, uint64(cseq), 10)}
	} else {
		var fieldOK, present bool
		field, fieldOK = notifyEventField(out.Message(), -1)
		expires, present, valid = subscriptionExpires(out.Message())
		valid = valid && present && fieldOK
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	attempt, err := s.reserveOnDialogLocked(dialog, field, valid, expires, options, refer)
	if err != nil {
		dialog.Release()
		return nil, nil, err
	}
	return attempt, dialog, nil
}

func (s *Subscriber) reserveOnDialogLocked(dialog *sipforge.Dialog, field sip.EventValue, valid bool, expires uint32, options SubscribeSendOptions, refer bool) (*subscribeAttempt, error) {
	if s.dialog == nil || !valid || dialog.Endpoint() != s.service.endpoint {
		return nil, sipforge.ErrInvalidTransaction
	}
	t1 := s.service.endpoint.TransactionTimers().T1
	if t1 > math.MaxInt64/64 {
		return nil, sipforge.ErrInvalidTransaction
	}
	key := dialog.Info().Key
	branch := s.branches[key]
	start := branch == nil
	if start && (key != s.key || s.initial != nil || s.state != Null) ||
		!start && (branch.dialog == nil || branch.pending != nil) {
		return nil, sipforge.ErrDialogState
	}
	identity := s.identity
	if s.refer && refer != start {
		return nil, sipforge.ErrDialogState
	}
	if refer {
		var err error
		identity, err = sip.NewEventHeader(field)
		if err != nil {
			return nil, err
		}
	} else if branch != nil {
		identity = branch.identity
	}
	if !sameSubscriptionEvent(identity, field) {
		return nil, sipforge.ErrInvalidTransaction
	}
	priorIdentity := s.identity
	if refer {
		s.identity = identity
	}
	if err := s.registerSubscriberLocked(); err != nil {
		s.identity = priorIdentity
		return nil, err
	}
	outOfDialog := start && key.RemoteTag == ""
	attempt := &subscribeAttempt{key: key, identity: identity, initial: start, outOfDialog: outOfDialog, refer: refer, expires: expires, options: options, timerN: 64 * t1}
	if start {
		s.initial = attempt
	}
	if !outOfDialog {
		if branch == nil {
			claim, available := s.holdNotifyIdentityLocked(key, field)
			if !available {
				s.initial = nil
				s.unregisterSubscriberLocked()
				s.identity = priorIdentity
				return nil, sipforge.ErrDialogState
			}
			branch = &subscriberBranch{claim: claim, dialog: dialog.Retain(), identity: identity, expires: expires, grant: expires}
			if s.options.KeepRequestedExpires {
				branch.expires = s.expires
			}
			if err := s.attachNotifyUsageLocked(branch); err != nil {
				s.releaseBranchLocked(branch)
				s.initial = nil
				s.unregisterSubscriberLocked()
				s.identity = priorIdentity
				return nil, err
			}
			s.addBranchLocked(key, branch)
		}
		branch.pending = attempt
	}
	return attempt, nil
}

func subscriberReferCSeq(message sipforge.MessageView) (uint32, bool) {
	var sequence uint32
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("CSeq")) {
			continue
		}
		number, method, ok := row.CSeq()
		if sequence != 0 || !ok || number == 0 || string(method.Token()) != "REFER" {
			return 0, false
		}
		sequence = number
	}
	return sequence, sequence != 0
}

func sameSubscriptionEvent(identity sip.Header, field sip.EventValue) bool {
	original, _ := identity.Event()
	return bytes.Equal(original.Name, field.Name) && (original.ID == nil) == (field.ID == nil) && bytes.Equal(original.ID, field.ID)
}

func subscriptionExpires(message sipforge.MessageView) (interval uint32, found, valid bool) {
	for index := range message.HeaderCount() {
		row, _ := message.HeaderAt(index)
		if !bytes.EqualFold(row.WireName(), []byte("Expires")) {
			continue
		}
		value, ok := row.NumericValue()
		if found || !ok || value > math.MaxUint32 {
			return 0, true, false
		}
		interval, found = uint32(value), true
	}
	return interval, found, true
}

func (s *Subscriber) addBranchLocked(key sipforge.DialogKey, branch *subscriberBranch) {
	if s.branches == nil {
		s.branches = make(map[sipforge.DialogKey]*subscriberBranch)
	}
	s.branches[key] = branch
	s.order = append(s.order, key)
	if s.primary == (sipforge.DialogKey{}) || s.branches[s.primary].state == Terminated && branch.state != Terminated {
		s.primary = key
	}
}

func (s *Subscriber) attemptLiveLocked(attempt *subscribeAttempt) bool {
	if s.dialog == nil || attempt == nil || attempt.completed {
		return false
	}
	if attempt.initial && s.initial == attempt {
		return true
	}
	branch := s.branches[attempt.key]
	return branch != nil && branch.pending == attempt && branch.state != Terminated
}

func (s *Subscriber) subscribeCanSend(attempt *subscribeAttempt) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attemptLiveLocked(attempt)
}

func (s *Subscriber) bindSubscribeCancellation(attempt *subscribeAttempt, cancel context.CancelFunc) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.attemptLiveLocked(attempt) {
		return false
	}
	attempt.cancel = cancel
	return true
}

func (s *Subscriber) rememberSubscribeTransport(attempt *subscribeAttempt, transport *sipforge.Transport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.attemptLiveLocked(attempt) {
		return
	}
	attempt.preferred.Release()
	attempt.preferred = transport.Retain()
	if branch := s.branches[attempt.key]; branch != nil {
		branch.setRoute(attempt)
	}
}

func (b *subscriberBranch) setRoute(attempt *subscribeAttempt) {
	b.preferred.Release()
	b.preferred = attempt.preferred.Retain()
	b.options = attempt.options
	b.options.Transport, b.options.Peer = nil, netip.AddrPort{}
}

func (s *Subscriber) subscribeWritten(attempt *subscribeAttempt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attemptLiveLocked(attempt) {
		s.confirmSubscribeWriteLocked(attempt)
	}
}

func (s *Subscriber) observeSubscribe(attempt *subscribeAttempt, tx *sipforge.Transaction, event sipforge.TransactionEvent, challengeHandled bool) {
	s.mu.Lock()
	if s.dialog == nil {
		s.mu.Unlock()
		return
	}
	if s.attemptLiveLocked(attempt) {
		s.applySubscribeEventLocked(attempt, tx.Info(), event, challengeHandled)
	}
	s.mu.Unlock()
	s.flushSubscriber()
	s.reportSubscriberTransaction(tx, event)
}

func (s *Subscriber) reportSubscriberTransaction(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	s.mu.Lock()
	callback := s.options.OnTransaction
	if s.dialog == nil {
		callback = nil
	}
	s.mu.Unlock()
	if callback != nil {
		callback(s, tx, event)
	}
}

func (s *Subscriber) applySubscribeEventLocked(attempt *subscribeAttempt, info sipforge.TransactionInfo, event sipforge.TransactionEvent, challengeHandled bool) {
	branch := s.branches[attempt.key]
	if event.Kind == sipforge.TransactionTransmit && event.Previous == sipforge.TransactionNull {
		attempt.wire, attempt.cseq = info.Key, info.CSeq
		if !attempt.admitted {
			attempt.admitted = true
			s.publishSubscribeSentLocked(attempt, branch)
		}
		return
	}
	if info.Key != attempt.wire {
		return
	}
	if event.Kind == sipforge.TransactionReceive && event.Receive != nil && event.Err == nil {
		s.confirmSubscribeWriteLocked(attempt)
		if event.StatusCode < 200 || event.State != sipforge.TransactionCompleted {
			return
		}
		if challengeHandled {
			cancelSubscriberTimer(&attempt.confirmation)
			attempt.writtenAt = time.Time{}
			return
		}
		response, _ := event.Receive.Message().Clone()
		if event.StatusCode < 300 {
			s.acceptSubscribeLocked(attempt, branch, event.Receive, response)
		} else {
			s.failSubscribeLocked(attempt, branch, event.StatusCode, response, nil)
		}
		return
	}
	if !challengeHandled && (event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed) && event.Previous != sipforge.TransactionCompleted {
		reason := "timeout"
		if event.Kind == sipforge.TransactionTransportFailure {
			reason = "transport"
		}
		s.endSubscribeLocked(attempt, branch, reason, nil, event.Err)
	}
}

func (s *Subscriber) publishSubscribeSentLocked(attempt *subscribeAttempt, branch *subscriberBranch) {
	if attempt.initial && (branch == nil && s.state == Null || branch != nil && branch.state == Null) {
		s.publishStateLocked(attempt.key, branch, Sent, Sent.String(), "", nil, nil)
	}
}

func (s *Subscriber) acceptSubscribeLocked(attempt *subscribeAttempt, branch *subscriberBranch, in *sipforge.ReceiveContext, response sipforge.MessageView) {
	if attempt.refer {
		if branch == nil && s.state == Sent && s.primary == (sipforge.DialogKey{}) || branch != nil && branch.state == Sent {
			s.publishStateLocked(attempt.key, branch, Accepted, Accepted.String(), "", response, nil)
		}
		attempt.completed = true
		if attempt.confirmed {
			s.finishConfirmedAttemptLocked(attempt)
		}
		return
	}
	message := in.Message()
	now := time.Now()
	if s.refer {
		now = in.ReceivedAt()
	}
	interval, present, valid := subscriptionExpires(message)
	count := wireFieldCount(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("Expires"))
	})
	valid = valid && (count < 0 || count == 0 && !present || count == 1 && present)
	if !present {
		interval = attempt.expires
	}
	grant := subscriptionGrantAt(now, min(attempt.expires, interval), attempt.cseq)
	if attempt.outOfDialog {
		if s.state == Sent && s.primary == (sipforge.DialogKey{}) {
			s.publishStateLocked(attempt.key, nil, Accepted, Accepted.String(), "", response, nil)
		}
		key := attempt.key
		key.RemoteTag = subscribeResponseTag(message)
		if key.RemoteTag != "" && attempt.expires != 0 && valid {
			if branch := s.branches[key]; branch != nil && branch.state != Terminated {
				s.applyGrantLocked(key, branch, grant, branch.deadline)
			} else if branch == nil && (!attempt.windowClosed || s.notify[key] != nil) {
				if s.grants == nil {
					s.grants = make(map[sipforge.DialogKey]subscribeGrant)
				}
				s.grants[key] = grant
			}
		}
	} else if branch != nil && branch.state != Terminated {
		if attempt.initial && branch.state == Sent {
			s.publishStateLocked(attempt.key, branch, Accepted, Accepted.String(), "", response, nil)
		}
		if attempt.expires != 0 && valid {
			s.applyGrantLocked(attempt.key, branch, grant, attempt.notifyDeadline)
		}
	}
	attempt.completed = true
	if !attempt.initial && attempt.expires == 0 && branch != nil && branch.state != Terminated {
		s.armFinalWaitLocked(attempt)
	}
	if attempt.confirmed && attempt.expires != 0 {
		s.finishConfirmedAttemptLocked(attempt)
	}
}

func subscriptionGrantAt(now time.Time, interval, cseq uint32) subscribeGrant {
	return subscribeGrant{interval: interval, cseq: cseq, expiresAt: now.Add(time.Duration(interval) * time.Second)}
}

func subscribeResponseTag(message sipforge.MessageView) string {
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() == sip.HeaderTo {
			address, _ := row.Address()
			tag, _ := address.Tag()
			return string(tag)
		}
	}
	return ""
}

func terminatingSubscribeStatus(status int) bool {
	return status >= 480 && status <= 485 || status == 404 || status == 405 || status == 410 ||
		status == 416 || status == 489 || status == 501 || status == 604
}

func (s *Subscriber) failSubscribeLocked(attempt *subscribeAttempt, branch *subscriberBranch, status int, response sipforge.MessageView, err error) {
	if attempt.initial || terminatingSubscribeStatus(status) {
		s.endSubscribeLocked(attempt, branch, "", response, err)
		return
	}
	if branch != nil && !s.options.KeepRequestedExpires {
		branch.expires = branch.grant
	}
	s.stopAttemptLocked(attempt)
	if branch != nil {
		branch.pending = nil
		s.resumeBranchTimersLocked(attempt.key, branch)
	}
}

func (s *Subscriber) rejectSubscribe(attempt *subscribeAttempt, err error, accepted bool) {
	s.mu.Lock()
	if s.attemptLiveLocked(attempt) {
		branch := s.branches[attempt.key]
		if accepted {
			s.endSubscribeLocked(attempt, branch, "transport", nil, err)
		} else {
			s.stopAttemptLocked(attempt)
			if attempt.initial {
				s.initial = nil
				if branch != nil {
					s.releaseBranchLocked(branch)
					delete(s.branches, attempt.key)
					s.order, s.primary = nil, sipforge.DialogKey{}
				}
				s.unregisterSubscriberLocked()
				if attempt.refer {
					s.identity, _ = sip.NewEventHeader(sip.EventValue{Name: []byte("refer")})
				}
			} else if branch != nil {
				branch.pending = nil
				s.resumeBranchTimersLocked(attempt.key, branch)
			}
		}
	}
	s.mu.Unlock()
	s.flushSubscriber()
}
