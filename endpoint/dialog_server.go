package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ServerDialogOptions configures the local Contact for an initial server
// dialog. Supply a typed Contact or its text. NewServerDialog can use the
// local To URI when Contact is omitted.
type ServerDialogOptions struct {
	Contact     sip.Header
	ContactText []byte
}

// NewServerDialog creates a dialog for a matching untagged initial INVITE.
// Create the dialog before submitting an establishing or final response.
// Keep in and tx live until the call returns. The caller owns the returned
// setup hold, and the server transaction separately retains the dialog until
// cleanup.
func (e *Endpoint) NewServerDialog(in *ReceiveContext, tx *Transaction, options ServerDialogOptions) (*Dialog, error) {
	const op = "create SIP server dialog"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.endpoint != e || in.message == nil || tx == nil || tx.record == nil ||
		tx.record.endpoint != e || !tx.record.IsInviteServer() || in.message.Method().Kind() != sip.MethodInvite {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	dialog, err := e.newServerDialog(in, tx.record, options)
	if err == nil {
		e.logDialogCreation(dialog, tx.record, TransactionServer, "initial")
	}
	return dialog, endpointError(op, "", err)
}

func (e *Endpoint) newServerDialog(in *ReceiveContext, tx *transactionRecord, options ServerDialogOptions) (*Dialog, error) {
	request := in.message
	identity, err := transaction.ServerIdentity(request, true)
	if err != nil {
		return nil, err
	}
	inviteKey, _, _, err := dialog.InviteIdentity(request)
	if err != nil {
		return nil, errors.Join(ErrInvalidDialog, err)
	}
	fields, err := collectResponseFields(request, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDialog, err)
	}
	if fields.toHasTag || identity.Key != tx.Identity.Key || identity.CSeq != tx.Identity.CSeq ||
		inviteKey.CallID != tx.Identity.Merge.CallID {
		return nil, ErrInvalidDialog
	}
	local := fields.rows[fields.toIndex]
	localURI, err := dialog.AddressURI(local)
	if err != nil {
		return nil, err
	}
	remote, err := transaction.Singleton(request, "From", "f", sip.HeaderFrom)
	if err != nil {
		return nil, err
	}
	if _, err := dialog.AddressURI(remote); err != nil {
		return nil, err
	}
	remoteContact, err := transaction.Singleton(request, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDialogURI, err)
	}
	target, err := dialog.AddressURI(remoteContact)
	if err != nil {
		return nil, err
	}
	contact, err := dialog.Contact(localURI, options.Contact, options.ContactText)
	if err != nil {
		return nil, err
	}
	recordRoute, routes, err := dialog.RecordRoutes(request)
	if err != nil {
		return nil, err
	}
	requestTarget, err := request.RequestTargetText()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDialogURI, err)
	}
	scheme, _, _ := bytes.Cut(requestTarget, []byte{':'})
	securityHop := target
	if len(recordRoute) != 0 {
		topRoute, _ := recordRoute[0].Address()
		securityHop = topRoute.URI()
	}
	secureContact := bytes.EqualFold(scheme, []byte("sips")) || securityHop.Scheme() == "sips"
	tag := e.responseTag(fields)
	local, err = appendAddressTag(local, tag[:])
	if err != nil {
		return nil, err
	}
	var extraBytes int
	for _, row := range recordRoute {
		if len(row.WireName()) > math.MaxInt-extraBytes || len(row.Value()) > math.MaxInt-extraBytes-len(row.WireName()) {
			return nil, ErrEndpointCapacity
		}
		extraBytes += len(row.WireName()) + len(row.Value())
	}
	if extraBytes > e.limits.DialogBytes {
		return nil, ErrEndpointCapacity
	}
	caps, capabilityBytes, err := dialogCapabilityRows(request, e.limits.DialogBytes-extraBytes)
	if err != nil {
		return nil, err
	}
	info := DialogInfo{
		Key:  DialogKey{CallID: inviteKey.CallID, LocalTag: string(tag[:]), RemoteTag: inviteKey.LocalTag},
		Role: TransactionServer, State: DialogInitial,
		Local: local.Clone(), Remote: remote.Clone(), Contact: contact, Target: target, Routes: routes,
		RemoteCSeq: fields.sequence, HasRemoteCSeq: true,
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrEndpointClosed
	}
	if !tx.registration.Valid() || tx.dialog != nil || in.dialog != nil ||
		(in.transaction != nil && in.transaction != tx.borrowed) || tx.Phase.Status > 100 ||
		tx.inviteServer.activeStatus > 100 || tx.inviteServer.waiting != nil || tx.inviteServer.cancel.Reserved() {
		return nil, ErrDialogState
	}
	switch tx.Phase.State {
	case TransactionNull:
	case TransactionTrying, TransactionProceeding:
		if !tx.inviteServer.initialRequestMatched {
			return nil, ErrInvalidDialog
		}
	default:
		return nil, ErrDialogState
	}
	if info.Key.RemoteTag != tx.inviteServer.requestFromTag || (tx.server.ready && tx.server.callID != info.Key.CallID) {
		return nil, ErrInvalidDialog
	}
	dialog, err := e.registerDialogLocked(info, extraBytes+capabilityBytes)
	if err != nil {
		return nil, err
	}
	record := dialog.record
	record.InitialCSeq, record.initialTx, record.serverRR = fields.sequence, tx, recordRoute
	record.activity.BeginInvite()
	record.remoteCaps = caps
	tx.attachServerDialogLocked(record, "server transaction")
	tx.inviteServer.secureContact = secureContact
	// Prior Trying responses may have carried an unrelated provisional tag.
	tx.updateInviteCancelTagsLocked(transaction.InviteCancelTags{})
	in.dialog = record
	return dialog, nil
}

func serverInviteFromTag(message *sip.Message) string {
	from, _ := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	address, _ := from.Address()
	tag, _ := address.Tag()
	return string(tag)
}

// PrepareInviteResponse prepares an owned response for the server dialog's
// original INVITE. Keep in live for preparation. The response owns the copied
// identity, route fields and establishing Contact. If it stays unsent, release
// it. Submit it with SendInviteResponse on the associated server transaction.
func (d *Dialog) PrepareInviteResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	const op = "prepare SIP dialog INVITE response"
	if d == nil || d.record == nil || in == nil || in.message == nil || in.endpoint != d.record.endpoint {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	out, err := d.record.prepareInviteResponse(in, code, reason)
	return out, endpointError(op, "", err)
}

func (d *dialogRecord) prepareInviteResponse(in *ReceiveContext, code int, reason string) (*SendContext, error) {
	e := d.endpoint
	identity, err := transaction.ServerIdentity(in.message, true)
	if err != nil {
		return nil, err
	}
	inviteKey, _, _, err := dialog.InviteIdentity(in.message)
	if err != nil {
		return nil, errors.Join(ErrInvalidDialog, err)
	}
	e.mu.Lock()
	tx, info := d.initialTx, d.Info
	eligible := !e.closing && info.Role == TransactionServer && info.State != DialogTerminated &&
		tx != nil && tx.registration.Valid() && identity.Key == tx.Identity.Key &&
		identity.CSeq == d.InitialCSeq && inviteKey.CallID == info.Key.CallID &&
		inviteKey.LocalTag == info.Key.RemoteTag && inviteKey.RemoteTag == ""
	e.mu.Unlock()
	if !eligible {
		return nil, ErrDialogState
	}
	out, err := e.NewResponse(in, code, reason)
	if err != nil {
		return nil, err
	}
	if code != 100 {
		message := out.Message()
		index, _, _ := message.FindHeaderByType(sip.HeaderTo, 0)
		err = message.ReplaceHeader(index, info.Local)
		if err == nil && code < 300 {
			err = message.AppendHeader(info.Contact)
		}
	}
	if err == nil {
		err = tx.validateDialogInviteResponse(out.Message())
	}
	if err != nil {
		out.Release()
		return nil, err
	}
	if inviteSuccess(code) {
		out.shared.inviteFinalContact = info.Contact
	}
	return out, nil
}

func (r *transactionRecord) validateDialogInviteResponse(message *sip.Message) error {
	status := message.StatusCode()
	r.endpoint.mu.Lock()
	branch := r.dialog
	if branch == nil {
		r.endpoint.mu.Unlock()
		return nil
	}
	info, routes, secureContact := branch.Info, branch.serverRR, r.inviteServer.secureContact
	managed := r.inviteServer.managed
	initial := branch.initialTx == r
	r.endpoint.mu.Unlock()
	if !initial {
		key, err := dialogMessageKey(message)
		if err != nil {
			return err
		}
		if key != info.Key {
			return ErrInvalidDialog
		}
		if inviteSuccess(status) {
			_, target, err := dialog.RefreshContact(message, managed)
			if err != nil {
				return errors.Join(ErrInvalidDialogURI, err)
			}
			if target != nil && target.Scheme() != "sips" {
				local, _ := info.Contact.Address()
				if secureContact || local.URI().Scheme() == "sips" || info.RequiresSecureTarget() {
					return dialogInviteContactSchemeError("sips")
				}
			}
		}
		return nil
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil {
		return err
	}
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil {
		return err
	}
	callID, err := transaction.Singleton(message, "Call-ID", "i", sip.HeaderCallID)
	if err != nil {
		return err
	}
	value, _ := callID.CallID()
	if string(value) != info.Key.CallID || !bytes.Equal(from.Value(), info.Remote.Value()) {
		return ErrInvalidDialog
	}
	toAddress, _ := to.Address()
	if err := validateRequestFieldParameters(toAddress.Parameters()); err != nil {
		return errors.Join(ErrInvalidDialog, err)
	}
	toTag, _ := toAddress.Tag()
	local, _ := info.Local.Address()
	if !toAddress.URI().Match(local.URI(), sip.SIPURIMatchOptions{Protocol: true}) ||
		(status != 100 && string(toTag) != info.Key.LocalTag) {
		return ErrInvalidDialog
	}
	if status == 100 || status >= 300 {
		return nil
	}
	contact, err := transaction.Singleton(message, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return err
	}
	if secureContact {
		uri, err := dialog.AddressURI(contact)
		if err != nil || uri.Scheme() != "sips" {
			return fmt.Errorf("%w: establishing response requires a SIPS Contact", ErrInvalidDialogURI)
		}
	}
	if !bytes.Equal(contact.Value(), info.Contact.Value()) || !dialog.MatchesRecordRoutes(message, routes) {
		return ErrInvalidDialog
	}
	return nil
}

func (r *transactionRecord) commitServerDialogResponseLocked(status int) {
	branch := r.dialog
	if branch == nil || branch.initialTx != r {
		return
	}
	e := r.endpoint
	if e.dialogs.ApplyInviteServerResponse(branch, &branch.Branch, status, !e.closing) {
		r.recordDialogTransitionLocked(branch, status)
	}
}

// InviteResponseTemplate owns the response headers from a dialog's inbound
// INVITE. It can prepare responses after receipt returns, as long as
// the originating dialog and transaction are live. It does not retain either
// protocol resource and is safe for concurrent preparation.
type InviteResponseTemplate struct {
	dialog      *dialogRecord
	transaction *transactionRecord
	wire        dialog.InviteResponseTemplate
}

// CaptureInviteResponse copies the headers needed to prepare responses to the
// dialog's original server INVITE or a matched in-dialog INVITE. Capture the
// latter during its associated receive callback. Keep in and d live until
// this call returns.
func (d *Dialog) CaptureInviteResponse(in *ReceiveContext) (*InviteResponseTemplate, error) {
	const op = "capture SIP dialog INVITE response"
	if d == nil || d.record == nil || in == nil || in.message == nil || in.endpoint != d.record.endpoint {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	r.endpoint.mu.Lock()
	initial := r.initialTx
	r.endpoint.mu.Unlock()
	tx, inDialog := initial, false
	var out *SendContext
	var err error
	if in.transaction != nil && in.transaction.record != initial {
		tx, inDialog = in.transaction.record, true
		out, err = r.captureInDialogInvite(in, tx)
	} else {
		out, err = r.prepareInviteResponse(in, 100, "")
	}
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	defer out.Release()
	return &InviteResponseTemplate{dialog: r, transaction: tx, wire: dialog.CaptureInviteResponseTemplate(out.Message(), inDialog)}, nil
}

func (r *dialogRecord) captureInDialogInvite(in *ReceiveContext, tx *transactionRecord) (*SendContext, error) {
	if tx == nil || tx.endpoint != r.endpoint || !tx.IsInviteServer() || in.message.Method().Kind() != sip.MethodInvite {
		return nil, ErrInvalidDialog
	}
	key, err := dialogMessageKey(in.message)
	if err != nil {
		return nil, err
	}
	identity, err := transaction.ServerIdentity(in.message, true)
	if err != nil {
		return nil, err
	}
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	eligible := r.Info.State == DialogConfirmed && r.Info.Key == key &&
		tx.registration.Valid() && tx.dialog == r && tx.Identity.Key == identity.Key && tx.Identity.CSeq == identity.CSeq
	e.mu.Unlock()
	if !eligible {
		return nil, ErrDialogState
	}
	// The 100 form keeps the request's tagged To and optional Timestamp.
	return e.NewResponse(in, 100, "")
}

// Prepare returns an owned and editable response. An empty reason uses the
// status's default phrase. Release the response if it remains unsent.
func (t *InviteResponseTemplate) Prepare(code int, reason string) (*SendContext, error) {
	const op = "prepare captured SIP dialog INVITE response"
	if t == nil || t.dialog == nil {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	out, err := t.prepare(code, reason)
	return out, endpointError(op, "", err)
}

func (t *InviteResponseTemplate) prepare(code int, reason string) (*SendContext, error) {
	r := t.dialog
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	tx, info := t.transaction, r.Info
	inDialog := t.wire.InDialog()
	eligible := info.State != DialogTerminated && tx != nil && tx.registration.Valid() && tx.dialog == r &&
		(!inDialog && r.initialTx == tx || inDialog && info.State == DialogConfirmed)
	var flow webSocketResponseFlow
	if eligible {
		flow = captureWebSocketResponseFlow(tx.server.flow)
	}
	e.mu.Unlock()
	if !eligible {
		return nil, ErrDialogState
	}
	message, err := t.wire.Build(code, reason, info)
	if err != nil {
		return nil, err
	}
	if err := tx.validateDialogInviteResponse(message); err != nil {
		return nil, err
	}
	out := newSendContext(e, message)
	out.shared.webSocketResponse = flow
	out.shared.dialog = r
	if inviteSuccess(code) {
		out.shared.inviteFinalContact = info.Contact
	}
	return out, nil
}
