package dns

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

const serviceTestOwner = "_test._udp.base.example.test"

func serviceTestRecord(target string, priority, weight, port uint16) Record {
	return Record{Name: serviceTestOwner, Type: TypeSRV, Class: ClassIN,
		SRV: SRVData{Target: target, Priority: priority, Weight: weight, Port: port}}
}

func TestServicePlanOrdersTargetsAndLooksUpOnlyMissingFamilies(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	aaaa := netip.MustParseAddr("2001:db8::1")
	packet := &Packet{
		Flags: FlagResponse,
		Answers: []Record{
			serviceTestRecord("Later.example.test", 20, 2, 5090),
			serviceTestRecord("First.example.test", 10, 4, 5060),
			serviceTestRecord("Second.example.test", 10, 1, 0),
		},
		Additionals: []Record{
			{Name: "first.example.test", Class: ClassIN, Type: TypeAAAA, Address: aaaa},
			{Name: "second.example.test", Class: ClassIN, Type: TypeAAAA, Address: aaaa},
			{Name: "second.example.test", Class: ClassIN, Type: TypeA, Address: a},
			{Name: "later.example.test", Class: ClassIN, Type: TypeA, Address: a},
		},
	}
	plan, err := planService(serviceTestOwner, "base.example.test", "base.example.test", 50, ServiceOptions{Family: ServiceDualStack}, QueryResult{Packet: packet})
	if err != nil {
		t.Fatal(err)
	}
	wantLookups := []serviceLookup{
		{index: 0, name: "First.example.test", owner: "First.example.test", typ: TypeA},
		{index: 1, name: "Later.example.test", owner: "Later.example.test", typ: TypeAAAA},
	}
	if !slices.Equal(plan.lookups, wantLookups) {
		t.Fatalf("lookups = %+v, want %+v", plan.lookups, wantLookups)
	}
	firstAddresses := []netip.Addr{a, a}
	result := plan.result([]serviceLookupOutcome{{addresses: firstAddresses}, {err: RCodeNameError}})
	clear(firstAddresses)
	clear(packet.Additionals)
	if result.Err != nil || len(result.Endpoints) != 3 {
		t.Fatalf("service result = %+v", result)
	}
	for i, want := range []ServiceEndpoint{
		{Target: "First.example.test", Priority: 10, Weight: 4, Port: 5060, Addresses: []netip.Addr{a, a, aaaa}},
		{Target: "Second.example.test", Priority: 10, Weight: 1, Port: 0, Addresses: []netip.Addr{a, aaaa}},
		{Target: "Later.example.test", Priority: 20, Weight: 2, Port: 5090, Addresses: []netip.Addr{a}},
	} {
		got := result.Endpoints[i]
		if got.Target != want.Target || got.Priority != want.Priority || got.Weight != want.Weight || got.Port != want.Port || !slices.Equal(got.Addresses, want.Addresses) {
			t.Fatalf("endpoint %d = %+v, want %+v", i, got, want)
		}
	}
}

func TestServicePlanFallsBackOnlyForEligibleInitialOutcomes(t *testing.T) {
	const base = "Base.example.test."
	const owner = "Base.example.test"
	ns := Record{Name: "example.test", Class: ClassIN, Type: TypeNS, Target: "ns.example.test"}
	soa := Record{Name: "example.test", Class: ClassIN, Type: 6}
	for _, candidate := range []struct {
		name       string
		options    ServiceOptions
		authority  []Record
		initialErr error
		wantErr    error
		lookups    []Type
	}{
		{name: "default empty", lookups: []Type{TypeA}},
		{name: "nondefault no fallback", options: ServiceOptions{Family: ServiceIPv6}, wantErr: ErrNoService},
		{name: "referral blocks fallback", options: ServiceOptions{Fallback: ServiceFallbackIPv6}, authority: []Record{ns}, wantErr: ErrNoService},
		{name: "SOA marks empty authoritative result", authority: []Record{ns, soa}, lookups: []Type{TypeA}},
		{name: "default name error", initialErr: RCodeNameError, wantErr: RCodeNameError},
		{name: "explicit dual for name error", options: ServiceOptions{Fallback: ServiceFallbackDualStack}, initialErr: RCodeNameError, lookups: []Type{TypeA, TypeAAAA}},
		{name: "timeout blocks fallback", options: ServiceOptions{Fallback: ServiceFallbackIPv4}, initialErr: ErrQueryTimeout, wantErr: ErrQueryTimeout},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			packet := &Packet{Flags: FlagResponse, Authorities: candidate.authority}
			plan, err := planService(serviceTestOwner, base, owner, 5080, candidate.options, QueryResult{Packet: packet, Err: candidate.initialErr})
			if !errors.Is(err, candidate.wantErr) || len(plan.lookups) != len(candidate.lookups) {
				t.Fatalf("lookups = %+v, err %v, want families %v and error %v", plan.lookups, err, candidate.lookups, candidate.wantErr)
			}
			for i, typ := range candidate.lookups {
				if got := plan.lookups[i]; got != (serviceLookup{index: i, name: base, owner: owner, typ: typ, allowAlias: true}) {
					t.Fatalf("fallback lookup %d = %+v", i, got)
				}
			}
		})
	}
	root := &Packet{Flags: FlagResponse, Answers: []Record{serviceTestRecord("", 0, 0, 0)}}
	if _, err := planService(serviceTestOwner, base, owner, 5080, ServiceOptions{Fallback: ServiceFallbackDualStack}, QueryResult{Packet: root}); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("sole root = %v", err)
	}
	wrong := &Packet{Flags: FlagResponse, Answers: []Record{{Name: serviceTestOwner, Type: TypeA, Class: ClassIN}}}
	if _, err := planService(serviceTestOwner, base, owner, 5080, ServiceOptions{Fallback: ServiceFallbackDualStack}, QueryResult{Packet: wrong}); !errors.Is(err, ErrInvalidServiceAnswer) {
		t.Fatalf("incompatible nonempty answer = %v", err)
	}
}

func TestResolveServiceAddressesAllowsAliasesOnlyInFallback(t *testing.T) {
	const owner = "service.example.test"
	address := netip.MustParseAddr("192.0.2.12")
	packet := &Packet{Flags: FlagResponse, Answers: []Record{
		{Name: owner, Type: TypeCNAME, Class: ClassIN, Target: "Last.example.test"},
		{Name: "last.example.test", Type: TypeA, Class: ClassIN, Address: address},
	}}
	lookup := serviceLookup{owner: owner, typ: TypeA}
	if got := resolveServiceAddresses(lookup, QueryResult{Packet: packet}); !errors.Is(got.err, ErrInvalidServiceAnswer) {
		t.Fatalf("advertised target used alias: %+v", got)
	}
	lookup.allowAlias = true
	if got := resolveServiceAddresses(lookup, QueryResult{Packet: packet}); got.err != nil || !slices.Equal(got.addresses, []netip.Addr{address}) {
		t.Fatalf("fallback alias resolution = %+v", got)
	}
	lookup.typ = TypeAAAA
	if got := resolveServiceAddresses(lookup, QueryResult{Packet: packet}); !errors.Is(got.err, ErrInvalidServiceAnswer) {
		t.Fatalf("IPv6 fallback used IPv4 data: %+v", got)
	}
}

func TestServicePlanBoundsAndFirstFailure(t *testing.T) {
	const a, b = "a.example.test", "b.example.test"
	packet := &Packet{Flags: FlagResponse, Answers: []Record{serviceTestRecord(b, 10, 0, 5081), serviceTestRecord(a, 5, 0, 5080)}}
	plan, err := planService(serviceTestOwner, "base.example.test", "base.example.test", 50, ServiceOptions{}, QueryResult{Packet: packet})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.result([]serviceLookupOutcome{{err: RCodeNameError}, {err: ErrQueryTimeout}}); got.Endpoints == nil || len(got.Endpoints) != 0 || !errors.Is(got.Err, RCodeNameError) {
		t.Fatalf("all-targets failure = %+v", got)
	}
	ipv4 := netip.MustParseAddr("192.0.2.10")
	ipv6 := netip.MustParseAddr("2001:db8::10")
	for range maxServiceTargetAddresses {
		packet.Additionals = append(packet.Additionals, Record{Name: a, Type: TypeA, Class: ClassIN, Address: ipv4})
	}
	plan, err = planService(serviceTestOwner, "base.example.test", "base.example.test", 50, ServiceOptions{Family: ServiceDualStack}, QueryResult{Packet: packet})
	if err != nil || len(plan.lookups) != 3 || plan.lookups[0].owner != a || plan.lookups[0].typ != TypeAAAA {
		t.Fatalf("dual-stack plan = %+v, %v", plan, err)
	}
	if got := plan.result([]serviceLookupOutcome{{addresses: []netip.Addr{ipv6}}, {err: RCodeNameError}, {err: ErrQueryTimeout}}); !errors.Is(got.Err, ErrResolverLimit) {
		t.Fatalf("combined address count was truncated: %+v", got)
	}
	packet.Additionals = append(packet.Additionals, packet.Additionals[0])
	if _, err := planService(serviceTestOwner, "base.example.test", "base.example.test", 50, ServiceOptions{}, QueryResult{Packet: packet}); !errors.Is(err, ErrResolverLimit) {
		t.Fatalf("too many Additional addresses = %v", err)
	}
	packet.Answers, packet.Additionals = nil, nil
	for range maxServiceTargets + 1 {
		packet.Answers = append(packet.Answers, serviceTestRecord(a, 0, 0, 5080))
	}
	if _, err := planService(serviceTestOwner, "base.example.test", "base.example.test", 50, ServiceOptions{}, QueryResult{Packet: packet}); !errors.Is(err, ErrResolverLimit) {
		t.Fatalf("too many advertised targets = %v", err)
	}
	address := Record{Name: a, Type: TypeA, Class: ClassIN, Address: ipv4}
	reply := QueryResult{Packet: &Packet{Flags: FlagResponse, Answers: slices.Repeat([]Record{address}, maxServiceTargetAddresses+1)}}
	lookup := serviceLookup{owner: a, typ: TypeA}
	if got := resolveServiceAddresses(lookup, reply); got.addresses != nil || !errors.Is(got.err, ErrResolverLimit) {
		t.Fatalf("too many addresses in advertised target reply = %+v", got)
	}
}

func TestServicePlanReservesInitialExchangeCapacity(t *testing.T) {
	const base = "base.example.test"
	const initialExchanges = 1
	const families = 2
	packet := &Packet{Flags: FlagResponse}
	for i := range maxServiceTargets {
		name := fmt.Sprintf("target%d.example.test", i)
		packet.Answers = append(packet.Answers, serviceTestRecord(name, 0, 0, 5080))
	}
	opts := ServiceOptions{Family: ServiceDualStack}
	plan, err := planService(serviceTestOwner, base, base, 50, opts, QueryResult{Packet: packet})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.targets) != maxServiceTargets || len(plan.lookups) != families*maxServiceTargets {
		t.Fatalf("got %d targets and %d lookups at the service target limit", len(plan.targets), len(plan.lookups))
	}
	if len(plan.lookups)+initialExchanges > maxResolverExchanges || len(plan.lookups)+families+initialExchanges <= maxResolverExchanges {
		t.Fatalf("%d child lookups with %d active initial exchange must fit exactly %d complete targets under capacity %d", len(plan.lookups), initialExchanges, maxServiceTargets, maxResolverExchanges)
	}
	for i, record := range packet.Answers {
		for j, typ := range [...]Type{TypeA, TypeAAAA} {
			index := families*i + j
			got := plan.lookups[index]
			if got.index != index || got.name != record.SRV.Target || got.typ != typ {
				t.Fatalf("lookup %d = %+v, want %s %v", index, got, record.SRV.Target, typ)
			}
		}
	}
	packet.Answers = append(packet.Answers, serviceTestRecord("extra.example.test", 0, 0, 5080))
	if _, err := planService(serviceTestOwner, base, base, 50, opts, QueryResult{Packet: packet}); !errors.Is(err, ErrResolverLimit) {
		t.Fatalf("one target beyond the dual-stack capacity returned %v", err)
	}
}

func TestServicePlanReturnsLocalCapacityErrorWithUsableAddresses(t *testing.T) {
	const base = "base.example.test"
	packet := &Packet{Flags: FlagResponse, Answers: []Record{
		serviceTestRecord("later.example.test", 10, 0, 5080),
		serviceTestRecord("first.example.test", 5, 0, 5080),
	}}
	plan, err := planService(serviceTestOwner, base, base, 50, ServiceOptions{Family: ServiceDualStack}, QueryResult{Packet: packet})
	if err != nil {
		t.Fatal(err)
	}
	firstLimit := fmt.Errorf("IPv4 child admission: %w", ErrResolverLimit)
	secondLimit := fmt.Errorf("IPv6 child admission: %w", ErrResolverLimit)
	address := netip.MustParseAddr("192.0.2.10")
	outcomes := []serviceLookupOutcome{
		resolveServiceAddresses(plan.lookups[0], QueryResult{Err: RCodeNameError}),
		resolveServiceAddresses(plan.lookups[1], QueryResult{Err: secondLimit}),
		{addresses: []netip.Addr{address}},
		{err: ErrQueryTimeout},
	}
	if got := plan.result(outcomes); got.Err != secondLimit || got.Endpoints != nil { //nolint:errorlint // The plan must retain the selected child error instance.
		t.Fatalf("local capacity loss with usable addresses = %+v", got)
	}
	outcomes[0] = resolveServiceAddresses(plan.lookups[0], QueryResult{Err: firstLimit})
	if got := plan.result(outcomes); got.Err != firstLimit || got.Endpoints != nil { //nolint:errorlint // The plan must retain the selected child error instance.
		t.Fatalf("multiple local capacity failures = %+v, want first error %v", got, firstLimit)
	}
}
