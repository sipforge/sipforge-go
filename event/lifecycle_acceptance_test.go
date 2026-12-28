package event_test

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestEventSubscriberAdmissionStopsWithEndpoint(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90})
	dialog := newEventDialog(t, endpoint)
	if err := endpoint.Close(); err != nil {
		t.Fatal(err)
	}
	if _, found := service.Package("example"); !found {
		t.Fatal("stopped service lost its package snapshot")
	}
	options := event.SubscriberOptions{Event: sip.EventValue{Name: []byte("example")}}
	subscriber, err := service.NewSubscriber(dialog, options)
	if subscriber != nil {
		subscriber.Close()
	}
	if subscriber != nil || !errors.Is(err, sipforge.ErrEndpointClosed) {
		t.Fatalf("subscriber admission after close = %v, %v", subscriber, err)
	}
}

func TestEventSubscriberFailedPreparationKeepsInterval(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90})
	dialog := newEventDialog(t, endpoint)
	subscriber, err := service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte("example")},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	out, err := subscriber.PrepareSubscribe(event.SubscribeOptions{
		Expires: 20, HasExpires: true, Headers: []sip.Header{{}},
	})
	if out != nil {
		out.Release()
	}
	if out != nil || err == nil || subscriber.Info().Expires != 90 {
		t.Fatalf("failed preparation = %v, %v, expiry %d", out, err, subscriber.Info().Expires)
	}
	out, err = subscriber.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	requireSubscribeExpiry(t, out.Message(), 90)
}

func TestEventInitialSubscribeFallsThroughWithoutTransactions(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	newEventService(t, endpoint, event.ServiceOptions{})
	observed := make(chan error, 1)
	_, err = endpoint.RegisterModule(sipforge.Module{
		Name: "test-subscribe-application-fallback",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if string(in.Message().Method().Token()) != "SUBSCRIBE" {
				return false
			}
			result, _, err := endpoint.Respond(t.Context(), in, 501, "", nil, nil, sipforge.ResponseSendOptions{}, nil)
			observed <- errors.Join(err, result.Err)
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	peer, transport := newSubscribePeer(t, endpoint)
	target := transport.LocalAddr()
	subscribePeerWrite(t, peer, target, subscribeWire(peer, target, ""))
	_, response := subscribePeerRead(t, peer, target)
	requireSubscribeRefusal(t, response, 501)
	if err := waitEventValue(t, observed); err != nil {
		t.Fatal(err)
	}
}
