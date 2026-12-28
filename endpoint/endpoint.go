package endpoint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/scheduler"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// Endpoint owns a SIP endpoint's services and local protocol configuration.
// Create endpoints with NewEndpoint and use them by pointer.
type Endpoint struct {
	name             string
	limits           EndpointLimits
	parser           *sip.Parser
	timers           *scheduler.Scheduler
	io               *socket.IOService
	tls              *socket.TLSHandshakes
	frameQuota       *frame.Quota
	statelessContext context.Context
	cancelStateless  context.CancelCauseFunc
	logger           logging.Logger

	requestSequence    atomic.Uint32
	responseTagOnce    sync.Once
	responseTagKey     [32]byte
	references         *lifetime.Diagnostics
	reportReferences   func(ReferenceReport)
	nextSendGeneration atomic.Uint64

	mu                     sync.Mutex
	changed                *sync.Cond
	closing                bool
	modules                moduleRegistry
	capabilities           [3]sip.Header
	recordingEnabled       bool
	exits                  []func(*Endpoint)
	transports             transport.Registry[*transportState]
	transportEvents        int
	udpWork                int
	tcpListeners           []*tcpFactory
	tlsListeners           []*tlsFactory
	webSocket              webSocketService
	streamWork             int
	streamReadBytes        int
	statelessOperations    int
	loopWork               loopWork
	location               *routing.Locator
	transactions           transactionRegistry
	transactionTimers      TransactionTimers
	transactionReplayBytes int
	dialogs                dialogRegistry
	closeErr               error
	done                   chan struct{}
}

// NewEndpoint creates a live endpoint with its own timers and I/O service.
// Initialization failure unwinds services acquired by this call.
func NewEndpoint(cfg Config) (_ *Endpoint, err error) {
	name := cfg.Name
	if name == "" {
		var err error
		name, err = os.Hostname()
		if err != nil {
			return nil, endpointError("read endpoint hostname", "", err)
		}
	}
	limits := defaultEndpointLimits(cfg.Limits)
	if err := limits.validate(); err != nil {
		return nil, err
	}
	webSocket, err := newWebSocketService(cfg.WebSocket)
	if err != nil {
		return nil, endpointError("configure WebSocket client", "", err)
	}
	transactionTimers, err := transaction.DefaultTimers().Update(cfg.TransactionTimers)
	if err != nil {
		return nil, endpointError("configure endpoint transaction timers", "", err)
	}
	var references *lifetime.Diagnostics
	var reportReferences func(ReferenceReport)
	if options := cfg.ReferenceDiagnostics; options != nil {
		if options.MaxEntries < 0 || options.StackDepth < 0 {
			return nil, endpointError("configure endpoint reference diagnostics", "", errors.New("negative reference diagnostics limit"))
		}
		if options.StackDepth > maxReferenceStackDepth {
			return nil, endpointError("configure endpoint reference diagnostics", "", fmt.Errorf("reference stack depth exceeds %d", maxReferenceStackDepth))
		}
		references = lifetime.NewDiagnostics(options.MaxEntries, options.StackDepth)
		reportReferences = options.Report
	}
	registry, err := sip.NewHeaderRegistry(cfg.HeaderParsers)
	if err != nil {
		return nil, endpointError("configure endpoint header parsers", "", err)
	}
	logger, err := logging.New(name, cfg.Logging)
	if err != nil {
		return nil, endpointError("configure endpoint logging", "", err)
	}
	defer func() {
		if err != nil {
			logger.Finish(LogError, "endpoint", "start", "endpoint startup failed", LogErrorCategory("error", "startup_failed"))
		}
	}()
	timers, err := scheduler.New(limits.PendingTimers, limits.TimerWorkers)
	if err != nil {
		return nil, endpointError("start endpoint timer service", "", err)
	}
	var cleanup lifetime.CleanupStack
	cleanup.Add(func() error {
		timers.Close()
		return nil
	})
	io, err := socket.NewIOService(socket.IOLimits{
		Registrations: limits.SocketRegistrations,
		Operations:    limits.SocketOperations,
		Bytes:         limits.SocketBytes,
		Logger:        logger,
	}, false)
	if err != nil {
		return nil, cleanup.Rollback(endpointError("start endpoint I/O service", "", err))
	}
	cleanup.Add(func() error { return io.Close() })
	handshakes, err := socket.NewTLSHandshakes(io, limits.TLSVerificationWorkers)
	if err != nil {
		return nil, cleanup.Rollback(endpointError("start endpoint TLS service", "", err))
	}
	statelessContext, cancelStateless := context.WithCancelCause(context.Background())
	e := &Endpoint{
		name:              name,
		limits:            limits,
		parser:            sip.NewParser(sip.ParserOptions{HeaderRegistry: registry, Diagnostic: cfg.ParseDiagnostic}),
		timers:            timers,
		io:                io,
		tls:               handshakes,
		webSocket:         webSocket,
		frameQuota:        frame.NewQuota(limits.FrameHolds, limits.FrameRetentionBytes, references),
		references:        references,
		reportReferences:  reportReferences,
		done:              make(chan struct{}),
		statelessContext:  statelessContext,
		cancelStateless:   cancelStateless,
		logger:            logger,
		transactions:      transactionRegistry{enabled: cfg.EnableTransactions},
		transactionTimers: transactionTimers,
	}
	e.changed = sync.NewCond(&e.mu)
	location := routing.LocatorConfig{
		Changed: e.changed, Closing: func() bool { return e.closing },
		RequestLimit: limits.LocationRequests, CandidateLimit: limits.LocationCandidates,
		ClosedError: ErrEndpointClosed, CapacityError: ErrEndpointCapacity, Logger: logger,
		ErrorCategory: diagnosticErrorCategory, ClassifyDNSError: classifyDNSLocationError,
	}
	if cfg.DNSResolver != nil {
		location.Resolver = cfg.DNSResolver
	}
	e.location = routing.NewLocator(location)
	if cfg.EnableTransactions {
		if _, err := e.registerModule(Module{
			Name: "sipforge-transaction-receive", ReceiveRequest: e.receiveTransaction, ReceiveResponse: e.receiveTransaction,
		}, true); err != nil {
			cancelStateless(ErrEndpointClosed)
			return nil, cleanup.Rollback(err)
		}
	}
	logger.LogUntraced(LogInfo, "endpoint", "start", "endpoint started")
	return e, nil
}

// Name returns the endpoint's name, including after shutdown.
func (e *Endpoint) Name() string {
	if e == nil {
		return ""
	}
	return e.name
}

// Parser returns an independent snapshot of the endpoint's frozen parser
// configuration while admission is open. Snapshots share the configured
// callback functions and their caller-owned state.
func (e *Endpoint) Parser() *sip.Parser {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || e.parser == nil {
		return nil
	}
	parser := *e.parser
	return &parser
}

func (e *Endpoint) prepareMessage() error {
	if e == nil || e.done == nil {
		return ErrEndpointClosed
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrEndpointClosed
	}
	return nil
}

// RegisterExit schedules one callback for endpoint shutdown. Each successful
// registration runs once in registration order after services are unavailable.
// The callback must return for Close to finish and must not call Close itself.
func (e *Endpoint) RegisterExit(exit func(*Endpoint)) error {
	if exit == nil {
		return endpointError("register endpoint exit", "", errors.New("missing exit callback"))
	}
	if e == nil || e.done == nil {
		return endpointError("register endpoint exit", "", ErrEndpointClosed)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return endpointError("register endpoint exit", "", ErrEndpointClosed)
	}
	if len(e.exits) >= e.limits.ExitCallbacks {
		return endpointError("register endpoint exit", "", ErrEndpointCapacity)
	}
	e.exits = append(e.exits, exit)
	return nil
}

// Close stops admission and retires I/O, transport work, timers and pending
// locations. It joins active location completions before tearing down modules
// and running the registered exit callbacks. Call Close outside callbacks.
// Concurrent and subsequent callers receive the same terminal error.
func (e *Endpoint) Close() (err error) {
	if e == nil || e.done == nil {
		return ErrEndpointClosed
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		<-e.done
		return e.closeErr
	}
	e.closing = true
	exits := e.exits
	e.exits = nil
	e.parser = nil
	e.capabilities = [3]sip.Header{}
	cancelLocations := e.location.PrepareShutdownLocked()
	withdrawals := e.withdrawTransportsLocked()
	paused := e.detachPausedUDPLocked()
	e.changed.Broadcast()
	e.mu.Unlock()
	defer func() {
		e.closeErr = err
		close(e.done)
	}()

	e.cancelStateless(ErrEndpointClosed)
	cancelLocations()
	wsErr := e.closeWebSocketListeners()
	pausedErr := transport.ClosePausedUDP(paused)
	ioErr := e.io.Close()
	e.closeStreams()
	for _, withdrawal := range withdrawals {
		withdrawal.notify()
	}
	e.closeLoopWork()
	e.timers.Close()
	<-e.io.Done()
	e.waitUDPWork()
	e.waitStreamWork()
	e.waitTransportEvents()
	e.location.Wait()
	e.waitStatelessOperations()
	e.closeTransactions()
	err = errors.Join(endpointError("close paused UDP sockets", "", pausedErr),
		endpointError("close endpoint I/O service", "", ioErr), wsErr, e.closeModules())
	e.publishReferenceReport()
	for _, exit := range exits {
		exit(e)
	}
	if err != nil {
		e.logger.Finish(LogError, "endpoint", "close", "endpoint shutdown failed", LogErrorCategory("error", "shutdown_failed"))
	} else {
		e.logger.Finish(LogInfo, "endpoint", "close", "endpoint closed")
	}
	return err
}
