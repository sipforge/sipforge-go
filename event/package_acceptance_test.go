package event_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func newEventEndpoint(t *testing.T, limits sipforge.EndpointLimits) *sipforge.Endpoint {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true,
		Limits:             limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	return endpoint
}

func newEventService(t *testing.T, endpoint *sipforge.Endpoint, options event.ServiceOptions) *event.Service {
	t.Helper()
	service, err := event.NewService(endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func registerEventPackage(t *testing.T, service *event.Service, pkg event.Package) {
	t.Helper()
	if err := service.RegisterPackage(pkg); err != nil {
		t.Fatalf("register package %q: %v", pkg.Name, err)
	}
}

func requireEventPackage(t *testing.T, got event.Package, want event.Package) {
	t.Helper()
	if got.Name != want.Name || got.DefaultExpires != want.DefaultExpires || got.Notifier != want.Notifier ||
		!slices.Equal(got.MediaTypes, want.MediaTypes) {
		t.Fatalf("package = %+v, want %+v", got, want)
	}
}

func eventListValues(t *testing.T, row sip.Header) []string {
	t.Helper()
	values, ok := row.ListValues()
	if !ok {
		t.Fatalf("header %s is not a typed list", row.WireName())
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = string(value)
	}
	return out
}

func TestEventRegistryOwnsPackageValuesAndRejectsCaseVariant(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	if packages, allow := service.Packages(), service.AllowEvents(); len(packages) != 0 || len(allow) != 0 {
		t.Fatalf("new registry = %+v, Allow-Events = %q", packages, allow)
	}

	first := event.Package{
		Name:           "example",
		DefaultExpires: 90,
		MediaTypes:     []string{"application/example+xml", "application/example+json"},
		Notifier:       true,
	}
	wantFirst := first
	wantFirst.MediaTypes = slices.Clone(first.MediaTypes)
	second := event.Package{
		Name: "other", DefaultExpires: 135, MediaTypes: []string{"text/plain"}, Notifier: true,
	}
	consumer := event.Package{
		Name: "subscriber-only", DefaultExpires: 40, MediaTypes: []string{"application/consumer+json"},
	}
	registerEventPackage(t, service, first)
	registerEventPackage(t, service, second)
	registerEventPackage(t, service, consumer)

	first.Name = "changed"
	first.DefaultExpires = 1
	first.MediaTypes[0] = "text/changed"
	if err := service.RegisterPackage(event.Package{
		Name: "Example", DefaultExpires: 5, MediaTypes: []string{"text/rejected"}, Notifier: true,
	}); err == nil {
		t.Fatal("duplicate case variant was accepted")
	}

	owned, ok := service.Package("eXample")
	if !ok {
		t.Fatal("case-insensitive lookup missed registered package")
	}
	requireEventPackage(t, owned, wantFirst)
	owned.MediaTypes[1] = "text/mutated"
	snapshot := service.Packages()
	if len(snapshot) != 3 {
		t.Fatalf("packages = %+v, want three", snapshot)
	}
	for i, want := range []event.Package{wantFirst, second, consumer} {
		requireEventPackage(t, snapshot[i], want)
	}
	snapshot[0].MediaTypes[0] = "text/mutated"
	snapshot[1] = event.Package{}
	fresh := service.Packages()
	requireEventPackage(t, fresh[0], wantFirst)
	requireEventPackage(t, fresh[1], second)
	if allow := service.AllowEvents(); !slices.Equal(allow, []string{"example", "other"}) {
		t.Fatalf("Allow-Events = %q, want notifier packages only", allow)
	}
	capability, ok := endpoint.Capability(sip.HeaderAccept)
	if !ok {
		t.Fatal("endpoint Accept capability is absent")
	}
	wantTypes := []string{"application/example+xml", "application/example+json", "text/plain", "application/consumer+json"}
	if got := eventListValues(t, capability); !slices.Equal(got, wantTypes) {
		t.Fatalf("endpoint Accept = %q, want %q", got, wantTypes)
	}
}

func TestEventRegistryCapacityRejectsWholeRegistration(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{CapabilityItems: 2})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	before := event.Package{
		Name: "registered", DefaultExpires: 90, MediaTypes: []string{"text/plain"}, Notifier: true,
	}
	registerEventPackage(t, service, before)

	err := service.RegisterPackage(event.Package{
		Name: "too-many", MediaTypes: []string{"application/xml", "application/json"}, Notifier: true,
	})
	if !errors.Is(err, sipforge.ErrEndpointCapacity) {
		t.Fatalf("over-capacity registration = %v, want ErrEndpointCapacity", err)
	}
	if _, ok := service.Package("too-many"); ok {
		t.Fatal("rejected package was visible")
	}
	if got := service.AllowEvents(); !slices.Equal(got, []string{"registered"}) {
		t.Fatalf("Allow-Events after rejected registration = %q", got)
	}
	capability, ok := endpoint.Capability(sip.HeaderAccept)
	if !ok || !slices.Equal(eventListValues(t, capability), []string{"text/plain"}) {
		t.Fatalf("Accept capability after rejected registration = %q", capability.Value())
	}

	registerEventPackage(t, service, event.Package{Name: "fits", DefaultExpires: 42, MediaTypes: []string{"application/xml"}})
}

func TestEventRegistryConcurrentCaseVariantsHaveOneWinner(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	start := make(chan struct{})
	type outcome struct {
		pkg event.Package
		err error
	}
	outcomes := make(chan outcome, 8)
	var group sync.WaitGroup
	for i, token := range []string{"event", "Event", "eVent", "EVent", "evEnt", "EveNt", "evenT", "EVENT"} {
		group.Go(func() {
			<-start
			pkg := event.Package{Name: token, DefaultExpires: uint32(60 + i), MediaTypes: []string{"application/json"}}
			outcomes <- outcome{pkg: pkg, err: service.RegisterPackage(pkg)}
		})
	}
	close(start)
	group.Wait()
	close(outcomes)
	var winner event.Package
	for result := range outcomes {
		if result.err != nil {
			continue
		}
		if winner.Name != "" {
			t.Fatalf("multiple case variants were registered: %q and %q", winner.Name, result.pkg.Name)
		}
		winner = result.pkg
	}
	if winner.Name == "" {
		t.Fatal("no case variant registered")
	}
	got, ok := service.Package("event")
	if !ok {
		t.Fatal("winner missing from registry")
	}
	requireEventPackage(t, got, winner)
}

func requireEventParameters(t *testing.T, got []sip.HeaderParameter, want ...sip.HeaderParameter) {
	t.Helper()
	if !slices.EqualFunc(got, want, func(l, r sip.HeaderParameter) bool {
		return bytes.Equal(l.Name, r.Name) && l.HasValue == r.HasValue && bytes.Equal(l.Value, r.Value)
	}) {
		t.Fatalf("parameters = %+v, want %+v", got, want)
	}
}

func TestEventTypedCompactFieldClonesLexicalIdentity(t *testing.T) {
	wire := []byte("Presence.Watch;id=Opaque7;flag;Extension=\"x;y\"")
	row, consumed, err := sip.ParseHeaderValue([]byte("o"), wire)
	if err != nil || consumed != len(wire) || row.Type() != sip.HeaderEvent {
		t.Fatalf("parse compact Event = %v, %d, %v", row.Type(), consumed, err)
	}
	clone := row.Clone()
	copy(wire, strings.Repeat("x", len(wire)))
	got, ok := clone.Event()
	if !ok || string(got.Name) != "Presence.Watch" || string(got.ID) != "Opaque7" {
		t.Fatalf("event snapshot = %+v, present=%t", got, ok)
	}
	wantParams := []sip.HeaderParameter{
		{Name: []byte("flag")},
		{Name: []byte("Extension"), Value: []byte(`"x;y"`), HasValue: true},
	}
	requireEventParameters(t, got.Parameters, wantParams...)

	dst := make([]byte, 256)
	n, err := clone.WriteToBufferWithOptions(dst, sip.HeaderWriteOptions{CompactNames: true})
	if err != nil || !bytes.HasPrefix(dst[:n], []byte("o:")) {
		t.Fatalf("compact Event = %q, %v", dst[:n], err)
	}
	envelope := append([]byte("SUBSCRIBE sip:peer@example.test SIP/2.0\r\n"), dst[:n]...)
	envelope = append(envelope, "\r\nContent-Length: 0\r\n\r\n"...)
	message, err := sip.Parse(envelope)
	if err != nil {
		t.Fatal(err)
	}
	_, roundTrip, found := message.FindHeaderByType(sip.HeaderEvent, 0)
	value, ok := roundTrip.Event()
	if !found || !ok || !bytes.Equal(value.Name, got.Name) || !bytes.Equal(value.ID, got.ID) {
		t.Fatalf("message round-trip = %+v, found=%t", value, found)
	}
	requireEventParameters(t, value.Parameters, wantParams...)
}

func TestSubscriptionStateTypedZeroAndOmission(t *testing.T) {
	value := []byte("terminated;reason=probation;expires=0;Retry-After=0;note=\"soon\"")
	row, consumed, err := sip.ParseHeaderValue([]byte("Subscription-State"), value)
	if err != nil || consumed != len(value) || row.Type() != sip.HeaderSubscriptionState {
		t.Fatalf("parse Subscription-State = %v, %d, %v", row.Type(), consumed, err)
	}
	owned := row.Clone()
	clear(value)
	assert := func(row sip.Header) {
		t.Helper()
		got, ok := row.SubscriptionState()
		if !ok || string(got.State) != "terminated" || string(got.Reason) != "probation" ||
			!got.HasExpires || got.Expires != 0 || !got.HasRetryAfter || got.RetryAfter != 0 {
			t.Fatalf("Subscription-State snapshot = %+v, present=%t", got, ok)
		}
		requireEventParameters(t, got.Parameters, sip.HeaderParameter{
			Name: []byte("note"), Value: []byte(`"soon"`), HasValue: true,
		})
	}
	assert(owned)
	out := make([]byte, 256)
	n, err := owned.WriteToBuffer(out)
	if err != nil {
		t.Fatal(err)
	}
	envelope := append([]byte("NOTIFY sip:peer@example.test SIP/2.0\r\n"), out[:n]...)
	envelope = append(envelope, "\r\nContent-Length: 0\r\n\r\n"...)
	message, err := sip.Parse(envelope)
	if err != nil {
		t.Fatal(err)
	}
	_, roundTrip, ok := message.FindHeaderByType(sip.HeaderSubscriptionState, 0)
	if !ok {
		t.Fatal("round-trip Subscription-State missing")
	}
	assert(roundTrip)

	omitted, _, err := sip.ParseHeaderValue([]byte("Subscription-State"), []byte("active;flag"))
	got, parsed := omitted.SubscriptionState()
	if err != nil || !parsed || got.HasExpires || got.HasRetryAfter || got.Reason != nil {
		t.Fatalf("omitted named parameters = %+v, %v", got, err)
	}
	requireEventParameters(t, got.Parameters, sip.HeaderParameter{Name: []byte("flag")})
}
