package invite

import (
	"cmp"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

const defaultRedirectTargetLimit = 64

type redirectTarget struct {
	uri       *sip.URI
	quality   uint16
	expiresAt time.Time
}

func (target redirectTarget) expiredAt(now time.Time) bool {
	return !target.expiresAt.IsZero() && !now.Before(target.expiresAt)
}

// redirectTargets owns the target set for one traversal. A URI remains in
// seen after it is popped so a later response cannot reintroduce it. The
// session serializes access to the set.
type redirectTargets struct {
	limit      int
	secure     bool
	rejectSIPS bool
	seen       []redirectTarget
	pending    []redirectTarget
	now        func() time.Time
}

func newRedirectTargets(original *sip.URI, limit int) redirectTargets {
	if limit <= 0 {
		limit = defaultRedirectTargetLimit
	}
	return redirectTargets{
		limit:  limit,
		secure: original.Scheme() == string(sip.SchemeSIPS),
		seen:   []redirectTarget{{uri: original.Underlying().Clone()}},
	}
}

func (t *redirectTargets) add(message sipforge.MessageView) {
	t.addAt(message, time.Time{})
}

// addAt merges expanded Contact fields. The first occurrence of each URI
// fixes its preference and expiry. A zero receipt time uses the current time.
func (t *redirectTargets) addAt(message sipforge.MessageView, receivedAt time.Time) {
	if message == nil || len(t.seen) >= t.limit {
		return
	}
	now := t.currentTime()
	if receivedAt.IsZero() {
		receivedAt = now
	}
	defaultExpiry, hasDefaultExpiry := redirectResponseExpiry(message)
	var candidates []redirectTarget
	for i := range message.HeaderCount() {
		header, ok := message.HeaderAt(i)
		if !ok || header.Type() != sip.HeaderContact {
			continue
		}
		address, ok := header.Address()
		if !ok || address.Wildcard() {
			continue
		}
		var candidate redirectTarget
		expiry, explicit := address.Expires()
		if !explicit {
			expiry, explicit = defaultExpiry, hasDefaultExpiry
		}
		if explicit {
			if expiry == 0 {
				continue
			}
			candidate.expiresAt = receivedAt.Add(time.Duration(expiry) * time.Second)
			if candidate.expiredAt(now) {
				continue
			}
		}
		candidate.uri = address.URI()
		if !t.eligible(candidate.uri) || t.find(candidate.uri) != nil {
			continue
		}
		if slices.ContainsFunc(candidates, func(earlier redirectTarget) bool {
			return candidate.uri.Match(earlier.uri, sip.SIPURIMatchOptions{Protocol: true})
		}) {
			continue
		}
		candidate.quality, explicit = address.Preference()
		if !explicit {
			candidate.quality = 1000
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		return
	}
	// Rank the new response before assigning its remaining traversal slots.
	// Earlier responses keep their already-admitted targets and metadata.
	slices.SortStableFunc(candidates, compareRedirectTargets)
	admitted := candidates[:min(len(candidates), t.limit-len(t.seen))]
	t.seen = append(t.seen, admitted...)
	t.pending = append(t.pending, admitted...)
	slices.SortStableFunc(t.pending, compareRedirectTargets)
}

func compareRedirectTargets(a, b redirectTarget) int {
	return cmp.Compare(b.quality, a.quality)
}

func redirectResponseExpiry(message sipforge.MessageView) (uint32, bool) {
	for i := range message.HeaderCount() {
		header, ok := message.HeaderAt(i)
		if ok && header.Type() == sip.HeaderExpires {
			if seconds, typed := header.NumericValue(); typed {
				return uint32(seconds), true
			}
		}
	}
	return 0, false
}

func (t *redirectTargets) eligible(uri *sip.URI) bool {
	target, ok := uri.AsSIPURI()
	sips := uri.Scheme() == string(sip.SchemeSIPS)
	if !ok || (t.secure && !sips) || (!t.secure && t.rejectSIPS && sips) {
		return false
	}
	if token, explicit := target.Parameter("transport"); explicit &&
		transport.LookupType(string(token)) == transport.Unspecified {
		return false
	}
	// The redirect action selects a new destination for an INVITE. URI
	// headers and a method parameter cannot control the new request.
	if _, present := target.Parameter("method"); present || len(target.Components().Headers) != 0 {
		return false
	}
	_, err := uri.WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest})
	return err == nil || errors.Is(err, io.ErrShortBuffer)
}

func (t *redirectTargets) currentTime() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *redirectTargets) find(uri *sip.URI) *redirectTarget {
	for i := range t.seen {
		if uri.Match(t.seen[i].uri, sip.SIPURIMatchOptions{Protocol: true}) {
			return &t.seen[i]
		}
	}
	return nil
}

// expired also checks targets already popped for a policy decision or lookup.
func (t *redirectTargets) expired(uri *sip.URI) bool {
	target := t.find(uri)
	return target != nil && target.expiredAt(t.currentTime())
}

// next removes expired entries and returns an owned copy of the most
// preferred remaining target, independent of the traversal's seen set.
func (t *redirectTargets) next() *sip.URI {
	now := t.currentTime()
	for len(t.pending) > 0 {
		target := t.pending[0]
		t.pending[0] = redirectTarget{}
		t.pending = t.pending[1:]
		if !target.expiredAt(now) {
			return target.uri.Clone()
		}
	}
	return nil
}
