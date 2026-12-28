package event

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidPublication identifies an invalid configuration or request.
	ErrInvalidPublication = errors.New("invalid SIP publication")
	// ErrInvalidPublicationURI identifies a malformed publication address.
	ErrInvalidPublicationURI = errors.New("invalid SIP publication URI")
	// ErrPublicationClosed identifies a closed publication client.
	ErrPublicationClosed = errors.New("SIP publication client closed")
	// ErrPublicationBusy identifies an outstanding publication request.
	ErrPublicationBusy = errors.New("SIP publication request already in progress")
	// ErrPublicationCondition indicates a conditional operation without a live tag.
	ErrPublicationCondition = errors.New("no usable SIP publication condition")
	// ErrPublicationQueueFull identifies an exhausted waiting queue.
	ErrPublicationQueueFull = errors.New("SIP publication queue full")
)

// PublicationInfo reports the current usable lease and configured request
// preference. EntityTag is an independent copy. An expired lease is omitted.
type PublicationInfo struct {
	EntityTag  []byte
	Grant      uint32
	HasGrant   bool
	Deadline   time.Time
	Expires    uint32
	HasExpires bool
	Busy       bool
}

// PublicationResult reports one accepted operation. A local failure has Err
// set. A received final preserves its status and owns a read-only Response.
// An incomplete 2xx may carry a received response without a usable lease.
// Token is the opaque value supplied for the operation or at construction.
// Automatic identifies an operation initiated by the local renewal timer.
// RenewalInterval counts seconds. Check HasRenewalInterval to distinguish
// an explicit zero interval from an unspecified interval.
type PublicationResult struct {
	Operation          PublicationOperation
	Token              any
	StatusCode         int
	Reason             string
	Response           sipforge.MessageView
	Err                error
	EntityTag          []byte
	Grant              uint32
	HasGrant           bool
	Deadline           time.Time
	Automatic          bool
	RenewalInterval    uint32
	HasRenewalInterval bool
}

// PublicationSendOptions configures the native transport and transaction.
// Without Transport the endpoint selects a next hop from the request route.
type PublicationSendOptions struct {
	Transport          *sipforge.Transport
	TLSClientPolicy    *sipforge.TLSClientPolicy
	MaxRetransmissions int
	DisableRPort       bool
	EnableHiddenRoutes bool
	// Token overrides the client-level completion token when non-nil.
	Token any
}

// PublicationAdmission describes the status of an accepted submission.
type PublicationAdmission uint8

const (
	PublicationStarted PublicationAdmission = iota + 1 // The operation has the active send slot.
	PublicationQueued                                  // The operation is waiting behind earlier work.
)

// PublicationClient owns one independent publication. Its methods may be
// called concurrently. Use one client per publication, and serialize sends
// across clients targeting the same resource. Close emits no SIP request.
type PublicationClient struct {
	mu              sync.Mutex
	endpoint        *sipforge.Endpoint
	request         sipforge.RequestSpec
	event           sip.Header
	routes, headers []sip.Header
	expires         uint32
	hasExpires      bool
	token           any
	onComplete      func(*PublicationClient, PublicationResult)
	via             *sipforge.ViaSentByOverride
	closed          bool
	digest          *auth.DigestClient
	initialDigest   bool
	defaultAuto     bool
	queueCapacity   int

	lease       publicationLease
	pending     *publicationAttempt
	queue       []publicationWork
	draining    bool
	notifying   bool
	maintenance uint64
	renewal     *publicationRenewal
}

type publicationLease struct {
	tag         []byte
	interval    uint32
	deadline    time.Time
	autoRefresh bool
}

type publicationAttempt struct {
	operation   PublicationOperation
	expires     uint32
	hasExpires  bool
	automatic   bool
	autoRefresh bool
	maintenance uint64
	ctx         context.Context
	cancel      context.CancelFunc
	options     PublicationSendOptions
	written     bool // Any native attempt was written or proven by its response.
}

type publicationWork struct {
	attempt *publicationAttempt
	draft   *PublicationRequest
}

func (attempt *publicationAttempt) release() {
	attempt.cancel()
	attempt.options.Transport.Release()
}

func (p *PublicationClient) expireLeaseLocked(now time.Time) {
	if len(p.lease.tag) != 0 && !now.Before(p.lease.deadline) {
		p.lease = publicationLease{}
	}
}

// Info returns independent lease and preference values.
func (p *PublicationClient) Info() PublicationInfo {
	if p == nil {
		return PublicationInfo{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expireLeaseLocked(time.Now())
	return PublicationInfo{EntityTag: append([]byte(nil), p.lease.tag...), Grant: p.lease.interval, HasGrant: len(p.lease.tag) != 0,
		Deadline: p.lease.deadline, Expires: p.expires, HasExpires: p.hasExpires,
		Busy: !p.closed && (p.pending != nil || len(p.queue) != 0 || p.notifying)}
}

// SetViaSentBy copies a Via sent-by override for one native transport.
// A nil transport and zero address clear the override.
func (p *PublicationClient) SetViaSentBy(transport *sipforge.Transport, address sipforge.PublishedAddress) error {
	if p == nil {
		return ErrPublicationClosed
	}
	var bound *sipforge.ViaSentByOverride
	if transport != nil {
		var err error
		bound, err = p.endpoint.BindViaSentByOverride(sipforge.ViaSentByOverride{Transport: transport, Address: address})
		if err != nil {
			return err
		}
	} else if address != (sipforge.PublishedAddress{}) {
		return sipforge.ErrUnsuitableTransport
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPublicationClosed
	}
	p.via = bound
	return nil
}

// Close cancels pending local work and renewal and discards queued requests.
// In-flight protocol cleanup remains with the endpoint. An already admitted
// callback may finish after Close. Close is idempotent and emits no SIP request.
func (p *PublicationClient) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	pending := p.pending
	queued := p.queue
	p.queue = nil
	p.via, p.pending = nil, nil
	p.lease = publicationLease{}
	p.stopPublicationRenewalLocked()
	p.mu.Unlock()
	if pending != nil {
		pending.cancel()
	}
	for _, work := range queued {
		work.draft.Release()
		work.attempt.release()
	}
}
