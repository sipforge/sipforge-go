package endpoint

import (
	"bytes"
	"context"
	"net/netip"
	"sync"

	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/signaling"
	"github.com/sipforge/sipforge-go/sip"
)

// RawSendOptions selects a transport or transport type and an optional TLS
// client policy. An explicit peer defaults to UDP in the peer's family when
// both transport selections are zero. Keep a supplied handle live through
// admission.
type RawSendOptions struct {
	Transport       *Transport
	Type            TransportType
	TLSClientPolicy *TLSClientPolicy
}

// SendRaw sends the exact bytes in data to peer. It copies data for accepted
// work, including a pending stream send. An inline result returns directly.
// Only an accepted pending send calls complete, once if supplied. Call
// Endpoint.Close outside a completion callback.
func (e *Endpoint) SendRaw(ctx context.Context, data []byte, peer netip.AddrPort, options RawSendOptions, complete func(TransportSendResult)) (TransportSendResult, bool, error) {
	const action = "send raw SIP data"
	candidate, err := explicitRawCandidate(peer, options)
	if err != nil {
		e.logDiagnosticError(ctx, LogDebug, "routing", "prepare", "SIP raw route rejected", err)
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	op, err := e.beginStateless(ctx, options.Transport, len(data))
	if err != nil {
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	var accepted bool
	defer func() {
		if !accepted {
			op.release()
		}
	}()
	result, pending, err := op.tryStatelessRaw(bytes.Clone(data), candidate, candidate.Name, options.TLSClientPolicy, complete)
	if err != nil {
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	accepted = true
	if !pending {
		op.finish(result)
	}
	return result, pending, nil
}

// SendRawURI locates a SIP or SIPS destination and submits the owned bytes to
// the first usable candidate. Supplied completion runs once for accepted
// work, including inline success and location failure. An admission error
// invokes no completion. Call Endpoint.Close outside a completion callback.
func (e *Endpoint) SendRawURI(ctx context.Context, data []byte, uri *sip.URI, options RawSendOptions, complete func(TransportSendResult)) (TransportSendResult, bool, error) {
	const action = "send raw SIP data to URI"
	target, err := rawDestinationForURI(uri, options)
	if err != nil {
		e.logDiagnosticError(ctx, LogDebug, "routing", "prepare", "SIP raw route rejected", err)
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	op, err := e.beginStateless(ctx, options.Transport, len(data))
	if err != nil {
		return TransportSendResult{}, false, endpointError(action, "", err)
	}
	wire := bytes.Clone(data)
	op.locate(target, func(candidates []LocationCandidate, err error) {
		if err != nil {
			op.finishRaw(TransportSendResult{Err: err}, complete)
			return
		}
		op.sendLocatedRaw(wire, target, candidates, options, complete)
	})
	return op.outcome()
}

func explicitRawCandidate(peer netip.AddrPort, options RawSendOptions) (LocationCandidate, error) {
	if !validResponsePeer(peer) {
		return LocationCandidate{}, ErrInvalidRoute
	}
	addr := peer.Addr().Unmap()
	kind := options.Type
	if options.Transport != nil {
		selected := options.Transport.Info().Type
		if kind != TransportUnspecified && kind != selected {
			return LocationCandidate{}, ErrUnsuitableTransport
		}
		if selected == TransportUnspecified {
			return LocationCandidate{}, ErrUnsuitableTransport
		}
		kind = selected
	}
	if kind == TransportUnspecified {
		kind = TransportUDP
		if addr.Is6() {
			kind = TransportUDP6
		}
	}
	if !responseNetworkTransport(kind) || !kind.Info().Family.Matches(addr) {
		return LocationCandidate{}, ErrUnsuitableTransport
	}
	return LocationCandidate{
		Name: addr.WithZone("").String(), Address: netip.AddrPortFrom(addr, peer.Port()), Transport: kind,
	}, nil
}

func rawDestinationForURI(uri *sip.URI, options RawSendOptions) (RouteTarget, error) {
	sipURI, ok := uri.AsSIPURI()
	if !ok {
		return RouteTarget{}, ErrMissingRouteSet
	}
	if _, ttl := sipURI.TTL(); ttl {
		return RouteTarget{}, ErrUnsuitableTransport
	}
	target, err := routing.DestinationForURI(uri)
	if err != nil {
		return RouteTarget{}, err
	}
	if options.Type != TransportUnspecified {
		if !responseNetworkTransport(options.Type) || (target.RequiresSecureTransport() && !options.Type.Info().Secure) {
			return RouteTarget{}, ErrUnsuitableTransport
		}
		if options.Transport != nil && target.Transport.Type != TransportUnspecified &&
			target.Transport.Protocol != options.Type.Info().Protocol {
			return RouteTarget{}, ErrUnsuitableTransport
		}
		target.Transport = options.Type.Info()
	}
	if options.Transport != nil {
		selected := options.Transport.Info()
		if !responseNetworkTransport(selected.Type) || (target.RequiresSecureTransport() && !selected.Secure) ||
			(options.Type != TransportUnspecified && options.Type != selected.Type) ||
			(target.Transport.Type != TransportUnspecified && target.Transport.Protocol != selected.Protocol) {
			return RouteTarget{}, ErrUnsuitableTransport
		}
		target.Transport = selected
	}
	return target, nil
}

func (op *statelessOperation) sendLocatedRaw(wire []byte, target RouteTarget, candidates []LocationCandidate, options RawSendOptions, complete func(TransportSendResult)) {
	explicit := options.Type.Info()
	literal, _ := netip.ParseAddr(target.Host)
	ipv6Only := explicit.Family == AddressFamilyIPv6 && (!literal.IsValid() || literal.Unmap().Is6())
	var firstError error
	for _, candidate := range candidates {
		if err := op.cancellationCause(); err != nil {
			op.finishRaw(TransportSendResult{Err: err}, complete)
			return
		}
		if options.Type != TransportUnspecified && (candidate.Transport.Info().Protocol != explicit.Protocol ||
			(ipv6Only && !candidate.Address.Addr().Unmap().Is6())) {
			continue
		}
		result, pending, err := op.tryStatelessRaw(wire, candidate, target.ReferenceHost, options.TLSClientPolicy, complete)
		if err != nil {
			if firstError == nil {
				firstError = err
			}
			continue
		}
		if !pending {
			op.finishRaw(result, complete)
		}
		return
	}
	if firstError == nil {
		firstError = ErrTransportUnavailable
	}
	op.finishRaw(TransportSendResult{Err: firstError}, complete)
}

func (op *statelessOperation) tryStatelessRaw(wire []byte, candidate LocationCandidate, referenceHost string, policy *TLSClientPolicy, complete func(TransportSendResult)) (TransportSendResult, bool, error) {
	transport, release, err := op.acquire(candidate, referenceHost, policy)
	if err != nil {
		return TransportSendResult{}, false, err
	}
	op.logSendAttempt(transport.state.info.Protocol)
	release = sync.OnceFunc(release)
	defer release()
	if transport.Info().Datagram {
		result, err := transport.writeStatelessRawUDP(op.ctx, wire, candidate.Address)
		return result, false, err
	}
	send := &streamSend{caller: op.ctx, wire: wire, afterRelease: func(result TransportSendResult) {
		release()
		op.finishRaw(result, complete)
	}}
	return transport.startStreamSend(send, nil, candidate.Address)
}

func (op *statelessOperation) finishRaw(result TransportSendResult, complete func(TransportSendResult)) {
	defer op.finish(result)
	if complete != nil {
		complete(result)
	}
}

func (t *Transport) writeStatelessRawUDP(ctx context.Context, wire []byte, peer netip.AddrPort) (TransportSendResult, error) {
	ctxDone := ctx.Done()
	originalDone := signaling.CallerDone(ctx)
	if loopContextDone(ctxDone) || loopContextDone(originalDone) {
		return TransportSendResult{}, signaling.Cause(ctx)
	}
	result, err := t.submitStatelessRawUDP(ctxDone, originalDone, wire, peer)
	if isTransportContextDone(err) {
		return TransportSendResult{}, signaling.Cause(ctx)
	}
	if isTransportContextDone(result.Err) {
		result.Err = signaling.Cause(ctx)
	}
	return result, err
}

func (t *Transport) submitStatelessRawUDP(ctxDone, originalDone <-chan struct{}, wire []byte, peer netip.AddrPort) (TransportSendResult, error) {
	state := t.state
	if err := validateUDPDestination(peer, state.info.Family); err != nil {
		return TransportSendResult{}, err
	}
	reg, hold, err := t.reserveUDPWork()
	if err != nil {
		return TransportSendResult{}, err
	}
	e := state.endpoint
	work := transportEncoding{endpoint: e, originalDone: originalDone}
	defer work.finishUDP(hold)
	writeCtx, stop := udpWriteContext(ctxDone)
	defer stop()
	write, err := reg.WriteUDPPrepared(writeCtx, wire, peer, func() error {
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := state.checkUDPGenerationLocked(reg); err != nil {
			return err
		}
		if work.canceled(ctxDone) {
			return errTransportContextDone
		}
		return nil
	})
	if err != nil {
		e.mu.Lock()
		generationErr := state.checkUDPGenerationLocked(reg)
		e.mu.Unlock()
		if generationErr != nil {
			return TransportSendResult{}, generationErr
		}
		return TransportSendResult{}, streamIOError(err)
	}
	return TransportSendResult{Count: write.Count, Err: write.Err}, nil
}
