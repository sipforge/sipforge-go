package routing

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/network"
	"github.com/sipforge/sipforge-go/transport"
)

var (
	// ErrLocationBusy indicates that a location or its completion is still running.
	ErrLocationBusy    = errors.New("SIP location is busy")
	errLocatorClosed   = errors.New("SIP location is closed")
	errLocatorCapacity = errors.New("SIP location capacity exhausted")
)

// LocatorConfig supplies the admission lock and configured limits.
// A nil Changed uses a private lock. Supply Changed when the owner needs
// to coordinate locking with the locator's Locked methods. The request
// and candidate limits must be positive to admit work.
// Closing, if supplied, runs under Changed.L and reports whether the owner
// has stopped admission. It must not acquire the lock or call the locator.
// The owner keeps Resolver available until shutdown and Wait complete.
// The optional error classifiers run outside the admission lock and must
// be safe for concurrent calls.
type LocatorConfig struct {
	Changed                      *sync.Cond
	Closing                      func() bool
	RequestLimit, CandidateLimit int
	Resolver                     DNSResolver
	ClosedError, CapacityError   error
	Logger                       logging.Logger
	ErrorCategory                func(error) string
	ClassifyDNSError             func(error) error
}

// LocateOptions controls request-slot release and diagnostic delivery.
type LocateOptions struct {
	// Sequence releases the slot before invoking complete. Wait still joins
	// the completion and SetProvider remains busy until it returns.
	Sequence bool
	// Captured supplies the trace of the owning operation, when available.
	Captured *logging.TraceContext
	// LogResult enables diagnostics for the location result.
	LogResult bool
	// Diagnostics supplies the owning operation's deferred DNS diagnostics.
	Diagnostics *logging.Deferred
}

// Locator manages admitted requests and one terminal result per request.
// It shares its owner's admission lock, condition and closing state.
type Locator struct {
	cfg                 LocatorConfig
	provider            Provider
	requests            map[*locationRequest]struct{}
	sequenceCompletions int
	closed              bool
}

// NewLocator configures a service with no pending requests.
func NewLocator(cfg LocatorConfig) *Locator {
	if cfg.Changed == nil {
		cfg.Changed = sync.NewCond(&sync.Mutex{})
	}
	if cfg.ClosedError == nil {
		cfg.ClosedError = errLocatorClosed
	}
	if cfg.CapacityError == nil {
		cfg.CapacityError = errLocatorCapacity
	}
	return &Locator{cfg: cfg}
}

func (l *Locator) busyLocked() bool {
	return l.PendingLocked() != 0 || l.sequenceCompletions != 0
}

func (l *Locator) closingLocked() bool {
	return l.closed || (l.cfg.Closing != nil && l.cfg.Closing())
}

func (l *Locator) errorCategory(err error) string {
	if l.cfg.ErrorCategory != nil {
		return l.cfg.ErrorCategory(err)
	}
	//nolint:errorlint // Keep provider errors opaque when classifying diagnostics.
	switch err {
	case errLocatorCapacity:
		return "capacity"
	case errLocatorClosed:
		return "closed"
	case context.Canceled:
		return "canceled"
	case context.DeadlineExceeded:
		return "timeout"
	default:
		return "local_failure"
	}
}

// Only the token is captured by the provider's completion. Detaching the
// request at the terminal claim keeps a saved completion inert.
type locationCompletion struct {
	request atomic.Pointer[locationRequest]
}

type locationRequest struct {
	locator           *Locator
	trace             logging.TraceContext
	diagnostics       *logging.Deferred
	token             *locationCompletion
	ctx               context.Context
	cancel            context.CancelCauseFunc
	release           context.CancelCauseFunc
	stop              func() bool
	complete          func([]Candidate, error)
	secure            bool
	webSocketProtocol string
	webSocketIPv6Only bool
	limit             int
	sequence          bool
	logResult         bool
	logCapacity       bool
	configured        bool
	fallbackCategory  string
}

// Mask extra caller methods such as AfterFunc. The standard child can inherit
// cancellation and values without installing an arbitrary parent stop hook.
type locationParentContext struct{ context.Context }

// Platform lookup can inspect context values while the caller owns a
// location slot. Use the owned cancellation signal and earlier deadline
// snapshot so lookup cannot reenter the caller through context methods.
type platformLocationContext struct {
	context.Context
	deadline    time.Time
	hasDeadline bool
}

func (c platformLocationContext) Deadline() (time.Time, bool) { return c.deadline, c.hasDeadline }
func (platformLocationContext) Value(any) any                 { return nil }

func (c platformLocationContext) lookup(_ context.Context, network, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(c, network, host)
}

// SetProvider installs provider or restores built-in location when nil.
// Replacement requires open admission and no pending requests or callbacks.
func (l *Locator) SetProvider(provider Provider) error {
	l.cfg.Changed.L.Lock()
	defer l.cfg.Changed.L.Unlock()
	if l.closingLocked() {
		return l.cfg.ClosedError
	}
	if l.busyLocked() {
		return ErrLocationBusy
	}
	l.provider = provider
	return nil
}

// Locate admits one SIP location and completes it once with independently
// owned candidates and the terminal status. An admission error invokes no
// completion. Literals, successful platform lookups, fully cached configured
// results and inline provider results complete before Locate returns.
// Deferred results may complete concurrently. Call Wait outside provider
// and completion callbacks.
func (l *Locator) Locate(ctx context.Context, target Target, complete func([]Candidate, error), options LocateOptions) error {
	if ctx == nil || target.Host == "" || complete == nil || l.cfg.CandidateLimit <= 0 {
		return ErrInvalidLocation
	}
	if cause := network.Cancellation(ctx); cause != nil {
		return cause
	}
	deadline, hasDeadline := ctx.Deadline()
	// Close cancels only the child, whose standard parent cannot invoke
	// caller context methods. Detaching the bridge can consult the caller
	// again and is deferred until the request no longer blocks shutdown.
	bridge, release := context.WithCancelCause(locationParentContext{ctx})
	child, cancel := context.WithCancelCause(bridge)
	token := new(locationCompletion)
	request := &locationRequest{
		locator: l, token: token, ctx: child, cancel: cancel, release: release,
		complete: complete, secure: target.RequiresSecureTransport(), limit: l.cfg.CandidateLimit,
		sequence: options.Sequence, logResult: options.LogResult, logCapacity: options.Captured == nil, diagnostics: options.Diagnostics,
	}
	if target.Transport.Type.IsWebSocket() {
		info := target.Transport.Type.Info()
		if request.secure {
			request.webSocketProtocol = transport.WSS.Info().Protocol
		} else {
			request.webSocketProtocol = info.Protocol
		}
		request.webSocketIPv6Only = info.Family == transport.AddressFamilyIPv6
	}
	if options.Captured != nil {
		request.trace = *options.Captured
	} else if options.LogResult && l.cfg.Logger.Permits(logging.Warn) {
		request.trace = l.cfg.Logger.Capture(ctx)
	}
	_, literalErr := netip.ParseAddr(target.Host)
	provider, configured, err := l.admit(request, literalErr != nil)
	if err != nil {
		cancel(nil)
		release(nil)
		if options.Captured == nil && options.LogResult && options.Diagnostics.Enabled(l.cfg.Logger, logging.Warn) && l.errorCategory(err) == "capacity" {
			options.Diagnostics.LogCapturedLazy(l.cfg.Logger, request.trace, logging.Warn, "routing", "locate", "SIP location capacity exhausted", func(fields []logging.Field) []logging.Field {
				return append(fields, logging.ErrorCategory("error", "capacity"))
			})
		}
		return err
	}
	if provider != nil {
		if token.request.Load() != nil {
			provider(child, target, token.providerResult)
		}
		return nil
	}
	platform := platformLocationContext{Context: child, deadline: deadline, hasDeadline: hasDeadline}
	if configured != nil {
		if token.request.Load() != nil {
			owned := logging.WithCapturedTrace(platform, request.trace)
			owned = logging.WithDeferred(owned, options.Diagnostics)
			if err := ResolveDNS(owned, configured, target, request.limit, token.configuredResult, token.configuredFallback); err != nil && child.Err() == nil {
				token.configuredResult(nil, err)
			}
		}
		return nil
	}
	candidates, err := ResolvePlatform(child, target, request.limit, platform.lookup)
	request.finish(candidates, err, false)
	return nil
}

func (l *Locator) admit(request *locationRequest, named bool) (Provider, DNSResolver, error) {
	l.cfg.Changed.L.Lock()
	defer l.cfg.Changed.L.Unlock()
	if l.closingLocked() {
		return nil, nil, l.cfg.ClosedError
	}
	// The child is constructed by Locate, so cancellation inspection here
	// uses standard context state without invoking parent context methods.
	if cause := network.Cancellation(request.ctx); cause != nil {
		return nil, nil, cause
	}
	if len(l.requests) >= l.cfg.RequestLimit {
		return nil, nil, l.cfg.CapacityError
	}
	if l.requests == nil {
		l.requests = make(map[*locationRequest]struct{})
	}
	l.requests[request] = struct{}{}
	request.token.request.Store(request)
	provider := l.provider
	var configured DNSResolver
	if provider == nil && named {
		configured = l.cfg.Resolver
	}
	request.configured = configured != nil
	if provider != nil || configured != nil {
		request.stop = context.AfterFunc(request.ctx, request.token.contextCanceled)
	}
	return provider, configured, nil
}

func (token *locationCompletion) providerResult(candidates []Candidate, err error) {
	if request := token.request.Load(); request != nil {
		request.finish(candidates, err, true)
	}
}

func (token *locationCompletion) configuredResult(candidates []Candidate, err error) {
	if request := token.request.Load(); request != nil {
		request.finish(candidates, err, false)
	}
}

func (token *locationCompletion) configuredFallback(cause error) {
	request := token.request.Load()
	if request == nil || !request.diagnostics.Enabled(request.locator.cfg.Logger, logging.Debug) {
		return
	}
	category := request.locator.errorCategory(cause)
	l := request.locator
	l.cfg.Changed.L.Lock()
	if token.request.Load() == request {
		request.fallbackCategory = category
	}
	l.cfg.Changed.L.Unlock()
}

func (token *locationCompletion) contextCanceled() {
	if request := token.request.Load(); request != nil {
		request.finish(nil, nil, false)
	}
}

func (r *locationRequest) finish(candidates []Candidate, err error, providerResult bool) {
	l := r.locator
	l.cfg.Changed.L.Lock()
	closing, canceled := l.closingLocked(), r.ctx.Err() != nil
	claimed := r.token.request.CompareAndSwap(r, nil)
	if claimed && r.sequence {
		delete(l.requests, r)
		l.sequenceCompletions++
	}
	l.cfg.Changed.L.Unlock()
	if !claimed {
		return
	}
	r.stopWatching()
	if closing {
		r.cancel(l.cfg.ClosedError)
		r.deliver(nil, l.cfg.ClosedError)
		return
	}
	if canceled {
		candidates, err = nil, network.Cancellation(r.ctx)
	} else if providerResult {
		candidates, err = r.copyProviderResult(candidates, err)
	} else if r.configured && l.cfg.ClassifyDNSError != nil {
		err = l.cfg.ClassifyDNSError(err)
	}
	r.deliver(candidates, err)
}

func (r *locationRequest) stopWatching() {
	if r.stop != nil {
		r.stop()
	}
}

func (r *locationRequest) copyProviderResult(candidates []Candidate, err error) ([]Candidate, error) {
	prefix := candidates[:min(len(candidates), r.limit)]
	if len(prefix) == 0 {
		if err == nil {
			err = fmt.Errorf("%w: provider returned no candidates", ErrInvalidLocation)
		}
		return nil, err
	}
	for i, candidate := range prefix {
		info := candidate.Transport.Info()
		addr := candidate.Address.Addr().Unmap()
		if !IsConcreteAddress(addr) || candidate.Address.Port() == 0 ||
			!info.Family.Matches(addr) || (r.secure && !info.Secure) ||
			(r.webSocketProtocol != "" && info.Protocol != r.webSocketProtocol) || (r.webSocketIPv6Only && !addr.Is6()) {
			return nil, errors.Join(err, fmt.Errorf("%w: unusable provider candidate %d", ErrInvalidLocation, i))
		}
	}
	owned := make([]Candidate, len(prefix))
	copy(owned, prefix)
	return owned, err
}

func (r *locationRequest) deliver(candidates []Candidate, err error) {
	defer func() {
		l := r.locator
		l.cfg.Changed.L.Lock()
		if r.sequence {
			l.sequenceCompletions--
		} else {
			delete(l.requests, r)
		}
		l.cfg.Changed.Broadcast()
		l.cfg.Changed.L.Unlock()
		r.cancel(nil)
		r.release(nil)
	}()
	logger := r.locator.cfg.Logger
	if r.fallbackCategory != "" && r.diagnostics.Enabled(logger, logging.Debug) {
		category := r.fallbackCategory
		r.diagnostics.LogCapturedLazy(logger, r.trace, logging.Debug, "routing", "dns_fallback", "SIP location using original host", func(fields []logging.Field) []logging.Field {
			return append(fields, logging.ErrorCategory("error", category))
		})
	}
	r.logLocationResult(len(candidates), err)
	r.complete(candidates, err)
}

func (r *locationRequest) logLocationResult(count int, err error) {
	logger := r.locator.cfg.Logger
	if !r.logResult || !logger.Permits(logging.Warn) {
		return
	}
	debug := r.diagnostics.Enabled(logger, logging.Debug)
	if err == nil {
		if debug {
			r.diagnostics.LogCapturedLazy(logger, r.trace, logging.Debug, "routing", "locate", "SIP location completed", func(fields []logging.Field) []logging.Field {
				return append(fields, logging.Int64("candidates", int64(count)))
			})
		}
		return
	}
	warn := r.configured && r.logCapacity && r.diagnostics.Enabled(logger, logging.Warn)
	if !debug && !warn {
		return
	}
	category := r.locator.errorCategory(err)
	if r.configured && category == "capacity" {
		if warn {
			r.diagnostics.LogCapturedLazy(logger, r.trace, logging.Warn, "routing", "locate", "SIP location capacity exhausted", func(fields []logging.Field) []logging.Field {
				return append(fields, logging.ErrorCategory("error", category))
			})
		}
	} else if debug {
		r.diagnostics.LogCapturedLazy(logger, r.trace, logging.Debug, "routing", "locate", "SIP location failed", func(fields []logging.Field) []logging.Field {
			return append(fields, logging.ErrorCategory("error", category))
		})
	}
}

// PrepareShutdownLocked stops admission and snapshots the pending requests.
// The caller holds Changed.L. Invoke the returned cancellation function only
// after releasing the lock.
func (l *Locator) PrepareShutdownLocked() func() {
	l.closed = true
	l.provider = nil
	l.cfg.Resolver = nil
	var pending []*locationRequest
	for request := range l.requests {
		if request.token.request.Load() != nil {
			pending = append(pending, request)
		}
	}
	cause := l.cfg.ClosedError
	return func() {
		for _, request := range pending {
			request.cancel(cause)
		}
	}
}

// Wait joins admitted requests and active callbacks. The owner calls it
// without holding Changed.L, typically after shutting down admission.
func (l *Locator) Wait() {
	l.cfg.Changed.L.Lock()
	defer l.cfg.Changed.L.Unlock()
	for l.busyLocked() {
		l.cfg.Changed.Wait()
	}
}

// HasDNSLocked reports whether a configured DNS resolver is available.
// The caller holds Changed.L.
func (l *Locator) HasDNSLocked() bool { return l.cfg.Resolver != nil }

// PendingLocked reports the number of occupied request slots. The caller
// holds Changed.L. Claimed sequence callbacks no longer occupy a slot.
func (l *Locator) PendingLocked() int { return len(l.requests) }
