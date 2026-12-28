package invite

import (
	"slices"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const infoDialogLimit = 64

// The session mutex protects each branch and its readiness evidence.
type infoDialogProgress struct {
	dialog  *sipforge.Dialog
	usage   *sipforge.DialogUsage
	preview *infoProvisionalReplay

	local, remote *sdp.SessionDescription
	peerRequest   bool
	clientReady   bool
	reliable      bool
	reliableReady bool
}

// CanTrickle reports whether the session can send a candidate report on the
// given dialog. A zero key selects the current dialog. Candidate additions
// may be queued before readiness when an applicable local description exists.
func (s *Session) CanTrickle(key sipforge.DialogKey) bool {
	r, err := s.session()
	if err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if key == (sipforge.DialogKey{}) {
		key = r.dialog.Info().Key
	}
	return r.canTrickleLocked(key)
}

func (r *sessionRecord) reserveInfoProgressLocked(dialog *sipforge.Dialog) (*infoDialogProgress, error) {
	if r.options.OnInfo == nil && r.options.OnTrickle == nil && r.options.TrickleICE == TrickleICEDisabled &&
		!r.service.trickleAdvertised.Load() && !r.trickle.desired.Present {
		return nil, nil
	}
	key := dialog.Info().Key
	if key.RemoteTag == "" {
		return nil, nil
	}
	if progress := r.infoProgress[key]; progress != nil {
		return progress, nil
	}
	if len(r.infoProgress) >= infoDialogLimit {
		return nil, sipforge.ErrEndpointCapacity
	}
	held := dialog.Retain()
	if held == nil {
		return nil, sipforge.ErrDialogState
	}
	usage, err := r.registerInfoUsage(dialog)
	if err != nil {
		held.Release()
		return nil, err
	}
	progress := &infoDialogProgress{dialog: held, usage: usage}
	if r.infoProgress == nil {
		r.infoProgress = make(map[sipforge.DialogKey]*infoDialogProgress)
	}
	r.infoProgress[key] = progress
	return progress, nil
}

func (r *sessionRecord) infoDialogLocked(key sipforge.DialogKey) *sipforge.Dialog {
	info := r.dialog.Info()
	if key == (sipforge.DialogKey{}) {
		key = info.Key
	}
	if r.state == Disconnected || r.end.participationEnded || r.end.automatic || key.RemoteTag == "" {
		return nil
	}
	dialog := r.dialog
	if key != info.Key {
		progress := r.infoProgress[key]
		if progress == nil {
			return nil
		}
		dialog, info = progress.dialog, progress.dialog.Info()
	}
	if info.State != sipforge.DialogEarly && info.State != sipforge.DialogConfirmed {
		return nil
	}
	if attempt := r.client.attempt; attempt != nil &&
		(attempt.forks[key] != nil || r.updateLostEarlyLocked(key, r.cseq)) {
		return nil
	}
	return dialog.Retain()
}

func (r *sessionRecord) trickleDescriptionsLocked(key sipforge.DialogKey) (local, remote *sdp.SessionDescription) {
	if key == r.dialog.Info().Key {
		if r.localActive != nil && r.remoteActive != nil {
			return r.localActive, r.remoteActive
		}
		if r.role == sipforge.TransactionServer && r.pendingRemoteOffer != nil {
			local = r.pendingAnswer
			if r.server.preview != nil {
				local = r.server.preview
			}
			return local, r.pendingRemoteOffer
		}
	}
	if progress := r.infoProgress[key]; progress != nil {
		return progress.local, progress.remote
	}
	return nil, nil
}

func (r *sessionRecord) setActiveDescriptionsLocked(local, remote *sdp.SessionDescription) {
	r.localActive, r.remoteActive = local, remote
	r.seedTrickleDescriptionsLocked(r.dialog.Info().Key, local, remote)
}

func (r *sessionRecord) carryTrickledBodyLocked(key sipforge.DialogKey, out *sipforge.SendContext, description *sdp.SessionDescription, isOffer bool) (*sdp.SessionDescription, error) {
	carried, err := r.carryTrickledDescriptionLocked(key, description, isOffer)
	if err == nil && carried != description {
		err = setReinviteBody(out, carried)
	}
	return carried, err
}

func (r *sessionRecord) canTrickleLocked(key sipforge.DialogKey) bool {
	if r.options.TrickleICE == TrickleICEDisabled {
		return false
	}
	dialog := r.infoDialogLocked(key)
	if dialog == nil {
		return false
	}
	defer dialog.Release()
	info, found := r.trickleInfoLocked(key)
	if !found || !info.Consistent || info.PeerSupport != sipforge.CapabilitySupported ||
		!slices.Contains(info.PeerRecvInfo.Packages, trickleOption) {
		return false
	}
	local, remote := r.trickleDescriptionsLocked(key)
	if !hasTrickleDescription(local) || remote != nil && !hasTrickleDescription(remote) {
		return false
	}
	if dialog.Info().State == sipforge.DialogConfirmed && r.state == Confirmed {
		return key == r.dialog.Info().Key
	}
	progress := r.infoProgress[key]
	if progress == nil {
		return false
	}
	if r.role == sipforge.TransactionClient {
		return progress.clientReady
	}
	if progress.reliable {
		return progress.reliableReady
	}
	return progress.peerRequest
}

func hasTrickleDescription(description *sdp.SessionDescription) bool {
	if description == nil {
		return false
	}
	hasOption := func(attributes []sdp.Attribute) bool {
		for _, attribute := range attributes {
			if attribute.Key == sdp.AttrKeyICEOptions {
				for option := range strings.FieldsSeq(attribute.Value) {
					if option == trickleICEAttributeOption {
						return true
					}
				}
			}
		}
		return false
	}
	sections, err := InspectICE(description)
	if err != nil {
		return false
	}
	sessionOption := hasOption(description.Attributes)
	enabled := false
	for i, section := range sections {
		if !section.Enabled() {
			continue
		}
		enabled = true
		if !sessionOption && !hasOption(description.MediaDescriptions[i].Attributes) {
			return false
		}
	}
	return enabled
}

func (r *sessionRecord) noteInfoPeerRequest(key sipforge.DialogKey, method sip.Method) {
	r.mu.Lock()
	if progress := r.infoProgress[key]; progress != nil && !progress.peerRequest {
		progress.peerRequest = true
		r.kickTrickleQueueLocked()
	}
	r.mu.Unlock()
	if !isInfoMethod(method) {
		r.flushNotifications()
	}
}

func (r *sessionRecord) dropInfoProgressLocked(key sipforge.DialogKey) {
	if progress := r.infoProgress[key]; progress != nil {
		delete(r.infoProgress, key)
		if progress.preview != nil {
			progress.preview.wire.Release()
		}
		progress.usage.Release()
		progress.dialog.Release()
	}
	r.dropTrickleMediaLocked(key)
}

func (r *sessionRecord) releaseInfoProgressLocked() {
	for key := range r.infoProgress {
		r.dropInfoProgressLocked(key)
	}
	r.dropTrickleMediaLocked(sipforge.DialogKey{})
}
