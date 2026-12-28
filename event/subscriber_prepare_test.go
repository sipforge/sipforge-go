package event_test

import (
	"bytes"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func newEventDialog(t *testing.T, endpoint *sipforge.Endpoint) *sipforge.Dialog {
	t.Helper()
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<sip:subscriber@example.test>"),
		RemoteText:  []byte("<sip:notifier@example.test>"),
		ContactText: []byte("<sip:callback@subscriber.example.test>"),
		TargetText:  []byte("sip:resource@notifier.example.test"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	return dialog
}

func eventField(t *testing.T, message *sip.Message) sip.EventValue {
	t.Helper()
	index, row, found := message.FindHeaderByType(sip.HeaderEvent, 0)
	value, ok := row.Event()
	if !found || !ok {
		t.Fatal("request has no typed Event field")
	}
	if _, _, duplicate := message.FindHeaderByType(sip.HeaderEvent, index+1); duplicate {
		t.Fatal("request has more than one Event field")
	}
	return value
}

func requireSubscribeExpiry(t *testing.T, message *sip.Message, want uint32) {
	t.Helper()
	_, row, found := message.FindHeaderByType(sip.HeaderExpires, 0)
	expiry, numeric := row.NumericValue()
	if !found || !numeric || expiry != uint64(want) {
		t.Fatalf("Expires = %d, typed=%t present=%t, want %d", expiry, numeric, found, want)
	}
}

func TestEventSubscriberPreparesCountedExpiryAndAdvertisements(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{
		Name: "example", DefaultExpires: 90, MediaTypes: []string{"application/example+xml", "application/example+json"}, Notifier: true,
	})
	registerEventPackage(t, service, event.Package{
		Name: "second", DefaultExpires: 135, MediaTypes: []string{"text/plain"}, Notifier: true,
	})
	registerEventPackage(t, service, event.Package{
		Name: "subscriber-only", DefaultExpires: 35, MediaTypes: []string{"application/consumer+xml"},
	})
	dialog := newEventDialog(t, endpoint)
	var stateEvents, transactionEvents atomic.Int32
	name := []byte("Example")
	paramName, paramValue := []byte("vendor"), []byte(`"default"`)
	subscriber, err := service.NewSubscriber(dialog, event.SubscriberOptions{
		Event: sip.EventValue{Name: name, Parameters: []sip.HeaderParameter{
			{Name: paramName, Value: paramValue, HasValue: true},
		}},
		OnState:       func(*event.Subscriber, event.StateEvent) { stateEvents.Add(1) },
		OnTransaction: func(*event.Subscriber, *sipforge.Transaction, sipforge.TransactionEvent) { transactionEvents.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(subscriber.Close)
	clear(name)
	clear(paramName)
	clear(paramValue)

	initial := subscriber.Info()
	if initial.State != event.Null || initial.Expires != 90 || initial.Dialog != dialog.Info().Key ||
		string(initial.Event.Name) != "Example" || len(initial.Event.ID) == 0 {
		t.Fatalf("unsubmitted subscriber = %+v, event = %+v", initial, initial.Event)
	}
	id := bytes.Clone(initial.Event.ID)
	requireEventParameters(t, initial.Event.Parameters, sip.HeaderParameter{Name: []byte("vendor"), Value: []byte(`"default"`), HasValue: true})
	clear(initial.Event.ID)

	for _, tc := range []struct {
		name      string
		explicit  bool
		requested uint32
		want      uint32
	}{
		{name: "package default", want: 90},
		{name: "explicit interval", explicit: true, requested: 60, want: 60},
		{name: "stored interval", requested: 42, want: 60},
		{name: "explicit removal interval", explicit: true, requested: 0, want: 0},
		{name: "stored zero", requested: 42, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			appValue := []byte("prepared")
			appHeader, headerErr := sip.BorrowGenericHeader([]byte("X-Event-App"), appValue)
			if headerErr != nil {
				t.Fatal(headerErr)
			}
			out, err := subscriber.PrepareSubscribe(event.SubscribeOptions{
				Expires: tc.requested, HasExpires: tc.explicit, Headers: []sip.Header{appHeader},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer out.Release()
			clear(appValue)
			message := out.Message()
			if !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
				t.Fatalf("prepared method = %q", message.Method().Token())
			}
			if got := eventValue(t, message, sip.HeaderCallID); got != dialog.Info().Key.CallID {
				t.Fatalf("request Call-ID = %q, want supplied dialog %q", got, dialog.Info().Key.CallID)
			}
			preparedDialog := out.Dialog()
			if preparedDialog == nil {
				t.Fatal("prepared request lost the supplied dialog")
			}
			defer preparedDialog.Release()
			if got := preparedDialog.Info().Key; got != initial.Dialog {
				t.Fatalf("prepared dialog = %+v, want %+v", got, initial.Dialog)
			}
			_, to, _ := message.FindHeaderByType(sip.HeaderTo, 0)
			addressee, ok := to.Address()
			if !ok {
				t.Fatal("initial SUBSCRIBE should have a typed To")
			}
			if _, tagged := addressee.Tag(); tagged {
				t.Fatal("initial SUBSCRIBE should have an untagged To")
			}
			requireSubscribeExpiry(t, message, tc.want)
			value := eventField(t, message)
			if string(value.Name) != "Example" || !bytes.Equal(value.ID, id) {
				t.Fatalf("prepared Event = %+v, want requested spelling and stable ID %q", value, id)
			}
			if _, _, found := message.FindHeaderByType(sip.HeaderSubscriptionState, 0); found {
				t.Fatal("SUBSCRIBE contains Subscription-State")
			}
			_, accept, _ := message.FindHeaderByType(sip.HeaderAccept, 0)
			if got := eventListValues(t, accept); !slices.Equal(got, []string{"application/example+xml", "application/example+json"}) {
				t.Fatalf("selected package Accept = %q", got)
			}
			_, allow, _ := message.FindHeaderByType(sip.HeaderAllowEvents, 0)
			if got := eventListValues(t, allow); !slices.Equal(got, []string{"example", "second"}) {
				t.Fatalf("prepared Allow-Events = %q", got)
			}
			_, app, found := message.FindHeaderByName([]byte("X-Event-App"), nil, 0)
			if !found || string(app.Value()) != "prepared" {
				t.Fatalf("prepared application header = %q, found=%t", app.Value(), found)
			}
			edited, err := sip.NewGenericHeader([]byte("X-Event-Edit"), []byte("owned"))
			if err != nil {
				t.Fatal(err)
			}
			if err := message.AppendHeader(edited); err != nil {
				t.Fatalf("caller cannot edit unsent draft: %v", err)
			}
			// The draft reserves a Via slot which the transport will
			// populate on submission. Supply it here for wire inspection
			// without starting a transaction.
			viaPosition, _, found := message.FindHeaderByName([]byte("Via"), []byte("v"), 0)
			if !found {
				t.Fatal("prepared request has no reserved Via")
			}
			via, _, err := sip.ParseHeaderValue([]byte("Via"), []byte("SIP/2.0/UDP subscriber.example.test;branch=z9hG4bK-prepare"))
			if err != nil {
				t.Fatal(err)
			}
			if err := message.ReplaceHeader(viaPosition, via); err != nil {
				t.Fatal(err)
			}
			wire := make([]byte, 4096)
			count, err := message.WriteToBufferWithOptions(wire, sip.HeaderWriteOptions{CompactNames: true})
			if err != nil {
				t.Fatalf("encode prepared SUBSCRIBE: %v", err)
			}
			parsed, err := sip.Parse(wire[:count])
			if err != nil {
				t.Fatalf("decode prepared SUBSCRIBE: %v", err)
			}
			requireSubscribeExpiry(t, parsed, tc.want)
			wireEvent := eventField(t, parsed)
			if !bytes.Equal(wireEvent.Name, value.Name) || !bytes.Equal(wireEvent.ID, id) {
				t.Fatalf("serialized Event = %+v, want %+v", wireEvent, value)
			}
			_, wireAllow, _ := parsed.FindHeaderByType(sip.HeaderAllowEvents, 0)
			if got := eventListValues(t, wireAllow); !slices.Equal(got, []string{"example", "second"}) {
				t.Fatalf("serialized Allow-Events = %q", got)
			}
			_, wireAccept, _ := parsed.FindHeaderByType(sip.HeaderAccept, 0)
			if got := eventListValues(t, wireAccept); !slices.Equal(got, []string{"application/example+xml", "application/example+json"}) {
				t.Fatalf("serialized Accept = %q", got)
			}
			info := subscriber.Info()
			if info.State != event.Null || info.Expires != tc.want || !bytes.Equal(info.Event.ID, id) {
				t.Fatalf("preparation changed phase or lost interval or Event ID: %+v", info)
			}
		})
	}
	if stateEvents.Load() != 0 || transactionEvents.Load() != 0 {
		t.Fatalf("preparing unsent drafts triggered state=%d transaction=%d callbacks", stateEvents.Load(), transactionEvents.Load())
	}
}

func TestEventSubscriberInitialIDsAreDistinctAndUnknownPackageIsUnavailable(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "example", DefaultExpires: 90})
	dialog := newEventDialog(t, endpoint)
	options := event.SubscriberOptions{Event: sip.EventValue{Name: []byte("example")}}
	first, err := service.NewSubscriber(dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := service.NewSubscriber(dialog, options)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	firstDraft, err := first.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer firstDraft.Release()
	secondDraft, err := second.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer secondDraft.Release()
	firstEvent, secondEvent := eventField(t, firstDraft.Message()), eventField(t, secondDraft.Message())
	if len(firstEvent.ID) == 0 || len(secondEvent.ID) == 0 || bytes.Equal(firstEvent.ID, secondEvent.ID) {
		t.Fatalf("coexisting subscriber Event IDs = %q and %q", firstEvent.ID, secondEvent.ID)
	}
	if value, err := service.NewSubscriber(dialog, event.SubscriberOptions{Event: sip.EventValue{Name: []byte("missing")}}); value != nil ||
		!errors.Is(err, event.ErrUnsupportedPackage) {
		t.Fatalf("unregistered subscriber = %v, %v", value, err)
	}

	first.Close()
	first.Close()
	if out, err := first.PrepareSubscribe(event.SubscribeOptions{}); out != nil || !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("closed subscriber prepared %v, %v", out, err)
	}
	if !bytes.Equal(eventField(t, firstDraft.Message()).ID, firstEvent.ID) {
		t.Fatal("closing the subscriber invalidated an owned prepared request")
	}
	if second.Info().State != event.Null {
		t.Fatalf("closing the first subscriber changed a coexisting usage: %+v", second.Info())
	}
}
