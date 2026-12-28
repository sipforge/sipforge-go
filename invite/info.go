package invite

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// InfoEvent contains the exact dialog and an owned read-only INFO request,
// including its counted body. OnInfo returns zero for 200 or an explicit
// non-INVITE final response code. An invalid disposition produces 500.
type InfoEvent struct {
	Dialog  sipforge.DialogKey
	Request sipforge.MessageView
}

// Body returns the counted payload of the owned request. It returns nil
// when no body is available. Treat its borrowed bytes as read-only.
func (e InfoEvent) Body() *sip.Body {
	if request, ok := e.Request.(interface{ Body() *sip.Body }); ok {
		return request.Body()
	}
	return nil
}

// InfoResult describes one terminal INFO outcome. Response is an owned
// read-only snapshot when a final response was received. Err describes a
// local failure, independently of any received SIP status.
type InfoResult struct {
	Dialog     sipforge.DialogKey
	StatusCode int
	Response   sipforge.MessageView
	Err        error
}

// The session mutex protects the exact sends currently being encoded.
type infoSessionState struct {
	requests map[*sip.Message]*infoRequestWire
	replies  map[infoWireKey]infoReplyWire
}

// PrepareInfo builds an owned, editable INFO request for a live early or
// confirmed branch. A zero key selects the current dialog. Preparing a
// request does not consume a sequence number or start a transaction.
func (s *Session) PrepareInfo(key sipforge.DialogKey) (*sipforge.SendContext, error) {
	r, err := s.session()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	dialog := r.infoDialogLocked(key)
	r.mu.Unlock()
	if dialog == nil {
		return nil, sipforge.ErrDialogState
	}
	defer dialog.Release()
	method, _ := sip.BorrowMethod([]byte("INFO"))
	return dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
}

// SendInfo submits ordinary INFO. Acceptance transfers out, including
// while route selection is pending, and invokes any done callback once.
// Immediate rejection preserves out and does not invoke done. Serialize
// access to the request through submission. The context bounds routing and
// initial transmission. Managed Trickle ICE uses the candidate queue.
func (s *Session) SendInfo(ctx context.Context, out *sipforge.SendContext, done func(*Session, InfoResult)) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	return r.sendInfo(ctx, out, false, done)
}

func (r *sessionRecord) sendManagedInfo(ctx context.Context, out *sipforge.SendContext, done func(*Session, InfoResult)) error {
	return r.sendInfo(ctx, out, true, done)
}

func (r *sessionRecord) sendInfo(ctx context.Context, out *sipforge.SendContext, managed bool, done func(*Session, InfoResult)) error {
	message := out.Message()
	if ctx == nil || message == nil || !message.IsRequest() || !isInfoMethod(message.Method()) {
		return sipforge.ErrInvalidTransaction
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	wire := &infoRequestWire{managed: managed}
	if managed {
		body, code := inspectTrickleInfoRequest(message)
		if code != 0 {
			return ErrInvalidTrickleICE
		}
		wire.body = body
	} else if hasTrickleInfoPackage(message) {
		return ErrInvalidTrickleICE
	}
	preparedBy := out.Dialog()
	if preparedBy == nil || preparedBy.Endpoint() != r.service.endpoint {
		preparedBy.Release()
		return sipforge.ErrInvalidDialog
	}
	key := preparedBy.Info().Key
	preparedBy.Release()
	if !r.retain() {
		return sipforge.ErrDialogState
	}
	ctx, cancel := context.WithTimeout(ctx, r.service.endpoint.TransactionTimers().TD)
	r.mu.Lock()
	dialog := r.infoDialogLocked(key)
	if dialog == nil {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return sipforge.ErrDialogState
	}
	flow, tls := r.clientUpdateRouteLocked()
	r.mu.Unlock()
	held := out.Retain()
	op := &infoSend{r: r, cancel: cancel, callback: done, key: key, original: out, wire: wire}
	if err := r.locateModificationRequest(ctx, held, flow, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer flow.Release()
		if err == nil {
			err = op.dispatch(ctx, held, dialog, transport, peer)
		}
		if err != nil {
			held.Release()
			op.reject(err)
		}
	}); err != nil {
		held.Release()
		dialog.Release()
		flow.Release()
		op.reject(err)
	}
	return op.accept()
}

type infoSend struct {
	r        *sessionRecord
	cancel   context.CancelFunc
	callback func(*Session, InfoResult)
	key      sipforge.DialogKey
	wire     *infoRequestWire
	once     sync.Once
	mu       sync.Mutex
	original *sipforge.SendContext
	err      error
}

func (op *infoSend) dispatch(ctx context.Context, out *sipforge.SendContext, dialog *sipforge.Dialog, transport *sipforge.Transport, peer netip.AddrPort) error {
	r := op.r
	message := out.Message()
	r.mu.Lock()
	current := r.infoDialogLocked(op.key)
	if current == nil || r.info.requests[message] != nil ||
		op.wire.managed && !r.managedTrickleInfoCurrentLocked(op.key, op.wire.body) {
		r.mu.Unlock()
		current.Release()
		return sipforge.ErrDialogState
	}
	if r.info.requests == nil {
		r.info.requests = make(map[*sip.Message]*infoRequestWire)
	}
	r.info.requests[message] = op.wire
	r.mu.Unlock()
	current.Release()
	defer func() {
		r.mu.Lock()
		delete(r.info.requests, message)
		r.mu.Unlock()
	}()
	options := sipforge.DialogSendOptions{Transport: transport, Peer: peer}
	if op.wire.managed {
		options.OnWritten = func() {
			_ = op.accept()
			r.noteTrickleInfoTransmitted(op.key, op.wire.body)
		}
	}
	tx, err := dialog.SendRequest(ctx, out, options, op.transaction)
	tx.Release()
	return err
}

// A synchronous transaction owner can run before SendRequest returns.
// Publish transfer first so callbacks always see the accepted ownership.
func (op *infoSend) accept() error {
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.err == nil && op.original != nil {
		op.original.Release()
		op.original = nil
	}
	return op.err
}

func (op *infoSend) reject(err error) {
	op.mu.Lock()
	accepted := op.original == nil
	op.original, op.err = nil, err
	op.mu.Unlock()
	op.complete(InfoResult{Dialog: op.key, Err: err}, accepted)
}

func (op *infoSend) complete(result InfoResult, accepted bool) {
	op.once.Do(func() {
		defer op.r.release(false)
		op.cancel()
		if accepted && op.callback != nil {
			op.r.withBorrowedSession(func(s *Session) { op.callback(s, result) })
		}
	})
}

func (op *infoSend) transaction(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	// The native event supplies the outcome after ownership transfers.
	_ = op.accept()
	op.r.reportTransaction(tx, event)
	result := InfoResult{Dialog: op.key, StatusCode: event.StatusCode, Err: event.Err}
	switch {
	case event.Kind == sipforge.TransactionReceive && event.State == sipforge.TransactionCompleted &&
		event.StatusCode >= 200 && event.Err == nil && event.Receive != nil:
		message, err := event.Receive.Message().Clone()
		if err == nil {
			result.Response = message.ReadOnlyView()
		} else {
			result.Err = err
		}
	case event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed:
		if result.Err == nil {
			result.Err = sipforge.ErrTransactionState
		}
	default:
		return
	}
	op.complete(result, true)
}

type infoUsage struct {
	r       *sessionRecord
	key     sipforge.DialogKey
	mu      sync.Mutex
	pending map[*sipforge.Transaction]*infoServerRequest
}

type infoServerRequest struct {
	ctx          context.Context
	cancel       context.CancelFunc
	stop         func() bool
	hold         *sipforge.Transaction // Owned by stop or the watchdog callback.
	packageName  string
	validPackage bool
	managedCode  int
	managedRecv  InfoPackageSet
	wire         infoWireKey

	started   bool // Protected by infoUsage.mu, as are notify and retries.
	notify    func()
	retry     *sipforge.SendContext
	stopRetry func()
}

func (r *sessionRecord) registerInfoUsage(dialog *sipforge.Dialog) (*sipforge.DialogUsage, error) {
	u := &infoUsage{r: r, key: dialog.Info().Key}
	method, _ := sip.BorrowMethod([]byte("INFO"))
	return dialog.AddUsage(sipforge.DialogUsageOptions{
		MethodToken: method, Receive: u.claim, OnTransaction: u.transaction,
		ObserveRequest: func(dialog *sipforge.Dialog, in *sipforge.ReceiveContext) {
			r.noteInfoPeerRequest(dialog.Info().Key, in.Message().Method())
		},
	})
}

func (u *infoUsage) claim(_ *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
	tx := in.Transaction()
	if tx == nil {
		return false
	}
	if !u.r.retain() {
		retirePeerBYE(tx)
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), u.r.service.endpoint.TransactionTimers().TD)
	request := &infoServerRequest{ctx: ctx, cancel: cancel, hold: tx.Retain()}
	request.packageName, request.validPackage = infoPackageName(in.Message())
	if request.validPackage && request.packageName == trickleOption {
		// Receive still owns the dialog's request lane. Apply the fragment
		// before a later request can close this generation and independently
		// of any application transaction callback.
		request.managedCode, request.managedRecv, request.notify = u.r.receiveTrickleInfo(u.key, in.Message())
	}
	u.mu.Lock()
	if u.pending == nil {
		u.pending = make(map[*sipforge.Transaction]*infoServerRequest)
	}
	u.pending[tx] = request
	request.stop = context.AfterFunc(ctx, func() { u.expire(tx, request) })
	u.mu.Unlock()
	return true
}

func (u *infoUsage) expire(tx *sipforge.Transaction, request *infoServerRequest) {
	defer request.hold.Release()
	u.mu.Lock()
	known := u.pending[tx] == request
	started := request.started
	var notify func()
	if known {
		notify, request.notify = request.notify, nil
	}
	if known && !started {
		delete(u.pending, tx)
	}
	u.mu.Unlock()
	if !known {
		return
	}
	if notify != nil {
		defer notify()
	}
	if started {
		retireUnansweredRequest(request.hold)
	} else {
		// Endpoint shutdown can race with the receive claim before the
		// transaction installs the callbacks that would settle this hold.
		retirePeerBYE(request.hold)
		u.r.release(false)
	}
}

func (u *infoUsage) transaction(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	u.mu.Lock()
	pending := u.pending[tx]
	if pending != nil {
		pending.started = true
	}
	u.mu.Unlock()
	if pending == nil {
		return
	}
	u.r.reportTransaction(tx, event)
	switch {
	case event.Kind == sipforge.TransactionReceive && event.Previous == sipforge.TransactionNull:
		u.respond(tx, pending, event.Receive)
	case event.Kind == sipforge.TransactionTransmit && event.StatusCode >= 200:
		u.complete(tx, pending)
	case event.Kind == sipforge.TransactionTransportFailure && event.AttemptedStatusCode >= 200:
		if !u.retryResponse(tx, pending, event.Err) {
			u.complete(tx, pending)
			retireUnansweredRequest(tx)
		}
	case event.State == sipforge.TransactionTerminated || event.State == sipforge.TransactionDestroyed:
		u.complete(tx, pending)
	}
}

func (u *infoUsage) respond(tx *sipforge.Transaction, pending *infoServerRequest, in *sipforge.ReceiveContext) {
	r := u.r
	code, recv := 200, InfoPackageSet{}
	name := pending.packageName
	managed := name == trickleOption
	r.mu.Lock()
	open := r.infoDialogLocked(u.key)
	if name != "" {
		info, _ := r.trickleInfoLocked(u.key)
		recv = info.LocalRecvInfo
	}
	r.mu.Unlock()
	switch {
	case open == nil:
		code = 481
	case !pending.validPackage:
		code = 400
	case managed:
		code, recv = pending.managedCode, pending.managedRecv
	case name != "" && (!recv.Present || !slices.Contains(recv.Packages, name)):
		code = 469
	case r.options.OnInfo != nil:
		request := snapshotSessionResponse(in)
		if request == nil {
			code = 500
		} else {
			r.withBorrowedSession(func(s *Session) {
				code = r.options.OnInfo(s, InfoEvent{Dialog: u.key, Request: request})
			})
		}
	}
	open.Release()
	if code == 0 {
		code = 200
	} else if code < 200 || code > 699 || code == 408 {
		code = 500
	}
	if code == 469 {
		recv.Present = true
	} else {
		recv = InfoPackageSet{}
	}
	out, err := newInfoResponse(r.service.endpoint, in, code, managed, recv)
	if err == nil {
		pending.wire = infoMessageKey(out.Message(), true)
		r.mu.Lock()
		if r.info.replies == nil {
			r.info.replies = make(map[infoWireKey]infoReplyWire)
		}
		r.info.replies[pending.wire] = infoReplyWire{code: code, recv: recv}
		r.mu.Unlock()
		transport := in.Transport().Info().Type
		if transport == sipforge.TransportUDP || transport == sipforge.TransportUDP6 {
			backup, _ := newInfoResponse(r.service.endpoint, in, code, managed, recv)
			u.mu.Lock()
			pending.retry = backup
			u.mu.Unlock()
		}
		if err = sendInfoResponse(tx, pending.ctx, out); err == nil || u.retryResponse(tx, pending, err) {
			return
		}
	}
	u.complete(tx, pending)
	retireUnansweredRequest(tx)
}

func sendInfoResponse(tx *sipforge.Transaction, ctx context.Context, out *sipforge.SendContext) error {
	result, _, err := tx.SendResponse(ctx, out)
	if err != nil {
		out.Release()
		return err
	}
	return result.Err
}

// A just-sent provisional replay can still own the UDP write direction
// when its peer's INFO arrives. Retry that capacity failure once on the
// same transaction using the already staged final and willingness.
func (u *infoUsage) retryResponse(tx *sipforge.Transaction, pending *infoServerRequest, err error) bool {
	if !errors.Is(err, sipforge.ErrEndpointCapacity) {
		return false
	}
	delay := u.r.service.endpoint.TransactionTimers().T1 / 4
	deadline, _ := pending.ctx.Deadline()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending[tx] != pending || pending.retry == nil || pending.stopRetry != nil ||
		pending.ctx.Err() != nil || time.Until(deadline) <= delay {
		return false
	}
	held := tx.Retain()
	if held == nil {
		return false
	}
	timer := time.AfterFunc(delay, func() {
		defer held.Release()
		u.mu.Lock()
		if u.pending[tx] != pending {
			u.mu.Unlock()
			return
		}
		out := pending.retry
		pending.retry, pending.stopRetry = nil, nil
		u.mu.Unlock()
		if err := sendInfoResponse(held, pending.ctx, out); err != nil {
			u.complete(tx, pending)
			retireUnansweredRequest(held)
		}
	})
	pending.stopRetry = func() {
		if timer.Stop() {
			held.Release()
		}
	}
	return true
}

func (u *infoUsage) complete(tx *sipforge.Transaction, pending *infoServerRequest) {
	u.mu.Lock()
	if u.pending[tx] != pending {
		u.mu.Unlock()
		return
	}
	delete(u.pending, tx)
	retry, stopRetry := pending.retry, pending.stopRetry
	pending.retry, pending.stopRetry = nil, nil
	notify := pending.notify
	pending.notify = nil
	u.mu.Unlock()
	if stopRetry != nil {
		stopRetry()
	}
	retry.Release()
	if pending.stop() {
		pending.hold.Release()
	}
	pending.cancel()
	r := u.r
	r.mu.Lock()
	delete(r.info.replies, pending.wire)
	r.mu.Unlock()
	defer r.release(false)
	defer r.flushNotifications()
	if notify != nil {
		notify()
	}
}
