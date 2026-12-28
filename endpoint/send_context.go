package endpoint

import (
	"net/netip"

	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/sip"
)

// SendContext holds one owned reference to a prepared SIP message. Create it
// through endpoint or transaction preparation. Do not copy it by value.
// Serialize operations on the same handle, including Release, and serialize
// message access across all handles to the same send. A prepared message is
// independent of endpoint lifetime. Acceptance transfers the submitted handle;
// retain a separate reference before submitting to keep access afterward.
// Submit a CANCEL prepared by Transaction.PrepareCancel through
// Transaction.StartCancel, including when using a retained reference.
// Submit a dialog success ACK through Dialog.SendSuccessACK.
// Submit a registration draft through registration.Client.Send.
type SendContext struct {
	shared      *sendState
	ref         lifetime.Ref
	transport   *Transport
	destination netip.AddrPort
	view        *sip.Message
	encoded     []byte
}

type sendState struct {
	resource                lifetime.Resource
	message                 *sip.Message
	strictRoute             strictRequestRoute
	digestStaleUses         int
	derivedCancel           bool
	dialog                  *dialogRecord
	successACK              *dialogSuccessACK
	forwardRequest          *forwardRequestState
	forwardStrictRoute      forwardStrictRoute
	forwardResponseIdentity *[32]byte
	webSocketResponse       webSocketResponseFlow
	registration            *registrationbridge.Draft
	redirectInvite          bool
	uriReplacement          bool
	inviteFinalContact      sip.Header
}

func newSendContext(e *Endpoint, message *sip.Message) *SendContext {
	shared := &sendState{message: message}
	if e.references != nil {
		shared.resource.Init(e.references, "send", e.nextSendGeneration.Add(1))
	}
	ref, _ := shared.resource.Retain("caller")
	return &SendContext{shared: shared, ref: ref}
}

// Message borrows the prepared message while this handle is live. It is
// editable in the caller's preparation scope and in pre-encoding hooks.
// Encoded hooks see a read-only view. Clone the message to keep independent
// data. Serialize access across retained handles. During an accepted send,
// access the message only in completion. A nil or released handle returns nil.
func (out *SendContext) Message() *sip.Message {
	if !out.live() {
		return nil
	}
	if out.view != nil {
		return out.view
	}
	return out.shared.message
}

// CloneLogicalRequest returns an independently owned request, restoring the
// original Request-URI and Route set on the copy if this send has a saved
// strict route rewrite. The prepared message remains unchanged. If routing
// edits invalidated that rewrite, the error is ErrRouteChanged. Serialize
// access to the prepared message as for Message.
func (out *SendContext) CloneLogicalRequest() (*sip.Message, error) {
	const op = "clone logical SIP request"
	message := out.Message()
	if !message.IsRequest() {
		return nil, endpointError(op, "", ErrInvalidRoute)
	}
	if rewrite := out.shared.strictRoute.Rewrite(); rewrite != nil {
		if !rewrite.Intact() {
			return nil, endpointError(op, "", ErrRouteChanged)
		}
		clone, err := rewrite.CloneOriginal()
		return clone, endpointError(op, "", err)
	}
	clone, err := message.Clone()
	return clone, endpointError(op, "", err)
}

// Dialog acquires an independently owned handle to the dialog that prepared
// this request. Release the returned handle after use. This returns nil when
// the send is unrelated to a dialog or its dialog no longer has any owner.
func (out *SendContext) Dialog() *Dialog {
	if !out.live() || out.shared.dialog == nil {
		return nil
	}
	return out.shared.dialog.retain("send dialog")
}

// Destination returns the concrete network peer selected for this attempt.
// It returns false for a local loop or before destination selection.
func (out *SendContext) Destination() (netip.AddrPort, bool) {
	if !out.live() {
		return netip.AddrPort{}, false
	}
	return out.destination, out.destination.IsValid()
}

// Transport borrows the selected transport during transmit hooks and
// completion. Do not release the returned handle. Without a selected
// transport it returns nil.
func (out *SendContext) Transport() *Transport {
	if !out.live() {
		return nil
	}
	return out.transport
}

// EncodedBytes borrows the counted wire bytes during encoded hooks and direct
// transport completions that hold encoded storage. Treat them as read-only
// and copy them to keep independent data. Stateless completions borrow the
// message after the transport attempt's encoded storage has been released.
func (out *SendContext) EncodedBytes() []byte {
	if !out.live() {
		return nil
	}
	return out.encoded
}

// Retain acquires another independently releasable handle to the same
// message. It shares the message and does not grant concurrent access or
// edit rights. A nil or released handle returns nil.
func (out *SendContext) Retain() *SendContext {
	if !out.live() {
		return nil
	}
	ref, ok := out.shared.resource.Retain("caller")
	if !ok {
		return nil
	}
	return &SendContext{shared: out.shared, ref: ref}
}

// Release drops this handle's reference. Release each acquired handle
// exactly once. It may be released after endpoint shutdown. With diagnostics
// enabled, releasing the same handle twice panics.
func (out *SendContext) Release() {
	if out == nil || !out.ref.Valid() {
		return
	}
	if out.ref.Release() {
		out.shared.message = nil
		out.shared.strictRoute = strictRequestRoute{}
		out.shared.dialog, out.shared.successACK = nil, nil
		out.shared.forwardRequest = nil
		out.shared.forwardStrictRoute = forwardStrictRoute{}
		out.shared.forwardResponseIdentity = nil
		out.shared.webSocketResponse = webSocketResponseFlow{}
		out.shared.registration = nil
	}
	out.shared = nil
	if !out.ref.IsTracked() {
		out.ref = lifetime.Ref{}
	}
}

func (out *SendContext) live() bool {
	if out == nil || out.shared == nil {
		return false
	}
	return !out.ref.Consumed()
}

// ownedEditable distinguishes caller-owned preparation from scoped wire views.
func (out *SendContext) ownedEditable() bool {
	return out.live() && out.ref.Valid() && out.view == nil
}

func (out *SendContext) isDerivedCancel() bool {
	return out.live() && out.shared.derivedCancel
}

func (out *SendContext) isDialogSuccessACK() bool {
	return out.live() && out.shared.successACK != nil
}

func (out *SendContext) isRegistrationRequest() bool {
	return out.live() && out.shared.registration != nil
}

func (out *SendContext) isSIPSForwardRequest() bool {
	return out.live() && out.shared.forwardRequest != nil && out.shared.forwardRequest.requireSIPS
}

// transfer consumes the caller's ownership without retaining a second reference.
func (out *SendContext) transfer(owner string) *SendContext {
	taken := &SendContext{shared: out.shared, ref: out.ref.Transfer(owner)}
	out.shared = nil
	if !out.ref.IsTracked() {
		out.ref = lifetime.Ref{}
	}
	return taken
}
