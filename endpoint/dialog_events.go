package endpoint

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// NewServerSubscribeDialog creates an early notifier dialog for the supplied
// initial untagged SUBSCRIBE and its native server transaction. Create it
// before submitting a final response. Supply an explicit local Contact or
// ContactText. A successfully written 2xx confirms the dialog.
// The caller owns the returned handle and the transaction
// separately retains the branch. Keep in and tx live through the call.
func (e *Endpoint) NewServerSubscribeDialog(in *ReceiveContext, tx *Transaction, options ServerDialogOptions) (*Dialog, error) {
	return e.newServerNotifierDialogFor(in, tx, options, "SUBSCRIBE")
}

// NewServerReferDialog creates an early notifier dialog for the supplied
// untagged REFER and native server transaction. Provide an explicit local
// GRUU Contact. A successfully written 200 confirms the branch. Keep in and
// tx live through the call and release the returned owned dialog when done.
func (e *Endpoint) NewServerReferDialog(in *ReceiveContext, tx *Transaction, options ServerDialogOptions) (*Dialog, error) {
	return e.newServerNotifierDialogFor(in, tx, options, "REFER")
}

func (e *Endpoint) newServerNotifierDialogFor(in *ReceiveContext, tx *Transaction, options ServerDialogOptions, method string) (*Dialog, error) {
	op := "create SIP " + method + " server dialog"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.endpoint != e || in.message == nil || !in.message.IsRequest() || string(in.message.Method().Token()) != method ||
		tx == nil || tx.record == nil || tx.record.endpoint != e || tx.record.Identity.Key.Role() != TransactionServer || tx.record.Identity.Key.Method() != method {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	if options.Contact.Type() == sip.HeaderInvalid && len(options.ContactText) == 0 {
		return nil, endpointError(op, "", fmt.Errorf("%w: an explicit local Contact is required for a notifier dialog", ErrInvalidDialogURI))
	}
	dialog, err := e.newServerNotifierDialog(in, tx.record, options)
	if err == nil {
		e.logDialogCreation(dialog, tx.record, TransactionServer, "early")
	}
	return dialog, endpointError(op, "", err)
}

func (e *Endpoint) newServerNotifierDialog(in *ReceiveContext, tx *transactionRecord, options ServerDialogOptions) (*Dialog, error) {
	request := in.message
	key, err := dialog.KeyFromMessage(request, true)
	if err != nil || key.LocalTag != "" {
		return nil, errors.Join(ErrInvalidDialog, err)
	}
	fields, err := collectResponseFields(request, false)
	if err != nil {
		return nil, errors.Join(ErrInvalidDialog, err)
	}
	wireKey, err := transaction.WireKey(request)
	if err != nil {
		return nil, err
	}
	if wireKey != tx.Identity.Key || fields.sequence != tx.Identity.CSeq ||
		key.CallID != tx.Identity.Merge.CallID || key.RemoteTag != tx.server.notifierFromTag {
		return nil, ErrInvalidDialog
	}
	info, recordRoute, err := dialog.ProjectNotifierRequest(request, fields.rows[fields.toIndex], options.Contact, options.ContactText)
	if err != nil {
		return nil, err
	}
	tag := e.responseTag(fields)
	local, err := appendAddressTag(info.Local, tag[:])
	if err != nil {
		return nil, err
	}
	key.LocalTag = string(tag[:])
	var extraBytes int
	for _, row := range recordRoute {
		if len(row.WireName()) > math.MaxInt-extraBytes || len(row.Value()) > math.MaxInt-extraBytes-len(row.WireName()) {
			return nil, ErrEndpointCapacity
		}
		extraBytes += len(row.WireName()) + len(row.Value())
	}
	info.Key, info.Role, info.State = key, TransactionServer, DialogEarly
	info.Local = local.Clone()
	info.RemoteCSeq, info.HasRemoteCSeq = fields.sequence, true
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if !tx.registration.Valid() || tx.dialog != nil || in.dialog != nil ||
		(in.transaction != nil && in.transaction != tx.borrowed) ||
		(tx.Phase.State != TransactionNull && tx.Phase.State != TransactionTrying && tx.Phase.State != TransactionProceeding) ||
		tx.server.compositeReserved || tx.server.active || tx.server.queued || tx.server.finalCommitted {
		return nil, ErrDialogState
	}
	dialog, err := e.registerDialogLocked(info, extraBytes)
	if err != nil {
		return nil, err
	}
	d := dialog.record
	d.initialTx, d.InitialCSeq, d.serverRR = tx, fields.sequence, recordRoute
	tx.attachServerDialogLocked(d, "server notifier dialog")
	in.dialog = d
	return dialog, nil
}

func (r *transactionRecord) initialServerNotifierLocked() bool {
	return r.Identity.Key.Role() == TransactionServer && (r.Identity.Key.Method() == "SUBSCRIBE" || r.Identity.Key.Method() == "REFER") &&
		r.dialog != nil && r.dialog.initialTx == r
}

func (r *transactionRecord) matchesInitialNotifier(message *sip.Message) bool {
	key, err := dialog.KeyFromMessage(message, true)
	seq, method, seqErr := transaction.CSeq(message, false)
	return err == nil && seqErr == nil && method.Equal(r.Identity.Method) &&
		key.LocalTag == "" && key.CallID == r.Identity.Merge.CallID && key.RemoteTag == r.server.notifierFromTag &&
		seq == r.Identity.CSeq
}

// NoteIncomingRefer records the first REFER CSeq received on this dialog.
// Call it only after matching an incoming REFER to this dialog and validating
// its envelope. Record even a REFER that the application will refuse.
func (d *Dialog) NoteIncomingRefer(cseq uint32) {
	if d == nil || d.record == nil {
		return
	}
	r := d.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	if r.endpoint.dialogs.Find(r.Info.Key) == r {
		r.noteIncomingReferLocked(cseq)
	}
}

func (r *dialogRecord) noteIncomingReferLocked(cseq uint32) {
	r.refer.RecordIncoming(cseq)
}

// CheckNotifierRequest validates the exact SUBSCRIBE, dialog and native
// server transaction for allocating a notifier. An independent receive
// clone is valid. Keep all handles live through the call.
// The transaction must still be unanswered and available for a response.
func (d *Dialog) CheckNotifierRequest(in *ReceiveContext, tx *Transaction) error {
	_, err := d.checkNotifierRequestFor(in, tx, "SUBSCRIBE")
	return err
}

// CheckReferNotifierRequest validates the exact REFER, live dialog and
// unanswered native transaction. It also reports whether this REFER was the
// first received on the dialog. Keep all handles live through the call.
func (d *Dialog) CheckReferNotifierRequest(in *ReceiveContext, tx *Transaction) (first bool, err error) {
	return d.checkNotifierRequestFor(in, tx, "REFER")
}

func (d *Dialog) checkNotifierRequestFor(in *ReceiveContext, tx *Transaction, method string) (bool, error) {
	op := "check SIP " + method + " notifier request"
	if d == nil || d.record == nil || in == nil || in.endpoint != d.record.endpoint ||
		in.message == nil || !in.message.IsRequest() || string(in.message.Method().Token()) != method ||
		tx == nil || tx.record == nil || tx.record.endpoint != d.record.endpoint {
		return false, endpointError(op, "", ErrInvalidDialog)
	}
	r := tx.record
	key, err := transaction.WireKey(in.message)
	if err != nil || key != r.Identity.Key || r.Identity.Key.Role() != TransactionServer {
		return false, endpointError(op, "", errors.Join(ErrInvalidDialog, err))
	}
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return false, endpointError(op, "", ErrEndpointClosed)
	}
	if !r.registration.Valid() {
		return false, endpointError(op, "", ErrDialogState)
	}
	if r.dialog != d.record || (in.dialog != nil && in.dialog != d.record) ||
		(in.transaction != nil && in.transaction.record != r) ||
		!r.matchesServerDialogRequestLocked(in.message) {
		return false, endpointError(op, "", ErrInvalidDialog)
	}
	info := d.record.Info
	if !info.Key.Complete() || e.dialogs.Find(info.Key) != d.record ||
		(info.State != DialogEarly && info.State != DialogConfirmed) ||
		!r.unansweredServerLocked() ||
		r.server.finalCommitted || r.server.compositeReserved || r.server.active || r.server.queued {
		return false, endpointError(op, "", ErrDialogState)
	}
	return method == "REFER" && d.record.refer.FirstIncomingIs(r.Identity.CSeq), nil
}

// PrepareSubscribeResponse prepares an owned response to the dialog's initial
// or in-dialog SUBSCRIBE. A successful response includes the dialog's local
// Contact. Submit the response through the request's server transaction.
// Keep in live for preparation and release the returned response if unsent.
func (d *Dialog) PrepareSubscribeResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	return d.prepareNotifierResponseFor(in, code, reason, "SUBSCRIBE")
}

// PrepareReferResponse prepares an owned response to the dialog's initial or
// in-dialog REFER. Acceptance uses 200 with the dialog's local GRUU Contact.
// A response prepared here has no subscription interval. Submit it through
// the request's server transaction, or release it if unsent.
func (d *Dialog) PrepareReferResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	return d.prepareNotifierResponseFor(in, code, reason, "REFER")
}

func (d *Dialog) prepareNotifierResponseFor(in *ReceiveContext, code int, reason, method string) (*SendContext, error) {
	op := "prepare SIP " + method + " dialog response"
	if d == nil || d.record == nil || in == nil || in.endpoint != d.record.endpoint ||
		in.message == nil || !in.message.IsRequest() || string(in.message.Method().Token()) != method {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	if code != 100 && (code < 200 || code > 699 || code == 202 || code == 408 || method == "REFER" && inviteSuccess(code) && code != 200) {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	out, err := d.record.prepareNotifierResponse(in, code, reason)
	return out, endpointError(op, "", err)
}

func (d *dialogRecord) prepareNotifierResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	key, err := dialog.KeyFromMessage(in.message, true)
	if err != nil {
		return nil, err
	}
	e := d.endpoint
	e.mu.Lock()
	info, tx := d.Info, d.initialTx
	e.mu.Unlock()
	if info.State != DialogEarly && info.State != DialogConfirmed {
		return nil, ErrDialogState
	}
	initial := key.LocalTag == ""
	if initial {
		wireKey, err := transaction.WireKey(in.message)
		if err != nil {
			return nil, err
		}
		if tx == nil || wireKey != tx.Identity.Key || !tx.matchesInitialNotifier(in.message) {
			return nil, ErrInvalidDialog
		}
	} else if key != info.Key {
		return nil, ErrInvalidDialog
	}
	if string(in.message.Method().Token()) == "REFER" && inviteSuccess(code) {
		local, _ := dialog.AddressURI(info.Contact)
		if !dialog.HasGRUU(local) {
			return nil, fmt.Errorf("%w: REFER requires a local GRUU Contact", ErrInvalidDialogURI)
		}
	}
	out, err := e.NewResponse(in, code, reason)
	if err != nil {
		return nil, err
	}
	if inviteSuccess(code) {
		err = out.Message().AppendHeader(info.Contact)
	}
	if err == nil && initial {
		err = tx.validateDialogInviteResponse(out.Message())
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}

func (r *transactionRecord) validateSubscribeDialogResponseWire(wire []byte, draft *sip.Message) error {
	message, err := sip.Parse(wire)
	if err != nil {
		return errors.Join(ErrInvalidTransaction, err)
	}
	if message.StatusCode() != draft.StatusCode() {
		return ErrInvalidTransaction
	}
	if err := r.validateServerResponseFor(message, false); err != nil {
		return err
	}
	return dialog.ValidateSubscriptionResponseHeaders(draft, message, len(wire))
}

// PrepareInitialSubscribe creates an owned SUBSCRIBE draft for an untagged
// client dialog. Preparing it leaves the dialog and its sequence unchanged.
// Use PrepareRequest for SUBSCRIBE in an early or confirmed dialog.
func (d *Dialog) PrepareInitialSubscribe() (*SendContext, error) {
	return d.prepareInitialEventRequest("SUBSCRIBE")
}

// PrepareInitialRefer creates an owned REFER draft for an untagged client
// dialog. The caller supplies Refer-To and may edit the draft before sending.
// Preparation leaves the dialog and its sequence unchanged.
func (d *Dialog) PrepareInitialRefer() (*SendContext, error) {
	return d.prepareInitialEventRequest("REFER")
}

func (d *Dialog) prepareInitialEventRequest(token string) (*SendContext, error) {
	op := "prepare initial SIP " + token
	if d == nil || d.record == nil {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	err := r.checkInitialSubscribeLocked()
	info := r.Info
	e.mu.Unlock()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	method, _ := sip.BorrowMethod([]byte(token))
	out, err := r.prepareDialogRequest(info, method, info.NextLocalCSeq, info.Contact)
	return out, endpointError(op, "", err)
}

func (r *dialogRecord) checkInitialSubscribeLocked() error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	info := r.Info
	if info.Role != TransactionClient || info.State != DialogInitial || info.Key.RemoteTag != "" ||
		info.Key.LocalTag == "" || info.Key.CallID == "" || info.NextLocalCSeq == 0 || r.initialTx != nil {
		return ErrDialogState
	}
	return nil
}

// SendInitialSubscribe submits a draft prepared by PrepareInitialSubscribe
// through an ordinary client transaction. Admission advances the dialog's
// CSeq and transfers out under the same ownership rules as SendRequest.
// Responses associate with this untagged dialog without establishing a branch.
func (d *Dialog) SendInitialSubscribe(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler) (*Transaction, error) {
	const op = "send initial SIP SUBSCRIBE"
	tx, err := d.sendRequest(ctx, out, options, owner, "SUBSCRIBE")
	return tx, endpointError(op, "", err)
}

// SendInitialRefer submits a draft prepared by PrepareInitialRefer. Admission
// advances the CSeq and transfers out under the ownership rules of SendRequest.
// REFER responses leave the client basis untagged so NOTIFY can open branches.
func (d *Dialog) SendInitialRefer(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler) (*Transaction, error) {
	const op = "send initial SIP REFER"
	tx, err := d.sendRequest(ctx, out, options, owner, "REFER")
	return tx, endpointError(op, "", err)
}

// FirstReferCSeq reports the first outgoing REFER confirmed sent on this
// dialog. It returns zero until a write or peer response proves delivery.
func (d *Dialog) FirstReferCSeq() uint32 {
	if d == nil || d.record == nil {
		return 0
	}
	r := d.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	return r.refer.FirstSent()
}

func (r *dialogRecord) recordSentRefer(cseq uint32) {
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	r.refer.RecordSent(cseq)
}

// ConfirmReferSent records that an accepted matching NOTIFY proves this
// admitted REFER reached the peer, even if its stream write is still pending.
// Call while in remains live. It reports whether the NOTIFY can prove delivery
// for this transaction's endpoint, dialog and available Event identity.
func (t *Transaction) ConfirmReferSent(in *ReceiveContext) bool {
	if t == nil || t.record == nil || in == nil || !in.message.IsRequest() || string(in.message.Method().Token()) != "NOTIFY" {
		return false
	}
	r := t.record
	if in.endpoint != r.endpoint || r.Identity.Key.Method() != "REFER" || r.Identity.Key.Role() != TransactionClient {
		return false
	}
	key, err := in.DialogKey()
	if err != nil {
		return false
	}
	row, err := transaction.Singleton(in.message, "Event", "o", sip.HeaderEvent)
	field, ok := row.Event()
	cseq := r.Identity.CSeq
	if err != nil || !ok || string(field.Name) != "refer" || field.ID != nil && string(field.ID) != strconv.FormatUint(uint64(cseq), 10) {
		return false
	}
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.dialog == nil || r.Phase.State == TransactionNull || r.Phase.State == TransactionTerminated || r.Phase.State == TransactionDestroyed {
		return false
	}
	want := r.dialog.Info.Key
	if !key.Complete() || key.CallID != want.CallID || key.LocalTag != want.LocalTag || want.RemoteTag != "" && key.RemoteTag != want.RemoteTag {
		return false
	}
	r.dialog.refer.RecordSent(cseq)
	return true
}

// EstablishSubscriberDialog creates an independently owned confirmed dialog
// from a first nonterminal NOTIFY on an untagged client subscription dialog.
// Call CheckSubscriberNotify before responding and establish the branch after
// successful completion of the NOTIFY server transaction. The request supplies
// the remote tag, target and route set. Keep in live for the call. Release the
// returned handle when no longer needed.
func (d *Dialog) EstablishSubscriberDialog(in *ReceiveContext) (*Dialog, error) {
	const op = "establish SIP subscriber dialog"
	notify, err := d.subscriberNotifyInfo(in)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	if err := r.checkSubscriberNotifyLocked(in, notify); err != nil {
		e.mu.Unlock()
		return nil, endpointError(op, "", err)
	}
	branch, err := r.registerSubscriberDialogLocked(notify)
	if first := r.refer.FirstSent(); err == nil && first != 0 {
		row, _ := transaction.Singleton(in.message, "Event", "o", sip.HeaderEvent)
		field, _ := row.Event()
		if string(field.Name) == "refer" {
			branch.record.refer.RecordSent(first)
		}
	}
	e.mu.Unlock()
	if err == nil && e.logger.Permits(LogDebug) {
		// Subscriber callbacks can hold a service lock and use a cloned
		// NOTIFY without a scoped transaction. Recover its release boundary.
		var owner *transactionRecord
		if in.transaction != nil {
			owner = in.transaction.record
		} else if in.ref.Valid() {
			if key, keyErr := transaction.WireKey(in.message); keyErr == nil {
				e.mu.Lock()
				owner = e.transactions.Find(key)
				e.mu.Unlock()
			}
			if owner == nil {
				return branch, nil
			}
		}
		e.logDialogCreation(branch, owner, TransactionClient, "confirmed")
	}
	return branch, endpointError(op, "", err)
}

// CheckSubscriberNotify validates a first nonterminal NOTIFY and the local
// Contact for a new branch of an untagged client subscription dialog. Call it
// before sending a successful response with the dialog's Contact. Keep in live
// for the call. Validation leaves the dialog and registry unchanged.
func (d *Dialog) CheckSubscriberNotify(in *ReceiveContext) error {
	const op = "check initial SIP subscriber NOTIFY"
	notify, err := d.subscriberNotifyInfo(in)
	if err != nil {
		return endpointError(op, "", err)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	return endpointError(op, "", r.checkSubscriberNotifyLocked(in, notify))
}

func (d *Dialog) subscriberNotifyInfo(in *ReceiveContext) (DialogInfo, error) {
	if d == nil || d.record == nil || in == nil || in.endpoint != d.record.endpoint ||
		!in.message.IsRequest() || string(in.message.Method().Token()) != "NOTIFY" {
		return DialogInfo{}, ErrInvalidDialog
	}
	return dialog.ProjectSubscriberNotify(in.message)
}

func (r *dialogRecord) checkSubscriberNotifyLocked(in *ReceiveContext, notify DialogInfo) error {
	if err := r.checkInitialSubscribeLocked(); err != nil {
		return err
	}
	basis := r.Info
	if !r.activity.Sent() || notify.Key.LocalTag != basis.Key.LocalTag || notify.Key.CallID != basis.Key.CallID {
		return ErrInvalidDialog
	}
	return dialog.ValidateSubscriberTargets(basis, notify, in.message.RequestURI())
}

func (r *dialogRecord) registerSubscriberDialogLocked(info DialogInfo) (*Dialog, error) {
	basis := r.Info
	info.Role, info.NextLocalCSeq = basis.Role, basis.NextLocalCSeq
	info.Local, info.Contact, info.Remote = basis.Local.Clone(), basis.Contact.Clone(), info.Remote.Clone()
	branch, err := r.endpoint.registerDialogLocked(info, len(r.viaSentBy.Host))
	if err != nil {
		return nil, err
	}
	if selected := r.boundUDP; selected != nil {
		if bound := selected.state.retainTransportLocked(); bound != nil {
			bound.udpBinding = selected.udpBinding
			branch.record.boundUDP = bound
		}
	}
	branch.record.viaTransport = r.viaTransport
	branch.record.viaSentBy = r.viaSentBy
	branch.record.viaSentBy.Host = strings.Clone(r.viaSentBy.Host)
	return branch, nil
}
