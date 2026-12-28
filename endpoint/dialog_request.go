package endpoint

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/netip"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// DialogRequestOptions optionally selects a CSeq for preparation. Stateful
// submission uses the dialog's current local CSeq.
type DialogRequestOptions struct {
	CSeq    uint32
	HasCSeq bool
}

// DialogSendOptions selects a concrete transport and peer for an ordinary
// dialog request. A nil Transport uses the dialog's bound UDP socket. A
// zero Peer uses the selected stream's connected peer.
type DialogSendOptions struct {
	Transport *Transport
	Peer      netip.AddrPort
	Client    TransactionClientOptions
	Invite    InviteClientOptions
	// OnWritten is optional for non-INVITE requests. It runs once when
	// the initial write succeeds or a matched response proves the write.
	// It follows the transaction handler's reentrancy rules.
	OnWritten func()
	// ValidateRequest optionally checks the final request after transmit
	// hooks and before encoding. The read-only view lasts through the call.
	// An error vetoes submission without consuming the request reference.
	ValidateRequest func(MessageView) error
}

// PrepareRequest prepares an ordinary request from an early or confirmed
// dialog. The caller owns the send reference and may edit the message
// before submission. Preparation leaves the local sequence unconsumed.
// MESSAGE omits the dialog's default Contact.
// REFER on an established dialog requires a peer target without a GRUU.
func (d *Dialog) PrepareRequest(method sip.Method, options DialogRequestOptions) (*SendContext, error) {
	const op = "prepare SIP dialog request"
	if d == nil || d.record == nil || !dialogOrdinaryMethod(method) {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	r := d.record
	e := r.endpoint
	e.mu.Lock()
	err := r.checkDialogRequestLocked()
	info := r.Info
	if err == nil && string(method.Token()) == "REFER" && dialog.HasGRUU(info.Target) {
		err = ErrDialogState
	}
	sequence := options.CSeq
	if err == nil && !options.HasCSeq {
		sequence, err = r.Local(r.Info, r.initialLocalSequence)
	}
	e.mu.Unlock()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	contact := info.Contact
	if string(method.Token()) == "MESSAGE" {
		contact = sip.Header{}
	}
	out, err := r.prepareDialogRequest(info, method, sequence, contact)
	return out, endpointError(op, "", err)
}

func dialogOrdinaryMethod(method sip.Method) bool {
	return method.Kind() == sip.MethodInvite ||
		(transaction.OrdinaryMethod(method) && method.Kind() != sip.MethodCancel)
}

func (r *dialogRecord) checkDialogRequestLocked() error {
	if r.endpoint.closing {
		return ErrEndpointClosed
	}
	if !r.Info.Key.Complete() || (r.Info.State != DialogEarly && r.Info.State != DialogConfirmed) {
		return ErrDialogState
	}
	return nil
}

func (r *dialogRecord) initialLocalSequence() (uint32, error) {
	method, _ := sip.BorrowMethod([]byte("OPTIONS"))
	cseq, err := r.endpoint.requestCSeq(0, false, method)
	if err != nil {
		return 0, err
	}
	sequence, _, _ := cseq.CSeq()
	return sequence, nil
}

func (r *dialogRecord) prepareDialogRequest(info DialogInfo, method sip.Method, sequence uint32, contact sip.Header) (*SendContext, error) {
	spec := RequestSpec{
		Method: method, Target: info.Target, Contact: contact,
		CallIDText: []byte(info.Key.CallID), CSeq: sequence, HasCSeq: true,
	}
	if info.Role == TransactionServer {
		spec.FromText, spec.ToText = info.Local.Value(), info.Remote.Value()
	} else {
		spec.From, spec.To = info.Local, info.Remote
	}
	out, err := r.endpoint.NewRequest(spec)
	if err != nil {
		return nil, err
	}
	for _, route := range info.Routes {
		if err := out.Message().AppendHeader(route); err != nil {
			out.Release()
			return nil, err
		}
	}
	out.shared.dialog = r
	return out, nil
}

// SendRequest submits an ordinary prepared dialog request. Acceptance
// transfers out before callbacks and returns an owned client transaction,
// even if I/O later fails. Rejection leaves out with the caller. A
// simultaneous in-progress admission on this dialog returns ErrDialogState.
// Serialize access to out during submission. Use owner or the appropriate
// response callback to observe transaction events and local send failures.
func (d *Dialog) SendRequest(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler) (*Transaction, error) {
	const op = "send SIP dialog request"
	tx, err := d.sendRequest(ctx, out, options, owner, "")
	return tx, endpointError(op, "", err)
}

func (d *Dialog) sendRequest(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler, initialMethod string) (*Transaction, error) {
	if d == nil || d.record == nil || ctx == nil || !out.live() || !out.ref.Valid() ||
		out.shared.dialog != d.record || out.view != nil || out.shared.successACK != nil ||
		!out.Message().IsRequest() || !dialogOrdinaryMethod(out.Message().Method()) {
		return nil, ErrInvalidDialog
	}
	if initialMethod != "" && string(out.Message().Method().Token()) != initialMethod {
		return nil, ErrInvalidDialog
	}
	if out.Message().Method().Kind() != sip.MethodInvite && options.Client.MaxRetransmissions < 0 {
		return nil, ErrInvalidTransaction
	}
	return d.record.sendDialogRequest(ctx, out, options, owner, initialMethod != "")
}

func (r *dialogRecord) sendDialogRequest(ctx context.Context, out *SendContext, options DialogSendOptions, owner TransactionHandler, initialSubscribe bool) (*Transaction, error) {
	caller, err := r.endpoint.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return nil, err
	}
	held, via, err := r.acquireDialogSendRoute(options.Transport)
	if err != nil {
		return nil, err
	}
	defer func() { held.Release() }()
	peer, err := clientTransactionPeer(held, options.Peer)
	if err != nil {
		return nil, err
	}
	message := out.Message()
	method := message.Method()
	invite := method.Kind() == sip.MethodInvite
	refer := string(method.Token()) == "REFER"
	checkLocked := r.checkDialogRequestLocked
	if initialSubscribe {
		checkLocked = r.checkInitialSubscribeLocked
	} else if refer {
		checkLocked = func() error {
			if err := r.checkDialogRequestLocked(); err != nil {
				return err
			}
			if dialog.HasGRUU(r.Info.Target) {
				return ErrDialogState
			}
			return nil
		}
	}
	key, sequence, err := r.reserveDialogSequence(checkLocked)
	if err != nil {
		return nil, err
	}
	e := r.endpoint
	reserved := true
	defer func() {
		if reserved {
			e.mu.Lock()
			r.Release()
			e.mu.Unlock()
		}
	}()
	checkKey := func(message *sip.Message) error {
		return dialog.CheckOutgoingKey(message, key, initialSubscribe)
	}
	if err := checkKey(message); err != nil {
		return nil, err
	}
	oldSequence, err := transaction.Singleton(message, "CSeq", "", sip.HeaderCSeq)
	if err != nil {
		return nil, err
	}
	cseq, err := e.requestCSeq(sequence, true, method)
	if err != nil {
		return nil, err
	}
	if err := replaceDialogCSeq(message, cseq); err != nil {
		return nil, err
	}
	defer func() {
		if reserved && out.live() {
			_ = replaceDialogCSeq(message, oldSequence)
		}
	}()
	tx, lane, err := r.registerDialogClient(message, invite, initialSubscribe, via)
	if err != nil {
		return nil, err
	}
	tr := tx.record
	returned := false
	defer func() {
		if !returned {
			tx.Release()
		}
	}()
	guards := transactionSendGuards{
		message: func(message *sip.Message) error {
			if err := checkKey(message); err != nil {
				return err
			}
			if refer && !initialSubscribe {
				target := message.RequestURI()
				if rewrite := out.shared.strictRoute.Rewrite(); rewrite != nil && rewrite.Intact() {
					target = dialog.StrictRequestTarget(message)
				}
				if dialog.HasGRUU(target) {
					return ErrDialogState
				}
			}
			if invite || initialSubscribe || refer {
				if err := checkDialogInviteContact(message); err != nil {
					return err
				}
			}
			if options.ValidateRequest != nil {
				return options.ValidateRequest(message.ReadOnlyView())
			}
			return nil
		},
		admitLocked: func() error {
			if !out.live() || !out.ref.Valid() {
				return ErrInvalidDialog
			}
			if err := checkLocked(); err != nil {
				return err
			}
			if r.Info.Key != key {
				return ErrDialogState
			}
			r.Commit(&r.Info, sequence)
			if initialSubscribe {
				r.activity.MarkSent()
			}
			if method.Kind() == sip.MethodBye && r.activity.FromInvite() {
				// BYE ends the INVITE usage, while other usages can still
				// receive requests over the same dialog identity.
				r.activity.EndInvite()
			}
			tr.owner = owner
			reserved = false
			return nil
		},
	}
	submit := func() error {
		defer tr.releaseEventLane(lane)
		tr.setDiagnosticTrace(caller.trace)
		defer func() {
			if reserved {
				tr.retireInLane(TransactionLocalTermination, 0, nil)
			}
		}()
		if !invite {
			if initialSubscribe || refer {
				guards.wire = checkDialogInviteWireContact
			}
			sending := held
			held = nil // submitDialogNonInvite owns this reference.
			return tr.submitDialogNonInvite(caller, r, out, sending, peer, options.Client, guards, options.OnWritten)
		}
		guards.wire = checkDialogInviteWireContact
		_, _, err := tr.sendInviteInLane(caller, out, held, peer, options.Invite, guards)
		return err
	}
	if err := submit(); err != nil {
		return nil, err
	}
	returned = true
	return tx, nil
}

func (r *transactionRecord) submitDialogNonInvite(caller transactionSendContext, dialog *dialogRecord, out *SendContext, held *Transport, peer netip.AddrPort, options TransactionClientOptions, guards transactionSendGuards, onWritten func()) error {
	if err := r.prepareClientTransactionRequest(out, held, options.EnableHiddenRoutes, options.DisableRPort, nil); err != nil {
		held.Release()
		return err
	}
	openContext := func() (context.Context, context.CancelFunc) {
		return caller.start(r.endpoint.statelessContext)
	}
	var destination *sip.URI
	guards = r.dialogClientRefreshGuards(out, guards, &destination)
	if onWritten != nil {
		onWritten = sync.OnceFunc(onWritten)
	}
	_, _, err := r.sendNonInviteClientPrepared(openContext, out, held, peer, options, nil, nonInviteClientWrite{
		guards: guards,
		settled: func(result TransportSendResult) {
			if result.Err == nil {
				if r.Identity.Key.Method() == "REFER" {
					dialog.recordSentRefer(r.Identity.CSeq)
				}
				r.confirmDialogRequestTarget(destination)
				if onWritten != nil {
					onWritten()
				}
			}
		},
	})
	if err != nil {
		r.endpoint.mu.Lock()
		r.releaseDialogClientRefreshLocked()
		r.endpoint.mu.Unlock()
	}
	return err
}

func (r *dialogRecord) reserveDialogSequence(checkLocked func() error) (DialogKey, uint32, error) {
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := checkLocked(); err != nil {
		return DialogKey{}, 0, err
	}
	sequence, err := r.Reserve(r.Info, r.initialLocalSequence)
	if err != nil {
		return DialogKey{}, 0, err
	}
	return r.Info.Key, sequence, nil
}

func (r *dialogRecord) registerDialogClient(message *sip.Message, invite, initialSubscribe bool, via PublishedAddress) (*Transaction, lifetime.Ref, error) {
	identity, newBranch, err := clientTransactionIdentityFor(message, invite)
	if err != nil {
		return nil, lifetime.Ref{}, err
	}
	if !newBranch {
		// A retained draft can be submitted again after a prior attempt.
		// Its existing Via can belong to another live transaction.
		branch := transactionBranchCookie + string(newRequestIdentifier())
		key := transaction.NewClientKey(branch, identity.Method)
		identity, err = transaction.NewIdentity(key, branch, identity.Method, identity.CSeq, transactionMergeKey{})
		if err != nil {
			return nil, lifetime.Ref{}, err
		}
	}
	stage := func() error { return message.SetTopViaBranch([]byte(identity.Branch)) }
	e := r.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if invite && e.transactionTimers.T1 > math.MaxInt64/64 {
		return nil, lifetime.Ref{}, ErrInvalidTransaction
	}
	tx, err := e.registerTransactionLocked(identity, nil, stage)
	if err != nil {
		return nil, lifetime.Ref{}, err
	}
	tr := tx.record
	tr.dialog, tr.dialogHold, tr.dialogVia = r, r.retain("dialog client transaction"), via
	tr.initialSubscribe = initialSubscribe
	return tx, tr.claimEventLaneLocked(), nil
}

func replaceDialogCSeq(message *sip.Message, cseq sip.Header) error {
	index, _, present := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	if !present {
		return ErrInvalidTransaction
	}
	return message.ReplaceHeader(index, cseq)
}

// matchOrdinaryDialogResponse checks the dialog identity and the admitted
// transaction sequence independently of the Via transaction key.
func (r *transactionRecord) matchOrdinaryDialogResponse(in *ReceiveContext, branch *dialogRecord) error {
	e := r.endpoint
	e.mu.Lock()
	key := branch.Info.Key
	e.mu.Unlock()
	if r.initialSubscribe {
		received, err := dialogMessageKeyFor(in.message, true)
		if err != nil {
			return errors.Join(ErrInvalidDialog, err)
		}
		if received.CallID != key.CallID || received.RemoteTag != key.LocalTag {
			return ErrInvalidDialog
		}
	} else {
		if err := dialog.CheckOutgoingKey(in.message, key, false); err != nil {
			return err
		}
	}
	sequence, _, err := transaction.CSeq(in.message, r.IsInviteClient())
	if err != nil {
		return err
	}
	if sequence != r.Identity.CSeq {
		return ErrInvalidDialog
	}
	return nil
}

type dialogSuccessACK struct {
	branch   string
	identity dialog.SuccessACKIdentity
	routing  dialogACKRouting
}

type dialogACKRouting struct {
	original, prepared, wire dialog.RequestEnvelope
	routedTarget             string // Strict target before SIPS wire projection.
}

// PrepareSuccessACK prepares a direct ACK for a confirmed branch during the
// given INVITE client's Accepted window. The caller owns the send reference
// and may supply any session body before sending. The parties and routing
// remain tied to the successful branch. Each preparation selects its own
// Via branch and preserves the dialog's current local sequence.
func (d *Dialog) PrepareSuccessACK(invite *Transaction) (*SendContext, error) {
	const op = "prepare SIP dialog success ACK"
	if d == nil || d.record == nil || invite == nil || invite.record == nil {
		return nil, endpointError(op, "", ErrInvalidDialog)
	}
	out, err := d.record.prepareDialogSuccessACK(invite.record)
	return out, endpointError(op, "", err)
}

func (r *dialogRecord) prepareDialogSuccessACK(invite *transactionRecord) (*SendContext, error) {
	if invite.endpoint != r.endpoint || !invite.IsInviteClient() {
		return nil, ErrInvalidTransaction
	}
	e := r.endpoint
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, ErrEndpointClosed
	}
	info := r.Info
	sent := invite.invite.sent
	if info.State != DialogConfirmed || invite.Phase.State != TransactionAccepted ||
		!invite.registration.Valid() || sent == nil || invite.dialog == nil ||
		!time.Now().Before(invite.invite.RetainUntil) || invite.inviteDialogBranchLocked(info.Key) != r {
		e.mu.Unlock()
		return nil, ErrDialogState
	}
	// The transaction may retire while we copy the unmodified wire fields.
	sent.refs.Add(1)
	e.mu.Unlock()
	defer sent.releaseUse()

	original, err := sip.Parse(sent.wire)
	if err != nil {
		return nil, errors.Join(ErrInvalidTransaction, err)
	}
	sequence, _, err := transaction.CSeq(original, true)
	if err != nil {
		return nil, err
	}
	method, _ := sip.BorrowMethod([]byte("ACK"))
	out, err := r.prepareDialogRequest(info, method, sequence, sip.Header{})
	if err != nil {
		return nil, err
	}
	routing, err := prepareDialogACKRouting(out.Message())
	if err != nil {
		out.Release()
		return nil, err
	}
	identity, err := dialog.PrepareSuccessACKIdentity(out.Message(), original, sequence)
	if err != nil {
		out.Release()
		return nil, err
	}
	branch := transactionBranchCookie + string(newRequestIdentifier())
	for bytes.EqualFold([]byte(branch), []byte(invite.Identity.Branch)) {
		branch = transactionBranchCookie + string(newRequestIdentifier())
	}
	if err := out.Message().SetTopViaBranch([]byte(branch)); err != nil {
		out.Release()
		return nil, err
	}
	out.shared.successACK = &dialogSuccessACK{branch: branch, identity: identity, routing: routing}
	return out, nil
}

// SendSuccessACK submits a prepared success ACK directly on the selected
// transport. A nil transport uses the dialog's bound UDP socket and a zero
// peer uses the selected stream's peer. Acceptance transfers out. Inline
// completion returns its local result. For a pending stream send, done
// receives the result and a borrowed send handle. Rejection preserves out.
func (d *Dialog) SendSuccessACK(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, error) {
	result, pending, _, err := d.sendSuccessACK(ctx, out, transport, peer, done, false)
	return result, pending, err
}

// SendSuccessACKWithReplay submits the ACK and returns an owned replay of the
// submitted wire message on success or pending acceptance. The caller must
// release the replay, including after a pending write fails. A replay budget
// error rejects admission and preserves out. The remaining ownership and
// completion rules match SendSuccessACK.
func (d *Dialog) SendSuccessACKWithReplay(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult)) (TransportSendResult, bool, *InviteReplay, error) {
	return d.sendSuccessACK(ctx, out, transport, peer, done, true)
}

func (d *Dialog) sendSuccessACK(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult), saveReplay bool) (TransportSendResult, bool, *InviteReplay, error) {
	const op = "send SIP dialog success ACK"
	var zero TransportSendResult
	if d == nil || d.record == nil || ctx == nil || !out.live() || !out.ref.Valid() ||
		out.shared.dialog != d.record || out.view != nil || out.shared.successACK == nil {
		return zero, false, nil, endpointError(op, "", ErrInvalidDialog)
	}
	result, pending, replay, err := d.record.sendDialogSuccessACK(ctx, out, transport, peer, done, saveReplay)
	return result, pending, replay, endpointError(op, "", err)
}

func (r *dialogRecord) sendDialogSuccessACK(ctx context.Context, out *SendContext, transport *Transport, peer netip.AddrPort, done func(*SendContext, TransportSendResult), saveReplay bool) (TransportSendResult, bool, *InviteReplay, error) {
	var zero TransportSendResult
	held, via, err := r.acquireDialogSendRoute(transport)
	if err != nil {
		return zero, false, nil, err
	}
	defer held.Release()
	peer, err = clientTransactionPeer(held, peer)
	if err != nil {
		return zero, false, nil, err
	}
	e := r.endpoint
	e.mu.Lock()
	key := r.Info.Key
	e.mu.Unlock()
	ack := out.shared.successACK
	if err := ack.routing.validateDraft(out); err != nil {
		return zero, false, nil, err
	}
	if _, err := out.prepareRequestRoute(RequestRouteOptions{Transport: held}, true); err != nil {
		return zero, false, nil, err
	}
	message := out.Message()
	if err := message.EnableSIPSRouteWire(); err != nil {
		return zero, false, nil, err
	}
	if via == (PublishedAddress{}) {
		via = held.PublishedAddr()
	}
	info := held.Info()
	if err := writeRequestViaWithBranch(message, info, via, false, []byte(ack.branch)); err != nil {
		return zero, false, nil, err
	}
	var saved *transactionReplay
	defer func() { saved.release() }()
	options := transportEncodeOptions{
		validate: func(message *sip.Message) error {
			if err := ack.identity.Validate(message, key, ack.branch); err != nil {
				return err
			}
			return ack.routing.prepared.Validate(message, "")
		},
		capture: func(wire []byte) error {
			encoded, err := sip.Parse(wire)
			if err != nil {
				return errors.Join(ErrInvalidTransaction, err)
			}
			if err := ack.routing.wire.Validate(encoded, ""); err != nil {
				return err
			}
			if saveReplay {
				saved, err = e.captureReplay(held, peer, wire, true)
			}
			return err
		},
		admitLocked: func() error {
			if err := r.checkDialogRequestLocked(); err != nil {
				return err
			}
			if r.Info.State != DialogConfirmed || r.Info.Key != key {
				return ErrDialogState
			}
			return nil
		},
	}
	var result TransportSendResult
	var pending bool
	if info.Datagram {
		options.maxWire = statelessRequestUDPLimit
		result, err = held.sendEncodedUDP(ctx, out, peer, options)
	} else {
		result, pending, err = held.sendEncodedStream(ctx, out, peer, done, nil, options)
	}
	if saved == nil || err != nil || (!pending && result.Err != nil) {
		return result, pending, nil, err
	}
	replay := &InviteReplay{wire: saved}
	saved = nil
	return result, pending, replay, nil
}

// Derive the permitted routing fields on a trusted bodyless copy before the
// draft is exposed. Use the existing routing and wire writers for both
// strict rewrites and the SIPS projection.
func prepareDialogACKRouting(draft *sip.Message) (dialogACKRouting, error) {
	var routing dialogACKRouting
	original, err := dialog.SnapshotRequestEnvelope(draft)
	if err != nil {
		return routing, err
	}
	scratch, err := draft.Clone()
	if err != nil {
		return routing, err
	}
	trusted := &SendContext{shared: &sendState{message: scratch}}
	if _, err := trusted.prepareRequestRoute(RequestRouteOptions{}, true); err != nil {
		return routing, err
	}
	routed, err := scratch.RequestTargetText()
	if err != nil {
		return routing, err
	}
	if err := scratch.EnableSIPSRouteWire(); err != nil {
		return routing, err
	}
	prepared, err := dialog.SnapshotRequestEnvelope(scratch)
	if err != nil {
		return routing, err
	}
	// Complete the scratch Via solely to exercise the ordinary wire writer.
	// Its value is never compared or used for transport selection.
	if err := writeRequestViaWithBranch(scratch, TransportUDP.Info(), PublishedAddress{Host: "wire.invalid", Port: 5060}, true, []byte(transactionBranchCookie)); err != nil {
		return routing, err
	}
	capacity, err := scratch.RequiredCapacity()
	if err != nil {
		return routing, err
	}
	wire, err := encodeTransportMessage(scratch, capacity)
	if err != nil {
		return routing, err
	}
	encoded, err := sip.Parse(wire)
	if err != nil {
		return routing, err
	}
	projected, err := dialog.SnapshotRequestEnvelope(encoded)
	if err != nil {
		return routing, err
	}
	return dialogACKRouting{original: original, prepared: prepared, wire: projected, routedTarget: string(routed)}, nil
}

func (routing dialogACKRouting) validateDraft(out *SendContext) error {
	if saved := out.shared.strictRoute.Rewrite(); saved != nil {
		if !saved.Intact() {
			return ErrRouteChanged
		}
		return routing.prepared.Validate(out.Message(), routing.routedTarget)
	}
	return routing.original.Validate(out.Message(), "")
}
