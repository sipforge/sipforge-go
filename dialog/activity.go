package dialog

import "github.com/sipforge/sipforge-go/sip"

// Activity tracks the INVITE usage and initial request and fork admission
// within a dialog branch. Its zero value is unused. The caller serializes
// access with admission and publication of the branch.
type Activity struct {
	fromInvite            bool
	inviteEnded           bool
	sent                  bool
	forkClaimed           bool
	initialURIReplacement bool
}

// FromInvite reports whether an INVITE established this branch.
func (a *Activity) FromInvite() bool { return a.fromInvite }

// InviteEnded reports whether the INVITE usage has ended. Other usages
// can continue over the same dialog.
func (a *Activity) InviteEnded() bool { return a.inviteEnded }

// BeginInvite records INVITE establishment. Recording establishment again
// preserves any prior end of the usage.
func (a *Activity) BeginInvite() { a.fromInvite = true }

// EndInvite ends the INVITE usage if it was established on this branch.
func (a *Activity) EndInvite() {
	if a.fromInvite {
		a.inviteEnded = true
	}
}

// AcceptBYEResponse ends the INVITE usage after a successful response to an
// already matched BYE. The response must identify this dialog with To as the
// local party and From as the remote party.
func (a *Activity) AcceptBYEResponse(key Key, message *sip.Message) {
	status := message.StatusCode()
	if !a.fromInvite || status < 200 || status >= 300 {
		return
	}
	if response, err := KeyFromMessage(message, false); err == nil && response == key {
		a.EndInvite()
	}
}

// Sent reports whether the initial request was admitted for sending.
func (a *Activity) Sent() bool { return a.sent }

// MarkSent records initial request admission.
func (a *Activity) MarkSent() { a.sent = true }

// ForkClaimed reports whether the application claimed this INVITE fork.
func (a *Activity) ForkClaimed() bool { return a.forkClaimed }

// SetForkClaimed sets the fork claim for this branch.
func (a *Activity) SetForkClaimed(claimed bool) { a.forkClaimed = claimed }

// InitialURIReplacement reports whether the admitted initial request retained
// URI replacement metadata needed for constructing a later retry.
func (a *Activity) InitialURIReplacement() bool { return a.initialURIReplacement }

// SetInitialURIReplacement records the initial request's replacement flag.
func (a *Activity) SetInitialURIReplacement(replace bool) { a.initialURIReplacement = replace }

// ReferSequences tracks the first received REFER and the earliest confirmed
// sent REFER. The zero value has an empty history. The caller serializes
// access with the corresponding dialog branch.
type ReferSequences struct {
	firstIncoming uint32
	incomingSeen  bool
	firstSent     uint32
}

// RecordIncoming records the first REFER received on the branch, even if its
// application action is refused. Later requests leave the first CSeq intact.
func (s *ReferSequences) RecordIncoming(cseq uint32) {
	if !s.incomingSeen {
		s.firstIncoming, s.incomingSeen = cseq, true
	}
}

// FirstIncomingIs reports whether cseq matches the first received REFER.
func (s *ReferSequences) FirstIncomingIs(cseq uint32) bool {
	return s.incomingSeen && s.firstIncoming == cseq
}

// RecordSent accounts for confirmed delivery of an outgoing REFER. Keep the
// earliest sequence when confirmation arrives out of order.
func (s *ReferSequences) RecordSent(cseq uint32) {
	if s.firstSent == 0 || cseq < s.firstSent {
		s.firstSent = cseq
	}
}

// FirstSent returns the earliest outgoing REFER CSeq or zero if none is known.
func (s *ReferSequences) FirstSent() uint32 { return s.firstSent }
