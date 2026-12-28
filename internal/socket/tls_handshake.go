package socket

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"reflect"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// TLSHandshakes establishes authenticated streams owned by an I/O service.
// The service owns shutdown of listeners and streams. Attempt identities
// are scoped to this manager.
type TLSHandshakes struct {
	service      *IOService
	verification tlsVerificationGate
	nextAttempt  atomic.Uint64
}

// NewTLSHandshakes configures establishment on service and bounds the
// number of running application verifiers.
func NewTLSHandshakes(service *IOService, verificationLimit int) (*TLSHandshakes, error) {
	if service == nil || verificationLimit <= 0 {
		return nil, errors.New("TLS establishment requires an I/O service and positive verification limit")
	}
	return &TLSHandshakes{service: service, verification: make(tlsVerificationGate, verificationLimit)}, nil
}

// TLSResult reports one local establishment outcome. A successful result
// transfers a stream. A failed result transfers no stream. CapacityExceeded
// identifies exhaustion of local verifier or TCP adoption capacity.
type TLSResult struct {
	Stream           *TLSStream
	Err              error
	CapacityExceeded bool
}

// TLSCompletion receives an admitted asynchronous establishment result.
type TLSCompletion func(*TLSAttempt, TLSResult)

// TLSAttempt identifies one local establishment operation. Use it by pointer
// and do not copy it. Info is available during and after the operation.
type TLSAttempt struct {
	op   Operation
	info atomic.Pointer[TLSInfo]

	// Accessed only by the worker negotiating and settling this attempt.
	verificationCapacityExceeded bool
}

// Cancel claims cancellation before the result is claimed for delivery.
func (a *TLSAttempt) Cancel() bool {
	return a != nil && a.op.Cancel()
}

// Info returns an independent snapshot of the attempt.
func (a *TLSAttempt) Info() TLSInfo {
	if a != nil {
		if info := a.info.Load(); info != nil {
			return info.clone()
		}
	}
	return TLSInfo{}
}

func (a *TLSAttempt) publish(info TLSInfo) {
	snapshot := info.clone()
	a.info.Store(&snapshot)
}

// TLSListener owns an attached TCP listener configured for TLS accepts.
type TLSListener struct {
	manager *TLSHandshakes
	reg     *Registration
	policy  *TLSServerPolicy
	local   netip.AddrPort
}

// Addr reports the actual bound TCP endpoint, including an ephemeral port.
func (l *TLSListener) Addr() netip.AddrPort { return l.local }

// Close retires the listener and cancels pending establishment on it.
// Established child streams have separate registrations.
func (l *TLSListener) Close() error { return l.reg.Close() }

// Done closes after the listener and its admitted operations retire.
// Wait for it outside its completion callback.
func (l *TLSListener) Done() <-chan struct{} { return l.reg.Done() }

// TLSStream owns an established local TLS connection. Its TCP registration
// is independent of the listener that accepted it.
type TLSStream struct {
	active *Active
	conn   *tls.Conn
	info   TLSInfo
}

// Info returns an independent snapshot of the established stream.
func (s *TLSStream) Info() TLSInfo { return s.info.clone() }

// Listen binds and registers a TCP listener. Its policy is used for each
// subsequent TLS accept.
func (h *TLSHandshakes) Listen(policy *TLSServerPolicy, network string, local netip.AddrPort) (*TLSListener, error) {
	if h == nil || h.service == nil || !policy.valid() {
		return nil, errors.New("TLS listen requires a handshake manager and server policy")
	}
	listener, err := ListenTCP(true, network, local)
	if err != nil {
		return nil, err
	}
	bound := listener.Addr().(*net.TCPAddr).AddrPort()
	reg, err := h.service.RegisterListener(listener)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	applyTLSCallbackPolicy(reg, policy.tlsPolicyOptions)
	return &TLSListener{manager: h, reg: reg, policy: policy, local: bound}, nil
}

// Dial admits one outgoing establishment. A nil final error means the
// attempt was accepted. Inline mode returns its outcome directly and
// asynchronous mode delivers exactly one completion.
func (h *TLSHandshakes) Dial(ctx context.Context, policy *TLSClientPolicy, network string, remote, local netip.AddrPort, mode IOMode, done TLSCompletion) (*TLSAttempt, TLSResult, bool, error) {
	if h == nil || h.service == nil || !policy.valid() {
		return nil, TLSResult{}, false, errors.New("TLS dial requires a handshake manager and client policy")
	}
	if err := validateTLSAttempt(ctx, mode, done); err != nil {
		return nil, TLSResult{}, false, err
	}
	if err := validateTCPEndpoint(network, remote); err != nil {
		return nil, TLSResult{}, false, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	if local.IsValid() {
		if err := validateTCPEndpoint(network, local); err != nil {
			return nil, TLSResult{}, false, &net.OpError{Op: "dial", Net: network, Err: err}
		}
	}
	reg, err := h.service.RegisterConnect()
	if err != nil {
		return nil, TLSResult{}, false, err
	}
	active, err := Activate(reg, tlsActiveOptions(policy.tlsPolicyOptions))
	if err != nil {
		return nil, TLSResult{}, false, errors.Join(err, reg.Close())
	}
	plan := tlsHandshakePlan{
		info:                   policy.newInfo(local, remote),
		options:                policy.tlsPolicyOptions,
		config:                 policy.config,
		verifyIdentity:         policy.verifyIdentity,
		verify:                 policy.verify,
		verifyBeforeCredential: policy.hasClientCertificate(),
		connect: func(ctx context.Context) IOResult {
			raw, err := DialTCP(ctx, true, network, remote, local)
			return IOResult{Conn: raw, Err: err}
		},
	}
	attempt, result, pending, err := h.start(ctx, reg, active, plan, mode, done)
	if err != nil {
		return nil, TLSResult{}, false, errors.Join(err, reg.Close())
	}
	return attempt, result, pending, nil
}

// Accept admits one incoming establishment. The listener remains available
// for later attempts, including after a locally failed negotiation.
func (l *TLSListener) Accept(ctx context.Context, mode IOMode, done TLSCompletion) (*TLSAttempt, TLSResult, bool, error) {
	if l == nil || l.reg == nil {
		return nil, TLSResult{}, false, errors.New("TLS accept requires a listener")
	}
	if err := validateTLSAttempt(ctx, mode, done); err != nil {
		return nil, TLSResult{}, false, err
	}
	plan := tlsHandshakePlan{
		info:    l.policy.newInfo(l.local, netip.AddrPort{}),
		options: l.policy.tlsPolicyOptions,
		config:  l.policy.config,
		verify:  l.policy.verify,
		connect: func(ctx context.Context) IOResult {
			listener := l.reg.listener
			return l.reg.withIODeadline(ctx, listener.SetDeadline, func() IOResult {
				raw, err := listener.AcceptTCP()
				return IOResult{Conn: raw, Err: err}
			})
		},
	}
	return l.manager.start(ctx, l.reg, nil, plan, mode, done)
}

func validateTLSAttempt(ctx context.Context, mode IOMode, done TLSCompletion) error {
	if ctx == nil || (mode != IOInline && (mode != IOAsync || done == nil)) {
		return errors.New("TLS establishment requires a context and a completion for asynchronous mode")
	}
	return nil
}

func applyTLSCallbackPolicy(reg *Registration, options tlsPolicyOptions) {
	switch {
	case !options.partialWrites || options.callbackPolicy == SerialActiveCallbacks:
		reg.SetConcurrentCallbacks(false)
	case options.callbackPolicy == ConcurrentActiveCallbacks:
		reg.SetConcurrentCallbacks(true)
	}
}

func tlsActiveOptions(options tlsPolicyOptions) ActiveOptions {
	return ActiveOptions{PartialWrites: options.partialWrites, CallbackPolicy: options.callbackPolicy}
}

type tlsHandshakePlan struct {
	info                   TLSInfo
	options                tlsPolicyOptions
	config                 func(*TLSInfo) *tls.Config
	verifyIdentity         func(*TLSInfo, tls.ConnectionState) error
	verify                 TLSVerifyFunc
	verifyBeforeCredential bool
	connect                func(context.Context) IOResult
}

func (h *TLSHandshakes) start(ctx context.Context, reg *Registration, active *Active, plan tlsHandshakePlan, mode IOMode, done TLSCompletion) (*TLSAttempt, TLSResult, bool, error) {
	info := plan.info
	info.AttemptID = h.nextAttempt.Add(1)
	attempt := new(TLSAttempt)
	attempt.publish(info)
	var occ *ioOccurrence
	var err error
	if active != nil {
		occ, err = active.reserveOperation(ctx, &attempt.op, ioRead, 0, false)
	} else {
		occ, err = reg.reserve(ctx, &attempt.op, ioRead, 0)
	}
	if err != nil {
		return nil, TLSResult{}, false, err
	}
	var secured *tls.Conn
	var negotiationErr error
	run := func(ctx context.Context) IOResult {
		raw := plan.connect(ctx)
		if raw.Err != nil {
			return raw
		}
		secured, negotiationErr = h.negotiate(ctx, raw.Conn, attempt, plan, &info)
		if negotiationErr != nil {
			return IOResult{Err: negotiationErr}
		}
		return raw
	}
	settle := func(result IOResult) TLSResult {
		result.Err = tlsOutcomeError(result.Err, negotiationErr)
		outcome := h.adopt(active, secured, result, plan.options, &info)
		outcome.CapacityExceeded = outcome.CapacityExceeded || attempt.verificationCapacityExceeded
		attempt.publish(info)
		return outcome
	}
	retireFailedDial := func() {
		if reg.connect && reg.tcpConnection() == nil {
			_ = reg.Close()
		}
	}
	if mode == IOInline {
		defer retireFailedDial()
		var outcome TLSResult
		// Keep the admitted occurrence through the local adoption decision,
		// without invoking any application completion.
		occ.executeInline(run, func(result IOResult) { outcome = settle(result) })
		h.LogOutcome(info, outcome)
		return attempt, outcome, false, nil
	}
	go func() {
		defer retireFailedDial()
		occ.execute(run, func(_ *Registration, _ *Operation, result IOResult) {
			outcome := settle(result)
			if active != nil {
				active.dispatch(true, func(bool) { done(attempt, outcome) })
			} else {
				done(attempt, outcome)
			}
		})
	}()
	return attempt, TLSResult{}, true, nil
}

// LogOutcome records a completed handshake. The owner of an asynchronous
// result calls it once after releasing connection admission gates, while its
// existing work reservation still bounds the observation.
func (h *TLSHandshakes) LogOutcome(info TLSInfo, result TLSResult) {
	logger := h.service.limits.Logger
	if info.Verification != 0 {
		if logger.Enabled(logging.Warn) {
			logger.LogUntraced(logging.Warn, "tls", "handshake", "TLS verification failed",
				logging.ErrorCategory("error", "tls_verification"), logging.Uint64("verification_flags", uint64(info.Verification)),
				logging.Bool("established", info.Established))
		}
		return
	}
	if result.Err != nil {
		if !logger.Enabled(logging.Warn) {
			return
		}
		cause := result.Err
		if network, ok := cause.(*net.OpError); ok && network != nil { //nolint:errorlint // Inspect only the direct network wrapper.
			cause = network.Err
		}
		category := "tls_handshake"
		//nolint:errorlint // A caller-provided error remains opaque to diagnostics.
		switch cause {
		case context.Canceled, net.ErrClosed:
			return
		case context.DeadlineExceeded:
			category = "timeout"
		}
		if result.CapacityExceeded {
			category = "capacity"
		}
		logger.LogUntraced(logging.Warn, "tls", "handshake", "TLS handshake failed", logging.ErrorCategory("error", category))
		return
	}
	if logger.Enabled(logging.Debug) {
		logger.LogUntraced(logging.Debug, "tls", "handshake", "TLS handshake completed",
			logging.Uint64("version", uint64(info.Version)), logging.Uint64("cipher_suite", uint64(info.CipherSuite)))
	}
}

func (h *TLSHandshakes) negotiate(ctx context.Context, raw *net.TCPConn, attempt *TLSAttempt, plan tlsHandshakePlan, info *TLSInfo) (*tls.Conn, error) {
	completed := false
	defer func() {
		if !completed {
			_ = raw.Close()
		}
	}()
	// TCP connection establishment or accept uses the operation context;
	// the negotiation deadline starts once a connected socket is available.
	ctx, cancel := context.WithTimeout(ctx, plan.options.timeout)
	defer cancel()
	info.Local = raw.LocalAddr().(*net.TCPAddr).AddrPort()
	info.Peer = raw.RemoteAddr().(*net.TCPAddr).AddrPort()
	attempt.publish(*info)
	config := plan.config(info)
	verifyBeforeCredential := plan.verifyBeforeCredential && plan.verify != nil
	var verifiedBeforeCredential bool
	var pendingVerification func() error
	var earlyVerifyErr error
	if verifyBeforeCredential {
		pendingVerification = func() error {
			return h.verify(ctx, attempt, plan.verify, info)
		}
		authenticate := config.VerifyConnection
		config.VerifyConnection = func(state tls.ConnectionState) error {
			if err := authenticate(state); err != nil {
				return err
			}
			if pendingVerification != nil {
				verifiedBeforeCredential = true
				info.recordConnectionState(state)
				earlyVerifyErr = pendingVerification()
				pendingVerification = nil
			}
			return earlyVerifyErr
		}
	}
	transport := &tlsTransportConn{TCPConn: raw}
	var conn *tls.Conn
	if info.Role == TLSRoleClient {
		conn = tls.Client(transport, config)
	} else {
		conn = tls.Server(transport, config)
	}
	err := conn.HandshakeContext(ctx)
	// crypto/tls retains Config for the stream's lifetime. Drop the
	// establishment context even when verification was never reached.
	pendingVerification = nil
	state := conn.ConnectionState()
	info.recordConnectionState(state)
	if err != nil {
		if earlyVerifyErr != nil {
			// The gate already recorded any application verdict. Its other
			// outcomes are operation errors, including caller cancellation.
			return nil, tlsOutcomeError(err, earlyVerifyErr)
		}
		return nil, info.recordHandshakeError(err)
	}
	if plan.verifyIdentity != nil {
		if err := plan.verifyIdentity(info, state); err != nil {
			return nil, err
		}
	}
	if verifyBeforeCredential && !verifiedBeforeCredential {
		return nil, errors.New("TLS client application verification was not performed")
	}
	if plan.verify != nil && !verifyBeforeCredential {
		if err := h.verify(ctx, attempt, plan.verify, info); err != nil {
			return nil, err
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	completed = true
	return conn, nil
}

func (h *TLSHandshakes) verify(ctx context.Context, attempt *TLSAttempt, verify TLSVerifyFunc, info *TLSInfo) error {
	attempt.publish(*info)
	verdict, err := h.verification.run(ctx, verify, info.clone())
	if verdict {
		return info.recordApplicationError(err)
	}
	if err == errTLSVerificationCapacity { //nolint:errorlint // Only the verification slot's own refusal counts as capacity.
		attempt.verificationCapacityExceeded = true
	}
	return err
}

func tlsOutcomeError(claimed, observed error) error {
	if claimed == nil || observed == nil {
		return claimed
	}
	// The operation usually claims the original error. Compare comparable
	// values directly so settlement never invokes user error methods.
	if reflect.ValueOf(claimed).Comparable() && reflect.ValueOf(observed).Comparable() && claimed == observed { //nolint:errorlint // Deduplicate only the same comparable error.
		return claimed
	}
	return errors.Join(claimed, observed)
}

func (h *TLSHandshakes) adopt(active *Active, conn *tls.Conn, result IOResult, options tlsPolicyOptions, info *TLSInfo) TLSResult {
	if result.Err != nil {
		if result.Conn != nil {
			_ = result.Conn.Close()
		}
		return TLSResult{Err: result.Err}
	}
	if active != nil {
		if err := active.reg.promoteTCP(result.Conn); err != nil {
			_ = result.Conn.Close()
			return TLSResult{Err: err}
		}
	} else {
		reg, err := h.service.RegisterTCP(result.Conn)
		if err != nil {
			_ = result.Conn.Close()
			return TLSResult{Err: err, CapacityExceeded: errors.Is(err, ErrIOCapacity)}
		}
		active, err = Activate(reg, tlsActiveOptions(options))
		if err != nil {
			return TLSResult{Err: errors.Join(err, reg.Close())}
		}
	}
	info.Established = true
	return TLSResult{Stream: &TLSStream{active: active, conn: conn, info: info.clone()}}
}
