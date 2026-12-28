package event

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// ErrUnacceptableNotifyMedia identifies an offer for which the notifier
// cannot select a required representation.
var ErrUnacceptableNotifyMedia = errors.New("unacceptable SIP NOTIFY media")

// NotifierOptions controls package admission and an individual notifier.
// Callbacks on separate native transactions may overlap. OnTimeout owns
// terminal notification if installed. NotifySend configures automatic sends.
type NotifierOptions struct {
	MinimumExpires uint32
	NotifySend     NotifySendOptions
	OnState        func(*Notifier, StateEvent)
	// OnTransaction receives a borrowed native transaction. A deferred
	// failure before transaction admission reports a nil transaction.
	OnTransaction func(*Notifier, *sipforge.Transaction, sipforge.TransactionEvent)
	OnRefresh     func(*Notifier, RefreshEvent) SubscribeResponse
	OnTimeout     func(*Notifier)
	// SelectNotifyMedia selects the concrete representation from an owned
	// snapshot of the SUBSCRIBE's Accept fields in wire order. A zero value
	// means no representation. The selection is copied and must satisfy the
	// original offer. A nil selector keeps generic negotiation.
	SelectNotifyMedia func([]sip.Header) sip.MediaType
	// RequireInitialNotifyMedia also requires a selected representation on
	// initial fetches when SelectNotifyMedia is configured.
	RequireInitialNotifyMedia bool
	// ApplicationNotifyMedia lets prepared drafts carry explicit application
	// content before checking the offer. Inherited terminal content is
	// omitted when ineligible. Send and wire validation require media
	// permitted by the accepted offer. A selector may require a
	// representation for admission while allowing other offered media types.
	ApplicationNotifyMedia bool
	// BuildNotifyBody provides the body when preparation supplies none,
	// including for automatic confirmation and expiry. A nil result leaves
	// a generic notification bodyless. A refer usage requires a SIP fragment.
	// The callback receives an owned snapshot.
	// A configured selector restricts bodies to its selected format unless
	// ApplicationNotifyMedia is set. In that mode, automatic notifications
	// remain bodyless if the supplied content is no longer offered.
	BuildNotifyBody func(NotifyContent) (*sip.Body, error)
	// ManualRefreshConfirmation gives an installed OnRefresh callback sole
	// responsibility for staging the accepted refresh's confirmation.
	ManualRefreshConfirmation bool
}

// ReferNotifierOptions controls the implicit notifier created by a REFER.
// Expires selects its initial lifetime, with zero using the registered package
// default. OmitEventID omits the NOTIFY id on the first REFER of this dialog.
// Refreshes always identify the REFER by its CSeq.
type ReferNotifierOptions struct {
	NotifierOptions
	Expires     uint32
	OmitEventID bool
	// ProgressInterval coalesces provisional submissions made shortly
	// after a written refer report. Zero disables this policy.
	ProgressInterval time.Duration
	// ValidateFragment checks the read-only SIP fragment during submission
	// and again after mutable transmit hooks. A returned error vetoes the
	// notification.
	ValidateFragment func(*sip.Body) error
}

type referNotifierAdmission struct {
	expires          uint32
	omitID           bool
	validateFragment func(*sip.Body) error
	progressInterval time.Duration
}

// NotifierInfo is an independent snapshot. Deadline is the granted lease
// deadline. A recovery timer may be replaced separately with SetTimeout.
type NotifierInfo struct {
	State    State
	Dialog   sipforge.DialogKey
	Event    sip.EventValue
	Expires  uint32
	Deadline time.Time
	Reason   string
}

// Notifier is one usage on a server dialog. Its methods may be called
// concurrently. Keeping a Go reference preserves Info and module data after
// protocol retirement. Close releases this usage's native resources.
type Notifier struct {
	mu               sync.Mutex
	service          *Service
	options          NotifierOptions
	dialog           *sipforge.Dialog
	usage            *sipforge.DialogUsage
	key              sipforge.DialogKey
	claim            notifyIdentity
	identity         sip.Header
	refreshIdentity  sip.Header
	pkg              Package
	refer            bool
	validateFragment func(*sip.Body) error
	progressInterval time.Duration

	initial           *sipforge.ReceiveContext
	initialTx         *sipforge.Transaction
	initialCancel     context.CancelFunc
	initialOffer      notifierOffer
	initialCode       int
	answering         bool
	accepted          bool
	refreshed         bool
	offer             notifierOffer
	refresh           *notifierRefresh
	refreshTx         map[*sipforge.Transaction]bool
	pending           *notifierNotification
	followup          *notifierNotification
	abandonedRefresh  *sipforge.Transaction
	unsubscribing     bool
	timingOut         bool
	timeoutDue        bool
	autoTransport     *sipforge.Transport
	deadline          time.Time
	timeout           *subscriberTimer
	timeoutGeneration uint64
	expires           uint32
	state             State
	stateName         string
	reason            string
	retired, closed   bool
	lastReferReport   *sip.Body
	lastReferAt       time.Time

	data       usageModuleData
	events     []StateEvent
	delivering bool
}

// NewNotifier allocates a NULL usage on the supplied server dialog and native
// SUBSCRIBE transaction. It retains its own references. The local Contact
// must be a SIP or SIPS GRUU. An offer without a required format returns
// ErrUnacceptableNotifyMedia if SelectNotifyMedia is configured.
// The caller still owns any references it passed.
func (s *Service) NewNotifier(dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, options NotifierOptions) (*Notifier, error) {
	if s == nil || dialog == nil || in == nil || tx == nil || dialog.Endpoint() != s.endpoint {
		return nil, sipforge.ErrInvalidDialog
	}
	message := in.Message()
	if message == nil || !message.IsRequest() || string(message.Method().Token()) != "SUBSCRIBE" {
		return nil, ErrInvalidSubscribe
	}
	id, ok := notifyEventField(message, wireEventCount(in.FrameBytes()))
	offer, valid := readNotifierOffer(in)
	if !ok || !valid {
		return nil, ErrInvalidSubscribe
	}
	if err := dialog.CheckNotifierRequest(in, tx); err != nil {
		return nil, err
	}
	info := dialog.Info()
	contact, ok := info.Contact.Address()
	if !ok || !isSubscriptionGRUU(contact.URI()) {
		return nil, fmt.Errorf("%w: notifier Contact requires a GRUU", sipforge.ErrInvalidDialogURI)
	}
	return s.allocateNotifier(dialog, in, tx, info.Key, id, offer, options, nil)
}

// NewReferNotifier allocates a NULL implicit refer usage on a server dialog
// and its unanswered REFER transaction. The local Contact must be a SIP or
// SIPS GRUU. The usage requires SIP/2.0 message/sipfrag reports. When no
// body or body builder is supplied, reports repeat the last written fragment
// and use 100 Trying before the first write. The caller retains its own
// references. RespondRefer submits the initial final response, and the
// application submits the first report.
func (s *Service) NewReferNotifier(dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, options ReferNotifierOptions) (*Notifier, error) {
	if s == nil || dialog == nil || in == nil || tx == nil || dialog.Endpoint() != s.endpoint {
		return nil, sipforge.ErrInvalidDialog
	}
	if options.ProgressInterval < 0 {
		return nil, sipforge.ErrInvalidTransaction
	}
	first, err := dialog.CheckReferNotifierRequest(in, tx)
	if err != nil {
		return nil, err
	}
	info := dialog.Info()
	contact, ok := info.Contact.Address()
	if !ok || !isSubscriptionGRUU(contact.URI()) {
		return nil, fmt.Errorf("%w: refer notifier Contact requires a GRUU", sipforge.ErrInvalidDialogURI)
	}
	id := sip.EventValue{Name: []byte("refer"), ID: strconv.AppendUint(nil, uint64(tx.Info().CSeq), 10)}
	offer := readNotifierMediaOffer(in)
	native := options.NotifierOptions
	native.SelectNotifyMedia = selectReferNotifyMedia
	native.RequireInitialNotifyMedia = true
	return s.allocateNotifier(dialog, in, tx, info.Key, id, offer, native, &referNotifierAdmission{
		expires: options.Expires, omitID: options.OmitEventID && first, validateFragment: options.ValidateFragment, progressInterval: options.ProgressInterval,
	})
}

func isSubscriptionGRUU(uri *sip.URI) bool {
	if address, ok := uri.AsSIPURI(); ok {
		_, found := address.Parameter("gr")
		return found
	}
	return false
}

func (s *Service) allocateNotifier(dialog *sipforge.Dialog, in *sipforge.ReceiveContext, tx *sipforge.Transaction, key sipforge.DialogKey, id sip.EventValue, offer notifierOffer, options NotifierOptions, refer *referNotifierAdmission) (*Notifier, error) {
	s.mu.RLock()
	pkg, registered := s.packageLocked(string(id.Name))
	stopped := s.closed
	s.mu.RUnlock()
	if stopped {
		return nil, sipforge.ErrEndpointClosed
	}
	if !registered || !pkg.Notifier {
		return nil, ErrUnsupportedPackage
	}
	if pkg.ImplicitOnly && refer == nil {
		return nil, ErrImplicitSubscribe
	}
	expires := offer.bound(pkg.DefaultExpires)
	if refer != nil && refer.expires != 0 {
		expires = refer.expires
	}
	offer.selectMedia(pkg, options.SelectNotifyMedia)
	if (expires != 0 || options.RequireInitialNotifyMedia) && offer.selected && len(offer.format.Type) == 0 {
		return nil, ErrUnacceptableNotifyMedia
	}
	identity, err := sip.NewEventHeader(id)
	if err != nil {
		return nil, err
	}
	refreshIdentity := identity
	if refer != nil && refer.omitID {
		identity, err = sip.NewEventHeader(sip.EventValue{Name: id.Name})
		if err != nil {
			return nil, err
		}
	}
	request, err := in.Clone()
	if err != nil {
		return nil, err
	}
	n := &Notifier{service: s, options: options, dialog: dialog.Retain(), initialTx: tx.Retain(),
		autoTransport: options.NotifySend.Transport.Retain(), initial: request, key: key,
		claim: makeNotifyIdentity(key, id), identity: identity, refreshIdentity: refreshIdentity, pkg: pkg, refer: refer != nil,
		initialOffer: offer, offer: offer, expires: expires}
	if refer != nil {
		n.validateFragment = refer.validateFragment
		n.progressInterval = refer.progressInterval
	}
	n.options.NotifySend.Transport = nil
	if n.dialog == nil || n.initialTx == nil || options.NotifySend.Transport != nil && n.autoTransport == nil {
		n.Close()
		return nil, sipforge.ErrDialogState
	}
	if err := n.attachNotifierUsage(); err != nil {
		n.Close()
		return nil, err
	}
	if err := s.registerNotifier(n); err != nil {
		n.Close()
		return nil, err
	}
	return n, nil
}

func (s *Service) registerNotifier(n *Notifier) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return sipforge.ErrEndpointClosed
	case s.notifiers[n.claim] != nil:
		return sipforge.ErrDialogState
	case len(s.notifiers) >= subscriberLimit:
		return sipforge.ErrEndpointCapacity
	}
	if s.notifiers == nil {
		s.notifiers = make(map[notifyIdentity]*Notifier)
	}
	s.notifiers[n.claim] = n
	return nil
}

// Info returns a snapshot, including after the usage ends.
func (n *Notifier) Info() NotifierInfo {
	if n == nil {
		return NotifierInfo{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	id, _ := n.identity.Event()
	state, reason := n.state, n.reason
	if n.unsubscribing || n.refresh != nil && n.refresh.zero && n.refresh.rejection == 0 {
		state, reason = Terminated, "timeout"
	}
	return NotifierInfo{State: state, Dialog: n.key, Event: id, Expires: n.expires, Deadline: n.deadline, Reason: reason}
}

// LastReferReport returns an owned snapshot of the last written SIP fragment
// and when the endpoint observed the write or its proof in a matching response.
// A usage without a written refer report returns nil and the zero time.
func (n *Notifier) LastReferReport() (*sip.Body, time.Time) {
	if n == nil {
		return nil, time.Time{}
	}
	n.mu.Lock()
	body, at := n.lastReferReport, n.lastReferAt
	n.mu.Unlock()
	// Only a validated counted SIP fragment can reach the stored slot.
	snapshot, _ := body.Clone()
	return snapshot, at
}

func (n *Notifier) publishStateLocked(state State, reason string, response sipforge.MessageView, err error) {
	previous := n.state
	n.state, n.reason = state, reason
	if n.options.OnState != nil {
		n.events = append(n.events, StateEvent{Previous: previous, State: state, Dialog: n.key, Name: state.String(), Reason: reason, Response: response, Err: err})
	}
}

func (n *Notifier) flushState() {
	n.mu.Lock()
	abandoned := n.abandonedRefresh
	n.abandonedRefresh = nil
	n.mu.Unlock()
	if abandoned != nil {
		retireUnansweredNotify(abandoned)
		abandoned.Release()
	}
	n.mu.Lock()
	if n.delivering {
		n.mu.Unlock()
		return
	}
	n.delivering = true
	defer func() {
		n.delivering = false
		n.mu.Unlock()
	}()
	for len(n.events) != 0 {
		event := n.events[0]
		n.events[0] = StateEvent{}
		n.events = n.events[1:]
		n.mu.Unlock()
		func() {
			defer n.mu.Lock()
			n.options.OnState(n, event)
		}()
	}
}

// Close ends the usage silently and releases its dialog, timers and staged
// request. State and module data remain readable from the notifier.
func (n *Notifier) Close() { n.Terminate(false) }

// Terminate locally ends the usage without sending SIP. With report set, it
// reports a state transition only when this call actually ends the usage.
func (n *Notifier) Terminate(report bool) {
	if n == nil {
		return
	}
	n.mu.Lock()
	if !n.retired && n.state != Terminated && report {
		n.publishStateLocked(Terminated, "", nil, nil)
	}
	n.retireLocked()
	n.closed = true
	n.refreshTx = nil
	n.mu.Unlock()
	n.flushState()
}

func (n *Notifier) retireLocked() {
	if n.retired {
		return
	}
	n.retired = true
	n.unsubscribing = false
	n.timingOut = false
	n.state = Terminated
	n.deadline = time.Time{}
	n.clearTimeoutLocked()
	n.clearInitialLocked()
	n.abandonRefreshLocked()
	n.stopPendingNotificationsLocked()
	n.service.mu.Lock()
	if n.service.notifiers[n.claim] == n {
		delete(n.service.notifiers, n.claim)
	}
	n.service.mu.Unlock()
	n.usage.Release()
	n.usage = nil
	n.dialog.Release()
	n.dialog = nil
	n.autoTransport.Release()
	n.autoTransport = nil
}

func (n *Notifier) stopPendingNotificationsLocked() {
	releaseStagedNotification(n.followup)
	n.followup = nil
	if pending := n.pending; pending != nil && pending.cancel != nil {
		pending.cancel()
	}
	n.pending = nil
}

func (n *Notifier) endNotificationLocked() {
	if n.initial == nil {
		n.retireLocked()
		return
	}
	n.clearTimeoutLocked()
	n.abandonRefreshLocked()
	n.stopPendingNotificationsLocked()
}

func (n *Notifier) clearInitialLocked() {
	if n.initialCancel != nil {
		n.initialCancel()
		n.initialCancel = nil
	}
	n.initial.Release()
	n.initial, n.answering = nil, false
	n.initialCode = 0
	n.initialTx.Release()
	n.initialTx = nil
}
