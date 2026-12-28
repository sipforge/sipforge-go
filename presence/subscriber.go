package presence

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

// Snapshot owns the presence projection and its full document, if any.
// Typed PIDF tuple handles refer to the document in the same snapshot.
// A bodyless NOTIFY retains the prior document and omits typed tuple handles.
type Snapshot struct {
	Tuples []TupleStatus
	PIDF   *PIDFDocument
	XPIDF  *XPIDFDocument
}

// NotifyEvent describes a matched presence NOTIFY before its response.
// Presence is an owned candidate. It is empty for unusable content admitted
// to application handling. The embedded SIP transaction is borrowed.
type NotifyEvent struct {
	event.NotifyEvent
	Presence Snapshot
}

// SubscriberOptions configures a presence usage on a SIP dialog. Headers
// are copied into every prepared SUBSCRIBE, including automatic renewals.
// AcceptUnusableContent offers unusable content to OnNotify with a default
// 200 response and preserves previously committed status.
type SubscriberOptions struct {
	OmitEventID           bool
	AcceptUnusableContent bool
	Headers               []sip.Header
	OnState               func(*Subscriber, event.StateEvent)
	OnTransaction         func(*Subscriber, *sipforge.Transaction, sipforge.TransactionEvent)
	// OnNotify receives a callback-scoped view of the same subscription.
	// Use that receiver for candidate Status and prior Info during the call.
	OnNotify     func(*Subscriber, NotifyEvent) event.NotifyResponse
	OnRenew      func(*Subscriber, event.RenewalEvent)
	RefreshLead  time.Duration
	FinalWait    time.Duration
	RejectedWait time.Duration
}

// Subscriber represents a presence usage. Its methods may be called
// concurrently. Callbacks for independent transactions may overlap. The
// receiver passed to OnNotify is a distinct view of this usage, valid for
// the duration of that callback. Do not copy a Subscriber.
type Subscriber struct {
	usage       *presenceUsage
	receiveView atomic.Pointer[presenceReceive]
}

type presenceUsage struct {
	native         *event.Subscriber
	onNotify       func(*Subscriber, NotifyEvent) event.NotifyResponse
	acceptUnusable bool
}

type presenceReceive struct {
	candidate Snapshot
	present   bool
	prior     event.SubscriberInfo
}

// NewSubscriber creates an unsubmitted usage on dialog. Register presence
// on service first. The caller owns the returned usage.
func NewSubscriber(service *event.Service, dialog *sipforge.Dialog, options SubscriberOptions) (*Subscriber, error) {
	s := &Subscriber{usage: &presenceUsage{onNotify: options.OnNotify, acceptUnusable: options.AcceptUnusableContent}}
	native := event.SubscriberOptions{
		Event: sip.EventValue{Name: []byte(eventName)}, OmitEventID: options.OmitEventID, Headers: options.Headers,
		KeepRequestedExpires: true,
		EnforcePackageOffer:  true,
		RefreshLead:          options.RefreshLead, FinalWait: options.FinalWait, RejectedWait: options.RejectedWait,
		OnNotify: func(_ *event.Subscriber, notification event.NotifyEvent) event.NotifyResponse {
			return s.receive(notification)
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
	s.usage.native = usage
	return s, nil
}

// Info reports the SIP subscription state. On the OnNotify receiver it
// reports the state that preceded the notification.
func (s *Subscriber) Info() event.SubscriberInfo {
	if s == nil || s.usage == nil {
		return event.SubscriberInfo{}
	}
	if view := s.receiveView.Load(); view != nil {
		info := view.prior
		info.Event.Name = bytes.Clone(info.Event.Name)
		info.Event.ID = bytes.Clone(info.Event.ID)
		info.Event.Parameters = slices.Clone(info.Event.Parameters)
		for i := range info.Event.Parameters {
			parameter := &info.Event.Parameters[i]
			parameter.Name = bytes.Clone(parameter.Name)
			parameter.Value = bytes.Clone(parameter.Value)
		}
		return info
	}
	return s.usage.native.Info()
}

// Status returns an independent snapshot. The OnNotify receiver reports an
// available candidate. The original receiver reports committed status, which
// changes before the accepted notification's resulting SIP state callback.
func (s *Subscriber) Status() Snapshot {
	if s == nil || s.usage == nil {
		return Snapshot{}
	}
	if view := s.receiveView.Load(); view != nil && view.present {
		return clonePresenceSnapshot(view.candidate)
	}
	status, _ := s.usage.native.NotifySnapshot(sipforge.DialogKey{}).(Snapshot)
	return clonePresenceSnapshot(status)
}

// PrepareSubscribe returns an owned, editable request without sending it.
func (s *Subscriber) PrepareSubscribe(options event.SubscribeOptions) (*sipforge.SendContext, error) {
	if s == nil || s.usage == nil {
		return nil, sipforge.ErrDialogState
	}
	return s.usage.native.PrepareSubscribe(options)
}

// SendSubscribe submits a prepared request. Acceptance takes ownership of
// the reference. An immediate rejection leaves it owned by the caller.
func (s *Subscriber) SendSubscribe(ctx context.Context, out *sipforge.SendContext, options event.SubscribeSendOptions) error {
	if s == nil || s.usage == nil {
		return sipforge.ErrDialogState
	}
	return s.usage.native.SendSubscribe(ctx, out, options)
}

// Close releases the usage and discards its local presence status. It is
// safe to call again or during a callback. It sends no SUBSCRIBE.
func (s *Subscriber) Close() {
	if s == nil || s.usage == nil {
		return
	}
	s.usage.native.Close()
}

func (s *Subscriber) receive(notification event.NotifyEvent) event.NotifyResponse {
	usage := s.usage
	view := &presenceReceive{present: true}
	if usage.onNotify != nil {
		view.prior = usage.native.Info()
		if view.prior.State != notification.Prior {
			view.prior.State = notification.Prior
			view.prior.StateName = notification.Prior.String()
		}
	}
	message, ok := notification.Request.(*sip.Message)
	if !ok {
		return rejectPresenceContent()
	}
	body := message.Body()
	if body == nil {
		view.candidate, _ = usage.native.NotifySnapshot(notification.Dialog).(Snapshot)
		view.candidate = bodylessPresence(view.candidate)
	} else {
		candidate, err := decodePresenceNotification(body)
		if err != nil {
			if !usage.acceptUnusable {
				return rejectPresenceContent()
			}
			view.present = false
		} else {
			view.candidate = candidate
		}
	}
	response := event.NotifyResponse{}
	if usage.onNotify != nil {
		response = s.deliverPresence(notification, view)
	}
	response.Snapshot, response.ReplaceSnapshot = nil, view.present
	if view.present {
		response.Snapshot = view.candidate
	}
	return response
}

func (s *Subscriber) deliverPresence(notification event.NotifyEvent, view *presenceReceive) event.NotifyResponse {
	usage := s.usage
	scoped := &Subscriber{usage: usage}
	scoped.receiveView.Store(view)
	defer scoped.receiveView.Store(nil)
	return usage.onNotify(scoped, NotifyEvent{
		NotifyEvent: notification,
		Presence:    clonePresenceSnapshot(view.candidate),
	})
}

func bodylessPresence(snapshot Snapshot) Snapshot {
	snapshot.Tuples = slices.Clone(snapshot.Tuples)
	for i := range snapshot.Tuples {
		snapshot.Tuples[i].Tuple = nil
	}
	return snapshot
}

func clonePresenceSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Tuples = slices.Clone(snapshot.Tuples)
	snapshot.PIDF = snapshot.PIDF.Clone()
	snapshot.XPIDF = snapshot.XPIDF.Clone()
	if snapshot.PIDF != nil && len(snapshot.Tuples) != 0 && snapshot.Tuples[0].Tuple != nil {
		root := snapshot.PIDF.Root()
		scope := pidfAncestorScope(root)
		next := 0
		for _, child := range root.Children() {
			if scope.elementKind(child) != pidfTuple {
				continue
			}
			snapshot.Tuples[next].Tuple = &PIDFTuple{document: snapshot.PIDF, element: child}
			next++
			if next == len(snapshot.Tuples) {
				break
			}
		}
	}
	return snapshot
}
