package dialogevent

import (
	"bytes"
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

// NotifyEvent describes a matched dialog NOTIFY before its response.
// Document is the independently readable incoming document. It is nil
// for a bodyless request. The embedded SIP transaction is borrowed.
type NotifyEvent struct {
	event.NotifyEvent
	Document *Document
}

// SubscriberOptions configures a dialog event usage. Headers are copied
// and included in each prepared SUBSCRIBE. An installed OnRenew owns the
// next submission. Callbacks for independent transactions may overlap.
type SubscriberOptions struct {
	OmitEventID bool
	Headers     []sip.Header
	// OnState receives the original subscriber. Use InfoFor(change.Dialog)
	// and StatusFor(change.Dialog) for the exact branch. These getters read
	// its latest committed state, which may have advanced since the event.
	OnState       func(*Subscriber, event.StateEvent)
	OnTransaction func(*Subscriber, *sipforge.Transaction, sipforge.TransactionEvent)
	// OnNotify gets a callback-scoped subscriber view for the received
	// branch. Read its prior Info and candidate Status during the call.
	OnNotify func(*Subscriber, NotifyEvent) event.NotifyResponse
	// OnRenew receives the original subscriber. Prepare the request with
	// event.SubscribeOptions{Dialog: renewal.Dialog} for the exact branch.
	OnRenew      func(*Subscriber, event.RenewalEvent)
	RefreshLead  time.Duration
	FinalWait    time.Duration
	RejectedWait time.Duration
}

// Subscriber represents a dialog event usage and its admitted branches.
// Its methods may be called concurrently. The distinct receiver supplied
// to OnNotify is valid during that callback and selects its received branch.
// Do not copy a Subscriber.
type Subscriber struct {
	native      *event.Subscriber
	initial     sipforge.DialogKey
	receiveView atomic.Pointer[subscriberReceive]
}

type subscriberReceive struct {
	dialog   sipforge.DialogKey
	prior    event.SubscriberInfo
	document *Document
}

// NewSubscriber creates an unsubmitted usage on dialog. Register dialog on
// service first. The caller owns the returned usage.
func NewSubscriber(service *event.Service, dialog *sipforge.Dialog, options SubscriberOptions) (*Subscriber, error) {
	s := new(Subscriber)
	onNotify := options.OnNotify
	native := event.SubscriberOptions{
		Event:                sip.EventValue{Name: []byte(eventName)},
		OmitEventID:          options.OmitEventID,
		Headers:              options.Headers,
		KeepRequestedExpires: true,
		EnforcePackageOffer:  true,
		RefreshLead:          options.RefreshLead,
		FinalWait:            options.FinalWait,
		RejectedWait:         options.RejectedWait,
		OnNotify: func(_ *event.Subscriber, notification event.NotifyEvent) event.NotifyResponse {
			return s.receive(notification, onNotify)
		},
	}
	if callback := options.OnState; callback != nil {
		native.OnState = func(_ *event.Subscriber, current event.StateEvent) { callback(s, current) }
	}
	if callback := options.OnTransaction; callback != nil {
		native.OnTransaction = func(_ *event.Subscriber, tx *sipforge.Transaction, current sipforge.TransactionEvent) {
			callback(s, tx, current)
		}
	}
	if callback := options.OnRenew; callback != nil {
		native.OnRenew = func(_ *event.Subscriber, renewal event.RenewalEvent) { callback(s, renewal) }
	}
	usage, err := service.NewSubscriber(dialog, native)
	if err != nil {
		return nil, err
	}
	s.native, s.initial = usage, usage.Info().Dialog
	return s, nil
}

// Info reports the SIP state of the selected branch. A receive view
// reports the state that preceded its NOTIFY.
func (s *Subscriber) Info() event.SubscriberInfo {
	info, _ := s.InfoFor(sipforge.DialogKey{})
	return info
}

// InfoFor returns the SIP state of an exact branch. A zero key selects
// the current branch, or the received branch on an OnNotify receiver.
func (s *Subscriber) InfoFor(key sipforge.DialogKey) (event.SubscriberInfo, bool) {
	if s == nil || s.native == nil {
		return event.SubscriberInfo{}, false
	}
	if view := s.receiveView.Load(); view != nil && (key == (sipforge.DialogKey{}) || key == view.dialog) {
		info := view.prior
		info.Event.Name = bytes.Clone(info.Event.Name)
		info.Event.ID = bytes.Clone(info.Event.ID)
		info.Event.Parameters = slices.Clone(info.Event.Parameters)
		for i := range info.Event.Parameters {
			parameter := &info.Event.Parameters[i]
			parameter.Name = bytes.Clone(parameter.Name)
			parameter.Value = bytes.Clone(parameter.Value)
		}
		return info, true
	}
	return s.native.InfoFor(key)
}

// Branches returns independent SIP state snapshots of the live branches
// in establishment order.
func (s *Subscriber) Branches() []event.SubscriberInfo {
	if s == nil {
		return nil
	}
	return s.native.Branches()
}

// Status returns the current branch's document projection. On an OnNotify
// receiver it projects the candidate for the received branch.
func (s *Subscriber) Status() Status {
	return s.StatusFor(sipforge.DialogKey{})
}

// StatusFor projects the document of an exact branch. A zero key selects
// the current branch, or the received branch on an OnNotify receiver.
func (s *Subscriber) StatusFor(key sipforge.DialogKey) Status {
	return s.documentFor(key).Status()
}

// DocumentFor returns the accepted document on an exact branch, or nil
// before any document was accepted. An OnNotify receiver exposes its
// candidate for the received branch. A zero key selects the same branch
// as Info. Each call returns an independent handle that remains readable
// after replacement or close.
func (s *Subscriber) DocumentFor(key sipforge.DialogKey) *Document {
	return copyDocumentHandle(s.documentFor(key))
}

func (s *Subscriber) documentFor(key sipforge.DialogKey) *Document {
	if s == nil || s.native == nil {
		return nil
	}
	if view := s.receiveView.Load(); view != nil && (key == (sipforge.DialogKey{}) || key == view.dialog) {
		return view.document
	}
	document, _ := s.native.NotifySnapshot(key).(*Document)
	return document
}

// PrepareSubscribe returns an owned, editable request without sending it.
// A zero Dialog selects the received branch on an OnNotify receiver.
func (s *Subscriber) PrepareSubscribe(options event.SubscribeOptions) (*sipforge.SendContext, error) {
	if s == nil || s.native == nil {
		return nil, sipforge.ErrDialogState
	}
	if view := s.receiveView.Load(); view != nil && options.Dialog == (sipforge.DialogKey{}) {
		options.Dialog = view.dialog
	}
	return s.native.PrepareSubscribe(options)
}

// SendSubscribe submits a prepared request. Acceptance takes ownership of
// the reference. An immediate rejection leaves it owned by the caller.
func (s *Subscriber) SendSubscribe(ctx context.Context, out *sipforge.SendContext, options event.SubscribeSendOptions) error {
	if s == nil || s.native == nil {
		return sipforge.ErrDialogState
	}
	return s.native.SendSubscribe(ctx, out, options)
}

// Terminate ends all local branches without sending SUBSCRIBE. Report
// selects whether the resulting terminal states reach OnState.
func (s *Subscriber) Terminate(report bool) {
	if s != nil && s.native != nil {
		s.native.Terminate(report)
	}
}

// Close releases the usage and all of its local branches. It sends no
// SUBSCRIBE and is safe to call again or during a callback.
func (s *Subscriber) Close() {
	if s != nil {
		s.native.Close()
	}
}

func (s *Subscriber) receive(notification event.NotifyEvent, onNotify func(*Subscriber, NotifyEvent) event.NotifyResponse) event.NotifyResponse {
	message, ok := notification.Request.(*sip.Message)
	if !ok {
		return rejectDialogDocument()
	}
	var document *Document
	if body := message.Body(); body != nil {
		media := body.MediaType()
		if !bytes.EqualFold(media.Type, []byte("application")) || !bytes.EqualFold(media.Subtype, []byte("dialog-info+xml")) {
			return rejectDialogDocument()
		}
		var err error
		document, err = ParseDocument(body.Bytes())
		if err != nil {
			return rejectDialogDocument()
		}
	}
	response := event.NotifyResponse{}
	if onNotify != nil {
		response = s.deliverNotify(notification, document, onNotify)
	}
	response.Snapshot, response.ReplaceSnapshot = nil, document != nil
	if document != nil {
		response.Snapshot = document
	}
	return response
}

func (s *Subscriber) deliverNotify(notification event.NotifyEvent, document *Document, onNotify func(*Subscriber, NotifyEvent) event.NotifyResponse) event.NotifyResponse {
	view := subscriberReceive{dialog: notification.Dialog, document: document}
	var live bool
	view.prior, live = s.native.InfoFor(notification.Dialog)
	if !live {
		view.prior, _ = s.native.InfoFor(s.initial)
		view.prior.Dialog = notification.Dialog
	}
	if view.prior.State != notification.Prior {
		view.prior.State = notification.Prior
		view.prior.StateName = notification.Prior.String()
	}
	if document == nil {
		view.document, _ = s.native.NotifySnapshot(notification.Dialog).(*Document)
	}
	scoped := &Subscriber{native: s.native, initial: s.initial}
	scoped.receiveView.Store(&view)
	defer scoped.receiveView.Store(nil)
	return onNotify(scoped, NotifyEvent{NotifyEvent: notification, Document: copyDocumentHandle(document)})
}

func copyDocumentHandle(document *Document) *Document {
	if document == nil {
		return nil
	}
	handle := *document
	return &handle
}

func rejectDialogDocument() event.NotifyResponse {
	accept, _, _ := sip.ParseHeaderValue([]byte("Accept"), []byte(MediaType))
	return event.NotifyResponse{StatusCode: 488, Headers: []sip.Header{accept}}
}
