package dns

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// ServiceQuery is the identity of a pending service resolution. It may be used
// concurrently. Do not copy it after first use.
type ServiceQuery struct {
	resolver *Resolver
	ctx      context.Context
	cancel   context.CancelFunc
	trace    logging.TraceContext
	deferred *logging.Deferred
	retired  chan struct{}

	mu         sync.Mutex
	resources  serviceResources
	starting   bool
	settled    bool
	pending    bool
	earlyReply *QueryResult
	earlyEnd   *serviceCompletion
}

type serviceResources struct {
	stop     func() bool
	children []*Query
	callback func(ServiceResult)
}

type serviceCompletion struct {
	result    ServiceResult
	notify    bool
	operation string
}

type serviceRequest struct {
	owner       string
	base        string
	baseOwner   string
	defaultPort uint16
	options     ServiceOptions
}

// ResolveService resolves the service at prefix+domain, where prefix ends
// with an unescaped dot. A fully cached operation calls callback before
// returning and returns a nil handle. Any accepted pending DNS child gives
// the operation a handle. Rejection invokes no callback. Cancellation of ctx
// settles only this service operation. Call resolver closing methods from
// outside callbacks.
func (r *Resolver) ResolveService(ctx context.Context, prefix, domain string, defaultPort uint16, options ServiceOptions, callback func(ServiceResult)) (*ServiceQuery, error) {
	if ctx == nil || callback == nil {
		return nil, errors.New("DNS service resolution requires a context and callback")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.Family > ServiceDualStack || options.Fallback > ServiceFallbackDualStack {
		return nil, errors.New("invalid DNS service address options")
	}
	name, request, err := prepareServiceRequest(prefix, domain, defaultPort, options)
	if err != nil {
		return nil, err
	}
	deferred := logging.DeferredFrom(ctx)
	trace := r.captureTrace(ctx, deferred)
	base := logging.WithDeferred(logging.WithCapturedTrace(context.Background(), trace), deferred)
	ownedCtx, cancel := context.WithCancel(base)
	s := &ServiceQuery{resolver: r, ctx: ownedCtx, cancel: cancel, trace: trace, deferred: deferred, retired: make(chan struct{}), starting: true,
		resources: serviceResources{callback: callback}}
	if err := r.registerService(s); err != nil {
		cancel()
		if errors.Is(err, ErrResolverLimit) {
			r.logCapacity(deferred, trace, "resolve_service")
		}
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() {
		s.finish(ServiceResult{Err: ctx.Err()}, true, "service_cancel")
	})
	s.mu.Lock()
	s.resources.stop = stop
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		s.rejectInitial()
		return nil, err
	}
	child, err := r.submitServicePacket(ownedCtx, name, func(reply QueryResult) {
		s.receiveInitial(request, reply)
	})
	if err != nil {
		s.rejectInitial()
		return nil, err
	}
	s.acceptInitial(request, child)
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending {
		return s, nil
	}
	// An inline child may have raced a notifying cancellation. Returning
	// without a handle still promises that the winning callback has finished.
	<-s.retired
	return nil, nil
}

// Cancel settles this pending service operation if no completion has been
// claimed. A notifying cancellation calls the callback synchronously and
// supplies a cancellation error without endpoints. It never cancels another
// operation sharing a DNS exchange.
func (s *ServiceQuery) Cancel(notify bool) bool {
	if s == nil || s.resolver == nil {
		return false
	}
	return s.finish(ServiceResult{Err: context.Canceled}, notify, "service_cancel")
}

func (s *ServiceQuery) finish(result ServiceResult, notify bool, operation string) bool {
	s.resolver.mu.Lock()
	retire, claimed := s.claimEnd(result, notify, operation)
	s.resolver.mu.Unlock()
	if retire != nil {
		retire()
	}
	return claimed
}

// claimEnd arbitrates service completion. The resolver can claim every
// service under its own mutex before running any retirement callback.
func (s *ServiceQuery) claimEnd(result ServiceResult, notify bool, operation string) (func(), bool) {
	end := serviceCompletion{result: result, notify: notify, operation: operation}
	s.mu.Lock()
	if s.settled {
		s.mu.Unlock()
		return nil, false
	}
	s.settled = true
	if s.starting {
		// Close or cancellation may arrive while the first Submit runs. Its
		// acceptance is the service operation's callback boundary.
		s.earlyEnd = &end
		s.mu.Unlock()
		return nil, true
	}
	resources := s.takeResourcesLocked()
	s.mu.Unlock()
	return func() { s.retire(resources, &end) }, true
}

func (s *ServiceQuery) rejectInitial() {
	s.mu.Lock()
	s.starting, s.settled = false, true
	s.earlyReply, s.earlyEnd = nil, nil
	resources := s.takeResourcesLocked()
	s.mu.Unlock()
	s.retire(resources, nil)
}

func (s *ServiceQuery) acceptInitial(request serviceRequest, child *Query) {
	s.mu.Lock()
	s.starting = false
	if child != nil {
		s.pending = true
		s.resources.children = append(s.resources.children, child)
	}
	reply, end := s.earlyReply, s.earlyEnd
	s.earlyReply, s.earlyEnd = nil, nil
	if end != nil {
		resources := s.takeResourcesLocked()
		s.mu.Unlock()
		s.retire(resources, end)
		return
	}
	s.mu.Unlock()
	if reply != nil {
		s.resolveTargets(request, *reply)
	}
}

func (s *ServiceQuery) receiveInitial(request serviceRequest, reply QueryResult) {
	s.mu.Lock()
	if s.settled {
		s.mu.Unlock()
		return
	}
	if s.starting {
		s.earlyReply = &reply
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.resolveTargets(request, reply)
}

type serviceAggregation struct {
	plan      servicePlan
	outcomes  []serviceLookupOutcome
	remaining int
}

func (s *ServiceQuery) resolveTargets(request serviceRequest, reply QueryResult) {
	plan, err := planService(request.owner, request.base, request.baseOwner, request.defaultPort, request.options, reply)
	if err != nil {
		s.finish(ServiceResult{Err: err}, true, "service_complete")
		return
	}
	if len(plan.lookups) == 0 {
		s.finish(plan.result(nil), true, "service_complete")
		return
	}
	aggregate := &serviceAggregation{plan: plan, outcomes: make([]serviceLookupOutcome, len(plan.lookups)), remaining: len(plan.lookups)}
	for _, lookup := range plan.lookups {
		s.mu.Lock()
		settled := s.settled
		s.mu.Unlock()
		if settled {
			return
		}
		child, err := s.resolver.Submit(s.ctx, lookup.name, lookup.typ, func(reply QueryResult) {
			s.receiveLookup(aggregate, lookup, reply)
		})
		if err != nil {
			s.receiveLookup(aggregate, lookup, QueryResult{Err: err})
		}
		if child != nil {
			s.trackChild(child)
		}
	}
}

func (s *ServiceQuery) receiveLookup(aggregate *serviceAggregation, lookup serviceLookup, reply QueryResult) {
	outcome := resolveServiceAddresses(lookup, reply)
	s.mu.Lock()
	if s.settled {
		s.mu.Unlock()
		return
	}
	aggregate.outcomes[lookup.index] = outcome
	aggregate.remaining--
	complete := aggregate.remaining == 0
	s.mu.Unlock()
	if complete {
		s.finish(aggregate.plan.result(aggregate.outcomes), true, "service_complete")
	}
}

func (s *ServiceQuery) trackChild(child *Query) {
	s.mu.Lock()
	// Even if this child finished while Submit was returning its identity,
	// the service had pending work and returns its own identity.
	s.pending = true
	if !s.settled {
		s.resources.children = append(s.resources.children, child)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	child.Cancel(false)
}

func (s *ServiceQuery) takeResourcesLocked() serviceResources {
	resources := s.resources
	s.resources = serviceResources{}
	return resources
}

func (s *ServiceQuery) retire(resources serviceResources, end *serviceCompletion) {
	defer close(s.retired)
	defer s.resolver.releaseService(s)
	if resources.stop != nil {
		resources.stop()
	}
	s.cancel()
	for _, child := range resources.children {
		child.Cancel(false)
	}
	if end != nil {
		s.resolver.logService(s.deferred, s.trace, end.result, end.operation)
		if end.notify {
			resources.callback(end.result)
		}
	}
}

func prepareServiceRequest(prefix, domain string, port uint16, options ServiceOptions) (string, serviceRequest, error) {
	// The presentation form needs at most four bytes per encoded octet.
	// Check the prefix and validate the base before allocating concatenation.
	if len(prefix) < 2 || len(prefix) > 4*maxWireName || !servicePrefixHasDot(prefix) {
		return "", serviceRequest{}, fmt.Errorf("%w: service prefix requires a final unescaped dot", ErrInvalidName)
	}
	baseOwner, err := canonicalServiceOwner(domain)
	if err != nil {
		return "", serviceRequest{}, err
	}
	name := prefix + domain
	owner, err := canonicalServiceOwner(name)
	if err != nil {
		return "", serviceRequest{}, err
	}
	return name, serviceRequest{owner: owner, base: strings.Clone(domain), baseOwner: baseOwner, defaultPort: port, options: options}, nil
}

func servicePrefixHasDot(prefix string) bool {
	if !strings.HasSuffix(prefix, ".") {
		return false
	}
	unescaped := true
	for i := len(prefix) - 2; i >= 0 && prefix[i] == '\\'; i-- {
		unescaped = !unescaped
	}
	return unescaped
}

func canonicalServiceOwner(name string) (string, error) {
	var wire [packetHeaderSize + maxWireName + questionFieldsSize]byte
	size, err := WriteQuery(wire[:], 0, name, TypeSRV)
	if err != nil {
		return "", err
	}
	packet, err := ParsePacket(wire[:size])
	if err != nil {
		return "", err
	}
	return packet.Questions[0].Name, nil
}
