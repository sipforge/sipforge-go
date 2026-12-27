package sip

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrivateSIPURIMatchIdentity(t *testing.T) {
	const original = "sip:Alice:Secret@Example.NET"
	for _, tc := range []struct {
		name, left, right string
		want              bool
	}{
		{"scheme and host case fold", original, "SIP:Alice:Secret@example.net", true},
		{"SIP differs from SIPS", original, "sips:Alice:Secret@example.net", false},
		{"user case matters", original, "sip:alice:Secret@example.net", false},
		{"password case matters", original, "sip:Alice:secret@example.net", false},
		{"missing password", original, "sip:Alice@example.net", false},
		{"missing user information", original, "sip:example.net", false},
		{"hostnames differ", original, "sip:Alice:Secret@example.org", false},
		{"numeric versus named host", original, "sip:Alice:Secret@192.0.2.7", false},
		{"IPv6 spellings match", "sip:a@[2001:DB8::1]", "sip:a@[2001:0db8:0:0:0:0:0:1]", true},
		{"IPv6 mapped spellings match", "sip:a@[::ffff:192.0.2.7]", "sip:a@[0:0:0:0:0:FFFF:c000:207]", true},
		{"distinct IPv6 bits", "sip:a@[2001:db8::1]", "sip:a@[2001:db8::2]", false},
		{"native IPv4 and mapped IPv6 differ", "sip:a@192.0.2.7", "sip:a@[::ffff:192.0.2.7]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, tc.left, tc.right)
			for _, context := range privateURIComparisonContexts() {
				requirePrivateUtilityMatch(t, a, b, context, nil, tc.want)
			}
			requirePrivateProtocolMatch(t, a, b, nil, tc.want)
		})
	}

	t.Run("protocol preserves the explicitly empty password", func(t *testing.T) {
		a, b := parsePrivateURIComparison(t, "sip:a:@example.net", "sip:a@example.net")
		requirePrivateProtocolMatch(t, a, b, nil, false)
	})
}

func TestPrivateSIPURIMatchUtilityContextFields(t *testing.T) {
	const address = "sip:a@example.net"
	// Comparison order is Other, Request-URI, From/To, Contact, Route.
	for _, tc := range []struct {
		name, left, right string
		want              [5]bool
	}{
		{"explicit default port and absence", ":5060", "", [5]bool{false, false, true, false, false}},
		{"two positive ports", ":5070", ":5080", [5]bool{false, false, true, false, false}},
		{"transport change", ";transport=tcp", ";transport=udp", [5]bool{false, false, true, false, false}},
		{"missing transport", ";transport=udp", "", [5]bool{false, false, true, false, false}},
		{"maddr change", ";maddr=relay.example", ";maddr=other.example", [5]bool{false, false, true, false, false}},
		{"missing maddr", ";maddr=relay.example", "", [5]bool{false, false, true, false, false}},
		{"TTL change", ";ttl=1", ";ttl=2", [5]bool{false, false, true, false, true}},
		{"zero TTL and absence", ";ttl=0", "", [5]bool{false, false, true, false, true}},
		{"method change", ";method=OPTIONS", ";method=REGISTER", [5]bool{false, true, true, true, true}},
		{"missing method", ";method=OPTIONS", "", [5]bool{false, true, true, true, true}},
		{"user parameter change", ";user=phone", ";user=ip", [5]bool{}},
		{"missing user parameter", ";user=phone", "", [5]bool{}},
		{"header presence", "?subject=demo", "", [5]bool{}},
		{"port zero and absence", ":0", "", [5]bool{true, true, true, true, true}},
		{"transport case fold", ";transport=TCP", ";TRANSPORT=tcp", [5]bool{true, true, true, true, true}},
		{"maddr case fold", ";maddr=Relay.Example", ";MADDR=relay.example", [5]bool{true, true, true, true, true}},
		{"user parameter case fold", ";user=PHONE", ";USER=phone", [5]bool{true, true, true, true, true}},
		{"loose routing ignored", ";lr", "", [5]bool{true, true, true, true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, address+tc.left, address+tc.right)
			for i, context := range privateURIComparisonContexts() {
				requirePrivateUtilityMatch(t, a, b, context, nil, tc.want[i])
			}
		})
	}

	t.Run("presentation option does not change From To comparison", func(t *testing.T) {
		a, b := parsePrivateURIComparison(t, address+":5070", address+":5080")
		dst := make([]byte, len(address)+len(":5070"))
		n, err := a.writeSIPURI(dst, uriFromTo, true)
		if err != nil || n != len(dst) || string(dst) != address+":5070" {
			t.Fatalf("private From/To writer = (%q, %d, %v)", dst, n, err)
		}
		requirePrivateUtilityMatch(t, a, b, uriFromTo, nil, true)
	})
}

func TestPrivateSIPURIMatchProtocolPresenceAndSharedParameters(t *testing.T) {
	const address = "sip:a@example.net"
	for _, tc := range []struct {
		name, left, right string
		want              bool
	}{
		{"default port and absence", ":5060", "", false},
		{"zero port and absence", ":0", "", false},
		{"same explicit port value", ":005060", ":5060", true},
		{"explicit default transport and absence", ";transport=udp", "", false},
		{"zero TTL and absence", ";ttl=0", "", false},
		{"user and absence", ";user=ip", "", false},
		{"method and absence", ";method=INVITE", "", false},
		{"maddr and absence", ";maddr=relay.example", "", false},
		{"known parameters unordered with case-folded names", ";transport=TCP;user=PHONE;maddr=Relay.Example;ttl=0;method=OPTIONS",
			";METHOD=OPTIONS;%74TL=0;MADDR=relay.example;USER=phone;Transport=tcp", true},
		{"unknown parameter on one side", ";unknown=extension", "", true},
		{"one-sided lr ignored", ";lr", "", true},
		{"shared extensions matched without order", ";x=blue;y=red", ";Y=RED;X=BLUE;z=green", true},
		{"different shared extension differs", ";x=blue;y=red", ";Y=RED;X=black;z=green", false},
		{"duplicate extension invalidates even identical URIs", ";x=blue;X=blue", ";x=blue;X=blue", false},
		{"duplicate known parameter invalidates match", ";transport=tcp;%74ransport=tcp", ";transport=tcp", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, address+tc.left, address+tc.right)
			requirePrivateProtocolMatch(t, a, b, nil, tc.want)
		})
	}
}

func TestPrivateSIPURIMatchUtilityExtensionSets(t *testing.T) {
	const address = "sip:a@example.net"
	for _, tc := range []struct {
		name, left, right string
		want              bool
	}{
		{"case and order folded for shared names", ";x=blue;y=red", ";Y=RED;X=BLUE;z=green", true},
		{"different shared value", ";x=blue;y=red", ";Y=RED;X=black;z=green", false},
		{"names decoded and folded", ";%78=Blue", ";X=blue", true},
		{"same shared value set in different order", ";x=blue;X=green", ";x=Green;X=Blue", true},
		{"one repeated identical value is the same set", ";x=blue;X=BLUE", ";x=Blue", true},
		{"one missing value across a shared name", ";x=blue;X=green", ";x=Blue", false},
		{"unshared extension does not matter", ";x=blue", ";y=red", true},
		{"bare extension matches a bare counterpart", ";flag", ";FLAG", true},
		{"bare extension differs from explicit value", ";flag", ";FLAG=on", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, address+tc.left, address+tc.right)
			for _, context := range privateURIComparisonContexts() {
				requirePrivateUtilityMatch(t, a, b, context, nil, tc.want)
			}
		})
	}
}

func TestPrivateSIPURIMatchPercentSpelling(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		protocol          bool
	}{
		{"escaped unreserved letter matches", "sip:%61lice@EXAMPLE.net", "sip:alice@example.net", true},
		{"escaped unreserved in parameter and parameter name", "sip:a@example.net;%78=%62lue", "sip:a@example.net;X=BLUE", true},
		{"case of escape hex digits is immaterial", "sip:a%2fb@example.net", "sip:a%2Fb@example.net", true},
		{"escaped slash differs from literal slash in user", "sip:a%2Fb@example.net", "sip:a/b@example.net", false},
		{"escaped plus differs from literal plus in password", "sip:a:p%2Bass@example.net", "sip:a:p+ass@example.net", false},
		{"escaped ampersand differs from literal ampersand in parameter value", "sip:a@example.net;x=a%26b", "sip:a@example.net;x=a&b", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, tc.left, tc.right)
			requirePrivateUtilityMatch(t, a, b, uriOther, nil, true)
			requirePrivateProtocolMatch(t, a, b, nil, tc.protocol)
		})
	}

	t.Run("comparison does not recursively decode escaped percent", func(t *testing.T) {
		a, b := parsePrivateURIComparison(t, "sip:a%252Fb@example.net", "sip:a%2Fb@example.net")
		requirePrivateUtilityMatch(t, a, b, uriOther, nil, false)
		requirePrivateProtocolMatch(t, a, b, nil, false)
	})
}

func TestPrivateSIPURIMatchHeadersUsingFieldEquality(t *testing.T) {
	const address = "sip:a@example.net"
	var sawBinary bool
	equalField := func(name, left, right []byte) bool {
		switch strings.ToLower(string(name)) {
		case "priority":
			return bytes.EqualFold(left, right)
		case "x-binary":
			sawBinary = true
			return bytes.Equal(left, []byte("a\x00b\x00")) && bytes.Equal(right, []byte("a\x00b\x00"))
		default:
			return bytes.Equal(left, right)
		}
	}
	for _, tc := range []struct {
		name, left, right string
		want              bool
	}{
		{"reordered names and values obey their own rules",
			"?Priority=URGENT&subject=project%20X&%78-binary=a%00b%00&empty=",
			"?Empty=&X-BINARY=%61%00b%00&Subject=project%20X&priority=urgent", true},
		{"case-sensitive Call-ID by supplied rule", "?Call-ID=Alpha%40Example.NET", "?call-id=alpha%40Example.NET", false},
		{"case-sensitive subject by supplied rule", "?subject=demo&priority=urgent", "?Subject=Demo&Priority=URGENT", false},
		{"different priority", "?priority=normal", "?PRIORITY=urgent", false},
		{"empty header and absence", "?subject=", "", false},
		{"repeated header counterparts ignore order", "?x-report=red&x-report=blue", "?X-REPORT=blue&x-report=red", true},
		{"one counterpart cannot satisfy repeated headers", "?x-report=red&x-report=red&x-report=blue", "?x-report=red&x-report=blue&x-report=blue", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := parsePrivateURIComparison(t, address+tc.left, address+tc.right)
			for _, context := range privateURIComparisonContexts() {
				requirePrivateUtilityMatch(t, a, b, context, equalField, tc.want)
			}
			requirePrivateProtocolMatch(t, a, b, equalField, tc.want)
		})
	}
	if !sawBinary {
		t.Fatal("field comparator did not receive the decoded binary header")
	}

	t.Run("nil field comparator compares counted decoded values exactly", func(t *testing.T) {
		a, b := parsePrivateURIComparison(t, address+"?Subject=proj%65ct%20X&Priority=urgent", address+"?priority=urgent&subject=project%20X")
		requirePrivateUtilityMatch(t, a, b, uriOther, nil, true)
		requirePrivateProtocolMatch(t, a, b, nil, true)
		a, b = parsePrivateURIComparison(t, address+"?Priority=URGENT", address+"?priority=urgent")
		requirePrivateUtilityMatch(t, a, b, uriOther, nil, false)
		requirePrivateProtocolMatch(t, a, b, nil, false)
	})
}

func TestPrivateSIPURIMatchPreservesInputAndOrder(t *testing.T) {
	const left = "sip:a@[2001:DB8::1];z=2;x=1?subject=demo&priority=urgent"
	const right = "SIP:a@[2001:db8:0:0:0:0:0:1];X=1;Z=2?Priority=urgent&Subject=demo"
	srcA, srcB := []byte(left+";neighbor"), []byte(right+";neighbor")
	a := requirePrivateSIPURI(t, srcA[:len(left):len(left)], false)
	b := requirePrivateSIPURI(t, srcB[:len(right):len(right)], false)
	for _, context := range privateURIComparisonContexts() {
		requirePrivateUtilityMatch(t, a, b, context, nil, true)
	}
	requirePrivateProtocolMatch(t, a, b, nil, true)
	if string(srcA) != left+";neighbor" || string(srcB) != right+";neighbor" {
		t.Fatal("comparison changed URI input bytes or adjacent storage")
	}
	if string(a.parameters[0].name.raw) != "z" || string(a.headers[0].name.raw) != "subject" ||
		string(b.parameters[0].name.raw) != "X" || string(b.headers[0].name.raw) != "Priority" {
		t.Fatal("comparison changed encounter order of URI parameters or headers")
	}
}

func privateURIComparisonContexts() [5]uriContext {
	return [5]uriContext{uriOther, uriRequest, uriFromTo, uriContact, uriRoute}
}

func parsePrivateURIComparison(t *testing.T, left, right string) (*sipURI, *sipURI) {
	t.Helper()
	return requirePrivateSIPURI(t, []byte(left), false), requirePrivateSIPURI(t, []byte(right), false)
}

func requirePrivateUtilityMatch(t *testing.T, a, b *sipURI, context uriContext, equal uriHeaderEquality, want bool) {
	t.Helper()
	ab, ba := a.matchSIPURI(b, context, uriHeaderComparison{callback: equal}), b.matchSIPURI(a, context, uriHeaderComparison{callback: equal})
	if ab != want || ba != want {
		t.Errorf("utility match in context %v = (%t, %t), want %t in both directions", context, ab, ba, want)
	}
}

func requirePrivateProtocolMatch(t *testing.T, a, b *sipURI, equal uriHeaderEquality, want bool) {
	t.Helper()
	ab, ba := a.matchProtocolSIPURI(b, uriHeaderComparison{callback: equal}), b.matchProtocolSIPURI(a, uriHeaderComparison{callback: equal})
	if ab != want || ba != want {
		t.Errorf("protocol match = (%t, %t), want %t in both directions", ab, ba, want)
	}
}

func TestPrivateSIPURIMatchFindsAlternativeHeaderCounterpart(t *testing.T) {
	const bare = "ref=sip:a%40example.net"
	const one = bare + "%3Bx%3Done"
	const two = bare + "%3Bx%3Dtwo"

	fieldEqual := func(_ []byte, left, right []byte) bool {
		leftURI, leftErr := parseSIPURI(left, false)
		rightURI, rightErr := parseSIPURI(right, false)
		return leftErr == nil && rightErr == nil && leftURI.matchProtocolSIPURI(rightURI, uriHeaderComparison{})
	}

	for _, left := range []string{bare + "&" + one, one + "&" + bare} {
		for _, right := range []string{one + "&" + two, two + "&" + one} {
			a, aErr := parseSIPURI([]byte("sip:x@example.net?"+left), false)
			b, bErr := parseSIPURI([]byte("sip:x@example.net?"+right), false)
			if aErr != nil || bErr != nil {
				t.Fatalf("parse test URIs: %v, %v", aErr, bErr)
			}
			if !a.matchSIPURI(b, uriOther, uriHeaderComparison{callback: fieldEqual}) || !b.matchSIPURI(a, uriOther, uriHeaderComparison{callback: fieldEqual}) {
				t.Fatalf("URI header matching depends on order for %q and %q", left, right)
			}
		}
	}
}
