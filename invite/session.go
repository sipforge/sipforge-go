package invite

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/siprec"
)

// State describes signaling progress for an INVITE session.
type State uint8

const (
	Null         State = iota // The initial request or first response is being prepared.
	Calling                   // The outgoing INVITE is in progress.
	Incoming                  // An initial server response has been sent.
	Early                     // A provisional response established an early dialog.
	Connecting                // A successful initial response awaits confirmation by ACK.
	Confirmed                 // The initial successful response has been acknowledged.
	Disconnected              // The session has ended.
)

// Cause describes the status or local error associated with a transition.
type Cause struct {
	Code     int
	Reason   string
	Err      error
	Received bool
}

// Info is an independently owned snapshot of session signaling state.
type Info struct {
	State         State
	Role          sipforge.TransactionRole
	Dialog        sipforge.DialogKey
	Cause         Cause
	CSeq          uint32
	Participating bool  // Local participation in the confirmed session remains active.
	LocalEnd      Cause // Local end request or dispatch error, independent of the SIP outcome.
	EndStatus     int   // SIP status of the terminating INVITE or BYE when available.
}

// StateEvent describes a state transition. Response is an optional read-only
// snapshot of the received SIP response associated with the transition.
type StateEvent struct {
	Previous, State State
	Cause           Cause
	Response        sipforge.MessageView
}

// OfferEvent associates an owned remote offer with its dialog and CSeq.
type OfferEvent struct {
	Description *sdp.SessionDescription
	Dialog      sipforge.DialogKey
	CSeq        uint32
}

// ExchangeResult reports an initial or modification offer/answer result. Descriptions are
// independent copies. A preview is provisional until the final response.
type ExchangeResult struct {
	Local, Remote *sdp.SessionDescription
	Err           error
	Preview       bool
}

// RecordingRole identifies the local SIPREC participant. Its zero value
// selects the ordinary INVITE session behavior.
type RecordingRole = siprec.Role

const (
	RecordingSRC = siprec.SRC // Session Recording Client.
	RecordingSRS = siprec.SRS // Session Recording Server.
)

// SessionOptions defines optional application callbacks. A callback borrows
// the session for the call and can Retain it. State, offer, exchange and ACK
// callbacks are ordered per session. Transaction callbacks run synchronously
// in the transaction's event lane and borrow the transaction and its event
// context. Callbacks can operate on the session or prepare a response. They
// must return promptly and must not wait for endpoint shutdown. OnOfferDetail
// takes precedence over OnOffer; OnACK delegates the initial success ACK.
type SessionOptions struct {
	OnState       func(*Session, StateEvent)
	OnTransaction func(*Session, *sipforge.Transaction, sipforge.TransactionEvent)
	OnOffer       func(*Session, *sdp.SessionDescription)
	OnOfferDetail func(*Session, OfferEvent)
	OnExchange    func(*Session, ExchangeResult)
	OnACK         func(*Session)
	// OnRedirect offers a temporary redirect candidate before following it.
	// It runs in the session's ordered callback lane.
	OnRedirect func(*Session, RedirectEvent) RedirectAction
	// RedirectLimit bounds the number of unique targets including the initial
	// URI. Zero uses the default limit. Negative values are invalid.
	RedirectLimit int
	// OnReinvite selects response control for a remote modification. It runs
	// after any incoming offer callback in the same ordered lane. Without
	// this callback the service sends a success once an answer is available.
	OnReinvite func(*Session, ReinviteEvent) ReinviteMode
	// LocalReinviteOffer selects the offer for an incoming offerless request.
	// The active local description is used when this callback is nil.
	LocalReinviteOffer func(*Session, ReinviteEvent) (*sdp.SessionDescription, error)
	// Reliability selects the session's 100rel policy. Enable reliable
	// progress on the service before using a supporting or requiring policy.
	Reliability ReliabilityPolicy
	// OnUpdate controls an incoming UPDATE after any offer notification.
	// A nil callback automatically submits an available answer or bodyless success.
	OnUpdate func(*Session, UpdateEvent) UpdateMode
	// SessionTimer controls negotiation and maintenance on this session.
	SessionTimer SessionTimerOptions
	// TrickleICE controls this session's SIP trickle-ice option policy.
	TrickleICE TrickleICEPolicy
	// RecordingRole binds the native initial offer, answer and wire checks
	// to one recording participant. Use the recording service for preparation.
	RecordingRole RecordingRole
	// RecordingUpdates configures metadata processing on a recording dialog.
	RecordingUpdates RecordingUpdateOptions
	// RecvInfo is the initial receive willingness. Nil omits the header.
	// An empty non-nil list announces no packages. The session copies it.
	RecvInfo []string
	// OnInfo selects the final status for an application INFO request.
	// It receives an owned request snapshot. Returning zero selects 200.
	OnInfo func(*Session, InfoEvent) int
	// OnTrickle receives ordered candidate additions and completion from
	// the peer's current ICE generation after SIP response submission.
	OnTrickle func(*Session, TrickleEvent)
}

// Service owns the INVITE session registry of an endpoint. Its methods may
// be called concurrently. The endpoint shuts down the service.
type Service struct {
	endpoint          *sipforge.Endpoint
	mu                sync.Mutex
	sessions          map[sessionKey]*sessionRecord
	serverINVITEs     map[sipforge.TransactionKey]*serverInviteMembership
	closed            bool
	reliableEnabled   atomic.Bool
	updateEnabled     atomic.Bool
	timerEnabled      atomic.Bool
	trickleAdvertised atomic.Bool
	timerNow          func() time.Time
	timerAfter        func(*sipforge.Dialog, time.Duration, func()) (func(), error)
}

type sessionKey struct{ callID, localTag string }

func sessionKeyFor(key sipforge.DialogKey) sessionKey {
	return sessionKey{callID: key.CallID, localTag: key.LocalTag}
}

// NewService registers the INVITE session service on endpoint. Each endpoint
// supports one service. Call NewService outside an endpoint callback.
func NewService(endpoint *sipforge.Endpoint) (*Service, error) {
	if endpoint == nil {
		return nil, sipforge.ErrDialogState
	}
	service := &Service{endpoint: endpoint, sessions: make(map[sessionKey]*sessionRecord)}
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name:             "sipforge.invite.sessions",
		ReceiveRequest:   service.receiveSessionRequest,
		TransmitRequest:  service.prepareSessionWireRequest,
		TransmitResponse: service.prepareSessionWireResponse,
		EncodedRequest:   service.guardInviteRequest,
		EncodedResponse:  service.guardInviteResponse,
		Stop: func(*sipforge.Endpoint) error {
			service.shutdown()
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return service, nil
}

// Endpoint returns the endpoint that owns this INVITE service.
func (s *Service) Endpoint() *sipforge.Endpoint {
	if s == nil {
		return nil
	}
	return s.endpoint
}

// Session is a handle to an INVITE session. Do not copy a handle. Release an
// owned handle, and serialize its Release with other operations on it. Use
// retained handles to share a session among independent owners.
type Session struct {
	record   *sessionRecord
	owned    bool
	released atomic.Bool
}

type sessionRecord struct {
	service *Service
	key     sessionKey
	role    sipforge.TransactionRole
	options SessionOptions

	// References and protocol ownership share the service registry lock.
	refs        int
	protocol    bool
	established bool

	mu                                sync.Mutex
	dialog                            *sipforge.Dialog
	state                             State
	cause                             Cause
	cseq                              uint32
	localActive, remoteActive         *sdp.SessionDescription
	pendingRemoteOffer, pendingAnswer *sdp.SessionDescription
	rejectAnswer                      bool
	client                            clientSessionState
	server                            serverSessionState
	reliableClient                    reliableClientState
	reliableServer                    reliableServerState
	update                            updateSessionState
	timer                             sessionTimerState
	trickle                           trickleSessionState
	info                              infoSessionState
	infoProgress                      map[sipforge.DialogKey]*infoDialogProgress
	trickleMedia                      trickleMediaState
	end                               sessionEndState
	mod                               *modification
	reinviteRetry                     *reinviteRetry
	serverReinvites                   map[*sipforge.Transaction]*modification
	serverReinviteReplays             map[uint32]*modification
	notifications                     []func(*Session)
	notifying                         bool
}

// NewClient associates a client session with an initial dialog on the
// service's endpoint. The caller owns the returned session.
func (s *Service) NewClient(dialog *sipforge.Dialog, options SessionOptions) (*Session, error) {
	if options.RedirectLimit < 0 {
		return nil, sipforge.ErrInvalidTransaction
	}
	r, session, err := s.newSession(dialog, sipforge.TransactionClient, options)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	err = r.reserveDialogEndLocked(r.dialog)
	r.mu.Unlock()
	if err != nil {
		session.Release()
		return nil, err
	}
	return session, nil
}

func (s *Service) newSession(dialog *sipforge.Dialog, role sipforge.TransactionRole, options SessionOptions) (*sessionRecord, *Session, error) {
	if s == nil || dialog == nil || dialog.Endpoint() != s.endpoint {
		return nil, nil, sipforge.ErrDialogState
	}
	if options.RecordingRole != 0 && !options.RecordingRole.Valid() {
		return nil, nil, sipforge.ErrInvalidTransaction
	}
	if err := s.validateReliability(options.Reliability); err != nil {
		return nil, nil, err
	}
	timerOptions, err := s.validateSessionTimer(options.SessionTimer)
	if err != nil {
		return nil, nil, err
	}
	options.SessionTimer = timerOptions
	if options.TrickleICE > TrickleICERequired {
		return nil, nil, ErrInvalidTrickleICE
	}
	recvInfo, err := normalizeRecvInfo(options.RecvInfo)
	if err != nil {
		return nil, nil, err
	}
	options.RecvInfo = nil
	info := dialog.Info()
	key := sessionKeyFor(info.Key)
	if info.State != sipforge.DialogInitial || info.Role != role || key.callID == "" || key.localTag == "" {
		return nil, nil, sipforge.ErrDialogState
	}
	held := dialog.Retain()
	if held == nil {
		return nil, nil, sipforge.ErrDialogState
	}
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		held.Release()
		return nil, nil, sipforge.ErrEndpointClosed
	case s.sessions[key] != nil:
		s.mu.Unlock()
		held.Release()
		return nil, nil, sipforge.ErrDialogState
	}
	r := &sessionRecord{
		service: s, key: key, role: role, options: options, refs: 1, dialog: held,
		trickle: trickleSessionState{desired: recvInfo},
	}
	s.sessions[key] = r
	s.mu.Unlock()
	return r, &Session{record: r, owned: true}, nil
}

// FindSession returns an owned session associated with dialog, or nil if no
// live association exists. A selected successful branch becomes the dialog
// used for lookup.
func (s *Service) FindSession(dialog *sipforge.Dialog) *Session {
	if s == nil || dialog == nil || dialog.Endpoint() != s.endpoint {
		return nil
	}
	key := dialog.Info().Key
	s.mu.Lock()
	r := s.sessions[sessionKeyFor(key)]
	if s.closed || r == nil {
		s.mu.Unlock()
		return nil
	}
	r.refs++
	s.mu.Unlock()

	r.mu.Lock()
	matches := r.dialog.Info().Key == key
	r.mu.Unlock()
	if !matches {
		r.release(false)
		return nil
	}
	return &Session{record: r, owned: true}
}

func (s *Session) session() (*sessionRecord, error) {
	if s == nil || s.record == nil || s.released.Load() {
		return nil, sipforge.ErrDialogState
	}
	return s.record, nil
}

// Info returns the current signaling state, or an empty snapshot for a
// released or invalid handle.
func (s *Session) Info() Info {
	r, err := s.session()
	if err != nil {
		return Info{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return Info{
		State: r.state, Role: r.role, Dialog: r.dialog.Info().Key, Cause: r.cause, CSeq: r.cseq,
		Participating: r.state == Confirmed && !r.end.participationEnded && !r.end.automatic,
		LocalEnd:      r.end.localCause, EndStatus: r.end.status,
	}
}

// Retain returns an independently owned reference, or nil for an invalid
// handle. The returned reference must be released.
func (s *Session) Retain() *Session {
	r, err := s.session()
	if err != nil || !r.retain() {
		return nil
	}
	return &Session{record: r, owned: true}
}

// Release drops an owned handle and reports whether it was the final
// reference. It is safe to release a nil, borrowed or already released handle.
func (s *Session) Release() bool {
	if s == nil || !s.owned || s.record == nil || s.released.Swap(true) {
		return false
	}
	return s.record.release(false)
}

// Dialog returns an independently owned handle for the current dialog, or nil
// for an invalid session. The returned handle must be released.
func (s *Session) Dialog() *sipforge.Dialog {
	r, err := s.session()
	if err != nil {
		return nil
	}
	return r.currentDialog()
}

func (r *sessionRecord) currentDialog() *sipforge.Dialog {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dialog.Retain()
}

func (r *sessionRecord) selectDialog(dialog *sipforge.Dialog) error {
	if dialog == nil || dialog.Endpoint() != r.service.endpoint {
		return sipforge.ErrDialogState
	}
	next := dialog.Retain()
	if next == nil {
		return sipforge.ErrDialogState
	}
	r.mu.Lock()
	if r.state == Disconnected || sessionKeyFor(next.Info().Key) != r.key {
		r.mu.Unlock()
		next.Release()
		return sipforge.ErrDialogState
	}
	nextKey := next.Info().Key
	previousProgress := r.infoProgress[nextKey]
	if _, err := r.reserveInfoProgressLocked(next); err != nil {
		r.mu.Unlock()
		next.Release()
		return err
	}
	if err := r.reserveDialogEndLocked(next); err != nil {
		if previousProgress == nil {
			r.dropInfoProgressLocked(nextKey)
		}
		r.mu.Unlock()
		next.Release()
		return err
	}
	previous := r.dialog
	r.dialog = next
	previousKey := previous.Info().Key
	changed := previousKey != next.Info().Key
	var cancel context.CancelFunc
	if changed {
		r.cancelUpdateRetryLocked()
		cancel = r.supersedeClientUpdateLocked(previousKey)
		r.resetSessionTimerBranchLocked()
	}
	r.mu.Unlock()
	previous.Release()
	if cancel != nil {
		cancel()
	}
	if changed {
		r.endSupersededServerUpdate(previousKey)
	}
	return nil
}

func (r *sessionRecord) retain() bool {
	r.service.mu.Lock()
	defer r.service.mu.Unlock()
	if r.refs == 0 {
		return false
	}
	r.refs++
	return true
}

func (r *sessionRecord) holdProtocol() bool {
	r.service.mu.Lock()
	defer r.service.mu.Unlock()
	if r.service.closed || r.refs == 0 {
		return false
	}
	if !r.protocol {
		r.protocol = true
		r.refs++
	}
	return true
}

func (r *sessionRecord) releaseProtocol() { r.release(true) }

func (r *sessionRecord) release(protocol bool) bool {
	s := r.service
	s.mu.Lock()
	if protocol {
		if !r.protocol {
			s.mu.Unlock()
			return false
		}
		r.protocol = false
	}
	r.refs--
	final := r.refs == 0
	if final {
		delete(s.sessions, r.key)
	}
	s.mu.Unlock()
	if final {
		r.discardClientUpdates()
		r.discardServerUpdates()
		r.discardReliableClientProgress()
		r.discardReliableServerProgress()
		r.discardClientReinvites()
		r.discardServerReinvites()
		r.releaseClientResources()
		r.releaseServerResources()
		r.releaseEstablishedEnd()
		r.mu.Lock()
		r.releaseInfoProgressLocked()
		r.mu.Unlock()
		r.dialog.Release()
	}
	return final
}

func (s *Service) shutdown() {
	s.mu.Lock()
	s.closed = true
	records := make([]*sessionRecord, 0, len(s.sessions))
	for _, record := range s.sessions {
		record.refs++
		records = append(records, record)
	}
	s.mu.Unlock()
	for _, record := range records {
		record.disconnect(Cause{Err: sipforge.ErrEndpointClosed}, nil)
		record.discardClientUpdates()
		record.discardServerUpdates()
		record.discardReliableClientProgress()
		record.discardReliableServerProgress()
		record.discardServerReinvites()
		record.releaseClientResources()
		record.releaseServerResources()
		record.releaseEstablishedEnd()
		record.releaseProtocol()
		record.release(false)
	}
}

func (r *sessionRecord) emitLocked(callback func(*Session)) {
	r.notifications = append(r.notifications, callback)
}

func (r *sessionRecord) setStateLocked(state State, cause Cause, response sipforge.MessageView) {
	if r.state == state || r.state == Disconnected {
		return
	}
	event := StateEvent{Previous: r.state, State: state, Cause: cause, Response: response}
	r.state, r.cause = state, cause
	switch state {
	case Disconnected:
		r.stopSessionTimersLocked()
		r.trickle.serverEarly = trickleBranch{}
		r.releaseInfoProgressLocked()
	case Confirmed:
		r.kickTrickleQueueLocked()
	}
	if callback := r.options.OnState; callback != nil {
		r.emitLocked(func(session *Session) { callback(session, event) })
	}
}

// Rebind before writing a fresh initial attempt with a new From tag. Hold
// r.mu across the registry update and the dialog/attempt replacement.
func (r *sessionRecord) rebindSessionKeyLocked(key sessionKey) error {
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.sessions[r.key] != r {
		return sipforge.ErrEndpointClosed
	}
	if existing := s.sessions[key]; existing != nil {
		if existing == r {
			return nil
		}
		return sipforge.ErrDialogState
	}
	delete(s.sessions, r.key)
	r.key = key
	s.sessions[key] = r
	return nil
}

func (r *sessionRecord) disconnect(cause Cause, response sipforge.MessageView) {
	r.mu.Lock()
	r.setStateLocked(Disconnected, cause, response)
	r.mu.Unlock()
	r.flushNotifications()
	r.releaseEstablishedEnd()
}

func (r *sessionRecord) flushNotifications() {
	if !r.retain() {
		return
	}
	defer r.release(false)
	r.mu.Lock()
	if r.notifying {
		r.mu.Unlock()
		return
	}
	r.notifying = true
	for len(r.notifications) > 0 {
		next := r.notifications[0]
		r.notifications[0] = nil
		r.notifications = r.notifications[1:]
		r.mu.Unlock()
		r.withBorrowedSession(next)
		r.mu.Lock()
	}
	r.notifications = nil
	r.notifying = false
	r.mu.Unlock()
}

func (r *sessionRecord) withBorrowedSession(callback func(*Session)) {
	session := &Session{record: r}
	defer session.released.Store(true)
	callback(session)
}

func (r *sessionRecord) reportTransaction(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
	callback := r.options.OnTransaction
	if callback == nil || !r.retain() {
		return
	}
	defer r.release(false)
	r.withBorrowedSession(func(session *Session) { callback(session, tx, event) })
}

func snapshotSessionResponse(in *sipforge.ReceiveContext) sipforge.MessageView {
	if in == nil || in.Message() == nil {
		return nil
	}
	message, err := in.Message().Clone()
	if err != nil {
		return nil
	}
	return message.ReadOnlyView()
}
