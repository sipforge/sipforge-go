package dns

import (
	"context"
	"errors"
	"net/netip"
)

// ResolveAddressFamily submits an A or AAAA question for name. Family must be
// ServiceIPv4 or ServiceIPv6. A cache hit calls complete inline. Cold work
// follows the resolver's Submit completion and cancellation contract. A failed
// submission returns an error without calling complete. The callback receives
// owned addresses on success or a nil slice and a DNS error on failure.
func (r *Resolver) ResolveAddressFamily(ctx context.Context, name string, family ServiceFamily, complete func([]netip.Addr, error)) error {
	if ctx == nil || complete == nil {
		return errors.New("DNS address resolution requires a context and callback")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var typ Type
	switch family {
	case ServiceIPv4:
		typ = TypeA
	case ServiceIPv6:
		typ = TypeAAAA
	default:
		return errors.New("DNS address resolution requires one address family")
	}
	owner, err := canonicalServiceOwner(name)
	if err != nil {
		return err
	}
	_, err = r.Submit(ctx, name, typ, func(reply QueryResult) {
		if reply.Err != nil {
			complete(nil, reply.Err)
			return
		}
		// Resolver replies already satisfy the packet or cache size bounds.
		count := 1
		if reply.Packet != nil {
			count = max(count, len(reply.Packet.Answers))
		}
		addrs, err := reply.Packet.extractAddressFamily(make([]netip.Addr, count), owner, typ, true)
		complete(addrs, err)
	})
	return err
}

func (p *Packet) extractAddressFamily(dst []netip.Addr, owner string, typ Type, allowAlias bool) ([]netip.Addr, error) {
	if p == nil {
		return nil, ErrInvalidAnswer
	}
	// An explicitly inserted cached response may have a different original
	// question. Require the answer to match this lookup's owner and family.
	view := *p
	view.Questions = []Question{{Name: owner, Class: ClassIN, Type: typ}}
	for _, record := range view.Answers {
		if record.Type != typ && (!allowAlias || record.Type != TypeCNAME) {
			return nil, ErrInvalidAnswer
		}
	}
	result, err := view.extractAddresses(dst, typ == TypeAAAA)
	return result.Addresses, err
}
