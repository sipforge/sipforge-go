package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// StatefulRequestOptions configures an ordinary stateful request.
type StatefulRequestOptions struct {
	StatelessOptions
	// EnableFailover allows eligible UDP attempts to follow alternate peers.
	EnableFailover bool
	// ReturnTransaction requests an owned handle and disables failover.
	ReturnTransaction bool
	// MaxRetransmissions limits UDP repeats. Zero permits repeats until F.
	MaxRetransmissions int
	// PendingTransport optionally reports the transport while an attempt is active.
	PendingTransport *PendingTransportReport
	// ValidateRequest checks a read-only request after mutable transmit hooks.
	// Returning an error vetoes the attempt.
	ValidateRequest func(MessageView) error
	// ValidateEncodedRequest checks the exact encoded bytes before admission
	// to the transport. Returning an error vetoes the attempt. Treat the
	// bytes as read-only and copy to retain them.
	ValidateEncodedRequest func([]byte) error
	// ViaSentBy overrides Via on the named transport and UDP socket only.
	// Keep a raw override and its transport live through submission. A bound
	// override preserves the socket selected by BindViaSentByOverride.
	ViaSentBy *ViaSentByOverride
	// OnWritten runs once across all attempts with the first successful
	// native write time or the receive time of an exact matching response
	// proving the write. It may run before submission returns and follows
	// the transaction handler's reentrancy rules.
	OnWritten func(time.Time)
}

// ViaSentByOverride selects a published Via address for one network transport.
type ViaSentByOverride struct {
	Transport *Transport
	Address   PublishedAddress
	bound     *statefulViaOverride
}

// CheckViaSentByOverride checks the endpoint and a bound override, or checks
// the address and live transport of a raw override. Keep the transport of a
// raw override live through the call.
func (e *Endpoint) CheckViaSentByOverride(override ViaSentByOverride) error {
	const op = "check SIP Via sent-by override"
	_, err := e.snapshotViaSentByOverride(override)
	return endpointError(op, "", err)
}

// BindViaSentByOverride snapshots an override for future stateful sends.
// The bound option retains the address and transport identity, including the
// socket of a UDP transport. It has no transport hold and remains usable
// after releasing the input handle. Treat the returned option as read-only.
func (e *Endpoint) BindViaSentByOverride(override ViaSentByOverride) (*ViaSentByOverride, error) {
	const op = "bind SIP Via sent-by override"
	bound, err := e.snapshotViaSentByOverride(override)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	return &ViaSentByOverride{Address: bound.address, bound: &bound}, nil
}

type statefulViaOverride struct {
	transport *transportState
	binding   uint64
	address   PublishedAddress
}

func (e *Endpoint) snapshotViaSentByOverride(override ViaSentByOverride) (statefulViaOverride, error) {
	if e == nil || e.done == nil {
		return statefulViaOverride{}, ErrEndpointClosed
	}
	if bound := override.bound; bound != nil {
		if bound.transport.endpoint != e {
			return statefulViaOverride{}, ErrUnsuitableTransport
		}
		e.mu.Lock()
		closing := e.closing
		e.mu.Unlock()
		if closing {
			return statefulViaOverride{}, ErrEndpointClosed
		}
		return *bound, nil
	}
	t, address := override.Transport, override.Address
	if t == nil || t.state == nil || t.state.endpoint != e || !responseNetworkTransport(t.state.info.Type) {
		return statefulViaOverride{}, ErrUnsuitableTransport
	}
	if len(address.Host) > e.limits.TransportBytes {
		return statefulViaOverride{}, ErrEndpointCapacity
	}
	if address.Port == 0 || !validUDPPublishedHost(address.Host) {
		return statefulViaOverride{}, fmt.Errorf("%w: invalid Via sent-by address", ErrUnsuitableTransport)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := checkDialogTransportLocked(t); err != nil {
		return statefulViaOverride{}, err
	}
	address.Host = strings.Clone(address.Host)
	return statefulViaOverride{transport: t.state, binding: t.state.datagram.Generation(), address: address}, nil
}

func (override statefulViaOverride) forTransport(t *Transport) PublishedAddress {
	if override.transport == t.state && override.binding == t.udpBinding {
		return override.address
	}
	return PublishedAddress{}
}

// SendStatefulRequest admits an ordinary non-INVITE request. A rejection
// leaves out with the caller. Acceptance transfers one reference and calls
// complete once with the final response or the terminal local outcome,
// possibly before this method returns. Complete borrows its arguments in
// the same scope as a TransactionHandler. Only ReturnTransaction requests
// an owned return handle. Canceling ctx stops pending local work. Protocol
// deadlines use the endpoint's transaction timer profile.
// During a transmit or encoded hook, defer synchronous state transitions on
// any transaction in the request until the hook returns.
func (e *Endpoint) SendStatefulRequest(ctx context.Context, out *SendContext, options StatefulRequestOptions, complete TransactionHandler) (*Transaction, error) {
	tx, err := e.startStatefulRequest(ctx, out, options, complete, nil)
	return tx, endpointError("send stateful SIP request", "", err)
}

// StartClientTransaction admits an ordinary non-INVITE request and returns
// its owned transaction. Acceptance transfers out. Rejection preserves out.
// The handler receives regular transaction events, including provisional
// responses and normal retirement. Release the returned handle after use.
func (e *Endpoint) StartClientTransaction(ctx context.Context, out *SendContext, onEvent TransactionHandler) (*Transaction, error) {
	tx, err := e.startStatefulRequest(ctx, out, StatefulRequestOptions{ReturnTransaction: true}, nil, onEvent)
	return tx, endpointError("start SIP client transaction", "", err)
}

type statefulRequestRoute struct {
	target      RouteTarget
	callID      string
	check       func(*sip.Message) error
	checkWire   func([]byte) error
	via         func(*Transport) (PublishedAddress, error)
	viaOverride statefulViaOverride
	onWritten   func(time.Time)
}

func (route *statefulRequestRoute) validate(message *sip.Message) error {
	if route == nil {
		return nil
	}
	callID, err := transaction.CallID(message)
	if err != nil {
		return err
	}
	if callID != route.callID {
		return ErrInvalidTransaction
	}
	if route.check != nil {
		return route.check(message)
	}
	return nil
}

type statefulRequestGuards struct {
	request  func(*sip.Message) error
	response func(*sip.Message) bool
	via      func(*Transport) (PublishedAddress, error)
	admitted func()
}

type statefulRequestOperation struct {
	trace    LogTraceContext
	delivery statelessOperation
	cancel   context.CancelFunc
	out      *SendContext
	route    statefulRequestRoute
	options  StatefulRequestOptions
	complete TransactionHandler
	observe  TransactionHandler
	response func(*sip.Message) bool
	done     atomic.Bool
}

// The attempt's transaction lane owns these fields. A completed attempt
// relinquishes operation ownership before registering a successor.
type statefulRequestAttempt struct {
	op         *statefulRequestOperation
	remaining  []LocationCandidate
	sending    *sip.Message
	canRepeat  bool
	unreliable bool
	ended      bool
}

func (e *Endpoint) startStatefulRequest(ctx context.Context, out *SendContext, options StatefulRequestOptions, complete, observe TransactionHandler) (*Transaction, error) {
	if out.isRegistrationRequest() {
		return nil, ErrInvalidTransaction
	}
	return e.startStatefulRequestGuarded(ctx, out, options, complete, observe, statefulRequestGuards{})
}

func (e *Endpoint) startStatefulRequestGuarded(ctx context.Context, out *SendContext, options StatefulRequestOptions, complete, observe TransactionHandler, guards statefulRequestGuards) (*Transaction, error) {
	if e == nil || e.done == nil {
		return nil, ErrEndpointClosed
	}
	if ctx == nil || !out.live() || !out.ref.Valid() || out.view != nil || out.isDerivedCancel() || out.isDialogSuccessACK() || options.MaxRetransmissions < 0 {
		return nil, ErrInvalidTransaction
	}
	if forward := out.shared.forwardRequest; forward != nil && forward.endpoint != e {
		return nil, ErrInvalidTransaction
	}
	var viaOverride statefulViaOverride
	if options.ViaSentBy != nil {
		var err error
		viaOverride, err = e.snapshotViaSentByOverride(*options.ViaSentBy)
		if err != nil {
			return nil, err
		}
		options.ViaSentBy = nil
	}
	caller, err := e.captureDiagnosticTransactionSendContext(ctx)
	if err != nil {
		return nil, err
	}
	message := out.Message()
	identity, stageVia, err := clientTransactionIdentityFor(message, false)
	if err != nil {
		return nil, err
	}
	callID, err := transaction.CallID(message)
	if err != nil {
		return nil, err
	}
	report := options.PendingTransport
	if !report.claim() {
		return nil, ErrTransactionState
	}
	owned, cancel := startStatefulCaller(e.statelessContext, ctx, caller)
	op := &statefulRequestOperation{
		delivery: statelessOperation{endpoint: e, ctx: owned, trace: caller.trace, routeDiagnosticsDeferred: true},
		cancel:   cancel, options: options, complete: complete, observe: observe, response: guards.response,
		trace: caller.trace,
	}
	admitted := false
	defer func() {
		if !admitted {
			cancel()
			report.abandon()
		}
	}()
	if selected := options.Transport; selected != nil && (selected.state == nil || selected.state.endpoint != e) {
		return nil, ErrUnsuitableTransport
	}
	op.delivery.pinnedWebSocket, err = e.webSocketSelection(options.Transport, options.TLSClientPolicy)
	if err != nil {
		return nil, err
	}
	target, err := out.prepareRequestRoute(RequestRouteOptions{
		Transport: options.Transport, EnableHiddenRoutes: options.EnableHiddenRoutes,
	}, true)
	if err != nil {
		return nil, err
	}
	requestCheck := guards.request
	if out.shared.registration != nil {
		routedTarget, rewrite := message.RequestURI(), out.shared.strictRoute.Rewrite()
		requestCheck = func(message *sip.Message) error {
			if !routedTarget.Match(message.RequestURI(), sip.SIPURIMatchOptions{Protocol: true}) ||
				rewrite != nil && !rewrite.Intact() {
				return registrationbridge.ErrInvalidRequest
			}
			if guards.request != nil {
				return guards.request(message)
			}
			return nil
		}
	}
	if validate := options.ValidateRequest; validate != nil {
		check := requestCheck
		requestCheck = func(message *sip.Message) error {
			if check != nil {
				if err := check(message); err != nil {
					return err
				}
			}
			return validate(message.ReadOnlyView())
		}
	}
	op.route = statefulRequestRoute{
		target: target, callID: callID, check: requestCheck, via: guards.via,
		checkWire: options.ValidateEncodedRequest, viaOverride: viaOverride,
	}
	if onWritten := options.OnWritten; onWritten != nil {
		var once sync.Once
		op.route.onWritten = func(at time.Time) { once.Do(func() { onWritten(at) }) }
	}
	attempt := &statefulRequestAttempt{op: op}
	tx, err := attempt.register(identity, func() error {
		if loopContextDone(caller.done) {
			return errTransportContextDone
		}
		if stageVia {
			if err := message.SetTopViaBranch([]byte(identity.Branch)); err != nil {
				return err
			}
		}
		if options.Transport != nil {
			held, err := e.holdStatelessTransportLocked(options.Transport)
			if err != nil {
				return err
			}
			op.delivery.selected = held
		}
		op.out = out.transfer("stateful request")
		return nil
	})
	if err != nil {
		e.logTransactionAdmission(err)
		if errors.Is(err, errTransportContextDone) {
			err = signaling.Cause(owned)
		}
		return nil, err
	}
	admitted = true
	if guards.admitted != nil {
		guards.admitted()
	}
	if !options.ReturnTransaction {
		defer tx.Release()
	}
	op.locate(ctx, tx.record, attempt)
	if options.ReturnTransaction {
		return tx, nil
	}
	return nil, nil
}

func startStatefulCaller(parent, caller context.Context, captured transactionSendContext) (signaling.Context, context.CancelFunc) {
	child, cancel := context.WithCancelCause(parent)
	signaling.WatchCaller(child, cancel, caller, captured.done)
	owned := signaling.NewContext(child, context.Background(), captured.done, captured.deadline, captured.hasDeadline)
	return owned, func() { cancel(nil) }
}

func (a *statefulRequestAttempt) register(identity transactionIdentity, stage func() error) (*Transaction, error) {
	e := a.op.delivery.endpoint
	e.mu.Lock()
	tx, err := e.registerTransactionLocked(identity, a.handle, stage)
	if err == nil {
		tx.record.statefulOwned = true
		tx.record.acceptResponse = a.op.response
		tx.record.setDiagnosticTrace(a.op.trace)
	}
	e.mu.Unlock()
	return tx, err
}

func (op *statefulRequestOperation) openSendContext() (context.Context, context.CancelFunc) {
	owned := op.delivery.ctx.(signaling.Context)
	child, stop := context.WithCancel(owned.Context)
	owned.Context = child
	return owned, stop
}

func (op *statefulRequestOperation) locate(caller context.Context, record *transactionRecord, attempt *statefulRequestAttempt) {
	// Only the location provider receives caller values; transport work sees
	// the owned context and the captured caller cancellation channel.
	location := op.delivery.ctx.(signaling.Context).WithValues(caller)
	locator := statelessOperation{
		endpoint: op.delivery.endpoint, ctx: location, trace: op.trace,
		pinnedWebSocket: op.delivery.pinnedWebSocket, routeDiagnosticsDeferred: true,
	}
	locator.locate(op.route.target, func(candidates []LocationCandidate, err error) {
		if err == nil && len(candidates) != 0 && candidates[0].Transport.IsWebSocket() &&
			compatibleWebSocketCandidate(op.route.target, candidates[0]) && !op.delivery.pinnedWebSocket.Address.IsValid() {
			// Handshake completion returns to the transaction lane, which owns
			// sending and also discards a late successful connection on close.
			go attempt.acquireFirstWebSocket(record, candidates)
			return
		}
		record.queueProtocolAction(func() { attempt.startFirst(record, candidates, err) }, nil)
	})
}

func (a *statefulRequestAttempt) acquireFirstWebSocket(record *transactionRecord, candidates []LocationCandidate) {
	candidate := candidates[0]
	transport, release, cause := a.op.acquire(candidate)
	record.queueProtocolAction(func() {
		record.recordLocationDiagnostic(a.op.trace, len(candidates), nil)
		a.startFirstAcquired(record, candidate, transport, release, cause)
	}, release)
}

func (a *statefulRequestAttempt) startFirst(record *transactionRecord, candidates []LocationCandidate, cause error) {
	if cause == nil && len(candidates) == 0 {
		cause = ErrInvalidLocation
	}
	record.recordLocationDiagnostic(a.op.trace, len(candidates), cause)
	if cause != nil {
		record.retireInLane(TransactionTransportFailure, 0, cause)
		return
	}
	candidate := candidates[0]
	a.unreliable = candidate.Transport.Info().Datagram
	if a.op.failoverEnabled() && a.unreliable {
		a.remaining = signaling.AlternateUDPPeers(candidate, candidates[1:])
		a.canRepeat = a.op.out.Message().BodyReplayable()
	}
	transport, release, err := a.op.acquire(candidate)
	a.startFirstAcquired(record, candidate, transport, release, err)
}

func (a *statefulRequestAttempt) startFirstAcquired(record *transactionRecord, candidate LocationCandidate, transport *Transport, release func(), err error) {
	if err != nil {
		record.retireInLane(TransactionTransportFailure, 0, err)
		return
	}
	record.recordTransportSelection(a.op.trace, candidate.Transport)
	defer release()
	if err := a.send(record, transport, candidate.Address, nil); err != nil {
		// Local preparation and hook rejection says nothing about whether
		// this destination could deliver the request.
		a.canRepeat = false
		record.retireInLane(TransactionTransportFailure, 0, err)
	}
}

func (op *statefulRequestOperation) failoverEnabled() bool {
	return op.options.EnableFailover && !op.options.ReturnTransaction
}

func (op *statefulRequestOperation) acquire(candidate LocationCandidate) (*Transport, func(), error) {
	if !compatibleWebSocketCandidate(op.route.target, candidate) {
		return nil, nil, ErrUnsuitableTransport
	}
	return op.delivery.acquire(candidate, op.route.target, op.options.TLSClientPolicy)
}

func (a *statefulRequestAttempt) send(record *transactionRecord, transport *Transport, peer netip.AddrPort, launchFailure *nonInviteLaunchFailure) error {
	op := a.op
	var prepared *SendContext
	var releaseCopy func()
	if len(a.remaining) != 0 && transport.Info().Datagram {
		// Complete the staged branch's placeholder before sizing the
		// clone. Each attempt writes Via again from its pinned transport.
		if err := writeRequestViaWithBranch(op.out.Message(), transport.Info(), transport.PublishedAddr(),
			op.options.DisableRPort, []byte(record.Identity.Branch)); err != nil {
			return err
		}
		prepared, releaseCopy = op.cloneForAttempt()
	}
	cloned := prepared != nil
	if !cloned {
		if launchFailure != nil && len(a.remaining) != 0 {
			return ErrEndpointCapacity
		}
		a.remaining = nil
		prepared = op.out.Retain()
	} else {
		defer releaseCopy()
	}
	if prepared == nil {
		return ErrInvalidTransaction
	}
	defer func() {
		if prepared.live() {
			prepared.Release()
		}
	}()
	a.canRepeat = cloned
	a.sending = prepared.Message()
	defer func() { a.sending = nil }()
	_, _, err := record.sendNonInviteClientInLane(op.openSendContext, prepared, transport, peer, TransactionClientOptions{
		DisableRPort: op.options.DisableRPort, MaxRetransmissions: op.options.MaxRetransmissions,
	}, &op.route, launchFailure)
	return err
}

func (op *statefulRequestOperation) cloneForAttempt() (*SendContext, func()) {
	message := op.out.Message()
	if !message.BodyReplayable() {
		return nil, nil
	}
	charge, err := message.RequiredCapacity()
	if err != nil {
		return nil, nil
	}
	e := op.delivery.endpoint
	// A logical Route that is hidden from the wire is still copied by
	// Clone. Budget the stored header extents in addition to the size
	// bound for emitted fields and body.
	limit := e.limits.TransactionReplayBytes
	for index := range message.HeaderCount() {
		header, _ := message.HeaderAt(index)
		for _, size := range []int{len(header.WireName()), len(header.Value())} {
			if size > limit-charge {
				return nil, nil
			}
			charge += size
		}
	}
	e.mu.Lock()
	if e.closing || charge > limit-e.transactionReplayBytes {
		e.mu.Unlock()
		return nil, nil
	}
	e.transactionReplayBytes += charge
	e.mu.Unlock()
	release := func() {
		e.mu.Lock()
		e.transactionReplayBytes -= charge
		e.mu.Unlock()
	}
	cloned, err := message.Clone()
	if err != nil {
		release()
		return nil, nil
	}
	out := newSendContext(e, cloned)
	out.shared.forwardRequest = op.out.shared.forwardRequest
	out.shared.forwardStrictRoute = op.out.shared.forwardStrictRoute
	return out, release
}

func (a *statefulRequestAttempt) handle(tx *Transaction, event TransactionEvent) {
	op := a.op
	switch event.State {
	case TransactionCalling:
		client := &tx.record.client
		a.unreliable = client.unreliable
		a.canRepeat = a.canRepeat && a.sending.BodyReplayable()
		if client.replay != nil {
			op.options.PendingTransport.set(client.replay.transport)
		} else {
			op.options.PendingTransport.set(client.transport)
		}
	case TransactionCompleted, TransactionTerminated:
		if !a.ended {
			a.ended = true
			op.options.PendingTransport.clear()
			advanced := a.advance(tx.record, event)
			if advanced && event.Kind == TransactionTransportFailure {
				tx.record.markDiagnosticFailover()
			}
			a.remaining = nil
			if !advanced {
				op.finish(tx, event)
			}
		}
	}
	if op.observe != nil {
		op.observe(tx, event)
	}
}

func (a *statefulRequestAttempt) advance(record *transactionRecord, event TransactionEvent) bool {
	op := a.op
	if !a.unreliable || !a.canRepeat || op.delivery.canceled() {
		return false
	}
	if !signaling.CanFailover(event.Kind, event.StatusCode, event.Previous) {
		return false
	}
	pending, advanced := signaling.AdvanceAlternates(&a.remaining, func() bool {
		return !op.delivery.canceled()
	}, func(candidate LocationCandidate, remaining []LocationCandidate) (signaling.AlternateOutcome, *statefulAlternateLaunch, bool) {
		outcome, launch := op.tryAlternate(record, candidate, remaining)
		replayable := launch != nil && launch.failure.kind == TransactionTransportFailure && launch.attempt.canRepeat
		return outcome, launch, replayable
	}, func(launch *statefulAlternateLaunch) {
		launch.discard(record)
	})
	if pending != nil {
		// The alternate already holds its event lane. Release this lane
		// before its completion callback can call into this transaction.
		e := record.endpoint
		e.mu.Lock()
		record.afterEventLane = pending.settle
		e.mu.Unlock()
	}
	return advanced
}

func (op *statefulRequestOperation) tryAlternate(source *transactionRecord, candidate LocationCandidate, remaining []LocationCandidate) (signaling.AlternateOutcome, *statefulAlternateLaunch) {
	transport, release, err := op.acquire(candidate)
	if err != nil {
		return signaling.AlternateSkip, nil
	}
	defer release()
	branch := transactionBranchCookie + string(newRequestIdentifier())
	identity := source.Identity
	key := transaction.NewClientKey(branch, identity.Method)
	nextIdentity, err := transaction.NewIdentity(key, branch, identity.Method, identity.CSeq, transactionMergeKey{})
	if err != nil {
		return signaling.AlternateStop, nil
	}
	next := &statefulRequestAttempt{op: op, remaining: remaining}
	tx, err := next.register(nextIdentity, nil)
	if err != nil {
		source.recordTransactionAdmission(err)
		return signaling.AlternateStop, nil
	}
	defer tx.Release()
	return next.launchAlternate(tx.record, source, transport, candidate)
}

func (a *statefulRequestAttempt) launchAlternate(record, source *transactionRecord, transport *Transport, candidate LocationCandidate) (signaling.AlternateOutcome, *statefulAlternateLaunch) {
	e := record.endpoint
	e.mu.Lock()
	if record.waitEventLaneLocked() != nil {
		e.mu.Unlock()
		// Once registered, this attempt owns any concurrent retirement.
		return signaling.AlternateStarted, nil
	}
	hold := record.claimEventLaneLocked()
	e.mu.Unlock()
	retainLane := false
	defer func() {
		if !retainLane {
			record.releaseEventLaneTo(hold, source)
		}
	}()
	record.recordTransportSelection(a.op.trace, candidate.Transport)
	var failure nonInviteLaunchFailure
	if err := a.send(record, transport, candidate.Address, &failure); err != nil {
		a.ended = true
		record.retireInLane(TransactionTransportFailure, 0, err)
		return signaling.AlternateStop, nil
	}
	if failure.err != nil {
		a.op.options.PendingTransport.clear()
		record.cleanupNonInviteClient()
	}
	retainLane = true
	return signaling.AlternateStarted, &statefulAlternateLaunch{attempt: a, record: record, hold: hold, failure: failure}
}

// A committed alternate keeps its lane until the source attempt exits.
// While moving past synchronous failures, keep only the latest launch.
type statefulAlternateLaunch struct {
	attempt *statefulRequestAttempt
	record  *transactionRecord
	hold    lifetime.Ref
	failure nonInviteLaunchFailure
}

func (launch *statefulAlternateLaunch) discard(source *transactionRecord) {
	if launch.failure.err != nil {
		launch.attempt.ended = true
	}
	launch.settleTo(source)
}

func (launch *statefulAlternateLaunch) settle() {
	launch.settleTo(nil)
}

func (launch *statefulAlternateLaunch) settleTo(source *transactionRecord) {
	defer launch.record.releaseEventLaneTo(launch.hold, source)
	if launch.failure.err != nil {
		launch.attempt.remaining = nil
		launch.record.retireInLane(launch.failure.kind, 0, launch.failure.err)
		if source != nil {
			launch.record.markDiagnosticFailover()
		}
	}
}

func (op *statefulRequestOperation) finish(tx *Transaction, event TransactionEvent) {
	if !op.done.CompareAndSwap(false, true) {
		return
	}
	op.cancel()
	op.delivery.selected.Release()
	op.out.Release()
	complete := op.complete
	op.complete = nil
	if complete != nil {
		if event.Kind == TransactionEndpointShutdown {
			event.Err = ErrEndpointClosed
		}
		complete(tx, event)
	}
}
