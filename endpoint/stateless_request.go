package endpoint

import (
	"bytes"
	"context"

	"github.com/sipforge/sipforge-go/forwarding"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
)

const statelessRequestUDPLimit = signaling.DatagramLimit

type statelessRequest struct {
	op           *statelessOperation
	message      *sip.Message
	target       RouteTarget
	policy       *TLSClientPolicy
	branch       string
	disableRPort bool
	complete     StatelessCompletion
}

// SendRequest prepares and submits a request without creating a transaction.
// A nil submission error transfers the supplied send reference. An accepted
// inline attempt reports its actual local outcome through the return value
// and completion. A pending attempt reports its outcome through completion.
// The callback may permit an available alternate candidate. Call Close
// outside the callback, and retain a separate send reference to keep the
// prepared message after completion.
func (e *Endpoint) SendRequest(ctx context.Context, out *SendContext, options StatelessOptions, complete StatelessCompletion) (TransportSendResult, bool, error) {
	const operation = "send stateless SIP request"
	if out.isDerivedCancel() || out.isDialogSuccessACK() || out.isRegistrationRequest() {
		return TransportSendResult{}, false, endpointError(operation, "", ErrInvalidTransaction)
	}
	message := out.Message()
	if ctx == nil || message == nil || !message.IsRequest() || !out.ref.Valid() || out.view != nil {
		return TransportSendResult{}, false, endpointError(operation, "", ErrInvalidRoute)
	}
	var branch string
	forward := out.shared.forwardRequest
	if forward != nil {
		if forward.endpoint != e {
			return TransportSendResult{}, false, endpointError(operation, "", ErrInvalidTransaction)
		}
		branch = forward.branch
		if err := forwarding.ValidateBranch(message, branch); err != nil {
			return TransportSendResult{}, false, endpointError(operation, "", err)
		}
	}
	op, err := e.beginStateless(ctx, options.Transport, 0)
	if err != nil {
		return TransportSendResult{}, false, endpointError(operation, "", err)
	}
	op.pinnedWebSocket, err = e.webSocketSelection(op.selected, options.TLSClientPolicy)
	var target RouteTarget
	if err == nil {
		target, err = out.prepareRequestRoute(RequestRouteOptions{Transport: op.selected, EnableHiddenRoutes: options.EnableHiddenRoutes}, true)
	}
	if err == nil {
		err = message.EnableSIPSRouteWire()
	}
	if err == nil && forward != nil && forward.requireSIPS {
		var projected []byte
		projected, err = message.RequestTargetText()
		if err == nil && (!target.RequireSecure || !bytes.HasPrefix(projected, []byte("sips:"))) {
			err = ErrInvalidRoute
		}
	}
	if err != nil {
		op.release()
		e.logDiagnosticError(ctx, LogDebug, "routing", "prepare", "SIP route rejected", err)
		return TransportSendResult{}, false, endpointError(operation, "", err)
	}
	if e.logger.Enabled(LogDebug) {
		e.logger.LogCaptured(op.trace, LogDebug, "routing", "prepare", "SIP route prepared",
			LogBool("secure", target.RequireSecure), LogString("transport", target.Transport.Protocol))
	}
	request := statelessRequest{
		op: op, message: message, target: target, policy: options.TLSClientPolicy,
		branch: branch, disableRPort: options.DisableRPort, complete: complete,
	}
	op.accept(out)
	op.locate(target, request.located)
	return op.outcome()
}

func (r *statelessRequest) located(candidates []LocationCandidate, err error) {
	if err != nil || len(candidates) == 0 {
		if err == nil {
			err = ErrInvalidLocation
		}
		r.completeAttempt(nil, nil, LocationCandidate{}, TransportSendResult{Err: err}, false)
		return
	}
	signaling.SendCandidates(candidates, r.attempt, r.completeAttempt, r.canPromote)
}

func (r *statelessRequest) attempt(candidate LocationCandidate, done func(*Transport, func(), TransportSendResult)) (*Transport, func(), TransportSendResult, bool) {
	if candidate.Transport.IsWebSocket() && r.op.selected == nil {
		// A handshake may block. Release the location callback before dialing.
		go func() {
			transport, release, result, pending := r.attemptOnCandidate(candidate, done)
			if !pending {
				done(transport, release, result)
			}
		}()
		return nil, nil, TransportSendResult{}, true
	}
	return r.attemptOnCandidate(candidate, done)
}

func (r *statelessRequest) attemptOnCandidate(candidate LocationCandidate, done func(*Transport, func(), TransportSendResult)) (*Transport, func(), TransportSendResult, bool) {
	if cause := r.op.cancellationCause(); cause != nil {
		return nil, nil, TransportSendResult{Err: cause}, false
	}
	if candidate.Address.Addr().Unmap().IsMulticast() {
		return nil, nil, TransportSendResult{Err: ErrUnsuitableTransport}, false
	}
	if !compatibleWebSocketCandidate(r.target, candidate) {
		return nil, nil, TransportSendResult{Err: ErrUnsuitableTransport}, false
	}
	transport, release, err := r.op.acquire(candidate, r.target, r.policy)
	if err != nil {
		return nil, nil, TransportSendResult{Err: err}, false
	}
	info := transport.Info()
	if err := writeRequestViaWithBranch(r.message, info, transport.PublishedAddr(), r.disableRPort, []byte(r.branch)); err != nil {
		return transport, release, TransportSendResult{Err: err}, false
	}
	options := transportEncodeOptions{}
	if info.Protocol == "UDP" {
		options.maxWire = statelessRequestUDPLimit
	}
	if r.branch != "" {
		options.validate = func(message *sip.Message) error {
			return forwarding.ValidateBranch(message, r.branch)
		}
	}
	result, pending, err := r.op.attemptEncoded(transport, candidate.Address, options, func(result TransportSendResult) {
		done(transport, release, result)
	})
	if err != nil {
		result.Err = err
	}
	return transport, release, result, pending
}

func (r *statelessRequest) canPromote(candidate LocationCandidate) bool {
	return r.op.selected == nil && r.canContinue() && candidate.Transport.Info().Protocol == "UDP" &&
		!r.target.RequireSecure && !r.message.RequiresSecureRoute()
}

func (r *statelessRequest) canContinue() bool {
	return !r.op.canceled() && r.op.endpoint.prepareMessage() == nil
}

func (r *statelessRequest) completeAttempt(t *Transport, release func(), candidate LocationCandidate, result TransportSendResult, more bool) (advance bool) {
	defer func() {
		if !advance {
			r.op.finish(result)
		}
	}()
	if release != nil {
		defer release()
	}
	canContinue := more && !r.op.pinnedWebSocket.Address.IsValid() && result.Err != nil && !r.op.bodyWritten.Load() && r.canContinue()
	proceed := r.op.notify(r.complete, t, candidate, result, canContinue)
	return canContinue && proceed && r.canContinue()
}

func writeRequestViaWithBranch(message *sip.Message, info TransportInfo, published PublishedAddress, disableRPort bool, branch []byte) error {
	return signaling.WriteRequestVia(message, info, published, disableRPort, branch)
}
