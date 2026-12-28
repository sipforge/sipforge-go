package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// MessageView exposes a received message for the lifetime of its borrow.
// Copying the interface does not extend that lifetime. Clone before editing.
type MessageView interface {
	// IsRequest reports whether the start line describes a request.
	IsRequest() bool
	// StatusCode returns the response status or zero for a request.
	StatusCode() int
	// Method returns the request method or an invalid value for a response.
	Method() sip.Method
	// HeaderCount returns the number of ordered header rows.
	HeaderCount() int
	// HeaderAt borrows the header at a zero-based index.
	HeaderAt(index int) (sip.Header, bool)
	// Clone copies the message into independent, editable storage.
	Clone() (*sip.Message, error)
}

var _ MessageView = (*sip.Message)(nil)

type receiveMetadata struct {
	peer         netip.AddrPort
	udpBinding   uint64
	datagramSize int
	streamBytes  int
	receivedAt   time.Time
}

// ReceiveContext associates a received message with its transport and frame
// metadata. Ingress provides a borrow valid through the callback. Use Clone
// for an owned copy. Use the context by pointer and serialize all operations on
// it, including holding its frame and reading or setting module data. Distinct
// retained FrameRef handles can be read and released independently.
type ReceiveContext struct {
	message            *sip.Message
	endpoint           *Endpoint
	transport          *Transport
	transaction        *Transaction
	dialog             *dialogRecord
	explicitInviteFork bool
	dispatch           receiveDialogDispatch
	meta               receiveMetadata
	wire               []byte
	backingBytes       int
	storage            *frame.Storage
	backing            *frame.Backing
	private            map[ModuleID]any
	ref                lifetime.Ref
}

// Peer returns the observed network source. It returns false for a local loop.
func (in *ReceiveContext) Peer() (netip.AddrPort, bool) {
	if in == nil || in.message == nil || !in.meta.peer.IsValid() {
		return netip.AddrPort{}, false
	}
	return in.meta.peer, true
}

// DatagramSize reports the received packet length, including any octets after
// the selected SIP extent. For local delivery it reports the counted wire size.
// Stream receives report zero.
func (in *ReceiveContext) DatagramSize() int {
	if in == nil || in.message == nil {
		return 0
	}
	return in.meta.datagramSize
}

// StreamBytes reports the available stream bytes at this frame's start when
// decoded, including any bytes of following frames. Datagram receives report
// zero. The counted SIP frame is available from FrameBytes.
func (in *ReceiveContext) StreamBytes() int {
	if in == nil || in.message == nil {
		return 0
	}
	return in.meta.streamBytes
}

// ReceivedAt reports when the data completing the frame was received.
func (in *ReceiveContext) ReceivedAt() time.Time {
	if in == nil || in.message == nil {
		return time.Time{}
	}
	return in.meta.receivedAt
}

// FrameBytes borrows the read-only, counted SIP extent. Its capacity equals
// its length and excludes any datagram surplus or following stream data. Use
// it while in is valid.
func (in *ReceiveContext) FrameBytes() []byte {
	if in == nil || in.message == nil {
		return nil
	}
	return in.wire
}

// Transport borrows the receiving transport while in is valid. Do not release
// the returned handle.
func (in *ReceiveContext) Transport() *Transport {
	if in == nil || in.message == nil {
		return nil
	}
	return in.transport
}

// Transaction borrows the associated transaction during its owner callback,
// during dialog dispatch, or while the context carries an initial server
// dialog association.
// Retain the transaction to keep an independent handle after the scope ends.
func (in *ReceiveContext) Transaction() *Transaction {
	if in == nil || in.message == nil {
		return nil
	}
	if in.transaction != nil {
		return in.transaction
	}
	if in.dialog == nil || in.dispatch.dialog != nil || in.message.Method().Kind() == sip.MethodAck {
		return nil
	}
	e := in.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if tx := in.dialog.initialTx; tx != nil && tx.registration.Valid() {
		return tx.borrowed
	}
	return nil
}

// Dialog acquires an independently releasable handle to the dialog
// associated with this receive scope. A wire identity alone does not attach
// a dialog. Use DialogKey and FindDialog for explicit request lookup.
func (in *ReceiveContext) Dialog() *Dialog {
	if in == nil || in.message == nil {
		return nil
	}
	if in.dialog != nil {
		e := in.endpoint
		e.mu.Lock()
		defer e.mu.Unlock()
		return in.dialog.retain("receive dialog lookup")
	}
	if !in.message.IsRequest() {
		return nil
	}
	return in.transaction.Dialog()
}

// InviteForkClaimed reports whether the dialog associated with this initial
// INVITE response was claimed through Fork in OnEarlyFork or OnFork. The
// claim follows the dialog through later responses for that branch. Clones
// do not preserve scoped associations.
func (in *ReceiveContext) InviteForkClaimed() bool {
	if in == nil || in.message == nil || in.message.IsRequest() || in.dialog == nil || in.transaction == nil {
		return false
	}
	in.endpoint.mu.Lock()
	defer in.endpoint.mu.Unlock()
	return in.dialog.initialTx == in.transaction.record && in.dialog.activity.ForkClaimed()
}

// DialogKey copies a complete incoming request identity. To is the local
// party and From is the remote party. The returned key can outlive in.
func (in *ReceiveContext) DialogKey() (DialogKey, error) {
	const op = "derive incoming SIP dialog key"
	if in == nil || in.message == nil || !in.message.IsRequest() {
		return DialogKey{}, endpointError(op, "", ErrInvalidDialog)
	}
	key, err := dialogMessageKey(in.message)
	return key, endpointError(op, "", err)
}

// dialogMessageKey uses the party orientation of a received request or a
// response to that request.
func dialogMessageKey(message *sip.Message) (DialogKey, error) {
	return dialogMessageKeyFor(message, false)
}

func dialogMessageKeyFor(message *sip.Message, allowUntaggedTo bool) (DialogKey, error) {
	return dialog.KeyFromMessage(message, allowUntaggedTo)
}

// Message borrows the read-only message. A nil or empty context returns nil.
func (in *ReceiveContext) Message() MessageView {
	if in == nil || in.message == nil {
		return nil
	}
	return in.message
}

// Clone copies the read-only message, frame and receive metadata and retains
// the same transport. The copy has no module data or scoped associations.
// It survives the source callback and may be redispatched while its endpoint
// is live. Release the copy after use. To edit the parsed values, clone
// Message() instead.
func (in *ReceiveContext) Clone() (*ReceiveContext, error) {
	const op = "clone received message"
	if in == nil || in.message == nil || in.transport == nil {
		return nil, endpointError(op, "", errors.New("receive context has no live message or transport"))
	}
	ref, err := in.transport.retainReceiveTransport()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	state := in.transport.state
	owned := false
	defer func() {
		if !owned {
			ref.Release()
			state.dropExternalHold()
		}
	}()
	message, err := in.message.Clone()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	clone := &ReceiveContext{
		message: message.ReadOnlyView(), endpoint: in.endpoint,
		transport: in.transport, meta: in.meta, ref: ref,
		wire: slices.Clip(bytes.Clone(in.wire)),
	}
	owned = true
	return clone, nil
}

// Release frees an owned clone and its transport reference. Call it once
// after using the clone. A borrowed receive context has no release obligation.
func (in *ReceiveContext) Release() {
	if in == nil || !in.ref.Valid() {
		return
	}
	in.ref.Release()
	in.transport.state.dropExternalHold()
	in.message, in.endpoint, in.transport, in.private, in.wire = nil, nil, nil, nil, nil
	in.transaction, in.dialog = nil, nil
	in.meta = receiveMetadata{}
	if !in.ref.IsTracked() {
		in.ref = lifetime.Ref{}
	}
}

// SetModuleData sets a private value for a registered module on this context.
// A nil value is present until the context ends. Clone omits all module data.
func (in *ReceiveContext) SetModuleData(id ModuleID, value any) error {
	const op = "set receive module data"
	if in == nil || in.message == nil || in.endpoint == nil {
		return endpointError(op, "", errors.New("receive context has no live message"))
	}
	e := in.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, reg := range e.modules.entries {
		if reg.id != id || (reg.state != moduleStarted && reg.pins == 0) {
			continue
		}
		if _, exists := in.private[id]; !exists && len(in.private) >= e.limits.Modules {
			return endpointError(op, "", ErrEndpointCapacity)
		}
		if in.private == nil {
			in.private = make(map[ModuleID]any)
		}
		in.private[id] = value
		return nil
	}
	return endpointError(op, "", errReceiveModuleNotFound)
}

// ModuleData returns the private value previously set for id on this context.
func (in *ReceiveContext) ModuleData(id ModuleID) (any, bool) {
	if in == nil || in.message == nil {
		return nil, false
	}
	value, ok := in.private[id]
	return value, ok
}

func (e *Endpoint) parseReceiveContext(src []byte, scratch *sip.Scratch) (*ReceiveContext, error) {
	if e == nil {
		return nil, endpointError("parse received message", "", ErrEndpointClosed)
	}
	e.mu.Lock()
	parser := e.parser
	e.mu.Unlock()
	if parser == nil {
		return nil, endpointError("parse received message", "", ErrEndpointClosed)
	}
	in, err := parseReceiveWithParser(parser, src, scratch)
	if err != nil {
		return nil, err
	}
	in.endpoint = e
	return in, nil
}

func parseReceiveWithParser(parser *sip.Parser, src []byte, scratch *sip.Scratch) (*ReceiveContext, error) {
	message, err := parser.ParseReadOnly(src, scratch)
	if err != nil {
		return nil, endpointError("parse received message", "", err)
	}
	return &ReceiveContext{message: message}, nil
}

// TransactionKey derives an independent key using the received top Via and
// the supplied role and SIP method.
// The key can outlive the receive scope. Deriving it acquires no reference.
func (in *ReceiveContext) TransactionKey(role TransactionRole, method sip.Method) (TransactionKey, error) {
	if in == nil || in.message == nil {
		return TransactionKey{}, fmt.Errorf("%w: receive context has no live message", ErrInvalidTransaction)
	}
	if !transaction.OrdinaryMethod(method) && method.Kind() != sip.MethodInvite {
		return TransactionKey{}, fmt.Errorf("%w: unsupported SIP transaction method", ErrInvalidTransaction)
	}
	via, err := transaction.TopVia(in.message)
	if err != nil {
		return TransactionKey{}, err
	}
	key, _, err := transaction.DeriveKey(via, role, method)
	return key, err
}

// FrameRef owns one hold on the original immutable frame. It keeps the
// parsed message and backing storage live without holding the transport.
// Use it by pointer and synchronize handoff across goroutines. Release must
// not race reads through this handle or its borrowed views.
type FrameRef frame.Ref

// Message borrows the same read-only representation received by the hook.
// The view expires when this reference is released. Finish all reads first.
func (f *FrameRef) Message() MessageView {
	message := (*frame.Ref)(f).Message()
	if message == nil {
		return nil
	}
	return message
}

// FrameBytes borrows the counted SIP extent as read-only bytes until Release.
// Its capacity equals its length and excludes datagram surplus and following
// stream data.
func (f *FrameRef) FrameBytes() []byte {
	return (*frame.Ref)(f).FrameBytes()
}

// Release drops this frame hold, including after endpoint shutdown. Call it
// once after all readers finish. With reference diagnostics enabled, a second
// release panics before changing the quota.
func (f *FrameRef) Release() {
	(*frame.Ref)(f).Release()
}

// HoldFrame retains the original frame backing during a receive callback.
// It preserves the message beyond the callback without copying it. An owned
// ReceiveContext clone already has independent storage and has no frame to
// hold. A failed hold leaves the original message readable.
func (in *ReceiveContext) HoldFrame() (*FrameRef, error) {
	const op = "hold received frame"
	if in == nil || in.message == nil || in.backingBytes == 0 {
		return nil, endpointError(op, "", errors.New("receive context has no live frame"))
	}
	if in.backing == nil {
		storage := in.storage
		if storage == nil {
			storage = in.endpoint.frameQuota.NewStorage(in.backingBytes)
		}
		in.backing = storage.Borrow(in.message, in.wire)
	}
	hold, err := in.backing.Retain()
	if errors.Is(err, frame.ErrCapacity) {
		err = ErrEndpointCapacity
	}
	return (*FrameRef)(hold), endpointError(op, "", err)
}
