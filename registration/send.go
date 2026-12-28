package registration

import (
	"bytes"
	"context"
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

// Send submits a prepared REGISTER on this client. Acceptance transfers one
// send reference before any callback can run. A rejected submission leaves the
// reference with the caller. A terminal local outcome already available on
// return is reported in the submission summary. Keep access to the prepared
// message serialized across all retained references. An explicit transport
// remains held through any follow-up attempts after acceptance. With
// AutoRefresh, keep ctx live for the entire automatic registration.
func (r *Client) Send(ctx context.Context, out *sipforge.SendContext, options SendOptions) (Submission, error) {
	return r.sendRegistration(ctx, out, options, nil)
}

func (r *Client) sendRegistration(ctx context.Context, out *sipforge.SendContext, options SendOptions, plan *registrationRefresh) (Submission, error) {
	const action = "submit SIP registration"
	draft, err := r.registrationDraft(out)
	if err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	op, sequence, err := r.admitRegistration(draft, options, plan)
	if err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	accepted := false
	defer func() {
		if !accepted {
			op.reject()
		}
	}()
	if ctx == nil || options.MaxRetransmissions < 0 || options.MaxRetries < 0 || options.RefreshLead < 0 {
		return Submission{}, endpointError(action, "", ErrInvalidRequest)
	}
	if err := r.port.Check(); err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	ownedCtx, cancel := context.WithCancelCause(ctx)
	stopEndpoint := context.AfterFunc(r.port.Context(), func() {
		cancel(sipforge.ErrEndpointClosed)
	})
	var refreshCtx context.Context
	var cancelRefresh context.CancelCauseFunc
	if options.AutoRefresh && draft.mode == Update {
		// Application context methods can call back into the client. The
		// scheduling path uses only this standard context under its lock.
		refreshCtx, cancelRefresh = context.WithCancelCause(ctx)
	}
	r.mu.Lock()
	op.ctx, op.cancel, op.stopEndpoint, op.ownerCtx = ownedCtx, cancel, stopEndpoint, ctx
	op.refreshCtx, op.cancelRefresh = refreshCtx, cancelRefresh
	destroyed := r.destroyed && !op.suppress
	r.mu.Unlock()
	if destroyed {
		return Submission{}, endpointError(action, "", context.Canceled)
	}

	message := out.Message()
	if err := op.validateRequest(message); err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	held, err := r.acquireRegistrationTransport(options.Transport)
	if err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	op.options.Transport = held
	header, err := r.port.CSeq(sequence, true, message.Method())
	if err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	index, _, _ := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	if err := message.ReplaceHeader(index, header); err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	if err := op.submit(out); err != nil {
		return Submission{}, endpointError(action, "", err)
	}
	accepted = true

	r.mu.Lock()
	result := op.inline
	r.mu.Unlock()
	return result, nil
}

func (r *Client) registrationDraft(out *sipforge.SendContext) (*registrationDraft, error) {
	if r == nil || r.endpoint == nil {
		return nil, ErrInvalidRequest
	}
	draft, _ := r.port.Draft(out).(*registrationDraft)
	if draft == nil || draft.client != r {
		return nil, ErrInvalidRequest
	}
	return draft, nil
}

func (r *Client) admitRegistration(draft *registrationDraft, options SendOptions, plan *registrationRefresh) (*registrationOperation, uint32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil || r.reservation != nil && r.reservation != draft {
		return nil, 0, ErrBusy
	}
	if plan != nil {
		if err := r.claimRegistrationRefreshLocked(plan); err != nil {
			return nil, 0, err
		}
	}
	reserved := r.reservation == draft
	if reserved {
		r.reservation = nil
	}
	if r.destroyed {
		if !reserved {
			return nil, 0, ErrDestroyed
		}
		if draft.mode == Update {
			return nil, 0, context.Canceled
		}
	}
	// The operation records its own hold after validating the submission.
	op := &registrationOperation{
		client: r, draft: draft, options: options, digest: r.digest,
		suppress: r.destroyed, explicitTransport: options.Transport != nil,
	}
	op.options.Transport = nil
	r.active = op
	return op, r.nextCSeq, nil
}

// submit gives one request reference to the transaction service on acceptance.
// The operation keeps a separate reference for its authentication and interval
// corrections. The current attempt is installed before callbacks can run.
func (op *registrationOperation) submit(out *sipforge.SendContext) error {
	r := op.client
	draft, err := r.registrationDraft(out)
	if err != nil || draft != op.draft {
		return ErrInvalidRequest
	}
	message := out.Message()
	if err := op.validateRequest(message); err != nil {
		return err
	}
	sequence, _, _ := transaction.CSeq(message, false)
	if err := context.Cause(op.ctx); err != nil {
		return err
	}
	if err := message.ClearTopViaBranch(); err != nil {
		return err
	}
	attempt := &registrationAttempt{request: out.Retain(), cseq: sequence}
	if attempt.request == nil {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	switch {
	case op.finished || r.active != op || (r.destroyed && !op.suppress):
		err = context.Canceled
	case r.nextCSeq != sequence:
		err = ErrSuperseded
	}
	if err != nil {
		r.mu.Unlock()
		attempt.release()
		return err
	}
	previous := op.attempt
	op.attempt = attempt
	op.deferred = false
	minimum := op.minimumExpiry
	r.mu.Unlock()
	previous.release()

	options := sipforge.StatefulRequestOptions{
		StatelessOptions:   op.options.StatelessOptions,
		MaxRetransmissions: op.options.MaxRetransmissions,
	}
	guards := sipforge.RegistrationGuards{
		Admitted: func() { op.registrationAttemptAdmitted(attempt) },
		Request: func(message *sip.Message) error {
			if err := op.validateRequest(message); err != nil {
				return err
			}
			if minimum > 0 {
				below, err := registrationIntervalsBelowMinimum(message, minimum, true)
				if err != nil {
					return err
				}
				if below {
					return fmt.Errorf("%w: retry Contact expiry must meet Min-Expires %d", ErrInvalidRequest, minimum)
				}
			}
			removals, err := registrationWireRemovals(message, draft.removals)
			if err != nil {
				return err
			}
			bindings, err := snapshotRegistrationBindings(message, draft.marker, r.port.TransportBytes())
			if err != nil {
				return err
			}
			expiry, err := registrationInterval(message, "Expires", sip.HeaderExpires)
			if err != nil {
				return err
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if op.attempt != attempt || r.destroyed && !op.suppress {
				return context.Canceled
			}
			attempt.removals = removals
			attempt.bindings = bindings
			attempt.requestedExpiry = expiry
			return nil
		},
		Via: func(transport *sipforge.Transport) (sipforge.PublishedAddress, error) {
			return op.selectRegistrationVia(attempt, transport)
		},
		Response: func(message *sip.Message) bool {
			return matchesRegistrationResponse(message, r.callID, sequence)
		},
	}
	_, err = r.port.Start(op.ctx, out, options, func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
		op.handleAttempt(attempt, tx, event)
	}, func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
		if event.Kind == sipforge.TransactionTransmit {
			op.transmitted(attempt)
		}
	}, guards)
	if err != nil {
		r.mu.Lock()
		stillOwned := op.attempt == attempt
		if stillOwned {
			op.attempt = nil
		}
		r.mu.Unlock()
		if stillOwned {
			attempt.release()
		}
	}
	return err
}

// Admission supersedes an earlier update's policy after ownership transfer
// and before ordinary transmission or completion. Rejected sends leave the
// prior plan eligible, as does removal until a received success.
func (op *registrationOperation) registrationAttemptAdmitted(attempt *registrationAttempt) {
	if op.draft.mode != Update {
		return
	}
	r := op.client
	r.mu.Lock()
	var previous *registrationRefresh
	if r.active == op && op.attempt == attempt && !r.destroyed {
		r.autoRefresh = op.options.AutoRefresh
		previous = r.detachRegistrationRefreshLocked()
	}
	r.mu.Unlock()
	previous.release()
}

func (op *registrationOperation) transmitted(attempt *registrationAttempt) {
	r := op.client
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != op || op.attempt != attempt || r.nextCSeq != attempt.cseq {
		return
	}
	r.latestCSeq = attempt.cseq
	r.hasLatest = !r.destroyed
	r.nextCSeq++
}

func (r *Client) validateRegistrationRequest(message *sip.Message) error {
	_, method, err := transaction.CSeq(message, false)
	if err != nil || !message.IsRequest() || method.Kind() != sip.MethodRegister || message.Body() != nil {
		return ErrInvalidRequest
	}
	callID, err := transaction.CallID(message)
	if err != nil || callID != r.callID {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	registrar, fromIdentity, toIdentity := r.config.registrar, r.config.from, r.config.to
	r.mu.Unlock()
	from, err := transaction.Singleton(message, "From", "f", sip.HeaderFrom)
	if err != nil || !bytes.Equal(from.Value(), fromIdentity.Value()) {
		return fmt.Errorf("%w: From identity changed", ErrInvalidRequest)
	}
	to, err := transaction.Singleton(message, "To", "t", sip.HeaderTo)
	if err != nil || !bytes.Equal(to.Value(), toIdentity.Value()) {
		return fmt.Errorf("%w: To identity changed", ErrInvalidRequest)
	}
	if _, err := registrationInterval(message, "Expires", sip.HeaderExpires); err != nil {
		return fmt.Errorf("%w: Expires: %w", ErrInvalidRequest, err)
	}
	return validateRegistrationWireContacts(registrar, from, to, message)
}

func (op *registrationOperation) validateRequest(message *sip.Message) error {
	if err := op.client.validateRegistrationRequest(message); err != nil {
		return err
	}
	if op.draft.mode == Update || isZeroRegistrationRemoval(message, op.draft.mode) {
		return nil
	}
	if op.suppress {
		return context.Canceled
	}
	return fmt.Errorf("%w: unregistration requires zero expiry", ErrInvalidRequest)
}

func matchesRegistrationResponse(message *sip.Message, callID string, sequence uint32) bool {
	receivedSeq, method, err := transaction.CSeq(message, false)
	if err != nil || receivedSeq != sequence || method.Kind() != sip.MethodRegister {
		return false
	}
	receivedID, err := transaction.CallID(message)
	return err == nil && receivedID == callID
}

// Reconcile the prepared removal generations with this attempt after transmit
// hooks. An identical Contact with a conflicting expiry is ambiguous and
// leaves the pending removal in place.
func registrationWireRemovals(message *sip.Message, candidates []registrationRemoval) ([]uint64, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	contacts, err := registrationMessageContacts(message)
	if err != nil || len(contacts) == 0 {
		return nil, err
	}
	defaultExpiry, err := registrationInterval(message, "Expires", sip.HeaderExpires)
	if err != nil {
		return nil, err
	}
	defaultZero := defaultExpiry.Present && defaultExpiry.Seconds == 0
	first, _ := contacts[0].Address()
	if first.Wildcard() && len(contacts) == 1 && defaultZero {
		generations := make([]uint64, 0, len(candidates))
		for _, candidate := range candidates {
			generations = append(generations, candidate.generation)
		}
		return generations, nil
	}

	type sentContact struct {
		uri  *sip.URI
		zero bool
	}
	sent := make([]sentContact, 0, len(contacts))
	for _, header := range contacts {
		address, _ := header.Address()
		uri, err := registrationWireContactURI(header)
		if err != nil {
			return nil, err
		}
		seconds, present := address.Expires()
		sent = append(sent, sentContact{uri: uri, zero: present && seconds == 0 || !present && defaultZero})
	}
	var generations []uint64
	for _, candidate := range candidates {
		target, err := registrationWireContactURI(candidate.header)
		if err != nil {
			return nil, err
		}
		matched := false
		for _, contact := range sent {
			if !target.Match(contact.uri, sip.SIPURIMatchOptions{Protocol: true}) {
				continue
			}
			matched = contact.zero
			if !matched {
				break
			}
		}
		if matched {
			generations = append(generations, candidate.generation)
		}
	}
	return generations, nil
}

func registrationWireContactURI(header sip.Header) (*sip.URI, error) {
	address, _ := header.Address()
	uri := address.URI()
	// Registration serialization can omit parameters that participate in
	// URI comparison, so compare the URIs the registrar will see.
	wire, err := renderRegistrationURI(uri, len(header.Value()), sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRegistrationContact})
	if err != nil {
		return nil, err
	}
	return sip.ParseURI(wire, sip.URIParseOptions{})
}

func isZeroRegistrationRemoval(message *sip.Message, mode Mode) bool {
	if mode != Unregister && mode != UnregisterAll {
		return false
	}
	expiry, err := transaction.Singleton(message, "Expires", "", sip.HeaderExpires)
	if err != nil {
		return false
	}
	if seconds, ok := expiry.NumericValue(); !ok || seconds != 0 {
		return false
	}
	contacts, err := registrationMessageContacts(message)
	if err != nil {
		return false
	}
	for _, field := range contacts {
		address, ok := field.Address()
		if !ok || address.Wildcard() != (mode == UnregisterAll) {
			return false
		}
		if seconds, present := address.Expires(); present && seconds != 0 {
			return false
		}
	}
	if mode == UnregisterAll {
		return len(contacts) == 1
	}
	return len(contacts) > 0
}
