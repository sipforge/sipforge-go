package dns

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
)

const (
	// The initial SRV exchange can retain one slot while child lookups start.
	maxServiceTargets         = (maxResolverExchanges - 1) / 2
	maxServiceTargetAddresses = 64
)

var errServiceAddressLimit = fmt.Errorf("%w: too many addresses for a DNS service target", ErrResolverLimit)

type servicePlan struct {
	targets []serviceTargetPlan
	lookups []serviceLookup
}

type serviceTargetPlan struct {
	endpoint ServiceEndpoint
	families [2]serviceAddressPlan // A before AAAA.
}

type serviceAddressPlan struct {
	addresses []netip.Addr
	lookup    int // One-based index into servicePlan.lookups, or zero.
}

type serviceLookup struct {
	index      int
	name       string
	owner      string
	typ        Type
	allowAlias bool
}

type serviceLookupOutcome struct {
	addresses []netip.Addr
	err       error
}

func planService(owner, base, baseOwner string, defaultPort uint16, opts ServiceOptions, reply QueryResult) (servicePlan, error) {
	if reply.Err != nil {
		if errors.Is(reply.Err, RCodeNameError) {
			if family, ok := serviceFallbackFamily(opts, true); ok {
				return planServiceFallback(base, baseOwner, defaultPort, family), nil
			}
		}
		return servicePlan{}, reply.Err
	}
	packet := reply.Packet
	if !completeCacheResponse(packet) || packet.Flags&0x000f != 0 {
		return servicePlan{}, ErrInvalidServiceAnswer
	}
	if len(packet.Answers) == 0 {
		if serviceReferral(packet.Authorities) {
			return servicePlan{}, ErrServiceReferral
		}
		if family, ok := serviceFallbackFamily(opts, false); ok {
			return planServiceFallback(base, baseOwner, defaultPort, family), nil
		}
		return servicePlan{}, ErrNoService
	}
	var plan servicePlan
	roots := 0
	for _, record := range packet.Answers {
		if record.Class != ClassIN || record.Type != TypeSRV || !sameAnswerName(record.Name, owner) {
			continue
		}
		if len(plan.targets)+roots >= maxServiceTargets {
			return servicePlan{}, ErrResolverLimit
		}
		if record.SRV.Target == "" {
			roots++
			continue
		}
		plan.targets = append(plan.targets, serviceTargetPlan{endpoint: ServiceEndpoint{
			Target: record.SRV.Target, Port: record.SRV.Port, Priority: record.SRV.Priority, Weight: record.SRV.Weight,
		}})
	}
	if len(plan.targets) == 0 {
		if roots == 1 {
			return servicePlan{}, ErrServiceUnavailable
		}
		return servicePlan{}, ErrInvalidServiceAnswer
	}
	slices.SortStableFunc(plan.targets, func(a, b serviceTargetPlan) int {
		return cmp.Compare(a.endpoint.Priority, b.endpoint.Priority)
	})
	for i := range plan.targets {
		target := &plan.targets[i]
		name := target.endpoint.Target
		if err := target.useAdditional(packet.Additionals, opts.Family); err != nil {
			return servicePlan{}, err
		}
		plan.addLookups(target, opts.Family, name, name, false)
	}
	return plan, nil
}

func serviceFallbackFamily(opts ServiceOptions, nameError bool) (ServiceFamily, bool) {
	switch opts.Fallback {
	case ServiceFallbackIPv4:
		return ServiceIPv4, true
	case ServiceFallbackIPv6:
		return ServiceIPv6, true
	case ServiceFallbackDualStack:
		return ServiceDualStack, true
	default:
		return ServiceIPv4, !nameError && opts == (ServiceOptions{})
	}
}

func serviceReferral(records []Record) bool {
	const typeSOA Type = 6
	hasNS := false
	for _, record := range records {
		if record.Class != ClassIN {
			continue
		}
		if record.Type == typeSOA {
			return false
		}
		hasNS = hasNS || record.Type == TypeNS
	}
	return hasNS
}

func planServiceFallback(name, owner string, port uint16, family ServiceFamily) servicePlan {
	plan := servicePlan{targets: []serviceTargetPlan{{endpoint: ServiceEndpoint{Target: owner, Port: port}}}}
	plan.addLookups(&plan.targets[0], family, name, owner, true)
	return plan
}

func (p *servicePlan) addLookups(target *serviceTargetPlan, family ServiceFamily, name, owner string, allowAlias bool) {
	for i, typ := range [...]Type{TypeA, TypeAAAA} {
		if !serviceUsesFamily(family, typ) || len(target.families[i].addresses) != 0 {
			continue
		}
		index := len(p.lookups)
		target.families[i].lookup = index + 1
		p.lookups = append(p.lookups, serviceLookup{index: index, name: name, owner: owner, typ: typ, allowAlias: allowAlias})
	}
}

func (target *serviceTargetPlan) useAdditional(records []Record, family ServiceFamily) error {
	count := 0
	for _, record := range records {
		if record.Class != ClassIN || !serviceUsesFamily(family, record.Type) || !sameAnswerName(record.Name, target.endpoint.Target) {
			continue
		}
		var i int
		switch {
		case record.Type == TypeA && record.Address.Is4():
			i = 0
		case record.Type == TypeAAAA && record.Address.Is6() && record.Address.Zone() == "":
			i = 1
		default:
			continue
		}
		if count == maxServiceTargetAddresses {
			return errServiceAddressLimit
		}
		target.families[i].addresses = append(target.families[i].addresses, record.Address)
		count++
	}
	return nil
}

func serviceUsesFamily(family ServiceFamily, typ Type) bool {
	return typ == TypeA && (family == ServiceIPv4 || family == ServiceDualStack) ||
		typ == TypeAAAA && (family == ServiceIPv6 || family == ServiceDualStack)
}

func resolveServiceAddresses(lookup serviceLookup, reply QueryResult) serviceLookupOutcome {
	if reply.Err != nil {
		return serviceLookupOutcome{err: reply.Err}
	}
	var storage [maxServiceTargetAddresses + 1]netip.Addr
	addresses, err := reply.Packet.extractAddressFamily(storage[:], lookup.owner, lookup.typ, lookup.allowAlias)
	if errors.Is(err, ErrInvalidAnswer) {
		return serviceLookupOutcome{err: ErrInvalidServiceAnswer}
	}
	if err != nil {
		return serviceLookupOutcome{err: err}
	}
	if len(addresses) > maxServiceTargetAddresses {
		return serviceLookupOutcome{err: errServiceAddressLimit}
	}
	return serviceLookupOutcome{addresses: slices.Clone(addresses)}
}

func (p servicePlan) result(outcomes []serviceLookupOutcome) ServiceResult {
	if len(outcomes) != len(p.lookups) {
		return ServiceResult{Err: ErrInvalidServiceAnswer}
	}
	endpoints := make([]ServiceEndpoint, 0, len(p.targets))
	var firstErr error
	for _, target := range p.targets {
		endpoint := target.endpoint
		for _, family := range target.families {
			addresses := family.addresses
			if family.lookup != 0 {
				outcome := outcomes[family.lookup-1]
				if errors.Is(outcome.err, ErrResolverLimit) {
					return ServiceResult{Err: outcome.err}
				}
				if outcome.err != nil && firstErr == nil {
					firstErr = outcome.err
				}
				addresses = outcome.addresses
			}
			if len(addresses) > maxServiceTargetAddresses-len(endpoint.Addresses) {
				return ServiceResult{Err: errServiceAddressLimit}
			}
			endpoint.Addresses = append(endpoint.Addresses, addresses...)
		}
		if len(endpoint.Addresses) != 0 {
			endpoints = append(endpoints, endpoint)
		}
	}
	if len(endpoints) != 0 {
		return ServiceResult{Endpoints: endpoints}
	}
	if firstErr == nil {
		firstErr = ErrNoAnswer
	}
	return ServiceResult{Endpoints: endpoints, Err: firstErr}
}
