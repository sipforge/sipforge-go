package sip_test

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestSIPURIExportedConstructorAndComponents(t *testing.T) {
	components := sip.SIPURIComponents{
		Scheme:   sip.SchemeSIPS,
		User:     []byte("al@ice+tag%"),
		Password: []byte("p:ss"),
		Host:     []byte("2001:DB8::7"),
		Port:     0,
		HasPort:  true,
		Parameters: []sip.SIPURIParameter{
			{Name: []byte("ttl"), Value: []byte("0"), HasValue: true},
			{Name: []byte("lr")},
			{Name: []byte("x?"), Value: []byte("a;b="), HasValue: true},
			{Name: []byte("flag")},
		},
		Headers: []sip.SIPURIHeader{
			{Name: []byte("subject"), Value: []byte("a&b=c\x00")},
			{Name: []byte("empty")},
		},
	}
	uri := newExportedSIPURITest(t, components)
	overwriteExportedURIComponents(components)

	snapshot := uri.Components()
	if snapshot.Scheme != sip.SchemeSIPS || string(snapshot.User) != "al@ice+tag%" ||
		string(snapshot.Password) != "p:ss" || string(snapshot.Host) != "2001:DB8::7" ||
		snapshot.Port != 0 || !snapshot.HasPort || len(snapshot.Parameters) != 4 || len(snapshot.Headers) != 2 {
		t.Fatalf("unexpected owned components: %+v", snapshot)
	}
	if p := snapshot.Parameters[2]; string(p.Name) != "x?" || string(p.Value) != "a;b=" || !p.HasValue {
		t.Fatalf("decoded extension parameter = %+v", p)
	}
	if h := snapshot.Headers[0]; string(h.Name) != "subject" || string(h.Value) != "a&b=c\x00" {
		t.Fatalf("decoded header = %+v", h)
	}
	if h := snapshot.Headers[1]; string(h.Name) != "empty" || len(h.Value) != 0 {
		t.Fatalf("empty header = %+v", h)
	}

	value, present := uri.Parameter("X?")
	if string(value) != "a;b=" || !present || cap(value) != len(value) {
		t.Fatalf("counted decoded parameter = (%q, %t), capacity %d", value, present, cap(value))
	}
	if value, found := uri.Parameter("FLAG"); value != nil || !found {
		t.Fatalf("bare flag = (%q, %t), expected present and no delimiter", value, found)
	}
	if value, found := uri.Parameter("missing"); value != nil || found {
		t.Fatalf("missing parameter = (%q, %t)", value, found)
	}
	if ttl, found := uri.TTL(); ttl != 0 || !found || !uri.LooseRouting() {
		t.Fatalf("present zero TTL = (%d, %t), loose routing = %t", ttl, found, uri.LooseRouting())
	}

	overwriteExportedURIComponents(snapshot)
	const wire = "sips:al%40ice+tag%25:p%3Ass@[2001:DB8::7];ttl=0;lr;x%3F=a%3Bb%3D;flag?subject=a%26b%3Dc%00&empty="
	requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{}, wire)
	after := uri.Components()
	if string(after.User) != "al@ice+tag%" || string(after.Host) != "2001:DB8::7" || !after.HasPort ||
		string(after.Parameters[2].Name) != "x?" || string(after.Headers[0].Value) != "a&b=c\x00" {
		t.Fatalf("snapshot mutation affected URI components: %+v", after)
	}
}

func TestSIPURIExportedConstructorOptionalValues(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		user, pass []byte
	}{
		{"omitted user and password", "sip:example.net", nil, nil},
		{"user without password", "sip:a@example.net", []byte("a"), nil},
		{"present empty password", "sip:a:@example.net", []byte("a"), []byte{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := newExportedSIPURITest(t, sip.SIPURIComponents{
				Scheme: sip.SchemeSIP, Host: []byte("example.net"), User: tc.user, Password: tc.pass,
			})
			components := uri.Components()
			if (components.User == nil) != (tc.user == nil) || !bytes.Equal(components.User, tc.user) ||
				(components.Password == nil) != (tc.pass == nil) || !bytes.Equal(components.Password, tc.pass) ||
				components.HasPort || components.Port != 0 || uri.LooseRouting() {
				t.Fatalf("omitted or explicitly empty component changed: %+v", components)
			}
			if _, present := uri.TTL(); present {
				t.Fatal("omitted TTL became present")
			}
			requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{}, tc.wire)
		})
	}
}

func TestSIPURIExportedConstructorRejectsInvalidComponents(t *testing.T) {
	for _, host := range []string{
		"", "[2001:db8::7]", "fe80::1%1", "192.000.2.7", "192.0.2.256", "example.net:5070",
		"a@example.net", "example.net;transport=tcp", "example.net?subject=demo", "example.net ",
	} {
		t.Run("host="+host, func(t *testing.T) {
			uri, err := sip.NewSIPURI(sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: []byte(host)})
			if uri != nil || err == nil {
				t.Fatalf("invalid host was accepted as (%+v, %v)", uri, err)
			}
		})
	}

	for _, tc := range []struct {
		name       string
		components sip.SIPURIComponents
	}{
		{"unsupported scheme", sip.SIPURIComponents{Scheme: "tel", Host: []byte("example.net")}},
		{"nonzero port without presence", sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: []byte("example.net"), Port: 5060}},
		{"password without user", sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: []byte("example.net"), Password: []byte("pass")}},
		{"invalid TTL", sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: []byte("example.net"), Parameters: []sip.SIPURIParameter{
			{Name: []byte("TTL"), Value: []byte("256"), HasValue: true},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri, err := sip.NewSIPURI(tc.components)
			if uri != nil || err == nil {
				t.Fatalf("invalid components were accepted as (%+v, %v)", uri, err)
			}
		})
	}
}

func TestSIPURIExportedParseOptionsCloneAndAssign(t *testing.T) {
	const bare = "sip:a@example.net"
	var exact [len(bare)]byte
	copy(exact[:], bare)
	plain := parseExportedSIPURITest(t, exact[:], sip.SIPURIParseOptions{FromOrTo: true})
	requireExportedSIPURIWrite(t, plain, sip.SIPURIWriteOptions{}, bare)

	for _, suffix := range []string{";transport=tcp", "?subject=Hi"} {
		input := []byte(bare + suffix)
		if uri, err := sip.ParseSIPURI(input, sip.SIPURIParseOptions{FromOrTo: true}); uri != nil || err == nil || string(input) != bare+suffix {
			t.Fatalf("From/To parse accepted suffix or changed input: (%+v, %v), input %q", uri, err, input)
		}
	}

	const input = "sip:a%40b:p%3Ass@example.net:5070;x=blue?subject=a%26b"
	const neighbor = ";other=next"
	original := []byte(input + neighbor)
	source := parseExportedSIPURITest(t, original[:len(input):len(input)], sip.SIPURIParseOptions{})
	requireExportedSIPURIWrite(t, source, sip.SIPURIWriteOptions{}, input)
	clone := source.Clone()
	if clone == nil || clone == source || !clone.Match(source, sip.SIPURIMatchOptions{Protocol: true}) {
		t.Fatal("clone did not preserve the source URI as an independent value")
	}
	destination := newExportedSIPURITest(t, sip.SIPURIComponents{Scheme: sip.SchemeSIPS, Host: []byte("old.example.net")})
	if err := destination.AssignFrom(source); err != nil {
		t.Fatal(err)
	}
	source = nil
	clear(original[:len(input)])
	if string(original[len(input):]) != neighbor {
		t.Fatal("rewriting source bytes changed its neighbor")
	}

	requireExportedSIPURIWrite(t, clone, sip.SIPURIWriteOptions{}, input)
	const secure = "sips:a%40b:p%3Ass@example.net:5070;x=blue?subject=a%26b"
	requireExportedSIPURIWrite(t, destination, sip.SIPURIWriteOptions{}, secure)
	if err := clone.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	requireExportedSIPURIWrite(t, clone, sip.SIPURIWriteOptions{}, secure)
	if err := clone.SetScheme("tel"); err == nil {
		t.Fatal("unsupported scheme was accepted")
	}
	requireExportedSIPURIWrite(t, clone, sip.SIPURIWriteOptions{}, secure)
	if err := clone.SetScheme(sip.SchemeSIP); err != nil {
		t.Fatal(err)
	}
	requireExportedSIPURIWrite(t, destination, sip.SIPURIWriteOptions{}, secure)
}

func TestSIPURIExportedConstructedSchemeSelection(t *testing.T) {
	uri := newExportedSIPURITest(t, sip.SIPURIComponents{
		Scheme: sip.SchemeSIP,
		User:   []byte("a"),
		Host:   []byte("example.net"),
	})
	requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{}, "sip:a@example.net")
	if err := uri.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	components := uri.Components()
	if components.Scheme != sip.SchemeSIPS || string(components.User) != "a" || string(components.Host) != "example.net" {
		t.Fatalf("scheme selection changed components unexpectedly: %+v", components)
	}
	requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{}, "sips:a@example.net")
}

func TestSIPURIExportedConcurrentOperations(t *testing.T) {
	for _, worker := range []struct{ name, input, equivalent string }{
		{
			"secure IPv6", "sips:Alice:p%3Ass@[2001:DB8::7]:5061;transport=tcp?subject=",
			"SIPS:%41lice:p%3ass@[2001:db8:0:0:0:0:0:7]:5061;TRANSPORT=TCP?Subject=",
		},
		{
			"SIP hostname", "sip:b+tag@example.net;x=%3b?priority=URGENT",
			"SIP:b+tag@EXAMPLE.NET;X=%3B?Priority=urgent",
		},
	} {
		t.Run(worker.name, func(t *testing.T) {
			t.Parallel()
			src := make([]byte, len(worker.input))
			copy(src, worker.input)
			equivalent := make([]byte, len(worker.equivalent))
			copy(equivalent, worker.equivalent)
			peer := parseExportedSIPURITest(t, equivalent, sip.SIPURIParseOptions{})
			dst := make([]byte, len(worker.input))
			for range 64 {
				uri := parseExportedSIPURITest(t, src, sip.SIPURIParseOptions{})
				if !uri.Match(peer, sip.SIPURIMatchOptions{}) || !uri.Match(peer, sip.SIPURIMatchOptions{Protocol: true}) {
					t.Fatal("parallel worker did not match its own equivalent URI")
				}
				n, err := uri.WriteToBuffer(dst, sip.SIPURIWriteOptions{})
				if err != nil || n != len(dst) || string(dst) != worker.input {
					t.Fatalf("parallel write = (%d, %v, %q), want counted %q", n, err, dst, worker.input)
				}
			}
			if string(src) != worker.input || string(equivalent) != worker.equivalent {
				t.Fatal("parallel parse, comparison or write changed input storage")
			}
		})
	}
}

func TestSIPURIExportedBoundedWriteAndContactOptions(t *testing.T) {
	const address = "sip:a@example.net:5071"
	const input = address + ";transport=udp;maddr=239.1.2.3;ttl=0;lr;method=OPTIONS;x?subject="
	uri := parseExportedSIPURITest(t, []byte(input), sip.SIPURIParseOptions{})
	const registration = address + ";transport=udp;maddr=239.1.2.3;ttl=0;x?subject="
	const dialog = address + ";transport=udp;maddr=239.1.2.3;lr;x"
	for _, tc := range []struct {
		name    string
		options sip.SIPURIWriteOptions
		want    string
	}{
		{"default utility", sip.SIPURIWriteOptions{}, input},
		{"utility Contact", sip.SIPURIWriteOptions{Context: sip.SIPURIContact}, registration},
		{"utility From/To omits port", sip.SIPURIWriteOptions{Context: sip.SIPURIFromTo}, "sip:a@example.net;x"},
		{"utility From/To includes port when requested", sip.SIPURIWriteOptions{Context: sip.SIPURIFromTo, IncludeFromToPort: true}, address + ";x"},
		{"protocol registration Contact overrides utility context", sip.SIPURIWriteOptions{Context: sip.SIPURIFromTo, ProtocolField: sip.SIPURIProtocolRegistrationContact}, registration},
		{"protocol redirection Contact", sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRedirectionContact}, registration},
		{"protocol dialog Contact overrides utility Contact", sip.SIPURIWriteOptions{Context: sip.SIPURIContact, ProtocolField: sip.SIPURIProtocolDialogContact}, dialog},
		{"protocol From/To ignores utility port option", sip.SIPURIWriteOptions{Context: sip.SIPURIFromTo, IncludeFromToPort: true, ProtocolField: sip.SIPURIProtocolFromTo}, "sip:a@example.net;x"},
		{"protocol Route", sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRoute}, dialog},
		{"protocol Record-Route", sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRecordRoute}, dialog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireExportedSIPURIWrite(t, uri, tc.options, tc.want)
			const guard = byte(0xB7)
			backing := bytes.Repeat([]byte{guard}, len(tc.want)+2)
			// A larger capacity makes it possible to catch writes outside len.
			limit := len(tc.want) - 1
			n, err := uri.WriteToBuffer(backing[1:1+limit], tc.options)
			if !errors.Is(err, io.ErrShortBuffer) || n != 0 {
				t.Fatalf("short write = (%d, %v), expected no usable result", n, err)
			}
			if backing[0] != guard || !bytes.Equal(backing[1+limit:], bytes.Repeat([]byte{guard}, len(backing)-limit-1)) {
				t.Fatalf("short write changed bytes beyond its slice: %x", backing)
			}
		})
	}

	withoutPort := parseExportedSIPURITest(t, []byte("sip:a@example.net;x"), sip.SIPURIParseOptions{})
	withPort := parseExportedSIPURITest(t, []byte(address+";x"), sip.SIPURIParseOptions{})
	if !withoutPort.Match(withPort, sip.SIPURIMatchOptions{Context: sip.SIPURIFromTo}) ||
		withoutPort.Match(withPort, sip.SIPURIMatchOptions{Context: sip.SIPURIFromTo, Protocol: true}) {
		t.Fatal("utility From/To and protocol port matching were not independent")
	}
}

func TestSIPURIExportedValidateTransport(t *testing.T) {
	multicast := netip.MustParseAddr("239.1.2.3")
	unicast := netip.MustParseAddr("192.0.2.7")
	for _, tc := range []struct {
		name, input, transport string
		reliable, wantErr      bool
		resolved               netip.Addr
	}{
		{"SIPS reliable transport", "sips:a@example.net", "tls", true, false, netip.Addr{}},
		{"SIPS unreliable transport", "sips:a@example.net", "udp", false, true, netip.Addr{}},
		{"ordinary SIP with no TTL", "sip:a@example.net", "udp", false, false, netip.Addr{}},
		{"zero TTL with UDP multicast", "sip:a@example.net;maddr=relay.example.net;ttl=0", "UDP", false, false, multicast},
		{"zero TTL with resolved unicast", "sip:a@example.net;maddr=relay.example.net;ttl=0", "udp", false, true, unicast},
		{"TTL requires UDP", "sip:a@example.net;maddr=relay.example.net;ttl=1", "tcp", true, true, multicast},
		{"TTL requires maddr parameter", "sip:a@example.net;ttl=1", "udp", false, true, multicast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := parseExportedSIPURITest(t, []byte(tc.input), sip.SIPURIParseOptions{})
			if err := uri.ValidateTransport(tc.transport, tc.reliable, tc.resolved); (err != nil) != tc.wantErr {
				t.Fatalf("transport validation error = %v, want error %t", err, tc.wantErr)
			}
		})
	}
}

func TestSIPURIExportedProtocolRejectsImpossibleTransportAndTTL(t *testing.T) {
	multicast := netip.MustParseAddr("239.1.2.3")
	fields := []sip.SIPURIProtocolField{
		sip.SIPURIProtocolRequest,
		sip.SIPURIProtocolRegistrationContact,
		sip.SIPURIProtocolRedirectionContact,
	}
	for _, tc := range []struct {
		name, input, reportedTransport string
		reportedReliable               bool
	}{
		{"SIPS explicit UDP", "sips:a@example.net;transport=UDP", "tcp", true},
		{"SIPS with TTL", "sips:a@example.net;maddr=239.1.2.3;ttl=0", "udp", true},
		{"TTL without maddr", "sip:a@example.net;ttl=0", "udp", false},
		{"explicit TCP with TTL", "sip:a@example.net;transport=tcp;maddr=239.1.2.3;ttl=0", "udp", false},
		{"numeric unicast maddr with TTL", "sip:a@example.net;maddr=192.0.2.7;ttl=0", "udp", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := parseExportedSIPURITest(t, []byte(tc.input), sip.SIPURIParseOptions{})
			requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{}, tc.input)
			for _, field := range fields {
				dst := make([]byte, len(tc.input)+16)
				n, err := uri.WriteToBuffer(dst, sip.SIPURIWriteOptions{ProtocolField: field})
				if err == nil || n != 0 {
					t.Errorf("protocol field %v returned (%d, %v) for an impossible URI", field, n, err)
				}
			}
			if err := uri.ValidateTransport(tc.reportedTransport, tc.reportedReliable, multicast); err == nil {
				t.Error("transport validation let reported transport or multicast override an invalid URI")
			}
		})
	}
}

func TestSIPURIExportedProtocolTTLFilteringAndResolution(t *testing.T) {
	t.Run("dialog Contact filters TTL before validation", func(t *testing.T) {
		input := []byte("sip:a@example.net;transport=tcp;ttl=0;lr?subject=")
		uri := parseExportedSIPURITest(t, input, sip.SIPURIParseOptions{})
		requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolDialogContact},
			"sip:a@example.net;transport=tcp;lr")
	})

	t.Run("hostname maddr remains valid until resolution", func(t *testing.T) {
		const input = "sip:a@example.net;transport=udp;maddr=relay.example.net;ttl=0"
		uri := parseExportedSIPURITest(t, []byte(input), sip.SIPURIParseOptions{})
		for _, field := range []sip.SIPURIProtocolField{
			sip.SIPURIProtocolRequest,
			sip.SIPURIProtocolRegistrationContact,
			sip.SIPURIProtocolRedirectionContact,
		} {
			requireExportedSIPURIWrite(t, uri, sip.SIPURIWriteOptions{ProtocolField: field}, input)
		}
		if err := uri.ValidateTransport("udp", false, netip.MustParseAddr("239.1.2.3")); err != nil {
			t.Fatalf("hostname maddr with multicast resolution was rejected: %v", err)
		}
		if err := uri.ValidateTransport("udp", false, netip.MustParseAddr("192.0.2.7")); err == nil {
			t.Fatal("hostname maddr with unicast resolution was accepted")
		}
	})
}

func TestSIPURIExportedHeaderEquality(t *testing.T) {
	parse := func(text string) *sip.SIPURI {
		return parseExportedSIPURITest(t, []byte("sip:a@example.net?"+text), sip.SIPURIParseOptions{})
	}
	left := parse("Priority=URGENT&subject=Demo&%78-binary=a%00b%00")
	same := parse("X-Binary=%61%00b%00&Subject=Demo&PRIORITY=urgent")
	differentSubject := parse("X-Binary=%61%00b%00&Subject=demo&PRIORITY=urgent")
	differentBinary := parse("X-Binary=%41%00b%00&Subject=Demo&PRIORITY=urgent")
	for _, protocol := range []bool{false, true} {
		options := sip.SIPURIMatchOptions{Protocol: protocol, Context: sip.SIPURIFromTo}
		if !left.Match(same, options) || !same.Match(left, options) ||
			left.Match(differentSubject, options) || left.Match(differentBinary, options) {
			t.Fatalf("default header matching failed with protocol mode %t", protocol)
		}
		options.HeaderEqual = func(name, a, b []byte) bool {
			switch {
			case bytes.EqualFold(name, []byte("x-binary")):
				want := []byte("a\x00b\x00")
				return bytes.EqualFold(a, want) && bytes.EqualFold(b, want) && cap(a) == len(a) && cap(b) == len(b)
			case bytes.EqualFold(name, []byte("subject")), bytes.EqualFold(name, []byte("priority")):
				return bytes.EqualFold(a, b)
			default:
				return bytes.Equal(a, b)
			}
		}
		if !left.Match(differentSubject, options) || !differentSubject.Match(left, options) ||
			!left.Match(differentBinary, options) || !differentBinary.Match(left, options) {
			t.Fatalf("custom decoded field comparison failed with protocol mode %t", protocol)
		}
	}
}

func TestSIPURIExportedHeaderEqualityWithURIValues(t *testing.T) {
	const root = "sip:a@example.net?"
	const bare = "x-peer=sip:b%40example.net"
	const one = bare + "%3Bx%3Done"
	const two = bare + "%3Bx%3Dtwo"
	const three = bare + "%3Bx%3Dthree"
	left := parseExportedSIPURITest(t, []byte(root+bare+"&"+one), sip.SIPURIParseOptions{})
	right := parseExportedSIPURITest(t, []byte(root+one+"&"+two), sip.SIPURIParseOptions{})
	reordered := parseExportedSIPURITest(t, []byte(root+two+"&"+one), sip.SIPURIParseOptions{})
	withoutCounterpart := parseExportedSIPURITest(t, []byte(root+two+"&"+three), sip.SIPURIParseOptions{})
	options := sip.SIPURIMatchOptions{
		Protocol: true,
		HeaderEqual: func(name, a, b []byte) bool {
			if !bytes.EqualFold(name, []byte("x-peer")) {
				return bytes.Equal(a, b)
			}
			uriA, errA := sip.ParseSIPURI(a, sip.SIPURIParseOptions{})
			uriB, errB := sip.ParseSIPURI(b, sip.SIPURIParseOptions{})
			return errA == nil && errB == nil && uriA.Match(uriB, sip.SIPURIMatchOptions{Protocol: true})
		},
	}
	// The bare URI matches either extension, while the URI with x=one
	// matches only its own counterpart. Header order cannot choose the result.
	if !left.Match(right, options) || !right.Match(left, options) || !left.Match(reordered, options) {
		t.Fatal("URI-valued headers did not find an order-independent pairing")
	}
	if left.Match(withoutCounterpart, options) || withoutCounterpart.Match(left, options) {
		t.Fatal("URI-valued header without a counterpart was matched")
	}
}

func TestSIPURIExportedHeaderEqualityViewsAfterCopies(t *testing.T) {
	borrowed := parseExportedSIPURITest(t, []byte("sip:a@example.net?%78-bin=a%00b"), sip.SIPURIParseOptions{})
	clone := borrowed.Clone()
	if clone == nil {
		t.Fatal("valid URI returned no clone")
	}
	assigned := newExportedSIPURITest(t, sip.SIPURIComponents{Scheme: sip.SchemeSIP, Host: []byte("old.example.net")})
	if err := assigned.AssignFrom(borrowed); err != nil {
		t.Fatal(err)
	}
	equal := func(name, left, right []byte) bool {
		wantValue := []byte("a\x00b")
		return string(name) == "x-bin" && cap(name) == len(name) &&
			bytes.Equal(left, wantValue) && cap(left) == len(left) &&
			bytes.Equal(right, wantValue) && cap(right) == len(right)
	}
	for _, tc := range []struct {
		name        string
		left, right *sip.SIPURI
	}{
		{"borrowed and cloned", borrowed, clone},
		{"borrowed and assigned", borrowed, assigned},
		{"cloned and assigned", clone, assigned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, protocol := range []bool{false, true} {
				options := sip.SIPURIMatchOptions{Protocol: protocol, HeaderEqual: equal}
				if !tc.left.Match(tc.right, options) || !tc.right.Match(tc.left, options) {
					t.Errorf("copied URI header did not expose length-capped counted names and values in protocol mode %t", protocol)
				}
			}
		})
	}
}

func newExportedSIPURITest(t *testing.T, components sip.SIPURIComponents) *sip.SIPURI {
	t.Helper()
	uri, err := sip.NewSIPURI(components)
	if err != nil || uri == nil {
		t.Fatalf("constructing SIP URI = (%+v, %v)", uri, err)
	}
	return uri
}

func parseExportedSIPURITest(t *testing.T, src []byte, options sip.SIPURIParseOptions) *sip.SIPURI {
	t.Helper()
	uri, err := sip.ParseSIPURI(src, options)
	if err != nil || uri == nil {
		t.Fatalf("parsing %q = (%+v, %v)", src, uri, err)
	}
	return uri
}

func overwriteExportedURIComponents(components sip.SIPURIComponents) {
	clear(components.User)
	clear(components.Password)
	clear(components.Host)
	for i, parameter := range components.Parameters {
		clear(parameter.Name)
		clear(parameter.Value)
		components.Parameters[i] = sip.SIPURIParameter{}
	}
	for i, header := range components.Headers {
		clear(header.Name)
		clear(header.Value)
		components.Headers[i] = sip.SIPURIHeader{}
	}
}

func requireExportedSIPURIWrite(t *testing.T, uri *sip.SIPURI, options sip.SIPURIWriteOptions, want string) {
	t.Helper()
	const guard = byte(0xB7)
	for _, spare := range []int{0, 7} {
		end := 1 + len(want) + spare
		backing := bytes.Repeat([]byte{guard}, end+1)
		n, err := uri.WriteToBuffer(backing[1:end:end], options)
		if err != nil || n != len(want) {
			t.Fatalf("write with %d spare = (%d, %v), want (%d, nil)", spare, n, err, len(want))
		}
		expected := bytes.Repeat([]byte{guard}, len(backing))
		copy(expected[1:], want)
		if !bytes.Equal(backing, expected) {
			t.Fatalf("written bytes and guards = %q, want %q", backing, expected)
		}
	}
}
