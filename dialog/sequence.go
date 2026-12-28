package dialog

import (
	"cmp"

	"github.com/sipforge/sipforge-go/transaction"
)

// Sequences owns a dialog's local send reservation and the target-refresh
// history for each direction. The owner serializes access with branch updates.
type Sequences struct {
	InitialCSeq uint32

	firstLocal uint32
	reserved   bool
	local      TargetSequence
	remote     TargetSequence
}

// Local returns the current CSeq without consuming it. generate supplies the
// initial value on the first preparation when the branch has no local CSeq.
func (s *Sequences) Local(info Info, generate func() (uint32, error)) (uint32, error) {
	if info.NextLocalCSeq != 0 {
		return info.NextLocalCSeq, nil
	}
	if s.firstLocal == 0 {
		if generate == nil {
			return 0, ErrState
		}
		value, err := generate()
		if err != nil {
			return 0, err
		}
		s.firstLocal = value
	}
	return s.firstLocal, nil
}

// Reserve selects the next CSeq and protects it until admission or rollback.
func (s *Sequences) Reserve(info Info, generate func() (uint32, error)) (uint32, error) {
	if s.reserved {
		return 0, ErrState
	}
	sequence, err := s.Local(info, generate)
	if err != nil {
		return 0, err
	}
	s.reserved = true
	return sequence, nil
}

// Release cancels an uncommitted reservation.
func (s *Sequences) Release() {
	s.reserved = false
}

// Commit advances a reserved CSeq at send admission and releases it.
func (s *Sequences) Commit(info *Info, sequence uint32) {
	info.NextLocalCSeq = sequence + 1
	s.Release()
}

// CompareRemote compares an incoming sequence with the current sequence.
// The first request always compares greater.
func (b *Branch) CompareRemote(sequence uint32) int {
	if !b.Info.HasRemoteCSeq {
		return 1
	}
	return cmp.Compare(sequence, b.Info.RemoteCSeq)
}

// AdvanceRemote records a remote request sequence if it is newer.
func (b *Branch) AdvanceRemote(sequence uint32) {
	if b.CompareRemote(sequence) > 0 {
		b.Info.RemoteCSeq, b.Info.HasRemoteCSeq = sequence, true
	}
}

// Target returns the refresh history for the transaction's direction.
func (s *Sequences) Target(role transaction.Role) *TargetSequence {
	if role == transaction.ClientRole {
		return &s.local
	}
	return &s.remote
}

// RefreshedTarget reports whether either direction committed a remote target.
func (s *Sequences) RefreshedTarget() bool {
	return s.local.targetSet || s.remote.targetSet
}

// TargetSequence identifies the latest target refresh and its transaction.
type TargetSequence struct {
	cseq       uint32
	generation uint64
	set        bool
	targetSet  bool
}

// Recorded reports whether a refresh has been recorded in this direction.
func (s TargetSequence) Recorded() bool { return s.set }

// Allows accepts a newer sequence or later evidence from the same
// transaction. A different transaction with the same CSeq cannot refresh.
func (s TargetSequence) Allows(sequence uint32, generation uint64) bool {
	return !s.set || sequence > s.cseq ||
		(sequence == s.cseq && generation != 0 && generation == s.generation)
}

// Record commits a successful refresh. Retain the fact that a remote target
// changed even if later evidence changes only the local Contact.
func (s *TargetSequence) Record(sequence uint32, generation uint64, targetChanged bool) {
	s.cseq, s.generation, s.set = sequence, generation, true
	s.targetSet = s.targetSet || targetChanged
}
