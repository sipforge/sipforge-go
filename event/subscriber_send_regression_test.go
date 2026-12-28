package event_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestEventSubscribeLocationRejectionPreservesOnlyUnacceptedReference(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inline bool
	}{
		{name: "inline", inline: true},
		{name: "deferred"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
			service := newEventService(t, endpoint, event.ServiceOptions{})
			registerEventPackage(t, service, event.Package{Name: "location", DefaultExpires: 60})
			dialog := newEventDialog(t, endpoint)
			var events atomic.Int32
			subscriber, err := service.NewSubscriber(dialog, event.SubscriberOptions{
				Event: sip.EventValue{Name: []byte("location")},
				OnTransaction: func(*event.Subscriber, *sipforge.Transaction, sipforge.TransactionEvent) {
					events.Add(1)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(subscriber.Close)
			lookupErr := errors.New("test SIP target is unavailable")
			location := make(chan func([]sipforge.LocationCandidate, error), 1)
			if err := endpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, receive func([]sipforge.LocationCandidate, error)) {
				if tc.inline {
					receive(nil, lookupErr)
					return
				}
				location <- receive
			}); err != nil {
				t.Fatal(err)
			}
			out, err := subscriber.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			retained := out.Retain()
			t.Cleanup(retained.Release)
			defer func() {
				if out.Message() != nil {
					out.Release()
				}
			}()
			err = subscriber.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{})
			if tc.inline {
				if !errors.Is(err, lookupErr) || out.Message() == nil || events.Load() != 0 {
					t.Fatalf("inline rejection = %v, request live = %t, event count = %d", err, out.Message() != nil, events.Load())
				}
			} else {
				if err != nil || out.Message() != nil {
					t.Fatalf("deferred admission = %v, request live = %t", err, out.Message() != nil)
				}
				complete := waitEventValue(t, location)
				complete(nil, lookupErr)
			}
			if retained.Message() == nil {
				t.Fatal("location failure released the caller's separate reference")
			}
			if got := subscriber.Info().State; got == event.Sent {
				t.Fatalf("location failure created a sent subscription: %v", got)
			}
		})
	}
}

func TestEventSubscribeAcceptsPendingTCPWriteOwnership(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "stream", DefaultExpires: 60})
	dialog := newEventDialog(t, endpoint)
	failure := make(chan error, 1)
	subscriber, err := service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte("stream")},
		OnTransaction: func(_ *event.Subscriber, _ *sipforge.Transaction, e sipforge.TransactionEvent) {
			if e.Kind == sipforge.TransactionTransportFailure && e.State == sipforge.TransactionTerminated {
				failure <- e.Err
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	peer, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	connected, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	if _, err := endpoint.StartTCP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.TCPListenerOptions{
		StateHandler: func(_ *sipforge.Transport, state sipforge.TransportStateEvent) {
			if state == sipforge.TransportStateConnected {
				close(connected)
				<-release
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	address := peer.Addr().(*net.TCPAddr).AddrPort()
	transport, err := endpoint.AcquireTCP(address, sipforge.TCPAcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	waitEventValue(t, connected)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, err := subscriber.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	retained := out.Retain()
	t.Cleanup(retained.Release)
	if err := subscriber.SendSubscribe(ctx, out, event.SubscribeSendOptions{Transport: transport, Peer: address}); err != nil {
		out.Release()
		t.Fatal(err)
	}
	if out.Message() != nil || subscriber.Info().State != event.Sent {
		t.Fatal("pending TCP submission did not transfer ownership and enter SENT")
	}
	cancel()
	if err := waitEventValue(t, failure); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled pending send error = %v", err)
	}
	if retained.Message() == nil {
		t.Fatal("accepted TCP send released the separate caller reference")
	}
}

func TestEventSubscribeNativeRejectionPreservesDraftAndSequence(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{}, event.Package{Name: "native", DefaultExpires: 60}, event.SubscriberOptions{})
	out, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if out.Message() != nil {
			out.Release()
		}
	}()
	message := out.Message()
	index, original, found := message.FindHeaderByType(sip.HeaderCallID, 0)
	if !found {
		t.Fatal("draft lacks Call-ID")
	}
	invalid, _, err := sip.ParseHeaderValue([]byte("Call-ID"), []byte("wrong-dialog@example.test"))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.ReplaceHeader(index, invalid); err != nil {
		t.Fatal(err)
	}
	sequence := f.dialog.Info().NextLocalCSeq
	options := event.SubscribeSendOptions{Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort()}
	if err := f.sub.SendSubscribe(t.Context(), out, options); !errors.Is(err, sipforge.ErrInvalidDialog) {
		t.Fatalf("invalid draft submission error = %v", err)
	}
	if out.Message() == nil || f.sub.Info().State != event.Null || f.dialog.Info().NextLocalCSeq != sequence {
		t.Fatal("native rejection changed request ownership, subscription state or next CSeq")
	}
	if err := message.ReplaceHeader(index, original); err != nil {
		t.Fatal(err)
	}
	if err := f.sub.SendSubscribe(t.Context(), out, options); err != nil {
		t.Fatal(err)
	}
	f.readMethod(t, "SUBSCRIBE")
	f.state(t, event.Sent)
}

func TestEventSubscribeRejectsTransmitHooksThatChangeReservedFields(t *testing.T) {
	for _, tc := range []struct {
		name, field, value string
		appendField        bool
		generic            bool
	}{
		{name: "different Event ID", field: "Event", value: "managed;id=other"},
		{name: "duplicate Event", field: "Event", value: "managed;id=original", appendField: true},
		{name: "zero Expires", field: "Expires", value: "0"},
		{name: "duplicate Expires", field: "Expires", value: "60", appendField: true},
		{name: "Subscription-State", field: "Subscription-State", value: "active;expires=60", appendField: true},
		{name: "malformed Subscription-State", field: "sUbScRiPtIoN-sTaTe", value: "active;expires=invalid", appendField: true, generic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveSubscriber(t, sipforge.TransactionTimers{}, event.Package{Name: "managed", DefaultExpires: 60},
				event.SubscriberOptions{Event: sip.EventValue{Name: []byte("managed"), ID: []byte("original")}})
			var row sip.Header
			var err error
			if tc.generic {
				row, err = sip.NewGenericHeader([]byte(tc.field), []byte(tc.value))
			} else {
				row, _, err = sip.ParseHeaderValue([]byte(tc.field), []byte(tc.value))
			}
			if err != nil {
				t.Fatal(err)
			}
			var called atomic.Bool
			if _, err := f.endpoint.RegisterModule(sipforge.Module{
				Name: "change-subscribe-managed-field", TransmitRequest: func(out *sipforge.SendContext) error {
					called.Store(true)
					message := out.Message()
					if tc.appendField {
						return message.AppendHeader(row)
					}
					index, _, _ := message.FindHeaderByType(row.Type(), 0)
					return message.ReplaceHeader(index, row)
				},
			}); err != nil {
				t.Fatal(err)
			}
			out, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if out.Message() != nil {
					out.Release()
				}
			}()
			sequence := f.dialog.Info().NextLocalCSeq
			err = f.sub.SendSubscribe(t.Context(), out, event.SubscribeSendOptions{
				Transport: f.transport, Peer: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(),
			})
			if !called.Load() || !errors.Is(err, sipforge.ErrInvalidTransaction) {
				t.Fatalf("mutated SUBSCRIBE error = %v, hook called = %t", err, called.Load())
			}
			if out.Message() == nil || f.sub.Info().State != event.Null || f.dialog.Info().NextLocalCSeq != sequence {
				t.Fatal("post-hook rejection changed request ownership, subscription state or next CSeq")
			}
			select {
			case got := <-f.events:
				t.Fatalf("post-hook rejection published a transaction event: %+v", got)
			default:
			}
			requireQuietSubscribePeer(t, f.peer)
		})
	}
}
