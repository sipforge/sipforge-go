package event

import (
	"bytes"
	"context"
	"time"

	"github.com/sipforge/sipforge-go"
)

// SendPublish submits an operation. A nil error transfers the draft's
// reference, including when waiting in the FIFO. An immediate rejection
// preserves it. Use SubmitPublish to distinguish the two admission outcomes.
func (p *PublicationClient) SendPublish(ctx context.Context, draft *PublicationRequest, options PublicationSendOptions) error {
	_, err := p.SubmitPublish(ctx, draft, options)
	return err
}

// SubmitPublish starts or queues an operation. A rejection leaves the draft
// with the caller and does not issue a completion. After acceptance the
// callback may run before this call returns. Keep ctx available for routing,
// the first write and any authentication continuation. Canceling queued work
// makes its terminal outcome local when it reaches the front of the queue.
func (p *PublicationClient) SubmitPublish(ctx context.Context, draft *PublicationRequest, options PublicationSendOptions) (PublicationAdmission, error) {
	if p == nil || p.endpoint == nil {
		return 0, ErrPublicationClosed
	}
	if ctx == nil || draft == nil || draft.client != p || draft.state == nil || options.MaxRetransmissions < 0 {
		return 0, ErrInvalidPublication
	}
	if err := context.Cause(ctx); err != nil {
		return 0, err
	}
	p.mu.Lock()
	submitted, closed := draft.state.submitted, p.closed
	p.mu.Unlock()
	if closed {
		return 0, ErrPublicationClosed
	}
	message := draft.Message()
	if submitted || message == nil {
		return 0, ErrInvalidPublication
	}
	if err := p.checkPublicationDraft(draft, message); err != nil {
		return 0, err
	}

	if options.Transport != nil {
		options.Transport = options.Transport.Retain()
		if options.Transport == nil {
			return 0, sipforge.ErrUnsuitableTransport
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	attempt := &publicationAttempt{
		operation: draft.operation, expires: draft.expires, hasExpires: draft.hasExpires,
		autoRefresh: draft.autoRefresh, maintenance: draft.maintenance, ctx: ctx, cancel: cancel, options: options,
	}
	admission, err := p.admitPublication(draft, attempt)
	if err != nil {
		attempt.release()
		return 0, err
	}
	if admission == PublicationQueued {
		p.drainPublications()
		return admission, nil
	}
	if err := p.startPublication(draft, attempt); err != nil {
		p.mu.Lock()
		if p.pending == attempt {
			p.pending = nil
		}
		draft.state.submitted = false
		p.mu.Unlock()
		attempt.release()
		p.drainPublications()
		return 0, err
	}
	return admission, nil
}

func (p *PublicationClient) admitPublication(draft *PublicationRequest, attempt *publicationAttempt) (PublicationAdmission, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, ErrPublicationClosed
	}
	if draft.state.submitted {
		return 0, ErrInvalidPublication
	}
	if p.pending != nil || len(p.queue) != 0 || p.notifying || p.renewal != nil && p.renewal.due {
		if p.queueCapacity == 0 {
			return 0, ErrPublicationBusy
		}
		if len(p.queue) >= p.queueCapacity {
			return 0, ErrPublicationQueueFull
		}
		owned := *draft
		draft.out = nil
		draft.state.submitted = true
		p.queue = append(p.queue, publicationWork{attempt: attempt, draft: &owned})
		return PublicationQueued, nil
	}
	p.pending = attempt
	draft.state.submitted = true
	return PublicationStarted, nil
}

func (p *PublicationClient) startPublication(draft *PublicationRequest, attempt *publicationAttempt) error {
	if err := context.Cause(attempt.ctx); err != nil {
		return err
	}
	dispatch, err := p.publicationCondition(attempt)
	if err != nil {
		return err
	}
	if err := appendPublicationCondition(draft.Message(), dispatch.tag); err != nil {
		return err
	}
	if err := p.sendPublicationAttempt(draft, dispatch); err != nil {
		return p.restorePublication(draft, dispatch, err)
	}
	return nil
}

func (p *PublicationClient) publicationCondition(attempt *publicationAttempt) (*publicationDispatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.pending != attempt {
		return nil, ErrPublicationClosed
	}
	if attempt.automatic && attempt.maintenance != p.maintenance {
		return nil, context.Canceled
	}
	p.expireLeaseLocked(time.Now())
	dispatch := &publicationDispatch{attempt: attempt, via: p.via}
	if attempt.operation != PublicationInitial {
		if len(p.lease.tag) == 0 {
			return nil, ErrPublicationCondition
		}
		dispatch.tag = bytes.Clone(p.lease.tag)
		dispatch.deadline = p.lease.deadline
		if attempt.operation == PublicationRemove {
			attempt.autoRefresh = p.lease.autoRefresh
		}
	}
	return dispatch, nil
}

// One caller drains the lane iteratively even when the native service
// completes queued requests inline while it is starting them.
func (p *PublicationClient) drainPublications() {
	p.mu.Lock()
	if p.draining {
		p.mu.Unlock()
		return
	}
	p.draining = true
	for !p.closed && p.pending == nil && !p.notifying {

		if plan := p.takePublicationRenewalLocked(); plan != nil {
			attempt := p.newPublicationRenewalLocked(plan)
			p.mu.Unlock()
			p.startPublicationRenewal(attempt)
			p.mu.Lock()
			continue
		}
		if len(p.queue) == 0 {
			break
		}
		work := p.queue[0]
		p.queue[0] = publicationWork{}
		p.queue = p.queue[1:]
		if p.renewal != nil && p.renewal.due && p.renewal.ahead > 0 {
			p.renewal.ahead--
		}
		p.pending = work.attempt
		p.mu.Unlock()

		if err := p.startPublication(work.draft, work.attempt); err != nil {
			work.draft.Release()
			p.finishPublication(work.attempt, PublicationResult{Err: err}, nil, time.Time{})
		}

		p.mu.Lock()
	}
	p.draining = false
	p.mu.Unlock()
}
