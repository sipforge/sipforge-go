package event

import (
	"context"
	"time"
)

type publicationRenewal struct {
	options     PublicationSendOptions
	deadline    time.Time
	maintenance uint64
	cancel      func()
	due         bool
	ahead       int
}

func (p *PublicationClient) schedulePublicationRenewalLocked(attempt *publicationAttempt) error {
	grant := time.Duration(p.lease.interval) * time.Second
	due := p.lease.deadline.Add(-min(5*time.Second, grant/2))
	options := attempt.options
	// New transactions select a transport from the current configured route.
	// Keep immutable TLS and wire choices without extending any socket hold.
	options.Transport, options.Token = nil, nil
	plan := &publicationRenewal{options: options, deadline: p.lease.deadline, maintenance: p.maintenance}
	cancel, err := p.endpoint.After(max(0, time.Until(due)), func() {
		p.mu.Lock()
		if p.closed || p.renewal != plan {
			p.mu.Unlock()
			return
		}
		plan.due = true
		plan.ahead = len(p.queue)
		p.mu.Unlock()
		p.drainPublications()
	})
	if err != nil {
		return err
	}
	plan.cancel = cancel
	p.renewal = plan
	return nil
}

func (p *PublicationClient) stopPublicationRenewalLocked() {
	if plan := p.renewal; plan != nil {
		p.renewal = nil
		plan.cancel()
	}
}

func (p *PublicationClient) takePublicationRenewalLocked() *publicationRenewal {
	plan := p.renewal
	if plan == nil || !plan.due || plan.ahead != 0 {
		return nil
	}
	p.renewal = nil
	if plan.maintenance != p.maintenance || !time.Now().Before(plan.deadline) {
		return nil
	}
	return plan
}

func (p *PublicationClient) newPublicationRenewalLocked(plan *publicationRenewal) *publicationAttempt {
	// This operation belongs to the client and endpoint rather than to the
	// context of an earlier request. Close cancels its pending local work.
	ctx, cancel := context.WithCancel(context.Background())
	attempt := &publicationAttempt{
		operation: PublicationRefresh, automatic: true, autoRefresh: true,
		maintenance: plan.maintenance, ctx: ctx, cancel: cancel, options: plan.options,
	}
	p.pending = attempt
	return attempt
}

func (p *PublicationClient) startPublicationRenewal(attempt *publicationAttempt) {
	draft, err := p.preparePublish(PublicationRefresh, true)
	if err == nil {
		attempt.expires, attempt.hasExpires = draft.expires, draft.hasExpires
		err = p.startPublication(draft, attempt)
		if err != nil {
			draft.Release()
		}
	}
	if err != nil {
		p.finishPublication(attempt, PublicationResult{Err: err}, nil, time.Time{})
	}
}
