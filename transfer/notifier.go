package transfer

import (
	"context"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

// NotifierOptions selects the initial lease and native callbacks. Expires
// defaults to one hour. OmitEventID applies only to the first REFER on a
// dialog. NotifySend configures automatic refresh and expiry reports.
type NotifierOptions struct {
	Expires     uint32
	OmitEventID bool
	NotifySend  event.NotifySendOptions
	OnState     func(*Notifier, event.StateEvent)
	// The native transaction is borrowed and can be nil for a send that
	// failed before transaction admission.
	OnTransaction func(*Notifier, *sipforge.Transaction, sipforge.TransactionEvent)
}

// Notifier owns one implicit refer subscription on an accepting dialog.
// Applications manage the referred action independently of this usage.
// Its methods may be called concurrently. Call Close when no longer needed.
type Notifier struct{ native *event.Notifier }

// NewNotifier allocates a usage on the supplied unanswered REFER transaction.
// The dialog must have an explicit GRUU Contact. The caller retains its
// original references and submits the 200 and initial NOTIFY separately.
func (s *Service) NewNotifier(dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, options NotifierOptions) (*Notifier, error) {
	if s == nil || in == nil {
		return nil, sipforge.ErrInvalidDialog
	}
	row, ok := receivedField(in, referToName)
	if !ok {
		return nil, errReferTo
	}
	if _, err := ParseReferTo(row.Value()); err != nil {
		return nil, err
	}
	n := new(Notifier)
	native := event.NotifierOptions{NotifySend: options.NotifySend}
	if options.OnState != nil {
		native.OnState = func(_ *event.Notifier, change event.StateEvent) { options.OnState(n, change) }
	}
	if options.OnTransaction != nil {
		native.OnTransaction = func(_ *event.Notifier, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			options.OnTransaction(n, tx, change)
		}
	}
	var err error
	n.native, err = s.events.NewReferNotifier(dialog, in, tx, event.ReferNotifierOptions{
		NotifierOptions: native, Expires: options.Expires, OmitEventID: options.OmitEventID,
		ProgressInterval: time.Second,
		ValidateFragment: func(body *sip.Body) error {
			_, err := ParseStatusFragment(body)
			return err
		},
	})
	if err != nil {
		return nil, err
	}
	return n, nil
}

// RespondRefer submits the initial final response. A zero code selects 200.
// The lease comes from NotifierOptions and is reported in NOTIFY.
func (n *Notifier) RespondRefer(ctx context.Context, response event.SubscribeResponse) error {
	return n.native.RespondRefer(ctx, response)
}

// PrepareReport returns an owned progress or final NOTIFY draft. Final
// reports terminate the usage with reason noresource when written.
func (n *Notifier) PrepareReport(statusCode int, reason string) (*sipforge.SendContext, error) {
	body, err := NewStatusBody(statusCode, reason)
	if err != nil {
		return nil, err
	}
	options := event.NotifyOptions{State: event.Active, Body: body}
	if statusCode >= 200 {
		options.State, options.Reason = event.Terminated, "noresource"
	}
	return n.native.PrepareNotify(options)
}

// PrepareCurrent returns an owned draft with the last written status. It
// uses 100 Trying before the first report.
func (n *Notifier) PrepareCurrent() (*sipforge.SendContext, error) {
	return n.native.PrepareNotify(event.NotifyOptions{})
}

// SendNotify submits a report and transfers out upon success. When a recent
// report already conveyed progress, it may consume a new intermediate draft
// without transmission. Initial and terminal reports bypass this rate limit.
// Immediate errors leave ownership with the caller.
func (n *Notifier) SendNotify(ctx context.Context, out *sipforge.SendContext, options event.NotifySendOptions) error {
	return n.native.SendNotify(ctx, out, options)
}

// Info returns the current subscription state and its lease.
func (n *Notifier) Info() event.NotifierInfo { return n.native.Info() }

// Close releases the usage locally and sends no request.
func (n *Notifier) Close() { n.native.Close() }
