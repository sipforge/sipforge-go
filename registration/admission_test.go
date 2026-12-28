package registration_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/registration"
)

func TestPreparedRegisterRetainsItsClientAfterReleasingOriginalHandle(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	options := registration.Options{
		RegistrarText: []byte("sip:registrar.example.test"),
		FromText:      []byte("<sip:alice@example.test>"),
		ToText:        []byte("<sip:alice@example.test>"),
	}
	client, err := registration.NewClient(endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Destroy(true) })
	other, err := registration.NewClient(endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Destroy(true) })

	prepared, err := client.PrepareRegister(registration.Update)
	if err != nil {
		t.Fatal(err)
	}
	retained := prepared.Retain()
	prepared.Release()
	if retained == nil {
		t.Fatal("expected an owned reference to the prepared request")
	}
	defer retained.Release()
	message := retained.Message()
	if message == nil {
		t.Fatal("releasing original handle lost the prepared message")
	}
	if _, err := other.Send(t.Context(), retained, registration.SendOptions{}); !errors.Is(err, registration.ErrInvalidRequest) {
		t.Fatalf("foreign registration send: %v", err)
	}
	if _, err := endpoint.SendStatefulRequest(t.Context(), retained, sipforge.StatefulRequestOptions{}, nil); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("generic stateful send: %v", err)
	}
	if retained.Message() != message {
		t.Fatal("rejected admission changed ownership of the prepared request")
	}
	if err := client.Reserve(retained); err != nil {
		t.Fatalf("owning client could not reserve retained request: %v", err)
	}
	client.CancelReservation()
}
