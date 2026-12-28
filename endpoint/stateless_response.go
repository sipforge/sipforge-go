package endpoint

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// ResponseSendOptions selects a stateless response route. A supplied Route
// must match a snapshot from the original live receive context.
type ResponseSendOptions struct {
	StatelessOptions
	Route *ResponseRoute
}

// SendResponse submits a prepared response from the request's receive scope.
// It uses the original flow for an immediate route and locates a host route
// otherwise. A submission error leaves out with the caller. Acceptance
// transfers it and reports inline or pending local completion. A locally
// generated 202 for REFER returns ErrInvalidTransaction.
func (e *Endpoint) SendResponse(ctx context.Context, out *SendContext, in *ReceiveContext, options ResponseSendOptions, complete StatelessCompletion) (TransportSendResult, bool, error) {
	const op = "send stateless SIP response"
	flow, err := e.sendStatelessResponse(ctx, out, in, options, complete)
	if err != nil {
		return TransportSendResult{}, false, endpointError(op, "", err)
	}
	return flow.outcome()
}

// Respond constructs and submits one stateless response. Its extra headers
// and body are copied before submission. The response owns the copied data
// through deferred work and releases its internal reference on rejection.
func (e *Endpoint) Respond(ctx context.Context, in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body, options ResponseSendOptions, complete StatelessCompletion) (TransportSendResult, bool, error) {
	const op = "respond statelessly"
	out, err := e.prepareCompositeResponse(in, code, reason, extra, body)
	if err != nil {
		return TransportSendResult{}, false, endpointError(op, "", err)
	}
	defer func() {
		if out.live() {
			out.Release()
		}
	}()
	return e.SendResponse(ctx, out, in, options, complete)
}

func (e *Endpoint) prepareCompositeResponse(in *ReceiveContext, code int, reason string, extra []sip.Header, body *sip.Body) (*SendContext, error) {
	out, err := e.NewResponse(in, code, reason)
	if err != nil {
		return nil, err
	}
	prepared := false
	defer func() {
		if !prepared {
			out.Release()
		}
	}()
	for _, header := range extra {
		if err := out.Message().AppendHeader(header); err != nil {
			return nil, err
		}
	}
	if body != nil {
		owned, err := body.Clone()
		if err != nil {
			return nil, err
		}
		if err := out.Message().SetBody(owned); err != nil {
			return nil, err
		}
	}
	prepared = true
	return out, nil
}

func (e *Endpoint) sendStatelessResponse(ctx context.Context, out *SendContext, in *ReceiveContext, options ResponseSendOptions, complete StatelessCompletion) (*statelessOperation, error) {
	if err := e.prepareMessage(); err != nil {
		return nil, err
	}
	if !out.live() || !out.ref.Valid() || out.view != nil || out.Message().StatusCode() == 0 {
		return nil, fmt.Errorf("%w: stateless submission requires an owned SIP response", ErrInvalidRoute)
	}
	if in == nil || in.endpoint != e {
		return nil, fmt.Errorf("%w: response requires its original endpoint and receive context", ErrInvalidRoute)
	}
	if err := in.transport.validateWebSocketResponse(out); err != nil {
		return nil, err
	}
	method, status := in.message.Method(), out.Message().StatusCode()
	if (method.Kind() == sip.MethodCancel && cancelChallengeStatus(status)) || obsoleteReferResponse(string(method.Token()), status) {
		return nil, ErrInvalidTransaction
	}
	route, err := in.ResponseRoute()
	if err != nil {
		return nil, err
	}
	if snapshot := options.Route; snapshot != nil && *snapshot != route {
		if snapshot.ImmediatePeer.IsValid() && snapshot.ImmediatePeer != route.ImmediatePeer {
			return nil, ErrTransportUnavailable
		}
		return nil, fmt.Errorf("%w: supplied response route does not match the receive context", ErrInvalidRoute)
	}
	if route.ImmediatePeer.IsValid() {
		return e.sendImmediateStatelessResponse(ctx, out, in, route, options.Transport, complete)
	}
	state, via, err := in.responseRouteInput()
	if err != nil {
		return nil, err
	}
	if state.info.Type.IsWebSocket() {
		return nil, ErrTransportUnavailable
	}
	if state.info.Datagram && len(via.MAddr()) == 0 {
		if rport, _ := via.RPort(); rport != sip.ViaRPortAbsent {
			// Symmetric routing cannot fall back to a different source socket.
			return nil, ErrTransportUnavailable
		}
	}

	if route.Target.Port == 0 {
		return nil, fmt.Errorf("%w: response host route requires a usable Via port", ErrInvalidRoute)
	}
	flow, err := e.beginStateless(ctx, options.Transport, 0)
	if err != nil {
		return nil, err
	}
	e.acceptStatelessDialogBYE(in, out.Message())
	flow.accept(out)
	target, policy := route.Target, options.TLSClientPolicy
	flow.locate(target, func(candidates []LocationCandidate, err error) {
		flow.sendLocatedResponse(candidates, err, target, policy, complete)
	})
	return flow, nil
}

func (e *Endpoint) acceptStatelessDialogBYE(in *ReceiveContext, response *sip.Message) {
	dialog := in.dialog
	if dialog == nil || in.message.Method().Kind() != sip.MethodBye || !inviteSuccess(response.StatusCode()) {
		return
	}
	sequence, _, err := transaction.CSeq(in.message, false)
	responseSeq, method, seqErr := transaction.CSeq(response, false)
	if err != nil || seqErr != nil || sequence != responseSeq || method.Kind() != sip.MethodBye {
		return
	}
	e.mu.Lock()
	dialog.acceptInviteBYEResponseLocked(response)
	e.mu.Unlock()
}

func (e *Endpoint) sendImmediateStatelessResponse(ctx context.Context, out *SendContext, in *ReceiveContext, route ResponseRoute, selected *Transport, complete StatelessCompletion) (*statelessOperation, error) {
	var flow *statelessOperation
	err := in.WithResponseTransport(func(receiving *Transport, peer netip.AddrPort) error {
		if peer != route.ImmediatePeer {
			return ErrTransportUnavailable
		}
		state := receiving.state
		binding := in.meta.udpBinding
		if err := checkImmediateResponseScope(state, peer, binding, selected); err != nil {
			return err
		}
		// Hold an explicitly scoped handle before the receive borrow ends.
		// A UDP restart must not redirect this send to a replacement socket.
		scope := &Transport{state: state, scoped: true, udpBinding: binding}
		var err error
		flow, err = e.beginStateless(ctx, scope, 0)
		if err != nil {
			return err
		}
		e.acceptStatelessDialogBYE(in, out.Message())
		flow.accept(out)
		candidate := LocationCandidate{Name: route.Target.Host, Address: peer, Transport: state.info.Type}
		flow.sendResponseAttempt(flow.selected, candidate, complete, nil)
		return nil
	})
	return flow, err
}

func checkImmediateResponseScope(state *transportState, peer netip.AddrPort, binding uint64, selected *Transport) error {
	e := state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrEndpointClosed
	}
	if state.retired {
		return ErrTransportUnavailable
	}
	if selected != nil {
		if selected.state != state {
			return ErrUnsuitableTransport
		}
		if err := selected.checkTransportLocked(); err != nil {
			return err
		}
		if state.info.Datagram && !state.matchesUDPBindingLocked(selected.udpBinding) {
			return ErrTransportUnavailable
		}
	}
	if state.info.Datagram {
		local := state.local
		if !state.datagram.Active() || !state.matchesUDPBindingLocked(binding) ||
			local.Port() == 0 || !routing.IsConcreteAddress(local.Addr()) || local.Addr().Unmap().IsMulticast() ||
			!routing.IsConcreteAddress(peer.Addr()) || peer.Addr().Unmap().IsMulticast() {
			return ErrTransportUnavailable
		}
	} else if stream := state.stream; stream == nil || stream.Phase() != StreamConnected || !stream.Ready() || stream.backend == nil {
		return ErrTransportUnavailable
	}
	return nil
}

func (op *statelessOperation) sendLocatedResponse(candidates []LocationCandidate, locationErr error, target RouteTarget, policy *TLSClientPolicy, complete StatelessCompletion) {
	if locationErr != nil {
		op.completeResponse(nil, LocationCandidate{}, TransportSendResult{Err: locationErr}, complete, nil)
		return
	}
	selected, release, candidate, err := signaling.SelectResponse(candidates, target, func(candidate LocationCandidate) (*Transport, func(), error) {
		return op.acquire(candidate, target, policy)
	})
	if err != nil {
		op.completeResponse(nil, candidate, TransportSendResult{Err: err}, complete, nil)
		return
	}
	op.sendResponseAttempt(selected, candidate, complete, release)
}

func (op *statelessOperation) sendResponseAttempt(transport *Transport, candidate LocationCandidate, complete StatelessCompletion, release func()) {
	result, pending, err := op.attempt(transport, candidate.Address, 0, func(result TransportSendResult) {
		op.completeResponse(transport, candidate, result, complete, release)
	})
	if pending {
		return
	}
	if err != nil {
		result.Err = err
	}
	op.completeResponse(transport, candidate, result, complete, release)
}

func (op *statelessOperation) completeResponse(transport *Transport, candidate LocationCandidate, result TransportSendResult, complete StatelessCompletion, release func()) {
	defer op.finish(result)
	if release != nil {
		defer release()
	}
	op.notify(complete, transport, candidate, result, false)
}
