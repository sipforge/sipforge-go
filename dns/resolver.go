package dns

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
)

const (
	maxResolverExchanges     = 64
	maxResolverSubscriptions = 512
	peerMeasurementLifetime  = time.Minute
)

var (
	// ErrResolverClosed indicates that the resolver is unavailable.
	ErrResolverClosed = errors.New("DNS resolver is closed")
	// ErrResolverLimit indicates that the resolver cannot reserve resources.
	ErrResolverLimit = errors.New("DNS resolver capacity exceeded")
	// ErrNoServers indicates a cache miss without a configured UDP peer.
	ErrNoServers = errors.New("no DNS servers configured")
	// ErrQueryTimeout indicates exhaustion of the exchange's transmission budget.
	ErrQueryTimeout = errors.New("DNS query timed out")
	// ErrQueryNetwork indicates a local socket or datagram failure.
	ErrQueryNetwork = errors.New("DNS query network failure")
	// ErrTruncatedResponse indicates that a matched DNS reply has its TC bit set.
	ErrTruncatedResponse = errors.New("truncated DNS response")
)

// ResponseCode represents a nonzero DNS response code as a query error.
type ResponseCode uint8

// RCodeNameError is the NXDOMAIN response code.
const RCodeNameError ResponseCode = 3

// Error describes a DNS response status.
func (c ResponseCode) Error() string {
	if c == RCodeNameError {
		return "DNS name does not exist"
	}
	return fmt.Sprintf("DNS response code %d", uint8(c))
}

// QueryResult contains a DNS outcome and an independent mutable packet when a
// matching response is available. A successful empty answer has a nil error.
type QueryResult struct {
	Packet *Packet
	Err    error
}

// LoggingConfig configures optional resolver diagnostics with the same
// backend and field contract as endpoint diagnostics.
type LoggingConfig = logging.Config

// ResolverConfig configures the resolver's initial settings and optional
// diagnostics. The resolver owns its sink. The caller owns its output writer.
type ResolverConfig struct {
	Settings Settings
	Logging  LoggingConfig
}

// Resolver drives configured UDP queries and owns a private DNS packet cache.
// Construct it with NewResolver. Its methods may be called concurrently. Call
// closing methods from outside completion callbacks.
type Resolver struct {
	mu       sync.Mutex
	active   sync.WaitGroup
	done     chan struct{}
	closed   bool
	settings Settings
	now      func() time.Time
	logger   logging.Logger

	generation uint64
	probeEpoch uint64
	sharing    map[cacheKey]*resolverExchange
	exchanges  map[*resolverExchange]struct{}
	pending    map[*Query]*resolverSubscription
	services   map[*ServiceQuery]struct{}
	slots      int
	cache      resolverCache
	measured   map[netip.AddrPort]peerMeasurement
}

type peerMeasurement struct {
	delay   time.Duration
	expires time.Time
}

// Query is the identity of one accepted pending DNS subscription.
// It may be used concurrently.
type Query struct {
	resolver *Resolver
}

type resolverSubscription struct {
	exchange *resolverExchange
	callback func(QueryResult)
	stop     func() bool
	trace    logging.TraceContext
	deferred *logging.Deferred
}

type resolverExchange struct {
	key        cacheKey
	generation uint64
	probeEpoch uint64
	spec       exchangeSpec
	cancel     context.CancelFunc
	trace      logging.TraceContext
	listeners  map[*Query]*resolverSubscription
	settled    bool
}

// NewResolver constructs an independent resolver. Server sockets are opened
// when an uncached exchange needs them. DefaultSettings supplies the default
// cache policy. The zero logging configuration emits no events.
func NewResolver(cfg ResolverConfig) (*Resolver, error) {
	settings, err := prepareSettings(cfg.Settings)
	if err != nil {
		return nil, err
	}
	logger, err := logging.New("", cfg.Logging)
	if err != nil {
		return nil, fmt.Errorf("configure DNS diagnostics: %w", err)
	}
	resolver := &Resolver{
		done: make(chan struct{}), settings: settings, now: time.Now, logger: logger,
		sharing: make(map[cacheKey]*resolverExchange), exchanges: make(map[*resolverExchange]struct{}),
		pending: make(map[*Query]*resolverSubscription), measured: make(map[netip.AddrPort]peerMeasurement),
	}
	logger.LogUntraced(logging.Info, "dns", "start", "Configured DNS resolver started")
	return resolver, nil
}

// Settings returns the current settings with an independent server slice.
func (r *Resolver) Settings() Settings {
	r.mu.Lock()
	settings := r.settings
	settings.Servers = slices.Clone(settings.Servers)
	r.mu.Unlock()
	return settings
}

// SetSettings changes settings for new exchanges and cache entries. Pending
// exchanges retain their network settings. Changing the server list resets
// peer selection. Disabling storage removes existing entries.
func (r *Resolver) SetSettings(settings Settings) error {
	settings, err := prepareSettings(settings)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrResolverClosed
	}
	if !slices.Equal(r.settings.Servers, settings.Servers) {
		r.resetServersLocked()
	}
	if settings.MaxTTL == 0 {
		r.cache = resolverCache{}
	}
	r.settings = settings
	return nil
}

// Insert stores an owned cache result, with optional permanent retention.
// The caller must keep packet stable until Insert returns.
func (r *Resolver) Insert(packet *Packet, permanent bool) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrResolverClosed
	}
	err := r.cache.insert(packet, permanent, r.now(), r.settings)
	r.mu.Unlock()
	if errors.Is(err, ErrResolverLimit) {
		r.logCapacity(nil, logging.TraceContext{}, "cache_insert")
	}
	return err
}

// Count reports stored cache entries, including entries awaiting removal
// after expiry.
func (r *Resolver) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cache.count()
}

// ClearCache removes finite entries and detaches the current set of shared
// exchanges. Existing subscriptions remain eligible for their original result.
func (r *Resolver) ClearCache() {
	r.mu.Lock()
	if !r.closed {
		r.nextGenerationLocked()
		r.cache.clear(false)
	}
	r.mu.Unlock()
}

// ResetServers discards peer preferences and non-answer finite cache entries.
// Existing subscriptions remain eligible for their original result.
func (r *Resolver) ResetServers() {
	r.mu.Lock()
	if !r.closed {
		r.resetServersLocked()
	}
	r.mu.Unlock()
}

func (r *Resolver) resetServersLocked() {
	r.nextGenerationLocked()
	r.invalidateProbeLocked()
	r.cache.clear(true)
}

func (r *Resolver) invalidateProbeLocked() {
	r.probeEpoch++
	clear(r.measured)
}

func (r *Resolver) nextGenerationLocked() {
	r.generation++
	clear(r.sharing)
}

// Close stops the resolver and suppresses still pending completions. It
// waits for active callbacks and network workers. Repeated calls wait for
// the same shutdown. Call Close outside resolver callbacks.
func (r *Resolver) Close() error {
	return r.close(false)
}

// CloseWithNotification reports cancellation to all still pending subscribers
// before returning. The first closing call determines notification policy.
// Call CloseWithNotification outside resolver callbacks.
func (r *Resolver) CloseWithNotification() error {
	return r.close(true)
}

func (r *Resolver) close(notify bool) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.done
		return nil
	}
	r.closed = true
	stops := make([]context.CancelFunc, 0, len(r.exchanges))
	for work := range r.exchanges {
		stops = append(stops, work.cancel)
	}
	subscribers := make([]*resolverSubscription, 0, len(r.pending))
	for query := range r.pending {
		subscribers = append(subscribers, r.claimLocked(query))
	}
	serviceRetirements := make([]func(), 0, len(r.services))
	for service := range r.services {
		retire, _ := service.claimEnd(ServiceResult{Err: context.Canceled}, notify, "service_close")
		if retire != nil {
			serviceRetirements = append(serviceRetirements, retire)
		}
	}
	clear(r.sharing)
	clear(r.measured)
	r.cache = resolverCache{}
	r.mu.Unlock()

	for _, stop := range stops {
		stop()
	}
	for _, retire := range serviceRetirements {
		retire()
	}
	for _, sub := range subscribers {
		if notify {
			r.deliver(sub, QueryResult{Err: context.Canceled}, "close_query")
		} else {
			sub.stop()
			r.releaseSubscriber()
		}
	}
	r.active.Wait()
	r.logger.Finish(logging.Info, "dns", "close", "Configured DNS resolver closed")
	close(r.done)
	return nil
}
