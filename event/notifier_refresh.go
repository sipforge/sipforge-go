package event

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// RefreshEvent describes a matching in-dialog SUBSCRIBE before its final
// response. Request is read-only and can be cloned. Transaction is borrowed.
// State and Reason expose timeout termination for an Expires-zero request.
type RefreshEvent struct {
	Dialog                            sipforge.DialogKey
	Request                           sipforge.MessageView
	Transaction                       *sipforge.Transaction
	Prior, State                      State
	RequestedExpires, ProposedExpires uint32
	HasExpires                        bool
	Reason                            string
}

type notifierRefresh struct {
	tx             *sipforge.Transaction
	cancel         context.CancelFunc
	offer          notifierOffer
	proposed       uint32
	prior          State
	zero, deciding bool
	rejection      int
	staged         *notifierNotification
}

func (n *Notifier) attachNotifierUsage() error {
	method, _ := sip.BorrowMethod([]byte("SUBSCRIBE"))
	usage, err := n.dialog.AddUsage(sipforge.DialogUsageOptions{
		MethodToken: method,
		Receive:     func(_ *sipforge.Dialog, in *sipforge.ReceiveContext) bool { return n.reserveRefresh(in) },
		OnTransaction: func(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			n.observeRefresh(tx, event)
		},
	})
	n.usage = usage
	return err
}

func (n *Notifier) reserveRefresh(in *sipforge.ReceiveContext) bool {
	id, valid := notifyEventField(in.Message(), wireEventCount(in.FrameBytes()))
	if !valid || !sameSubscriptionEvent(n.refreshIdentity, id) {
		return false
	}
	offer, valid := readNotifierOffer(in)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired || n.dialog == nil || n.refresh != nil || n.unsubscribing || n.timingOut || n.state == Terminated ||
		n.followup != nil && (!offer.present || offer.expires != 0) ||
		!n.accepted && n.state == Null {
		return false
	}
	refresh := &notifierRefresh{tx: in.Transaction(), offer: offer, prior: n.state,
		proposed: offer.bound(n.pkg.DefaultExpires), zero: offer.present && offer.expires == 0}
	if !valid {
		refresh.rejection = 400
	}
	n.refresh = refresh
	if n.refreshTx == nil {
		n.refreshTx = make(map[*sipforge.Transaction]bool)
	}
	n.refreshTx[refresh.tx] = true
	return true
}

func (n *Notifier) observeRefresh(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	n.mu.Lock()
	owned := n.refreshTx[tx]
	refresh := n.refresh
	if event.State == sipforge.TransactionDestroyed {
		delete(n.refreshTx, tx)
	}
	n.mu.Unlock()
	if !owned {
		return
	}
	if refresh != nil && refresh.tx == tx {
		switch {
		case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
			n.answerRefresh(event.Receive, tx, refresh)
		case event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed:
			n.finishRefresh(refresh, time.Time{}, sipforge.ErrTransactionState, 0, 0)
		}
	}
	n.mu.Lock()
	callback := n.options.OnTransaction
	if n.closed {
		callback = nil
	}
	n.mu.Unlock()
	if callback != nil {
		callback(n, tx, event)
	}
}

func (n *Notifier) answerRefresh(in *sipforge.ReceiveContext, tx *sipforge.Transaction, refresh *notifierRefresh) {
	n.mu.Lock()
	if n.retired || n.refresh != refresh {
		n.mu.Unlock()
		n.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	dialog := n.dialog.Retain()
	callback := n.options.OnRefresh
	selector := n.options.SelectNotifyMedia
	offer, rejection := refresh.offer, refresh.rejection
	n.mu.Unlock()
	defer dialog.Release()
	if rejection == 0 {
		offer.selectMedia(n.pkg, selector)
		if (!refresh.zero || n.refer) && offer.selected && len(offer.format.Type) == 0 {
			rejection = 406
		}
	}
	n.mu.Lock()
	if n.retired || n.refresh != refresh {
		n.mu.Unlock()
		n.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	refresh.offer, refresh.rejection = offer, rejection
	refresh.deciding = true
	n.mu.Unlock()
	response := SubscribeResponse{}
	if rejection != 0 {
		response.StatusCode = rejection
	} else if callback != nil {
		owned, err := in.Message().Clone()
		if err != nil {
			response.StatusCode = 500
		} else {
			state, reason := refresh.prior, ""
			if refresh.zero {
				state, reason = Terminated, "timeout"
			}
			response = callback(n, RefreshEvent{Dialog: n.key, Request: owned.ReadOnlyView(), Transaction: tx, Prior: refresh.prior, State: state,
				Reason: reason, RequestedExpires: refresh.offer.expires, HasExpires: refresh.offer.present, ProposedExpires: refresh.proposed})
		}
	}
	n.mu.Lock()
	refresh.deciding = false
	live := n.refresh == refresh && !n.retired
	n.mu.Unlock()
	if !live {
		n.service.sendNotifyResponse(in, tx, NotifyResponse{StatusCode: 481}, sip.Header{})
		return
	}
	n.sendRefreshResponse(in, tx, dialog, refresh, response)
}

func (n *Notifier) sendRefreshResponse(in *sipforge.ReceiveContext, tx *sipforge.Transaction, dialog *sipforge.Dialog, refresh *notifierRefresh, response SubscribeResponse) {
	code, grant, err := n.selectSubscribeResponse(refresh.offer, response, false)
	if n.refer && refresh.rejection != 0 {
		code, grant, err = refresh.rejection, 0, nil
	}
	if err != nil {
		code, grant, response = 500, 0, SubscribeResponse{}
	}
	out, err := prepareNotifierResponse(dialog, in, response, code, grant, n.options.MinimumExpires)
	if err != nil {
		code, grant = 500, 0
		if refresh.zero {
			code = 200
		}
		out, err = prepareNotifierResponse(dialog, in, SubscribeResponse{}, code, grant, n.options.MinimumExpires)
	}
	if err != nil {
		n.finishRefresh(refresh, time.Time{}, err, code, grant)
		retireUnansweredNotify(tx)
		return
	}
	n.mu.Lock()
	if n.retired || n.refresh != refresh {
		n.mu.Unlock()
		out.Release()
		retireUnansweredNotify(tx)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), n.service.endpoint.TransactionTimers().TD)
	refresh.cancel = cancel
	n.mu.Unlock()
	_, _, err = tx.SendResponseWithOptions(ctx, out, sipforge.ServerResponseOptions{
		OnComplete: func(at time.Time, err error) {
			n.finishRefresh(refresh, at, err, code, grant)
			if err != nil {
				retireUnansweredNotify(tx)
			}
		},
		ValidateResponse: func(message sipforge.MessageView) error {
			n.mu.Lock()
			live := n.refresh == refresh && !n.retired
			n.mu.Unlock()
			if !live {
				return sipforge.ErrDialogState
			}
			return verifyNotifierResponse(message, code, grant, n.options.MinimumExpires)
		},
	})
	if err != nil {
		out.Release()
		n.finishRefresh(refresh, time.Time{}, err, code, grant)
		retireUnansweredNotify(tx)
	}
}

func (n *Notifier) discardRefreshLocked(refresh *notifierRefresh) {
	if refresh == nil {
		return
	}
	if refresh.cancel != nil {
		refresh.cancel()
		refresh.cancel = nil
	}
	releaseStagedNotification(refresh.staged)
	refresh.staged = nil
	if n.refresh == refresh {
		n.refresh = nil
	}
}

func (n *Notifier) abandonRefreshLocked() {
	if n.refresh != nil {
		n.abandonedRefresh = n.refresh.tx.Retain()
		n.discardRefreshLocked(n.refresh)
	}
}

func releaseStagedNotification(plan *notifierNotification) {
	if plan != nil {
		plan.cancel()
		plan.draft.Release()
		plan.options.Transport.Release()
	}
}

func (n *Notifier) finishRefresh(refresh *notifierRefresh, at time.Time, err error, code int, grant uint32) {
	n.mu.Lock()
	if n.refresh != refresh || n.retired {
		n.mu.Unlock()
		return
	}
	if err != nil || code != 200 {
		n.discardRefreshLocked(refresh)
		var generation uint64
		var timeout bool
		if n.timeoutDue {
			generation, timeout = n.claimTimeoutLocked()
		}
		n.mu.Unlock()
		if timeout {
			n.runTimeout(generation)
		}
		return
	}
	plan := refresh.staged
	refresh.staged = nil
	n.discardRefreshLocked(refresh)
	n.unsubscribing = grant == 0
	n.refreshed = true
	if n.pending != nil && (grant == 0 || refresh.offer.selected || n.options.ManualRefreshConfirmation) {
		// Stop a deferred notification using the previous lease or format,
		// including when the application owns the next confirmation.
		n.pending.cancel()
	}
	n.offer, n.expires = refresh.offer, grant
	n.deadline = at.Add(time.Duration(grant) * time.Second)
	n.clearTimeoutLocked()
	if grant != 0 {
		n.armTimeoutLocked(n.deadline)
	}
	if n.retired || n.state == Terminated {
		releaseStagedNotification(plan)
		n.mu.Unlock()
		n.flushState()
		return
	}
	if plan == nil && (!n.options.ManualRefreshConfirmation || n.options.OnRefresh == nil) {
		plan, err = n.prepareConfirmationLocked(grant == 0)
		if err != nil {
			n.publishStateLocked(Terminated, "", nil, err)
			n.retireLocked()
		}
	}
	if plan != nil {
		plan.endOnFailure = grant == 0
		n.queueConfirmationLocked(plan)
	}
	n.mu.Unlock()
	n.sendQueuedConfirmation()
	n.flushState()
}

func (n *Notifier) prepareConfirmationLocked(terminal bool) (*notifierNotification, error) {
	options := NotifyOptions{}
	if terminal {
		options.State, options.Reason = Terminated, "timeout"
	}
	draft, value, err := n.prepareNotifyLocked(options)
	if err != nil {
		return nil, err
	}
	send := n.options.NotifySend
	send.Transport = n.autoTransport.Retain()
	ctx, cancel := context.WithCancel(context.Background())
	return &notifierNotification{draft: draft, value: value, ctx: ctx, cancel: cancel, options: send,
		requestedState: options.State, buildBody: n.refer || n.options.BuildNotifyBody != nil, endOnFailure: terminal}, nil
}

func (n *Notifier) queueConfirmationLocked(plan *notifierNotification) {
	releaseStagedNotification(n.followup)
	n.followup = plan
	if n.pending != nil {
		n.pending.cancel()
	}
}

func (n *Notifier) sendQueuedConfirmation() {
	n.mu.Lock()
	if n.followup == nil || n.pending != nil || n.retired || n.dialog == nil || n.state == Terminated {
		n.mu.Unlock()
		return
	}
	plan, dialog := n.followup, n.dialog.Retain()
	n.followup = nil
	n.reserveNotificationLocked(plan)
	n.mu.Unlock()
	n.sendStagedNotification(plan, dialog)
}

func (n *Notifier) sendStagedNotification(plan *notifierNotification, dialog *sipforge.Dialog) {
	defer dialog.Release()
	defer plan.options.Transport.Release()
	out := plan.draft
	plan.draft = nil
	message := out.Message()
	err := message.SetRequestURI(dialog.Info().Target)
	if err != nil {
		out.Release()
		n.rejectNotification(plan, err, true)
		return
	}
	if err := n.submitNotification(plan, out, dialog, true); err != nil {
		out.Release()
	}
}

func (s *Service) receiveInDialogSubscribe(in *sipforge.ReceiveContext) bool {
	key, err := in.DialogKey()
	if err != nil {
		return false
	}
	dialog := in.Dialog()
	if dialog == nil {
		dialog = s.endpoint.FindDialog(key)
	}
	field, valid := notifyEventField(in.Message(), wireEventCount(in.FrameBytes()))
	if dialog == nil {
		if valid {
			s.mu.RLock()
			pkg, known := s.packageLocked(string(field.Name))
			implicit := !s.closed && known && pkg.Notifier && pkg.ImplicitOnly
			s.mu.RUnlock()
			if implicit {
				return s.respondUnmatchedNotify(in, 403)
			}
		}
		return s.respondUnmatchedNotify(in, 481)
	}
	dialog.Release()
	if !valid {
		return s.respondUnmatchedNotify(in, 400)
	}
	s.mu.RLock()
	pkg, known := s.packageLocked(string(field.Name))
	existing := s.notifiers[makeNotifyIdentity(key, field)]
	closed := s.closed
	s.mu.RUnlock()
	switch {
	case closed:
		return false
	case !known || !pkg.Notifier:
		return s.respondUnmatchedNotify(in, 489)
	case existing != nil:
		existing.mu.Lock()
		ended := existing.retired || existing.state == Terminated || existing.unsubscribing
		existing.mu.Unlock()
		if ended {
			if pkg.ImplicitOnly {
				return s.respondUnmatchedNotify(in, 403)
			}
			return s.respondUnmatchedNotify(in, 481)
		}
		return s.respondUnmatchedNotify(in, 500)
	case pkg.ImplicitOnly || s.options.RefuseLegacySharing:
		return s.respondUnmatchedNotify(in, 403)
	}
	if app := s.options.OnSubscribe; app != nil && app(s, in) {
		return true
	}
	return s.respondUnmatchedNotify(in, 481)
}
