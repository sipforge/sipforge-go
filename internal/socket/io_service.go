package socket

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// IOLimits bounds registered sockets, admitted work and charged byte spans.
// Each size must be positive. Logger is the endpoint-local diagnostic facade.
type IOLimits struct {
	Registrations int
	Operations    int
	Bytes         int
	Logger        logging.Logger
}

// ErrIOCapacity indicates that the service cannot admit more resources.
var ErrIOCapacity = errors.New("I/O service capacity exhausted")

// IOMode selects inline execution or automatic asynchronous completion.
type IOMode uint8

const (
	// IOInline executes on the submitting goroutine and returns its result.
	IOInline IOMode = iota
	// IOAsync runs the admitted work asynchronously and invokes its completion.
	IOAsync
)

// IOResult reports local transfer progress even when Err is non-nil.
// A successful accept or connect transfers Conn to the result recipient.
type IOResult struct {
	Count    int
	Datagram Datagram
	Conn     *net.TCPConn
	Err      error
}

// Completion receives one asynchronous result. The Operation is nil for
// keyless connect. The callback may start retirement but must not wait on
// the resulting Done channel.
type Completion func(*Registration, *Operation, IOResult)

// Operation identifies one occurrence across registrations and services.
// Its zero value is idle. Use it by pointer and do not copy it after first use.
type Operation struct {
	active atomic.Pointer[ioOccurrence]
}

// Pending reports whether the operation is admitted, including during
// delivery of its completion.
func (op *Operation) Pending() bool {
	return op != nil && op.active.Load() != nil
}

// Cancel claims cancellation of an unclaimed occurrence. Its buffer remains
// in use until the inline operation or asynchronous completion returns.
func (op *Operation) Cancel() bool {
	if op == nil {
		return false
	}
	occ := op.active.Load()
	if occ == nil {
		return false
	}
	service := occ.reg.service
	service.mu.Lock()
	if occ.claimed || op.active.Load() != occ || occ.cancellationLocked() != nil {
		service.mu.Unlock()
		return false
	}
	occ.cancelReason = context.Canceled
	service.mu.Unlock()

	occ.cancel(context.Canceled)
	return true
}

type ioLane uint8

const (
	ioRead ioLane = iota
	ioWrite
	ioLaneCount
)

type ioOccurrence struct {
	reg         *Registration
	op          *Operation
	lane        ioLane
	preparedUDP bool
	charge      int
	ctx         context.Context
	cancel      context.CancelCauseFunc

	// The service lock protects cancellation and dispatch ownership.
	cancelReason error
	claimed      bool
	callback     bool
}

// IOService owns attached sockets and accounts for all admitted work through
// its completion. It starts no workers while idle. Use NewIOService to create
// a service, and do not copy it.
type IOService struct {
	mu             sync.Mutex
	limits         IOLimits
	concurrent     bool
	registrations  map[socketRegistrationKey]*Registration
	operations     int
	bytes          int
	closing        bool
	closePublished bool
	closeErr       error
	closeComplete  chan struct{}
	done           chan struct{}
}

// Registration owns a socket or pending connection establishment. Its
// identity stays live until all of its admitted operations have finished.
// Use a Registration by pointer and do not copy it. An attached socket must
// remain exclusively owned by its registration through retirement.
type Registration struct {
	service  *IOService
	udp      *net.UDPConn
	tcp      *net.TCPConn
	listener *net.TCPListener
	connect  bool
	promoted atomic.Pointer[net.TCPConn]

	// The service lock protects admission, lane ownership and retirement.
	ready          *sync.Cond
	concurrent     bool
	active         bool
	udpReaders     bool
	udpQuiesce     udpQuiesceState
	lanes          [ioLaneCount]*ioOccurrence
	preparedWrites list.List // Independently charged UDP waiters in admission order.
	operations     int
	callbacks      int
	closing        bool
	socketReleased bool
	closeErr       error
	closeComplete  chan struct{}
	done           chan struct{}
}

type socketRegistrationKey struct {
	udp      *net.UDPConn
	tcp      *net.TCPConn
	listener *net.TCPListener
	keyless  *Registration
}

func (r *Registration) key() socketRegistrationKey {
	if r.connect {
		return socketRegistrationKey{keyless: r}
	}
	return socketRegistrationKey{udp: r.udp, tcp: r.tcp, listener: r.listener}
}

// NewIOService creates a service with the given bounds and default callback
// concurrency policy.
func NewIOService(limits IOLimits, concurrentCallbacks bool) (*IOService, error) {
	if limits.Registrations <= 0 || limits.Operations <= 0 || limits.Bytes <= 0 {
		return nil, errors.New("I/O service requires positive registration, operation and byte limits")
	}
	return &IOService{
		limits:        limits,
		concurrent:    concurrentCallbacks,
		registrations: make(map[socketRegistrationKey]*Registration),
		closeComplete: make(chan struct{}),
		done:          make(chan struct{}),
	}, nil
}

// RegisterUDP attaches a UDP socket. Success transfers exclusive ownership,
// including its deadlines. On failure the caller retains ownership.
func (s *IOService) RegisterUDP(conn *net.UDPConn) (*Registration, error) {
	if conn == nil {
		return nil, errors.New("register UDP requires a socket")
	}
	return s.register(&Registration{udp: conn})
}

// RegisterTCP attaches a connected TCP socket. Success transfers exclusive
// ownership, including its deadlines. On failure the caller retains ownership.
func (s *IOService) RegisterTCP(conn *net.TCPConn) (*Registration, error) {
	if conn == nil {
		return nil, errors.New("register TCP requires a socket")
	}
	return s.register(&Registration{tcp: conn})
}

// RegisterListener attaches a TCP listener. Success transfers exclusive
// ownership, including its deadline. On failure the caller retains ownership.
func (s *IOService) RegisterListener(listener *net.TCPListener) (*Registration, error) {
	if listener == nil {
		return nil, errors.New("register listener requires a socket")
	}
	return s.register(&Registration{listener: listener})
}

// RegisterConnect creates a registration for TCP establishment without
// acquiring a socket.
func (s *IOService) RegisterConnect() (*Registration, error) {
	return s.register(&Registration{connect: true})
}

func (s *IOService) register(reg *Registration) (*Registration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkRegistrationLocked(reg); err != nil {
		return nil, err
	}
	s.publishRegistrationLocked(reg)
	return reg, nil
}

func (s *IOService) checkRegistrationLocked(reg *Registration) error {
	if s.closing {
		return net.ErrClosed
	}
	if len(s.registrations) >= s.limits.Registrations {
		return fmt.Errorf("I/O service registration capacity exhausted: %w", ErrIOCapacity)
	}
	if _, owned := s.registrations[reg.key()]; owned {
		return errors.New("socket already registered with this I/O service")
	}
	return nil
}

func (s *IOService) publishRegistrationLocked(reg *Registration) {
	reg.service = s
	reg.concurrent = s.concurrent
	reg.ready = sync.NewCond(&s.mu)
	reg.closeComplete = make(chan struct{})
	reg.done = make(chan struct{})
	s.registrations[reg.key()] = reg
}

// SetConcurrentCallbacks changes the policy for subsequent dispatch claims.
// Completions already running continue under the previous claim.
func (r *Registration) SetConcurrentCallbacks(allow bool) {
	s := r.service
	s.mu.Lock()
	r.concurrent = allow
	r.ready.Broadcast()
	s.mu.Unlock()
}

func (r *Registration) submit(ctx context.Context, op *Operation, mode IOMode, lane ioLane, charge int, done Completion, run func(context.Context) IOResult) (IOResult, bool, error) {
	if run == nil || (mode != IOInline && (mode != IOAsync || done == nil)) {
		return IOResult{}, false, errors.New("invalid I/O operation arguments")
	}
	occ, err := r.reserve(ctx, op, lane, charge)
	if err != nil {
		return IOResult{}, false, err
	}
	if mode == IOInline {
		return occ.execute(run, nil), false, nil
	}
	go occ.execute(run, done)
	return IOResult{}, true, nil
}

func (r *Registration) reserve(ctx context.Context, op *Operation, lane ioLane, charge int) (*ioOccurrence, error) {
	occ, err := r.prepareOccurrence(ctx, op, lane, charge)
	if err != nil {
		return nil, err
	}
	if err := r.admit(occ, false); err != nil {
		occ.cancel(nil)
		return nil, err
	}
	return occ, nil
}

func (r *Registration) prepareOccurrence(ctx context.Context, op *Operation, lane ioLane, charge int) (*ioOccurrence, error) {
	if r == nil || r.service == nil || ctx == nil || lane >= ioLaneCount || charge < 0 ||
		(op == nil && (!r.connect || lane != ioRead)) {
		return nil, errors.New("invalid I/O operation arguments")
	}
	// A caller-provided context may use its own cancellation implementation.
	// Derive and stop the child outside registration and service locks.
	ctx, cancel := context.WithCancelCause(ctx)
	return &ioOccurrence{reg: r, op: op, lane: lane, charge: charge, ctx: ctx, cancel: cancel}, nil
}

func (r *Registration) admit(occ *ioOccurrence, active bool) error {
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := r.checkAdmissionLocked(occ, active); err != nil {
		return err
	}
	if err := r.chargeOccurrenceLocked(occ); err != nil {
		return err
	}
	r.lanes[occ.lane] = occ
	return nil
}

func (r *Registration) checkAdmissionLocked(occ *ioOccurrence, active bool) error {
	s := r.service
	if s.closing || r.closing || r.udpQuiesce != udpRunning {
		return net.ErrClosed
	}
	if r.active != active {
		return errors.New("I/O registration is reserved for its current owner")
	}
	if r.udpReaders && occ.lane == ioRead {
		return errors.New("UDP registration already owns its readers")
	}
	if s.operations >= s.limits.Operations || occ.charge > s.limits.Bytes-s.bytes {
		return fmt.Errorf("I/O service operation capacity exhausted: %w", ErrIOCapacity)
	}
	// Only independent prepared writes may wait behind one another. Generic
	// operations can keep their lane while waiting for a serialized callback.
	if occupied := r.lanes[occ.lane]; occupied != nil && (!occ.preparedUDP || !occupied.preparedUDP) {
		return fmt.Errorf("I/O direction is already occupied: %w", ErrIOCapacity)
	}
	return nil
}

func (r *Registration) chargeOccurrenceLocked(occ *ioOccurrence) error {
	s := r.service
	if occ.op != nil && !occ.op.active.CompareAndSwap(nil, occ) {
		return errors.New("I/O operation is already pending")
	}
	r.operations++
	s.operations++
	s.bytes += occ.charge
	return nil
}

func (occ *ioOccurrence) execute(run func(context.Context) IOResult, done Completion) IOResult {
	return occ.executeOperation(run, done, done != nil, false)
}

// executeInline holds the operation through internal settlement without
// entering the callback gate. It can run from a callback of its registration.
func (occ *ioOccurrence) executeInline(run func(context.Context) IOResult, settle func(IOResult)) {
	occ.executeOperation(run, func(_ *Registration, _ *Operation, result IOResult) {
		settle(result)
	}, false, false)
}

// executeChain lets a long-lived chain deliver cancellation when its context
// ends between successful start and the first syscall.
func (occ *ioOccurrence) executeChain(run func(context.Context) IOResult) IOResult {
	return occ.executeOperation(run, nil, false, true)
}

func (occ *ioOccurrence) executeOperation(run func(context.Context) IOResult, done Completion, callback, chain bool) IOResult {
	defer occ.release()
	defer occ.cancel(nil)
	var result IOResult
	if chain || occ.ctx.Err() == nil {
		result = run(occ.ctx)
	}
	if cause := occ.claim(callback); cause != nil {
		result.Err = cause
	}
	if result.Err != nil && result.Conn != nil {
		_ = result.Conn.Close()
		result.Conn = nil
	}
	if done != nil {
		done(occ.reg, occ.op, result)
	}
	return result
}

func (r *Registration) claimActive() (bool, error) {
	if r == nil || r.service == nil {
		return false, errors.New("active socket requires a registration")
	}
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || r.closing {
		return false, net.ErrClosed
	}
	if r.active || r.udpReaders || r.operations != 0 {
		return false, errors.New("active socket requires an idle and unattached registration")
	}
	r.active = true
	concurrent := r.concurrent
	// The active gate now applies the policy to both chain and send callbacks.
	r.concurrent = true
	return concurrent, nil
}

func (r *Registration) retiring() bool {
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing || r.closing || r.udpQuiesce != udpRunning
}

func (r *Registration) tcpConnection() *net.TCPConn {
	if r.tcp != nil {
		return r.tcp
	}
	return r.promoted.Load()
}

func (r *Registration) promoteTCP(conn *net.TCPConn) error {
	if conn == nil || !r.connect {
		return errors.New("active TCP promotion requires a connector and connection")
	}
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || r.closing {
		return net.ErrClosed
	}
	if !r.promoted.CompareAndSwap(nil, conn) {
		return errors.New("active TCP connector already owns a connection")
	}
	return nil
}

func (occ *ioOccurrence) claim(callback bool) error {
	r := occ.reg
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	for callback && !r.concurrent && r.callbacks > 0 {
		r.ready.Wait()
	}
	cause := occ.cancellationLocked()
	occ.claimed = true
	r.releaseLaneLocked(occ.lane)
	if callback {
		occ.callback = true
		r.callbacks++
	}
	return cause
}

func (occ *ioOccurrence) cancellationLocked() error {
	if occ.cancelReason != nil {
		return occ.cancelReason
	}
	if cause := context.Cause(occ.ctx); cause != nil {
		return cause
	}
	if occ.reg.closing || occ.reg.service.closing {
		return net.ErrClosed
	}
	return nil
}

func (occ *ioOccurrence) release() {
	r := occ.reg
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if occ.callback {
		r.callbacks--
		r.ready.Broadcast()
	}
	if r.lanes[occ.lane] == occ {
		r.releaseLaneLocked(occ.lane)
	}
	r.operations--
	s.operations--
	s.bytes -= occ.charge
	if occ.op != nil {
		occ.op.active.Store(nil)
	}
	r.finishRetirementLocked()
}

// Done closes after admitted work has retired and this registration has closed
// or detached its socket. Wait for it outside any completion of this registration.
func (r *Registration) Done() <-chan struct{} {
	return r.done
}

// Close stops admission, cancels unclaimed work and closes the socket. It
// may be called from a completion. Use Done to wait for admitted work.
func (r *Registration) Close() error {
	cancels, err := r.closeSocketForRetirement()
	for _, pending := range cancels {
		pending.wake()
	}
	return err
}

type ioCancellation struct {
	cancel context.CancelCauseFunc
	cause  error
}

func (pending ioCancellation) wake() {
	if pending.cancel != nil {
		pending.cancel(pending.cause)
	}
}

func (r *Registration) closeSocketForRetirement() ([ioLaneCount]ioCancellation, error) {
	s := r.service
	var cancels [ioLaneCount]ioCancellation
	s.mu.Lock()
	if r.closing {
		s.mu.Unlock()
		<-r.closeComplete
		return cancels, r.closeErr
	}
	r.closing = true
	r.stopPreparedWritesLocked()
	for lane, occ := range r.lanes {
		if occ != nil {
			occ.cancelReason = occ.cancellationLocked()
			cancels[lane] = ioCancellation{cancel: occ.cancel, cause: occ.cancelReason}
		}
	}
	s.mu.Unlock()

	err := r.closeOwnedSocket()
	s.mu.Lock()
	r.closeErr = err
	r.socketReleased = true
	close(r.closeComplete)
	r.finishRetirementLocked()
	s.mu.Unlock()
	return cancels, err
}

func (r *Registration) closeOwnedSocket() error {
	if r.udp != nil {
		return r.udp.Close()
	}
	if conn := r.tcpConnection(); conn != nil {
		return conn.Close()
	}
	if r.listener != nil {
		return r.listener.Close()
	}
	return nil
}

func (r *Registration) finishRetirementLocked() {
	if r.operations != 0 {
		return
	}
	if r.udpQuiesce == udpQuiescing {
		r.ready.Broadcast()
	}
	if r.socketReleased {
		s := r.service
		delete(s.registrations, r.key())
		close(r.done)
		s.finishRetirementLocked()
	}
}

// Done closes after service closure and retirement of its registrations.
// Wait for it outside any completion of the service.
func (s *IOService) Done() <-chan struct{} {
	return s.done
}

// Close stops admission and closes all owned sockets. It may be called from
// a completion. Use Done to wait for admitted work.
func (s *IOService) Close() error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		<-s.closeComplete
		return s.closeErr
	}
	s.closing = true
	registrations := make([]*Registration, 0, len(s.registrations))
	for _, r := range s.registrations {
		r.stopPreparedWritesLocked()
		registrations = append(registrations, r)
	}
	s.mu.Unlock()

	var failures []error
	var cancels []ioCancellation
	for _, r := range registrations {
		pending, err := r.closeSocketForRetirement()
		if err != nil {
			failures = append(failures, err)
		}
		for _, cancellation := range pending {
			if cancellation.cancel != nil {
				cancels = append(cancels, cancellation)
			}
		}
	}
	err := errors.Join(failures...)
	s.mu.Lock()
	s.closeErr = err
	s.closePublished = true
	close(s.closeComplete)
	s.finishRetirementLocked()
	s.mu.Unlock()

	// Publish both levels' socket close results before invoking external
	// context machinery, which can reenter retirement.
	for _, cancellation := range cancels {
		cancellation.wake()
	}
	return err
}

func (s *IOService) finishRetirementLocked() {
	if s.closePublished && len(s.registrations) == 0 {
		close(s.done)
	}
}
