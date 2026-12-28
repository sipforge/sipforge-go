package event

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// State identifies the lifecycle state of one subscription usage.
type State uint8

const (
	Null       State = iota // The subscriber has yet to submit a request.
	Sent                    // Initial SUBSCRIBE was admitted.
	Accepted                // Initial SUBSCRIBE succeeded before confirmation.
	Pending                 // The notifier reported pending authorization.
	Active                  // The notifier reported an active subscription.
	Terminated              // This subscription ended.
	Unknown                 // The notifier reported an extension state.
)

// StateEvent describes a subscription state transition.
type StateEvent struct {
	Previous, State State
	Dialog          sipforge.DialogKey
	Name, Reason    string
	Response        sipforge.MessageView
	Err             error
}

// SubscriberOptions identifies an event on a dialog and its callbacks. A nil
// Event.ID generates an opaque ID unless OmitEventID is set. The subscriber
// copies the Event fields. Callbacks for independent transactions may overlap.
type SubscriberOptions struct {
	Event sip.EventValue
	// OmitEventID omits the generated ID and allows each matching branch
	// to learn an ID from its first notification that supplies one.
	OmitEventID bool
	// Headers are copied and included in every prepared SUBSCRIBE.
	Headers []sip.Header
	// KeepRequestedExpires preserves the requested interval preference
	// while received grants still bound the lease. A prepared removal
	// leaves the preference available for subsequent preparations.
	KeepRequestedExpires bool
	// UseGrantedRenewal selects the current grant for automatic renewal
	// and RenewalEvent.Expires. Before a grant, it uses the admitted
	// initial request interval.
	UseGrantedRenewal bool
	// EnforcePackageOffer guards the bodyless request and the ordered package
	// Accept offer through preparation, submission and transmit hooks.
	EnforcePackageOffer bool
	// ValidateRefer optionally checks the final initial REFER after the
	// endpoint's request hooks and before encoding. The view is borrowed
	// for the call. An error rejects submission. SUBSCRIBE ignores it.
	ValidateRefer func(sipforge.MessageView) error
	OnState       func(*Subscriber, StateEvent)
	OnTransaction func(*Subscriber, *sipforge.Transaction, sipforge.TransactionEvent)
	OnNotify      func(*Subscriber, NotifyEvent) NotifyResponse
	OnRenew       func(*Subscriber, RenewalEvent)
	// The zero value uses five seconds for each local timing option.
	RefreshLead  time.Duration
	FinalWait    time.Duration
	RejectedWait time.Duration
}

// SubscribeOptions configures a prepared request. HasExpires selects Expires,
// including zero. Otherwise preparation uses the current stored interval.
// The request owns copies of Headers after successful preparation.
type SubscribeOptions struct {
	Expires    uint32
	HasExpires bool
	Headers    []sip.Header
	// Dialog selects an admitted branch. Zero selects the current usage.
	Dialog sipforge.DialogKey
}

// SubscriberInfo is an independent snapshot of a subscription's identity,
// phase and requested expiry.
type SubscriberInfo struct {
	State     State
	Dialog    sipforge.DialogKey
	Event     sip.EventValue
	Expires   uint32
	StateName string
	Reason    string
	Deadline  time.Time
}

// Subscriber owns one event usage and a reference to its SIP dialog. Do
// not copy a subscriber. Its methods may be called concurrently.
type Subscriber struct {
	mu            sync.Mutex
	service       *Service
	dialog        *sipforge.Dialog
	key           sipforge.DialogKey
	pkg           Package
	refer         bool
	identity      sip.Header
	options       SubscriberOptions
	expires       uint32
	state         State
	reason        string
	primary       sipforge.DialogKey
	initial       *subscribeAttempt
	branches      map[sipforge.DialogKey]*subscriberBranch
	order         []sipforge.DialogKey
	grants        map[sipforge.DialogKey]subscribeGrant
	notify        map[sipforge.DialogKey]*subscriberNotification
	wireNotify    map[*sipforge.Transaction]*subscriberNotification
	registered    bool
	notifications []StateEvent
	notifying     bool
	data          usageModuleData
}

// NewSubscriber creates an unsubmitted usage for a registered event. The
// caller owns the returned usage and can close it without sending. An
// implicit-only package returns ErrImplicitSubscribe.
func (s *Service) NewSubscriber(dialog *sipforge.Dialog, options SubscriberOptions) (*Subscriber, error) {
	return s.newSubscriber(dialog, options, false)
}

// NewReferSubscriber creates an unsubmitted implicit refer usage on dialog.
// It uses the registered refer package and an Event ID determined by the
// admitted REFER. A peer target with a GRUU requires an untagged dialog.
func (s *Service) NewReferSubscriber(dialog *sipforge.Dialog, options SubscriberOptions) (*Subscriber, error) {
	options.Event = sip.EventValue{Name: []byte("refer")}
	options.OmitEventID = false
	options.EnforcePackageOffer = true
	options.KeepRequestedExpires = false
	options.UseGrantedRenewal = true
	return s.newSubscriber(dialog, options, true)
}

func (s *Service) newSubscriber(dialog *sipforge.Dialog, options SubscriberOptions, refer bool) (*Subscriber, error) {
	if s == nil || dialog == nil || dialog.Endpoint() == nil || dialog.Endpoint() != s.Endpoint() {
		return nil, sipforge.ErrInvalidDialog
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, sipforge.ErrEndpointClosed
	}
	pkg, ok := s.packageLocked(string(options.Event.Name))
	if !ok {
		s.mu.RUnlock()
		return nil, fmt.Errorf("%w: subscriber event", ErrUnsupportedPackage)
	}
	if pkg.ImplicitOnly && !refer {
		s.mu.RUnlock()
		return nil, ErrImplicitSubscribe
	}
	held := dialog.Retain()
	s.mu.RUnlock()
	if held == nil {
		return nil, sipforge.ErrDialogState
	}
	if options.RefreshLead < 0 || options.FinalWait < 0 || options.RejectedWait < 0 ||
		options.OmitEventID && options.Event.ID != nil {
		held.Release()
		return nil, ErrInvalidSubscribe
	}
	if options.Event.ID == nil && !options.OmitEventID && !refer {
		options.Event.ID = []byte(rand.Text())
	}
	identity, err := sip.NewEventHeader(options.Event)
	if err != nil {
		held.Release()
		return nil, err
	}
	headers := make([]sip.Header, len(options.Headers))
	for i, row := range options.Headers {
		if row.Type() == sip.HeaderInvalid || reservedSubscribeField(row) {
			held.Release()
			return nil, fmt.Errorf("%w: application SUBSCRIBE headers repeat an owned field or are invalid", sipforge.ErrInvalidTransaction)
		}
		headers[i] = row.Clone()
	}
	options.Headers = headers
	info := held.Info()
	if info.State != sipforge.DialogInitial && info.State != sipforge.DialogEarly && info.State != sipforge.DialogConfirmed {
		held.Release()
		return nil, sipforge.ErrDialogState
	}
	if target, ok := info.Target.AsSIPURI(); ok && info.State != sipforge.DialogInitial {
		if _, gruu := target.Parameter("gr"); gruu {
			if refer {
				held.Release()
				return nil, sipforge.ErrDialogState
			}
			replacement, err := s.endpoint.NewClientDialog(sipforge.ClientDialogOptions{
				LocalText: info.Local.Value(), RemoteText: info.Remote.Value(),
				Contact: info.Contact, Target: info.Target,
			})
			held.Release()
			if err != nil {
				return nil, err
			}
			held, info = replacement, replacement.Info()
		}
	}
	options.Event = sip.EventValue{}
	expires := pkg.DefaultExpires
	if refer {
		expires = 0
	}
	return &Subscriber{
		service: s, dialog: held, key: info.Key, pkg: pkg, identity: identity, refer: refer,
		options: options, expires: expires,
	}, nil
}

// PrepareRefer creates an owned, editable draft of the implicit usage's
// initial REFER. It adds the refer media offer without negotiating a duration.
// The draft owns its application headers. The body follows the ownership
// rules of sip.Message.SetBody. A tagged dialog whose target now has a GRUU
// needs a new, untagged subscriber dialog.
func (s *Subscriber) PrepareRefer(headers []sip.Header, body *sip.Body) (*sipforge.SendContext, error) {
	if s == nil || !s.refer {
		return nil, sipforge.ErrInvalidDialog
	}
	for _, row := range headers {
		if row.Type() == sip.HeaderInvalid || reservedSubscribeField(row) && !strings.EqualFold(string(row.WireName()), "Expires") {
			return nil, fmt.Errorf("%w: application REFER header is invalid or reserved", sipforge.ErrInvalidTransaction)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dialog == nil || s.initial != nil || s.state != Null {
		return nil, sipforge.ErrDialogState
	}
	var out *sipforge.SendContext
	var err error
	if s.key.RemoteTag == "" {
		out, err = s.dialog.PrepareInitialRefer()
	} else {
		method, _ := sip.BorrowMethod([]byte("REFER"))
		out, err = s.dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	}
	if err != nil {
		return nil, err
	}
	message := out.Message()
	if err := s.writePackageOffer(message); err != nil {
		out.Release()
		return nil, err
	}
	for _, row := range headers {
		if err := message.AppendHeader(row); err != nil {
			out.Release()
			return nil, err
		}
	}
	if body != nil {
		if err := message.SetBody(body); err != nil {
			out.Release()
			return nil, err
		}
	}
	return out, nil
}

// Info returns a snapshot, including after closing the usage.
func (s *Subscriber) Info() SubscriberInfo {
	if s == nil {
		return SubscriberInfo{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	info, _ := s.snapshotLocked(s.selectedKeyLocked(sipforge.DialogKey{}))
	return info
}

// Close releases this usage's resources and stops its timers. It is safe
// to call again or from a callback. Callbacks already in progress may finish.
func (s *Subscriber) Close() {
	s.close(false, false)
}

// Terminate ends all live branches locally and stops their timers without
// sending a SIP request. With report set, it queues one state callback per
// ended branch, or one for a usage that has yet to establish a branch.
// Terminal state remains readable. Callbacks in progress may finish.
func (s *Subscriber) Terminate(report bool) {
	s.close(true, report)
}

func (s *Subscriber) close(terminate, report bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	dialog := s.dialog
	if dialog == nil {
		s.mu.Unlock()
		return
	}
	s.unregisterSubscriberLocked()
	s.dialog = nil
	s.notifications = nil
	if terminate {
		s.terminateLocallyLocked()
		if !report {
			s.notifications = nil
		}
	}
	s.stopAttemptLocked(s.initial)
	s.initial = nil
	for _, note := range s.notify {
		s.discardNotifyLocked(note)
	}
	var pending []*sipforge.Transaction
	for tx := range s.wireNotify {
		if held := tx.Retain(); held != nil {
			pending = append(pending, held)
		}
	}
	s.notify, s.wireNotify = nil, nil
	for _, branch := range s.branches {
		branch.notifySnapshot = nil
		s.releaseBranchLocked(branch)
	}
	s.mu.Unlock()
	for _, tx := range pending {
		retireUnansweredNotify(tx)
		tx.Release()
	}
	dialog.Release()
	if report {
		s.flushSubscriber()
	}
}

func (s *Subscriber) terminateLocallyLocked() {
	for _, key := range s.order {
		branch := s.branches[key]
		if branch.state != Terminated {
			branch.deadline = time.Time{}
			s.publishStateLocked(key, branch, Terminated, Terminated.String(), "", nil, nil)
		}
	}
	if s.primary == (sipforge.DialogKey{}) && s.state != Terminated {
		s.publishStateLocked(s.key, nil, Terminated, Terminated.String(), "", nil, nil)
	} else {
		s.state = Terminated
	}
}

// PrepareSubscribe returns an owned, editable request. It stores a supplied
// interval after successful preparation. The usage stays in its current state.
// A REFER branch with no known grant requires an explicit interval.
func (s *Subscriber) PrepareSubscribe(options SubscribeOptions) (*sipforge.SendContext, error) {
	return s.prepareSubscribe(options, false)
}

func (s *Subscriber) prepareSubscribe(options SubscribeOptions, renewal bool) (*sipforge.SendContext, error) {
	if s == nil {
		return nil, sipforge.ErrDialogState
	}
	for _, row := range options.Headers {
		if reservedSubscribeField(row) {
			return nil, fmt.Errorf("%w: application SUBSCRIBE headers repeat an owned field", sipforge.ErrInvalidTransaction)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dialog == nil {
		return nil, sipforge.ErrDialogState
	}
	key := s.selectedKeyLocked(options.Dialog)
	dialog, identity, expires := s.dialog, s.identity, s.expires
	branch := s.branches[key]
	if s.refer && (branch == nil || !branch.hasLastCSeq) {
		return nil, sipforge.ErrDialogState
	}
	if s.refer && !branch.hasGrant && !options.HasExpires {
		// A legacy notification may omit its initial lease. Require an
		// explicit interval until there is a known default for this branch.
		return nil, sipforge.ErrDialogState
	}
	if branch != nil {
		if branch.dialog == nil || branch.state == Terminated {
			return nil, sipforge.ErrDialogState
		}
		dialog, identity, expires = branch.dialog, branch.identity, branch.expires
	} else if key != s.key || s.state == Terminated {
		return nil, sipforge.ErrDialogState
	}
	useGrant := renewal && s.options.UseGrantedRenewal
	if useGrant {
		if branch == nil || branch.grant == 0 {
			return nil, sipforge.ErrDialogState
		}
		expires = branch.grant
	} else if options.HasExpires {
		expires = options.Expires
	}
	var out *sipforge.SendContext
	var err error
	if dialog.Info().State == sipforge.DialogInitial {
		out, err = dialog.PrepareInitialSubscribe()
	} else {
		method, _ := sip.BorrowMethod([]byte("SUBSCRIBE"))
		out, err = dialog.PrepareRequest(method, sipforge.DialogRequestOptions{})
	}
	if err != nil {
		return nil, err
	}
	if err := s.writeSubscribeHeaders(out.Message(), identity, expires, options.Headers); err != nil {
		out.Release()
		return nil, err
	}
	if !useGrant && (!s.options.KeepRequestedExpires || expires != 0) {
		if branch == nil {
			s.expires = expires
		} else {
			branch.expires = expires
		}
	}
	return out, nil
}

func (s *Subscriber) writeSubscribeHeaders(message *sip.Message, identity sip.Header, expires uint32, headers []sip.Header) error {
	if err := message.AppendHeader(identity); err != nil {
		return err
	}
	expiry, _, err := sip.ParseHeaderValue([]byte("Expires"), strconv.AppendUint(nil, uint64(expires), 10))
	if err != nil {
		return err
	}
	if err := message.AppendHeader(expiry); err != nil {
		return err
	}
	if err := s.writePackageOffer(message); err != nil {
		return err
	}
	if names := s.service.AllowEvents(); len(names) != 0 {
		values := make([][]byte, len(names))
		for i, name := range names {
			values[i] = []byte(name)
		}
		allow, err := sip.NewAllowEventsHeader(values...)
		if err != nil {
			return err
		}
		if err := message.AppendHeader(allow); err != nil {
			return err
		}
	}
	for _, list := range [][]sip.Header{s.options.Headers, headers} {
		for _, row := range list {
			if err := message.AppendHeader(row); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Subscriber) writePackageOffer(message *sip.Message) error {
	if len(s.pkg.MediaTypes) == 0 {
		return nil
	}
	accept, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte(strings.Join(s.pkg.MediaTypes, ", ")))
	if err != nil {
		return err
	}
	return message.AppendHeader(accept)
}

func reservedSubscribeField(header sip.Header) bool {
	switch strings.ToLower(string(header.WireName())) {
	case "event", "o", "expires", "accept", "allow-events", "u", "subscription-state",
		"via", "v", "from", "f", "to", "t", "call-id", "i", "cseq", "max-forwards",
		"contact", "m", "route", "content-length", "l":
		return true
	default:
		return false
	}
}
