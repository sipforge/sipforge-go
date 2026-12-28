package endpoint

import (
	"cmp"
	"crypto/rand"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// ErrForwardHopLimit indicates an incoming Max-Forwards value of zero.
// Applications can return 483 for a response-bearing request or handle
// an OPTIONS request locally.
var ErrForwardHopLimit = forwarding.ErrHopLimit

// ForwardRequestOptions selects the target, branch and optional stateful
// upstream association for one forwarding leg. A nil Target keeps the
// received Request-URI. Retargeting keeps a SIPS resource on SIPS. A SIP
// resource routed over TLS retains its SIP scheme. An empty Branch derives
// a stable branch on the endpoint. Use distinct explicit branches for
// distinct forwarding legs.
// Upstream binds the leg to a live server transaction for SendForwardResponse.
// Keep inputs stable for the duration of preparation.
type ForwardRequestOptions struct {
	Target   *sip.URI
	Branch   []byte
	Upstream *Transaction
}

type forwardRequestState struct {
	endpoint           *Endpoint
	branch             string
	requireSIP         bool
	requireSIPS        bool
	upstreamGeneration uint64
	upstreamIdentity   [32]byte
}

// ForwardBranch derives an owned Via branch for one live received request.
// Independent copies of that request derive the same branch during the
// endpoint's lifetime. Keep in live for the call.
func (e *Endpoint) ForwardBranch(in *ReceiveContext) ([]byte, error) {
	const op = "derive SIP forwarding branch"
	request, err := e.forwardRequestInput(in)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	fields, err := forwarding.ReadRequestFields(request)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	branch, err := e.deriveForwardBranch(request, fields)
	return branch, endpointError(op, "", err)
}

// PrepareForwardRequest creates an independent unsent copy with an adjusted
// Max-Forwards and a new branch-only top Via. Use the existing routing and
// send operations to fill the Via. Keep in live during the call. The caller
// owns one send reference on success. A zero incoming Max-Forwards returns
// ErrForwardHopLimit before creating a copy.
func (e *Endpoint) PrepareForwardRequest(in *ReceiveContext, options ForwardRequestOptions) (*SendContext, error) {
	const op = "prepare SIP forwarding request"
	message, err := e.prepareForwardRequest(in, options)
	return message, endpointError(op, "", err)
}

func (e *Endpoint) prepareForwardRequest(in *ReceiveContext, options ForwardRequestOptions) (*SendContext, error) {
	request, err := e.forwardRequestInput(in)
	if err != nil {
		return nil, err
	}
	plan, err := forwarding.PlanRequest(request, options.Target)
	if err != nil {
		return nil, err
	}
	fields, scheme := plan.Fields(), plan.OriginalScheme()
	state := &forwardRequestState{endpoint: e, requireSIP: scheme == "sip", requireSIPS: scheme == "sips"}
	if options.Upstream != nil {
		if err := e.bindForwardUpstream(state, request, fields, options.Upstream); err != nil {
			return nil, err
		}
	}
	branch := options.Branch
	if len(branch) == 0 {
		branch, err = e.deriveForwardBranch(request, fields)
		if err != nil {
			return nil, err
		}
	}
	cloned, err := plan.Project(branch)
	if err != nil {
		return nil, err
	}
	state.branch = string(branch)
	out := newSendContext(e, cloned)
	out.shared.forwardRequest = state
	return out, nil
}

func (e *Endpoint) forwardRequestInput(in *ReceiveContext) (*sip.Message, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	if in == nil || in.endpoint != e || in.message == nil || !in.message.IsRequest() {
		return nil, ErrInvalidRoute
	}
	return in.message, nil
}

func (e *Endpoint) deriveForwardBranch(request *sip.Message, fields forwarding.RequestFields) ([]byte, error) {
	e.responseTagOnce.Do(func() { _, _ = rand.Read(e.responseTagKey[:]) })
	return forwarding.DeriveBranch(e.responseTagKey[:], request, fields)
}

func (e *Endpoint) bindForwardUpstream(state *forwardRequestState, request *sip.Message, fields forwarding.RequestFields, upstream *Transaction) error {
	record := upstream.record
	if record == nil || record.endpoint != e || record.Identity.Key.Role() != TransactionServer {
		return ErrInvalidTransaction
	}
	key, branch, err := transaction.DeriveKey(fields.Via, TransactionServer, request.Method())
	if err != nil {
		return err
	}
	if key != record.Identity.Key || branch != record.Identity.Branch || fields.Sequence != record.Identity.CSeq {
		return ErrInvalidTransaction
	}
	protocol := transport.LookupType(string(fields.Via.Transport()))
	if protocol == TransportUnspecified {
		return ErrInvalidTransaction
	}
	identity, err := forwarding.WireIdentity(request)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrEndpointClosed
	}
	if !record.registration.Valid() || e.transactions.Find(key) != record {
		return ErrTransactionState
	}
	if record.server.ready && record.server.viaProtocol != protocol {
		return ErrInvalidTransaction
	}
	if string(fields.CallID) != cmp.Or(record.server.callID, record.Identity.Merge.CallID) {
		return ErrInvalidTransaction
	}
	state.upstreamGeneration = record.resource.Generation()
	state.upstreamIdentity = identity
	return nil
}
