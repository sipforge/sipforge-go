package transfer

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

// ReferOptions supplies additional headers and an optional application body
// for the initial REFER. The package supplies Refer-To and Target-Dialog.
type ReferOptions struct {
	Headers []sip.Header
	Body    *sip.Body
}

// NotifyEvent describes a matching REFER status report before the NOTIFY
// response is submitted. Status owns its reported media and bytes. The
// embedded request and transaction follow the event callback's borrow rules.
type NotifyEvent struct {
	event.NotifyEvent
	Status StatusFragment
}

// SubscriberOptions selects routing and callbacks for one transfer. By
// default an established call is associated with a fresh REFER dialog.
// LegacyDialogReuse permits reuse for a peer without a GRUU and the same
// recipient. Recipient overrides the existing dialog target when supplied.
// Independent transactions may call application callbacks concurrently.
type SubscriberOptions struct {
	LegacyDialogReuse bool
	Recipient         *sip.URI
	OnState           func(*Subscriber, event.StateEvent)
	OnTransaction     func(*Subscriber, *sipforge.Transaction, sipforge.TransactionEvent)
	OnNotify          func(*Subscriber, NotifyEvent) event.NotifyResponse
	OnRenew           func(*Subscriber, event.RenewalEvent)
	RefreshLead       time.Duration
	FinalWait         time.Duration
	RejectedWait      time.Duration
}

// Subscriber owns an implicit refer subscription and its native branches.
// Its methods may be called concurrently. Call Close when no longer needed.
type Subscriber struct {
	native        *event.Subscriber
	targetDialog  sip.Header
	requireDialog bool
}

// NewSubscriber creates an unsubmitted implicit usage. It retains the
// selected dialog independently of the caller's handle. Keep input dialog
// and the optional recipient stable through this call.
func (s *Service) NewSubscriber(dialog *sipforge.Dialog, options SubscriberOptions) (*Subscriber, error) {
	if s == nil || dialog == nil || dialog.Endpoint() != s.endpoint {
		return nil, sipforge.ErrInvalidDialog
	}
	info := dialog.Info()
	if info.State == sipforge.DialogTerminated {
		return nil, sipforge.ErrDialogState
	}
	subscriber := new(Subscriber)
	recipient, sameRecipient := info.Target, true
	if options.Recipient != nil {
		recipient = options.Recipient.Underlying()
		if _, ok := recipient.AsSIPURI(); !ok {
			return nil, sipforge.ErrInvalidDialogURI
		}
		explicit, err := uriWire(recipient)
		if err != nil {
			return nil, err
		}
		current, err := uriWire(info.Target)
		if err != nil {
			return nil, err
		}
		sameRecipient = bytes.Equal(explicit, current)
	}
	associated := info.Key.RemoteTag != ""
	reuse := options.LegacyDialogReuse && sameRecipient && !isGRUU(info.Target) && !isGRUU(recipient)
	if !sameRecipient || associated && !reuse {
		if associated {
			var err error
			subscriber.targetDialog, err = targetDialogHeader(info.Key)
			if err != nil {
				return nil, err
			}
			subscriber.requireDialog = sameRecipient && dialog.RemoteCapability(sip.HeaderSupported, []byte("tdialog")) == sipforge.CapabilitySupported
		}
		fresh, err := s.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
			LocalText: info.Local.Value(), RemoteText: info.Remote.Value(), Contact: info.Contact, Target: recipient,
		})
		if err != nil {
			return nil, err
		}
		defer fresh.Release()
		dialog = fresh
	}
	native := event.SubscriberOptions{
		UseGrantedRenewal: true,
		RefreshLead:       options.RefreshLead, FinalWait: options.FinalWait, RejectedWait: options.RejectedWait,
		ValidateRefer: subscriber.validateRefer,
		OnNotify: func(_ *event.Subscriber, report event.NotifyEvent) event.NotifyResponse {
			return subscriber.receive(report, options.OnNotify)
		},
	}
	if options.OnState != nil {
		native.OnState = func(_ *event.Subscriber, change event.StateEvent) { options.OnState(subscriber, change) }
	}
	if options.OnTransaction != nil {
		native.OnTransaction = func(_ *event.Subscriber, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			options.OnTransaction(subscriber, tx, change)
		}
	}
	if options.OnRenew != nil {
		native.OnRenew = func(_ *event.Subscriber, renewal event.RenewalEvent) { options.OnRenew(subscriber, renewal) }
	}
	var err error
	subscriber.native, err = s.events.NewReferSubscriber(dialog, native)
	if err != nil {
		return nil, err
	}
	return subscriber, nil
}

func isGRUU(uri *sip.URI) bool {
	if address, ok := uri.AsSIPURI(); ok {
		_, found := address.Parameter("gr")
		return found
	}
	return false
}

// PrepareRefer returns an owned, editable request addressed to the subscriber
// recipient. ReferTo identifies the resource the recipient may act on.
func (s *Subscriber) PrepareRefer(referTo *sip.URI, options ReferOptions) (*sipforge.SendContext, error) {
	if s == nil || s.native == nil {
		return nil, sipforge.ErrInvalidDialog
	}
	for _, row := range options.Headers {
		if referToName(row.WireName()) || targetDialogName(row.WireName()) {
			return nil, sipforge.ErrInvalidTransaction
		}
	}
	resource, err := NewReferToHeader(referTo)
	if err != nil {
		return nil, err
	}
	headers := append(slices.Clone(options.Headers), resource)
	if s.targetDialog.Type() != sip.HeaderInvalid {
		headers = append(headers, s.targetDialog)
	}
	if s.requireDialog {
		require, _, _ := sip.ParseHeaderValue([]byte("Require"), []byte("tdialog"))
		headers = append(headers, require)
	}
	return s.native.PrepareRefer(headers, options.Body)
}

func (s *Subscriber) validateRefer(message sipforge.MessageView) error {
	row, ok := singletonField(message, referToName)
	if !ok {
		return errReferTo
	}
	if _, err := ParseReferTo(row.Value()); err != nil {
		return err
	}
	if s.targetDialog.Type() != sip.HeaderInvalid {
		row, ok := singletonField(message, targetDialogName)
		if !ok || parseTargetDialog(row.Value()) != parseTargetDialog(s.targetDialog.Value()) {
			return sipforge.ErrInvalidTransaction
		}
	}
	if s.requireDialog {
		for i := range message.HeaderCount() {
			row, _ := message.HeaderAt(i)
			if row.Type() == sip.HeaderRequire {
				values, _ := row.ListValues()
				if slices.ContainsFunc(values, func(value []byte) bool { return bytes.EqualFold(value, []byte("tdialog")) }) {
					return nil
				}
			}
		}
		return sipforge.ErrInvalidTransaction
	}
	return nil
}

func (s *Subscriber) receive(report event.NotifyEvent, notify func(*Subscriber, NotifyEvent) event.NotifyResponse) event.NotifyResponse {
	message, ok := report.Request.(*sip.Message)
	if !ok {
		var err error
		message, err = report.Request.Clone()
		if err != nil {
			return event.NotifyResponse{StatusCode: 400}
		}
	}
	status, err := ParseStatusFragment(message.Body())
	if errors.Is(err, errFragmentMedia) {
		accept, _, _ := sip.ParseHeaderValue([]byte("Accept"), []byte(MediaType))
		return event.NotifyResponse{StatusCode: 415, Headers: []sip.Header{accept}}
	}
	if err != nil {
		return event.NotifyResponse{StatusCode: 400}
	}
	var response event.NotifyResponse
	if notify != nil {
		response = notify(s, NotifyEvent{NotifyEvent: report, Status: cloneStatus(status)})
	}
	response.Snapshot, response.ReplaceSnapshot = status, true
	return response
}

// SendRefer submits the initial request. An accepted submission consumes out.
// An immediate error leaves it with the caller. Initial REFER uses its own
// CSeq as the report identity and does not take a Digest continuation option.
func (s *Subscriber) SendRefer(ctx context.Context, out *sipforge.SendContext, options event.SubscribeSendOptions) error {
	return s.native.SendRefer(ctx, out, options)
}

// PrepareSubscribe creates an owned refresh or removal draft for one branch.
func (s *Subscriber) PrepareSubscribe(options event.SubscribeOptions) (*sipforge.SendContext, error) {
	return s.native.PrepareSubscribe(options)
}

// SendSubscribe submits a refresh or removal under native send ownership.
func (s *Subscriber) SendSubscribe(ctx context.Context, out *sipforge.SendContext, options event.SubscribeSendOptions) error {
	return s.native.SendSubscribe(ctx, out, options)
}

// Info returns the currently selected subscription branch's SIP state.
func (s *Subscriber) Info() event.SubscriberInfo { return s.native.Info() }

// InfoFor returns the SIP state of an exact branch. A zero key selects Info.
func (s *Subscriber) InfoFor(key sipforge.DialogKey) (event.SubscriberInfo, bool) {
	return s.native.InfoFor(key)
}

// Branches returns the live branch snapshots in establishment order.
func (s *Subscriber) Branches() []event.SubscriberInfo { return s.native.Branches() }

// StatusFor returns an owned copy of the last report acknowledged on key.
// A zero key selects the same branch as Info.
func (s *Subscriber) StatusFor(key sipforge.DialogKey) (StatusFragment, bool) {
	status, ok := s.native.NotifySnapshot(key).(StatusFragment)
	return cloneStatus(status), ok
}

// Close releases the subscription locally and sends no request.
func (s *Subscriber) Close() { s.native.Close() }
