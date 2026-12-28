package endpoint

import (
	"cmp"
	"errors"
	"slices"

	"github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/sip"
)

var errReceiveModuleNotFound = errors.New("receive module position was not found")

// ReceiveDispatchOptions selects a starting position in receive order. The
// zero value traverses from the beginning with no priority restriction.
type ReceiveDispatchOptions struct {
	// Start selects an inclusive origin. Zero starts at the beginning.
	Start ModuleID
	// Offset skips module positions before optional priority filtering.
	Offset int
	// MinPriority, if set, includes only priorities at least this value.
	MinPriority *int
}

// DispatchReceive calls receive hooks through the first handled result.
// Use a context from this endpoint while its receive borrow or owned clone
// is live. A missing origin or offset outside traversal returns an error
// before invoking any hook. Callbacks run outside the endpoint lock.
// A transaction owner redispatching a cloned matching receive synchronously
// must resume after the transaction stage.
func (e *Endpoint) DispatchReceive(in *ReceiveContext, options ReceiveDispatchOptions) (bool, error) {
	const op = "dispatch received message"
	if e == nil || e.done == nil {
		return false, endpointError(op, "", ErrEndpointClosed)
	}
	if in == nil || in.message == nil || in.endpoint != e {
		return false, endpointError(op, "", errors.New("receive context is not live on this endpoint"))
	}
	if options.Offset < 0 {
		return false, endpointError(op, "", errors.New("receive dispatch offset is negative"))
	}

	snapshot, release, open := e.acquireOpenModules()
	defer release()
	if !open {
		return false, endpointError(op, "", ErrEndpointClosed)
	}
	position := 0
	if options.Start != 0 {
		position = slices.IndexFunc(snapshot, func(reg *moduleRegistration) bool {
			return reg.id == options.Start
		})
		if position < 0 {
			return false, endpointError(op, "", errReceiveModuleNotFound)
		}
	}
	snapshot = snapshot[position:]
	if options.Offset > 0 && options.Offset >= len(snapshot) {
		return false, endpointError(op, "", errReceiveModuleNotFound)
	}
	snapshot = snapshot[options.Offset:]
	if options.MinPriority != nil {
		minimum := *options.MinPriority
		start, _ := slices.BinarySearchFunc(snapshot, minimum, func(reg *moduleRegistration, priority int) int {
			return cmp.Compare(reg.module.Priority, priority)
		})
		snapshot = snapshot[start:]
	}
	return dispatchReceive(in, snapshot), nil
}

func dispatchReceive(in *ReceiveContext, modules []*moduleRegistration) bool {
	previousScope, previousDialog, previousTransaction := in.dispatch, in.dialog, in.transaction
	in.dispatch = receiveDialogDispatch{active: true}
	defer func() {
		scope := in.dispatch
		in.dispatch = previousScope
		if scope.dialog != nil {
			in.dialog, in.transaction = previousDialog, previousTransaction
		}
		scope.transaction.Release()
		scope.dialog.Release()
	}()
	request := in.message.IsRequest()
	for _, reg := range modules {
		receive := reg.module.ReceiveResponse
		if request {
			receive = reg.module.ReceiveRequest
		}
		if receive != nil && receive(in) {
			return true
		}
	}
	return false
}

// receiveFrame borrows one selected frame and scratch from the transport.
// A false result means a frame holder still owns that backing, so the reader
// must replace both before its next receive.
func (e *Endpoint) receiveFrame(parser *sip.Parser, frame []byte, scratch *sip.Scratch, transport *Transport, meta receiveMetadata, backingBytes int, observer func(*ReceiveContext)) (reuse bool) {
	return e.receiveFrameWithStorage(parser, frame, scratch, transport, meta, backingBytes, nil, observer)
}

func (e *Endpoint) receiveStreamFrame(parser *sip.Parser, frame []byte, scratch *sip.Scratch, transport *Transport, meta receiveMetadata, storage *frame.Storage) bool {
	return e.receiveFrameWithStorage(parser, frame, scratch, transport, meta, storage.Capacity(), storage, nil)
}

func (e *Endpoint) receiveFrameWithStorage(parser *sip.Parser, frame []byte, scratch *sip.Scratch, transport *Transport, meta receiveMetadata, backingBytes int, storage *frame.Storage, observer func(*ReceiveContext)) (reuse bool) {
	backingBytes = max(backingBytes, cap(frame))
	frame = slices.Clip(frame)
	var message *sip.Message
	var err error
	if validResponsePeer(meta.peer) && responseNetworkTransport(transport.Info().Type) {
		message, err = parser.ParseReceived(frame, scratch, meta.peer)
	} else {
		message, err = parser.ParseReadOnly(frame, scratch)
	}
	if err != nil {
		e.logUntracedDiagnosticError(LogDebug, "sip", "parse", "SIP message rejected", err)
		return true
	}
	in := &ReceiveContext{
		message: message, endpoint: e, transport: transport, meta: meta,
		wire: frame, backingBytes: backingBytes, storage: storage,
	}
	reuse = true
	defer func() {
		if in.backing != nil {
			reuse = in.backing.EndBorrow()
		}
		*in = ReceiveContext{}
	}()
	_, _ = e.DispatchReceive(in, ReceiveDispatchOptions{})
	if observer != nil {
		observer(in)
	}
	return reuse
}
