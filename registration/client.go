// Package registration implements client-side SIP registration on a SipForge endpoint.
package registration

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/sip"
)

var (
	// ErrInvalidURI indicates an invalid registrar or binding identity.
	ErrInvalidURI = errors.New("invalid SIP registration URI")
	// ErrInvalidRequest indicates an invalid or foreign prepared REGISTER.
	ErrInvalidRequest = registrationbridge.ErrInvalidRequest
	// ErrBusy indicates that a registration operation or reservation is active.
	ErrBusy = errors.New("SIP registration client is busy")
	// ErrDestroyed indicates that the client has been destroyed.
	ErrDestroyed = errors.New("SIP registration client is destroyed")
	// ErrSuperseded indicates that a newer reservation or send replaced the result.
	ErrSuperseded = errors.New("SIP registration result has been superseded")
)

// Expiry describes a counted interval. Present distinguishes an
// explicit zero from an unspecified registrar-selected interval.
type Expiry struct {
	Seconds uint32
	Present bool
}

// Options defines the registrar, identities and initial
// bindings. Use one representation for each registrar, From and To value.
// The client owns the configured fields. A supplied auth client remains
// available for credential updates, including while a challenge is deferred.
type Options struct {
	Registrar     *sip.URI
	RegistrarText []byte
	From, To      sip.Header
	FromText      []byte
	ToText        []byte
	Contacts      []sip.Header
	Expires       Expiry
	Digest        *auth.DigestClient
	// ContactMarker enables the x-uid parameter for SIP and SIPS Contacts.
	ContactMarker bool
}

// Mode selects an update or a removal form. The zero value uses
// the configured active bindings and pending removals.
type Mode uint8

const (
	Update        Mode = iota // Query when no bindings are configured.
	Unregister                // Remove the configured active bindings.
	UnregisterAll             // Remove every binding for the address of record.
)

// Info reports local operation state and the latest eligible CSeq.
type Info struct {
	Busy, Destroyed, HasLatest bool
	LatestCSeq                 uint32
	Granted                    Expiry
	AutoRefresh                bool
	RefreshScheduled           bool
	RefreshIn                  time.Duration
}

// BindingResult is a matched outgoing and returned Contact.
// Both headers are owned snapshots. Expires is the interval for that binding.
type BindingResult struct {
	Request, Response sip.Header
	Expires           Expiry
}

// Result describes one REGISTER result. Response borrows a live
// receive message only for its callback. Contacts are independently owned.
// Expires reports the response interval when present. Bindings reports the
// matched Contacts and Granted summarizes the positive matches or confirmed
// explicit removal. ViaReceived and ViaRPort independently report the IP and
// numbered port from the matched response's top Via. They can outlive the
// callback. An absent or invalid observation leaves its field zero.
type Result struct {
	Code        int
	Reason      string
	Err         error
	CSeq        uint32
	Response    sipforge.MessageView
	ViaReceived netip.Addr
	ViaRPort    uint16
	Contacts    []sip.Header
	Expires     Expiry
	Bindings    []BindingResult
	Granted     Expiry
	Unregister  bool
}

// TransportSnapshot is informational metadata for an acknowledged
// REGISTER attempt. ID identifies the registered transport on its endpoint.
type TransportSnapshot struct {
	ID        uint64
	Info      sipforge.TransportInfo
	Local     netip.AddrPort
	Published sipforge.PublishedAddress
}

// Submission reports a terminal result already available on
// return from an accepted submission. An asynchronous operation leaves
// Inline false and reports its result through the completion callback.
type Submission struct {
	Inline bool
	Code   int
	Reason string
	Err    error
}

// ChallengeHandler can accept a Digest challenge for later
// action. Retain the request and clone the response for subsequent use.
// Wait for Challenge.Ready outside the handler before using the
// continuation.
type ChallengeHandler func(*Client, *Challenge, *sipforge.SendContext, sipforge.MessageView) bool

// SendOptions selects delivery preferences and callbacks for one
// operation. A zero MaxRetries allows eight follow-up attempts. A positive
// value supplies a different bound. Callbacks can retain application context
// in their closures. Keep explicitly selected transports live through Send.
// An accepted operation retains the selection through its retries.
type SendOptions struct {
	sipforge.StatelessOptions
	MaxRetransmissions int
	MaxRetries         int
	// AutoRefresh schedules renewal on successful confirmation of a binding.
	// The Send context controls the scheduled renewal and its follow-ups.
	AutoRefresh bool
	// RefreshLead is the desired time before expiry. Zero means five seconds.
	RefreshLead   time.Duration
	OnTransaction func(*Client, Result)
	OnComplete    func(*Client, Result)
	OnChallenge   ChallengeHandler
}

// Client owns one address of record's local REGISTER state.
// Use it by pointer. Its methods serialize local configuration and admission.
// A result callback can inspect the client and a terminal callback can send a
// new operation. Call Destroy to release the client's timers and transport
// holds. Destruction is local and sends no deregistration.
type Client struct {
	endpoint *sipforge.Endpoint
	port     sipforge.RegistrationPort
	mu       sync.Mutex
	config   registrationConfiguration
	callID   string
	digest   *auth.DigestClient

	nextCSeq, latestCSeq uint32
	hasLatest, destroyed bool
	revision             uint64
	reservation          *registrationDraft
	active               *registrationOperation

	granted     Expiry
	autoRefresh bool
	refresh     *registrationRefresh

	boundUDP              *sipforge.Transport
	viaFlow               sipforge.RegistrationFlow
	viaSentBy             sipforge.PublishedAddress
	lastTransport         *sipforge.Transport
	lastTransportSnapshot TransportSnapshot
}

type registrationConfiguration struct {
	registrar *sip.URI
	from, to  sip.Header
	contacts  []sip.Header
	expires   Expiry
	routes    []sip.Header
	extra     []sip.Header
	removals  []registrationRemoval
	marker    bool
}

type registrationRemoval struct {
	header     sip.Header
	generation uint64
}

type registrationDraft struct {
	client    *Client
	registrar *sip.URI
	mode      Mode
	removals  []registrationRemoval
	marker    bool
}

type registrationOperation struct {
	client            *Client
	draft             *registrationDraft
	options           SendOptions
	digest            *auth.DigestClient
	ctx               context.Context
	cancel            context.CancelCauseFunc
	stopEndpoint      func() bool
	ownerCtx          context.Context
	refreshCtx        context.Context
	cancelRefresh     context.CancelCauseFunc
	explicitTransport bool

	attempt       *registrationAttempt
	retries       int
	minimumExpiry uint32
	deferred      bool
	finished      bool
	suppress      bool
	inline        Submission
}

type registrationAttempt struct {
	request           *sipforge.SendContext
	cseq              uint32
	removals          []uint64
	bindings          []registrationSentBinding
	requestedExpiry   Expiry
	receivedAt        time.Time
	transport         *sipforge.Transport
	transportSnapshot TransportSnapshot
}

func (a *registrationAttempt) release() {
	if a != nil {
		a.request.Release()
		a.transport.Release()
	}
}

func endpointError(op, module string, cause error) error {
	if cause == nil {
		return nil
	}
	return &sipforge.EndpointError{Op: op, Module: module, Err: cause}
}
