package mwi

import (
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

// SubscriberOptions configures a native message waiting usage. Headers
// are copied into every prepared SUBSCRIBE. Notify callbacks see the
// original media type and counted body. The caller interprets summaries.
type SubscriberOptions struct {
	OmitEventID   bool
	Headers       []sip.Header
	OnState       func(*event.Subscriber, event.StateEvent)
	OnTransaction func(*event.Subscriber, *sipforge.Transaction, sipforge.TransactionEvent)
	OnNotify      func(*event.Subscriber, event.NotifyEvent) event.NotifyResponse
	// OnRenew receives the current branch interval and owns the renewal.
	// Use RenewalEvent.Dialog and Expires to prepare that branch's request.
	OnRenew func(*event.Subscriber, event.RenewalEvent)

	// The zero value uses the native subscriber timing defaults.
	RefreshLead  time.Duration
	FinalWait    time.Duration
	RejectedWait time.Duration
}

// NewSubscriber creates an unsubmitted message waiting usage on dialog.
// Register message waiting on service first. With no OnNotify callback the
// native usage sends 200 for a valid matched request. Default renewal uses
// the current grant and established Event identity. The caller owns the
// returned usage.
func NewSubscriber(service *event.Service, dialog *sipforge.Dialog, options SubscriberOptions) (*event.Subscriber, error) {
	return service.NewSubscriber(dialog, event.SubscriberOptions{
		Event:               sip.EventValue{Name: []byte(eventName)},
		OmitEventID:         options.OmitEventID,
		Headers:             options.Headers,
		UseGrantedRenewal:   true,
		EnforcePackageOffer: true,
		OnState:             options.OnState,
		OnTransaction:       options.OnTransaction,
		OnNotify:            options.OnNotify,
		OnRenew:             options.OnRenew,
		RefreshLead:         options.RefreshLead,
		FinalWait:           options.FinalWait,
		RejectedWait:        options.RejectedWait,
	})
}
