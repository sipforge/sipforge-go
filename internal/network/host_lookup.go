package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/sipforge/sipforge-go/internal/logging"
)

type hostLookup func(context.Context, string, string) ([]netip.Addr, error)

// lookupHost writes matching addresses in resolver order, up to len(dst).
// The returned endpoints have port zero. Errors leave the destination intact.
func lookupHost(ctx context.Context, host string, family addressFamily, dst []networkEndpoint, lookup hostLookup) (int, error) {
	if host == "" {
		return 0, errors.New("host lookup requires a host")
	}
	if len(dst) == 0 {
		return 0, errors.New("host lookup requires writable result storage")
	}
	var network string
	switch family {
	case familyAny:
		network = "ip"
	case familyIPv4:
		network = "ip4"
	case familyIPv6:
		network = "ip6"
	default:
		return 0, errors.New("invalid host lookup address family")
	}
	if err := Cancellation(ctx); err != nil {
		return 0, err
	}

	literal, parseErr := netip.ParseAddr(host)
	numeric := parseErr == nil
	if numeric && (family == familyAny || family.Matches(literal)) {
		dst[0] = networkEndpoint{addrPort: netip.AddrPortFrom(literal, 0)}
		return 1, nil
	}

	platform := lookup == nil
	if platform {
		lookup = net.DefaultResolver.LookupNetIP
	}
	addresses, err := lookup(ctx, network, host)
	if canceled := Cancellation(ctx); canceled != nil {
		return 0, canceled
	}
	if err != nil {
		return 0, fmt.Errorf("resolve host address: %w", err)
	}
	written := 0
	for _, addr := range addresses {
		if platform {
			addr = normalizePlatformHostAddress(network, numeric, addr)
		}
		if !addr.IsValid() || (family != familyAny && !family.Matches(addr)) {
			continue
		}
		dst[written] = networkEndpoint{addrPort: netip.AddrPortFrom(addr, 0)}
		written++
		if written == len(dst) {
			break
		}
	}
	if written == 0 {
		return 0, errors.New("host has no address in the selected family")
	}
	return written, nil
}

// Cancellation reports an application-supplied cause while keeping the standard
// cancellation or deadline error available to errors.Is.
func Cancellation(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	cause := context.Cause(ctx)
	// Preserve application causes without calling their methods while the
	// lookup still owns a pending endpoint operation.
	if cause == err { //nolint:errorlint // Deduplicate only the identical context error.
		return cause
	}
	return &logging.OwnedError{Primary: err, Secondary: cause}
}

// The platform resolver inherits net.IP's representation and IPv4
// classification for hostname results. Explicit numeric queries retain
// their typed answers so they can be checked against the requested family.
func normalizePlatformHostAddress(network string, numeric bool, addr netip.Addr) netip.Addr {
	if !numeric && (network == "ip" || network == "ip4") {
		return addr.Unmap()
	}
	return addr
}

// lookupEndpointHost adapts platform lookup to the endpoint parser.
func lookupEndpointHost(ctx context.Context, host string, family addressFamily) (netip.Addr, error) {
	var dst [1]networkEndpoint
	if _, err := lookupHost(ctx, host, family, dst[:], nil); err != nil {
		return netip.Addr{}, err
	}
	return dst[0].addrPort.Addr(), nil
}

// convertNetworkEndpoint copies same-family endpoints and uses host lookup
// only for cross-family conversion. The original port survives either path.
func convertNetworkEndpoint(ctx context.Context, source networkEndpoint, target addressFamily, lookup hostLookup) (networkEndpoint, error) {
	if (target != familyIPv4 && target != familyIPv6) || !source.addrPort.IsValid() {
		return networkEndpoint{}, errors.New("endpoint conversion requires a valid source and an explicit target family")
	}
	addr := source.addrPort.Addr()
	if target.Matches(addr) {
		return source, nil
	}
	var dst [1]networkEndpoint
	if _, err := lookupHost(ctx, addr.String(), target, dst[:], lookup); err != nil {
		return networkEndpoint{}, err
	}
	return networkEndpoint{addrPort: netip.AddrPortFrom(dst[0].addrPort.Addr(), source.addrPort.Port())}, nil
}

// loopbackInterface returns a local loopback source and the unchanged
// destination. It inspects interfaces without resolving a name or sending
// traffic.
func loopbackInterface(family addressFamily, destination netip.Addr) (source netip.Addr, peer netip.Addr, err error) {
	if !family.Matches(destination) || !destination.IsLoopback() {
		return netip.Addr{}, netip.Addr{}, errors.New("loopback query requires a matching-family loopback destination")
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, netip.Addr{}, fmt.Errorf("list local interfaces: %w", err)
	}
	const loopbackUp = net.FlagLoopback | net.FlagUp
	var addressErr error
	for _, iface := range interfaces {
		if iface.Flags&loopbackUp != loopbackUp {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			addressErr = err
			continue
		}
		for _, address := range addresses {
			addr := interfaceAddress(address)
			if family.Matches(addr) && addr.IsLoopback() {
				return addr, destination, nil
			}
		}
	}
	if addressErr != nil {
		return netip.Addr{}, netip.Addr{}, fmt.Errorf("list loopback interface addresses: %w", addressErr)
	}
	return netip.Addr{}, netip.Addr{}, errors.New("no local loopback address in the selected family")
}

func interfaceAddress(address net.Addr) netip.Addr {
	switch value := address.(type) {
	case *net.IPNet:
		addr, _ := netip.AddrFromSlice(value.IP)
		if _, bits := value.Mask.Size(); bits == 32 {
			return addr.Unmap()
		}
		return addr
	case *net.IPAddr:
		addr, _ := netip.AddrFromSlice(value.IP)
		return addr.Unmap().WithZone(value.Zone)
	default:
		return netip.Addr{}
	}
}
