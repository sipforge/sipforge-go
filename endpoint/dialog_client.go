package endpoint

import (
	"errors"
	"fmt"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ClientDialogOptions supplies the parties and initial routing for a client
// dialog. For each field use its typed or text form. Local and Remote describe
// From and To. The dialog owns its initial destination and Contact, which
// default to the remote and local party URIs respectively.
type ClientDialogOptions struct {
	Local, Remote, Contact             sip.Header
	LocalText, RemoteText, ContactText []byte
	Target                             *sip.URI
	TargetText                         []byte
	// OnFork receives an applicable successful response for a distinct branch
	// before the transaction's ordinary response callbacks. Its arguments are
	// borrowed. Call Fork here to acquire and claim the branch.
	OnFork func(*Dialog, *ReceiveContext)
	// OnEarlyFork receives a tagged provisional response for a distinct,
	// still-untracked branch before the transaction's response callbacks.
	// Its arguments are borrowed. Call Fork to claim the branch.
	OnEarlyFork func(*Dialog, *ReceiveContext)
}

// NewClientDialog constructs an independently owned, initially untagged
// remote branch. The local tag and Call-ID are generated for this dialog.
// Keep input storage stable until this method returns. Release its handle
// when no longer needed.
func (e *Endpoint) NewClientDialog(options ClientDialogOptions) (*Dialog, error) {
	const op = "create client dialog"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	local, localURI, err := dialog.ClientParty("From", sip.HeaderFrom, options.Local, options.LocalText)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	remote, remoteURI, err := dialog.ClientParty("To", sip.HeaderTo, options.Remote, options.RemoteText)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	contact, err := dialog.Contact(localURI, options.Contact, options.ContactText)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	target, err := dialog.ClientTarget(options.Target, options.TargetText, remoteURI)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	localTag := newRequestIdentifier()
	local, err = appendAddressTag(local, localTag)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	method, _ := sip.BorrowMethod([]byte("INVITE"))
	cseq, err := e.requestCSeq(0, false, method)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	sequence, _, _ := cseq.CSeq()
	info := DialogInfo{
		Key:  DialogKey{CallID: string(newRequestIdentifier()), LocalTag: string(localTag)},
		Role: TransactionClient, State: DialogInitial, Local: local.Clone(), Remote: remote.Clone(),
		Contact: contact, Target: target, NextLocalCSeq: sequence,
	}
	e.mu.Lock()
	d, err := e.registerDialogLocked(info, 0)
	if err != nil {
		e.mu.Unlock()
		return nil, endpointError(op, "", err)
	}
	d.record.InitialCSeq = sequence
	d.record.onFork, d.record.onEarlyFork = options.OnFork, options.OnEarlyFork
	e.mu.Unlock()
	e.logDialogCreation(d, nil, TransactionClient, "initial")
	return d, nil
}

// SetInitialRoutes replaces the client dialog's ordered Route rows before
// the initial INVITE is sent. The dialog copies the supplied typed headers.
func (d *Dialog) SetInitialRoutes(routes ...sip.Header) error {
	const op = "set initial dialog routes"
	if d == nil || d.record == nil {
		return endpointError(op, "", ErrInvalidDialog)
	}
	owned := make([]sip.Header, 0, len(routes))
	for _, row := range routes {
		if row.Type() != sip.HeaderRoute {
			return endpointError(op, "", ErrInvalidDialog)
		}
		if _, err := dialog.AddressURI(row); err != nil {
			return endpointError(op, "", err)
		}
		if err := validateRequestAddress(row, sip.SIPURIProtocolRoute); err != nil {
			return endpointError(op, "", errors.Join(ErrInvalidDialogURI, err))
		}
		owned = append(owned, row.Clone())
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkInitialClientLocked(); err != nil {
		return endpointError(op, "", err)
	}
	info := r.Info
	info.Routes = owned
	return endpointError(op, "", r.setInfoLocked(info))
}

// PrepareInvite prepares one independently owned initial INVITE. The caller
// may add body and extra headers before registering its dialog transaction.
// Preparation does not advance the sequence or freeze the initial routes.
func (d *Dialog) PrepareInvite() (*SendContext, error) {
	const op = "prepare dialog INVITE"
	if d == nil || d.record == nil {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	err := r.checkInitialClientLocked()
	info := r.Info
	e.mu.Unlock()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	method, _ := sip.BorrowMethod([]byte("INVITE"))
	out, err := e.NewRequest(RequestSpec{
		Method: method, Target: info.Target, From: info.Local, To: info.Remote, Contact: info.Contact,
		CallIDText: []byte(info.Key.CallID), CSeq: info.NextLocalCSeq, HasCSeq: true,
	})
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	for _, route := range info.Routes {
		if err := out.Message().AppendHeader(route); err != nil {
			out.Release()
			return nil, endpointError(op, "", err)
		}
	}
	return out, nil
}

func (r *dialogRecord) checkInitialClientLocked() error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	if r.Info.Role != TransactionClient || r.Info.State != DialogInitial || r.activity.Sent() {
		return ErrDialogState
	}
	return nil
}

// NewInviteTransaction registers the dialog's prepared initial INVITE. The
// transaction retains the dialog until cleanup. The returned transaction is
// owned and out remains with the caller for SendInvite. Serialize use of out
// across preparation and registration.
func (d *Dialog) NewInviteTransaction(out *SendContext, owner TransactionHandler) (*Transaction, error) {
	const op = "register dialog INVITE"
	if d == nil || d.record == nil || !out.live() || !out.ref.Valid() || out.view != nil || out.isDerivedCancel() || out.isDialogSuccessACK() {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	message := out.Message()
	identity, stageVia, err := clientTransactionIdentityFor(message, true)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := r.checkInitialClientLocked(); err != nil {
		return nil, endpointError(op, "", err)
	}
	if r.initialTx != nil {
		return nil, endpointError(op, "", ErrDialogState)
	}
	if err := checkDialogInvite(message, r.Info.Key, r.InitialCSeq); err != nil {
		return nil, endpointError(op, "", err)
	}
	var stage func() error
	if stageVia {
		stage = func() error { return message.SetTopViaBranch([]byte(identity.Branch)) }
	}
	tx, err := e.registerTransactionLocked(identity, owner, stage)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	tx.record.dialog, tx.record.dialogHold = r, r.retain("INVITE client transaction")
	r.initialTx = tx.record
	return tx, nil
}

func checkDialogInvite(message *sip.Message, expected DialogKey, cseq uint32) error {
	if !message.IsRequest() || message.Method().Kind() != sip.MethodInvite {
		return ErrInvalidDialog
	}
	key, _, sequence, err := dialog.InviteIdentity(message)
	if err != nil {
		return errors.Join(ErrInvalidDialog, err)
	}
	if key != expected || sequence != cseq {
		return ErrInvalidDialog
	}
	return nil
}

func (r *transactionRecord) inviteDialogSendGuards(out *SendContext) (transactionSendGuards, error) {
	e := r.endpoint
	e.mu.Lock()
	d := r.dialog
	if d == nil {
		e.mu.Unlock()
		return transactionSendGuards{}, nil
	}
	err := d.checkInitialClientLocked()
	key, sequence := d.Info.Key, d.InitialCSeq
	e.mu.Unlock()
	if err != nil {
		return transactionSendGuards{}, err
	}
	check := func(m *sip.Message) error {
		if err := checkDialogInvite(m, key, sequence); err != nil {
			return err
		}
		return checkDialogInviteContact(m)
	}
	if err := check(out.Message()); err != nil {
		return transactionSendGuards{}, err
	}
	return transactionSendGuards{
		message: check,
		wire:    checkDialogInviteWireContact,
		admitLocked: func() error {
			if !out.live() || !out.ref.Valid() {
				return ErrInvalidDialog
			}
			if err := d.checkInitialClientLocked(); err != nil {
				return err
			}
			d.activity.MarkSent()
			d.activity.SetInitialURIReplacement(out.shared.uriReplacement)
			d.Info.NextLocalCSeq = sequence + 1
			return nil
		},
	}, nil
}

func checkDialogInviteContact(message *sip.Message) error {
	scheme, err := dialogInviteContactScheme(message)
	if err != nil {
		return err
	}
	if scheme == "sip" && message.RequestURI().Scheme() == "sips" {
		return dialogInviteContactSchemeError("sips")
	}
	return nil
}

func dialogInviteContactScheme(message *sip.Message) (string, error) {
	contact, err := transaction.Singleton(message, "Contact", "m", sip.HeaderContact)
	if err != nil {
		return "", errors.Join(ErrInvalidDialogURI, err)
	}
	uri, err := dialog.AddressURI(contact)
	if err != nil {
		return "", err
	}
	return uri.Scheme(), nil
}

func checkDialogInviteWireContact(wire []byte) error {
	// The transport projection can omit a hidden Route or promote the
	// Request-URI and Routes to SIPS. Check the fields that will be sent.
	message, err := sip.Parse(wire)
	if err != nil {
		return errors.Join(ErrInvalidDialogURI, err)
	}
	scheme, err := dialogInviteContactScheme(message)
	if err != nil {
		return err
	}
	want := message.RequestURI().Scheme()
	if want != "sips" {
		first, present, err := message.FirstRoute()
		if err != nil {
			return errors.Join(ErrInvalidDialogURI, err)
		}
		if present {
			address, _ := first.Address()
			if address.URI().Scheme() == "sips" {
				want = "sips"
			}
		}
	}
	if (want == "sip" || want == "sips") && scheme != want {
		return dialogInviteContactSchemeError(want)
	}
	return nil
}

func dialogInviteContactSchemeError(scheme string) error {
	return fmt.Errorf("%w: dialog INVITE requires a %s Contact for its request routing", ErrInvalidDialogURI, scheme)
}

type matchedInviteDialogResponse struct {
	original *dialogRecord
	key      DialogKey
	to       sip.Header
}

func (r *transactionRecord) matchInviteDialogResponse(in *ReceiveContext) (*matchedInviteDialogResponse, error) {
	e := r.endpoint
	e.mu.Lock()
	d := r.dialog
	if d == nil {
		e.mu.Unlock()
		return nil, nil
	}
	expected, initialCSeq := d.Info.Key, d.InitialCSeq
	e.mu.Unlock()
	key, to, sequence, err := dialog.InviteIdentity(in.message)
	if err != nil {
		return nil, errors.Join(ErrInvalidDialog, err)
	}
	if key.CallID != expected.CallID || key.LocalTag != expected.LocalTag || sequence != initialCSeq {
		return nil, ErrInvalidDialog
	}
	return &matchedInviteDialogResponse{original: d, key: key, to: to}, nil
}

func (r *transactionRecord) inviteDialogBranchLocked(key DialogKey) *dialogRecord {
	if r.dialog.Info.Key == key {
		return r.dialog
	}
	for _, hold := range r.dialogForks {
		if hold.record.Info.Key == key {
			return hold.record
		}
	}
	return nil
}

func (r *transactionRecord) observeInviteDialog(in *ReceiveContext, match *matchedInviteDialogResponse) (*dialogRecord, func(*Dialog, *ReceiveContext), error) {
	status := in.message.StatusCode()
	if status == 100 {
		return nil, nil, nil
	}
	key, to := match.key, match.to
	e := r.endpoint
	e.mu.Lock()
	if status >= 300 {
		r.retireEarlyDialogsLocked()
		e.mu.Unlock()
		return r.dialog, nil, nil
	}
	if key.RemoteTag == "" {
		e.mu.Unlock()
		return nil, nil, nil
	}
	branch := r.inviteDialogBranchLocked(key)
	if branch != nil && (status < 200 || branch.Info.State == DialogConfirmed) {
		e.mu.Unlock()
		return branch, nil, nil
	}
	if branch == nil && r.dialog.Info.Key.RemoteTag == "" {
		branch = r.dialog
	}
	var fork func(*Dialog, *ReceiveContext)
	if status >= 200 && branch != r.dialog {
		fork = r.dialog.onFork
	} else if branch == nil {
		fork = r.dialog.onEarlyFork
	}
	e.mu.Unlock()
	response, err := dialog.ProjectInviteBranchResponse(in.message, key, to)
	if err != nil {
		return nil, nil, err
	}
	if branch == nil {
		return nil, fork, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, nil, ErrEndpointClosed
	}
	previous := branch.Info.State
	info := response.Update(branch.Info, branch.RefreshedTarget())
	if err := branch.setInfoLocked(info); err != nil {
		return nil, nil, err
	}
	branch.activity.BeginInvite()
	if info.State != previous {
		r.recordDialogTransitionLocked(branch, status)
	}
	return branch, fork, nil
}

// Fork acquires the dialog for a distinct branch of this client's initial
// INVITE. Use the matched response borrow while handling that response.
// A successful call returns a separate owned handle. A call from OnEarlyFork
// or OnFork also claims the branch for the application. Acquiring a previously
// known branch leaves its state and accumulated sequences intact.
func (d *Dialog) Fork(in *ReceiveContext) (*Dialog, error) {
	const op = "acquire forked INVITE dialog"
	if d == nil || d.record == nil || in == nil || in.transaction == nil || in.message == nil || in.message.IsRequest() {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := in.transaction.record
	if r == nil || r.endpoint != d.record.endpoint || !r.IsInviteClient() {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	branch, err := r.forkInviteDialog(d.record, in)
	return branch, endpointError(op, "", err)
}

func (r *transactionRecord) forkInviteDialog(original *dialogRecord, in *ReceiveContext) (*Dialog, error) {
	status := in.message.StatusCode()
	if status <= 100 || status >= 300 {
		return nil, ErrInvalidDialog
	}
	match, err := r.matchInviteDialogResponse(in)
	if err != nil {
		return nil, err
	}
	if match == nil || match.original != original {
		return nil, ErrInvalidDialog
	}
	key, to := match.key, match.to
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	if r.dialog != original || original.initialTx != r || key.RemoteTag == "" || key.RemoteTag == original.Info.Key.RemoteTag {
		e.mu.Unlock()
		return nil, ErrInvalidDialog
	}
	if existing := r.inviteDialogBranchLocked(key); existing != nil {
		in.dialog = existing
		branch := existing.retain("fork lookup")
		if branch != nil && in.explicitInviteFork {
			existing.activity.SetForkClaimed(true)
		}
		e.mu.Unlock()
		return branch, nil
	}
	info, initialCSeq := original.Info, original.InitialCSeq
	e.mu.Unlock()
	response, err := dialog.ProjectInviteBranchResponse(in.message, key, to)
	if err != nil {
		return nil, err
	}
	info = response.Fork(info, initialCSeq)
	e.mu.Lock()
	defer e.mu.Unlock()
	branch, err := e.registerDialogLocked(info, 0)
	if err != nil {
		return nil, err
	}
	branch.record.InitialCSeq = initialCSeq
	branch.record.initialTx = r
	branch.record.activity.BeginInvite()
	branch.record.activity.MarkSent()
	branch.record.activity.SetForkClaimed(in.explicitInviteFork)
	r.dialogForks = append(r.dialogForks, branch.record.retain("forked INVITE transaction"))
	in.dialog = branch.record
	r.recordDialogTransitionLocked(branch.record, status)
	return branch, nil
}

// PrepareRedirectInvite constructs a fresh client dialog and initial INVITE
// for target after an earlier attempt. Supply the original logical initial
// INVITE before transport routing or transmit hooks, with its untagged To.
// The request keeps the original called identity unless replaceTo selects
// the target as the new To. The caller owns both returned handles and must
// release them after use. Keep the inputs stable until the call returns.
func (d *Dialog) PrepareRedirectInvite(original *sip.Message, target *sip.URI, replaceTo bool) (*Dialog, *SendContext, error) {
	const op = "prepare redirected SIP INVITE"
	if d == nil || d.record == nil || !original.IsRequest() || original.Method().Kind() != sip.MethodInvite {
		return nil, nil, endpointError(op, "", ErrInvalidDialog)
	}
	next, out, err := d.record.prepareReplacementInvite(original, target, replaceTo, false)
	return next, out, endpointError(op, "", err)
}

// PrepareIntervalRetryInvite creates the initial INVITE for a session interval
// correction. It keeps the original untagged To, Call-ID and logical routing,
// allocates a fresh local tag and raises CSeq. The caller owns both results
// and sets the corrected timer fields before starting the transaction.
func (d *Dialog) PrepareIntervalRetryInvite(original *sip.Message) (*Dialog, *SendContext, error) {
	const op = "prepare SIP INVITE interval retry"
	if d == nil || d.record == nil || !original.IsRequest() || original.Method().Kind() != sip.MethodInvite {
		return nil, nil, endpointError(op, "", ErrInvalidDialog)
	}
	next, out, err := d.record.prepareReplacementInvite(original, original.RequestURI(), false, true)
	return next, out, endpointError(op, "", err)
}

func (r *dialogRecord) prepareReplacementInvite(original *sip.Message, target *sip.URI, replaceTo, retryInterval bool) (*Dialog, *SendContext, error) {
	source, err := dialog.NewReplacementInviteSource(original)
	if err != nil {
		return nil, nil, err
	}
	e := r.endpoint
	e.mu.Lock()
	sequence, err := r.replacementSequenceLocked(source)
	e.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	info, err := source.Project(target, replaceTo, retryInterval)
	if err != nil {
		return nil, nil, err
	}
	out, err := e.NewRequest(RequestSpec{
		Method: original.Method(), Target: info.Target, From: info.Local, To: info.Remote, Contact: info.Contact,
		CallIDText: []byte(info.Key.CallID), CSeq: sequence, HasCSeq: true,
	})
	if err != nil {
		return nil, nil, err
	}
	message := out.Message()
	routes, err := source.CopyFields(message)
	if err == nil {
		err = checkDialogInviteContact(message)
	}
	if err != nil {
		out.Release()
		return nil, nil, err
	}
	info.Local, info.Remote, info.Contact = info.Local.Clone(), info.Remote.Clone(), info.Contact.Clone()
	info.Routes, info.NextLocalCSeq = routes, sequence
	e.mu.Lock()
	if _, err := r.replacementSequenceLocked(source); err != nil {
		e.mu.Unlock()
		out.Release()
		return nil, nil, err
	}
	next, err := e.registerDialogLocked(info, 0)
	if err != nil {
		e.mu.Unlock()
		out.Release()
		return nil, nil, err
	}
	next.record.InitialCSeq = sequence
	next.record.onFork, next.record.onEarlyFork = r.onFork, r.onEarlyFork
	// The replay template holds the projected request and carries neither its
	// original URI query nor the send metadata that enabled validation.
	out.shared.uriReplacement = out.shared.uriReplacement || r.activity.InitialURIReplacement()
	owner := r.initialTx
	e.mu.Unlock()
	e.logDialogCreation(next, owner, TransactionClient, "initial")
	out.shared.redirectInvite = true
	return next, out, nil
}

// The original route selection has already run, so compare the fields that
// this particular transport submission is meant to send. The encoded check
// also sees visibility and typed URI edits that leave raw header values intact.
func guardRedirectInvite(message *sip.Message, guards transactionSendGuards) (transactionSendGuards, error) {
	snapshot, err := dialog.SnapshotRedirectInviteRouting(message)
	if err != nil {
		return guards, err
	}
	checkMessage, checkWire := guards.message, guards.wire
	guards.message = func(current *sip.Message) error {
		if err := snapshot.Validate(current); err != nil {
			return err
		}
		if checkMessage != nil {
			return checkMessage(current)
		}
		return nil
	}
	guards.wire = func(wire []byte) error {
		if err := snapshot.ValidateWire(wire); err != nil {
			return err
		}
		if checkWire != nil {
			return checkWire(wire)
		}
		return nil
	}
	return guards, nil
}

func (r *dialogRecord) replacementSequenceLocked(source dialog.ReplacementInviteSource) (uint32, error) {
	if r.endpoint.closing {
		return 0, ErrEndpointClosed
	}
	if r.initialTx != nil && r.initialTx.dialog != r {
		return 0, ErrDialogState
	}
	return source.NextCSeq(r.Info, r.InitialCSeq)
}
