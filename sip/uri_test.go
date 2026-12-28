package sip_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestCommonURIKindsAndUnderlyingIdentity(t *testing.T) {
	for _, tc := range []struct {
		input, scheme string
		kind          sip.URIKind
		sipView       bool
	}{
		{"SiP:a@example.net", "sip", sip.URISIP, true},
		{"SiPs:a@example.net", "sips", sip.URISIP, true},
		{"TeL:+1-(212)-555-0123", "tel", sip.URITelephone, false},
		{"HTTPS://Example.NET:443/a%2Fb?q=Hi#part", "HTTPS", sip.URIOpaque, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			u := parseCommonURITest(t, tc.input, sip.URIParseOptions{})
			if u.Kind() != tc.kind || u.Scheme() != tc.scheme || u.Underlying() != u {
				t.Fatalf("kind = %v, scheme = %q, underlying is self = %t", u.Kind(), u.Scheme(), u.Underlying() == u)
			}
			view, ok := u.AsSIPURI()
			if ok != tc.sipView || (view != nil) != tc.sipView {
				t.Fatalf("AsSIPURI = (%v, %t), expected SIP view %t", view, ok, tc.sipView)
			}
			if tc.sipView {
				second, _ := u.AsSIPURI()
				if second != view || string(view.Components().Scheme) != tc.scheme {
					t.Fatal("AsSIPURI returned a copy or changed the scheme")
				}
			}
			if _, ok := u.TelephoneComponents(); ok != (tc.kind == sip.URITelephone) {
				t.Fatalf("TelephoneComponents reported presence %t for kind %v", ok, tc.kind)
			}
			if _, ok := u.OpaqueContent(); ok != (tc.kind == sip.URIOpaque) {
				t.Fatalf("OpaqueContent reported presence %t for kind %v", ok, tc.kind)
			}
			if _, ok := u.DisplayName(); ok {
				t.Fatal("bare URI has a display name")
			}
		})
	}
	u := parseCommonURITest(t, "sip:a@example.net", sip.URIParseOptions{})
	view, _ := u.AsSIPURI()
	if err := view.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	if u.Scheme() != "sips" {
		t.Fatal("mutating the SIP view did not change its owning common URI")
	}
	requireCommonURIWrite(t, u, sip.SIPURIWriteOptions{}, "sips:a@example.net")
}

func TestCommonURIParseNameAddressOptionsAndDisplay(t *testing.T) {
	for _, tc := range []struct {
		input, scheme, display string
		childKind              sip.URIKind
		force                  bool
	}{
		{"tel:+1212", "tel", "", sip.URITelephone, true},
		{"\"Alice\" <tel:+1212>", "tel", "Alice", sip.URITelephone, true},
		{"\"A\\\"B É\" <sip:a@example.net>", "sip", "A\\\"B É", sip.URISIP, false},
		{" 	Alice  Smith	 <sip:a@example.net>", "sip", "Alice  Smith", sip.URISIP, false},
		{"\"\" <x:opaque>", "x", "", sip.URIOpaque, false},
		{"<x:opaque>", "x", "", sip.URIOpaque, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			u := parseCommonURITest(t, tc.input, sip.URIParseOptions{ForceNameAddress: tc.force})
			child := u.Underlying()
			display, ok := u.DisplayName()
			if u.Kind() != sip.URINameAddress || u.Scheme() != tc.scheme || child == nil || child == u ||
				child.Kind() != tc.childKind || child.Underlying() != child || child.Scheme() != tc.scheme ||
				u.Underlying() != child || !ok || string(display) != tc.display || cap(display) != len(display) {
				t.Fatalf("wrapper kind %v, scheme %q, display (%q, %t) with capacity %d, child %v",
					u.Kind(), u.Scheme(), display, ok, cap(display), child)
			}
			if view, ok := u.AsSIPURI(); view != nil || ok {
				t.Fatal("wrapper unexpectedly exposed itself as a bare SIP value")
			}
			if _, ok := u.TelephoneComponents(); ok {
				t.Fatal("wrapper unexpectedly exposed its child telephone components")
			}
		})
	}
}

func TestCommonURIFromToProfileAndMalformedInput(t *testing.T) {
	profile := sip.URIParseOptions{FromOrTo: true}
	wrappedSIP := parseCommonURITest(t, "<sip:a@example.net;transport=tcp>", profile)
	child, ok := wrappedSIP.Underlying().AsSIPURI()
	if !ok {
		t.Fatal("wrapped From/To URI lost its SIP child")
	}
	if value, ok := child.Parameter("transport"); !ok || string(value) != "tcp" {
		t.Fatalf("wrapped From/To SIP transport = (%q, %t)", value, ok)
	}
	wrappedTEL := parseCommonURITest(t, "<tel:5550123;phone-context=example.net>", profile)
	telephone, ok := wrappedTEL.Underlying().TelephoneComponents()
	if !ok || string(telephone.PhoneContext) != "example.net" {
		t.Fatalf("wrapped From/To TEL components = (%+v, %t)", telephone, ok)
	}
	opaque := parseCommonURITest(t, "x:opaque;tag=blue", profile)
	if content, ok := opaque.OpaqueContent(); !ok || string(content) != "opaque;tag=blue" {
		t.Fatalf("bare From/To opaque content = (%q, %t)", content, ok)
	}
	for _, tc := range []struct {
		input   string
		options sip.URIParseOptions
	}{
		{"tel:5550123;phone-context=example.net", profile},
		{"tel:+1212;ext=42", sip.URIParseOptions{FromOrTo: true, ForceNameAddress: true}},
		{"sip:a@example.net;transport=tcp", profile},
		{"opaque", sip.URIParseOptions{}},
		{"x:", sip.URIParseOptions{}},
		{"x:a b", sip.URIParseOptions{}},
		{"<sip:a@example.net", sip.URIParseOptions{}},
		{"sip:a@example.net>", sip.URIParseOptions{}},
		{"<>", sip.URIParseOptions{}},
		{"\"Alice <sip:a@example.net>", sip.URIParseOptions{}},
		{"<sip:a@example.net>;tag=x", sip.URIParseOptions{}},
		{"<<sip:a@example.net>>", sip.URIParseOptions{}},
		{"SiP:a@", sip.URIParseOptions{}},
		{"tEl:+", sip.URIParseOptions{}},
	} {
		t.Run(tc.input, func(t *testing.T) {
			const guard = "\x00tail"
			backing := []byte(tc.input + guard)
			if u, err := sip.ParseURI(backing[:len(tc.input)], tc.options); u != nil || err == nil {
				t.Fatalf("invalid parse = (%v, %v)", u, err)
			}
			if string(backing) != tc.input+guard {
				t.Fatal("failed parse changed caller storage")
			}
		})
	}
}

func TestCommonURICountedBorrowAndOwnedClone(t *testing.T) {
	const input = "\"Office\" <x:opaque>"
	const context = ";adjacent"
	backing := []byte("!" + input + context)
	n := 1 + len(input)
	u, err := sip.ParseURI(backing[1:n:n], sip.URIParseOptions{})
	if err != nil || u == nil {
		t.Fatalf("exact counted parse = (%v, %v)", u, err)
	}
	display, displayOK := u.DisplayName()
	child := u.Underlying()
	if child == nil {
		t.Fatal("counted wrapper has no child")
	}
	content, contentOK := child.OpaqueContent()
	if !displayOK || string(display) != "Office" || cap(display) != len(display) || &display[0] != &backing[2] ||
		!contentOK || string(content) != "opaque" || cap(content) != len(content) || &content[0] != &backing[1+len("\"Office\" <x:")] {
		t.Fatalf("counted display = (%q, %t, cap %d), content = (%q, %t, cap %d)", display, displayOK, cap(display), content, contentOK, cap(content))
	}
	clone := u.Clone()
	if clone == nil || clone == u || clone.Underlying() == child || !clone.Match(u, sip.SIPURIMatchOptions{}) {
		t.Fatal("clone did not own an independent wrapper and child")
	}
	if string(backing) != "!"+input+context {
		t.Fatal("parse or clone changed input storage")
	}
	clear(backing[1:n])
	requireCommonURIWrite(t, clone, sip.SIPURIWriteOptions{}, input)
	requireCommonURIWrite(t, clone, sip.SIPURIWriteOptions{Context: sip.SIPURIRequest}, "x:opaque")
	if backing[0] != '!' || string(backing[n:]) != context {
		t.Fatal("source reuse or clone operation changed adjacent bytes")
	}

	// Spare capacity contains a syntactically valid suffix, but the count
	// still stops at the last byte of the original URI.
	const bare, suffix = "x:opaque", ";other=next"
	adjacent := []byte(bare + suffix)
	op, err := sip.ParseURI(adjacent[:len(bare)], sip.URIParseOptions{})
	if err != nil || op == nil {
		t.Fatalf("counted opaque parse with spare capacity = (%v, %v)", op, err)
	}
	requireCommonURIWrite(t, op, sip.SIPURIWriteOptions{}, bare)
}

func TestCommonURITelephoneConstructorAndSnapshots(t *testing.T) {
	plain, err := sip.NewTelephoneURI(sip.TelephoneURIComponents{
		Number: []byte("555-0123"), Extension: []byte("42"), PhoneContext: []byte("example.net"),
	})
	if err != nil || plain == nil {
		t.Fatalf("standard local TEL construction = (%v, %v)", plain, err)
	}
	requireCommonURIWrite(t, plain, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}, "tel:555-0123;ext=42;phone-context=example.net")

	input := sip.TelephoneURIComponents{
		Number: []byte("555-0123"), ISDNSubaddress: []byte("a@b,+"), PhoneContext: []byte("+1-212"),
		Parameters: []sip.URIParameter{
			{Name: []byte("z"), Value: []byte("a?b"), HasValue: true},
			{Name: []byte("a")},
		},
	}
	u, err := sip.NewTelephoneURI(input)
	if err != nil || u == nil || u.Kind() != sip.URITelephone || u.Scheme() != "tel" {
		t.Fatalf("constructed TEL = (%v, %v)", u, err)
	}
	if string(input.Parameters[0].Name) != "z" || string(input.Parameters[1].Name) != "a" {
		t.Fatal("constructor reordered caller parameters")
	}
	clearTelephoneTestComponents(input)
	const wire = "tel:555-0123;isub=a%40b%2C%2B;phone-context=+1-212;a;z=a%3Fb"
	requireCommonURIWrite(t, u, sip.SIPURIWriteOptions{}, wire)
	requireCommonURIWrite(t, u, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}, wire)
	snapshot, ok := u.TelephoneComponents()
	if !ok || string(snapshot.Number) != "555-0123" || string(snapshot.ISDNSubaddress) != "a@b,+" ||
		string(snapshot.PhoneContext) != "+1-212" || len(snapshot.Extension) != 0 || len(snapshot.Parameters) != 2 {
		t.Fatalf("TEL snapshot = (%+v, %t)", snapshot, ok)
	}
	if flag, value := snapshot.Parameters[0], snapshot.Parameters[1]; string(flag.Name) != "a" || flag.HasValue ||
		string(value.Name) != "z" || string(value.Value) != "a?b" || !value.HasValue {
		t.Fatalf("decoded TEL parameter snapshot = %+v", snapshot.Parameters)
	}
	clearTelephoneTestComponents(snapshot)
	requireCommonURIWrite(t, u, sip.SIPURIWriteOptions{}, wire)

	for _, invalid := range []sip.TelephoneURIComponents{
		{Number: []byte("555-0123")},
		{Number: []byte("555-0123"), PhoneContext: []byte("example.net;ext=42")},
		{Number: []byte("+1212"), Extension: []byte("42"), ISDNSubaddress: []byte("a")},
		{Number: []byte("+1212"), Parameters: []sip.URIParameter{{Name: []byte("M-future")}}},
	} {
		if got, err := sip.NewTelephoneURI(invalid); got != nil || err == nil {
			t.Fatalf("constructor accepted invalid components: (%v, %v)", got, err)
		}
	}
}

func TestCommonURITelephoneModesAndEquality(t *testing.T) {
	left := parseCommonURITest(t, "TeL:555-0123;z=BLUE;ext=4-2;phone-context=+1-(212);a", sip.URIParseOptions{})
	right := parseCommonURITest(t, "tel:5550123;A;phone-context=+1212;ext=42;Z=blue", sip.URIParseOptions{})
	missing := parseCommonURITest(t, "tel:5550123;phone-context=+1212;ext=42;Z=blue", sip.URIParseOptions{})
	differentScope := parseCommonURITest(t, "tel:5550123;A;phone-context=+1213;ext=42;Z=blue", sip.URIParseOptions{})
	for _, context := range []sip.SIPURIContext{sip.SIPURIRequest, sip.SIPURIFromTo, sip.SIPURIContact, sip.SIPURIRoute, sip.SIPURIOther} {
		requireCommonURIWrite(t, left, sip.SIPURIWriteOptions{Context: context}, "tel:555-0123;ext=4-2;phone-context=+1-(212);z=BLUE;a")
		for _, protocol := range []bool{false, true} {
			options := sip.SIPURIMatchOptions{Context: context, Protocol: protocol}
			if !left.Match(right, options) || !right.Match(left, options) || left.Match(missing, options) || left.Match(differentScope, options) {
				t.Fatalf("TEL equality changed with context %v, protocol %t", context, protocol)
			}
		}
	}
	requireCommonURIWrite(t, left, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}, "tel:555-0123;ext=4-2;phone-context=+1-(212);a;z=BLUE")
	if sip.CompareTelephoneNumbers([]byte("+1-(212)"), []byte("+1212")) != 0 ||
		sip.CompareTelephoneNumbers([]byte("+1212"), []byte("+1213")) >= 0 ||
		sip.CompareTelephoneNumbers([]byte("+1213"), []byte("+1212")) <= 0 ||
		sip.CompareTelephoneNumbers([]byte("+1212"), []byte("1212")) == 0 {
		t.Fatal("standalone telephone comparator did not preserve the normalized order or leading plus")
	}

	mandatory := parseCommonURITest(t, "tel:+1212;m-future=on", sip.URIParseOptions{})
	requireCommonURIWrite(t, mandatory, sip.SIPURIWriteOptions{}, "tel:+1212;m-future=on")
	if n, err := mandatory.WriteToBuffer(make([]byte, 80), sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}); n != 0 || err == nil {
		t.Fatalf("standard output accepted an unknown mandatory TEL parameter: (%d, %v)", n, err)
	}
}

func TestCommonURIOpaqueUtilityAndProtocolModes(t *testing.T) {
	const spelling = "HTTPS://Example.NET:443/a%2Fb?q=Hi#part"
	op := parseCommonURITest(t, spelling, sip.URIParseOptions{})
	if text, ok := op.OpaqueContent(); !ok || string(text) != "//Example.NET:443/a%2Fb?q=Hi#part" || cap(text) != len(text) {
		t.Fatalf("opaque content = (%q, %t), capacity %d", text, ok, cap(text))
	}
	requireCommonURIWrite(t, op, sip.SIPURIWriteOptions{Context: sip.SIPURIContact}, spelling)
	protocol := sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}
	if n, err := op.WriteToBuffer(make([]byte, len(spelling)), protocol); n != 0 || err == nil {
		t.Fatalf("standard output accepted a raw fragment: (%d, %v)", n, err)
	}
	const escaped = "HTTPS://Example.NET:443/a%2Fb?q=Hi%23part"
	requireCommonURIWrite(t, parseCommonURITest(t, escaped, sip.URIParseOptions{}), protocol, escaped)

	left := parseCommonURITest(t, "x:Alice/a%2Eb", sip.URIParseOptions{})
	for _, tc := range []struct {
		right             string
		utility, protocol bool
	}{
		{"X:Alice/a%2Eb", true, true},
		{"X:alice/A%2eb", true, false},
		{"x:Alice/a.b", false, false},
		{"x:Alice/./a%2Eb", false, false},
		{"y:Alice/a%2Eb", false, false},
	} {
		right := parseCommonURITest(t, tc.right, sip.URIParseOptions{})
		if left.Match(right, sip.SIPURIMatchOptions{}) != tc.utility ||
			left.Match(right, sip.SIPURIMatchOptions{Protocol: true}) != tc.protocol {
			t.Errorf("opaque utility or protocol comparison against %q disagreed", tc.right)
		}
	}
}

func TestCommonURINameAddressConstructionAssignmentAndMatching(t *testing.T) {
	display := []byte("A\\\"B É")
	borrowed := []byte("sip:a@example.net;transport=tcp")
	child, err := sip.ParseURI(borrowed, sip.URIParseOptions{})
	if err != nil || child == nil {
		t.Fatalf("SIP child parse = (%v, %v)", child, err)
	}
	wrapper := sip.NewNameAddress()
	emptyDisplay, ok := wrapper.DisplayName()
	if wrapper.Kind() != sip.URINameAddress || wrapper.Scheme() != "" || wrapper.Underlying() != nil || !ok || len(emptyDisplay) != 0 {
		t.Fatal("constructed name-address wrapper was not empty")
	}
	if n, err := wrapper.WriteToBuffer(make([]byte, 64), sip.SIPURIWriteOptions{}); n != 0 || err == nil {
		t.Fatalf("empty wrapper write = (%d, %v)", n, err)
	}
	if err := wrapper.SetNameAddress(display, child); err != nil {
		t.Fatal(err)
	}
	owned := wrapper.Underlying()
	if owned == nil || owned == child || wrapper.Underlying() != owned {
		t.Fatal("set did not retain a stable independent child")
	}
	clear(display)
	clear(borrowed)
	const wrapped = "\"A\\\"B É\" <sip:a@example.net;transport=tcp>"
	requireCommonURIWrite(t, wrapper, sip.SIPURIWriteOptions{}, wrapped)
	requireCommonURIWrite(t, wrapper, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}, "sip:a@example.net;transport=tcp")
	if err := wrapper.SetNameAddress([]byte("raw\"quote"), wrapper.Underlying()); err == nil {
		t.Fatal("setting an unescaped quoted display name succeeded")
	}
	requireCommonURIWrite(t, wrapper, sip.SIPURIWriteOptions{}, wrapped)

	const sourceText = "\"Office\" <tel:+1-(212)>"
	sourceBacking := []byte(sourceText)
	source, err := sip.ParseURI(sourceBacking, sip.URIParseOptions{})
	if err != nil || source == nil {
		t.Fatalf("source wrapper parse = (%v, %v)", source, err)
	}
	assigned := sip.NewNameAddress()
	if err := assigned.AssignFrom(source); err != nil {
		t.Fatal(err)
	}
	if assigned.Underlying() == source.Underlying() {
		t.Fatal("assignment retained the source wrapper child")
	}
	clear(sourceBacking)
	requireCommonURIWrite(t, assigned, sip.SIPURIWriteOptions{}, sourceText)
	requireCommonURIWrite(t, assigned, sip.SIPURIWriteOptions{Context: sip.SIPURIRequest}, "tel:+1-(212)")

	same := parseCommonURITest(t, "\"Office\" <tel:+1212>", sip.URIParseOptions{})
	lower := parseCommonURITest(t, "\"office\" <tel:+1212>", sip.URIParseOptions{})
	bare := parseCommonURITest(t, "tel:+1212", sip.URIParseOptions{})
	for _, context := range []sip.SIPURIContext{sip.SIPURIRequest, sip.SIPURIOther} {
		options := sip.SIPURIMatchOptions{Context: context}
		if !assigned.Match(same, options) || !same.Match(assigned, options) ||
			assigned.Match(lower, options) || assigned.Match(bare, options) {
			t.Fatalf("name-address comparison ignored kind or display spelling in context %v", context)
		}
	}
}

func TestCommonURIInvalidZeroEmptyAndCyclicChild(t *testing.T) {
	var zero sip.URI
	if zero.Kind() != sip.URIInvalid || zero.Scheme() != "" || zero.Underlying() != nil || zero.Clone() != nil ||
		zero.Match(&zero, sip.SIPURIMatchOptions{}) {
		t.Fatal("zero value exposed a usable URI")
	}
	if view, ok := zero.AsSIPURI(); view != nil || ok {
		t.Fatal("zero value exposed a SIP view")
	}
	if _, ok := zero.TelephoneComponents(); ok {
		t.Fatal("zero value exposed telephone components")
	}
	if _, ok := zero.OpaqueContent(); ok {
		t.Fatal("zero value exposed opaque content")
	}
	if _, ok := zero.DisplayName(); ok {
		t.Fatal("zero value exposed a display")
	}

	destination := parseCommonURITest(t, "<tel:+1212>", sip.URIParseOptions{})
	empty := sip.NewNameAddress()
	emptyClone := empty.Clone()
	if emptyClone == nil || emptyClone == empty || emptyClone.Kind() != sip.URINameAddress || emptyClone.Underlying() != nil ||
		emptyClone.Scheme() != "" {
		t.Fatal("an intentionally empty name-address did not clone to an independent empty wrapper")
	}
	if display, ok := emptyClone.DisplayName(); !ok || len(display) != 0 {
		t.Fatal("an intentionally empty name-address clone has an unexpected display")
	}
	for _, child := range []*sip.URI{nil, &zero, empty, destination} {
		if err := destination.SetNameAddress(nil, child); err == nil {
			t.Fatal("invalid or nested child was accepted")
		}
	}
	for _, source := range []*sip.URI{nil, &zero, empty, destination.Underlying()} {
		if err := destination.AssignFrom(source); err == nil {
			t.Fatal("invalid, empty or bare source was accepted for wrapper assignment")
		}
	}
	requireCommonURIWrite(t, destination, sip.SIPURIWriteOptions{}, "<tel:+1212>")

	t.Run("erased child", func(t *testing.T) {
		u := parseCommonURITest(t, "<tel:+1212>", sip.URIParseOptions{})
		*u.Underlying() = sip.URI{}
		requireCommonURIInvalidOperations(t, u)
	})
	t.Run("cyclic child made by public value assignment", func(t *testing.T) {
		u := parseCommonURITest(t, "<tel:+1212>", sip.URIParseOptions{})
		*u.Underlying() = *u
		requireCommonURIInvalidOperations(t, u)
	})
}

func requireCommonURIInvalidOperations(t *testing.T, u *sip.URI) {
	t.Helper()
	if u.Scheme() != "" || u.Underlying() != nil || u.Match(u, sip.SIPURIMatchOptions{}) {
		t.Fatal("invalid child exposed URI data or matched")
	}
	if u.Clone() != nil {
		t.Fatal("wrapper with a corrupted non-nil child returned a clone")
	}
	if n, err := u.WriteToBuffer(make([]byte, 80), sip.SIPURIWriteOptions{}); err == nil || n != 0 {
		t.Fatalf("invalid child write = (%d, %v)", n, err)
	}
	if err := sip.NewNameAddress().AssignFrom(u); err == nil {
		t.Fatal("invalid wrapper child could be assigned")
	}
}

func parseCommonURITest(t *testing.T, text string, options sip.URIParseOptions) *sip.URI {
	t.Helper()
	src := make([]byte, len(text))
	copy(src, text)
	uri, err := sip.ParseURI(src, options)
	if err != nil || uri == nil || string(src) != text {
		t.Fatalf("parse of %q = (%v, %v), input after parse %q", text, uri, err, src)
	}
	return uri
}

func requireCommonURIWrite(t *testing.T, uri *sip.URI, options sip.SIPURIWriteOptions, want string) {
	t.Helper()
	const guard = byte(0xB7)
	for _, spare := range []int{0, 5} {
		end := 1 + len(want) + spare
		backing := bytes.Repeat([]byte{guard}, end+1)
		n, err := uri.WriteToBuffer(backing[1:end:end], options)
		expected := bytes.Repeat([]byte{guard}, len(backing))
		copy(expected[1:], want)
		if err != nil || n != len(want) || !bytes.Equal(backing, expected) {
			t.Fatalf("write with %d spare = (%d, %v, %q), want counted %q", spare, n, err, backing, expected)
		}
	}
	short := bytes.Repeat([]byte{guard}, len(want)+2)
	n, err := uri.WriteToBuffer(short[1:len(want)], options)
	if n != 0 || !errors.Is(err, io.ErrShortBuffer) || short[0] != guard ||
		!bytes.Equal(short[len(want):], []byte{guard, guard}) {
		t.Fatalf("one-short write = (%d, %v), incorrectly accepted or changed a guard", n, err)
	}
}

func clearTelephoneTestComponents(c sip.TelephoneURIComponents) {
	clear(c.Number)
	clear(c.Extension)
	clear(c.ISDNSubaddress)
	clear(c.PhoneContext)
	for i, parameter := range c.Parameters {
		clear(parameter.Name)
		clear(parameter.Value)
		c.Parameters[i] = sip.URIParameter{}
	}
}
