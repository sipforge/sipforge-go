package event

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

// SubscribeSendOptions configures the next hop and client transaction for a
// SUBSCRIBE. The zero value uses endpoint route and transport selection.
type SubscribeSendOptions struct {
	// Transport prefers a live endpoint transport during route selection.
	// Keep it live through SendSubscribe.
	Transport *sipforge.Transport
	// Peer selects an explicit next hop and requires Transport. A zero value
	// resolves the request's route.
	Peer netip.AddrPort
	// Client configures each native SUBSCRIBE transaction, including retries.
	Client sipforge.TransactionClientOptions
	// Digest optionally handles a matched 401 and 407 once per status for the
	// logical send. Ordinary transaction callbacks still receive the challenge.
	Digest *auth.DigestClient
	// TLSClientPolicy optionally supplies trust and client credentials for
	// outgoing TLS or WSS. A newly acquired connection verifies the route's
	// reference identity. A pinned WSS connection must use the same policy.
	TLSClientPolicy *sipforge.TLSClientPolicy
}

// SendSubscribe submits a prepared SUBSCRIBE. Success transfers the supplied
// reference, including when route selection or the initial write is pending.
// An immediate rejection leaves out with the caller. Serialize access to out
// and its retained references. The context applies to route selection, initial
// writes and authentication retries. The subscription owns protocol timers.
func (s *Subscriber) SendSubscribe(ctx context.Context, out *sipforge.SendContext, options SubscribeSendOptions) error {
	return s.sendSubscriberRequest(ctx, out, options, false)
}

// SendRefer submits the prepared initial REFER under the same ownership
// rules as SendSubscribe. Prepare a new draft if another admitted request
// has advanced its dialog CSeq. Digest continuation is unavailable for this
// initial request because its CSeq establishes the report identity.
func (s *Subscriber) SendRefer(ctx context.Context, out *sipforge.SendContext, options SubscribeSendOptions) error {
	return s.sendSubscriberRequest(ctx, out, options, true)
}

func (s *Subscriber) sendSubscriberRequest(ctx context.Context, out *sipforge.SendContext, options SubscribeSendOptions, refer bool) error {
	if s == nil || ctx == nil || out.Message() == nil || options.Client.MaxRetransmissions < 0 {
		return sipforge.ErrInvalidTransaction
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if options.Peer != (netip.AddrPort{}) && options.Transport == nil {
		return sipforge.ErrUnsuitableTransport
	}
	method := string(out.Message().Method().Token())
	if refer && (!s.refer || method != "REFER" || options.Digest != nil) || !refer && method != "SUBSCRIBE" {
		return sipforge.ErrInvalidTransaction
	}
	if err := s.validateSubscriberOffer(out.Message(), refer); err != nil {
		return err
	}
	attempt, dialog, err := s.reserveSubscribe(out, options, refer)
	if err != nil {
		return err
	}
	ctx, cancel := subscriptionSendContext(ctx)
	op := &subscribeSend{s: s, attempt: attempt, ctx: ctx, cancel: cancel, original: out, client: options.Client, digest: options.Digest}
	if !s.bindSubscribeCancellation(attempt, cancel) {
		dialog.Release()
		op.reject(sipforge.ErrDialogState)
		return op.result()
	}
	held, preferred := out.Retain(), options.Transport.Retain()
	if options.Transport != nil && preferred == nil {
		held.Release()
		dialog.Release()
		op.reject(sipforge.ErrUnsuitableTransport)
		return op.result()
	}
	route := subscriptionRequestRoute{peer: options.Peer, tls: options.TLSClientPolicy, hidden: options.Client.EnableHiddenRoutes}
	err = locateSubscriptionRequest(ctx, dialog.Endpoint(), held, preferred, route, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		defer dialog.Release()
		defer preferred.Release()
		if err == nil {
			err = op.send(held, dialog, transport, peer, 0)
		}
		if err != nil {
			op.rejectDraft(held, err)
		}
	})
	if err != nil {
		dialog.Release()
		preferred.Release()
		op.rejectDraft(held, err)
	}
	return op.result()
}

// The API return and routing callback compete to publish ownership. The
// transaction can deliver its first event before native submission returns.
type subscribeSend struct {
	s       *Subscriber
	attempt *subscribeAttempt
	ctx     context.Context
	cancel  context.CancelFunc
	client  sipforge.TransactionClientOptions
	digest  *auth.DigestClient

	mu       sync.Mutex
	original *sipforge.SendContext
	err      error
	rejected <-chan struct{}
}

func (op *subscribeSend) result() error {
	op.mu.Lock()
	if op.original != nil {
		op.original.Release()
		op.original = nil
	}
	err, rejected := op.err, op.rejected
	op.mu.Unlock()
	if rejected != nil {
		// A deferred location completion can reject just before the API
		// returns. Let rejection release the usage slot before returning it.
		<-rejected
	}
	return err
}

func (op *subscribeSend) reject(err error) {
	var rejected chan struct{}
	op.mu.Lock()
	accepted := op.original == nil
	if !accepted {
		rejected = make(chan struct{})
		op.err, op.original, op.rejected = err, nil, rejected
	}
	op.mu.Unlock()
	if rejected != nil {
		defer close(rejected)
	}
	op.cancel()
	op.s.rejectSubscribe(op.attempt, err, accepted)
}

func (op *subscribeSend) rejectDraft(out *sipforge.SendContext, err error) {
	if _, restoreErr := out.RestoreRequestRoute(); restoreErr != nil {
		err = errors.Join(err, restoreErr)
	}
	out.Release()
	op.reject(err)
}

// Each native transaction owns its own request and route holds for Digest.
// Its event lane serializes changes to continued and releases the holds.
type subscribeTransaction struct {
	op        *subscribeSend
	request   *sipforge.SendContext
	dialog    *sipforge.Dialog
	transport *sipforge.Transport
	peer      netip.AddrPort
	retries   uint8
	continued bool
}

func (op *subscribeSend) send(out *sipforge.SendContext, dialog *sipforge.Dialog, transport *sipforge.Transport, peer netip.AddrPort, retries uint8) error {
	if err := context.Cause(op.ctx); err != nil {
		return err
	}
	active := &subscribeTransaction{op: op, peer: peer, retries: retries, transport: transport.Retain()}
	if active.transport == nil {
		return sipforge.ErrUnsuitableTransport
	}
	if op.digest != nil {
		active.request, active.dialog = out.Retain(), dialog.Retain()
	}
	options := sipforge.DialogSendOptions{
		Transport: transport, Peer: peer, Client: op.client,
		ValidateRequest: func(message sipforge.MessageView) error {
			if err := op.attempt.validateRequest(message); err != nil {
				return err
			}
			if err := op.s.validateSubscriberOffer(message, op.attempt.refer); err != nil {
				return err
			}
			if validate := op.s.options.ValidateRefer; op.attempt.refer && validate != nil {
				return validate(message)
			}
			return nil
		},
		OnWritten: func() {
			// Publish ownership before notifying the subscriber.
			_ = op.result()
			op.s.subscribeWritten(op.attempt)
		},
	}
	send := dialog.SendRequest
	if op.attempt.outOfDialog {
		send = dialog.SendInitialSubscribe
		if op.attempt.refer {
			send = dialog.SendInitialRefer
		}
	}
	if !op.s.subscribeCanSend(op.attempt) {
		active.release()
		return sipforge.ErrDialogState
	}
	tx, err := send(op.ctx, out, options, active.observe)
	if err != nil {
		active.release()
		return err
	}
	tx.Release()
	return nil
}

func (attempt *subscribeAttempt) validateRequest(message sipforge.MessageView) error {
	if attempt.refer {
		sequence, valid := subscriberReferCSeq(message)
		identity, _ := attempt.identity.Event()
		if !valid || strconv.FormatUint(uint64(sequence), 10) != string(identity.ID) {
			return fmt.Errorf("%w: REFER CSeq changed after preparation", sipforge.ErrInvalidTransaction)
		}
		return nil
	}
	field, found := notifyEventField(message, -1)
	if !found || !sameSubscriptionEvent(attempt.identity, field) {
		return fmt.Errorf("%w: SUBSCRIBE requires its reserved Event", sipforge.ErrInvalidTransaction)
	}
	expires, present, valid := subscriptionExpires(message)
	if !present || !valid || expires != attempt.expires {
		return fmt.Errorf("%w: SUBSCRIBE requires its reserved Expires", sipforge.ErrInvalidTransaction)
	}
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), "Subscription-State") {
			return fmt.Errorf("%w: unexpected Subscription-State in SUBSCRIBE", sipforge.ErrInvalidTransaction)
		}
	}
	return nil
}

func (s *Subscriber) validateSubscriberOffer(view sipforge.MessageView, refer bool) error {
	if !s.options.EnforcePackageOffer {
		return nil
	}
	message, ok := view.(*sip.Message)
	if !ok || !refer && message.Body() != nil {
		return fmt.Errorf("%w: package SUBSCRIBE requires an empty body", sipforge.ErrInvalidTransaction)
	}
	method := "SUBSCRIBE"
	if refer {
		method = "REFER"
		var contacts, resources int
		for i := range message.HeaderCount() {
			row, _ := message.HeaderAt(i)
			switch strings.ToLower(string(row.WireName())) {
			case "event", "o", "subscription-state":
				return fmt.Errorf("%w: unexpected event subscription header in REFER", sipforge.ErrInvalidTransaction)
			case "contact", "m":
				contacts++
				if row.Type() != sip.HeaderContact {
					return fmt.Errorf("%w: invalid REFER Contact", sipforge.ErrInvalidTransaction)
				}
			case "refer-to", "r":
				resources++
			}
		}
		if contacts != 1 || resources != 1 {
			return fmt.Errorf("%w: REFER requires one Contact and one Refer-To", sipforge.ErrInvalidTransaction)
		}
	}
	formats, next := s.pkg.MediaTypes, 0
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !strings.EqualFold(string(row.WireName()), "Accept") {
			continue
		}
		if row.Type() != sip.HeaderAccept {
			return fmt.Errorf("%w: invalid package %s Accept", sipforge.ErrInvalidTransaction, method)
		}
		for value := range splitNotifyAccept(string(row.Value()), ',') {
			if next == len(formats) || !strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(formats[next])) {
				return fmt.Errorf("%w: package %s requires its configured Accept offer", sipforge.ErrInvalidTransaction, method)
			}
			next++
		}
	}
	if next != len(formats) {
		return fmt.Errorf("%w: package %s requires its configured Accept offer", sipforge.ErrInvalidTransaction, method)
	}
	return nil
}

func (active *subscribeTransaction) observe(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	op := active.op
	// Native events already carry the transaction outcome.
	_ = op.result()
	if event.Kind == sipforge.TransactionTransmit && event.Previous == sipforge.TransactionNull {
		op.s.rememberSubscribeTransport(op.attempt, active.transport)
	}
	next, retries := active.prepareRetry(event)
	if next != nil {
		active.continued = true
	}
	op.s.observeSubscribe(op.attempt, tx, event, active.continued)
	if next != nil {
		if err := op.send(next, active.dialog, active.transport, active.peer, retries); err != nil {
			op.rejectDraft(next, err)
		}
	}
	if event.State == sipforge.TransactionDestroyed {
		active.release()
		if !active.continued {
			op.cancel()
		}
	}
}

func (active *subscribeTransaction) release() {
	active.request.Release()
	active.dialog.Release()
	active.transport.Release()
}

func (active *subscribeTransaction) prepareRetry(event sipforge.TransactionEvent) (*sipforge.SendContext, uint8) {
	op := active.op
	if active.request == nil || event.Kind != sipforge.TransactionReceive || event.State != sipforge.TransactionCompleted || event.Err != nil || event.Receive == nil {
		return nil, 0
	}
	var role uint8
	switch event.StatusCode {
	case 401:
		role = 1
	case 407:
		role = 2
	default:
		return nil, 0
	}
	if active.retries&role != 0 || !op.s.subscribeCanSend(op.attempt) {
		return nil, 0
	}
	// Renew against the transmitted Request-URI. Digest restores an intact
	// strict route rewrite before the dialog allocates the new CSeq and Via.
	next, err := active.request.HandleDigestChallenge(op.ctx, op.digest, event.Receive.Message(), sipforge.DigestContinuationOptions{})
	if err != nil {
		return nil, 0
	}
	return next, active.retries | role
}

type subscriptionRequestRoute struct {
	peer   netip.AddrPort
	tls    *sipforge.TLSClientPolicy
	hidden bool
}

func locateSubscriptionRequest(ctx context.Context, endpoint *sipforge.Endpoint, out *sipforge.SendContext, preferred *sipforge.Transport, route subscriptionRequestRoute, complete func(*sipforge.Transport, netip.AddrPort, error)) error {
	selected := preferred.Info()
	options := sipforge.RequestRouteOptions{EnableHiddenRoutes: route.hidden}
	if selected.Type.IsWebSocket() {
		peer, err := endpoint.CheckWebSocketSelection(preferred, route.tls)
		if err != nil {
			return err
		}
		if route.peer != (netip.AddrPort{}) && (route.peer.Port() != peer.Port() || route.peer.Addr().Unmap() != peer.Addr().Unmap()) {
			return sipforge.ErrUnsuitableTransport
		}
		options.Transport = preferred
		if _, err := out.PrepareRequestRoute(options); err != nil {
			return err
		}
		complete(preferred, peer, nil)
		return nil
	}
	target, err := out.PrepareRequestRoute(options)
	if err != nil {
		return err
	}
	if route.peer != (netip.AddrPort{}) {
		transport := preferred
		if selected.Secure {
			transport, err = endpoint.AcquireTLS(route.peer, sipforge.TLSAcquireOptions{
				Selected: preferred, Policy: route.tls, ReferenceIdentity: target.ReferenceHost,
			})
			if err != nil {
				return err
			}
			defer transport.Release()
		}
		complete(transport, route.peer, nil)
		return nil
	}
	if target.Transport.Type == sipforge.TransportUnspecified {
		target.Transport = selected
	}
	return endpoint.LocateSequence(ctx, target, func(candidates []sipforge.LocationCandidate, err error) {
		if err != nil {
			complete(nil, netip.AddrPort{}, err)
			return
		}
		for _, candidate := range candidates {
			if candidate.Transport.IsWebSocket() {
				go completeSubscriptionLocation(ctx, endpoint, target, candidates, preferred, route.tls, complete)
				return
			}
		}
		completeSubscriptionLocation(ctx, endpoint, target, candidates, preferred, route.tls, complete)
	})
}

func completeSubscriptionLocation(ctx context.Context, endpoint *sipforge.Endpoint, target sipforge.RouteTarget, candidates []sipforge.LocationCandidate, preferred *sipforge.Transport, policy *sipforge.TLSClientPolicy, complete func(*sipforge.Transport, netip.AddrPort, error)) {
	lastErr := sipforge.ErrUnsuitableTransport
	for _, candidate := range candidates {
		if err := context.Cause(ctx); err != nil {
			complete(nil, netip.AddrPort{}, err)
			return
		}
		if target.Transport.Protocol != "" && target.Transport.Protocol != candidate.Transport.Info().Protocol {
			continue
		}
		selected, err := acquireSubscriptionTransport(ctx, endpoint, candidate, target, preferred, policy)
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

func acquireSubscriptionTransport(ctx context.Context, endpoint *sipforge.Endpoint, candidate sipforge.LocationCandidate, target sipforge.RouteTarget, preferred *sipforge.Transport, tls *sipforge.TLSClientPolicy) (*sipforge.Transport, error) {
	sameType := preferred.Info().Type == candidate.Transport
	switch candidate.Transport {
	case sipforge.TransportWS, sipforge.TransportWS6, sipforge.TransportWSS, sipforge.TransportWSS6:
		return endpoint.AcquireWebSocketCandidate(ctx, target, candidate, tls)
	case sipforge.TransportUDP, sipforge.TransportUDP6:
		if sameType {
			if selected := preferred.Retain(); selected != nil {
				return selected, nil
			}
		}
		return endpoint.AcquireUDP(candidate.Transport)
	case sipforge.TransportTCP, sipforge.TransportTCP6:
		if stream, ok := preferred.StreamInfo(); sameType && ok && stream.Peer == candidate.Address {
			if selected, err := endpoint.AcquireTCP(candidate.Address, sipforge.TCPAcquireOptions{Selected: preferred}); err == nil {
				return selected, nil
			}
		}
		return endpoint.AcquireTCP(candidate.Address, sipforge.TCPAcquireOptions{})
	case sipforge.TransportTLS, sipforge.TransportTLS6:
		reference := target.ReferenceHost
		if tls != nil && !tls.MatchesReferenceIdentity(reference) {
			return nil, sipforge.ErrUnsuitableTransport
		}
		if stream, ok := preferred.StreamInfo(); sameType && ok && stream.Peer == candidate.Address {
			selected, err := endpoint.AcquireTLS(candidate.Address, sipforge.TLSAcquireOptions{
				Selected: preferred, Policy: tls, ReferenceIdentity: reference,
			})
			if err == nil {
				return selected, nil
			}
		}
		if tls == nil {
			var err error
			tls, err = sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{ExpectedIdentity: reference, ServerName: reference})
			if err != nil {
				return nil, err
			}
		}
		return endpoint.AcquireTLS(candidate.Address, sipforge.TLSAcquireOptions{Policy: tls})
	}
	return nil, sipforge.ErrUnsuitableTransport
}
