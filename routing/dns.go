package routing

import (
	"context"
	"errors"
	"net/netip"
	"sync"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/transport"
)

// DNSResolver is the subset of [dns.Resolver] used for SIP location. Methods
// follow the same admission and callback contracts as the resolver. They use
// [dns.ErrResolverLimit] to report capacity exhaustion.
type DNSResolver interface {
	ResolveAddressFamily(context.Context, string, dns.ServiceFamily, func([]netip.Addr, error)) error
	ResolveService(context.Context, string, string, uint16, dns.ServiceOptions, func(dns.ServiceResult)) (*dns.ServiceQuery, error)
}

type configuredDNSLocation struct {
	ctx       context.Context
	resolver  DNSResolver
	host      string
	transport transport.Type
	ipv6Only  bool
	limit     int
	complete  func([]Candidate, error)
}

// ResolveDNS locates a SIP target with the configured DNS profile. Literals
// complete inline without using the resolver. Named targets with a port use
// address queries. Other names use SRV with the permitted address fallback.
// WebSocket service owners use _sip._ws for WS and _sips._ws for WSS.
// If fallback is nonnil, it observes the initial absence before fallback
// queries begin.
//
// An admission error invokes neither callback. On acceptance, complete receives
// an owned slice of up to limit candidates or the lookup error. The callbacks
// may run inline or later. Cancellation suppresses callbacks that have not
// begun, subject to a concurrent completion, so the caller also observes ctx.
func ResolveDNS(ctx context.Context, resolver DNSResolver, target Target, limit int, complete func([]Candidate, error), fallback func(error)) error {
	if ctx == nil || target.Host == "" || limit <= 0 || complete == nil || resolver == nil {
		return ErrInvalidLocation
	}
	if err := locationCancellation(ctx); err != nil {
		return err
	}
	if _, err := netip.ParseAddr(target.Host); err == nil {
		candidates, err := ResolvePlatform(ctx, target, limit, nil)
		if err != nil {
			return err
		}
		if ctx.Err() == nil {
			complete(candidates, nil)
		}
		return nil
	}
	kind, ipv6Only, err := locationTransport(target)
	if err != nil {
		return err
	}
	location := configuredDNSLocation{
		ctx: ctx, resolver: resolver, host: target.Host, transport: kind,
		ipv6Only: ipv6Only, limit: limit, complete: complete,
	}
	if target.Port != 0 {
		location.resolveAddresses(target.Port)
		return nil
	}
	location.resolveService(fallback)
	return nil
}

func (l configuredDNSLocation) resolveService(fallback func(error)) {
	if l.ctx.Err() != nil {
		return
	}
	prefix := "_sip._udp."
	switch l.transport {
	case transport.TCP:
		prefix = "_sip._tcp."
	case transport.TLS:
		prefix = "_sips._tcp."
	case transport.WS:
		prefix = "_sip._ws."
	case transport.WSS:
		prefix = "_sips._ws."
	}
	family := dns.ServiceDualStack
	if l.ipv6Only {
		family = dns.ServiceIPv6
	}
	defaultPort := l.transport.Info().DefaultPort
	options := dns.ServiceOptions{Family: family, Fallback: dns.ServiceFallbackNone}
	_, err := l.resolver.ResolveService(l.ctx, prefix, l.host, defaultPort, options, func(result dns.ServiceResult) {
		if l.ctx.Err() != nil {
			return
		}
		if configuredDNSFallback(result) {
			if fallback != nil {
				fallback(result.Err)
			}
			l.resolveAddresses(defaultPort)
			return
		}
		if result.Err != nil {
			l.publish(nil, result.Err)
			return
		}
		candidates := make([]Candidate, 0, min(l.limit, len(result.Endpoints)))
		for _, endpoint := range result.Endpoints {
			candidates = l.appendCandidates(candidates, endpoint)
			if len(candidates) == l.limit {
				break
			}
		}
		if len(candidates) == 0 {
			l.publish(nil, dns.ErrNoAnswer)
		} else {
			l.publish(candidates, nil)
		}
	})
	if err != nil {
		l.publish(nil, err)
	}
}

func configuredDNSFallback(result dns.ServiceResult) bool {
	if result.Endpoints != nil || errors.Is(result.Err, dns.ErrServiceReferral) || errors.Is(result.Err, dns.ErrServiceUnavailable) {
		return false
	}
	return errors.Is(result.Err, dns.RCodeNameError) || errors.Is(result.Err, dns.ErrNoService) || errors.Is(result.Err, dns.ErrQueryTimeout)
}

type configuredDNSFamilyResult struct {
	candidates []Candidate
	err        error
	ready      bool
}

func (l configuredDNSLocation) resolveAddresses(port uint16) {
	families := []dns.ServiceFamily{dns.ServiceIPv4, dns.ServiceIPv6}
	if l.ipv6Only {
		families = families[1:]
	}
	var mu sync.Mutex
	var results [2]configuredDNSFamilyResult
	remaining := len(families)
	receive := func(i int, addresses []netip.Addr, err error) {
		if l.ctx.Err() != nil {
			return
		}
		var candidates []Candidate
		if err == nil {
			candidates = make([]Candidate, 0, min(l.limit, len(addresses)))
			candidates = l.appendCandidates(candidates, dns.ServiceEndpoint{Target: l.host, Port: port, Addresses: addresses})
		}
		mu.Lock()
		if results[i].ready {
			mu.Unlock()
			return
		}
		results[i] = configuredDNSFamilyResult{candidates: candidates, err: err, ready: true}
		remaining--
		settled := remaining == 0
		mu.Unlock()
		if settled {
			l.completeAddresses(results[:len(families)])
		}
	}
	for i, family := range families {
		if l.ctx.Err() != nil {
			return
		}
		if err := l.resolver.ResolveAddressFamily(l.ctx, l.host, family, func(addresses []netip.Addr, err error) {
			receive(i, addresses, err)
		}); err != nil {
			receive(i, nil, err)
		}
	}
}

func (l configuredDNSLocation) completeAddresses(results []configuredDNSFamilyResult) {
	if l.ctx.Err() != nil {
		return
	}
	count := 0
	for _, result := range results {
		count += len(result.candidates)
	}
	if count == 0 {
		l.publish(nil, configuredDNSAddressError(results))
		return
	}
	candidates := make([]Candidate, 0, min(l.limit, count))
	for _, result := range results {
		n := min(l.limit-len(candidates), len(result.candidates))
		candidates = append(candidates, result.candidates[:n]...)
	}
	l.publish(candidates, nil)
}

func configuredDNSAddressError(results []configuredDNSFamilyResult) error {
	var nameError, firstOther error
	allNameErrors := true
	for _, result := range results {
		err := result.err
		if errors.Is(err, dns.ErrResolverLimit) {
			return err
		}
		if errors.Is(err, dns.RCodeNameError) {
			nameError = err
			continue
		}
		allNameErrors = false
		if firstOther == nil && err != nil && !errors.Is(err, dns.ErrNoAnswer) {
			firstOther = err
		}
	}
	if allNameErrors && nameError != nil {
		return nameError
	}
	if firstOther != nil {
		return firstOther
	}
	return dns.ErrNoAnswer
}

func (l configuredDNSLocation) appendCandidates(candidates []Candidate, endpoint dns.ServiceEndpoint) []Candidate {
	if endpoint.Target == "" || endpoint.Port == 0 {
		return candidates
	}
	for _, answer := range endpoint.Addresses {
		if len(candidates) == l.limit {
			break
		}
		addr := answer.Unmap()
		if !IsConcreteAddress(addr) || l.ipv6Only && !addr.Is6() {
			continue
		}
		candidate := locationCandidate(endpoint.Target, l.transport, addr, endpoint.Port)
		candidate.Priority, candidate.Weight = endpoint.Priority, endpoint.Weight
		candidates = append(candidates, candidate)
	}
	return candidates
}

func (l configuredDNSLocation) publish(candidates []Candidate, err error) {
	if l.ctx.Err() == nil {
		l.complete(candidates, err)
	}
}
