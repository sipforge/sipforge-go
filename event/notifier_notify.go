package event

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// NotifyOptions selects the state and package content of an editable NOTIFY.
// Null uses the current notification state, or Pending before the first send.
// Unknown requires the extension token in StateName.
type NotifyOptions struct {
	State     State
	StateName string
	Reason    string
	Headers   []sip.Header
	Body      *sip.Body
}

// NotifyContent describes a notification being prepared by BuildNotifyBody.
// Format is the selected representation, or zero if none was selected.
// Local is the dialog's local party header. State is the effective state;
// RequestedState is the preparation option, which may be Null for current.
type NotifyContent struct {
	Format                sip.MediaType
	Local                 sip.Header
	State, RequestedState State
}

type notifierNotification struct {
	value          sip.SubscriptionStateValue
	draft          *sipforge.SendContext
	options        NotifySendOptions
	ctx            context.Context
	cancel         context.CancelFunc
	deadline       time.Time
	requestedState State
	buildBody      bool
	endOnFailure   bool
	writtenBody    *sip.Body // Protected by Notifier.mu until delivered.
}

// PrepareNotify creates an owned NOTIFY draft without applying its state.
// The caller may edit package content, then submit it or release it unsent.
func (n *Notifier) PrepareNotify(options NotifyOptions) (*sipforge.SendContext, error) {
	if n == nil {
		return nil, sipforge.ErrDialogState
	}
	n.mu.Lock()
	offer := n.offer
	if refresh := n.preparingRefreshLocked(); refresh != nil {
		offer = refresh.offer
	}
	out, value, err := n.prepareNotifyLocked(options)
	n.mu.Unlock()
	if err != nil {
		return nil, err
	}
	state := notificationPhase(value)
	checkOffer := n.refer || !n.options.ApplicationNotifyMedia || options.Body == nil && state == Terminated
	if err := n.setNotifyBody(out.Message(), options.Body, offer, state, options.State, checkOffer); err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

func (n *Notifier) preparingRefreshLocked() *notifierRefresh {
	if refresh := n.refresh; refresh != nil && refresh.rejection == 0 && (n.options.SelectNotifyMedia == nil || refresh.offer.selected) {
		return refresh
	}
	return nil
}

func (n *Notifier) terminalNotificationOnlyLocked() bool {
	return n.unsubscribing || n.timingOut || n.accepted && n.expires == 0 ||
		n.initial != nil && n.initialOffer.present && n.initialOffer.expires == 0
}

func (n *Notifier) prepareNotifyLocked(options NotifyOptions) (*sipforge.SendContext, sip.SubscriptionStateValue, error) {
	if n.dialog == nil || n.retired || n.state == Terminated {
		return nil, sip.SubscriptionStateValue{}, sipforge.ErrDialogState
	}
	if n.terminalNotificationOnlyLocked() && (n.unsubscribing || options.State != Terminated || options.Reason == "") {
		options.State, options.Reason = Terminated, "timeout"
	}
	interval := n.remainingLocked()
	if refresh := n.preparingRefreshLocked(); refresh != nil {
		interval = refresh.proposed
		if refresh.zero {
			options.State, options.Reason = Terminated, "timeout"
		}
	}
	value, err := n.prepareNotificationStateLocked(options, interval)
	if err != nil {
		return nil, value, err
	}
	method, _ := sip.BorrowMethod([]byte("NOTIFY"))
	out, err := n.dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err != nil {
		return nil, value, err
	}
	message := out.Message()
	header, err := sip.NewSubscriptionStateHeader(value)
	if err == nil {
		err = message.AppendHeader(n.identity)
	}
	if err == nil {
		err = message.AppendHeader(header)
	}
	for _, row := range options.Headers {
		if err != nil {
			break
		}
		if reservedNotifyField(row) {
			err = sipforge.ErrInvalidTransaction
			break
		}
		err = message.AppendHeader(row)
	}
	if err != nil {
		out.Release()
		return nil, value, err
	}
	return out, value, nil
}

func (n *Notifier) setNotifyBody(message *sip.Message, body *sip.Body, offer notifierOffer, state, requested State, checkOffer bool) error {
	if body == nil && n.options.BuildNotifyBody != nil {
		_, local, _ := message.FindHeaderByType(sip.HeaderFrom, 0)
		var err error
		body, err = n.options.BuildNotifyBody(NotifyContent{Format: cloneNotifierMedia(offer.format), Local: local.Clone(), State: state, RequestedState: requested})
		if err != nil {
			return err
		}
	} else if body == nil && n.refer {
		n.mu.Lock()
		body = n.lastReferReport
		n.mu.Unlock()
		if body == nil {
			var err error
			body, err = sip.NewBody(sip.MediaType{Type: []byte("message"), Subtype: []byte("sipfrag")}, []byte("SIP/2.0 100 Trying\r\n"))
			if err != nil {
				return err
			}
		}
	}
	if body == nil {
		if n.refer {
			return fmt.Errorf("%w: refer NOTIFY requires a SIP fragment", sipforge.ErrInvalidTransaction)
		}
		return nil
	}
	if checkOffer && !n.permitsNotifyBody(offer, body) {
		if n.options.ApplicationNotifyMedia && !n.refer {
			// Automatic confirmations and inherited terminal drafts can
			// confirm the state without sending ineligible content.
			return nil
		}
		return fmt.Errorf("%w: unacceptable NOTIFY content", sipforge.ErrInvalidTransaction)
	}
	return message.SetBody(body)
}

func reservedNotifyField(row sip.Header) bool {
	switch strings.ToLower(string(row.WireName())) {
	case "accept", "allow-events", "u":
		return false
	default:
		return reservedSubscribeField(row)
	}
}

func (n *Notifier) remainingLocked() uint32 {
	if n.deadline.IsZero() {
		return n.expires
	}
	return uint32(max(0, time.Until(n.deadline)) / time.Second)
}

func (n *Notifier) prepareNotificationStateLocked(options NotifyOptions, interval uint32) (sip.SubscriptionStateValue, error) {
	if options.State == Null {
		options.State = n.state
		if options.State == Null {
			options.State = Pending
		}
		if options.State == Unknown {
			options.StateName = n.stateName
		}
	}
	value := sip.SubscriptionStateValue{}
	switch options.State {
	case Pending, Active:
		value.State = []byte(strings.ToLower(options.State.String()))
		value.HasExpires, value.Expires = true, interval
	case Terminated:
		value.State = []byte("terminated")
		if options.Reason != "" {
			value.Reason = []byte(options.Reason)
		}
	case Unknown:
		if options.StateName == "" {
			return value, sipforge.ErrInvalidTransaction
		}
		value.State = []byte(options.StateName)
	default:
		return value, sipforge.ErrInvalidTransaction
	}
	return value, nil
}

func notifierDraftState(message sipforge.MessageView) (sip.SubscriptionStateValue, bool) {
	var value sip.SubscriptionStateValue
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !strings.EqualFold(string(row.WireName()), "Subscription-State") {
			continue
		}
		state, ok := row.SubscriptionState()
		if !ok || value.State != nil {
			return sip.SubscriptionStateValue{}, false
		}
		value = state
	}
	if value.State == nil {
		return value, false
	}
	switch strings.ToLower(string(value.State)) {
	case "terminated":
		return value, !value.HasExpires
	case "active", "pending":
		return value, value.HasExpires
	default:
		return value, true
	}
}

func notificationPhase(value sip.SubscriptionStateValue) State {
	switch strings.ToLower(string(value.State)) {
	case "active":
		return Active
	case "pending":
		return Pending
	case "terminated":
		return Terminated
	default:
		return Unknown
	}
}

// SendNotify submits a prepared notification and transfers one reference on
// acceptance. Synchronous failure leaves out with the caller. A request
// staged from OnRefresh waits for the successful SUBSCRIBE response. A
// coalesced refer report consumes out without sending it or calling hooks.
func (n *Notifier) SendNotify(ctx context.Context, out *sipforge.SendContext, options NotifySendOptions) error {
	if n == nil || ctx == nil || out.Message() == nil || string(out.Message().Method().Token()) != "NOTIFY" {
		return sipforge.ErrInvalidTransaction
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	dialog := out.Dialog()
	if dialog == nil {
		return sipforge.ErrInvalidDialog
	}
	defer dialog.Release()
	if dialog.Info().Key != n.key || dialog.Endpoint() != n.service.endpoint {
		return sipforge.ErrInvalidDialog
	}
	msg := out.Message()
	id, found := notifyEventField(msg, -1)
	value, valid := notifierDraftState(msg)
	if !found || !valid || !sameSubscriptionEvent(n.identity, id) {
		return sipforge.ErrInvalidTransaction
	}
	phase, body := notificationPhase(value), msg.Body()
	var status int
	if n.refer {
		status = referBodyStatus(body)
		if !validReferNotificationState(status, value) || options.Client.MaxRetransmissions < 0 {
			return sipforge.ErrInvalidTransaction
		}
		if options.Peer != (netip.AddrPort{}) && (!options.Peer.IsValid() || options.Peer.Port() == 0 ||
			options.Peer.Addr().IsUnspecified() || options.Peer.Addr().IsMulticast() || options.Transport == nil) {
			return sipforge.ErrUnsuitableTransport
		}
		if options.Transport != nil && options.Transport.Info().Type == sipforge.TransportUnspecified {
			return sipforge.ErrUnsuitableTransport
		}
		if n.validateFragment != nil {
			if err := n.validateFragment(body); err != nil {
				return err
			}
		}
	}
	ctx, cancel := subscriptionSendContext(ctx)
	owned := true
	defer func() {
		if owned {
			cancel()
		}
	}()
	n.mu.Lock()
	terminal := phase == Terminated
	timeoutFinal := n.timingOut && n.refresh == nil && terminal
	busy := (n.pending != nil || n.followup != nil) && n.refresh == nil && !timeoutFinal
	if n.dialog == nil || n.retired || n.state == Terminated ||
		busy && n.progressInterval == 0 ||
		n.terminalNotificationOnlyLocked() && !terminal ||
		n.initial != nil && (n.initialOffer.tooShort(n.options.MinimumExpires, true) ||
			n.answering && n.initialCode != 200) {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	offer := n.offer
	refresh := n.refresh
	if refresh != nil {
		offer = refresh.offer
	}
	if !n.permitsNotifyBody(offer, body) {
		n.mu.Unlock()
		return fmt.Errorf("%w: unacceptable NOTIFY content", sipforge.ErrInvalidTransaction)
	}
	if n.progressInterval > 0 && refresh == nil && (phase == Active || phase == Pending) && status < 200 &&
		!n.lastReferAt.IsZero() && time.Since(n.lastReferAt) < n.progressInterval {
		err := context.Cause(ctx)
		n.mu.Unlock()
		if err == nil {
			out.Release()
		}
		return err
	}
	if busy {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	plan := &notifierNotification{value: value, ctx: ctx, cancel: cancel, options: options}
	if timeoutFinal {
		err := retainNotificationDraft(plan, out)
		if err == nil {
			owned = false
			n.unsubscribing = true
			n.queueConfirmationLocked(plan)
		}
		n.mu.Unlock()
		if err == nil {
			n.sendQueuedConfirmation()
		}
		return err
	}
	if refresh != nil {
		err := n.stageNotificationLocked(refresh, plan, out)
		owned = err != nil
		n.mu.Unlock()
		return err
	}
	n.reserveNotificationLocked(plan)
	owned = false
	n.mu.Unlock()
	return n.submitNotification(plan, out, dialog, false)
}

func (n *Notifier) stageNotificationLocked(refresh *notifierRefresh, plan *notifierNotification, out *sipforge.SendContext) error {
	if refresh.rejection != 0 || !refresh.deciding || refresh.staged != nil ||
		refresh.zero && notificationPhase(plan.value) != Terminated {
		return sipforge.ErrDialogState
	}
	if err := retainNotificationDraft(plan, out); err != nil {
		return err
	}
	refresh.staged = plan
	return nil
}

func retainNotificationDraft(plan *notifierNotification, out *sipforge.SendContext) error {
	if plan.options.Client.MaxRetransmissions < 0 || plan.options.Peer.IsValid() && plan.options.Transport == nil {
		return sipforge.ErrInvalidTransaction
	}
	preferred := plan.options.Transport.Retain()
	if plan.options.Transport != nil && preferred == nil {
		return sipforge.ErrUnsuitableTransport
	}
	plan.options.Transport = preferred
	plan.draft = out.Retain()
	out.Release()
	return nil
}

func (n *Notifier) reserveNotificationLocked(plan *notifierNotification) {
	n.pending = plan
}

func (n *Notifier) submitNotification(plan *notifierNotification, out *sipforge.SendContext, dialog *sipforge.Dialog, staged bool) error {
	return submitNotifierRequest(plan.ctx, out, dialog, plan.options,
		func(message *sip.Message) error { return n.prepareNotificationWire(plan, message) },
		func(message sipforge.MessageView) error {
			n.mu.Lock()
			validLease := !plan.value.HasExpires || (n.deadline.IsZero() || time.Now().Before(n.deadline)) &&
				(plan.deadline.Equal(n.deadline) || plan.deadline.IsZero() && plan.value.Expires <= n.expires)
			live := n.pending == plan && !n.retired && n.state != Terminated &&
				(!n.terminalNotificationOnlyLocked() || notificationPhase(plan.value) == Terminated) && validLease
			offer := n.offer
			n.mu.Unlock()
			if !live {
				return sipforge.ErrDialogState
			}
			return n.verifyNotification(plan, offer, message)
		},
		func() { n.notificationWritten(plan) },
		func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			n.observeNotification(plan, tx, event)
		},
		func(err error, accepted bool) { n.rejectNotification(plan, err, accepted || staged) })
}

func (n *Notifier) prepareNotificationWire(plan *notifierNotification, message *sip.Message) error {
	n.mu.Lock()
	if n.pending != plan || n.retired || n.state == Terminated {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	if n.unsubscribing {
		plan.value = sip.SubscriptionStateValue{State: []byte("terminated"), Reason: []byte("timeout")}
	}
	deadline, expires := n.deadline, n.expires
	if plan.buildBody {
		offer, state := n.offer, notificationPhase(plan.value)
		n.mu.Unlock()
		if err := n.setNotifyBody(message, nil, offer, state, plan.requestedState, true); err != nil {
			return err
		}
		n.mu.Lock()
	}
	leaseChanged := !deadline.Equal(n.deadline) && (!deadline.IsZero() || expires != n.expires)
	if n.pending != plan || n.retired || n.state == Terminated || leaseChanged ||
		n.terminalNotificationOnlyLocked() && notificationPhase(plan.value) != Terminated {
		n.mu.Unlock()
		return sipforge.ErrDialogState
	}
	if plan.value.HasExpires {
		plan.deadline = n.deadline
		plan.value.Expires = n.remainingLocked()
	}
	n.mu.Unlock()
	return replaceNotificationState(message, plan.value)
}

func replaceNotificationState(message *sip.Message, value sip.SubscriptionStateValue) error {
	header, err := sip.NewSubscriptionStateHeader(value)
	if err != nil {
		return err
	}
	index, _, _ := message.FindHeaderByType(sip.HeaderSubscriptionState, 0)
	return message.ReplaceHeader(index, header)
}

func (n *Notifier) verifyNotification(plan *notifierNotification, offer notifierOffer, message sipforge.MessageView) error {
	id, found := notifyEventField(message, -1)
	value, valid := notifierDraftState(message)
	if !found || !valid || !sameSubscriptionEvent(n.identity, id) ||
		!hasNotifierGRUUContact(message) ||
		string(value.State) != string(plan.value.State) || string(value.Reason) != string(plan.value.Reason) ||
		value.HasExpires != plan.value.HasExpires || value.Expires != plan.value.Expires {
		return sipforge.ErrInvalidTransaction
	}
	draft, ok := message.(*sip.Message)
	if !ok {
		return sipforge.ErrInvalidTransaction
	}
	body := draft.Body()
	if n.refer {
		status := eligibleReferBodyStatus(offer, n.pkg, body)
		if !validReferNotificationState(status, value) {
			return sipforge.ErrInvalidTransaction
		}
	} else if !n.permitsNotifyBody(offer, body) {
		return sipforge.ErrInvalidTransaction
	}
	if n.validateFragment != nil {
		if err := n.validateFragment(body); err != nil {
			return err
		}
	}
	if n.refer || plan.options.OnWritten != nil {
		snapshot, err := body.Clone()
		if err != nil {
			return err
		}
		n.mu.Lock()
		plan.writtenBody = snapshot
		n.mu.Unlock()
	}
	return nil
}

func validReferNotificationState(status int, value sip.SubscriptionStateValue) bool {
	phase := notificationPhase(value)
	return status != 0 && ((phase != Active && phase != Pending) || status < 200) &&
		(phase != Terminated || !bytes.EqualFold(value.Reason, []byte("noresource")) || status >= 200)
}

func (n *Notifier) notificationWritten(plan *notifierNotification) {
	at := time.Now()
	plan.cancel()
	n.mu.Lock()
	writtenBody := plan.writtenBody
	plan.writtenBody = nil
	active := n.pending == plan && !n.retired && n.state != Terminated
	if active {
		if n.refer {
			n.lastReferReport, n.lastReferAt = writtenBody, at
		}
		n.pending = nil
		phase := notificationPhase(plan.value)
		n.stateName = string(plan.value.State)
		n.publishStateLocked(phase, string(plan.value.Reason), nil, nil)
		if phase == Terminated {
			n.endNotificationLocked()
		}
	}
	n.mu.Unlock()
	if plan.options.OnWritten != nil {
		if active && n.refer {
			writtenBody, _ = writtenBody.Clone()
		}
		plan.options.OnWritten(writtenBody)
	}
	if active {
		n.flushState()
		n.sendQueuedConfirmation()
	}
}

func (n *Notifier) rejectNotification(plan *notifierNotification, err error, accepted bool) {
	n.mu.Lock()
	n.failPendingNotificationLocked(plan, err)
	plan.cancel()
	callback := n.options.OnTransaction
	notify := accepted && !n.closed
	n.mu.Unlock()
	if notify && callback != nil {
		callback(n, nil, sipforge.TransactionEvent{Kind: sipforge.TransactionTransportFailure, State: sipforge.TransactionTerminated, Err: err})
	}
	n.flushState()
	n.sendQueuedConfirmation()
}

func (n *Notifier) failPendingNotificationLocked(plan *notifierNotification, err error) {
	if n.pending != plan {
		return
	}
	n.pending = nil
	if err == nil || n.followup != nil || n.retired {
		return
	}
	if plan.endOnFailure {
		n.publishStateLocked(Terminated, "timeout", nil, err)
		n.endNotificationLocked()
	} else if n.timingOut {
		n.unsubscribing = false
	}
}

func (n *Notifier) observeNotification(plan *notifierNotification, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	n.mu.Lock()
	if event.Kind == sipforge.TransactionTransportFailure {
		n.failPendingNotificationLocked(plan, event.Err)
	}
	if event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed {
		n.failPendingNotificationLocked(plan, event.Err)
		plan.cancel()
	}
	if !n.retired && n.state != Terminated && (event.Kind == sipforge.TransactionReceive && event.Err == nil &&
		event.State == sipforge.TransactionCompleted && terminatingSubscribeStatus(event.StatusCode) ||
		errors.Is(event.Err, sipforge.ErrTransactionTimeout)) {
		var response sipforge.MessageView
		if event.Receive != nil {
			response, _ = event.Receive.Message().Clone()
		}
		reason := ""
		if errors.Is(event.Err, sipforge.ErrTransactionTimeout) {
			reason = "timeout"
		}
		n.publishStateLocked(Terminated, reason, response, event.Err)
		n.endNotificationLocked()
	}
	callback := n.options.OnTransaction
	if n.closed {
		callback = nil
	}
	n.mu.Unlock()
	if callback != nil {
		callback(n, tx, event)
	}
	n.flushState()
	n.sendQueuedConfirmation()
}
