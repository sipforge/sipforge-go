package event

import (
	"errors"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegisterPackagePublishesAcceptAtomically(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		Limits: sipforge.EndpointLimits{CapabilityItems: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := NewService(endpoint, ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}

	first := Package{
		Name: "sample", DefaultExpires: 90, Notifier: true,
		MediaTypes: []string{`application/example;p="a,b"`, "application/*"},
	}
	if err := service.RegisterPackage(first); err != nil {
		t.Fatal(err)
	}
	first.MediaTypes[0] = "text/plain"

	if err := service.RegisterPackage(Package{Name: "overflow", Notifier: true, MediaTypes: []string{"text/plain"}}); !errors.Is(err, sipforge.ErrEndpointCapacity) {
		t.Fatalf("overflow registration = %v", err)
	}
	packages := service.Packages()
	if len(packages) != 1 || packages[0].Name != "sample" ||
		!slices.Equal(service.AllowEvents(), []string{"sample"}) {
		t.Fatalf("capacity rejection changed advertisements: %+v, %q", packages, service.AllowEvents())
	}
	packages[0].MediaTypes[0] = "application/changed"

	registered, ok := service.Package("SAMPLE")
	expected := []string{`application/example;p="a,b"`, "application/*"}
	if !ok || registered.DefaultExpires != 90 || !slices.Equal(registered.MediaTypes, expected) {
		t.Fatalf("package lookup = %+v, %t", registered, ok)
	}
	header, ok := endpoint.Capability(sip.HeaderAccept)
	values, _ := header.ListValues()
	if !ok || len(values) != len(expected) {
		t.Fatalf("endpoint Accept = %q, present %t", values, ok)
	}
	for i, value := range values {
		if string(value) != expected[i] {
			t.Fatalf("endpoint Accept item %d = %q, want %q", i, value, expected[i])
		}
	}
}

func TestRegisterPackageRejectsAcceptEntriesThatFailWireEncoding(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := NewService(endpoint, ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		"application/example;p=one;P=two",
		"application/example, text/plain",
		"*/example",
		"application/example\r\nX-Test: injected",
	} {
		if err := service.RegisterPackage(Package{Name: "sample", MediaTypes: []string{invalid}}); !errors.Is(err, ErrInvalidPackage) {
			t.Errorf("registration with %q returned %v", invalid, err)
		}
	}
	if len(service.Packages()) != 0 {
		t.Fatal("invalid media registration installed a package")
	}
	if _, ok := endpoint.Capability(sip.HeaderAccept); ok {
		t.Fatal("invalid media registration added endpoint Accept")
	}
}
