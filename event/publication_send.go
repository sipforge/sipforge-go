package event

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type publicationDispatch struct {
	attempt       *publicationAttempt
	tag           []byte
	deadline      time.Time
	via           *sipforge.ViaSentByOverride
	routing       []byte
	written       time.Time
	content       *publicationWireContent
	continuations int
	addedInitial  bool
}

type publicationWireContent struct {
	body        *sip.Body
	contentType []byte
}

func (p *PublicationClient) sendPublicationAttempt(draft *PublicationRequest, dispatch *publicationDispatch) error {
	out, message := draft.out, draft.Message()
	attempt := dispatch.attempt
	options := attempt.options
	if err := context.Cause(attempt.ctx); err != nil {
		return err
	}
	if dispatch.continuations != 0 && !sameConfiguredPublicationRoutes(message, p.routes) {
		return ErrInvalidPublication
	}
	if _, err := out.PrepareRequestRoute(sipforge.RequestRouteOptions{Transport: options.Transport, EnableHiddenRoutes: options.EnableHiddenRoutes}); err != nil {
		return err
	}
	if err := message.EnableSIPSRouteWire(); err != nil {
		return err
	}
	routing, err := message.RequestRoutingWire()
	if err != nil {
		return err
	}
	if dispatch.continuations != 0 && !bytes.Equal(routing, dispatch.routing) {
		return ErrInvalidPublication
	}
	dispatch.routing = routing
	logicalRoutes := publicationRouteHeaders(message)
	if p.initialDigest && dispatch.continuations == 0 {
		if _, _, present := message.FindHeaderByName([]byte("Authorization"), nil, 0); !present {
			if err := out.PrepareInitialDigest(p.digest); err != nil {
				return err
			}
			dispatch.addedInitial = true
		}
	}
	var authorization []sip.Header
	if dispatch.continuations != 0 || dispatch.addedInitial {
		authorization = publicationAuthorization(message)
	}
	native := sipforge.StatefulRequestOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: options.Transport, TLSClientPolicy: options.TLSClientPolicy,
			EnableHiddenRoutes: options.EnableHiddenRoutes, DisableRPort: options.DisableRPort},
		MaxRetransmissions: options.MaxRetransmissions,
		ViaSentBy:          dispatch.via,
		ValidateRequest: func(view sipforge.MessageView) error {
			msg, ok := view.(*sip.Message)
			if !ok || !samePublicationRouting(msg, dispatch.routing) ||
				!sameConfiguredPublicationRoutes(msg, logicalRoutes) {
				return ErrInvalidPublication
			}
			if err := checkPublicationIdentity(draft, msg); err != nil {
				return err
			}
			return p.checkPublicationWire(draft, dispatch, msg, false)
		},
		ValidateEncodedRequest: func(wire []byte) error {
			msg, err := sip.Parse(wire)
			if err != nil {
				return errors.Join(ErrInvalidPublication, err)
			}
			if !samePublicationRouting(msg, dispatch.routing) {
				return ErrInvalidPublication
			}
			if err := checkPublicationSequence(draft, msg); err != nil {
				return err
			}
			if err := p.checkPublicationWire(draft, dispatch, msg, true); err != nil {
				return err
			}
			if authorization != nil && !samePublicationAuthorization(authorization, msg) {
				return ErrInvalidPublication
			}
			return dispatch.checkContent(msg)
		},
		OnWritten: func(at time.Time) {
			p.mu.Lock()
			dispatch.written = at
			attempt.written = true
			p.mu.Unlock()
		},
	}
	ctx := attempt.ctx
	stopLeaseDeadline := func() {}
	if !dispatch.deadline.IsZero() {
		ctx, stopLeaseDeadline = context.WithDeadlineCause(ctx, dispatch.deadline, ErrPublicationCondition)
	}
	retained := draft.Retain()
	if retained == nil {
		stopLeaseDeadline()
		return ErrInvalidPublication
	}
	_, err = p.endpoint.SendStatefulRequest(ctx, out, native, func(_ *sipforge.Transaction, event sipforge.TransactionEvent) {
		stopLeaseDeadline()
		defer retained.Release()
		p.completePublicationAttempt(retained, dispatch, event)
	})
	if err != nil {
		stopLeaseDeadline()
		retained.Release()
	}
	return err
}

func (dispatch *publicationDispatch) checkContent(message *sip.Message) error {
	body := message.Body()
	if body == nil {
		return nil
	}
	_, field, _ := message.FindHeaderByType(sip.HeaderContentType, 0)
	value := field.Value()
	if content := dispatch.content; content != nil {
		if !bytes.Equal(content.body.Bytes(), body.Bytes()) || !bytes.Equal(content.contentType, value) {
			return ErrInvalidPublication
		}
		return nil
	}
	owned, err := body.Clone()
	if err != nil {
		return err
	}
	dispatch.content = &publicationWireContent{body: owned, contentType: bytes.Clone(value)}
	return nil
}

func publicationAuthorization(message *sip.Message) []sip.Header {
	var fields []sip.Header
	for i := range message.HeaderCount() {
		field, _ := message.HeaderAt(i)
		if bytes.EqualFold(field.WireName(), []byte("Authorization")) ||
			bytes.EqualFold(field.WireName(), []byte("Proxy-Authorization")) {
			fields = append(fields, field.Clone())
		}
	}
	return fields
}

func samePublicationAuthorization(expected []sip.Header, message *sip.Message) bool {
	actual := publicationAuthorization(message)
	if len(actual) != len(expected) {
		return false
	}
	for i, field := range expected {
		if !bytes.EqualFold(field.WireName(), actual[i].WireName()) || !bytes.Equal(field.Value(), actual[i].Value()) {
			return false
		}
	}
	return true
}

func (p *PublicationClient) restorePublication(draft *PublicationRequest, dispatch *publicationDispatch, err error) error {
	if _, restoreErr := draft.out.RestoreRequestRoute(); restoreErr != nil {
		err = errors.Join(err, restoreErr)
	}
	if index, route, found := draft.Message().FindHeaderByType(sip.HeaderRoute, 0); found {
		// HeaderAt omits the transport's hidden-Route marker. Restore the
		// visible row for the caller's next attempt.
		if restoreErr := draft.Message().ReplaceHeader(index, route); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
	}
	if index, row, found := draft.Message().FindHeaderByName([]byte("Via"), []byte("v"), 0); found && len(row.Value()) != 0 {
		via, _ := sip.BorrowGenericHeader(row.WireName(), nil)
		if restoreErr := draft.Message().ReplaceHeader(index, via); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
	}
	if dispatch.addedInitial {
		if _, _, removeErr := draft.Message().RemoveHeaderByType(sip.HeaderAuthorization, 0); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}
	if len(dispatch.tag) != 0 {
		if index, _, found := draft.Message().FindHeaderByName([]byte("SIP-If-Match"), nil, 0); found {
			if _, _, removeErr := draft.Message().RemoveHeaderByType(sip.HeaderGeneric, index); removeErr != nil {
				err = errors.Join(err, removeErr)
			}
		}
	}
	return err
}

func appendPublicationCondition(message *sip.Message, tag []byte) error {
	if len(tag) == 0 {
		return nil
	}
	field, err := sip.BorrowGenericHeader([]byte("SIP-If-Match"), tag)
	if err != nil {
		return err
	}
	return message.AppendHeader(field)
}

func samePublicationRouting(message *sip.Message, expected []byte) bool {
	actual, err := message.RequestRoutingWire()
	return err == nil && bytes.Equal(expected, actual)
}

func publicationRouteHeaders(message *sip.Message) []sip.Header {
	var routes []sip.Header
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if row.Type() == sip.HeaderRoute {
			routes = append(routes, row.Clone())
		}
	}
	return routes
}

// Check the logical Route list as well as its wire projection. The first
// logical Route can select a peer even when omitted from the wire.
func sameConfiguredPublicationRoutes(message *sip.Message, expected []sip.Header) bool {
	index := 0
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("Route")) {
			continue
		}
		if index == len(expected) || row.Type() != sip.HeaderRoute || !bytes.Equal(row.Value(), expected[index].Value()) {
			return false
		}
		index++
	}
	return index == len(expected)
}

func (p *PublicationClient) checkPublicationDraft(draft *PublicationRequest, message *sip.Message) error {
	if draft.operation > PublicationRemove || !samePublicationRouting(message, draft.routing) ||
		!sameConfiguredPublicationRoutes(message, p.routes) {
		return ErrInvalidPublication
	}
	if err := checkPublicationIdentity(draft, message); err != nil {
		return err
	}
	index, via, present := message.FindHeaderByName([]byte("Via"), []byte("v"), 0)
	if !present || via.Type() != sip.HeaderGeneric || len(via.Value()) != 0 {
		return ErrInvalidPublication
	}
	if _, _, extra := message.FindHeaderByName([]byte("Via"), []byte("v"), index+1); extra {
		return ErrInvalidPublication
	}
	return p.checkPublicationWire(draft, &publicationDispatch{}, message, false)
}

func checkPublicationIdentity(draft *PublicationRequest, message *sip.Message) error {
	if err := checkPublicationSequence(draft, message); err != nil {
		return err
	}
	for _, party := range []struct {
		name, compact string
		expected      sip.Header
	}{
		{"From", "f", draft.from},
		{"To", "t", draft.to},
	} {
		index, row, found := message.FindHeaderByName([]byte(party.name), []byte(party.compact), 0)
		if !found || !bytes.Equal(party.expected.Value(), row.Value()) {
			return ErrInvalidPublication
		}
		if _, _, extra := message.FindHeaderByName([]byte(party.name), []byte(party.compact), index+1); extra {
			return ErrInvalidPublication
		}
	}
	return nil
}

func checkPublicationSequence(draft *PublicationRequest, message *sip.Message) error {
	if !message.IsRequest() || string(message.Method().Token()) != "PUBLISH" {
		return ErrInvalidPublication
	}
	index, sequence, found := message.FindHeaderByName([]byte("CSeq"), nil, 0)
	cseq, method, valid := sequence.CSeq()
	if !found || !valid || cseq != draft.cseq || string(method.Token()) != "PUBLISH" {
		return ErrInvalidPublication
	}
	if _, _, extra := message.FindHeaderByName([]byte("CSeq"), nil, index+1); extra {
		return ErrInvalidPublication
	}
	index, row, found := message.FindHeaderByName([]byte("Call-ID"), []byte("i"), 0)
	if !found || string(row.Value()) != draft.callID {
		return ErrInvalidPublication
	}
	if _, _, extra := message.FindHeaderByName([]byte("Call-ID"), []byte("i"), index+1); extra {
		return ErrInvalidPublication
	}
	return nil
}

func (p *PublicationClient) checkPublicationWire(draft *PublicationRequest, dispatch *publicationDispatch, message *sip.Message, encoded bool) error {
	if dispatch.attempt != nil {
		if !dispatch.deadline.IsZero() && !time.Now().Before(dispatch.deadline) {
			return ErrPublicationCondition
		}
		p.mu.Lock()
		live := p.pending == dispatch.attempt && !p.closed
		superseded := dispatch.attempt.automatic && dispatch.attempt.maintenance != p.maintenance
		p.mu.Unlock()
		if !live {
			return ErrPublicationClosed
		}
		if superseded {
			return context.Canceled
		}
	}
	field, found := notifyEventField(message, -1)
	if !found || !sameSubscriptionEvent(p.event, field) {
		return ErrInvalidPublication
	}
	index, hops, found := message.FindHeaderByName([]byte("Max-Forwards"), nil, 0)
	number, valid := hops.NumericValue()
	if !found || !valid || number > 255 {
		return ErrInvalidPublication
	}
	if _, _, extra := message.FindHeaderByName([]byte("Max-Forwards"), nil, index+1); extra {
		return ErrInvalidPublication
	}
	interval, present, valid := subscriptionExpires(message)
	if !valid || present != draft.hasExpires || present && interval != draft.expires {
		return ErrInvalidPublication
	}
	condIndex, condition, found := message.FindHeaderByName([]byte("SIP-If-Match"), nil, 0)
	if found != (len(dispatch.tag) != 0) || found && !bytes.Equal(condition.Value(), dispatch.tag) {
		return ErrInvalidPublication
	}
	if found {
		if _, _, extra := message.FindHeaderByName([]byte("SIP-If-Match"), nil, condIndex+1); extra {
			return ErrInvalidPublication
		}
	}
	if _, _, exists := message.FindHeaderByName([]byte("Contact"), []byte("m"), 0); exists {
		return ErrInvalidPublication
	}
	if _, _, exists := message.FindHeaderByName([]byte("Subscription-State"), nil, 0); exists {
		return ErrInvalidPublication
	}
	if _, _, exists := message.FindHeaderByName([]byte("SIP-ETag"), nil, 0); exists {
		return ErrInvalidPublication
	}
	return checkPublicationBody(draft.operation, message, encoded)
}

func checkPublicationBody(operation PublicationOperation, message *sip.Message, encoded bool) error {
	body := message.Body()
	bearing := operation == PublicationInitial || operation == PublicationModify
	if (body != nil) != bearing {
		return fmt.Errorf("%w: PUBLISH body does not match operation", ErrInvalidPublication)
	}
	if !bearing {
		return nil
	}
	media := body.MediaType()
	if len(media.Type) == 0 || len(media.Subtype) == 0 {
		if _, row, found := message.FindHeaderByType(sip.HeaderContentType, 0); found {
			media, _ = row.ContentType()
		}
	}
	if len(media.Type) == 0 || len(media.Subtype) == 0 || encoded && len(body.Bytes()) == 0 {
		return fmt.Errorf("%w: PUBLISH content requires a body and media type", ErrInvalidPublication)
	}
	return nil
}
