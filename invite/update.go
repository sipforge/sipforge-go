package invite

import (
	"bytes"
	"fmt"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// UpdateOptions controls one outgoing UPDATE.
type UpdateOptions struct {
	// RetryOn491 permits one new attempt after a randomized glare delay.
	RetryOn491 bool
}

// UpdateMode selects response ownership for an incoming UPDATE.
type UpdateMode uint8

const (
	UpdateManual    UpdateMode = iota // The application sends a final explicitly.
	UpdateAutomatic                   // The service sends success once any required answer is available.
)

// UpdateEvent describes an incoming UPDATE. Request is an owned read-only
// snapshot. Offer is an independent description for an offered request.
type UpdateEvent struct {
	CSeq    uint32
	Dialog  sipforge.DialogKey
	Request sipforge.MessageView
	Offer   *sdp.SessionDescription
}

type updateOfferDirection uint8

const (
	updateOfferNone updateOfferDirection = iota
	updateOfferLocal
	updateOfferRemote
)

// The session mutex protects the exact UPDATE operations and early proof.
type updateSessionState struct {
	usage              *sipforge.DialogUsage
	incoming           *serverUpdate
	outgoing           *clientUpdate
	previousOutgoing   *clientUpdate
	retry              *updateRetry
	serverTransactions map[*sipforge.Transaction]*serverUpdate
	earlyPRACK         map[sipforge.DialogKey]uint32
	lostEarly          map[sipforge.DialogKey]uint32
	clientLoss         *updateDialogLoss
	serverLoss         *updateDialogLoss
}

// EnableUpdate advertises UPDATE on the service endpoint. Call it before
// opening sessions that use UPDATE. Repeated and concurrent calls are safe.
func (s *Service) EnableUpdate() error {
	if s == nil || s.endpoint == nil {
		return sipforge.ErrEndpointClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sipforge.ErrEndpointClosed
	}
	if s.updateEnabled.Load() {
		return nil
	}
	if !s.endpoint.HasCapability(sip.HeaderAllow, []byte("UPDATE")) {
		if err := s.endpoint.AddCapabilities(sip.HeaderAllow, []byte("UPDATE")); err != nil {
			return err
		}
	}
	s.updateEnabled.Store(true)
	return nil
}

func isUpdate(method sip.Method) bool {
	return bytes.Equal(method.Token(), []byte("UPDATE"))
}

func validateUpdateOfferVersion(previous, next *sdp.SessionDescription) error {
	if previous == nil || next == nil {
		return nil
	}
	oldOrigin, newOrigin := previous.Origin, next.Origin
	oldVersion, newVersion := oldOrigin.SessionVersion, newOrigin.SessionVersion
	oldOrigin.SessionVersion, newOrigin.SessionVersion = 0, 0
	if oldOrigin != newOrigin || newVersion > oldVersion {
		return nil
	}
	if newVersion == oldVersion && clientDescriptionsEqual(previous, next) {
		return nil
	}
	return fmt.Errorf("%w: UPDATE offer did not advance its SDP origin version", ErrInvalidDescription)
}

func (r *sessionRecord) advertiseUpdate(message *sip.Message) error {
	if !r.service.updateEnabled.Load() || hasReliableToken(message, sip.HeaderAllow, "UPDATE") {
		return nil
	}
	return setReliableToken(message, sip.HeaderAllow, "Allow", "UPDATE", true)
}

func (r *sessionRecord) reserveUpdateUsageLocked(dialog *sipforge.Dialog) error {
	if !r.service.updateEnabled.Load() {
		return nil
	}
	if r.update.usage != nil && r.dialog.Info().Key == dialog.Info().Key {
		return nil
	}
	method, _ := sip.BorrowMethod([]byte("UPDATE"))
	usage, err := dialog.AddUsage(sipforge.DialogUsageOptions{
		MethodToken:   method,
		Receive:       r.claimUpdate,
		OnTransaction: r.receiveUpdate,
	})
	if err != nil {
		return err
	}
	r.update.usage.Release()
	r.update.usage = usage
	return nil
}

func (r *sessionRecord) canStartUpdateLocked(offered bool) bool {
	if !r.service.updateEnabled.Load() || !r.canContinueUpdateLocked() || r.end.bye != nil ||
		r.dialog.RemoteCapability(sip.HeaderAllow, []byte("UPDATE")) != sipforge.CapabilitySupported {
		return false
	}
	if !offered {
		return true
	}
	key := r.dialog.Info().Key
	if r.state == Early {
		if seq, proved := r.update.earlyPRACK[key]; !proved || seq != r.cseq {
			return false
		}
	}
	return r.outstandingOfferLocked() == updateOfferNone
}

func (r *sessionRecord) canContinueUpdateLocked() bool {
	if r.end.pendingPeer != nil || r.end.participationEnded || r.end.automatic {
		return false
	}
	info := r.dialog.Info()
	return ((r.state == Confirmed || r.state == Connecting) && info.State == sipforge.DialogConfirmed) ||
		(r.state == Early && info.State == sipforge.DialogEarly && !r.updateLostEarlyLocked(info.Key, r.cseq) &&
			(r.role != sipforge.TransactionClient || r.client.attempt != nil))
}

func (r *sessionRecord) markUpdatePRACKLocked(key sipforge.DialogKey, inviteCSeq uint32) {
	if !r.service.updateEnabled.Load() || inviteCSeq != r.cseq || r.state == Disconnected ||
		key != r.dialog.Info().Key || key.RemoteTag == "" {
		return
	}
	if r.update.earlyPRACK == nil {
		r.update.earlyPRACK = make(map[sipforge.DialogKey]uint32)
	}
	r.update.earlyPRACK[key] = inviteCSeq
}

func (r *sessionRecord) updateLostEarlyLocked(key sipforge.DialogKey, inviteCSeq uint32) bool {
	seq, lost := r.update.lostEarly[key]
	return lost && seq == inviteCSeq
}

func (r *sessionRecord) outstandingOfferLocked() updateOfferDirection {
	key := r.dialog.Info().Key
	if pending := r.update.outgoing; pending != nil && pending.key == key && pending.offer != nil {
		return updateOfferLocal
	}
	if pending := r.update.incoming; pending != nil && pending.key == key && pending.offer != nil {
		return updateOfferRemote
	}
	if pending := r.reliableServer.prack; pending != nil && pending.key == key && pending.offer != nil {
		return updateOfferRemote
	}
	if branch := r.reliableClient.waiting; branch != nil && branch.key.dialog == key &&
		branch.current != nil && branch.current.offer != nil {
		return updateOfferRemote
	}
	if mod := r.mod; mod != nil {
		return r.modificationOfferLocked(mod, key)
	}
	if r.state == Confirmed || r.state == Disconnected {
		return updateOfferNone
	}
	if r.role == sipforge.TransactionClient {
		attempt := r.client.attempt
		if attempt == nil || attempt.tx == nil || r.reliableClientMediaLocked(attempt.tx.Info().Key, key) != nil {
			return updateOfferNone
		}
		if r.state == Connecting {
			if r.pendingRemoteOffer != nil {
				return updateOfferRemote
			}
			return updateOfferNone
		}
		if attempt.offer != nil {
			return updateOfferLocal
		}
		return updateOfferNone
	}
	if inv := r.server.reliable; inv != nil {
		if inv.media {
			return updateOfferNone
		}
		if inv.pending != nil && inv.pending.responseOffer {
			return updateOfferLocal
		}
	}
	if r.server.localOffer != nil {
		return updateOfferLocal
	}
	if r.pendingRemoteOffer != nil && r.state != Connecting {
		return updateOfferRemote
	}
	return updateOfferNone
}

func (r *sessionRecord) modificationOfferLocked(mod *modification, key sipforge.DialogKey) updateOfferDirection {
	if mod.role == sipforge.TransactionClient {
		if mod.tx != nil && r.reliableClientMediaLocked(mod.tx.Info().Key, key) != nil {
			return updateOfferNone
		}
		if mod.remoteOffer != nil {
			return updateOfferRemote
		}
		if mod.offer != nil && !mod.client.accepted {
			return updateOfferLocal
		}
		if mod.offer == nil && !mod.client.accepted {
			// An offerless re-INVITE reserves the delayed remote offer.
			return updateOfferRemote
		}
		return updateOfferNone
	}
	if inv := mod.server.reliable; inv != nil {
		if inv.media {
			return updateOfferNone
		}
		if inv.pending != nil && inv.pending.responseOffer {
			return updateOfferLocal
		}
	}
	if mod.remoteOffer != nil && !mod.server.final {
		return updateOfferRemote
	}
	if submission := mod.server.submission; submission != nil && mod.remoteOffer == nil &&
		submission.code >= 200 && submission.code < 300 && submission.description != nil {
		return updateOfferLocal
	}
	if mod.offer != nil && mod.server.final {
		return updateOfferLocal
	}
	return updateOfferNone
}
