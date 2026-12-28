package dialogevent_test

import (
	"testing"

	"github.com/sipforge/sipforge-go/dialogevent"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogSubscriberDocumentWrappersAreIndependent(t *testing.T) {
	states := make(chan dialogObservation, 8)
	type checks struct{ afterPayload, afterGetter dialogObservation }
	candidates := make(chan checks, 1)
	fixture := startDialogClient(t, dialogevent.SubscriberOptions{
		OnNotify: func(sub *dialogevent.Subscriber, incoming dialogevent.NotifyEvent) event.NotifyResponse {
			observe := func() dialogObservation {
				info := sub.Info()
				return dialogObservation{
					state:    info.State,
					key:      info.Dialog,
					position: sub.StatusFor(incoming.Dialog).Position,
					document: sub.DocumentFor(incoming.Dialog),
				}
			}
			if incoming.Document != nil {
				*incoming.Document = dialogevent.Document{}
			}
			afterPayload := observe()
			if exposed := sub.DocumentFor(incoming.Dialog); exposed != nil {
				*exposed = dialogevent.Document{}
			}
			candidates <- checks{afterPayload: afterPayload, afterGetter: observe()}
			return event.NotifyResponse{}
		},
		OnState: func(sub *dialogevent.Subscriber, state event.StateEvent) {
			states <- captureState(sub, state)
		},
	})
	awaitState(t, states, event.Accepted)
	identity := headerValue(t, fixture.initial, sip.HeaderEvent)
	fixture.notify(t, 1, "A", identity, "active;expires=60", dialogInfoMedia,
		documentXML(dialogInfoEntity, "12", "full", dialogXML("persisted", "early")))
	candidate := awaitValue(t, candidates)
	requireObservation(t, candidate.afterPayload, event.Accepted, "persisted", dialogInfoEntity, 12)
	requireObservation(t, candidate.afterGetter, event.Accepted, "persisted", dialogInfoEntity, 12)
	fixture.peer.final(t, 200, "1 NOTIFY")
	committed := awaitState(t, states, event.Active)
	requireObservation(t, committed, event.Active, "persisted", dialogInfoEntity, 12)
	exposed := fixture.subscriber.DocumentFor(committed.key)
	if exposed == nil {
		t.Fatal("accepted dialog document is missing")
	}
	*exposed = dialogevent.Document{}
	requireObservation(t, dialogObservation{
		state:    fixture.subscriber.Info().State,
		position: fixture.subscriber.StatusFor(committed.key).Position,
		document: fixture.subscriber.DocumentFor(committed.key),
	}, event.Active, "persisted", dialogInfoEntity, 12)
	requireObservation(t, committed, event.Active, "persisted", dialogInfoEntity, 12)
}

func TestDialogSubscriberTerminateFromStateCallback(t *testing.T) {
	states := make(chan event.StateEvent, 8)
	fixture := startDialogClient(t, dialogevent.SubscriberOptions{
		OnState: func(sub *dialogevent.Subscriber, change event.StateEvent) {
			if change.State == event.Active {
				sub.Terminate(true)
				sub.Terminate(true)
			}
			states <- change
		},
	})
	for change := awaitValue(t, states); change.State != event.Accepted; change = awaitValue(t, states) {
		if change.State != event.Sent {
			t.Fatalf("unexpected initial state: %+v", change)
		}
	}
	identity := headerValue(t, fixture.initial, sip.HeaderEvent)
	fixture.notify(t, 1, "A", identity, "active;expires=60", dialogInfoMedia,
		documentXML(dialogInfoEntity, "1", "full", dialogXML("early", "early")))
	fixture.peer.final(t, 200, "1 NOTIFY")
	active := awaitValue(t, states)
	terminal := awaitValue(t, states)
	if active.State != event.Active || terminal.Previous != event.Active ||
		terminal.State != event.Terminated || terminal.Dialog != active.Dialog {
		t.Fatalf("callbacks out of order: %+v then %+v", active, terminal)
	}
	info, ok := fixture.subscriber.InfoFor(terminal.Dialog)
	if !ok || info.State != event.Terminated || !info.Deadline.IsZero() {
		t.Fatalf("retired branch info = %+v, %v", info, ok)
	}
	fixture.peer.expectQuiet(t)
	select {
	case change := <-states:
		t.Fatalf("unexpected callback after local termination: %+v", change)
	default:
	}
}
