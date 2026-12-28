package event

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

// PublicationOptions configures one event publication. TargetText, FromText
// and ToText are independent counted address values. ToText must be untagged.
// The client copies the configuration. Token is passed to the completion
// callback as supplied. HasExpires selects a positive Expires preference.
type PublicationOptions struct {
	Event                        []byte
	TargetText, FromText, ToText []byte
	Expires                      uint32
	HasExpires                   bool
	Routes, Headers              []sip.Header
	Token                        any
	OnComplete                   func(*PublicationClient, PublicationResult)
	// DisableQueue rejects submissions while another operation is active.
	DisableQueue bool
	// QueueCapacity bounds waiting operations. Zero selects 32.
	QueueCapacity int
	// AutoRefresh sets the default maintenance policy for prepared requests.
	AutoRefresh bool
	// Digest configures the client's own independent authentication session.
	Digest auth.DigestClientOptions
}

// PublicationPrepareOptions selects maintenance for one prepared request.
// Manual and removal preparation cancel a previously scheduled renewal.
type PublicationPrepareOptions struct {
	AutoRefresh bool
}

// PublicationOperation selects the content and expiry rules for a PUBLISH.
type PublicationOperation uint8

const (
	PublicationInitial PublicationOperation = iota // Create a publication with a body.
	PublicationModify                              // Replace an active publication's body.
	PublicationRefresh                             // Extend an active publication without a body.
	PublicationRemove                              // Remove an active publication without a body.
)

// PublicationRequest owns a reference to an editable, unsent PUBLISH. Use
// Retain to acquire another reference. Serialize all access to its message
// across retained handles. Do not copy a PublicationRequest value.
type PublicationRequest struct {
	client      *PublicationClient
	state       *publicationDraftState
	operation   PublicationOperation
	out         *sipforge.SendContext
	expires     uint32
	hasExpires  bool
	callID      string
	cseq        uint32
	from, to    sip.Header
	routing     []byte
	autoRefresh bool
	maintenance uint64
}

// Protected by the owning client's mutex and shared by retained references.
type publicationDraftState struct{ submitted bool }

// NewPublicationClient creates an out-of-dialog publication client for one
// resource and event package. Keep options stable until it returns.
func NewPublicationClient(endpoint *sipforge.Endpoint, options PublicationOptions) (*PublicationClient, error) {
	if endpoint == nil {
		return nil, sipforge.ErrEndpointClosed
	}
	if options.HasExpires && options.Expires == 0 {
		return nil, fmt.Errorf("%w: a publication expiry preference must be positive", ErrInvalidPublication)
	}
	if options.QueueCapacity < 0 {
		return nil, fmt.Errorf("%w: publication queue capacity is negative", ErrInvalidPublication)
	}
	queueCapacity := options.QueueCapacity
	if options.DisableQueue {
		queueCapacity = 0
	} else if queueCapacity == 0 {
		queueCapacity = 32
	}
	digest, err := auth.NewDigestClient(options.Digest)
	if err != nil {
		return nil, err
	}
	event, err := sip.NewEventHeader(sip.EventValue{Name: options.Event})
	if err != nil {
		return nil, fmt.Errorf("%w: Event: %w", ErrInvalidPublication, err)
	}
	target, err := sip.ParseURI(bytes.Clone(options.TargetText), sip.URIParseOptions{})
	if err != nil {
		return nil, fmt.Errorf("%w: request target: %w", ErrInvalidPublicationURI, err)
	}
	method, _ := sip.BorrowMethod([]byte("PUBLISH"))
	request := sipforge.RequestSpec{
		Method: method, Target: target, FromText: bytes.Clone(options.FromText), ToText: bytes.Clone(options.ToText),
	}
	if err := validatePublicationConfiguration(endpoint, request); err != nil {
		return nil, err
	}
	routes, err := clonePublicationRoutes(options.Routes)
	if err != nil {
		return nil, err
	}
	headers, err := clonePublicationHeaders(options.Headers)
	if err != nil {
		return nil, err
	}
	return &PublicationClient{
		endpoint: endpoint, request: request, event: event, routes: routes, headers: headers,
		expires: options.Expires, hasExpires: options.HasExpires, token: options.Token, onComplete: options.OnComplete,
		digest: digest, initialDigest: options.Digest.Initial != nil, defaultAuto: options.AutoRefresh, queueCapacity: queueCapacity,
	}, nil
}

func validatePublicationConfiguration(endpoint *sipforge.Endpoint, request sipforge.RequestSpec) error {
	// Use the native request parser without consuming an origin sequence.
	request.HasCSeq = true
	draft, err := endpoint.NewRequest(request)
	if err != nil {
		if errors.Is(err, sipforge.ErrInvalidRequestTarget) || errors.Is(err, sipforge.ErrInvalidRequestHeader) {
			return errors.Join(ErrInvalidPublicationURI, err)
		}
		return err
	}
	defer draft.Release()
	_, to, _ := draft.Message().FindHeaderByType(sip.HeaderTo, 0)
	address, _ := to.Address()
	if _, tagged := address.Tag(); tagged {
		return fmt.Errorf("%w: PUBLISH requires an untagged To", ErrInvalidPublicationURI)
	}
	return nil
}

func clonePublicationRoutes(routes []sip.Header) ([]sip.Header, error) {
	owned := make([]sip.Header, len(routes))
	for i, row := range routes {
		address, ok := row.Address()
		if row.Type() != sip.HeaderRoute || !ok {
			return nil, fmt.Errorf("%w: route %d requires a typed Route", ErrInvalidPublication, i)
		}
		uri := address.URI()
		if _, ok := uri.AsSIPURI(); !ok {
			return nil, fmt.Errorf("%w: route %d requires a SIP or SIPS URI", ErrInvalidPublicationURI, i)
		}
		if _, err := uri.WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRoute}); err != nil && !errors.Is(err, io.ErrShortBuffer) {
			return nil, fmt.Errorf("%w: route %d: %w", ErrInvalidPublicationURI, i, err)
		}
		owned[i] = row.Clone()
	}
	return owned, nil
}

func clonePublicationHeaders(headers []sip.Header) ([]sip.Header, error) {
	owned := make([]sip.Header, len(headers))
	for i, row := range headers {
		if !publicationExtraHeader(row) {
			return nil, fmt.Errorf("%w: %q is managed by PUBLISH preparation", ErrInvalidPublication, row.WireName())
		}
		owned[i] = row.Clone()
	}
	return owned, nil
}

func publicationExtraHeader(row sip.Header) bool {
	if row.Type() == sip.HeaderInvalid {
		return false
	}
	switch strings.ToLower(string(row.WireName())) {
	case "via", "v", "max-forwards", "from", "f", "to", "t", "call-id", "i", "cseq", "contact", "m",
		"route", "record-route", "event", "o", "expires", "sip-if-match", "sip-etag", "content-type", "c", "content-length", "l":
		return false
	default:
		return true
	}
}

// SetExpires sets the expiry preference for subsequent preparations. A false
// present value clears the preference. A present value must be positive.
func (client *PublicationClient) SetExpires(expires uint32, present bool) error {
	if client == nil {
		return ErrPublicationClosed
	}
	if present && expires == 0 {
		return fmt.Errorf("%w: a publication expiry preference must be positive", ErrInvalidPublication)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.endpoint == nil || client.closed {
		return ErrPublicationClosed
	}
	client.expires, client.hasExpires = expires, present
	return nil
}

// SetHeaders replaces the extra fields for subsequent preparations and owns
// copies of the supplied values. A nil or empty list clears the extra fields.
func (client *PublicationClient) SetHeaders(headers []sip.Header) error {
	if client == nil {
		return ErrPublicationClosed
	}
	owned, err := clonePublicationHeaders(headers)
	if err != nil {
		return err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.endpoint == nil || client.closed {
		return ErrPublicationClosed
	}
	client.headers = owned
	return nil
}

// PreparePublish creates a caller-owned, bodyless PUBLISH without sending it.
// The caller can set the initial or replacement body on Message. Conditional
// operations obtain their current publication condition at dispatch.
func (client *PublicationClient) PreparePublish(operation PublicationOperation) (*PublicationRequest, error) {
	if client == nil {
		return nil, ErrPublicationClosed
	}
	return client.preparePublish(operation, client.defaultAuto)
}

// PreparePublishWithOptions creates an unsent draft with an explicit
// maintenance policy. A removal always stops the armed renewal.
func (client *PublicationClient) PreparePublishWithOptions(operation PublicationOperation, options PublicationPrepareOptions) (*PublicationRequest, error) {
	return client.preparePublish(operation, options.AutoRefresh)
}

func (client *PublicationClient) preparePublish(operation PublicationOperation, autoRefresh bool) (*PublicationRequest, error) {
	if client == nil {
		return nil, ErrPublicationClosed
	}
	if operation > PublicationRemove {
		return nil, ErrInvalidPublication
	}
	client.mu.Lock()
	if client.endpoint == nil || client.closed {
		client.mu.Unlock()
		return nil, ErrPublicationClosed
	}
	endpoint, request, event := client.endpoint, client.request, client.event
	routes, headers := client.routes, client.headers
	expires, hasExpires := client.expires, client.hasExpires
	if operation == PublicationRemove || !autoRefresh {
		client.maintenance++
		client.stopPublicationRenewalLocked()
	}
	maintenance := client.maintenance
	client.mu.Unlock()
	if operation == PublicationRemove {
		expires, hasExpires = 0, true
	}
	out, err := endpoint.NewRequest(request)
	if err != nil {
		return nil, err
	}
	message := out.Message()
	if err := appendPublicationFields(message, event, expires, hasExpires, routes, headers); err != nil {
		out.Release()
		return nil, err
	}
	if err := message.EnableSIPSRouteWire(); err != nil {
		out.Release()
		return nil, err
	}
	routing, err := message.RequestRoutingWire()
	if err != nil {
		out.Release()
		return nil, err
	}
	_, callID, _ := message.FindHeaderByType(sip.HeaderCallID, 0)
	_, sequence, _ := message.FindHeaderByType(sip.HeaderCSeq, 0)
	cseq, _, _ := sequence.CSeq()
	_, from, _ := message.FindHeaderByType(sip.HeaderFrom, 0)
	_, to, _ := message.FindHeaderByType(sip.HeaderTo, 0)
	return &PublicationRequest{
		client: client, state: new(publicationDraftState), operation: operation, out: out, expires: expires, hasExpires: hasExpires,
		callID: string(callID.Value()), cseq: cseq, from: from.Clone(), to: to.Clone(), routing: routing,
		autoRefresh: autoRefresh, maintenance: maintenance,
	}, nil
}

func appendPublicationFields(message *sip.Message, event sip.Header, expires uint32, hasExpires bool, routes, headers []sip.Header) error {
	if err := message.AppendHeader(event); err != nil {
		return err
	}
	if hasExpires {
		row, _, err := sip.ParseHeaderValue([]byte("Expires"), strconv.AppendUint(nil, uint64(expires), 10))
		if err != nil {
			return err
		}
		if err := message.AppendHeader(row); err != nil {
			return err
		}
	}
	for _, list := range [][]sip.Header{routes, headers} {
		for _, row := range list {
			if err := message.AppendHeader(row); err != nil {
				return err
			}
		}
	}
	return nil
}

// Message borrows the draft while this reference is live. A retained sibling
// may access the message after accepted work completes. It returns nil for a
// nil, submitted or released reference.
func (request *PublicationRequest) Message() *sip.Message {
	if request == nil {
		return nil
	}
	return request.out.Message()
}

// Retain acquires another independently releasable reference to the same
// draft. A nil or released reference returns nil.
func (request *PublicationRequest) Retain() *PublicationRequest {
	if request == nil {
		return nil
	}
	out := request.out.Retain()
	if out == nil {
		return nil
	}
	retained := *request
	retained.out = out
	return &retained
}

// Release drops an owned reference to the draft. Release unsent references
// and any references separately acquired with Retain.
func (request *PublicationRequest) Release() {
	if request != nil {
		request.out.Release()
		request.out = nil
	}
}
