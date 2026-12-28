package endpoint

import (
	"errors"
	"sync"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidDialog indicates an invalid or conflicting dialog identity.
	ErrInvalidDialog = dialog.ErrInvalid
	// ErrDialogState indicates that a dialog cannot perform the operation in its current state.
	ErrDialogState = dialog.ErrState
	// ErrInvalidDialogURI indicates a missing or invalid ordinary SIP or SIPS dialog URI.
	ErrInvalidDialogURI = dialog.ErrInvalidURI
)

// DialogKey identifies one branch using exact, case-sensitive strings.
type DialogKey = dialog.Key

// DialogState describes the establishment of a branch on its endpoint.
type DialogState = dialog.State

const (
	DialogInitial    = dialog.Initial
	DialogEarly      = dialog.Early
	DialogConfirmed  = dialog.Confirmed
	DialogTerminated = dialog.Terminated
)

// DialogInfo is an independently owned snapshot of one dialog branch.
type DialogInfo = dialog.Info

// Dialog is a handle to one branch. Do not copy it by value. Owned handles
// must be released. Serialize Release with other operations on that handle.
// A retained handle can read its snapshot after lookup retirement or endpoint
// shutdown.
type Dialog struct {
	record *dialogRecord
	ref    lifetime.Ref
}

// The endpoint mutex protects mutable record and registry state. Only owning
// handles and associated transactions retain resource. The index borrows it.
type dialogRecord struct {
	dialog.Branch
	dialog.Sequences
	endpoint *Endpoint
	resource lifetime.Resource

	activity    dialog.Activity
	refer       dialog.ReferSequences
	refreshes   dialog.RefreshSet[*transactionRecord]
	initialTx   *transactionRecord
	onFork      func(*Dialog, *ReceiveContext)
	onEarlyFork func(*Dialog, *ReceiveContext)
	serverRR    []sip.Header

	receiveMu    sync.Mutex
	usages       dialog.UsageSet[*Dialog, *ReceiveContext, *Transaction, TransactionEvent]
	boundUDP     *Transport
	viaTransport *transportState
	viaSentBy    PublishedAddress
	remoteCaps   dialog.Capabilities
}

type dialogRegistry = dialog.Registry[*dialogRecord]

// Endpoint returns the endpoint that owns the dialog, or nil for a nil or
// released dialog. The returned pointer grants no ownership of its lifetime.
func (d *Dialog) Endpoint() *Endpoint {
	if d == nil || d.record == nil {
		return nil
	}
	return d.record.endpoint
}

// Info returns a snapshot with independent header and URI storage. A nil or
// released handle returns the zero snapshot.
func (d *Dialog) Info() DialogInfo {
	if d == nil || d.record == nil {
		return DialogInfo{}
	}
	r := d.record
	r.endpoint.mu.Lock()
	info := r.Info
	r.endpoint.mu.Unlock()
	// A record commits replacement snapshots without editing their storage.
	return info.Clone()
}

// Retain acquires another independently releasable handle. A nil or released
// handle returns nil.
func (d *Dialog) Retain() *Dialog {
	if d == nil || d.record == nil {
		return nil
	}
	return d.record.retain("caller")
}

func (r *dialogRecord) retain(owner string) *Dialog {
	ref, ok := r.resource.Retain(owner)
	if !ok {
		return nil
	}
	return &Dialog{record: r, ref: ref}
}

// Release drops one owned dialog reference. A borrowed handle has no release
// obligation. The final reference releases the record's registry charge.
func (d *Dialog) Release() {
	if d == nil || !d.ref.Valid() {
		return
	}
	d.ref.Release()
	d.record = nil
	if !d.ref.IsTracked() {
		d.ref = lifetime.Ref{}
	}
}

// FindDialog acquires an owned handle for a live complete identity. Release
// the returned handle after use. An unmatched key or closed endpoint returns nil.
func (e *Endpoint) FindDialog(key DialogKey) *Dialog {
	return e.findDialog(key, "caller")
}

// WithDialog calls use outside the registry lock with a protected borrow.
// Call Retain while in use to keep an independent handle. WithDialog returns
// false without invoking use when no live branch matches or use is nil.
func (e *Endpoint) WithDialog(key DialogKey, use func(*Dialog)) bool {
	if use == nil {
		return false
	}
	held := e.findDialog(key, "scoped lookup")
	if held == nil {
		return false
	}
	defer held.Release()
	borrowed := &Dialog{record: held.record}
	defer func() { borrowed.record = nil }()
	use(borrowed)
	return true
}

func (e *Endpoint) findDialog(key DialogKey, owner string) *Dialog {
	if e == nil || !key.Complete() {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil
	}
	if record := e.dialogs.Find(key); record != nil {
		return record.retain(owner)
	}
	return nil
}

// registerDialogLocked adopts info's independently owned storage on success.
// extraBytes accounts for additional storage owned for the record's lifetime.
func (e *Endpoint) registerDialogLocked(info DialogInfo, extraBytes int) (*Dialog, error) {
	switch {
	case e.done == nil || e.closing:
		return nil, ErrEndpointClosed
	case !e.transactions.enabled:
		return nil, ErrTransactionsDisabled
	}
	r := &dialogRecord{endpoint: e}
	generation, err := e.dialogs.Admit(r, &r.Branch, info, extraBytes, e.limits.Dialogs, e.limits.DialogBytes)
	if err != nil {
		return nil, dialogAdmissionError(err)
	}
	r.resource.Init(e.references, "dialog", generation)
	r.resource.AddCleanup(r.finish)
	return r.retain("caller"), nil
}

// setInfoLocked adopts owned fields on success. A capacity or identity
// failure leaves the prior snapshot, charge and registry index intact.
func (r *dialogRecord) setInfoLocked(info DialogInfo) error {
	e := r.endpoint
	if e.closing {
		return ErrEndpointClosed
	}
	return dialogAdmissionError(e.dialogs.Replace(r, &r.Branch, info, e.limits.DialogBytes))
}

func (r *dialogRecord) terminateLocked() {
	e := r.endpoint
	e.dialogs.Terminate(r, &r.Branch, !e.closing)
}

func dialogAdmissionError(err error) error {
	if errors.Is(err, dialog.ErrCapacity) {
		return ErrEndpointCapacity
	}
	return err
}

// acceptInviteBYEResponseLocked marks the INVITE usage when the application
// accepts a BYE with a response for this dialog. The caller has checked CSeq.
func (r *dialogRecord) acceptInviteBYEResponseLocked(response *sip.Message) {
	if r != nil {
		r.activity.AcceptBYEResponse(r.Info.Key, response)
	}
}

func (r *dialogRecord) finish() {
	e := r.endpoint
	e.mu.Lock()
	e.dialogs.Release(r, &r.Branch)
	r.initialTx, r.onFork, r.onEarlyFork, r.serverRR = nil, nil, nil, nil
	bound := r.boundUDP
	r.boundUDP, r.viaTransport = nil, nil
	r.viaSentBy, r.remoteCaps = PublishedAddress{}, dialog.Capabilities{}
	r.usages.Clear()
	e.mu.Unlock()
	if bound != nil {
		bound.Release()
	}
}
