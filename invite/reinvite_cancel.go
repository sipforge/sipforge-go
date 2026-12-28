package invite

import (
	"context"

	"github.com/sipforge/sipforge-go"
)

type reinviteCancelPhase uint8

const (
	reinviteCancelDeferred reinviteCancelPhase = iota
	reinviteCancelSubmitting
	reinviteCancelSent
)

type reinviteCancellation struct {
	phase    reinviteCancelPhase
	deferred bool
}

// PrepareCancelReinvite prepares an owned CANCEL for a pending outgoing
// modification. Before provisional progress it defers cancellation and
// returns nil, nil. The established session remains in Confirmed.
func (s *Session) PrepareCancelReinvite() (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	m := r.mod
	if !r.canCancelReinviteLocked(m) || m.client.cancel != nil {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	if m.tx == nil || m.tx.Info().State == sipforge.TransactionCalling {
		m.client.cancel = &reinviteCancellation{phase: reinviteCancelDeferred, deferred: true}
		m.client.retryOn491 = false
		r.mu.Unlock()
		return nil, nil
	}
	if m.tx.Info().State != sipforge.TransactionProceeding {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	tx := m.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	return tx.PrepareCancel()
}

// SendCancelReinvite submits the prepared modification CANCEL. Successful
// admission transfers out. Rejection preserves it. Keep out stable for this
// call. The CANCEL's response does not itself settle the modification.
func (s *Session) SendCancelReinvite(ctx context.Context, out *sipforge.SendContext) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	if ctx == nil || out.Message() == nil {
		return sipforge.ErrInvalidTransaction
	}
	r.mu.Lock()
	m := r.mod
	if !r.canCancelReinviteLocked(m) || m.client.cancel != nil ||
		m.tx == nil || m.tx.Info().State != sipforge.TransactionProceeding {
		r.mu.Unlock()
		return sipforge.ErrDialogState
	}
	pending := &reinviteCancellation{phase: reinviteCancelSubmitting}
	m.client.cancel = pending
	tx := m.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	return r.startReinviteCancel(ctx, m, pending, tx, out)
}

func (r *sessionRecord) canCancelReinviteLocked(m *modification) bool {
	return r.mod == m && m != nil && m.role == sipforge.TransactionClient &&
		!m.client.accepted && r.canContinueReinviteLocked()
}

func (r *sessionRecord) sendDeferredReinviteCancel(m *modification) {
	r.mu.Lock()
	if !r.canCancelReinviteLocked(m) || m.client.cancel == nil || m.client.cancel.phase != reinviteCancelDeferred || m.tx == nil {
		r.mu.Unlock()
		return
	}
	pending := m.client.cancel
	pending.phase = reinviteCancelSubmitting
	tx := m.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	out, err := tx.PrepareCancel()
	if err != nil {
		r.failReinviteCancel(m, pending, err)
		return
	}
	if err := r.startReinviteCancel(context.Background(), m, pending, tx, out); err != nil {
		out.Release()
	}
}

func (r *sessionRecord) startReinviteCancel(ctx context.Context, m *modification, pending *reinviteCancellation, invite *sipforge.Transaction, out *sipforge.SendContext) error {
	if !r.retain() {
		r.failReinviteCancel(m, pending, sipforge.ErrDialogState)
		return sipforge.ErrDialogState
	}
	parent := invite.Retain()
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	child, err := invite.StartCancel(ctx, out, sipforge.TransactionClientOptions{}, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		switch event.State {
		case sipforge.TransactionCompleted, sipforge.TransactionTerminated:
			cancel()
		case sipforge.TransactionDestroyed:
			defer r.release(false)
			defer parent.Release()
		}
		if event.State == sipforge.TransactionTerminated && event.Kind == sipforge.TransactionTransportFailure && !parent.CancelDelivered() {
			r.failReinviteCancel(m, pending, nil)
		}
		r.reportTransaction(tx, event)
	})
	if err != nil {
		cancel()
		parent.Release()
		r.failReinviteCancel(m, pending, err)
		r.release(false)
		return err
	}
	child.Release()
	r.mu.Lock()
	if r.mod == m && m.client.cancel == pending {
		pending.phase = reinviteCancelSent
		m.client.retryOn491 = false
	}
	r.mu.Unlock()
	return nil
}

func (r *sessionRecord) failReinviteCancel(m *modification, pending *reinviteCancellation, err error) {
	r.mu.Lock()
	if r.mod != m || m.client.cancel != pending {
		r.mu.Unlock()
		return
	}
	m.client.cancel = nil
	report := err != nil && pending.deferred && r.canContinueReinviteLocked()
	if report {
		r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Err: err})
	}
	r.mu.Unlock()
	if report {
		r.flushNotifications()
	}
}
