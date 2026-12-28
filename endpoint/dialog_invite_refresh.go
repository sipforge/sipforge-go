package endpoint

import (
	"bytes"
	"errors"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

type dialogServerRefresh struct {
	target                       *sip.URI
	local                        sip.Header
	charge                       int
	reserved                     int
	err                          error
	captured                     bool
	secure                       bool
	admitted                     bool
	localUpdateContactGeneration uint64
}

type dialogClientRefresh struct {
	local    sip.Header
	reserved int
}

func (r *transactionRecord) isDialogUpdate() bool {
	return r.dialog != nil && r.Identity.Key.Method() == "UPDATE"
}

func (r *transactionRecord) isDialogSubscriptionRefresh() bool {
	return r.dialog != nil && !r.initialSubscribe && subscriptionTransactionMethod(r.Identity.Key.Method())
}

func subscriptionTransactionMethod(method string) bool {
	return method == "SUBSCRIBE" || method == "NOTIFY"
}

func (r *transactionRecord) isDialogNonInviteRefresh() bool {
	return r.isDialogUpdate() || r.isDialogSubscriptionRefresh()
}

func (r *transactionRecord) dialogClientRefreshGuards(out *SendContext, guards transactionSendGuards, destination **sip.URI) transactionSendGuards {
	e := r.endpoint
	e.mu.Lock()
	inDialog := r.dialog != nil && r.dialog.initialTx != r && !r.initialSubscribe
	refresh := inDialog && (r.isDialogNonInviteRefresh() || (r.IsInviteClient() && r.dialog.Info.State == DialogConfirmed))
	e.mu.Unlock()
	if !inDialog {
		return guards
	}
	var local sip.Header
	checkWire, admitLocked := guards.wire, guards.admitLocked
	guards.wire = func(wire []byte) error {
		if checkWire != nil {
			if err := checkWire(wire); err != nil {
				return err
			}
		}
		encoded, err := sip.Parse(wire)
		if err != nil {
			return errors.Join(ErrInvalidTransaction, err)
		}
		*destination = encoded.RequestURI()
		if rewrite := out.shared.strictRoute.Rewrite(); rewrite != nil {
			*destination = nil
			if rewrite.Intact() {
				// Strict routing places the actual remote target in the
				// final Route row rather than the wire Request-URI.
				*destination = dialog.StrictRequestTarget(encoded)
			}
		}
		if refresh {
			contact, target, err := dialog.RefreshContact(encoded, true)
			if err != nil {
				return errors.Join(ErrInvalidDialogURI, err)
			}
			if encoded.RequiresSecureRoute() && target.Scheme() != "sips" {
				return dialogInviteContactSchemeError("sips")
			}
			local = contact.Clone()
		}
		return nil
	}
	if refresh {
		guards.admitLocked = func() error {
			if !r.dialogLocalContactAllowedLocked(local) {
				return dialogInviteContactSchemeError("sips")
			}
			charge := dialogContactBytes(local)
			if charge > e.limits.DialogBytes-e.dialogs.Bytes() {
				return ErrEndpointCapacity
			}
			if admitLocked != nil {
				if err := admitLocked(); err != nil {
					return err
				}
			}
			r.clientRefresh = dialogClientRefresh{local: local, reserved: charge}
			e.dialogs.Charge(charge)
			r.rememberDialogRefreshLocked()
			return nil
		}
	}
	return guards
}

func dialogContactBytes(local sip.Header) int {
	return len(local.WireName()) + len(local.Value())
}

func (r *transactionRecord) releaseDialogClientRefreshLocked() sip.Header {
	local := r.clientRefresh.local
	r.endpoint.dialogs.Charge(-r.clientRefresh.reserved)
	r.clientRefresh = dialogClientRefresh{}
	if r.dialog != nil {
		r.dialog.refreshes.Forget(r)
	}
	return local
}

func (r *transactionRecord) captureDialogServerRefresh(in *ReceiveContext) {
	if !r.IsInviteServer() && !r.isDialogNonInviteRefresh() {
		return
	}
	target, _ := dialog.RefreshTarget(in.message)
	secure := in.message.RequestURI().Scheme() == "sips"
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	r.captureDialogServerTargetLocked(target, secure)
}

func (r *transactionRecord) captureDialogServerTargetLocked(target *sip.URI, secure bool) {
	d, refresh := r.dialog, &r.serverRefresh
	if refresh.captured || !r.canCommitDialogRefreshLocked(d) {
		return
	}
	refresh.captured, refresh.secure = true, secure
	if r.IsInviteServer() && secure {
		r.inviteServer.secureContact = true
	}
	if target == nil || (secure && target.Scheme() != "sips") || !r.canCommitDialogTargetLocked(d, target) {
		return
	}
	e := r.endpoint
	charge, err := dialog.CountTargetBytes(target, e.limits.TransactionBytes-e.transactions.Bytes())
	err = dialogAdmissionError(err)
	if err != nil {
		refresh.err = err
		return
	}
	e.transactions.Charge(charge)
	refresh.target, refresh.charge = target, charge
	r.rememberDialogRefreshLocked()
}

func (r *transactionRecord) rememberDialogRefreshLocked() {
	if r.isDialogSubscriptionRefresh() {
		// Subscription refreshes take effect only after a successful final.
		return
	}
	r.dialog.refreshes.Track(r, r.Identity.CSeq)
}

func (r *transactionRecord) reserveDialogServerRefreshLocked(local sip.Header) error {
	refresh := &r.serverRefresh
	d := r.dialog
	if !r.dialogLocalContactAllowedLocked(local) {
		return dialogInviteContactSchemeError("sips")
	}
	if !r.canCommitDialogRefreshLocked(d) {
		return nil
	}
	if refresh.err != nil {
		return refresh.err
	}
	e := r.endpoint
	room := e.limits.DialogBytes - e.dialogs.Bytes()
	charge := 0
	if r.canCommitDialogTargetLocked(d, refresh.target) {
		charge = refresh.charge
	}
	localCharge := dialogContactBytes(local)
	if charge > room || localCharge > room-charge {
		return ErrEndpointCapacity
	}
	refresh.local, refresh.reserved, refresh.admitted = local, charge+localCharge, true
	refresh.localUpdateContactGeneration = d.refreshes.LocalContactGeneration()
	e.dialogs.Charge(refresh.reserved)
	return nil
}

func (r *transactionRecord) releaseDialogServerRefreshReservationLocked() {
	refresh := &r.serverRefresh
	r.endpoint.dialogs.Charge(-refresh.reserved)
	refresh.reserved, refresh.admitted = 0, false
	refresh.local = sip.Header{}
}

func (r *transactionRecord) releaseDialogServerRefreshLocked() {
	r.releaseDialogServerRefreshReservationLocked()
	r.endpoint.transactions.Charge(-r.serverRefresh.charge)
	r.serverRefresh = dialogServerRefresh{}
	if r.dialog != nil {
		r.dialog.refreshes.Forget(r)
	}
}

func (r *transactionRecord) commitDialogServerRefreshLocked() {
	local := r.serverRefresh.local
	if r.dialog != nil && r.serverRefresh.localUpdateContactGeneration != r.dialog.refreshes.LocalContactGeneration() {
		// The response crossed admission before a newer local refresh.
		// Its delayed write completion cannot restore the old Contact.
		local = sip.Header{}
	}
	r.releaseDialogServerRefreshReservationLocked()
	r.commitDialogServerTargetLocked(local)
}

func (r *transactionRecord) commitDialogServerTargetLocked(local sip.Header) {
	d, refresh := r.dialog, &r.serverRefresh
	target := refresh.target
	if err := r.commitDialogRefreshLocked(d, target, local); err == nil && r.canCommitDialogTargetLocked(d, target) {
		r.endpoint.transactions.Charge(-refresh.charge)
		refresh.target, refresh.charge = nil, 0
		d.refreshes.Forget(r)
	}
}

func (r *transactionRecord) canCommitDialogRefreshLocked(d *dialogRecord) bool {
	if r.endpoint.closing || d == nil || d.initialTx == r ||
		!dialog.CanRefresh(d.Info.State, r.isDialogNonInviteRefresh()) {
		return false
	}
	return d.Sequences.Target(r.Identity.Key.Role()).Allows(r.Identity.CSeq, r.resource.Generation())
}

func (r *transactionRecord) canCommitDialogTargetLocked(d *dialogRecord, target *sip.URI) bool {
	return target != nil && r.canCommitDialogRefreshLocked(d) &&
		dialog.AllowsRefreshTarget(d.Info, target)
}

func (r *transactionRecord) dialogLocalContactAllowedLocked(local sip.Header) bool {
	// This predicate may be used for a missing Contact before refresh
	// admission checks whether a dialog association still exists.
	if _, ok := local.Address(); !ok {
		return true
	}
	return dialog.AllowsRefreshContact(r.dialog.Info, local, r.serverRefresh.secure)
}

func (r *transactionRecord) commitInviteRefreshLocked(target *sip.URI, local sip.Header) {
	// A refresh over budget leaves the previous dialog snapshot in place.
	// It does not undo the received final response.
	_ = r.commitDialogRefreshLocked(r.dialog, target, local)
}

func (r *transactionRecord) commitDialogRefreshLocked(d *dialogRecord, target *sip.URI, local sip.Header) error {
	if !r.canCommitDialogRefreshLocked(d) {
		return nil
	}
	if !r.canCommitDialogTargetLocked(d, target) {
		target = nil
	}
	if local.Type() != sip.HeaderInvalid && !r.dialogLocalContactAllowedLocked(local) {
		local = sip.Header{}
	}
	if target == nil && local.Type() == sip.HeaderInvalid {
		return nil
	}
	info, updateLocalContact := dialog.ProjectRefresh(d.Info, target, local, r.isDialogNonInviteRefresh())
	err := d.setInfoLocked(info)
	if errors.Is(err, ErrEndpointCapacity) && r.Identity.Key.Role() == TransactionClient && target != nil && local.Type() != sip.HeaderInvalid {
		// The peer's optional Contact can exceed the remaining target
		// budget. Preserve progress of the previously reserved local one.
		target = nil
		info.Target = d.Info.Target
		err = d.setInfoLocked(info)
	}
	if err == nil {
		if updateLocalContact {
			d.refreshes.AdvanceLocalContact()
		}
		d.Sequences.Target(r.Identity.Key.Role()).Record(r.Identity.CSeq, r.resource.Generation(), target != nil)
	}
	return err
}

func (d *dialogRecord) confirmIncomingDialogTargetLocked(target *sip.URI) {
	best := d.refreshes.Latest(func(pending *transactionRecord) bool {
		if pending.Identity.Key.Role() != TransactionClient || !pending.registration.Valid() ||
			!pending.canCommitDialogRefreshLocked(d) {
			return false
		}
		contact, _ := pending.clientRefresh.local.Address()
		return target.Match(contact.URI(), sip.SIPURIMatchOptions{Protocol: true})
	})
	if best != nil {
		local := best.releaseDialogClientRefreshLocked()
		_ = best.commitDialogRefreshLocked(d, nil, local)
	}
}

func (r *transactionRecord) confirmDialogRequestTarget(target *sip.URI) {
	if target == nil {
		return
	}
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	d := r.dialog
	if d == nil || !r.registration.Valid() {
		return
	}
	best := d.refreshes.Latest(func(pending *transactionRecord) bool {
		return pending.Identity.Key.Role() == TransactionServer && pending.registration.Valid() &&
			pending.canCommitDialogTargetLocked(d, pending.serverRefresh.target) &&
			target.Match(pending.serverRefresh.target, sip.SIPURIMatchOptions{Protocol: true})
	})
	if best != nil {
		best.commitDialogServerTargetLocked(sip.Header{})
	}
}

// ApplyReliableInviteResponse applies target-refresh evidence from a negotiated
// 101–199 response to tx on this exact dialog branch. The INVITE usage must
// establish the RFC 3262 sequence and call this in RSeq order before routing
// PRACK. The message is borrowed only for this call. A missing Contact leaves
// the peer target unchanged. A malformed or insecure Contact returns an error.
func (d *Dialog) ApplyReliableInviteResponse(tx *Transaction, message MessageView) error {
	const op = "apply reliable SIP INVITE response target"
	if d == nil || d.record == nil || tx == nil || tx.record == nil || message == nil || !tx.record.IsInviteClient() {
		return endpointError(op, "", ErrInvalidDialog)
	}
	m, ok := message.(*sip.Message)
	if !ok {
		var err error
		m, err = message.Clone()
		if err != nil {
			return endpointError(op, "", err)
		}
	}
	if m == nil || m.IsRequest() || dialog.ReliableRefreshSequence(m) == 0 {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	key, _, sequence, err := dialog.InviteIdentity(m)
	if err != nil {
		return endpointError(op, "", err)
	}
	wireKey, err := transaction.WireKey(m)
	r, branch := tx.record, d.record
	if err != nil || r.endpoint != branch.endpoint || wireKey != r.Identity.Key || sequence != r.Identity.CSeq {
		return endpointError(op, "", ErrInvalidTransaction)
	}
	target, contactErr := dialog.RefreshTarget(m)
	e := branch.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	initial := r.dialog != nil && r.dialog.initialTx == r
	if !r.registration.Valid() || branch.Info.Key != key ||
		(!r.Phase.AwaitingClientResponse() &&
			(!initial || r.Phase.State != TransactionAccepted || branch.Info.State != DialogEarly)) ||
		(r.dialog != branch && (!initial || r.inviteDialogBranchLocked(key) != branch)) ||
		(branch.Info.State != DialogEarly && branch.Info.State != DialogConfirmed) {
		return endpointError(op, "", ErrDialogState)
	}
	if target != nil && !dialog.AllowsRefreshTarget(branch.Info, target) {
		target = nil
		contactErr = dialogInviteContactSchemeError("sips")
	}
	if initial {
		// The INVITE usage admits each negotiated RSeq once and in order.
		// Contact from that response leaves the existing route set intact.
		if branch.Info.State == DialogEarly && target != nil {
			info := branch.Info
			info.Target = target
			err = branch.setInfoLocked(info)
		}
	} else {
		local := r.releaseDialogClientRefreshLocked()
		err = r.commitDialogRefreshLocked(branch, target, local)
	}
	return endpointError(op, "", errors.Join(contactErr, err))
}

// An INVITE final prepared before UPDATE can still carry the previous
// local Contact. Replace the builder's untouched value before transmit hooks.
// Admission checks the encoded Contact against the live dialog afterward.
func (r *transactionRecord) updatePreparedInviteFinalContact(out *SendContext) error {
	prepared := out.shared.inviteFinalContact
	message := out.Message()
	if prepared.Type() == sip.HeaderInvalid || !inviteSuccess(message.StatusCode()) {
		return nil
	}
	e := r.endpoint
	e.mu.Lock()
	d := r.dialog
	if d == nil || (d.initialTx != r && (r.Phase.State == TransactionAccepted || !r.inviteLocalContactUpdatedLocked())) {
		e.mu.Unlock()
		return nil
	}
	current := d.Info.Contact
	e.mu.Unlock()
	if bytes.Equal(prepared.Value(), current.Value()) {
		return nil
	}
	actual, err := transaction.Singleton(message, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual.Value(), prepared.Value()) {
		return nil
	}
	index, _, _ := message.FindHeaderByName([]byte("Contact"), []byte("m"), 0)
	if err := message.ReplaceHeader(index, current); err != nil {
		return err
	}
	out.shared.inviteFinalContact = current
	return nil
}

func (r *transactionRecord) inviteLocalContactUpdatedLocked() bool {
	return r.dialog != nil && r.dialog.refreshes.LocalContactGeneration() != r.inviteServer.localUpdateContactGeneration
}
