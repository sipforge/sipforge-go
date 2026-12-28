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

func TestDNSLocationPolicyStagesInlineAddressFamily(t *testing.T) {
	const host = "Next.Example."
	v4, v6 := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")
	var asked []dns.ServiceFamily
	var finishIPv6 func([]netip.Addr, error)
	stub := locationResolverStub{
		address: func(_ context.Context, name string, family dns.ServiceFamily, complete func([]netip.Addr, error)) error {
			if name != host {
				t.Fatalf("queried original hostname as %q", name)
			}
			asked = append(asked, family)
			if family == dns.ServiceIPv4 {
				reply := []netip.Addr{v4}
				complete(reply, nil)
				clear(reply)
			} else {
				finishIPv6 = complete
			}
			return nil
		},
	}
	var completed int
	if err := routing.ResolveDNS(t.Context(), stub, routing.Target{Host: host, Port: 5060, Transport: transport.TCP.Info()}, 2,
		func(candidates []routing.Candidate, err error) {
			completed++
			want := []routing.Candidate{
				{Name: host, Address: netip.AddrPortFrom(v4, 5060), Transport: transport.TCP},
				{Name: host, Address: netip.AddrPortFrom(v6, 5060), Transport: transport.TCP6},
			}
			if err != nil || !slices.Equal(candidates, want) {
				t.Fatalf("owned ordered candidates = %+v, error = %v", candidates, err)
			}
		}, nil); err != nil {
		t.Fatal(err)
	}
	if completed != 0 || !slices.Equal(asked, []dns.ServiceFamily{dns.ServiceIPv4, dns.ServiceIPv6}) || finishIPv6 == nil {
		t.Fatalf("before the deferred IPv6 result: callbacks = %d, families = %v", completed, asked)
	}
	finishIPv6([]netip.Addr{v6}, nil)
	if completed != 1 {
		t.Fatalf("completed %d times", completed)
	}
}

func TestDNSLocationPolicyClassifiesFailedAddressFamilies(t *testing.T) {
	for _, test := range []struct {
		name         string
		v4, v6, want error
	}{
		{"all NXDOMAIN", dns.RCodeNameError, dns.RCodeNameError, dns.RCodeNameError},
		{"NXDOMAIN with no data", dns.RCodeNameError, nil, dns.ErrNoAnswer},
		{"capacity with NXDOMAIN", dns.ErrResolverLimit, dns.RCodeNameError, dns.ErrResolverLimit},
		{"DNS failure and capacity", dns.ResponseCode(2), dns.ErrResolverLimit, dns.ErrResolverLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			stub := locationResolverStub{address: func(_ context.Context, _ string, family dns.ServiceFamily, complete func([]netip.Addr, error)) error {
				if family == dns.ServiceIPv4 {
					complete(nil, test.v4)
				} else if test.v6 != nil {
					return test.v6
				} else {
					complete(nil, nil)
				}
				return nil
			}}
			completed := 0
			if err := routing.ResolveDNS(t.Context(), stub, routing.Target{Host: "next.example", Port: 5070}, 2, func(candidates []routing.Candidate, err error) {
				completed++
				if candidates != nil || !errors.Is(err, test.want) {
					t.Fatalf("candidates = %v, error = %v, want %v", candidates, err, test.want)
				}
			}, nil); err != nil {
				t.Fatal(err)
			}
			if completed != 1 {
				t.Fatalf("completed %d times", completed)
			}
		})
	}
}

func TestDNSLocationPolicyFallsBackOnlyAfterInitialAbsence(t *testing.T) {
	for _, test := range []struct {
		name   string
		result dns.ServiceResult
		allows bool
	}{
		{"name error", dns.ServiceResult{Err: dns.RCodeNameError}, true},
		{"empty answer", dns.ServiceResult{Err: dns.ErrNoService}, true},
		{"initial timeout", dns.ServiceResult{Err: dns.ErrQueryTimeout}, true},
		{"referral", dns.ServiceResult{Err: dns.ErrServiceReferral}, false},
		{"sole root", dns.ServiceResult{Err: dns.ErrServiceUnavailable}, false},
		{"advertised timeout", dns.ServiceResult{Endpoints: []dns.ServiceEndpoint{}, Err: dns.ErrQueryTimeout}, false},
		{"local capacity", dns.ServiceResult{Err: dns.ErrResolverLimit}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const host = "Original.Example."
			endpointAddr := netip.MustParseAddr("2001:db8::8")
			observedFallback := false
			stub := locationResolverStub{
				service: func(_ context.Context, prefix, domain string, port uint16, opts dns.ServiceOptions, complete func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
					if prefix != "_sips._tcp." || domain != host || port != 5061 ||
						opts != (dns.ServiceOptions{Family: dns.ServiceIPv6, Fallback: dns.ServiceFallbackNone}) {
						t.Fatalf("secure service = %q %q %d %+v", prefix, domain, port, opts)
					}
					complete(test.result)
					return nil, nil
				},
				address: func(_ context.Context, name string, family dns.ServiceFamily, complete func([]netip.Addr, error)) error {
					if name != host || family != dns.ServiceIPv6 || !observedFallback {
						t.Fatalf("fallback address query = %q %v, transition = %t", name, family, observedFallback)
					}
					complete([]netip.Addr{endpointAddr}, nil)
					return nil
				},
			}
			completed := 0
			if err := routing.ResolveDNS(t.Context(), stub, routing.Target{Host: host, Transport: transport.TCP6.Info(), RequireSecure: true}, 4,
				func(candidates []routing.Candidate, err error) {
					completed++
					if !test.allows {
						if candidates != nil || !errors.Is(err, test.result.Err) {
							t.Fatalf("terminal result = %v, %v", candidates, err)
						}
						return
					}
					want := []routing.Candidate{{Name: host, Address: netip.AddrPortFrom(endpointAddr, 5061), Transport: transport.TLS6}}
					if err != nil || !slices.Equal(candidates, want) {
						t.Fatalf("fallback result = %v, %v", candidates, err)
					}
				}, func(err error) {
					if observedFallback || !errors.Is(err, test.result.Err) {
						t.Fatalf("wrong or duplicated fallback transition: %v", err)
					}
					observedFallback = true
				}); err != nil {
				t.Fatal(err)
			}
			if observedFallback != test.allows || completed != 1 {
				t.Fatalf("fallback = %t, callbacks = %d", observedFallback, completed)
			}
		})
	}
}

func TestDNSLocationPolicyCancellationStopsFallbackQueries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stub := locationResolverStub{service: func(_ context.Context, _, _ string, _ uint16, _ dns.ServiceOptions, complete func(dns.ServiceResult)) (*dns.ServiceQuery, error) {
		complete(dns.ServiceResult{Err: dns.RCodeNameError})
		return nil, nil
	}}
	if err := routing.ResolveDNS(ctx, stub, routing.Target{Host: "next.example"}, 2, func([]routing.Candidate, error) {
		t.Error("canceled path published a DNS outcome")
	}, func(error) { cancel() }); err != nil {
		t.Fatal(err)
	}
}
