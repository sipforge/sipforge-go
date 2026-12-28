package invite

import (
	"context"
	"errors"
	"net/netip"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func (r *sessionRecord) followRedirect(state *clientRedirect, decision *redirectDecision, replaceTo bool) {
	ctx, cancel := context.WithTimeout(context.Background(), r.service.endpoint.TransactionTimers().TD)
	if !r.retain() {
		cancel()
		return
	}
	r.mu.Lock()
	if r.client.redirect != state || state.decision != decision || r.state == Disconnected {
		r.mu.Unlock()
		cancel()
		r.release(false)
		return
	}
	decision.cancel = cancel
	prior, preferred := r.dialog.Retain(), state.preferred.Retain()
	template, options := state.template, state.options
	timer := r.timerRequestLocked(true)
	r.mu.Unlock()

	dialog, out, err := prior.PrepareRedirectInvite(template, decision.target, replaceTo)
	prior.Release()
	if err != nil {
		preferred.Release()
		r.failRedirectPreparation(state, decision, err)
		r.release(false)
		return
	}
	err = r.writeClientTimerFields(out.Message(), timer)
	var nextTemplate *sip.Message
	if err == nil {
		nextTemplate, err = out.CloneLogicalRequest()
	}
	if err == nil {
		var target sipforge.RouteTarget
		target, err = out.InspectRequestRoute(sipforge.RequestRouteOptions{})
		if err == nil {
			policy := redirectTLSForTarget(options.TLSClientPolicy, target.ReferenceHost)
			err = r.locateTarget(ctx, target, preferred, policy, true,
				func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
					defer r.release(false)
					preferred.Release()
					if err != nil {
						out.Release()
						dialog.Release()
						r.failRedirectPreparation(state, decision, err)
						return
					}
					r.submitRedirectAttempt(ctx, state, decision, dialog, out, nextTemplate, transport, peer, policy, timer)
				})
		}
	}
	if err != nil {
		out.Release()
		dialog.Release()
		preferred.Release()
		r.failRedirectPreparation(state, decision, err)
		r.release(false)
	}
}

func (r *sessionRecord) failRedirectPreparation(state *clientRedirect, decision *redirectDecision, err error) {
	r.mu.Lock()
	if r.client.redirect != state || state.decision != decision || r.state == Disconnected {
		r.mu.Unlock()
		return
	}
	var finished *clientRedirect
	if errors.Is(err, sipforge.ErrEndpointClosed) {
		finished = r.stopRedirectLocked(Cause{Err: sipforge.ErrEndpointClosed}, nil)
	} else {
		if err != nil {
			state.lastCause = defaultEndCause(Cause{Err: err}, 503)
			state.lastResponse = nil
		}
		finished = r.queueRedirectDecisionLocked(state, nil)
	}
	r.mu.Unlock()
	if decision.cancel != nil {
		decision.cancel()
	}
	r.finishRedirectDecision(finished)
}

func redirectTLSForTarget(policy *sipforge.TLSClientPolicy, reference string) *sipforge.TLSClientPolicy {
	if !policy.MatchesReferenceIdentity(reference) {
		return nil
	}
	return policy
}

func (r *sessionRecord) submitRedirectAttempt(ctx context.Context, state *clientRedirect, decision *redirectDecision, dialog *sipforge.Dialog, out *sipforge.SendContext, template *sip.Message, transport *sipforge.Transport, peer netip.AddrPort, policy *sipforge.TLSClientPolicy, timer timerFields) {
	r.mu.Lock()
	expired := state.targets.expired(decision.target)
	currentTimer := r.timerRequestLocked(true)
	r.mu.Unlock()
	if expired {
		out.Release()
		dialog.Release()
		r.failRedirectPreparation(state, decision, nil)
		return
	}
	if timer != currentTimer {
		timer = currentTimer
		err := r.writeClientTimerFields(out.Message(), timer)
		if err == nil {
			err = r.writeClientTimerFields(template, timer)
		}
		if err != nil {
			out.Release()
			dialog.Release()
			r.failRedirectPreparation(state, decision, err)
			return
		}
	}
	options := state.options
	options.TLSClientPolicy = policy
	trickle, err := parseTrickleWire(out.Message())
	if err != nil {
		out.Release()
		dialog.Release()
		r.failRedirectPreparation(state, decision, err)
		return
	}
	attempt := &initialClientAttempt{
		transport: transport.Retain(), offer: state.offer, tls: policy,
		timer: timer, timerTemplate: template, timerOptions: options, timerPeer: peer,
		trickle: trickleInviteState{sent: trickle}, recording: state.recording,
	}
	tx, err := dialog.NewInviteTransaction(out, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		r.clientInviteEvent(attempt, tx, event)
	})
	if err != nil {
		attempt.release()
		out.Release()
		dialog.Release()
		r.failRedirectPreparation(state, decision, err)
		return
	}
	defer tx.Release()

	previous, err := r.installRedirectAttempt(state, decision, dialog, attempt, tx, template)
	dialog.Release()
	if err != nil {
		_ = tx.Terminate(0)
		attempt.release()
		out.Release()
		r.failRedirectPreparation(state, decision, err)
		return
	}
	defer previous.release()
	if _, _, err := tx.SendInvite(ctx, out, transport, peer, state.options.InviteClientOptions); err != nil {
		out.Release()
		r.rejectRedirectAttempt(state, decision, previous, attempt, tx, err)
	}
}

type previousRedirectDialog struct {
	dialog      *sipforge.Dialog
	usage       *sipforge.DialogUsage
	updateUsage *sipforge.DialogUsage
	template    *sip.Message
	cseq        uint32
}

func (previous *previousRedirectDialog) release() {
	previous.usage.Release()
	previous.updateUsage.Release()
	previous.dialog.Release()
}

func (r *sessionRecord) installRedirectAttempt(state *clientRedirect, decision *redirectDecision, dialog *sipforge.Dialog, attempt *initialClientAttempt, tx *sipforge.Transaction, template *sip.Message) (*previousRedirectDialog, error) {
	r.mu.Lock()
	if r.client.redirect != state || state.decision != decision || r.state == Disconnected {
		r.mu.Unlock()
		return nil, sipforge.ErrDialogState
	}
	previousUsage, previousUpdateUsage := r.end.usage, r.update.usage
	r.end.usage, r.update.usage = nil, nil
	if err := r.reserveDialogEndLocked(dialog); err != nil {
		r.end.usage, r.update.usage = previousUsage, previousUpdateUsage
		r.mu.Unlock()
		return nil, err
	}
	previous := &previousRedirectDialog{
		dialog: r.dialog, usage: previousUsage, updateUsage: previousUpdateUsage, template: state.template, cseq: r.cseq,
	}
	r.releaseInfoProgressLocked()
	r.dialog = dialog.Retain()
	r.cseq = tx.Info().CSeq
	attempt.tx, attempt.redirectCancel = tx.Retain(), decision.cancel
	r.client.attempt = attempt
	state.decision = nil
	state.template = template
	r.mu.Unlock()
	return previous, nil
}

func (r *sessionRecord) rejectRedirectAttempt(state *clientRedirect, decision *redirectDecision, previous *previousRedirectDialog, attempt *initialClientAttempt, tx *sipforge.Transaction, err error) {
	r.mu.Lock()
	if r.client.redirect != state || r.client.attempt != attempt {
		r.mu.Unlock()
		_ = tx.Terminate(0)
		return
	}
	failedDialog, failedUsage, failedUpdateUsage := r.dialog, r.end.usage, r.update.usage
	r.dialog, r.end.usage, r.cseq = previous.dialog, previous.usage, previous.cseq
	r.update.usage = previous.updateUsage
	previous.dialog, previous.usage, previous.updateUsage = nil, nil, nil
	r.client.attempt = nil
	state.template, state.decision = previous.template, decision
	r.mu.Unlock()

	failedUsage.Release()
	failedUpdateUsage.Release()
	failedDialog.Release()
	_ = tx.Terminate(0)
	attempt.release()
	r.failRedirectPreparation(state, decision, err)
}
