package dialog

import (
	"bytes"
	"fmt"

	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/internal/text"
	"github.com/sipforge/sipforge-go/sip"
)

// CapabilitySupport describes a peer's advertised support for a complete value.
type CapabilitySupport uint8

const (
	CapabilityUnknown     CapabilitySupport = iota // The peer's field is absent.
	CapabilitySupported                            // The peer's field includes the value.
	CapabilityUnsupported                          // The peer's field omits the value.
)

// Capabilities owns the remote Accept, Allow and Supported rows of a
// dialog. It is an immutable snapshot. The zero value has no rows.
type Capabilities struct {
	rows [3][]sip.Header
}

// Support reports whether a field contains a complete ASCII case-insensitive
// match. A missing field or unsupported kind returns CapabilityUnknown.
func (c Capabilities) Support(kind sip.HeaderType, value []byte) CapabilitySupport {
	index, ok := capabilityIndex(kind)
	if !ok || len(c.rows[index]) == 0 {
		return CapabilityUnknown
	}
	for _, row := range c.rows[index] {
		entries, _ := row.ListValues()
		for _, entry := range entries {
			if text.CompareFold(entry, value) == 0 {
				return CapabilitySupported
			}
		}
	}
	return CapabilityUnsupported
}

// ReadCapabilities copies the recognized rows of a message into an
// independent snapshot and reports their retained byte count. It returns
// ErrCapacity if the copied rows exceed limit.
func ReadCapabilities(message HeaderRows, limit int) (caps Capabilities, size int, err error) {
	if message == nil {
		return Capabilities{}, 0, ErrInvalid
	}
	remaining := limit
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		index, ok := capabilityIndex(capabilityKind(row))
		if !ok {
			continue
		}
		owned, err := copyCapability(row, &remaining)
		if err != nil {
			return Capabilities{}, 0, err
		}
		// The parser caps entries per row. Keep repeated typed rows separate.
		caps.rows[index] = append(caps.rows[index], owned)
	}
	return caps, limit - remaining, nil
}

// CapabilityUpdate holds the owned replacements for a subset of the
// recognized remote fields. Its zero value leaves every field unchanged.
type CapabilityUpdate struct {
	caps    Capabilities
	replace [3]bool
}

// PrepareCapabilities stages a replacement from the supplied header rows.
// A strict update also removes recognized fields absent from the message.
func PrepareCapabilities(message HeaderRows, limit int, strict bool) (CapabilityUpdate, error) {
	caps, _, err := ReadCapabilities(message, limit)
	if err != nil {
		return CapabilityUpdate{}, err
	}
	update := CapabilityUpdate{caps: caps}
	for index, rows := range caps.rows {
		update.replace[index] = strict || len(rows) != 0
	}
	return update, nil
}

// PrepareCapability stages replacement of one typed Accept, Allow or
// Supported field. It copies the supplied header within limit.
func PrepareCapability(header sip.Header, limit int) (CapabilityUpdate, error) {
	index, ok := capabilityIndex(header.Type())
	if !ok {
		return CapabilityUpdate{}, ErrInvalid
	}
	owned, err := copyCapability(header, &limit)
	if err != nil {
		return CapabilityUpdate{}, err
	}
	var update CapabilityUpdate
	update.caps.rows[index] = []sip.Header{owned}
	update.replace[index] = true
	return update, nil
}

// RemoveCapability stages removal of one remote Accept, Allow or Supported
// field. It returns ErrInvalid for an unsupported kind.
func RemoveCapability(kind sip.HeaderType) (CapabilityUpdate, error) {
	index, ok := capabilityIndex(kind)
	if !ok {
		return CapabilityUpdate{}, ErrInvalid
	}
	var update CapabilityUpdate
	update.replace[index] = true
	return update, nil
}

// Apply computes the next snapshot and the signed storage charge for the
// update. Neither input changes. The owner checks the charge before
// publishing the new snapshot.
func (c Capabilities) Apply(update CapabilityUpdate) (next Capabilities, delta int) {
	next = c
	for index, replace := range update.replace {
		if replace {
			old, rows := c.rows[index], update.caps.rows[index]
			delta += capabilitySize(rows) - capabilitySize(old)
			next.rows[index] = rows
		}
	}
	return next, delta
}

func capabilityIndex(kind sip.HeaderType) (int, bool) {
	switch kind {
	case sip.HeaderAccept:
		return 0, true
	case sip.HeaderAllow:
		return 1, true
	case sip.HeaderSupported:
		return 2, true
	default:
		return 0, false
	}
}

func capabilityKind(header sip.Header) sip.HeaderType {
	// A constructed message may carry a standard header as a generic row.
	name := header.WireName()
	switch {
	case text.CompareFold(name, []byte("Accept")) == 0:
		return sip.HeaderAccept
	case text.CompareFold(name, []byte("Allow")) == 0:
		return sip.HeaderAllow
	case text.CompareFold(name, []byte("Supported")) == 0, text.CompareFold(name, []byte("k")) == 0:
		return sip.HeaderSupported
	default:
		return header.Type()
	}
}

func copyCapability(header sip.Header, remaining *int) (sip.Header, error) {
	name := header.WireName()
	value := bytes.Trim(header.Value(), " \t")
	if len(name) > *remaining || len(value) > *remaining-len(name) {
		return sip.Header{}, ErrCapacity
	}
	owned, err := requestfields.Parse(bytes.Clone(name), bytes.Clone(value))
	if err != nil {
		return sip.Header{}, fmt.Errorf("invalid SIP capability field: %w", err)
	}
	*remaining -= len(name) + len(value)
	return owned, nil
}

func capabilitySize(rows []sip.Header) int {
	size := 0
	for _, row := range rows {
		size += len(row.WireName()) + len(row.Value())
	}
	return size
}
