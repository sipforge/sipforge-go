package routing

import (
	"fmt"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// RequestPreparation applies SIP route edits and retains the original
// routing state after a strict rewrite. Its zero value is ready to use.
// Serialize access with edits to the associated message.
type RequestPreparation struct {
	message            *sip.Message
	rewrite            *sip.RequestRouteRewrite
	hop                Target
	ttl                bool
	requestedTransport transport.Type
}

// Rewrite returns the saved strict edit, including an edit invalidated by
// later routing changes. The edit borrows the original message.
func (p *RequestPreparation) Rewrite() *sip.RequestRouteRewrite { return p.rewrite }

// Prepare validates the next hop and applies a planned route edit. If
// selectTransport is nonnil, it may validate or adjust the target before
// the edit. The selector must leave the message and preparation unchanged.
// Prepare reports appliedStrict only when it creates a new strict rewrite.
// While a rewrite is saved, prepare only the same message or call Restore
// before reusing the preparation.
func (p *RequestPreparation) Prepare(m *sip.Message, options RequestOptions, selectTransport func(Target, bool) (Target, error)) (target Target, appliedStrict bool, err error) {
	if selectTransport == nil {
		return p.PrepareWithTransport(m, options, nil)
	}
	return p.PrepareWithTransport(m, options, func(target Target, ttl bool, _ transport.Type) (Target, error) {
		return selectTransport(target, ttl)
	})
}

// PrepareWithTransport is like [RequestPreparation.Prepare], with the known
// transport explicitly named by the selected URI available to the selector.
// The explicit transport remains available through an intact strict rewrite.
// An omitted or unknown transport reports Unspecified.
func (p *RequestPreparation) PrepareWithTransport(m *sip.Message, options RequestOptions, selectTransport func(Target, bool, transport.Type) (Target, error)) (target Target, appliedStrict bool, err error) {
	if m == nil || !m.IsRequest() {
		return Target{}, false, fmt.Errorf("%w: preparation requires an editable SIP request", ErrInvalidRoute)
	}
	if p.rewrite != nil {
		if p.message != m || !p.rewrite.Intact() {
			return Target{}, false, ErrRouteChanged
		}
		if p.ttl && options.UnicastOnly {
			return Target{}, false, fmt.Errorf("%w: stateless requests require a unicast route", ErrUnsuitableTransport)
		}
		target = PreferTLS(p.hop, options.DisableAutomaticTLS)
		if selectTransport != nil {
			target, err = selectTransport(target, p.ttl, p.requestedTransport)
		}
		return target, false, err
	}

	plan, requested, err := planRequest(m, options)
	if err != nil {
		return Target{}, false, err
	}
	target = plan.Target
	if selectTransport != nil {
		target, err = selectTransport(target, plan.TTL, requested)
		if err != nil {
			return Target{}, false, err
		}
	}
	if plan.HideFirst {
		if err := m.HideFirstRoute(); err != nil {
			return Target{}, false, fmt.Errorf("%w: %w", ErrInvalidRoute, err)
		}
	} else if plan.RewriteStrict {
		edit, err := m.RewriteStrictRoute()
		if err != nil {
			return Target{}, false, fmt.Errorf("%w: %w", ErrInvalidRoute, err)
		}
		*p = RequestPreparation{message: m, rewrite: edit, hop: plan.Hop, ttl: plan.TTL, requestedTransport: requested}
		return target, true, nil
	}
	return target, false, nil
}

// Restore restores the original routing values once. A stale rewrite returns
// ErrRouteChanged and is discarded, preserving the caller's current edits.
func (p *RequestPreparation) Restore() (bool, error) {
	edit := p.rewrite
	if edit == nil {
		return false, nil
	}
	if !edit.Intact() {
		*p = RequestPreparation{}
		return false, ErrRouteChanged
	}
	restored, err := edit.Restore()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRouteChanged, err)
	}
	*p = RequestPreparation{}
	return restored, nil
}
