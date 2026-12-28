package routing_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/dns"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/transport"
)

type locationResolverStub struct {
	address func(context.Context, string, dns.ServiceFamily, func([]netip.Addr, error)) error
	service func(context.Context, string, string, uint16, dns.ServiceOptions, func(dns.ServiceResult)) (*dns.ServiceQuery, error)
}

func (stub locationResolverStub) ResolveAddressFamily(ctx context.Context, host string, family dns.ServiceFamily, complete func([]netip.Addr, error)) error {
	if stub.address == nil {
		return errors.New("unexpected address lookup")
	}
	return stub.address(ctx, host, family, complete)
}

func (stub locationResolverStub) ResolveService(ctx context.Context, prefix, host string, port uint16, options dns.ServiceOptions, complete func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
	if stub.service == nil {
		return nil, errors.New("unexpected service lookup")
	}
	return stub.service(ctx, prefix, host, port, options, complete)
}

func TestResolveDNSExplicitPortUsesOnlyIPv6Addresses(t *testing.T) {
	const host = "Edge.Example."
	const port uint16 = 5071
	addr := netip.MustParseAddr("2001:db8::23")
	var families []dns.ServiceFamily
	var serviceCalls, fallbackCalls, completions int
	resolver := locationResolverStub{
		address: func(_ context.Context, name string, family dns.ServiceFamily, complete func([]netip.Addr, error)) error {
			if name != host {
				t.Errorf("queried host = %q, want %q", name, host)
			}
			families = append(families, family)
			addresses := []netip.Addr{addr}
			complete(addresses, nil)
			clear(addresses)
			return nil
		},
		service: func(context.Context, string, string, uint16, dns.ServiceOptions, func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
			serviceCalls++
			return nil, dns.ErrNoService
		},
	}
	target := routing.Target{Host: host, Port: port, Transport: transport.TCP6.Info(), RequireSecure: true}
	var candidates []routing.Candidate
	var resultErr error
	err := routing.ResolveDNS(t.Context(), resolver, target, 4, func(result []routing.Candidate, err error) {
		completions++
		candidates, resultErr = result, err
	}, func(error) {
		fallbackCalls++
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(families, []dns.ServiceFamily{dns.ServiceIPv6}) || serviceCalls != 0 || fallbackCalls != 0 {
		t.Fatalf("families = %v, service lookups = %d, fallbacks = %d", families, serviceCalls, fallbackCalls)
	}
	want := []routing.Candidate{{Name: host, Address: netip.AddrPortFrom(addr, port), Transport: transport.TLS6}}
	if completions != 1 || resultErr != nil || !slices.Equal(candidates, want) {
		t.Fatalf("completions = %d, candidates = %+v, error = %v, want %+v", completions, candidates, resultErr, want)
	}
}

func TestResolveLocationLiteralBypassesLookup(t *testing.T) {
	target := routing.Target{Host: "2001:db8::4", RequireSecure: true}
	want := []routing.Candidate{{Name: target.Host, Address: netip.MustParseAddrPort("[2001:db8::4]:5061"), Transport: transport.TLS6}}

	t.Run("platform", func(t *testing.T) {
		candidates, err := routing.ResolvePlatform(t.Context(), target, 2, func(context.Context, string, string) ([]netip.Addr, error) {
			t.Error("numeric target invoked platform lookup")
			return nil, errors.New("unexpected platform lookup")
		})
		if err != nil || !slices.Equal(candidates, want) {
			t.Fatalf("candidates = %+v, error = %v, want %+v", candidates, err, want)
		}
	})

	t.Run("configured DNS", func(t *testing.T) {
		resolver := locationResolverStub{
			address: func(context.Context, string, dns.ServiceFamily, func([]netip.Addr, error)) error {
				t.Error("numeric target invoked address lookup")
				return errors.New("unexpected address lookup")
			},
			service: func(context.Context, string, string, uint16, dns.ServiceOptions, func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
				t.Error("numeric target invoked service lookup")
				return nil, errors.New("unexpected service lookup")
			},
		}
		var completions int
		err := routing.ResolveDNS(t.Context(), resolver, target, 2, func(candidates []routing.Candidate, err error) {
			completions++
			if err != nil || !slices.Equal(candidates, want) {
				t.Errorf("candidates = %+v, error = %v, want %+v", candidates, err, want)
			}
		}, func(error) {
			t.Error("numeric target invoked fallback")
		})
		if err != nil || completions != 1 {
			t.Fatalf("admission error = %v, completions = %d, want one inline completion", err, completions)
		}
	})
}

func TestResolveDNSCancellationSuppressesResolverAndLateCompletion(t *testing.T) {
	target := routing.Target{Host: "edge.example.test", Port: 5060, Transport: transport.UDP6.Info()}
	t.Run("before admission", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		resolver := locationResolverStub{
			address: func(context.Context, string, dns.ServiceFamily, func([]netip.Addr, error)) error {
				t.Error("canceled lookup invoked resolver")
				return errors.New("unexpected address lookup")
			},
			service: func(context.Context, string, string, uint16, dns.ServiceOptions, func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
				t.Error("canceled lookup invoked resolver")
				return nil, errors.New("unexpected service lookup")
			},
		}
		err := routing.ResolveDNS(ctx, resolver, target, 2, func([]routing.Candidate, error) {
			t.Error("canceled admission invoked completion")
		}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("admission error = %v, want %v", err, context.Canceled)
		}
	})

	t.Run("late address result", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var deliver func([]netip.Addr, error)
		resolver := locationResolverStub{
			address: func(_ context.Context, _ string, _ dns.ServiceFamily, complete func([]netip.Addr, error)) error {
				deliver = complete
				return nil
			},
		}
		err := routing.ResolveDNS(ctx, resolver, target, 2, func([]routing.Candidate, error) {
			t.Error("a late address result crossed cancellation")
		}, nil)
		if err != nil || deliver == nil {
			t.Fatalf("admission error = %v, address lookup installed = %t", err, deliver != nil)
		}
		cancel()
		deliver([]netip.Addr{netip.MustParseAddr("2001:db8::4")}, nil)
	})
}
