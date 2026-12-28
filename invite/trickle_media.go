package invite

import (
	"fmt"
	"slices"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
)

const (
	trickleMediaLimit          = 64
	trickleMediaCandidateLimit = 256
	trickleMediaBytes          = 64 << 10
	trickleMediaNotifyLimit    = 64
)

// TrickleEvent contains the new remote candidates for one media section,
// in received order. EndOfCandidates follows those candidates when both
// are present. The callback owns its candidate slice.
type TrickleEvent struct {
	Dialog          sipforge.DialogKey
	MID             string
	Credentials     ICECredentials
	Candidates      []string
	EndOfCandidates bool
}

// The session mutex protects each branch, the notification order and the
// single outstanding INFO lease shared by the branches.
type trickleMediaState struct {
	branches    map[sipforge.DialogKey]*trickleMediaBranch
	queued      []sipforge.DialogKey
	pending     *trickleMediaSend
	startQueued bool
	deliveries  []*trickleDelivery
}

type trickleMediaBranch struct {
	local, remote trickleMediaDirection
	retry         *trickleMediaSend
}

type trickleMediaDirection struct {
	description *sdp.SessionDescription
	credentials ICECredentials
	media       map[string]*trickleMediaScope
	order       []string
}

type trickleMediaScope struct {
	effective, explicit ICECredentials
	mediaLine           string
	candidates          []string
	keys                map[trickleCandidateIdentity]struct{}
	closed              bool

	// Report evidence belongs only to the local direction. In particular,
	// an addition still queued behind another INFO is not full SDP evidence.
	reported       []string
	reportedClosed bool
}

type trickleDelivery struct {
	key    sipforge.DialogKey
	events []TrickleEvent
	ready  bool
}

// Record each wire-applied full description even when no INFO was needed
// at the time. A later SDP can keep its ICE generation while omitting prior
// candidates or the completion marker.
func (r *sessionRecord) seedTrickleDescriptionsLocked(key sipforge.DialogKey, local, remote *sdp.SessionDescription) {
	if key.RemoteTag == "" || local == nil && remote == nil {
		return
	}
	if r.trickleMedia.branches[key] == nil && r.options.TrickleICE == TrickleICEDisabled &&
		!slices.Contains(r.trickle.desired.Packages, trickleOption) &&
		!hasTrickleDescription(local) && !hasTrickleDescription(remote) {
		return
	}
	branch, err := r.trickleMediaBranchLocked(key)
	if err != nil {
		return
	}
	if local != nil {
		_ = branch.local.sync(local)
	}
	if remote != nil {
		_ = branch.remote.sync(remote)
	}
}

func (b *trickleMediaBranch) sync(local, remote *sdp.SessionDescription) error {
	next := *b
	if err := next.local.sync(local); err != nil {
		return err
	}
	if err := next.remote.sync(remote); err != nil {
		return err
	}
	*b = next
	return nil
}

func (d *trickleMediaDirection) allowsMID(mid string) bool {
	return d == nil || d.description == nil || d.media[mid] != nil
}

func (r *sessionRecord) trickleMediaBranchLocked(key sipforge.DialogKey) (*trickleMediaBranch, error) {
	state := &r.trickleMedia
	if branch := state.branches[key]; branch != nil {
		return branch, nil
	}
	if len(state.branches) >= trickleBranchLimit {
		return nil, sipforge.ErrEndpointCapacity
	}
	if state.branches == nil {
		state.branches = make(map[sipforge.DialogKey]*trickleMediaBranch)
	}
	branch := new(trickleMediaBranch)
	state.branches[key] = branch
	return branch, nil
}

func (r *sessionRecord) dropTrickleMediaLocked(key sipforge.DialogKey) {
	state := &r.trickleMedia
	if key == (sipforge.DialogKey{}) {
		state.branches = nil
		state.queued = nil
		state.deliveries = nil
		return
	}
	delete(state.branches, key)
	state.queued = slices.DeleteFunc(state.queued, func(queued sipforge.DialogKey) bool { return queued == key })
	// An admitted INFO keeps the global lease until its transaction settles.
	// Drop effects for dead dialogs without blocking the remaining branches.
	for _, delivery := range state.deliveries {
		if delivery.key == key {
			delivery.events = nil
			delivery.ready = true
		}
	}
	r.publishReadyTrickleDeliveriesLocked()
}

func (d *trickleMediaDirection) sync(description *sdp.SessionDescription) error {
	if description == d.description {
		return nil
	}
	if description == nil {
		*d = trickleMediaDirection{}
		return nil
	}
	if len(description.MediaDescriptions) > trickleMediaLimit {
		return sipforge.ErrEndpointCapacity
	}
	sections, err := InspectICE(description)
	if err != nil {
		return err
	}
	credentials, err := inspectICECredentials(description.Attributes)
	if err != nil {
		return err
	}
	next := trickleMediaDirection{
		description: description, credentials: credentials,
		media: make(map[string]*trickleMediaScope, len(sections)),
	}
	for i, section := range sections {
		if section.MID == "" || !section.Enabled() {
			continue
		}
		medium := description.MediaDescriptions[i]
		explicit, err := inspectICECredentials(medium.Attributes)
		if err != nil {
			return err
		}
		scope := &trickleMediaScope{
			effective: section.Credentials, explicit: explicit, mediaLine: medium.MediaName.String(),
			keys: make(map[trickleCandidateIdentity]struct{}),
		}
		if previous := d.media[section.MID]; previous != nil {
			ufragChanged := previous.effective.UsernameFragment != section.Credentials.UsernameFragment
			passwordChanged := previous.effective.Password != section.Credentials.Password
			if ufragChanged != passwordChanged {
				return fmt.Errorf("%w: incomplete ICE restart for %q", ErrInvalidICE, section.MID)
			}
			if !ufragChanged {
				scope = previous.clone()
				scope.explicit, scope.mediaLine = explicit, medium.MediaName.String()
			}
		}
		for _, raw := range section.Candidates {
			key, err := trickleCandidateKey(raw)
			if err != nil {
				return err
			}
			scope.add(key, raw)
		}
		scope.closed = scope.closed || section.EndOfCandidates
		next.media[section.MID] = scope
		next.order = append(next.order, section.MID)
	}
	if !next.withinBudget() {
		return sipforge.ErrEndpointCapacity
	}
	*d = next
	return nil
}

func (d *trickleMediaDirection) clone() trickleMediaDirection {
	next := *d
	next.media = make(map[string]*trickleMediaScope, len(d.media))
	for mid, scope := range d.media {
		next.media[mid] = scope.clone()
	}
	return next
}

func (s *trickleMediaScope) clone() *trickleMediaScope {
	next := *s
	next.keys = make(map[trickleCandidateIdentity]struct{}, len(s.keys))
	for key := range s.keys {
		next.keys[key] = struct{}{}
	}
	next.candidates = slices.Clone(s.candidates)
	return &next
}

func (s *trickleMediaScope) add(key trickleCandidateIdentity, raw string) bool {
	if _, known := s.keys[key]; known {
		return false
	}
	s.keys[key] = struct{}{}
	s.candidates = append(s.candidates, raw)
	return true
}

func (d *trickleMediaDirection) withinBudget() bool {
	count, size := 0, 0
	for mid, scope := range d.media {
		size += len(mid) + len(scope.mediaLine) + len(scope.explicit.UsernameFragment) + len(scope.explicit.Password)
		count += len(scope.candidates)
		for _, raw := range scope.candidates {
			size += len(raw)
		}
	}
	return count <= trickleMediaCandidateLimit && size <= trickleMediaBytes
}

func (r *sessionRecord) receiveTrickleInfo(key sipforge.DialogKey, request sipforge.MessageView) (int, InfoPackageSet, func()) {
	r.mu.Lock()
	info, found := r.trickleInfoLocked(key)
	dialog := r.infoDialogLocked(key)
	r.mu.Unlock()
	if dialog == nil {
		return 481, InfoPackageSet{}, nil
	}
	dialog.Release()
	if !found || !info.LocalRecvInfo.Present || !slices.Contains(info.LocalRecvInfo.Packages, trickleOption) {
		info.LocalRecvInfo.Present = true
		return 469, info.LocalRecvInfo, nil
	}
	body, code := inspectTrickleInfoRequest(request)
	if code != 0 && code != 200 {
		return code, InfoPackageSet{}, nil
	}
	fragment, err := ParseTrickleFragment(body)
	if err != nil {
		return 400, InfoPackageSet{}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	info, found = r.trickleInfoLocked(key)
	if !found || !slices.Contains(info.LocalRecvInfo.Packages, trickleOption) {
		info.LocalRecvInfo.Present = true
		return 469, info.LocalRecvInfo, nil
	}
	local, remote := r.trickleDescriptionsLocked(key)
	if remote == nil || len(r.trickleMedia.deliveries) >= trickleMediaNotifyLimit {
		return 200, InfoPackageSet{}, nil
	}
	branch, err := r.trickleMediaBranchLocked(key)
	if err != nil || branch.sync(local, remote) != nil {
		return 200, InfoPackageSet{}, nil
	}
	events := branch.remote.receive(key, fragment, &branch.local)
	if len(events) == 0 || r.options.OnTrickle == nil {
		return 200, InfoPackageSet{}, nil
	}
	batch := &trickleDelivery{key: key, events: events}
	r.trickleMedia.deliveries = append(r.trickleMedia.deliveries, batch)
	return 200, InfoPackageSet{}, func() { r.completeTrickleDelivery(batch) }
}

func (d *trickleMediaDirection) receive(key sipforge.DialogKey, fragment TrickleFragment, counterpart *trickleMediaDirection) []TrickleEvent {
	// A fragment must repeat the session declaration independently of any
	// media overrides. Equal effective values cannot stand in for that scope.
	if fragment.Credentials != d.credentials {
		return nil
	}
	next := d.clone()
	var events []TrickleEvent
	var named map[string]bool
	if fragment.EndOfCandidates {
		named = make(map[string]bool, len(fragment.Media))
	}
	for _, media := range fragment.Media {
		if named != nil {
			named[media.MID] = true
		}
		scope := next.media[media.MID]
		credentials := effectiveTrickleCredentials(fragment.Credentials, media.Credentials)
		if scope == nil || !counterpart.allowsMID(media.MID) || scope.explicit != media.Credentials ||
			scope.effective != credentials || scope.closed {
			continue
		}
		events = scope.receive(events, key, media.MID, media.Candidates, media.EndOfCandidates || fragment.EndOfCandidates)
	}
	if fragment.EndOfCandidates && completeTrickleCredentials(fragment.Credentials) {
		for _, mid := range next.order {
			scope := next.media[mid]
			// A section with an explicit override must identify its media
			// scope before the session completion can close its generation.
			if !named[mid] && counterpart.allowsMID(mid) && scope.explicit == (ICECredentials{}) &&
				scope.effective == fragment.Credentials && !scope.closed {
				events = scope.receive(events, key, mid, nil, true)
			}
		}
	}
	if !next.withinBudget() {
		return nil
	}
	*d = next
	return events
}

func (s *trickleMediaScope) receive(events []TrickleEvent, key sipforge.DialogKey, mid string, candidates []string, end bool) []TrickleEvent {
	event := TrickleEvent{Dialog: key, MID: mid, Credentials: s.effective, EndOfCandidates: end}
	for _, raw := range candidates {
		key, err := trickleCandidateKey(raw)
		if err == nil && s.add(key, raw) {
			event.Candidates = append(event.Candidates, raw)
		}
	}
	s.closed = end
	if len(event.Candidates) == 0 && !end {
		return events
	}
	return append(events, event)
}

func (r *sessionRecord) completeTrickleDelivery(batch *trickleDelivery) {
	if !r.retain() {
		return
	}
	defer r.release(false)
	r.mu.Lock()
	batch.ready = true
	r.publishReadyTrickleDeliveriesLocked()
	r.mu.Unlock()
	r.flushNotifications()
}

func (r *sessionRecord) publishReadyTrickleDeliveriesLocked() {
	deliveries := r.trickleMedia.deliveries
	for len(deliveries) > 0 && deliveries[0].ready {
		batch := deliveries[0]
		deliveries[0] = nil
		deliveries = deliveries[1:]
		if len(batch.events) == 0 {
			continue
		}
		r.emitLocked(func(session *Session) {
			for _, event := range batch.events {
				if r.trickleDeliveryCurrent(event) {
					r.options.OnTrickle(session, event)
				}
			}
		})
	}
	r.trickleMedia.deliveries = deliveries
}

func (r *sessionRecord) trickleDeliveryCurrent(event TrickleEvent) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	branch := r.trickleMedia.branches[event.Dialog]
	if branch == nil || r.state == Disconnected {
		return false
	}
	dialog := r.infoDialogLocked(event.Dialog)
	if dialog == nil {
		return false
	}
	dialog.Release()
	local, remote := r.trickleDescriptionsLocked(event.Dialog)
	if remote == nil || branch.sync(local, remote) != nil || !branch.local.allowsMID(event.MID) {
		return false
	}
	scope := branch.remote.media[event.MID]
	return scope != nil && scope.effective == event.Credentials
}

func (r *sessionRecord) carryTrickledDescriptionLocked(key sipforge.DialogKey, description *sdp.SessionDescription, isOffer bool) (*sdp.SessionDescription, error) {
	branch := r.trickleMedia.branches[key]
	if branch == nil || description == nil {
		return description, nil
	}
	previous, _ := r.trickleDescriptionsLocked(key)
	var next *sdp.SessionDescription
	reported := false
	for _, scope := range branch.local.media {
		if len(scope.reported) != 0 || scope.reportedClosed {
			reported = true
			break
		}
	}
	if !reported {
		return description, nil
	}
	sections, err := InspectICE(description)
	if err != nil {
		return nil, err
	}
	reported = false
	for i, section := range sections {
		scope := branch.local.media[section.MID]
		if scope == nil || !section.Enabled() || scope.effective != section.Credentials {
			continue
		}
		reported = reported || len(scope.reported) != 0 || scope.reportedClosed
		extras, err := missingTrickleCandidates(section.Candidates, scope.reported)
		if err != nil {
			return nil, err
		}
		advanceEnd := scope.reportedClosed && !section.EndOfCandidates
		if len(extras) == 0 && !advanceEnd {
			continue
		}
		if next == nil {
			next, err = cloneDescription(description)
			if err != nil {
				return nil, err
			}
		}
		medium := next.MediaDescriptions[i]
		for _, raw := range extras {
			medium.Attributes = append(medium.Attributes, sdp.NewAttribute(sdp.AttrKeyCandidate, raw))
		}
		if advanceEnd {
			medium.Attributes = append(medium.Attributes, sdp.NewPropertyAttribute(sdp.AttrKeyEndOfCandidates))
		}
	}
	if !isOffer || !reported || previous == nil || !sameTrickleOrigin(previous.Origin, description.Origin) {
		if next == nil {
			return description, nil
		}
		return next, nil
	}
	if next == nil {
		next, err = cloneDescription(description)
		if err != nil {
			return nil, err
		}
	}
	proposedVersion := next.Origin.SessionVersion
	next.Origin.SessionVersion = previous.Origin.SessionVersion
	if clientDescriptionsEqual(previous, next) {
		next.Origin.SessionVersion = proposedVersion
		return next, nil
	}
	if previous.Origin.SessionVersion == ^uint64(0) {
		return nil, fmt.Errorf("%w: SDP origin version cannot advance", ErrInvalidTrickleICE)
	}
	next.Origin.SessionVersion++
	return next, nil
}

func sameTrickleOrigin(left, right sdp.Origin) bool {
	left.SessionVersion, right.SessionVersion = 0, 0
	return left == right
}

func missingTrickleCandidates(have, reported []string) ([]string, error) {
	keys := make(map[trickleCandidateIdentity]bool, len(have)+len(reported))
	for _, raw := range have {
		key, err := trickleCandidateKey(raw)
		if err != nil {
			return nil, err
		}
		keys[key] = true
	}
	var missing []string
	for _, raw := range reported {
		key, err := trickleCandidateKey(raw)
		if err != nil {
			return nil, err
		}
		if !keys[key] {
			keys[key] = true
			missing = append(missing, raw)
		}
	}
	return missing, nil
}
