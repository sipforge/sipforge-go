package invite

import (
	"errors"
	"fmt"
	"slices"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const trickleOption = "trickle-ice"

// ErrInvalidTrickleICE identifies invalid Trickle ICE policy, SDP or SIP
// option and package negotiation.
var ErrInvalidTrickleICE = errors.New("invalid SIP Trickle ICE negotiation")

// TrickleICEPolicy controls a session's support and outgoing requirement
// for the SIP trickle-ice option.
type TrickleICEPolicy uint8

const (
	TrickleICEDisabled  TrickleICEPolicy = iota // The session does not process a peer requirement.
	TrickleICESupported                         // The session accepts the optional extension.
	TrickleICERequired                          // The session also requires it on outgoing INVITE.
)

// InfoPackageSet is an owned snapshot of one Recv-Info announcement. A
// present set with no packages explicitly withdraws willingness. Names are
// case-sensitive.
type InfoPackageSet struct {
	Present  bool
	Packages []string
}

// TrickleInfo reports independent SIP option evidence and Info Package
// receive willingness for one dialog. Consistent is false after conflicting
// or incomplete evidence in the selected invitation exchange.
type TrickleInfo struct {
	Policy        TrickleICEPolicy
	PeerSupport   sipforge.CapabilitySupport
	LocalRecvInfo InfoPackageSet
	PeerRecvInfo  InfoPackageSet
	Consistent    bool
}

// AdvertiseTrickleICE advertises trickle-ice on the service endpoint's INVITE
// and OPTIONS messages. It is safe to call concurrently or repeatedly. Set
// session policy and package receive willingness through SessionOptions.
func (s *Service) AdvertiseTrickleICE() error {
	if s == nil || s.endpoint == nil {
		return sipforge.ErrEndpointClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sipforge.ErrEndpointClosed
	}
	if s.trickleAdvertised.Load() {
		return nil
	}
	if !s.endpoint.HasCapability(sip.HeaderSupported, []byte(trickleOption)) {
		if err := s.endpoint.AddCapabilities(sip.HeaderSupported, []byte(trickleOption)); err != nil {
			return err
		}
	}
	if !s.endpoint.HasCapability(sip.HeaderAllow, []byte("INFO")) {
		if err := s.endpoint.AddCapabilities(sip.HeaderAllow, []byte("INFO")); err != nil {
			return err
		}
	}
	s.trickleAdvertised.Store(true)
	return nil
}

// SetRecvInfo selects the local receive set for future invitation exchanges.
// A nil list omits the announcement on locally originated drafts. A non-nil
// empty list explicitly withdraws willingness. The session owns a copy.
func (s *Session) SetRecvInfo(packages []string) error {
	r, err := s.session()
	if err != nil {
		return err
	}
	set, err := normalizeRecvInfo(packages)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == Disconnected {
		return sipforge.ErrDialogState
	}
	previous := r.trickle.desired
	r.trickle.desired = set
	if _, err := r.reserveInfoProgressLocked(r.dialog); err != nil {
		r.trickle.desired = previous
		return err
	}
	return nil
}

// TrickleInfo returns the independent option and receive sets for the
// session's current dialog, or the zero value for an invalid session.
func (s *Session) TrickleInfo() TrickleInfo {
	r, err := s.session()
	if err != nil {
		return TrickleInfo{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	info, _ := r.trickleInfoLocked(r.dialog.Info().Key)
	return info
}

// TrickleInfoFor returns the known snapshot for the current dialog or a
// tracked early fork of the current INVITE attempt. Its lists belong to
// the caller.
func (s *Session) TrickleInfoFor(key sipforge.DialogKey) (TrickleInfo, bool) {
	r, err := s.session()
	if err != nil {
		return TrickleInfo{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trickleInfoLocked(key)
}

func (r *sessionRecord) trickleInfoLocked(key sipforge.DialogKey) (TrickleInfo, bool) {
	policy := r.options.TrickleICE
	if r.trickle.committed.key == key && key != (sipforge.DialogKey{}) {
		return r.trickle.committed.info(policy), true
	}
	if early := r.trickle.serverEarly; early.key == key && key != (sipforge.DialogKey{}) {
		return early.info(policy), true
	}
	if attempt := r.client.attempt; attempt != nil && r.state != Disconnected {
		if attempt.forks[key] != nil || r.updateLostEarlyLocked(key, r.cseq) {
			return TrickleInfo{}, false
		}
		if branch, found := attempt.trickle.branches[key]; found {
			return branch.info(policy), true
		}
	}
	if key == r.dialog.Info().Key {
		return TrickleInfo{Policy: policy, Consistent: true}, true
	}
	return TrickleInfo{}, false
}

func (s *Service) prepareSessionWireRequest(out *sipforge.SendContext) error {
	if err := s.advertiseSessionTimerRequest(out); err != nil {
		return err
	}
	if isInfoMethod(out.Message().Method()) {
		return s.prepareInfoRequestWire(out)
	}
	if !s.trickleAdvertised.Load() {
		return nil
	}
	message := out.Message()
	if method := message.Method().Kind(); method == sip.MethodInvite || method == sip.MethodOptions {
		return advertiseTrickleEndpoint(message)
	}
	return nil
}

func (s *Service) prepareSessionWireResponse(out *sipforge.SendContext) error {
	if !s.trickleAdvertised.Load() {
		return nil
	}
	message := out.Message()
	_, _, method := invitationWireIdentity(message, true)
	if method == sip.MethodInvite || method == sip.MethodOptions {
		return advertiseTrickleEndpoint(message)
	}
	return nil
}

func advertiseTrickleEndpoint(message *sip.Message) error {
	if err := setTrickleOption(message, sip.HeaderSupported, true); err != nil {
		return err
	}
	return advertiseInfoMethod(message)
}

func advertiseInfoMethod(message *sip.Message) error {
	if hasReliableToken(message, sip.HeaderAllow, "INFO") {
		return nil
	}
	return setReliableToken(message, sip.HeaderAllow, "Allow", "INFO", true)
}

func (s *Service) checkTrickleWire(message *sip.Message, expected trickleWire) error {
	actual, err := parseTrickleWire(message)
	if err != nil {
		return err
	}
	expected.supported = expected.supported || s.trickleAdvertised.Load()
	if actual.supported != expected.supported || actual.required != expected.required ||
		!sameRecvInfo(actual.recv, expected.recv) {
		return fmt.Errorf("%w: encoded INVITE message changed trickle-ice or Recv-Info", ErrInvalidTrickleICE)
	}
	return nil
}

func (s *Service) checkTrickleAdvertisement(out *sipforge.SendContext, method sip.MethodKind) error {
	if !s.trickleAdvertised.Load() || method != sip.MethodInvite && method != sip.MethodOptions {
		return nil
	}
	message, err := sip.Parse(out.EncodedBytes())
	if err != nil {
		return err
	}
	actual, _ := parseTrickleWire(message)
	if !actual.supported {
		return fmt.Errorf("%w: encoded message omitted trickle-ice from Supported", ErrInvalidTrickleICE)
	}
	return nil
}

func cloneInfoPackages(set InfoPackageSet) InfoPackageSet {
	set.Packages = slices.Clone(set.Packages)
	return set
}
