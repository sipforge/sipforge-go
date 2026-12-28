package invite

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
)

func (r *sessionRecord) locateDialogRequest(ctx context.Context, out *sipforge.SendContext, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy, complete func(*sipforge.Transport, netip.AddrPort, error)) error {
	if preferred.Info().Type.IsWebSocket() {
		return r.selectDialogWebSocket(ctx, out, preferred, tls, complete)
	}
	target, err := out.PrepareRequestRoute(sipforge.RequestRouteOptions{})
	if err != nil {
		return err
	}
	return r.locateTarget(ctx, target, preferred, tls, false, complete)
}

func (r *sessionRecord) locateModificationRequest(ctx context.Context, out *sipforge.SendContext, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy, complete func(*sipforge.Transport, netip.AddrPort, error)) error {
	if preferred.Info().Type.IsWebSocket() {
		return r.selectDialogWebSocket(ctx, out, preferred, tls, complete)
	}
	target, err := out.PrepareRequestRoute(sipforge.RequestRouteOptions{})
	if err != nil {
		return err
	}
	r.mu.Lock()
	originalReference := r.end.referenceHost
	r.mu.Unlock()
	sameReference := originalReference != "" &&
		strings.EqualFold(strings.TrimSuffix(originalReference, "."), strings.TrimSuffix(target.ReferenceHost, "."))
	if !sameReference && !tls.MatchesReferenceIdentity(target.ReferenceHost) {
		tls = nil
	}
	return r.locateTarget(ctx, target, preferred, tls, true, complete)
}

func (r *sessionRecord) selectDialogWebSocket(ctx context.Context, out *sipforge.SendContext, selected *sipforge.Transport, policy *sipforge.TLSClientPolicy, complete func(*sipforge.Transport, netip.AddrPort, error)) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	peer, err := r.service.endpoint.CheckWebSocketSelection(selected, policy)
	if err != nil {
		return err
	}
	if _, err := out.PrepareRequestRoute(sipforge.RequestRouteOptions{Transport: selected}); err != nil {
		return err
	}
	complete(selected, peer, nil)
	return nil
}

func dialogReferenceHost(info sipforge.DialogInfo) string {
	uri := info.Target
	if len(info.Routes) != 0 {
		route, _ := info.Routes[0].Address()
		uri = route.URI()
	}
	target, _ := routing.DestinationForURI(uri)
	return target.ReferenceHost
}

func (r *sessionRecord) locateTarget(ctx context.Context, target sipforge.RouteTarget, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy, sequence bool, complete func(*sipforge.Transport, netip.AddrPort, error)) error {
	selected := preferred.Info()
	if target.Transport.Type == sipforge.TransportUnspecified && selected.Type != sipforge.TransportUnspecified {
		target.Transport = selected
	}
	e := r.service.endpoint
	locate := e.Locate
	if sequence {
		locate = e.LocateSequence
	}
	return locate(ctx, target, func(candidates []sipforge.LocationCandidate, err error) {
		if err != nil {
			complete(nil, netip.AddrPort{}, err)
			return
		}
		for _, candidate := range candidates {
			if candidate.Transport.IsWebSocket() {
				go completeDialogLocation(ctx, e, target, candidates, preferred, tls, sequence, complete)
				return
			}
		}
		completeDialogLocation(ctx, e, target, candidates, preferred, tls, sequence, complete)
	})
}

func completeDialogLocation(ctx context.Context, e *sipforge.Endpoint, target sipforge.RouteTarget, candidates []sipforge.LocationCandidate, preferred *sipforge.Transport, policy *sipforge.TLSClientPolicy, sequence bool, complete func(*sipforge.Transport, netip.AddrPort, error)) {
	lastErr := sipforge.ErrUnsuitableTransport
	for _, candidate := range candidates {
		if err := context.Cause(ctx); err != nil {
			complete(nil, netip.AddrPort{}, err)
			return
		}
		if target.Transport.Protocol != "" && candidate.Transport.Info().Protocol != target.Transport.Protocol {
			continue
		}
		selected, err := acquireDialogTransport(ctx, e, candidate, target, preferred, policy, sequence)
		if err != nil {
			lastErr = err
			continue
		}
		defer selected.Release()
		complete(selected, candidate.Address, nil)
		return
	}
	complete(nil, netip.AddrPort{}, lastErr)
}

func acquireDialogTransport(ctx context.Context, e *sipforge.Endpoint, candidate sipforge.LocationCandidate, target sipforge.RouteTarget, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy, resolveTarget bool) (*sipforge.Transport, error) {
	sameType := preferred.Info().Type == candidate.Transport
	switch candidate.Transport {
	case sipforge.TransportWS, sipforge.TransportWS6, sipforge.TransportWSS, sipforge.TransportWSS6:
		return e.AcquireWebSocketCandidate(ctx, target, candidate, tls)
	case sipforge.TransportUDP, sipforge.TransportUDP6:
		if sameType {
			if transport := preferred.Retain(); transport != nil {
				return transport, nil
			}
		}
		if resolveTarget {
			return e.AcquireUDP(candidate.Transport)
		}
	case sipforge.TransportTCP, sipforge.TransportTCP6:
		if info, ok := preferred.StreamInfo(); sameType && ok && info.State == sipforge.StreamConnected && info.Peer == candidate.Address {
			if transport := preferred.Retain(); transport != nil {
				return transport, nil
			}
		}
		return e.AcquireTCP(candidate.Address, sipforge.TCPAcquireOptions{})
	case sipforge.TransportTLS, sipforge.TransportTLS6:
		referenceHost := target.ReferenceHost
		if referenceHost == "" {
			referenceHost = candidate.Address.Addr().Unmap().WithZone("").String()
		}
		if sameType {
			options := sipforge.TLSAcquireOptions{Policy: tls, Selected: preferred}
			if tls == nil {
				options.ReferenceIdentity = referenceHost
			}
			transport, err := e.AcquireTLS(candidate.Address, options)
			if err == nil {
				return transport, nil
			}
		}
		if tls == nil {
			var err error
			options := sipforge.TLSClientOptions{ExpectedIdentity: referenceHost}
			if resolveTarget {
				if _, err := netip.ParseAddr(referenceHost); err != nil {
					options.ServerName = referenceHost
				}
			}
			tls, err = sipforge.NewTLSClientPolicy(options)
			if err != nil {
				return nil, err
			}
		}
		return e.AcquireTLS(candidate.Address, sipforge.TLSAcquireOptions{Policy: tls})
	}
	return nil, sipforge.ErrUnsuitableTransport
}

// sendDialogBYE consumes preferred and keeps the session and dialog live
// through the terminal outcome. The endpoint owns the continuation after
// successful lookup admission. The current non-INVITE timeout bounds
// location and initial transport work before transaction timers take over.
func (r *sessionRecord) sendDialogBYE(dialog *sipforge.Dialog, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy, code int, refreshedTarget bool, done func(error)) {
	if !r.retain() {
		preferred.Release()
		done(sipforge.ErrDialogState)
		return
	}
	dialog = dialog.Retain()
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	var once sync.Once
	complete := func(err error) {
		once.Do(func() {
			defer r.release(false)
			cancel()
			done(err)
		})
	}
	if dialog == nil {
		preferred.Release()
		complete(sipforge.ErrDialogState)
		return
	}

	method, _ := sip.NewMethod([]byte("BYE"))
	out, err := dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	if err == nil {
		err = setInitialBYEReason(out, code)
	}
	if err != nil {
		out.Release()
		preferred.Release()
		dialog.Release()
		complete(err)
		return
	}
	locate := r.locateDialogRequest
	if refreshedTarget {
		locate = r.locateModificationRequest
	}
	err = locate(ctx, out, preferred, tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer preferred.Release()
		if err != nil {
			out.Release()
			complete(err)
			return
		}
		tx, err := dialog.SendRequest(ctx, out, sipforge.DialogSendOptions{Transport: transport, Peer: peer},
			func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				r.reportTransaction(tx, event)
				switch event.State {
				case sipforge.TransactionCompleted:
					complete(event.Err)
				case sipforge.TransactionDestroyed:
					if event.Err == nil {
						event.Err = sipforge.ErrDialogState
					}
					complete(event.Err)
				}
			})
		if err != nil {
			out.Release()
			complete(err)
			return
		}
		tx.Release()
	})
	if err != nil {
		out.Release()
		preferred.Release()
		dialog.Release()
		complete(err)
	}
}

func setInitialBYEReason(out *sipforge.SendContext, code int) error {
	if code < 100 || code > 699 {
		return fmt.Errorf("%w: invalid BYE reason", sipforge.ErrDialogState)
	}
	header, err := sip.NewGenericHeader([]byte("Reason"), []byte("SIP;cause="+strconv.Itoa(code)))
	if err != nil {
		return err
	}
	return out.Message().AppendHeader(header)
}
