package recording

import (
	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

// MetadataEvent carries a transient recording XML entity and its exchange
// identity. See invite.RecordingMetadataEvent for lifetime and offer details.
type MetadataEvent = invite.RecordingMetadataEvent

// UpdateOptions sets explicit in-dialog metadata policy. Nil callbacks leave
// acceptance with the native dialog's ordinary offer and answer decisions.
type UpdateOptions struct {
	RequireLabels bool
	Verify        func(*invite.Session, MetadataEvent) (*sipforge.SendContext, error)
	OnAccepted    func(*invite.Session, MetadataEvent)
}

func (s *Service) updateProfile() invite.RecordingUpdateOptions {
	mode := invite.RecordingMetadataCurrent
	if s.options.AllowLegacyMetadata {
		mode = invite.RecordingMetadataLegacy
	}
	options := s.options.Updates
	return invite.RecordingUpdateOptions{
		Metadata: mode, RequireLabels: options.RequireLabels,
		Verify: options.Verify, OnAccepted: options.OnAccepted,
	}
}

// PrepareRecordingUpdate adds optional metadata or a complete SDP offer to
// an in-dialog UPDATE. Nil metadata leaves ordinary SDP processing intact.
// The caller owns the prepared reference and submits it through SendUpdate.
func (s *Session) PrepareRecordingUpdate(offer *sdp.SessionDescription, metadata []byte) (*sipforge.SendContext, error) {
	if s.Role() == 0 {
		return nil, ErrInvalidInvitation
	}
	out, err := s.PrepareUpdate(offer)
	return prepareUpdateEntity(out, err, offer, metadata)
}

// PrepareRecordingReinvite prepares an in-dialog re-INVITE with optional
// recording metadata. A nil offer keeps it offerless. The caller owns the
// prepared reference and submits it through SendReinvite.
func (s *Session) PrepareRecordingReinvite(offer *sdp.SessionDescription, metadata []byte) (*sipforge.SendContext, error) {
	if s.Role() == 0 {
		return nil, ErrInvalidInvitation
	}
	out, err := s.PrepareReinvite(offer)
	return prepareUpdateEntity(out, err, offer, metadata)
}

// PrepareSnapshotRequest creates an SRS UPDATE containing only a complete
// snapshot request. Its transaction response is independent of the SRC's
// later transfer of a complete snapshot.
func (s *Session) PrepareSnapshotRequest(reason string) (*sipforge.SendContext, error) {
	if s.Role() != SRS {
		return nil, ErrInvalidInvitation
	}
	metadata, err := NewSnapshotRequest(reason)
	if err != nil {
		return nil, err
	}
	return s.PrepareRecordingUpdate(nil, metadata)
}

func prepareUpdateEntity(out *sipforge.SendContext, err error, offer *sdp.SessionDescription, metadata []byte) (*sipforge.SendContext, error) {
	if err != nil || metadata == nil {
		return out, err
	}
	if err := SetBody(out.Message(), offer, metadata); err != nil {
		out.Release()
		return nil, err
	}
	return out, nil
}
