package dns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// Submit admits a question with one completion callback. A cache hit calls
// callback before returning and returns a nil handle. Cold work returns a
// pending identity and completes independently. A rejected call invokes no
// callback. Context cancellation completes the subscription with its context
// error. Callbacks for independent subscriptions may run concurrently.
func (r *Resolver) Submit(ctx context.Context, name string, typ Type, callback func(QueryResult)) (*Query, error) {
	return r.submit(ctx, name, typ, callback, false)
}

func (r *Resolver) submitServicePacket(ctx context.Context, name string, callback func(QueryResult)) (*Query, error) {
	return r.submit(ctx, name, TypeSRV, callback, true)
}

func (r *Resolver) submit(ctx context.Context, name string, typ Type, callback func(QueryResult), servicePacket bool) (*Query, error) {
	if ctx == nil || callback == nil {
		return nil, errors.New("DNS query requires a context and callback")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var wire [packetHeaderSize + maxWireName + questionFieldsSize]byte
	size, err := WriteQuery(wire[:], 0, name, typ)
	if err != nil {
		return nil, err
	}
	key := cacheKeyFromWire(name, typ, wire[packetHeaderSize:size-questionFieldsSize])
	deferred := logging.DeferredFrom(ctx)
	trace := r.captureTrace(ctx, deferred)
	query := &Query{resolver: r}
	var canceled atomic.Bool
	stop := context.AfterFunc(ctx, func() {
		canceled.Store(true)
		r.cancel(query, true, ctx.Err())
	})
	retained := false
	defer func() {
		if !retained {
			stop()
		}
	}()
	contextErr := ctx.Err()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrResolverClosed
	}
	if contextErr != nil || canceled.Load() {
		r.mu.Unlock()
		if contextErr != nil {
			return nil, contextErr
		}
		return nil, ctx.Err()
	}
	if r.slots >= maxResolverSubscriptions {
		r.mu.Unlock()
		r.logCapacity(deferred, trace, "submit")
		return nil, ErrResolverLimit
	}
	now := r.now()
	if hit := r.cachedQuery(key, now, servicePacket); hit.packet != nil {
		r.reserveSubscriberLocked()
		r.mu.Unlock()
		sub := &resolverSubscription{callback: callback, trace: trace, deferred: deferred}
		r.deliver(sub, packetOutcome(hit.packetForQuery(now, servicePacket)), "cache_hit")
		return nil, nil
	}
	if len(r.settings.Servers) == 0 {
		r.mu.Unlock()
		return nil, ErrNoServers
	}
	work := r.sharing[key]
	var exchangeContext context.Context
	if work == nil {
		if len(r.exchanges) >= maxResolverExchanges {
			r.mu.Unlock()
			r.logCapacity(deferred, trace, "submit")
			return nil, ErrResolverLimit
		}
		work, exchangeContext, err = r.admitExchangeLocked(key, wire[:size], trace)
		if err != nil {
			r.mu.Unlock()
			return nil, err
		}
	}
	sub := &resolverSubscription{exchange: work, callback: callback, trace: trace, deferred: deferred, stop: stop}
	work.listeners[query] = sub
	r.pending[query] = sub
	r.reserveSubscriberLocked()
	retained = true
	r.mu.Unlock()

	if exchangeContext != nil {
		go r.exchange(exchangeContext, work)
	}
	return query, nil
}

func (r *Resolver) cachedQuery(key cacheKey, now time.Time, servicePacket bool) resolverCacheEntry {
	if servicePacket {
		return r.cache.lookupEntry(key, now)
	}
	return resolverCacheEntry{packet: r.cache.lookup(key, now)}
}

func (r *Resolver) reserveSubscriberLocked() {
	r.slots++
	r.active.Add(1)
}

func (r *Resolver) releaseSubscriber() {
	r.mu.Lock()
	r.slots--
	r.mu.Unlock()
	r.active.Done()
}

func (r *Resolver) admitExchangeLocked(key cacheKey, wire []byte, trace logging.TraceContext) (*resolverExchange, context.Context, error) {
	packet, err := ParsePacket(wire)
	if err != nil {
		return nil, nil, err
	}
	binary.BigEndian.PutUint16(wire, r.exchangeIDLocked())

	ctx, cancel := context.WithCancel(context.Background())
	spec := exchangeSpec{
		wire:          wire,
		question:      packet.Questions[0],
		servers:       r.selectServersLocked(r.now()),
		retryDelay:    r.settings.RetryDelay,
		transmissions: r.settings.Transmissions,
	}
	work := &resolverExchange{
		key: key, generation: r.generation, probeEpoch: r.probeEpoch, spec: spec, cancel: cancel, trace: trace,
		listeners: make(map[*Query]*resolverSubscription),
	}
	r.sharing[key] = work
	r.exchanges[work] = struct{}{}
	r.active.Add(1)
	return work, ctx, nil
}

func (r *Resolver) exchangeIDLocked() uint16 {
	var random [2]byte
	for {
		_, _ = rand.Read(random[:])
		id := binary.BigEndian.Uint16(random[:])
		free := true
		for work := range r.exchanges {
			if binary.BigEndian.Uint16(work.spec.wire) == id {
				free = false
				break
			}
		}
		if free {
			return id
		}
	}
}

func (r *Resolver) selectServersLocked(now time.Time) []netip.AddrPort {
	var preferred netip.AddrPort
	var fastest time.Duration
	for _, peer := range r.settings.Servers {
		sample, found := r.measured[peer]
		if found && now.Before(sample.expires) && (!preferred.IsValid() || sample.delay < fastest) {
			preferred, fastest = peer, sample.delay
		}
	}
	if preferred.IsValid() {
		return []netip.AddrPort{preferred}
	}
	return r.settings.Servers
}

func (r *Resolver) observe(work *resolverExchange, peer netip.AddrPort, delay time.Duration) {
	r.mu.Lock()
	if !r.closed && work.generation == r.generation && work.probeEpoch == r.probeEpoch {
		r.measured[peer] = peerMeasurement{delay: delay, expires: r.now().Add(peerMeasurementLifetime)}
	}
	r.mu.Unlock()
}

func (r *Resolver) exchange(ctx context.Context, work *resolverExchange) {
	defer r.active.Done()
	defer work.cancel()
	var retries uint64
	var rejected bool
	callbacks := exchangeCallbacks{
		result: func(result QueryResult) { r.completeExchange(work, result) },
		sample: func(peer netip.AddrPort, delay time.Duration) {
			r.observe(work, peer, delay)
		},
		active: func() bool { return r.exchangeActive(work) },
	}
	if r.logger.Enabled(logging.Debug) {
		callbacks.retry = func(int) { retries++ }
		callbacks.rejected = func() { rejected = true }
	}
	runExchange(ctx, work.spec, callbacks)
	r.logExchange(work.trace, retries, rejected)
	r.mu.Lock()
	r.detachLocked(work)
	delete(r.exchanges, work)
	r.mu.Unlock()
}

func (r *Resolver) exchangeActive(work *resolverExchange) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(work.listeners) == 0 {
		r.detachLocked(work)
		return false
	}
	return true
}

func (r *Resolver) completeExchange(work *resolverExchange, result QueryResult) {
	r.mu.Lock()
	if r.closed || work.settled {
		r.mu.Unlock()
		return
	}
	work.settled = true
	r.detachLocked(work)
	cacheAccepted := true
	if work.generation == r.generation && len(work.listeners) != 0 {
		switch {
		case errors.Is(result.Err, ErrQueryTimeout), errors.Is(result.Err, ErrQueryNetwork):
			if work.probeEpoch == r.probeEpoch {
				r.invalidateProbeLocked()
			}
		case result.Packet != nil:
			cacheAccepted = r.cache.storeNetwork(work.key, result.Packet, r.now(), r.settings)
		}
	}
	subscribers := make([]*resolverSubscription, 0, len(work.listeners))
	for query := range work.listeners {
		subscribers = append(subscribers, r.claimLocked(query))
	}
	r.mu.Unlock()

	for _, sub := range subscribers {
		go r.deliver(sub, result, "query_complete")
	}
	if !cacheAccepted {
		r.logCacheCapacity(work.trace)
	}
	if len(subscribers) != 0 && r.logger.Permits(logging.Error) && errors.Is(result.Err, ErrQueryNetwork) {
		r.logNetworkFailure(work.trace)
	}
}

func (r *Resolver) detachLocked(work *resolverExchange) {
	if r.sharing[work.key] == work {
		delete(r.sharing, work.key)
	}
}

func packetOutcome(packet *Packet) QueryResult {
	result := QueryResult{Packet: packet}
	if packet.Flags&FlagTruncated != 0 {
		result.Err = ErrTruncatedResponse
	} else if code := ResponseCode(packet.Flags & 0x000f); code != 0 {
		result.Err = code
	}
	return result
}

// Cancel settles this pending subscription if it has no claimed outcome.
// With notify, its cancellation callback runs synchronously. An already
// settled or invalid handle returns false.
func (q *Query) Cancel(notify bool) bool {
	if q == nil || q.resolver == nil {
		return false
	}
	return q.resolver.cancel(q, notify, context.Canceled)
}

func (r *Resolver) cancel(query *Query, notify bool, cause error) bool {
	r.mu.Lock()
	sub := r.claimLocked(query)
	r.mu.Unlock()
	if sub == nil {
		return false
	}
	if notify {
		r.deliver(sub, QueryResult{Err: cause}, "cancel_query")
	} else {
		sub.stop()
		r.releaseSubscriber()
	}
	return true
}

func (r *Resolver) claimLocked(query *Query) *resolverSubscription {
	sub := r.pending[query]
	if sub != nil {
		delete(r.pending, query)
		delete(sub.exchange.listeners, query)
	}
	return sub
}

func (r *Resolver) deliver(sub *resolverSubscription, result QueryResult, operation string) {
	defer r.releaseSubscriber()
	if sub.stop != nil {
		sub.stop()
	}
	r.logResult(sub.deferred, sub.trace, result.Err, operation)
	result.Packet = result.Packet.Clone(0)
	sub.callback(result)
}
