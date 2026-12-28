package endpoint

import (
	"context"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/sip"
)

// RegistrationPort is the endpoint capability for registration scheduler entries,
// guarded send admission and retained transports.
type RegistrationPort struct {
	endpoint *Endpoint
}

// RegistrationPort supplies endpoint services to the internal registration adapter.
func (e *Endpoint) RegistrationPort(_ registrationbridge.Key) RegistrationPort {
	return RegistrationPort{endpoint: e}
}

// Check verifies that the endpoint can still prepare messages.
func (p RegistrationPort) Check() error { return p.endpoint.prepareMessage() }

// Context returns the endpoint-owned shutdown context.
func (p RegistrationPort) Context() context.Context { return p.endpoint.statelessContext }

// TransportBytes returns the endpoint's configured transport byte limit.
func (p RegistrationPort) TransportBytes() int { return p.endpoint.limits.TransportBytes }

// CSeq constructs an explicit or newly allocated endpoint request sequence.
func (p RegistrationPort) CSeq(sequence uint32, explicit bool, method sip.Method) (sip.Header, error) {
	return p.endpoint.requestCSeq(sequence, explicit, method)
}

// BindDraft marks an owned prepared request for guarded registration sends.
func (p RegistrationPort) BindDraft(out *SendContext, registrar *sip.URI, data any) {
	if p.endpoint != nil && out.ownedEditable() {
		out.shared.registration = &registrationbridge.Draft{Registrar: registrar, Data: data}
	}
}

// Draft borrows the registration record from a live editable send.
func (p RegistrationPort) Draft(out *SendContext) any {
	if p.endpoint == nil || !out.ownedEditable() || out.shared.registration == nil {
		return nil
	}
	return out.shared.registration.Data
}

// RegistrationGuards carries one registration owner's admission and message
// checks. The endpoint invokes them through its guarded stateful send path.
type RegistrationGuards struct {
	Admitted func()
	Request  func(*sip.Message) error
	Via      func(*Transport) (PublishedAddress, error)
	Response func(*sip.Message) bool
}

// Start submits a guarded stateful registration request.
func (p RegistrationPort) Start(ctx context.Context, out *SendContext, options StatefulRequestOptions, complete, observe TransactionHandler, guards RegistrationGuards) (*Transaction, error) {
	return p.endpoint.startStatefulRequestGuarded(ctx, out, options, complete, observe, statefulRequestGuards{
		admitted: guards.Admitted, request: guards.Request, via: guards.Via, response: guards.Response,
	})
}

// NewTimer returns a reusable entry on the endpoint scheduler.
func (p RegistrationPort) NewTimer() registrationbridge.Timer {
	return &registrationPortTimer{scheduler: p.endpoint.timers}
}

type registrationPortTimer struct {
	scheduler *scheduler.Scheduler
	entry     scheduler.Entry
}

func (t *registrationPortTimer) Schedule(delay time.Duration, run func()) bool {
	return t.scheduler.Schedule(&t.entry, delay, nil, func(_ *scheduler.Scheduler, _ *scheduler.Entry) { run() })
}

func (t *registrationPortTimer) Cancel() bool {
	return t.scheduler.Cancel(&t.entry)
}

// RegistrationFlow identifies one endpoint transport and its UDP socket
// binding. It is comparable and does not hold a transport reference.
type RegistrationFlow struct {
	state   *transportState
	binding uint64
}

// RegistrationTransportInfo reports metadata captured with a registration pin.
type RegistrationTransportInfo struct {
	ID        uint64
	Info      TransportInfo
	Local     netip.AddrPort
	Published PublishedAddress
}

// Flow checks a registration transport and snapshots its current identity.
func (p RegistrationPort) Flow(transport *Transport) (RegistrationFlow, error) {
	e := p.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkRegistrationTransportLocked(transport); err != nil {
		return RegistrationFlow{}, err
	}
	state := transport.state
	return RegistrationFlow{state: state, binding: state.datagram.Generation()}, nil
}

// CaptureTransport retains the selected transmit flow and reads its metadata
// atomically with the UDP binding.
func (p RegistrationPort) CaptureTransport(transport *Transport) (*Transport, RegistrationFlow, RegistrationTransportInfo, error) {
	e := p.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkRegistrationTransportLocked(transport); err != nil {
		return nil, RegistrationFlow{}, RegistrationTransportInfo{}, err
	}
	state := transport.state
	held := state.retainTransportLocked()
	if held == nil {
		return nil, RegistrationFlow{}, RegistrationTransportInfo{}, ErrTransportClosed
	}
	held.udpBinding = state.datagram.Generation()
	flow := RegistrationFlow{state: state, binding: state.datagram.Generation()}
	info := RegistrationTransportInfo{ID: state.order, Info: state.info, Local: state.local, Published: state.published}
	return held, flow, info, nil
}

// HoldTransport retains a registration selection without switching an
// existing UDP pin to a replacement socket.
func (p RegistrationPort) HoldTransport(transport *Transport, requireLive bool) (*Transport, error) {
	if transport == nil {
		return nil, nil
	}
	e := p.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	if requireLive {
		if err := e.checkRegistrationTransportLocked(transport); err != nil {
			return nil, err
		}
	}
	held, err := e.holdStatelessTransportLocked(transport)
	if err != nil {
		return nil, err
	}
	if held.udpBinding == 0 {
		held.udpBinding = transport.state.datagram.Generation()
	}
	return held, nil
}

// RetainTransport duplicates a refresh plan's existing hold.
func (p RegistrationPort) RetainTransport(transport *Transport) (*Transport, error) {
	return p.endpoint.holdStatelessTransport(transport)
}

func (e *Endpoint) checkRegistrationTransportLocked(transport *Transport) error {
	if transport == nil {
		return ErrUnsuitableTransport
	}
	state := transport.state
	if state == nil || state.endpoint != e || !responseNetworkTransport(state.info.Type) {
		return ErrUnsuitableTransport
	}
	return checkDialogTransportLocked(transport)
}
