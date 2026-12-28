package invite

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"sync"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
	"github.com/sipforge/sipforge-go/sip"
)

// The session mutex protects one outgoing UPDATE slot. The ordinary client
// transaction owns its event handler and any post-final wire retention.
type clientUpdate struct {
	key         sipforge.DialogKey
	offer       *sdp.SessionDescription
	contact     sip.Header
	cancel      context.CancelFunc
	retryOn491  bool
	dispatching bool
	tx          sipforge.TransactionKey
	timer       timerFields
	refresh     *sessionTimerRefresh
	recording   recordingUpdateSend
}

type updateRetry struct {
	key       sipforge.DialogKey
	offer     *sdp.SessionDescription
	contact   sip.Header
	cancel    func()
	recording recordingUpdateSend
}

// PrepareUpdate creates an owned UPDATE on the current live dialog. A nil
// offer prepares a bodyless request. The caller can edit Contact before
// submission. Preparation opens neither an offer nor a transaction.
func (s *Session) PrepareUpdate(offer *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.update.outgoing != nil || !r.canStartUpdateLocked(offer != nil) {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	dialog := r.dialog.Retain()
	r.mu.Unlock()
	defer dialog.Release()
	return r.prepareClientUpdate(dialog, offer)
}

func (r *sessionRecord) prepareClientUpdate(dialog *sipforge.Dialog, offer *sdp.SessionDescription) (*sipforge.SendContext, error) {
	method, _ := sip.BorrowMethod([]byte("UPDATE"))
	out, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err != nil {
		return out, err
	}
	r.mu.Lock()
	timer := r.timerRequestLocked(false)
	r.mu.Unlock()
	if err := r.writeClientTimerFields(out.Message(), timer); err != nil {
		out.Release()
		return nil, err
	}
	if offer == nil {
		return out, nil
	}
	if err := setReinviteBody(out, offer); err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

// SendUpdate submits a prepared UPDATE. An accepted send transfers one
// reference, including while route selection is pending. An immediate
// rejection preserves out. The caller's context bounds route selection and
// the initial write. Serialize access to out through this call.
func (s *Session) SendUpdate(ctx context.Context, out *sipforge.SendContext, options UpdateOptions) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	return r.sendClientUpdate(ctx, out, options, nil, nil)
}

func (r *sessionRecord) sendTimerUpdate(ctx context.Context, out *sipforge.SendContext, refresh *sessionTimerRefresh) error {
	return r.sendClientUpdate(ctx, out, UpdateOptions{}, nil, refresh)
}

func (r *sessionRecord) sendClientUpdate(ctx context.Context, out *sipforge.SendContext, options UpdateOptions, retry *updateRetry, refresh *sessionTimerRefresh) error {
	message := out.Message()
	if ctx == nil || message == nil || !message.IsRequest() || !isUpdate(message.Method()) {
		return sipforge.ErrInvalidTransaction
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	offer, err := InspectDescription(message)
	if err != nil {
		return err
	}
	recording, err := r.captureRecordingUpdateSend(ctx, message, offer, options.RetryOn491)
	if err != nil {
		return err
	}
	_, contact, _ := message.FindHeaderByName([]byte("Contact"), []byte("m"), 0)
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	if !r.retain() {
		cancel()
		return sipforge.ErrDialogState
	}
	r.mu.Lock()
	if r.update.outgoing != nil || !r.canStartUpdateLocked(offer != nil) || retry != nil && r.update.retry != retry ||
		refresh != nil && !r.timerRefreshActiveLocked(refresh) {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrDialogState
	}
	key := r.dialog.Info().Key
	preparedBy := out.Dialog()
	matches := preparedBy != nil && preparedBy.Endpoint() == r.service.endpoint && preparedBy.Info().Key == key
	preparedBy.Release()
	if !matches {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrInvalidDialog
	}
	carried, err := r.carryTrickledBodyLocked(key, out, offer, true)
	if err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	offer = carried
	if err := validateRecordingUpdateOffer(r.options.RecordingRole, r.localActive, offer); err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	if err := validateUpdateOfferVersion(r.localActive, offer); err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	timer := r.timerRequestLocked(false)
	if err := r.writeClientTimerFields(message, timer); err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	dialog := r.dialog.Retain()
	r.cancelUpdateRetryLocked()
	r.cancelReinviteRetryLocked()
	u := &clientUpdate{key: key, offer: offer, contact: contact.Clone(), cancel: cancel, retryOn491: options.RetryOn491, timer: timer, refresh: refresh, recording: recording}
	r.update.outgoing = u
	flow, tls := r.clientUpdateRouteLocked()
	held := out.Retain()
	r.mu.Unlock()

	send := &clientUpdateSend{r: r, update: u, original: out, reportRejection: retry != nil}
	if err := r.locateModificationRequest(ctx, held, flow, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer flow.Release()
		if err == nil {
			err = send.dispatch(ctx, held, dialog, transport, peer)
		}
		if err != nil {
			held.Release()
			send.reject(err)
		}
	}); err != nil {
		held.Release()
		dialog.Release()
		flow.Release()
		send.reject(err)
	}
	return send.result()
}

func (r *sessionRecord) clientUpdateRouteLocked() (*sipforge.Transport, *sipforge.TLSClientPolicy) {
	if r.end.flow != nil {
		return r.end.flow.Retain(), r.end.tls
	}
	if attempt := r.client.attempt; attempt != nil {
		return attempt.transport.Retain(), attempt.tls
	}
	return r.server.transport.Retain(), nil
}

// An inline transaction owner may run before SendRequest returns. The first
// admission report consumes the public reference before exposing that event.
type clientUpdateSend struct {
	r      *sessionRecord
	update *clientUpdate

	mu              sync.Mutex
	original        *sipforge.SendContext
	err             error
	reportRejection bool
}

func (op *clientUpdateSend) dispatch(ctx context.Context, out *sipforge.SendContext, dialog *sipforge.Dialog, transport *sipforge.Transport, peer netip.AddrPort) error {
	r, u := op.r, op.update
	r.mu.Lock()
	active := r.update.outgoing == u && r.dialog.Info().Key == u.key && r.canStartUpdateLocked(false) &&
		(u.refresh == nil || r.timerRefreshActiveLocked(u.refresh))
	var err error
	if active {
		u.offer, err = r.carryTrickledBodyLocked(u.key, out, u.offer, true)
		u.dispatching = err == nil
	}
	r.mu.Unlock()
	if !active {
		return sipforge.ErrDialogState
	}
	if err != nil {
		return err
	}
	tx, err := dialog.SendRequest(ctx, out, sipforge.DialogSendOptions{Transport: transport, Peer: peer},
		func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			// Ownership transfers before the native event is handled.
			_ = op.result()
			r.clientUpdateEvent(u, tx, event)
		})
	tx.Release()
	return err
}

func (op *clientUpdateSend) result() error {
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.err == nil && op.original != nil {
		op.original.Release()
		op.original = nil
	}
	return op.err
}

func (op *clientUpdateSend) reject(err error) {
	op.mu.Lock()
	op.err = err
	report := op.original == nil || op.reportRejection
	op.original = nil
	op.mu.Unlock()
	r, u := op.r, op.update
	u.cancel()
	r.mu.Lock()
	current := r.update.outgoing == u
	r.clearClientUpdateLocked(u)
	if current {
		r.recordTimerRefreshErrorLocked(u.refresh, err)
	}
	if current && report && u.offer != nil {
		r.notifyExchangeLocked(ExchangeResult{Local: u.offer, Err: err})
	}
	r.mu.Unlock()
	if report {
		r.flushNotifications()
	}
	if current && u.offer != nil {
		r.resumeServerReinviteAfterUpdate()
	}
	r.release(false)
}

func (r *sessionRecord) clientUpdateSubmittingLocked(key sipforge.DialogKey) *clientUpdate {
	u := r.update.outgoing
	if u == nil || u.key != key {
		u = r.update.previousOutgoing
	}
	if u != nil && u.key == key && u.dispatching {
		return u
	}
	return nil
}

func (r *sessionRecord) clientUpdateEvent(u *clientUpdate, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	info := tx.Info()
	switch event.State {
	case sipforge.TransactionCalling:
		if event.Kind == sipforge.TransactionTransmit {
			r.mu.Lock()
			u.tx, u.dispatching = info.Key, false
			r.mu.Unlock()
		}
	case sipforge.TransactionDestroyed:
		defer r.release(false)
	}

	canSettle := event.State == sipforge.TransactionTerminated ||
		event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionCompleted && event.Receive != nil
	if !canSettle {
		r.reportTransaction(tx, event)
		return
	}
	cause := Cause{Code: event.StatusCode, Err: event.Err, Received: event.Receive != nil}
	if in := event.Receive; in != nil {
		if message, ok := in.Message().(interface{ ReasonPhrase() []byte }); ok {
			cause.Reason = string(message.ReasonPhrase())
		}
	}
	terminal := cause.Received && (cause.Code == 408 || cause.Code == 481) ||
		event.Kind == sipforge.TransactionProtocolTimer && errors.Is(event.Err, sipforge.ErrTransactionTimeout)
	if terminal && !cause.Received {
		cause.Code = 408
		cause.Reason = sip.DefaultReasonPhrase(408)
	}
	var answer *sdp.SessionDescription
	mediaErr := cause.Err
	if u.offer != nil && cause.Received && cause.Code >= 200 && cause.Code < 300 {
		answer, mediaErr = InspectDescription(event.Receive.Message())
		if mediaErr == nil && answer == nil {
			mediaErr = fmt.Errorf("%w: UPDATE success did not carry an answer", ErrInvalidDescription)
		}
		if mediaErr == nil {
			mediaErr = validateInitialAnswer(u.offer, answer, r.options.RecordingRole.Peer())
		}
	}
	if role := r.options.RecordingRole; role.Valid() && cause.Received && cause.Code >= 200 && cause.Code < 300 {
		if err := siprec.CheckContact(event.Receive.Message(), role.Peer(), false); err != nil {
			mediaErr = errors.Join(mediaErr, err)
			event.Err = errors.Join(event.Err, err)
		}
	}
	if u.offer != nil && answer == nil && mediaErr == nil {
		if cause.Code != 0 {
			mediaErr = fmt.Errorf("UPDATE ended with SIP %d", cause.Code)
		} else {
			mediaErr = sipforge.ErrTransactionState
		}
	}

	r.mu.Lock()
	current := r.update.outgoing == u
	active := u.tx == info.Key && (current || r.update.previousOutgoing == u)
	var correction *sessionTimerRefresh
	if active && !terminal {
		r.clearClientUpdateLocked(u)
		if current && r.updateCurrentDialogLocked(u.key) {
			if cause.Received && event.Err == nil {
				if cause.Code >= 200 && cause.Code < 300 {
					event.Err = r.clientTimerSuccessLocked(u.key, u.timer, event.Receive.Message(), event.Receive.ReceivedAt(), false)
				} else if cause.Code == 422 {
					minimum := r.learnClientTimerFeedbackLocked(u.key, u.timer, event.Receive.Message())
					if u.refresh != nil && !u.refresh.retried && minimum > u.timer.interval && r.timerRefreshActiveLocked(u.refresh) {
						next := *u.refresh
						next.retried = true
						correction = &next
					}
				}
			}
			retrying := cause.Received && cause.Code == 491 && u.retryOn491
			if retrying {
				retrying = r.scheduleUpdateRetryLocked(u)
			}
			if u.offer != nil && !retrying {
				if mediaErr == nil {
					r.setActiveDescriptionsLocked(u.offer, answer)
				}
				r.notifyExchangeLocked(ExchangeResult{Local: u.offer, Remote: answer, Err: mediaErr})
			}
		}
	}
	r.mu.Unlock()

	r.reportTransaction(tx, event)
	if active {
		u.cancel()
		if terminal {
			r.failUpdateDialog(u.key, cause, snapshotSessionResponse(event.Receive))
			r.mu.Lock()
			r.clearClientUpdateLocked(u)
			r.mu.Unlock()
		}
	}
	r.flushNotifications()
	if active && current && !terminal && u.offer != nil {
		r.resumeServerReinviteAfterUpdate()
	}
	if correction != nil {
		r.sendScheduledTimerRefresh(correction)
	}
}

func (r *sessionRecord) updateCurrentDialogLocked(key sipforge.DialogKey) bool {
	info := r.dialog.Info()
	if info.Key != key {
		return false
	}
	if r.state == Connecting {
		return info.State == sipforge.DialogConfirmed && !r.end.participationEnded &&
			!r.end.automatic && r.end.pendingPeer == nil
	}
	return r.canContinueUpdateLocked()
}

func (r *sessionRecord) discardClientUpdates() {
	r.mu.Lock()
	current, previous := r.detachClientUpdatesLocked()
	r.mu.Unlock()
	cancelClientUpdates(current, previous)
}

func (r *sessionRecord) detachClientUpdatesLocked() (current, previous *clientUpdate) {
	r.cancelUpdateRetryLocked()
	current, previous = r.update.outgoing, r.update.previousOutgoing
	r.update.outgoing, r.update.previousOutgoing = nil, nil
	return current, previous
}

func cancelClientUpdates(current, previous *clientUpdate) {
	if current != nil {
		current.cancel()
	}
	if previous != nil {
		previous.cancel()
	}
}

func (r *sessionRecord) supersedeClientUpdateLocked(previousKey sipforge.DialogKey) context.CancelFunc {
	u := r.update.outgoing
	if u == nil || u.key != previousKey {
		return nil
	}
	r.update.outgoing = nil
	if !u.dispatching && u.tx == (sipforge.TransactionKey{}) {
		return u.cancel
	}
	// Only the primary initial success can replace the selected early dialog.
	// Its previous transaction still owns its wire guards and terminal result.
	r.update.previousOutgoing = u
	return nil
}

func (r *sessionRecord) clearClientUpdateLocked(u *clientUpdate) {
	if r.update.outgoing == u {
		r.update.outgoing = nil
	}
	if r.update.previousOutgoing == u {
		r.update.previousOutgoing = nil
	}
}

func (r *sessionRecord) scheduleUpdateRetryLocked(u *clientUpdate) bool {
	if !r.canStartUpdateLocked(u.offer != nil) || r.dialog.Info().Key != u.key {
		return false
	}
	minimum, steps := 0, 201
	if r.role == sipforge.TransactionClient {
		minimum, steps = 210, 191
	}
	delay := time.Duration(minimum+rand.IntN(steps)) * 10 * time.Millisecond
	retry := &updateRetry{key: u.key, offer: u.offer, contact: u.contact, recording: u.recording}
	cancel, err := r.dialog.After(delay, func() { r.runUpdateRetry(retry) })
	if err != nil {
		return false
	}
	r.cancelUpdateRetryLocked()
	retry.cancel, r.update.retry = cancel, retry
	return true
}

func (r *sessionRecord) cancelUpdateRetryLocked() {
	if retry := r.update.retry; retry != nil {
		r.update.retry = nil
		retry.cancel()
	}
}

func (r *sessionRecord) runUpdateRetry(retry *updateRetry) {
	r.mu.Lock()
	if r.update.retry != retry {
		r.mu.Unlock()
		return
	}
	if r.update.outgoing != nil || !r.canStartUpdateLocked(retry.offer != nil) || r.dialog.Info().Key != retry.key {
		r.cancelUpdateRetryLocked()
		r.mu.Unlock()
		return
	}
	dialog := r.dialog.Retain()
	r.mu.Unlock()
	defer dialog.Release()
	out, err := r.prepareClientUpdate(dialog, retry.offer)
	if err == nil && retry.contact.Type() != sip.HeaderInvalid {
		message := out.Message()
		if index, _, present := message.FindHeaderByName([]byte("Contact"), []byte("m"), 0); present {
			err = message.ReplaceHeader(index, retry.contact)
		} else {
			err = message.AppendHeader(retry.contact)
		}
	}
	if err == nil {
		err = retry.recording.restore(out.Message())
	}
	if err == nil {
		err = r.sendClientUpdate(retry.recording.retryContext(), out, UpdateOptions{}, retry, nil)
	}
	if err == nil {
		return
	}
	out.Release()
	r.mu.Lock()
	if r.update.retry == retry {
		r.cancelUpdateRetryLocked()
		if retry.offer != nil && r.updateCurrentDialogLocked(retry.key) {
			r.notifyExchangeLocked(ExchangeResult{Local: retry.offer, Err: err})
		}
	}
	r.mu.Unlock()
	r.flushNotifications()
}
