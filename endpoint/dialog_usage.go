package endpoint

import (
	"math"
	"strings"
	"sync"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// DialogUsageOptions configures the endpoint callbacks for a dialog usage.
type DialogUsageOptions = dialog.UsageOptions[*Dialog, *ReceiveContext, *Transaction, TransactionEvent]

type dialogUsageEntry = dialog.Usage[*Dialog, *ReceiveContext, *Transaction, TransactionEvent]
type dialogUsageSnapshot = dialog.UsageSnapshot[*Dialog, *ReceiveContext, *Transaction, TransactionEvent]

// DialogUsage owns one dialog registration. Do not copy it by value.
type DialogUsage struct {
	once  sync.Once
	hold  *Dialog
	entry *dialogUsageEntry
}

// AddUsage registers the callbacks and holds the dialog until the returned
// registration is released. Equal priorities retain registration order.
// The endpoint's module limit also bounds the registrations on one dialog.
func (d *Dialog) AddUsage(options DialogUsageOptions) (*DialogUsage, error) {
	const op = "register SIP dialog usage"
	if d == nil || d.record == nil {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	entry, err := dialog.PrepareUsage(options)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.closing:
		return nil, endpointError(op, "", ErrEndpointClosed)
	case r.Info.State == DialogTerminated:
		return nil, endpointError(op, "", ErrDialogState)
	case r.usages.Len() >= e.limits.Modules:
		return nil, endpointError(op, "", ErrEndpointCapacity)
	}
	r.usages.Add(entry)
	return &DialogUsage{hold: r.retain("dialog usage"), entry: entry}, nil
}

// Release removes the registration from future callback snapshots and drops
// its dialog hold. It may be called repeatedly, including within a callback.
// Callbacks already in a snapshot can finish after Release.
func (u *DialogUsage) Release() {
	if u == nil {
		return
	}
	u.once.Do(func() {
		if u.hold == nil {
			return
		}
		r := u.hold.record
		e := r.endpoint
		e.mu.Lock()
		r.usages.Remove(u.entry)
		e.mu.Unlock()
		u.hold.Release()
		u.hold, u.entry = nil, nil
	})
}

func (r *dialogRecord) usageSnapshot() dialogUsageSnapshot {
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	return r.usages.Snapshot()
}

func (r *dialogRecord) borrowUsageDialog() *Dialog {
	return &Dialog{record: r}
}

func releaseUsageDialog(borrow *Dialog) { borrow.record = nil }

func (r *dialogRecord) dispatchUsages(in *ReceiveContext, tx *Transaction, entries dialogUsageSnapshot) bool {
	previousDialog, previousTransaction := in.dialog, in.transaction
	in.dialog, in.transaction = r, tx
	defer func() { in.dialog, in.transaction = previousDialog, previousTransaction }()
	return entries.Receive(in.message.Method(), in, r.borrowUsageDialog, releaseUsageDialog)
}

func (r *dialogRecord) notifyUsages(tx *Transaction, event TransactionEvent, filtered dialogUsageSnapshot) {
	func() {
		r.receiveMu.Lock()
		defer r.receiveMu.Unlock()
		r.usageSnapshot().NotifyTransactions(tx, event, false, r.borrowUsageDialog, releaseUsageDialog)
	}()
	filtered.NotifyTransactions(tx, event, true, r.borrowUsageDialog, releaseUsageDialog)
}

// A direct response may notify usages inline. Probe the usage lane before
// admission so another callback on this dialog cannot wait on itself.
func (r *transactionRecord) permitsInlineDialogResponseLocked() bool {
	if !r.dialogUsageOwned {
		return true
	}
	if !r.dialog.receiveMu.TryLock() {
		return false
	}
	r.dialog.receiveMu.Unlock()
	return true
}

// receiveDialogDispatch pins associations for downstream endpoint modules
// after the transaction stage lets an unhandled request continue.
type receiveDialogDispatch struct {
	active      bool
	dialog      *Dialog
	transaction *Transaction
}

func (in *ReceiveContext) associateDispatch(d *dialogRecord, tx *transactionRecord) {
	if !in.dispatch.active {
		return
	}
	in.dispatch.dialog = d.retain("dialog receive dispatch")
	in.dialog = d
	if tx != nil {
		in.dispatch.transaction = tx.retain("dialog receive dispatch")
		in.transaction = tx.borrowed
	}
}

func (e *Endpoint) receiveDialogRequest(in *ReceiveContext, txKey TransactionKey, ack bool, sequence uint32) bool {
	if in.message.Method().Kind() == sip.MethodCancel {
		return false
	}
	key, err := dialogMessageKey(in.message)
	if err != nil {
		return false
	}
	held := e.findDialog(key, "dialog ingress")
	if held == nil {
		return false
	}
	defer held.Release()
	d := held.record
	if ack {
		return d.receiveDialogACK(in, key, txKey, sequence)
	}
	return d.receiveDialogOrdinary(in, key, txKey)
}

func (d *dialogRecord) receiveDialogOrdinary(in *ReceiveContext, key DialogKey, txKey TransactionKey) bool {
	method := in.message.Method()
	invite := method.Kind() == sip.MethodInvite
	identity, err := transaction.ServerIdentity(in.message, invite)
	if err != nil {
		return false
	}
	e := d.endpoint
	d.receiveMu.Lock()
	locked := true
	defer func() {
		if locked {
			d.receiveMu.Unlock()
		}
	}()
	e.mu.Lock()
	if e.closing || e.dialogs.Find(key) != d ||
		(d.Info.State != DialogConfirmed && d.Info.State != DialogEarly) {
		e.mu.Unlock()
		return false
	}
	if e.transactions.Find(txKey) != nil {
		// A concurrent input installed this transaction after the original
		// lookup. Let it process the duplicate without holding the dialog lane.
		e.mu.Unlock()
		d.receiveMu.Unlock()
		locked = false
		return e.receiveRegisteredTransaction(in, txKey, false, 0)
	}
	lower := d.CompareRemote(identity.CSeq) < 0
	managedInvite := invite && !lower && d.Info.State == DialogConfirmed && d.usages.ManagesReinvite()
	ordinaryUsage := d.usages.Handles(method, d.Info.State)
	if !lower {
		d.confirmIncomingDialogTargetLocked(in.message.RequestURI())
	}
	if !lower && !ordinaryUsage {
		// Keep the existing endpoint response APIs usable when no usage
		// needs a transaction before ordinary module dispatch.
		var observers dialogUsageSnapshot
		if d.CompareRemote(identity.CSeq) > 0 {
			observers = d.usages.RequestObservers(d.Info.State)
		}
		d.AdvanceRemote(identity.CSeq)
		e.mu.Unlock()
		in.associateDispatch(d, nil)
		d.receiveMu.Unlock()
		locked = false
		observers.ObserveRequest(in, d.borrowUsageDialog, releaseUsageDialog)
		return false
	}
	var tx *Transaction
	if !invite || e.transactionTimers.T1 <= math.MaxInt64/64 {
		tx, _ = e.registerTransactionLocked(identity, nil, nil)
	}
	if tx == nil {
		d.AdvanceRemote(identity.CSeq)
		e.mu.Unlock()
		d.receiveMu.Unlock()
		locked = false
		// The usage callback requires a transaction. Report local
		// overload through the normal response route if it is available.
		status := 503
		if lower {
			status = 500
		}
		_, _, _ = e.Respond(e.statelessContext, in, status, "", nil, nil, ResponseSendOptions{}, nil)
		return true
	}
	defer tx.Release()
	r := tx.record
	r.attachServerDialogLocked(d, "server transaction dialog")
	if !lower && (invite || r.isDialogNonInviteRefresh()) {
		target, _ := dialog.RefreshTarget(in.message)
		r.captureDialogServerTargetLocked(target, in.message.RequestURI().Scheme() == "sips")
	}
	lane := r.claimEventLaneLocked()
	defer r.releaseEventLane(lane)
	begun := false
	defer func() {
		if !begun {
			r.retireInLane(TransactionLocalTermination, 0, nil)
		}
	}()
	if invite {
		// Reject an obsolete INVITE with the required final directly.
		r.inviteServer.options.EarlyResponseGuaranteed = lower
		r.inviteServer.managed = managedInvite
		if !lower && !managedInvite {
			e.mu.Unlock()
			d.receiveMu.Unlock()
			locked = false
			// The transport may run transmit hooks. Keep the transaction
			// lane claimed so the request stays Null and completion waits
			// for the initial Trying event.
			r.prepareInviteServer(in)
			d.receiveMu.Lock()
			locked = true
			e.mu.Lock()
			if e.closing || e.dialogs.Find(key) != d {
				e.mu.Unlock()
				return true
			}
			// A request handled during the send may have advanced CSeq.
			lower = d.CompareRemote(identity.CSeq) < 0
		}
	} else {
		r.server.suppressTrying = lower
	}
	observe := !lower && d.CompareRemote(identity.CSeq) > 0
	d.AdvanceRemote(identity.CSeq)
	entries := d.usages.InState(d.Info.State)
	e.mu.Unlock()

	// A managed re-INVITE must reserve its application exchange and CANCEL
	// membership in Receive before beginInviteServer emits automatic Trying.
	handled := lower || d.dispatchUsages(in, r.borrowed, entries)
	d.receiveMu.Unlock()
	locked = false
	if observe {
		entries.ObserveRequest(in, d.borrowUsageDialog, releaseUsageDialog)
	}

	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return true
	}
	if lower {
		r.owner = r.rejectDialogSequence
	} else {
		filtered := entries.FilteredTransactions(method)
		r.owner = func(tx *Transaction, event TransactionEvent) {
			d.notifyUsages(tx, event, filtered)
		}
		r.dialogUsageOwned = true
	}
	event := r.beginReceiveLocked(in)
	begun = true
	e.mu.Unlock()
	r.deliverReceiveInLane(event)
	if !handled {
		in.associateDispatch(d, r)
	}
	return handled
}

func (r *transactionRecord) rejectDialogSequence(tx *Transaction, event TransactionEvent) {
	switch {
	case event.Kind == TransactionReceive && event.Previous == TransactionNull:
		out, err := r.endpoint.NewResponse(event.Receive, 500, "")
		if err == nil {
			if r.IsInviteServer() {
				_, _, err = tx.SendInviteResponse(r.endpoint.statelessContext, out)
			} else {
				_, _, err = tx.SendResponse(r.endpoint.statelessContext, out)
			}
		}
		if err != nil {
			out.Release()
			r.queueSequenceRejectionRetirement(err)
		}
	case event.Kind == TransactionTransportFailure:
		r.queueSequenceRejectionRetirement(event.Err)
	}
}

func (r *transactionRecord) queueSequenceRejectionRetirement(err error) {
	r.queueProtocolAction(func() { r.retireInLane(TransactionTransportFailure, 500, err) }, nil)
}

func (d *dialogRecord) receiveDialogACK(in *ReceiveContext, key DialogKey, txKey TransactionKey, sequence uint32) bool {
	e := d.endpoint
	e.mu.Lock()
	if e.closing || e.dialogs.Find(key) != d || d.Info.State != DialogConfirmed {
		e.mu.Unlock()
		return false
	}
	// The merge index includes tagged INVITE requests. Use the exact dialog
	// association as well, since the index folds the From tag.
	merge := transactionMergeKey{FromTag: strings.ToLower(key.RemoteTag), CallID: key.CallID, Method: "INVITE", CSeq: sequence}
	candidates := e.transactions.Related(merge)
	related, ambiguous := d.matchingDialogACKLocked(candidates, txKey, false)
	pending := false
	if related == nil && !ambiguous && in.transport != nil && responseNetworkTransport(in.transport.Info().Type) {
		// A UDP peer can ACK once the final has crossed write admission,
		// before the local owner publishes Accepted. Never wait here for a
		// loop receive, which can run synchronously inside a transaction lane.
		related, ambiguous = d.matchingDialogACKLocked(candidates, txKey, true)
		pending = related != nil && !ambiguous
	}
	var tx *Transaction
	if related != nil && !ambiguous {
		tx = related.retain("dialog success ACK")
	}
	var rejected *Transaction
	if pending && tx != nil && (related.waitEventLaneLocked() != nil || related.Phase.State != TransactionAccepted) {
		rejected, tx = tx, nil
	}
	if tx != nil {
		d.confirmIncomingDialogTargetLocked(in.message.RequestURI())
	}
	e.mu.Unlock()
	rejected.Release()
	defer tx.Release()
	var record *transactionRecord
	var borrow *Transaction
	if tx != nil {
		record, borrow = tx.record, tx.record.borrowed
	}
	d.observeDialogACK(in, borrow)
	handled := func() bool {
		d.receiveMu.Lock()
		defer d.receiveMu.Unlock()
		return d.dispatchUsages(in, borrow, d.usageSnapshot())
	}()
	if record != nil {
		// Usages received the ACK already. The original INVITE may have
		// expired concurrently, in which case there is no further state to
		// notify.
		_ = record.feedInviteServerACK(in)
	}
	if !handled {
		in.associateDispatch(d, record)
	}
	return handled
}

func (d *dialogRecord) matchingDialogACKLocked(candidates []*transactionRecord, key TransactionKey, pending bool) (*transactionRecord, bool) {
	var related *transactionRecord
	ambiguous := false
	for _, r := range candidates {
		if r.dialog != d {
			continue
		}
		if pending {
			if d.initialTx == r || !r.inviteServer.activeFinalAdmitted || !inviteSuccess(r.inviteServer.activeStatus) ||
				(r.Phase.State != TransactionTrying && r.Phase.State != TransactionProceeding) {
				continue
			}
		} else if r.Phase.State != TransactionAccepted {
			continue
		}
		if r.Identity.Key == key {
			return r, false
		}
		ambiguous = related != nil
		related = r
	}
	return related, ambiguous
}

func (d *dialogRecord) observeDialogACK(in *ReceiveContext, tx *Transaction) {
	previousDialog, previousTransaction := in.dialog, in.transaction
	in.dialog, in.transaction = d, tx
	defer func() { in.dialog, in.transaction = previousDialog, previousTransaction }()
	d.usageSnapshot().ObserveACK(in, d.borrowUsageDialog, releaseUsageDialog)
}
