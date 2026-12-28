package event

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

func publicationEntityTag(in *sipforge.ReceiveContext) []byte {
	if wireFieldCount(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("SIP-ETag"))
	}) > 1 {
		return nil
	}
	var tag []byte
	message := in.Message()
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("SIP-ETag")) {
			continue
		}
		if tag != nil {
			return nil
		}
		value := row.Value()
		if _, err := sip.BorrowMethod(value); err != nil {
			return nil
		}
		tag = bytes.Clone(value)
	}
	return tag
}

func publicationGrant(in *sipforge.ReceiveContext) (uint32, bool) {
	interval, present, valid := subscriptionExpires(in.Message())
	count := wireFieldCount(in.FrameBytes(), func(name []byte) bool {
		return bytes.EqualFold(name, []byte("Expires"))
	})
	return interval, present && valid && (count == 1 || count < 0)
}

func (p *PublicationClient) completePublicationAttempt(draft *PublicationRequest, dispatch *publicationDispatch, event sipforge.TransactionEvent) {
	attempt := dispatch.attempt
	result := PublicationResult{Err: event.Err}
	in := event.Receive
	if in != nil && event.Kind == sipforge.TransactionReceive {
		result.StatusCode = event.StatusCode
		if result.StatusCode == 401 || result.StatusCode == 407 {
			handled, err := p.continuePublicationDigest(draft, dispatch, in.Message())
			if err == nil {
				return
			}
			if handled {
				p.finishPublication(attempt, PublicationResult{Err: err}, nil, time.Time{})
				return
			}
			result.Err = err
		}
		if message, err := in.Message().Clone(); err == nil {
			result.Reason = string(message.ReasonPhrase())
			result.Response = message.ReadOnlyView()
		} else {
			result.Err = errors.Join(result.Err, err)
		}
	} else if event.Kind == sipforge.TransactionProtocolTimer && event.StatusCode == 408 && errors.Is(event.Err, sipforge.ErrTransactionTimeout) {
		result.StatusCode, result.Err = 408, nil
	}
	p.mu.Lock()
	written := dispatch.written
	p.mu.Unlock()
	p.finishPublication(attempt, result, in, written)
}

func (p *PublicationClient) continuePublicationDigest(draft *PublicationRequest, previous *publicationDispatch, challenge sipforge.MessageView) (handled bool, err error) {
	const maxContinuations = 8
	if previous.continuations == maxContinuations {
		return false, auth.ErrDigestRejectedCredentials
	}
	attempt := previous.attempt
	if err := p.checkPublicationWire(draft, previous, draft.Message(), false); err != nil {
		return true, err
	}
	if err := context.Cause(attempt.ctx); err != nil {
		return true, err
	}
	if previous.content != nil {
		if err := draft.Message().SetBody(previous.content.body); err != nil {
			return true, err
		}
	}
	retry, err := p.preparePublicationDigest(draft, challenge)
	if err != nil {
		return false, err
	}
	next := &publicationDispatch{
		attempt: attempt, tag: previous.tag, deadline: previous.deadline, via: previous.via,
		routing: previous.routing, content: previous.content, continuations: previous.continuations + 1,
	}
	if err := p.sendPublicationAttempt(retry, next); err != nil {
		retry.Release()
		return true, err
	}
	return true, nil
}

func (p *PublicationClient) finishPublication(attempt *publicationAttempt, result PublicationResult, in *sipforge.ReceiveContext, written time.Time) {
	result.Operation, result.Token, result.Automatic = attempt.operation, attempt.options.Token, attempt.automatic
	if result.Token == nil {
		result.Token = p.token
	}
	p.mu.Lock()
	if p.pending != attempt {
		p.mu.Unlock()
		attempt.release()
		return
	}
	p.pending = nil
	if attempt.automatic && attempt.maintenance != p.maintenance && !attempt.written && result.StatusCode == 0 {
		p.mu.Unlock()
		attempt.release()
		p.drainPublications()
		return
	}
	if result.StatusCode >= 200 && result.StatusCode < 300 {
		p.stopPublicationRenewalLocked()
		p.applyPublicationGrantLocked(attempt, in, written, &result)
		if attempt.autoRefresh && result.HasGrant {
			if result.Grant == 0 {
				result.HasRenewalInterval = true
			} else if attempt.maintenance == p.maintenance && len(p.lease.tag) != 0 {
				if err := p.schedulePublicationRenewalLocked(attempt); err != nil {
					result.Err = errors.Join(result.Err, err)
				} else {
					result.RenewalInterval, result.HasRenewalInterval = result.Grant, true
				}
			}
		}
	} else if result.StatusCode == 412 && attempt.operation != PublicationInitial {
		p.lease = publicationLease{}
		p.stopPublicationRenewalLocked()
	}
	holdQueue := p.onComplete != nil
	p.notifying = holdQueue
	p.mu.Unlock()
	attempt.release()

	if holdQueue {
		defer func() {
			p.mu.Lock()
			p.notifying = false
			p.mu.Unlock()
			p.drainPublications()
		}()
	} else {
		defer p.drainPublications()
	}
	p.mu.Lock()
	complete := p.onComplete
	if p.closed {
		complete = nil
	}
	p.mu.Unlock()
	if complete != nil {
		complete(p, result)
	}
}

func (p *PublicationClient) applyPublicationGrantLocked(attempt *publicationAttempt, in *sipforge.ReceiveContext, written time.Time, result *PublicationResult) {
	// Any successful state change can rotate the prior entity tag. A malformed
	// success must never leave the old value eligible for another request.
	p.lease = publicationLease{}
	interval, valid := publicationGrant(in)
	if valid && interval == 0 {
		result.HasGrant = true
		return
	}
	if attempt.operation == PublicationRemove || !valid || attempt.hasExpires && interval > attempt.expires {
		return
	}
	tag := publicationEntityTag(in)
	if len(tag) == 0 {
		return
	}
	at := written
	received := in.ReceivedAt()
	if at.IsZero() || !received.IsZero() && received.Before(at) {
		at = received
	}
	if at.IsZero() {
		at = time.Now()
	}
	deadline := at.Add(time.Duration(interval) * time.Second)
	result.HasGrant, result.Grant, result.Deadline = true, interval, deadline
	if time.Now().Before(deadline) {
		p.lease = publicationLease{tag: tag, interval: interval, deadline: deadline, autoRefresh: attempt.autoRefresh}
		result.EntityTag = bytes.Clone(tag)
	}
}
