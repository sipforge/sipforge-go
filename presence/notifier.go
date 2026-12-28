package presence

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/xmltree"
)

// AdmissionError gives the SIP status for a rejected initial presence
// SUBSCRIBE. The application owns the response.
type AdmissionError struct {
	StatusCode int
	Err        error
}

func (err *AdmissionError) Error() string {
	return fmt.Sprintf("presence SUBSCRIBE admission (%d): %v", err.StatusCode, err.Err)
}

// Unwrap returns the underlying admission error.
func (err *AdmissionError) Unwrap() error { return err.Err }

// NotifierOptions controls the presence policy on one server dialog.
// OnRefresh and OnTimeout take over submission of the corresponding
// notifications. Stage a refresh confirmation through SendNotify during
// OnRefresh to have it sent following the accepted SUBSCRIBE response.
type NotifierOptions struct {
	MinimumExpires uint32
	NotifySend     event.NotifySendOptions
	PIDF           PIDFBodyOptions
	OnState        func(*Notifier, event.StateEvent)
	OnTransaction  func(*Notifier, *sipforge.Transaction, sipforge.TransactionEvent)
	OnRefresh      func(*Notifier, event.RefreshEvent) event.SubscribeResponse
	OnTimeout      func(*Notifier)
}

// Notifier owns the status of one presence subscription. Its methods may
// run concurrently. Callbacks run under the event usage's callback contract.
type Notifier struct {
	usage  *event.Notifier
	entity string
	pidf   PIDFBodyOptions
	prefix string

	mu     sync.Mutex
	tuples []TupleStatus
	nextID uint64
	closed bool
}

// NewNotifier creates a NULL presence usage on a server dialog and native
// SUBSCRIBE transaction. It retains its own references. It sends no
// response or NOTIFY. Configure any application disclosure before preparing
// the initial notification.
func NewNotifier(service *event.Service, dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, options NotifierOptions) (*Notifier, error) {
	if service == nil || dialog == nil || in == nil || tx == nil {
		return nil, sipforge.ErrInvalidDialog
	}
	field, valid := incomingPresenceEvent(in.Message())
	if !valid {
		return nil, &AdmissionError{StatusCode: 400, Err: event.ErrInvalidSubscribe}
	}
	if !bytes.EqualFold(field.Name, []byte(eventName)) {
		return nil, &AdmissionError{StatusCode: 489, Err: event.ErrUnsupportedPackage}
	}
	entity, err := presenceDialogEntity(dialog.Info().Local)
	if err != nil {
		return nil, err
	}
	notifier := &Notifier{entity: entity, pidf: options.PIDF, prefix: "tuple-" + rand.Text() + "-"}
	native := event.NotifierOptions{
		MinimumExpires: options.MinimumExpires, NotifySend: options.NotifySend,
		SelectNotifyMedia: selectPresenceMedia, BuildNotifyBody: notifier.buildNotifyBody,
		ManualRefreshConfirmation: options.OnRefresh != nil,
	}
	if options.OnState != nil {
		native.OnState = func(_ *event.Notifier, result event.StateEvent) { options.OnState(notifier, result) }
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

func incomingPresenceEvent(message sipforge.MessageView) (sip.EventValue, bool) {
	if message == nil || !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
		return sip.EventValue{}, false
	}
	var identity sip.EventValue
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if !bytes.EqualFold(row.WireName(), []byte("Event")) && !bytes.EqualFold(row.WireName(), []byte("o")) {
			continue
		}
		value, ok := row.Event()
		if !ok || identity.Name != nil {
			return sip.EventValue{}, false
		}
		identity = value
	}
	return identity, identity.Name != nil
}

func presenceDialogEntity(local sip.Header) (string, error) {
	party, valid := local.Address()
	if !valid {
		return "", sipforge.ErrInvalidDialogURI
	}
	uri := party.URI()
	for size := 128; ; size = min(size*2, xmltree.MaxInputBytes) {
		dst := make([]byte, size)
		n, err := uri.WriteToBuffer(dst, sip.SIPURIWriteOptions{})
		if err == nil {
			return string(dst[:n]), nil
		}
		if !errors.Is(err, io.ErrShortBuffer) || size == xmltree.MaxInputBytes {
			return "", fmt.Errorf("%w: %w", sipforge.ErrInvalidDialogURI, err)
		}
	}
}

// Info returns independent SIP subscription state.
func (n *Notifier) Info() event.NotifierInfo {
	if n == nil {
		return event.NotifierInfo{}
	}
	return n.usage.Info()
}

// Status returns an independent copy of the current application status.
func (n *Notifier) Status() []TupleStatus {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.tuples)
}

// SetStatus copies the supplied entries. A retained position keeps its
// established tuple ID. An empty slice clears the stored entries.
func (n *Notifier) SetStatus(entries []TupleStatus) error {
	if n == nil || n.usage == nil {
		return sipforge.ErrDialogState
	}
	if len(entries) > xmltree.MaxInputElements {
		return fmt.Errorf("%w: %w", ErrInvalidPIDF, xmltree.ErrLimit)
	}
	next := slices.Clone(entries)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return sipforge.ErrDialogState
	}
	for i := range next {
		next[i].Tuple = nil
		if i < len(n.tuples) {
			next[i].ID = n.tuples[i].ID
		}
	}
	ids, err := validatePIDFBody(n.entity, next, !n.pidf.DisableTimestamps)
	if err != nil {
		return err
	}
	if len(next) != 0 && (next[0].Rich.Activity > ActivityBusy || !validPIDFText(next[0].Rich.Note)) {
		return fmt.Errorf("%w: invalid rich presence", ErrInvalidPIDF)
	}
	for _, tuple := range next {
		if tuple.Contact != "" && !validPIDFURI(tuple.Contact) {
			return fmt.Errorf("%w: invalid tuple contact", ErrInvalidPIDF)
		}
	}
	for i := range next {
		if next[i].ID != "" {
			continue
		}
		for {
			n.nextID++
			id := n.prefix + strconv.FormatUint(n.nextID, 10)
			if _, found := ids[id]; !found {
				ids[id] = struct{}{}
				next[i].ID = id
				break
			}
		}
	}
	n.tuples = next
	return nil
}

// RespondSubscribe submits the initial SUBSCRIBE response.
func (n *Notifier) RespondSubscribe(ctx context.Context, response event.SubscribeResponse) error {
	if n == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.RespondSubscribe(ctx, response)
}

// PrepareNotify creates a draft from the selected state, negotiated format
// and latest stored presence. Set status through SetStatus before preparing.
func (n *Notifier) PrepareNotify(options event.NotifyOptions) (*sipforge.SendContext, error) {
	if n == nil {
		return nil, sipforge.ErrDialogState
	}
	if options.Body != nil {
		return nil, fmt.Errorf("%w: presence supplies the NOTIFY body", sipforge.ErrInvalidTransaction)
	}
	return n.usage.PrepareNotify(options)
}

// SendNotify submits a prepared draft and transfers it on acceptance.
func (n *Notifier) SendNotify(ctx context.Context, draft *sipforge.SendContext, options event.NotifySendOptions) error {
	if n == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.SendNotify(ctx, draft, options)
}

// SetTimeout replaces the native notifier's local recovery timeout.
func (n *Notifier) SetTimeout(delay time.Duration) error {
	if n == nil {
		return sipforge.ErrDialogState
	}
	return n.usage.SetTimeout(delay)
}

// Close releases this presence usage and its native resources.
func (n *Notifier) Close() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	n.usage.Close()
}

func (n *Notifier) buildNotifyBody(content event.NotifyContent) (*sip.Body, error) {
	tuples := n.Status()
	if len(tuples) == 0 {
		if content.RequestedState != event.Null && content.State != event.Terminated {
			return nil, fmt.Errorf("%w: explicit nonterminal NOTIFY requires presence status", sipforge.ErrInvalidTransaction)
		}
		return nil, nil
	}
	switch string(content.Format.Subtype) {
	case "":
		return nil, nil
	case "pidf+xml":
		return BuildPIDF(n.entity, tuples, n.pidf)
	case "xpidf+xml":
		return BuildXPIDF(n.entity, tuples)
	default:
		return nil, event.ErrUnacceptableNotifyMedia
	}
}
