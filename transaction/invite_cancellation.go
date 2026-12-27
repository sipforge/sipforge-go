package transaction

import "slices"

// InviteCancellation owns the handoff from an admitted CANCEL to the original
// INVITE's failure response. The transaction owner serializes all operations.
// The zero value has no reservation or scheduled work.
type InviteCancellation struct {
	reserved    bool
	wireClaimed bool
	ready       bool
	scheduled   bool
	sending     bool
	executed    bool
}

// CanReserve reports whether there is no reservation and the INVITE has not
// executed. The caller also checks the transaction phase.
func (c *InviteCancellation) CanReserve() bool { return !c.reserved && !c.executed }

// Reserve records that the caller has reserved cancellation and pinned its tag.
func (c *InviteCancellation) Reserve() { c.reserved = true }

// Reserved reports whether cancellation owns the pending INVITE.
func (c *InviteCancellation) Reserved() bool { return c.reserved }

// MarkExecuted records that the owner already applied the INVITE's effect.
func (c *InviteCancellation) MarkExecuted() { c.executed = true }

// ReleaseReservation clears an unsuccessful or obsolete wire claim.
func (c *InviteCancellation) ReleaseReservation() { c.reserved, c.wireClaimed = false, false }

// Accept marks a CANCEL whose wire response crossed admission.
func (c *InviteCancellation) Accept() { c.ready = true }

// ClaimWire confirms the selected tag at transport admission and records
// the claim when the INVITE is reserved.
func (c *InviteCancellation) ClaimWire(tag, current string) error {
	if tag != "" && current != "" && tag != current {
		return ErrInvalid
	}
	if c.reserved {
		c.wireClaimed = true
	}
	return nil
}

// ValidateResponseTag rejects a tag that conflicts with the admitted CANCEL.
func (c *InviteCancellation) ValidateResponseTag(tag, selected string) error {
	if c.wireClaimed && selected != "" && tag != "" && tag != selected {
		return ErrInvalid
	}
	return nil
}

// Schedule admits at most one waiting cancellation while available.
func (c *InviteCancellation) Schedule(available bool) bool {
	if !available || !c.ready || c.scheduled {
		return false
	}
	c.scheduled = true
	return true
}

// ClaimSchedule clears the scheduled marker and checks whether cancellation
// can begin on the lane. The caller must start a send or release the claim.
func (c *InviteCancellation) ClaimSchedule(available bool) bool {
	c.scheduled = false
	return available && c.ready
}

// BeginSend transfers the ready cancellation into its failure response send.
func (c *InviteCancellation) BeginSend() { c.ready, c.sending = false, true }

// CompleteSend clears the reservation and reports whether a cancellation
// send was active.
func (c *InviteCancellation) CompleteSend() bool {
	if !c.sending {
		return false
	}
	c.sending = false
	c.ReleaseReservation()
	return true
}

// Reset clears the reservation and any unclaimed ready event.
func (c *InviteCancellation) Reset() {
	c.ready = false
	c.ReleaseReservation()
}

// InviteCancelTags holds the pending response and cancellation tag snapshots.
type InviteCancelTags struct {
	Response string
	Selected string
	Staged   string
	Prepared string
	Waiting  string
}

// Intern shares storage among equal tags and returns their additional byte
// charge. The response template already owns the default tag's storage.
func (tags InviteCancelTags) Intern(defaultTag string) (InviteCancelTags, int) {
	charge := 0
	seen := [6]string{defaultTag}
	for i, value := range [...]*string{&tags.Response, &tags.Selected, &tags.Staged, &tags.Prepared, &tags.Waiting} {
		if index := slices.Index(seen[:i+1], *value); index >= 0 {
			*value = seen[index]
		} else {
			charge += len(*value)
		}
		seen[i+1] = *value
	}
	return tags, charge
}
