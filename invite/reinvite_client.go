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
	"github.com/sipforge/sipforge-go/sip"
)

// The session mutex protects each exchange, including one detached after ACK.
// Its INVITE transaction owns the completion callback and Timer M replay.
type reinviteClientState struct {
	contact       sip.Header
	flow          *sipforge.Transport
	tls           *sipforge.TLSClientPolicy
	retryOn491    bool
	cancel        *reinviteCancellation
	sendCancel    context.CancelFunc
	accepted      bool
	ended         bool
	endsAt        time.Time
	endTimer      bool
	rejected      bool
	remoteAnswer  *sdp.SessionDescription
	reliableMedia *reliableClientMedia
	mediaErr      error
	ackReady      bool
	ackErr        error
	ackBusy       bool
	ackCancel     context.CancelFunc
	ackRepeats    uint64
	ackReplay     *sipforge.InviteReplay
	timer         timerFields
	refresh       *sessionTimerRefresh
	trickle       trickleInviteState
	finalObserved bool
	recording     recordingUpdateSend
}

type reinviteRetry struct {
	offer     *sdp.SessionDescription
	contact   sip.Header
	cancel    func()
	trickle   trickleWire
	recording recordingUpdateSend
}

// PrepareReinvite creates an owned modification request with an optional full
// offer. Preparation reserves neither a transaction nor a dialog sequence.
func (s *Session) PrepareReinvite(offer *sdp.SessionDescription) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if !r.canStartClientReinviteLocked(offer != nil) {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	dialog := r.dialog.Retain()
	r.mu.Unlock()
	defer dialog.Release()
	return r.prepareClientReinvite(dialog, offer)
}

func (r *sessionRecord) canStartClientReinviteLocked(offered bool) bool {
	if !r.canReinviteLocked() || r.mod != nil || r.hasPendingServerReinviteACKLocked() {
		return false
	}
	if offered {
		return r.outstandingOfferLocked() == updateOfferNone
	}
	key := r.dialog.Info().Key
	outgoing, incoming := r.update.outgoing, r.update.incoming
	return (outgoing == nil || outgoing.key != key || outgoing.offer == nil) &&
		(incoming == nil || incoming.key != key || incoming.offer == nil)
}

func (r *sessionRecord) prepareClientReinvite(dialog *sipforge.Dialog, offer *sdp.SessionDescription) (*sipforge.SendContext, error) {
	method, _ := sip.BorrowMethod([]byte("INVITE"))
	out, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err != nil {
		return nil, err
	}
	if err := applyInviteReliability(out.Message(), r.options.Reliability); err != nil {
		out.Release()
		return nil, err
	}
	if err := r.advertiseUpdate(out.Message()); err != nil {
		out.Release()
		return nil, err
	}
	r.mu.Lock()
	timer := r.timerRequestLocked(false)
	err = r.prepareTrickleInviteLocked(out.Message())
	r.mu.Unlock()
	if err != nil {
		out.Release()
		return nil, err
	}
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

func setReinviteBody(out *sipforge.SendContext, description *sdp.SessionDescription) error {
	body, err := NewDescriptionBody(description)
	if err != nil {
		return err
	}
	return out.Message().SetBody(body)
}

// SendReinvite transfers one send reference on acceptance, including pending
// route selection. An immediate rejection preserves out. The supplied context
// applies to route selection and the initial write. Serialize access to out
// through this call.
func (s *Session) SendReinvite(ctx context.Context, out *sipforge.SendContext, options ReinviteOptions) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	return r.sendClientReinvite(ctx, out, options, nil, nil)
}

func (r *sessionRecord) sendTimerReinvite(ctx context.Context, out *sipforge.SendContext, refresh *sessionTimerRefresh) error {
	return r.sendClientReinvite(ctx, out, ReinviteOptions{}, nil, refresh)
}

func (r *sessionRecord) sendClientReinvite(ctx context.Context, out *sipforge.SendContext, options ReinviteOptions, retry *reinviteRetry, refresh *sessionTimerRefresh) error {
	message := out.Message()
	if ctx == nil || message == nil || !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		return sipforge.ErrInvalidTransaction
	}
	offer, err := InspectDescription(message)
	if err != nil {
		return err
	}
	recording, err := r.captureRecordingUpdateSend(ctx, message, offer, options.RetryOn491)
	if err != nil {
		return err
	}
	if err := r.advertiseUpdate(message); err != nil {
		return err
	}
	_, contact, _ := message.FindHeaderByType(sip.HeaderContact, 0)
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	if !r.retain() {
		cancel()
		return sipforge.ErrDialogState
	}
	r.mu.Lock()
	if !r.canStartClientReinviteLocked(offer != nil) || retry != nil && r.reinviteRetry != retry ||
		refresh != nil && !r.timerRefreshActiveLocked(refresh) {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrDialogState
	}
	preparedBy := out.Dialog()
	matches := preparedBy != nil && preparedBy.Info().Key == r.dialog.Info().Key
	preparedBy.Release()
	if !matches {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrInvalidDialog
	}
	carried, err := r.carryTrickledBodyLocked(r.dialog.Info().Key, out, offer, true)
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
	timer := r.timerRequestLocked(false)
	if err := r.writeClientTimerFields(message, timer); err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	if retry != nil {
		err = writeTrickleRetryFields(message, retry.trickle)
	}
	var trickle trickleWire
	if err == nil {
		trickle, err = r.captureTrickleInviteLocked(message)
	}
	if err != nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return err
	}
	r.cancelReinviteRetryLocked()
	r.cancelUpdateRetryLocked()
	m := &modification{role: sipforge.TransactionClient, offer: offer, client: reinviteClientState{
		contact: contact.Clone(), tls: r.end.tls, retryOn491: options.RetryOn491, sendCancel: cancel,
		timer: timer, refresh: refresh, trickle: trickleInviteState{sent: trickle}, recording: recording,
	}}
	r.mod = m
	dialog, preferred, tls := r.dialog.Retain(), r.end.flow.Retain(), r.end.tls
	held := out.Retain()
	r.mu.Unlock()

	submission := &reinviteSend{r: r, m: m, original: out, reportRejection: retry != nil}
	if err := r.locateModificationRequest(ctx, held, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer preferred.Release()
		if err == nil {
			err = submission.send(ctx, held, dialog, transport, peer)
		}
		if err != nil {
			held.Release()
			submission.reject(err)
		}
	}); err != nil {
		held.Release()
		dialog.Release()
		preferred.Release()
		submission.reject(err)
	}
	return submission.result()
}

// The route callback and API compete only to publish ownership. The root
// transaction may deliver events before SendRequest returns.
type reinviteSend struct {
	r *sessionRecord
	m *modification

	mu              sync.Mutex
	original        *sipforge.SendContext
	err             error
	reportRejection bool
}

func (op *reinviteSend) send(ctx context.Context, out *sipforge.SendContext, dialog *sipforge.Dialog, transport *sipforge.Transport, peer netip.AddrPort) error {
	r := op.r
	r.mu.Lock()
	active := r.mod == op.m && r.canReinviteLocked() && !r.hasPendingServerReinviteACKLocked() &&
		(op.m.client.refresh == nil || r.timerRefreshActiveLocked(op.m.client.refresh))
	var err error
	if active {
		op.m.offer, err = r.carryTrickledBodyLocked(dialog.Info().Key, out, op.m.offer, true)
		if err == nil {
			op.m.client.flow = transport.Retain()
		}
	}
	r.mu.Unlock()
	if !active {
		return sipforge.ErrDialogState
	}
	if err != nil {
		return err
	}
	tx, err := dialog.SendRequest(ctx, out, sipforge.DialogSendOptions{
		Transport: transport, Peer: peer,
	}, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		// The transaction owner can only run after root transport admission.
		_ = op.result()
		r.clientReinviteEvent(op.m, tx, event)
	})
	if tx != nil {
		tx.Release()
	}
	return err
}

func (op *reinviteSend) result() error {
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.err == nil && op.original != nil {
		op.original.Release()
		op.original = nil
	}
	return op.err
}

func (op *reinviteSend) reject(err error) {
	op.mu.Lock()
	op.err = err
	report := op.original == nil || op.reportRejection
	op.original = nil
	op.mu.Unlock()
	r, m := op.r, op.m
	m.client.sendCancel()
	r.mu.Lock()
	flow := m.client.flow
	m.client.flow = nil
	if r.mod == m {
		r.mod = nil
		r.recordTimerRefreshErrorLocked(m.client.refresh, err)
		if report {
			r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Err: err})
		}
	}
	r.mu.Unlock()
	flow.Release()
	if report {
		r.flushNotifications()
	}
	r.release(false)
}

func (r *sessionRecord) clientReinviteEvent(m *modification, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	switch event.State {
	case sipforge.TransactionCalling:
		if event.Kind == sipforge.TransactionTransmit {
			r.mu.Lock()
			m.tx, m.cseq = tx.Retain(), tx.Info().CSeq
			r.mu.Unlock()
		}
	case sipforge.TransactionProceeding:
		if event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionCalling {
			r.armEndedClientReinvite(m)
		}
	case sipforge.TransactionDestroyed:
		defer r.release(false)
		defer r.destroyClientReinvite(m)
		defer r.removeReliableClientInvite(tx.Info().Key)
	}
	reported := event
	var reliable bool
	if receivedInviteProgress(event) {
		reliable, reported.Err = r.observeReinviteProgress(m, tx.Info(), event)
	}
	if event.Kind == sipforge.TransactionReceive && event.Receive != nil {
		r.mu.Lock()
		key, sequence, _ := invitationWireIdentity(event.Receive.Message(), false)
		if r.mod == m && m.tx != nil && key == r.dialog.Info().Key && sequence == m.cseq {
			if receivedInviteSuccess(event) && !m.client.finalObserved && r.canContinueReinviteLocked() {
				m.client.finalObserved = true
				message, received := event.Receive.Message(), event.Receive.ReceivedAt()
				reported.Err = errors.Join(reported.Err,
					r.receiveTrickleInviteLocked(&m.client.trickle, key, message, false, true, received),
					r.clientTimerSuccessLocked(key, m.client.timer, message, received, false))
			} else if m.client.timer.supported && event.StatusCode == 422 && event.State == sipforge.TransactionCompleted {
				r.learnClientTimerFeedbackLocked(key, m.client.timer, event.Receive.Message())
			}
		}
		r.mu.Unlock()
	}
	r.reportTransaction(tx, reported)
	if event.Kind == sipforge.TransactionReceive && event.Receive != nil {
		r.receiveClientReinvite(m, tx.Info(), event, reliable)
		if reliable {
			r.flushNotifications()
		}
		return
	}
	if event.State == sipforge.TransactionTerminated {
		r.removeReliableClientInvite(tx.Info().Key)
		cause := Cause{Code: event.StatusCode, Err: event.Err}
		r.mu.Lock()
		accepted, ackErr := m.client.accepted, m.client.ackErr
		r.mu.Unlock()
		timedOut := !accepted && (errors.Is(event.Err, sipforge.ErrTransactionTimeout) ||
			(event.Kind == sipforge.TransactionProtocolTimer && cause.Code == 408))
		if accepted && event.Kind == sipforge.TransactionProtocolTimer {
			cause.Err = errors.Join(cause.Err, ackErr, sipforge.ErrTransactionTimeout)
		}
		if timedOut {
			cause.Code = 408
			cause.Reason = sip.DefaultReasonPhrase(408)
		}
		r.finishClientReinviteFailure(m, cause, nil, timedOut)
	}
}

func (r *sessionRecord) observeReinviteProgress(m *modification, tx sipforge.TransactionInfo, event sipforge.TransactionEvent) (bool, error) {
	in := event.Receive
	dialog := in.Dialog()
	defer dialog.Release()
	if reliable, err := r.receiveReliableClientProgress(tx, dialog, nil, m, Cause{Code: event.StatusCode, Received: true}, in); reliable {
		return true, err
	}
	key, sequence, _ := invitationWireIdentity(in.Message(), false)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mod == m && r.canContinueReinviteLocked() && dialog != nil && dialog.Info().Key == key &&
		key == r.dialog.Info().Key && sequence == m.cseq {
		r.learnClientUpdateCapabilities(dialog, in.Message())
		return false, r.receiveTrickleInviteLocked(&m.client.trickle, key, in.Message(), false, false, in.ReceivedAt())
	}
	return false, nil
}

func (r *sessionRecord) receiveClientReinvite(m *modification, tx sipforge.TransactionInfo, event sipforge.TransactionEvent, reliable bool) {
	status, in := event.StatusCode, event.Receive
	switch {
	case status >= 100 && status < 200 && event.State == sipforge.TransactionProceeding && event.Err == nil:
		r.sendDeferredReinviteCancel(m)
		if reliable || m.offer == nil || status == 100 {
			return
		}
		preview, err := InspectDescription(in.Message())
		if err != nil || preview == nil || validateInitialAnswer(m.offer, preview, r.options.RecordingRole.Peer()) != nil {
			return
		}
		r.mu.Lock()
		if r.mod == m && m.preview == nil && r.canContinueReinviteLocked() &&
			r.reliableClientMediaLocked(tx.Key, r.dialog.Info().Key) == nil {
			m.preview = preview
			r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Remote: preview, Preview: true})
		}
		r.mu.Unlock()
		r.flushNotifications()
	case status >= 200 && status < 300 && event.State == sipforge.TransactionAccepted && event.Err == nil:
		r.receiveReinviteSuccess(m, in, false)
	case status >= 300 && status < 700 && event.State == sipforge.TransactionCompleted:
		r.removeReliableClientInvite(tx.Key)
		cause := Cause{Code: status, Received: true, Err: event.Err}
		if message, ok := in.Message().(interface{ ReasonPhrase() []byte }); ok {
			cause.Reason = string(message.ReasonPhrase())
		}
		response := snapshotSessionResponse(in)
		r.finishClientReinviteFailure(m, cause, response, status == 481 || status == 408)
	}
}

func (r *sessionRecord) finishClientReinviteFailure(m *modification, cause Cause, response sipforge.MessageView, dialogLost bool) {
	r.mu.Lock()
	if r.mod != m || !r.canContinueReinviteLocked() {
		r.mu.Unlock()
		return
	}
	if dialogLost {
		// Keep the slot claimed until the BYE path claims participation.
		r.mu.Unlock()
		r.failReinviteDialog(cause, response)
		r.mu.Lock()
	}
	if r.mod != m {
		r.mu.Unlock()
		return
	}
	r.mod = nil
	err := cause.Err
	if !dialogLost && cause.Code == 491 && m.client.retryOn491 && m.client.cancel == nil {
		err = r.scheduleReinviteRetryLocked(m)
		if err == nil {
			r.mu.Unlock()
			return
		}
	}
	if err == nil {
		if cause.Code != 0 {
			err = fmt.Errorf("re-INVITE ended with SIP %d", cause.Code)
		} else {
			err = sipforge.ErrTransactionState
		}
	}
	r.notifyExchangeLocked(ExchangeResult{Local: m.offer, Err: err})
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) destroyClientReinvite(m *modification) {
	r.mu.Lock()
	tx, flow, replay, cancelACK := m.tx, m.client.flow, m.client.ackReplay, m.client.ackCancel
	m.tx, m.client.flow, m.client.ackReplay, m.client.ackCancel = nil, nil, nil, nil
	if r.mod == m {
		r.mod = nil
	}
	r.mu.Unlock()
	if cancelACK != nil {
		cancelACK()
	}
	m.client.sendCancel()
	replay.Release()
	flow.Release()
	tx.Release()
}

func (r *sessionRecord) discardClientReinvites() {
	r.mu.Lock()
	r.cancelReinviteRetryLocked()
	m := r.mod
	if m == nil || m.role != sipforge.TransactionClient {
		r.mu.Unlock()
		return
	}
	if !m.client.ended {
		m.client.ended = true
		m.client.endsAt = time.Now().Add(r.service.endpoint.TransactionTimers().TD)
	}
	if m.tx == nil {
		// Once dispatch starts, transport admission can win before the
		// transaction's Calling callback makes its handle available here.
		// Keep that exchange until rejection or transaction retirement.
		if m.client.flow == nil {
			r.mod = nil
		}
		r.mu.Unlock()
		m.client.sendCancel()
		return
	}
	r.mu.Unlock()
	r.armEndedClientReinvite(m)
	// An admitted INVITE still owes a success ACK after local or peer BYE.
	r.maybeAutoReinviteACK(m)
}

// The first provisional replaces Timer B with Proceeding. Arm the end
// deadline whether that transition happened before or after participation
// ended. A subsequent final takes over with its ordinary transaction timer.
func (r *sessionRecord) armEndedClientReinvite(m *modification) {
	r.mu.Lock()
	if r.mod != m || !m.client.ended || m.client.endTimer || m.tx == nil || m.tx.Info().State != sipforge.TransactionProceeding {
		r.mu.Unlock()
		return
	}
	m.client.endTimer = true
	deadline := m.client.endsAt
	tx := m.tx.Retain()
	r.mu.Unlock()
	defer tx.Release()
	if err := tx.SetInviteProceedingTimeout(max(time.Until(deadline), time.Nanosecond)); errors.Is(err, sipforge.ErrEndpointCapacity) {
		// Use the INVITE lane when no timer entry can be reserved. A final
		// already committed to that lane keeps its ordinary retention.
		_ = tx.RetirePendingInvite()
	}
}

func (r *sessionRecord) scheduleReinviteRetryLocked(m *modification) error {
	r.cancelReinviteRetryLocked()
	minimum, steps := 0, 201
	if r.role == sipforge.TransactionClient {
		minimum, steps = 210, 191
	}
	delay := time.Duration(minimum+rand.IntN(steps)) * 10 * time.Millisecond
	retry := &reinviteRetry{offer: m.offer, contact: m.client.contact, trickle: m.client.trickle.sent, recording: m.client.recording}
	cancel, err := r.dialog.After(delay, func() { r.runReinviteRetry(retry) })
	if err != nil {
		return err
	}
	retry.cancel, r.reinviteRetry = cancel, retry
	return nil
}

func (r *sessionRecord) cancelReinviteRetryLocked() {
	if retry := r.reinviteRetry; retry != nil {
		r.reinviteRetry = nil
		retry.cancel()
	}
}

func (r *sessionRecord) runReinviteRetry(retry *reinviteRetry) {
	r.mu.Lock()
	if r.reinviteRetry != retry || !r.canStartClientReinviteLocked(retry.offer != nil) {
		if r.reinviteRetry == retry {
			r.cancelReinviteRetryLocked()
		}
		r.mu.Unlock()
		return
	}
	dialog := r.dialog.Retain()
	r.mu.Unlock()
	defer dialog.Release()
	out, err := r.prepareClientReinvite(dialog, retry.offer)
	if err == nil && retry.contact.Type() == sip.HeaderContact {
		message := out.Message()
		if index, _, present := message.FindHeaderByType(sip.HeaderContact, 0); present {
			err = message.ReplaceHeader(index, retry.contact)
		} else {
			err = message.AppendHeader(retry.contact)
		}
	}
	if err == nil {
		err = retry.recording.restore(out.Message())
	}
	if err == nil {
		err = r.sendClientReinvite(retry.recording.retryContext(), out, ReinviteOptions{}, retry, nil)
	}
	if err == nil {
		return
	}
	out.Release()
	r.mu.Lock()
	if r.reinviteRetry == retry {
		r.cancelReinviteRetryLocked()
		if r.canStartClientReinviteLocked(retry.offer != nil) {
			r.notifyExchangeLocked(ExchangeResult{Local: retry.offer, Err: err})
		}
	}
	r.mu.Unlock()
	r.flushNotifications()
}
