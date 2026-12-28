package mwi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

// AdmissionError reports the SIP status for a rejected initial SUBSCRIBE.
// The application controls the response.
type AdmissionError struct {
	StatusCode int
	Err        error
}

func (err *AdmissionError) Error() string {
	return fmt.Sprintf("message-summary SUBSCRIBE admission (%d): %v", err.StatusCode, err.Err)
}

// Unwrap returns the underlying admission error.
func (err *AdmissionError) Unwrap() error { return err.Err }

// NotifierOptions controls a message-summary notifier. An installed refresh
// or timeout callback owns the corresponding confirmation. A refresh
// callback may stage it using SendNotify so it follows the accepted response.
type NotifierOptions struct {
	MinimumExpires uint32
	NotifySend     event.NotifySendOptions
	OnState        func(*Notifier, event.StateEvent)
	OnTransaction  func(*Notifier, *sipforge.Transaction, sipforge.TransactionEvent)
	OnRefresh      func(*Notifier, event.RefreshEvent) event.SubscribeResponse
	OnTimeout      func(*Notifier)
}

// Content is an application-supplied media type and counted body. Preparation
// copies both and preserves the exact bytes. Keep the input stable until
// preparation returns.
type Content struct {
	MediaType sip.MediaType
	Bytes     []byte
}

// NotifyOptions selects the state and optional new content of a draft.
// The zero State uses the current notification state. A nil Content reuses
// the most recently prepared content, if any.
type NotifyOptions struct {
	State     event.State
	StateName string
	Reason    string
	Headers   []sip.Header
	Content   *Content
}

// Notifier owns one message-summary usage and its remembered content.
// Methods may run concurrently. Callbacks follow the native notifier's
// callback contract, including its borrowed transaction lifetime.
type Notifier struct {
	usage *event.Notifier

	mu         sync.Mutex
	remembered *sip.Body
	closed     bool
}

// NewNotifier creates a NULL usage on a server dialog and native SUBSCRIBE
// transaction. Native admission requires a local SIP or SIPS GRUU. The
// caller keeps its own references. The constructor sends no SIP message.
func NewNotifier(service *event.Service, dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, options NotifierOptions) (*Notifier, error) {
	if service == nil || dialog == nil || in == nil || tx == nil {
		return nil, sipforge.ErrInvalidDialog
	}
	field, ok := notifierRequestEvent(in.Message())
	if !ok {
		return nil, &AdmissionError{StatusCode: 400, Err: event.ErrInvalidSubscribe}
	}
	if !bytes.EqualFold(field.Name, []byte(eventName)) {
		return nil, &AdmissionError{StatusCode: 489, Err: event.ErrUnsupportedPackage}
	}
	notifier := new(Notifier)
	native := event.NotifierOptions{
		MinimumExpires: options.MinimumExpires, NotifySend: options.NotifySend,
		SelectNotifyMedia: selectSummaryMedia, BuildNotifyBody: notifier.defaultNotifyBody,
		ManualRefreshConfirmation: options.OnRefresh != nil, ApplicationNotifyMedia: true,
		RequireInitialNotifyMedia: true,
		OnState: func(_ *event.Notifier, result event.StateEvent) {
			if result.State == event.Terminated {
				notifier.clearContent()
			}
			if options.OnState != nil {
				options.OnState(notifier, result)
			}
		},
	}
	if options.OnTransaction != nil {
		native.OnTransaction = func(_ *event.Notifier, tx *sipforge.Transaction, result sipforge.TransactionEvent) {
			options.OnTransaction(notifier, tx, result)
		}
	}
	if options.OnRefresh != nil {
		native.OnRefresh = func(_ *event.Notifier, refresh event.RefreshEvent) event.SubscribeResponse {
			return options.OnRefresh(notifier, refresh)
		}
	}
	if options.OnTimeout != nil {
		native.OnTimeout = func(_ *event.Notifier) { options.OnTimeout(notifier) }
	}
	usage, err := service.NewNotifier(dialog, in, tx, native)
	switch {
	case errors.Is(err, event.ErrUnacceptableNotifyMedia):
		return nil, &AdmissionError{StatusCode: 406, Err: err}
	case errors.Is(err, event.ErrInvalidSubscribe):
		return nil, &AdmissionError{StatusCode: 400, Err: err}
	case errors.Is(err, event.ErrUnsupportedPackage):
		return nil, &AdmissionError{StatusCode: 489, Err: err}
	case err != nil:
		return nil, err
	}
	notifier.usage = usage
	return notifier, nil
}

func notifierRequestEvent(message sipforge.MessageView) (sip.EventValue, bool) {
	if message == nil || !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
		return sip.EventValue{}, false
	}
	var field sip.EventValue
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("Event")) && !bytes.EqualFold(row.WireName(), []byte("o")) {
			continue
		}
		value, ok := row.Event()
		if !ok || field.Name != nil {
			return sip.EventValue{}, false
		}
		field = value
	}
	return field, field.Name != nil
}

func selectSummaryMedia(rows []sip.Header) sip.MediaType {
	major, subtype, _ := strings.Cut(MediaType, "/")
	format, _ := event.SelectNotifyMedia(rows, []event.NotifyFormat{{
		Media:         sip.MediaType{Type: []byte(major), Subtype: []byte(subtype)},
		AllowWildcard: true,
	}})
	return format
}

// Info returns the native subscription snapshot, including after termination.
func (n *Notifier) Info() event.NotifierInfo {
	if n == nil || n.usage == nil {
		return event.NotifierInfo{}
	}
	return n.usage.Info()
}

// RespondSubscribe submits the initial SUBSCRIBE response. Positive
// acceptance leaves the initial NOTIFY to the application.
func (n *Notifier) RespondSubscribe(ctx context.Context, response event.SubscribeResponse) error {
	if n == nil || n.usage == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.RespondSubscribe(ctx, response)
}

// PrepareNotify creates an owned, editable draft. A successful preparation
// with new Content remembers it even if the draft is released unsent.
// Submission checks the draft against the applicable peer media offer. Supply
// current content before an automatic confirmation or expiry reuses it.
func (n *Notifier) PrepareNotify(options NotifyOptions) (*sipforge.SendContext, error) {
	if n == nil || n.usage == nil {
		return nil, sipforge.ErrDialogState
	}
	n.mu.Lock()
	closed := n.closed
	n.mu.Unlock()
	if closed {
		return nil, sipforge.ErrDialogState
	}
	var body *sip.Body
	if content := options.Content; content != nil {
		var err error
		body, err = newNotifyBody(content)
		if err != nil {
			return nil, err
		}
	}
	request, err := n.usage.PrepareNotify(event.NotifyOptions{State: options.State, StateName: options.StateName,
		Reason: options.Reason, Headers: options.Headers, Body: body})
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	closed = n.closed
	if !closed && options.Content != nil {
		n.remembered = body
	}
	n.mu.Unlock()
	if closed {
		request.Release()
		return nil, sipforge.ErrDialogState
	}
	return request, nil
}

func newNotifyBody(content *Content) (*sip.Body, error) {
	media := content.MediaType
	if len(media.Type) == 0 || len(media.Subtype) == 0 || string(media.Type) == "*" || string(media.Subtype) == "*" {
		return nil, fmt.Errorf("%w: message-summary content requires a concrete media type", sipforge.ErrInvalidTransaction)
	}
	body, err := sip.NewBody(media, content.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", sipforge.ErrInvalidTransaction, err)
	}
	return body, nil
}

// SendNotify submits a draft, transferring one reference on acceptance.
// Synchronous rejection leaves the draft with the caller.
func (n *Notifier) SendNotify(ctx context.Context, draft *sipforge.SendContext, options event.NotifySendOptions) error {
	if n == nil || n.usage == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.SendNotify(ctx, draft, options)
}

// SetTimeout replaces the native notifier's local recovery timeout.
func (n *Notifier) SetTimeout(delay time.Duration) error {
	if n == nil || n.usage == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.SetTimeout(delay)
}

// Terminate ends the usage locally and optionally reports a state transition.
func (n *Notifier) Terminate(report bool) {
	if n == nil || n.usage == nil {
		return
	}
	n.usage.Terminate(report)
	n.clearContent()
}

// Close silently releases the usage and its native resources.
func (n *Notifier) Close() { n.Terminate(false) }

func (n *Notifier) clearContent() {
	n.mu.Lock()
	n.remembered, n.closed = nil, true
	n.mu.Unlock()
}

func (n *Notifier) defaultNotifyBody(event.NotifyContent) (*sip.Body, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, sipforge.ErrDialogState
	}
	return n.remembered, nil
}
