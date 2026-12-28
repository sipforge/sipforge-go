package sip

import (
	"bytes"
	"net/netip"
	"slices"

	"github.com/sipforge/sipforge-go/internal/text"
)

type uriHeaderEquality func(name, left, right []byte) bool

type uriHeaderComparison struct {
	callback     uriHeaderEquality
	defaultRules bool
}

func (u *sipURI) matchSIPURI(other *sipURI, context uriContext, equalHeader uriHeaderComparison) bool {
	mask, ok := uriUtilityRenderMask(context, false)
	if !ok || !u.sameURIHostAndScheme(other) ||
		!equalURIComponent(u.user, other.user, false, false) ||
		!equalURIComponent(u.password, other.password, false, false) {
		return false
	}
	if mask&uriRenderPort != 0 && u.port != other.port {
		return false
	}
	return u.matchURIParameters(other, mask, false) && u.matchURIHeaders(other, equalHeader)
}

func (u *sipURI) matchProtocolSIPURI(other *sipURI, equalHeader uriHeaderComparison) bool {
	if !u.sameURIHostAndScheme(other) ||
		u.portPresent != other.portPresent || u.port != other.port ||
		!equalURIComponent(u.user, other.user, true, false) ||
		!equalURIComponent(u.password, other.password, true, false) ||
		!u.protocolURIParametersUnique() || !other.protocolURIParametersUnique() {
		return false
	}
	return u.matchURIParameters(other, uriRenderOtherFields, true) && u.matchURIHeaders(other, equalHeader)
}

func (u *sipURI) sameURIHostAndScheme(other *sipURI) bool {
	if u.secure != other.secure {
		return false
	}
	if u.host.ip.IsValid() || other.host.ip.IsValid() {
		return u.host.ip == other.host.ip
	}
	return text.CompareFold(u.host.text, other.host.text) == 0
}

func (u *sipURI) matchURIParameters(other *sipURI, mask uriRenderMask, protocol bool) bool {
	for _, name := range []string{"user", "transport", "maddr", "ttl", "method"} {
		_, fieldMask := uriParameterRendering([]byte(name))
		if fieldMask != 0 && mask&fieldMask == 0 {
			continue
		}
		left, right := u.firstURIParameter(name), other.firstURIParameter(name)
		if left == nil || right == nil {
			if left != right {
				return false
			}
			continue
		}
		switch name {
		case "maddr":
			if !equalURIMaddr(left.value, right.value, protocol) {
				return false
			}
		case "ttl":
			if u.ttl != other.ttl || u.ttlPresent != other.ttlPresent {
				return false
			}
		default:
			if !equalURIComponent(left.value, right.value, protocol, name != "method") {
				return false
			}
		}
	}
	return matchSharedURIParameters(u.parameters, other.parameters, protocol) &&
		matchSharedURIParameters(other.parameters, u.parameters, protocol)
}

func (u *sipURI) firstURIParameter(name string) *uriPair {
	for i := range u.parameters {
		if text.CompareFold(u.parameters[i].name.value, []byte(name)) == 0 {
			return &u.parameters[i]
		}
	}
	return nil
}

func matchSharedURIParameters(left, right []uriPair, protocol bool) bool {
	for _, parameter := range left {
		known, _ := uriParameterRendering(parameter.name.value)
		if known != "" && (!protocol || known != "lr") {
			continue
		}
		shared, matching := false, false
		for _, candidate := range right {
			if !equalURIComponent(parameter.name, candidate.name, protocol, true) {
				continue
			}
			shared = true
			if parameter.hasValue == candidate.hasValue &&
				equalURIComponent(parameter.value, candidate.value, protocol, true) {
				matching = true
				break
			}
		}
		if shared && !matching {
			return false
		}
	}
	return true
}

func (u *sipURI) matchURIHeaders(other *sipURI, equalHeader uriHeaderComparison) bool {
	count := len(u.headers)
	if count != len(other.headers) {
		return false
	}
	switch count {
	case 0:
		return true
	case 1:
		return equalURIHeader(u.headers[0], other.headers[0], equalHeader, nil)
	}

	// A field can use SIP URI comparison, which is not transitive when
	// an extension appears on only one side. If the obvious counterpart
	// is already taken, look for a chain of alternative counterparts.
	var small [32]int
	var state []int
	if 4*count <= len(small) {
		state = small[:4*count]
	} else {
		state = make([]int, 4*count)
	}
	owners := state[:count]
	matches := state[count : 2*count]
	parents := state[2*count : 3*count]
	queueStore := state[3*count:]
	// Each canonical spelling is materialized at most once for this custom
	// comparison. The built-in comparison never needs to materialize a name.
	var canonicalNames [messageHeaderKindCount][]byte
	for i := range count {
		owners[i], matches[i] = -1, -1
	}

	for start := range u.headers {
		for i := range parents {
			parents[i] = -1
		}
		queue := append(queueStore[:0], start)
		free := -1
		for i := 0; i < len(queue) && free < 0; i++ {
			left := queue[i]
			for right, candidate := range other.headers {
				if parents[right] >= 0 || !equalURIHeader(u.headers[left], candidate, equalHeader, &canonicalNames) {
					continue
				}
				parents[right] = left
				if owners[right] < 0 {
					free = right
					break
				}
				queue = append(queue, owners[right])
			}
		}
		if free < 0 {
			return false
		}
		for free >= 0 {
			left := parents[free]
			previous := matches[left]
			owners[free], matches[left] = left, free
			free = previous
		}
	}
	return true
}

func equalURIHeader(left, right uriPair, equalHeader uriHeaderComparison, canonicalNames *[messageHeaderKindCount][]byte) bool {
	leftKind := classifyMessageHeader(left.name.value)
	rightKind := classifyMessageHeader(right.name.value)
	if leftKind != rightKind ||
		leftKind == messageHeaderGeneric && text.CompareFold(left.name.value, right.name.value) != 0 {
		return false
	}
	if equalHeader.defaultRules {
		return defaultURIHeaderEqual(left.name.value, left.value.value, right.value.value)
	}
	if equalHeader.callback == nil {
		return bytes.Equal(left.value.value, right.value.value)
	}
	name := left.name.value
	if primary := primaryHeaderName(leftKind); primary != "" {
		if canonicalNames == nil {
			name = []byte(primary)
		} else {
			if canonicalNames[leftKind] == nil {
				canonicalNames[leftKind] = []byte(primary)
			}
			name = canonicalNames[leftKind]
		}
	}
	return equalHeader.callback(slices.Clip(name), slices.Clip(left.value.value), slices.Clip(right.value.value))
}

func equalURIMaddr(left, right uriComponent, protocol bool) bool {
	leftIP := uriMaddrIP(left.value)
	rightIP := uriMaddrIP(right.value)
	if leftIP.IsValid() || rightIP.IsValid() {
		return leftIP == rightIP
	}
	return equalURIComponent(left, right, protocol, true)
}

func uriMaddrIP(value []byte) netip.Addr {
	if len(value) > 1 && value[0] == '[' && value[len(value)-1] == ']' {
		value = value[1 : len(value)-1]
	}
	addr, _ := netip.ParseAddr(string(value))
	return addr
}

func equalURIComponent(left, right uriComponent, protocol, fold bool) bool {
	if (left.raw == nil) != (right.raw == nil) {
		return false
	}
	if protocol && (len(left.raw) != len(left.value) || len(right.raw) != len(right.value)) {
		return protocolURIComponentKey(left, fold) == protocolURIComponentKey(right, fold)
	}
	if fold {
		return text.CompareFold(left.value, right.value) == 0
	}
	return bytes.Equal(left.value, right.value)
}
