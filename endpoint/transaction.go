package endpoint

import (
	"errors"
	"math"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

var (
	// ErrTransactionsDisabled indicates that the transaction service was
	// omitted from the endpoint configuration.
	ErrTransactionsDisabled = errors.New("SIP transactions are disabled")
	// ErrInvalidTransaction identifies invalid message identity or a handle
	// from an unrelated endpoint.
	ErrInvalidTransaction = transaction.ErrInvalid
	// ErrTransactionExists indicates an already registered wire identity.
	ErrTransactionExists = errors.New("SIP transaction already exists")
	// ErrTransactionState indicates that a transaction cannot accept the operation.
	ErrTransactionState = errors.New("SIP transaction is unavailable in its current state")
)

// TransactionRole identifies the direction of a transaction.
type TransactionRole = transaction.Role

const (
	TransactionClient = transaction.ClientRole
	TransactionServer = transaction.ServerRole
)

// TransactionState describes the observable phase of a registered or retained
// transaction.
type TransactionState = transaction.State

const (
	TransactionNull       = transaction.Null
	TransactionTrying     = transaction.Trying
	TransactionTerminated = transaction.Terminated
	TransactionDestroyed  = transaction.Destroyed
	TransactionCalling    = transaction.Calling
	TransactionProceeding = transaction.Proceeding
	TransactionCompleted  = transaction.Completed
	TransactionAccepted   = transaction.Accepted
	TransactionConfirmed  = transaction.Confirmed
)

// TransactionEventKind identifies what triggered an owner notification.
type TransactionEventKind = transaction.EventKind

const (
	TransactionReceive          = transaction.Receive
	TransactionLocalTermination = transaction.LocalTermination
	TransactionTimerTermination = transaction.TimerTermination
	TransactionEndpointShutdown = transaction.EndpointShutdown
	TransactionTransmit         = transaction.Transmit
	TransactionProtocolTimer    = transaction.ProtocolTimer
	TransactionTransportFailure = transaction.TransportFailure
)

// TransactionEvent reports a transition or matched receive. Receive borrows
// the associated input only during the owner callback. StatusCode carries the
// sent or received response status, or a local termination status. Err
// identifies a local transport failure, timeout or capacity outcome. For
// failed server responses, AttemptedStatusCode identifies the response that
// failed while StatusCode retains the transaction's previous status.
// TransmittedAt records the successful write time of a server response.
// It is zero when an INVITE response's transmit event publishes stream
// admission before the pending write has completed.
type TransactionEvent struct {
	Kind                TransactionEventKind
	Previous            TransactionState
	State               TransactionState
	StatusCode          int
	AttemptedStatusCode int
	Receive             *ReceiveContext
	Err                 error
	TransmittedAt       time.Time
}

// TransactionHandler receives ordered events for one transaction. Events from
// independent transactions may overlap. The transaction argument is borrowed.
// Inspect or retain it during the callback. Call endpoint Close and synchronous
// state transitions of this transaction outside the callback. To redispatch
// a cloned matching receive synchronously, resume after the transaction stage.
type TransactionHandler func(*Transaction, TransactionEvent)

// TransactionInfo is a value snapshot of transaction identity and state.
// Method is an immutable SIP method. Key can be used after the handle is gone.
type TransactionInfo = transaction.Info

// Transaction is an endpoint transaction handle. Do not copy it by value.
// Independently retained handles may be inspected concurrently. Serialize
// Release with other operations on the same handle.
type Transaction struct {
	record *transactionRecord
	ref    lifetime.Ref
}

// Changes to live state and its indexes use Endpoint.mu. Identity and
// endpoint remain immutable for the life of the record.
type transactionRecord struct {
	transaction.Transaction
	endpoint         *Endpoint
	statefulOwned    bool // Set before the registration becomes visible.
	resource         lifetime.Resource
	registration     lifetime.Ref
	borrowed         *Transaction
	owner            TransactionHandler
	outerEventLane   *transactionRecord // Synchronous lane owner, when nested.
	afterEventLane   func()
	retirement       scheduler.Entry
	timerProfile     TransactionTimers
	protocolTimer    scheduler.Entry
	inviteRetirement bool
	dialog           *dialogRecord
	dialogHold       *Dialog
	dialogUsageOwned bool
	initialSubscribe bool // Set before the registration becomes visible.
	clientRefresh    dialogClientRefresh
	serverRefresh    dialogServerRefresh
	dialogForks      []*Dialog
	dialogVia        PublishedAddress
	forwardResponse  forwardResponseMatch
	acceptResponse   func(*sip.Message) bool
	client           nonInviteClientState
	invite           inviteClientState
	inviteServer     inviteServerState
	server           nonInviteServerState
	diagnostics      *transactionDiagnostics // Owned by the event lane.
	childDiagnostics *transactionDiagnostics // A child lane may publish here under Endpoint.mu.
}

type transactionRegistry struct {
	transaction.Registry[*transactionRecord]
	enabled   bool
	callbacks int
}

// NewClientTransaction registers an ordinary unsent request and returns an
// owned transaction handle. It prepares the top Via branch while leaving the
// send reference with the caller. Serialize access to out during preparation.
func (e *Endpoint) NewClientTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error) {
	const op = "register SIP client transaction"
	tx, err := e.newClientTransaction(out, owner, false)
	return tx, endpointError(op, "", err)
}

// NewInviteClientTransaction registers an unsent INVITE in Null and returns
// an owned transaction. It prepares the top Via branch while leaving out
// with the caller. Serialize access to out during preparation.
func (e *Endpoint) NewInviteClientTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error) {
	const op = "register SIP INVITE client transaction"
	tx, err := e.newClientTransaction(out, owner, true)
	return tx, endpointError(op, "", err)
}

func (e *Endpoint) newClientTransaction(out *SendContext, owner TransactionHandler, invite bool) (*Transaction, error) {
	if !out.live() || !out.ref.Valid() || out.view != nil || out.isDerivedCancel() || out.isDialogSuccessACK() || out.isRegistrationRequest() {
		return nil, ErrInvalidTransaction
	}
	if forward := out.shared.forwardRequest; forward != nil && forward.endpoint != e {
		return nil, ErrInvalidTransaction
	}
	message := out.Message()
	if invite && message.Method().Kind() != sip.MethodInvite {
		return nil, ErrInvalidTransaction
	}
	identity, stageVia, err := clientTransactionIdentityFor(message, invite)
	if err != nil {
		return nil, err
	}
	var stage func() error
	if stageVia {
		stage = func() error { return message.SetTopViaBranch([]byte(identity.Branch)) }
	}
	return e.registerTransaction(identity, owner, stage)
}

// NewServerTransaction registers a received ordinary request in Null and
// returns an owned transaction handle. It copies the identity from in.
// FeedRequest can be used to deliver the initial request synchronously.
func (e *Endpoint) NewServerTransaction(in *ReceiveContext, owner TransactionHandler) (*Transaction, error) {
	const op = "register SIP server transaction"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.endpoint != e || in.message == nil {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	identity, err := transaction.ServerIdentity(in.message, false)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	var notifierFromTag string
	if identity.Key.Method() == "SUBSCRIBE" || identity.Key.Method() == "REFER" {
		from, _ := transaction.Singleton(in.message, "From", "f", sip.HeaderFrom)
		address, _ := from.Address()
		tag, _ := address.Tag()
		notifierFromTag = string(tag)
		if notifierFromTag == identity.Merge.FromTag {
			notifierFromTag = identity.Merge.FromTag
		} else {
			if len(notifierFromTag) > math.MaxInt-identity.Bytes {
				return nil, endpointError(op, "", ErrInvalidTransaction)
			}
			identity.Bytes += len(notifierFromTag)
		}
	}
	e.mu.Lock()
	tx, err := e.registerTransactionLocked(identity, owner, nil)
	if err != nil {
		e.mu.Unlock()
		e.logTransactionAdmission(err)
		return nil, endpointError(op, "", err)
	}
	tx.record.server.notifierFromTag = notifierFromTag
	tx.record.attachReceivedDialogLocked(in)
	e.mu.Unlock()
	return tx, nil
}

// NewInviteServerTransaction registers a received INVITE in Null and returns
// an owned transaction. It copies the identity from in. FeedRequest delivers
// the first request and establishes the response route.
func (e *Endpoint) NewInviteServerTransaction(in *ReceiveContext, options InviteServerOptions, owner TransactionHandler) (*Transaction, error) {
	const op = "register SIP INVITE server transaction"
	if e == nil || e.done == nil {
		return nil, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.endpoint != e || in.message == nil || in.message.Method().Kind() != sip.MethodInvite {
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	identity, err := transaction.ServerIdentity(in.message, true)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	fromTag := serverInviteFromTag(in.message)
	if fromTag == identity.Merge.FromTag {
		fromTag = identity.Merge.FromTag
	} else {
		if len(fromTag) > math.MaxInt-identity.Bytes {
			return nil, endpointError(op, "", ErrInvalidTransaction)
		}
		identity.Bytes += len(fromTag)
	}
	e.mu.Lock()
	if e.transactionTimers.T1 > math.MaxInt64/64 {
		e.mu.Unlock()
		return nil, endpointError(op, "", ErrInvalidTransaction)
	}
	tx, err := e.registerTransactionLocked(identity, owner, nil)
	if err != nil {
		e.mu.Unlock()
		e.logTransactionAdmission(err)
		return nil, endpointError(op, "", err)
	}
	tx.record.inviteServer.options = options
	tx.record.inviteServer.requestFromTag = fromTag
	tx.record.attachReceivedDialogLocked(in)
	e.mu.Unlock()
	return tx, nil
}

func (r *transactionRecord) attachReceivedDialogLocked(in *ReceiveContext) {
	d := in.dialog
	if d == nil || r.endpoint.dialogs.Find(d.Info.Key) != d {
		return
	}
	// An unhandled in-dialog request can leave transaction creation to an
	// endpoint module. Preserve the association for the transaction's life.
	r.attachServerDialogLocked(d, "server transaction dialog")
}

func (r *transactionRecord) attachServerDialogLocked(d *dialogRecord, label string) {
	r.dialog, r.dialogHold = d, d.retain(label)
	if r.Identity.Key.Method() == "REFER" {
		d.noteIncomingReferLocked(r.Identity.CSeq)
	}
	if r.IsInviteServer() {
		r.inviteServer.localUpdateContactGeneration = d.refreshes.LocalContactGeneration()
	}
}

func (e *Endpoint) registerTransaction(identity transactionIdentity, owner TransactionHandler, stage func() error) (*Transaction, error) {
	if e == nil || e.done == nil {
		return nil, ErrEndpointClosed
	}
	e.mu.Lock()
	tx, err := e.registerTransactionLocked(identity, owner, stage)
	e.mu.Unlock()
	e.logTransactionAdmission(err)
	return tx, err
}

// registerTransactionLocked permits a composite operation to publish and
// claim a transaction without admitting another message between the two.
func (e *Endpoint) registerTransactionLocked(identity transactionIdentity, owner TransactionHandler, stage func() error) (*Transaction, error) {
	registry := &e.transactions
	switch {
	case e.closing:
		return nil, ErrEndpointClosed
	case !registry.enabled:
		return nil, ErrTransactionsDisabled
	case registry.Find(identity.Key) != nil:
		return nil, ErrTransactionExists
	case registry.Len() >= e.limits.Transactions || identity.Bytes > e.limits.TransactionBytes-registry.Bytes():
		return nil, ErrEndpointCapacity
	}
	if stage != nil {
		if err := stage(); err != nil {
			return nil, errors.Join(ErrInvalidTransaction, err)
		}
	}
	record := &transactionRecord{endpoint: e, owner: owner, timerProfile: e.transactionTimers,
		Transaction: transaction.Transaction{Identity: identity, Phase: transaction.Phase{State: TransactionNull}}}
	record.resource.Init(e.references, "transaction", registry.Insert(identity.Key, identity.Merge, record, identity.Bytes))
	record.borrowed = &Transaction{record: record}
	record.registration, _ = record.resource.Retain("endpoint")
	return record.retain("caller"), nil
}

func (e *Endpoint) removeTransactionLocked(record *transactionRecord) lifetime.Ref {
	registry := &e.transactions
	identity := record.Identity
	if !registry.Remove(identity.Key, identity.Merge, record, identity.Bytes) {
		return lifetime.Ref{}
	}
	ref := record.registration
	record.registration = lifetime.Ref{}
	return ref
}

// FindTransaction acquires a live registered transaction. Release a successful
// result after use. A missing or retired transaction returns nil.
func (e *Endpoint) FindTransaction(key TransactionKey) *Transaction {
	return e.findTransaction(key, "caller")
}

func (e *Endpoint) findTransaction(key TransactionKey, label string) *Transaction {
	if e == nil || e.done == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil
	}
	if record := e.transactions.Find(key); record != nil {
		return record.retain(label)
	}
	return nil
}

// WithTransaction invokes use outside the registry lock with a protected
// transaction borrow. Retain the handle to keep it after use returns.
func (e *Endpoint) WithTransaction(key TransactionKey, use func(*Transaction)) bool {
	if use == nil {
		return false
	}
	held := e.findTransaction(key, "scoped lookup")
	if held == nil {
		return false
	}
	defer held.Release()
	use(held.record.borrowed)
	return true
}

// FindMergedRequest acquires an ongoing server transaction for an untagged
// request on a distinct path. Release a successful result after use.
func (e *Endpoint) FindMergedRequest(in *ReceiveContext) *Transaction {
	if e == nil || in == nil || in.endpoint != e || in.message == nil {
		return nil
	}
	merge, ok, err := transaction.MergedRequestIdentity(in.message)
	if err != nil || !ok {
		return nil
	}
	key, err := transaction.WireKey(in.message)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || e.transactions.Find(key) != nil {
		return nil
	}
	if related := e.transactions.Related(merge); len(related) != 0 {
		return related[0].retain("caller")
	}
	return nil
}

// Info snapshots the transaction. A retained handle can read the Destroyed
// state after the transaction leaves the registry or the endpoint closes.
func (t *Transaction) Info() TransactionInfo {
	if t == nil || t.record == nil {
		return TransactionInfo{}
	}
	record := t.record
	e := record.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	return record.Info()
}

// Dialog acquires a reference to the associated dialog. Release the handle
// after use. The association remains available through the transaction's
// destruction callback.
func (t *Transaction) Dialog() *Dialog {
	if t == nil || t.record == nil {
		return nil
	}
	r := t.record
	r.endpoint.mu.Lock()
	defer r.endpoint.mu.Unlock()
	if r.dialog == nil {
		return nil
	}
	return r.dialog.retain("transaction dialog lookup")
}

// Retain acquires another independently releasable handle.
func (t *Transaction) Retain() *Transaction {
	if t == nil || t.record == nil {
		return nil
	}
	return t.record.retain("caller")
}

func (record *transactionRecord) retain(owner string) *Transaction {
	ref, ok := record.resource.Retain(owner)
	if !ok {
		return nil
	}
	return &Transaction{record: record, ref: ref}
}

// Release drops one owned transaction reference. A borrowed handle has no
// release obligation.
func (t *Transaction) Release() {
	if t == nil || !t.ref.Valid() {
		return
	}
	t.ref.Release()
	t.record = nil
	if !t.ref.IsTracked() {
		t.ref = lifetime.Ref{}
	}
}

const transactionBranchCookie = transaction.BranchCookie

// TransactionKey is an owned, comparable identity for transaction lookup.
type TransactionKey = transaction.Key

type transactionMergeKey = transaction.MergeKey

type transactionIdentity = transaction.Identity

// ErrTransactionTimeout identifies a locally expired SIP transaction.
var ErrTransactionTimeout = errors.New("SIP transaction timed out")

// TransactionTimers configures transaction protocol timers. Zero fields use
// the endpoint defaults at creation and preserve existing values on update.
type TransactionTimers = transaction.Timers

func clientTransactionIdentityFor(m *sip.Message, invite bool) (transactionIdentity, bool, error) {
	return transaction.ClientIdentity(m, invite, func() string {
		return transactionBranchCookie + string(newRequestIdentifier())
	})
}

// TransactionTimers returns the timer profile for newly registered transactions.
// The zero endpoint returns a zero profile.
func (e *Endpoint) TransactionTimers() TransactionTimers {
	if e == nil || e.done == nil {
		return TransactionTimers{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.transactionTimers
}

// SetTransactionTimers updates the timer profile atomically for new
// registrations. Existing transactions retain their original profiles.
func (e *Endpoint) SetTransactionTimers(update TransactionTimers) error {
	const op = "configure SIP transaction timers"
	if e == nil || e.done == nil {
		return endpointError(op, "", ErrEndpointClosed)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError(op, "", ErrEndpointClosed)
	}
	next, err := e.transactionTimers.Update(update)
	if err != nil {
		return endpointError(op, "", err)
	}
	e.transactionTimers = next
	return nil
}
