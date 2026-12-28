package sip_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func routingHeader(t *testing.T, name, value string) sip.Header {
	t.Helper()
	h, consumed, err := sip.ParseHeaderValue([]byte(name), []byte(value))
	if err != nil || consumed != len(value) {
		t.Fatalf("ParseHeaderValue(%q, %q) = count %d, %v", name, value, consumed, err)
	}
	return h
}

func routingAddress(t *testing.T, h sip.Header) *sip.AddressHeader {
	t.Helper()
	a, ok := h.Address()
	if !ok || a == nil {
		t.Fatalf("%q: %q is not an address", h.Name(), h.Value())
	}
	return a
}

func routingVia(t *testing.T, h sip.Header) *sip.ViaHeader {
	t.Helper()
	v, ok := h.Via()
	if !ok || v == nil {
		t.Fatalf("%q: %q is not a Via", h.Name(), h.Value())
	}
	return v
}

func routingSIPURI(t *testing.T, address *sip.AddressHeader) *sip.SIPURI {
	t.Helper()
	u := address.URI()
	if u == nil {
		t.Fatal("address has no URI")
	}
	s, ok := u.AsSIPURI()
	if !ok {
		t.Fatalf("address URI is %s, want SIP or SIPS", u.Scheme())
	}
	return s
}

func requireRoutingWire(t *testing.T, h sip.Header, want string) {
	t.Helper()
	const guard = 0xb7
	dst := bytes.Repeat([]byte{guard}, len(want)+2)
	n, err := h.WriteToBuffer(dst[1 : len(dst)-1 : len(dst)-1])
	if err != nil || n != len(want) || string(dst[1:len(dst)-1]) != want {
		t.Fatalf("write = %d, %v, row %q; want %q", n, err, dst, want)
	}
	if dst[0] != guard || dst[len(dst)-1] != guard {
		t.Fatal("typed field write touched outside the counted destination")
	}
	n, err = h.WriteToBuffer(dst[1:2:2])
	if n != 0 || !errors.Is(err, io.ErrShortBuffer) || dst[0] != guard {
		t.Fatalf("short write = %d, %v", n, err)
	}
}

func TestRoutingHeaderGroupedOrderAndWireNames(t *testing.T) {
	const input = frameTestStart +
		"m: \"Last, First\" <sip:a@example.net>, <sip:b@example.net>\r\n" +
		"Route: <sip:a.example.net;lr>, <sip:b.example.net;lr>\r\n" +
		"rEcord-Route: <sip:b.example.net;lr>, <sip:a.example.net;lr>\r\n" +
		"V: SIP/2.0/UDP a.example.net, SIP/2.0/UDP b.example.net\r\n" +
		"Contact: <sip:c@example.net>\r\nVia: SIP/2.0/TCP c.example.net\r\n\r\n"
	const output = frameTestStart +
		"Contact: \"Last, First\" <sip:a@example.net>\r\nContact: <sip:b@example.net>\r\n" +
		"Route: <sip:a.example.net;lr>\r\nRoute: <sip:b.example.net;lr>\r\n" +
		"Record-Route: <sip:b.example.net;lr>\r\nRecord-Route: <sip:a.example.net;lr>\r\n" +
		"Via: SIP/2.0/UDP a.example.net\r\nVia: SIP/2.0/UDP b.example.net\r\n" +
		"Contact: <sip:c@example.net>\r\nVia: SIP/2.0/TCP c.example.net\r\nContent-Length: 0\r\n\r\n"
	msg, err := sip.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	expected := []struct {
		kind                       sip.HeaderType
		name, wireName, value, key string
	}{
		{sip.HeaderContact, "Contact", "m", "\"Last, First\" <sip:a@example.net>", "a"},
		{sip.HeaderContact, "Contact", "m", "<sip:b@example.net>", "b"},
		{sip.HeaderRoute, "Route", "Route", "<sip:a.example.net;lr>", "a.example.net"},
		{sip.HeaderRoute, "Route", "Route", "<sip:b.example.net;lr>", "b.example.net"},
		{sip.HeaderRecordRoute, "Record-Route", "rEcord-Route", "<sip:b.example.net;lr>", "b.example.net"},
		{sip.HeaderRecordRoute, "Record-Route", "rEcord-Route", "<sip:a.example.net;lr>", "a.example.net"},
		{sip.HeaderVia, "Via", "V", "SIP/2.0/UDP a.example.net", "a.example.net"},
		{sip.HeaderVia, "Via", "V", "SIP/2.0/UDP b.example.net", "b.example.net"},
		{sip.HeaderContact, "Contact", "Contact", "<sip:c@example.net>", "c"},
		{sip.HeaderVia, "Via", "Via", "SIP/2.0/TCP c.example.net", "c.example.net"},
	}
	if msg.HeaderCount() != len(expected) {
		t.Fatalf("grouped rows gave %d items; want %d", msg.HeaderCount(), len(expected))
	}
	for i, want := range expected {
		h, ok := msg.HeaderAt(i)
		if !ok || h.Type() != want.kind || string(h.Name()) != want.name || string(h.WireName()) != want.wireName ||
			string(h.Value()) != want.value || cap(h.Value()) != len(h.Value()) {
			t.Fatalf("item %d = %v %q %q: %q, want %+v", i, h.Type(), h.Name(), h.WireName(), h.Value(), want)
		}
		var key []byte
		switch want.kind {
		case sip.HeaderVia:
			key = routingVia(t, h).SentByHost()
		case sip.HeaderContact:
			address := routingAddress(t, h)
			if i == 0 && string(address.DisplayName()) != "Last, First" {
				t.Fatalf("quoted comma lost from display name %q", address.DisplayName())
			}
			key = routingSIPURI(t, address).Components().User
		default:
			key = routingSIPURI(t, routingAddress(t, h)).Components().Host
		}
		if string(key) != want.key {
			t.Fatalf("item %d addresses %q, want %q", i, key, want.key)
		}
	}
	requireMessageWire(t, msg, output)
}

func TestRoutingHeaderStructuralSingletonRepetition(t *testing.T) {
	for _, tt := range []struct {
		kind                    sip.HeaderType
		firstName, secondName   string
		firstValue, secondValue string
	}{
		{sip.HeaderFrom, "From", "f", "<sip:a@example.net>;tag=One", "<sip:b@example.net>;tag=Two"},
		{sip.HeaderTo, "To", "T", "<sip:a@example.net>", "<sip:b@example.net>"},
		{sip.HeaderCallID, "Call-ID", "i", "First", "Second"},
		{sip.HeaderCSeq, "CSeq", "cseq", "1 OPTIONS", "2 Team.Sync"},
	} {
		t.Run(tt.firstName, func(t *testing.T) {
			var diagnostics int
			p := sip.NewParser(sip.ParserOptions{Diagnostic: func(*sip.ParseError) { diagnostics++ }})
			src := []byte(frameTestStart + tt.firstName + ": " + tt.firstValue + "\r\n" +
				tt.secondName + ": " + tt.secondValue + "\r\n\r\n")
			m, err := p.Parse(src, nil)
			if err != nil || m.HeaderCount() != 2 || diagnostics != 0 {
				t.Fatalf("structural singleton repetition rejected: %v, diagnostics %d", err, diagnostics)
			}
			for i, value := range []string{tt.firstValue, tt.secondValue} {
				index, h, found := m.FindHeaderByType(tt.kind, i)
				if !found || index != i || string(h.Name()) != tt.firstName || string(h.Value()) != value {
					t.Fatalf("typed item %d = %q: %q, found %t at %d", i, h.Name(), h.Value(), found, index)
				}
			}
			if !strings.EqualFold(tt.firstName, tt.secondName) {
				if _, _, found := m.FindHeaderByName([]byte(tt.secondName), nil, 0); found {
					t.Fatal("name lookup matched wire alias instead of canonical primary name")
				}
			}
			if _, err := m.RequiredCapacity(); err == nil {
				t.Error("capacity check accepted repeated routing singleton")
			}
			if n, err := m.WriteToBuffer(make([]byte, 4096)); n != 0 || err == nil {
				t.Fatalf("wire write accepted repeated routing singleton: %d, %v", n, err)
			}
		})
	}
}

func TestRoutingAddressParameterScopeAndTags(t *testing.T) {
	for _, name := range []string{"From", "To", "Contact"} {
		t.Run(name, func(t *testing.T) {
			bare := routingHeader(t, name, "sip:a@example.net;x=Y")
			bareAddress := routingAddress(t, bare)
			if _, present := routingSIPURI(t, bareAddress).Parameter("x"); present {
				t.Fatal("bare field parameter became a URI parameter")
			}
			parameters := bareAddress.Parameters()
			if len(parameters) != 1 || string(parameters[0].Name) != "x" || !parameters[0].HasValue || string(parameters[0].Value) != "Y" {
				t.Fatalf("bare field parameters = %+v", parameters)
			}
			requireRoutingWire(t, bare, name+": <sip:a@example.net>;x=Y")

			bracketed := routingHeader(t, name, "<sip:a@example.net;x=Y>;z=Z")
			bracketedAddress := routingAddress(t, bracketed)
			if value, present := routingSIPURI(t, bracketedAddress).Parameter("x"); !present || string(value) != "Y" {
				t.Fatalf("bracketed URI parameter = %q, present %t", value, present)
			}
			parameters = bracketedAddress.Parameters()
			if len(parameters) != 1 || string(parameters[0].Name) != "z" || !parameters[0].HasValue || string(parameters[0].Value) != "Z" {
				t.Fatalf("bracketed field parameters = %+v", parameters)
			}
			requireRoutingWire(t, bracketed, name+": <sip:a@example.net;x=Y>;z=Z")
		})
	}
	for _, name := range []string{"From", "To"} {
		t.Run(name+" tag", func(t *testing.T) {
			const value = "\"A User\" <sip:a@example.net>;tag=AbC;x-ext"
			h := routingHeader(t, name, value)
			a := routingAddress(t, h)
			tag, present := a.Tag()
			params := a.Parameters()
			if string(a.DisplayName()) != "A User" || !present || string(tag) != "AbC" || cap(tag) != len(tag) ||
				len(params) != 2 || string(params[1].Name) != "x-ext" || params[1].HasValue {
				t.Fatalf("From/To projection = %q, %q, %t, %+v", a.DisplayName(), tag, present, params)
			}
			requireRoutingWire(t, h, name+": "+value)
		})
	}
	for _, name := range []string{"Route", "Record-Route"} {
		const value = "<sip:proxy.example.net;lr>;x-ext=Yes"
		h := routingHeader(t, name, value)
		a := routingAddress(t, h)
		params := a.Parameters()
		if !routingSIPURI(t, a).LooseRouting() || len(params) != 1 || string(params[0].Name) != "x-ext" ||
			string(params[0].Value) != "Yes" {
			t.Fatalf("loose route or extension lost for %s", name)
		}
		requireRoutingWire(t, h, name+": "+value)
	}
	from := routingHeader(t, "f", "<sip:a@example.net;user=phone>;tag=abc")
	requireRoutingWire(t, from, "From: <sip:a@example.net;user=phone>;tag=abc")
}

func TestRoutingAddressMalformedAndAtomicRowRecovery(t *testing.T) {
	for _, tt := range []struct{ name, value string }{
		{"From", "<sip:a@example.net"},
		{"From", "Alice<sip:a@example.net>"},
		{"To", "sip:a@example.net?subject=Text"},
		{"To", "sip:a,b@example.net"},
		{"To", "sip:a;b@example.net"},
		{"Route", "sip:proxy.example.net;lr"},
		{"Record-Route", "sip:proxy.example.net"},
		{"Contact", "*, <sip:a@example.net>"},
		{"Contact", "*;expires=0"},
		{"Contact", "<sip:a@example.net>, <sip:b@example.net>"},
		{"Via", "SIP/2.0/UDP a.example.net, SIP/2.0/UDP b.example.net"},
	} {
		t.Run(tt.name+" "+tt.value, func(t *testing.T) {
			if _, _, err := sip.ParseHeaderValue([]byte(tt.name), []byte(tt.value)); err == nil {
				t.Errorf("singular field accepted %s: %s", tt.name, tt.value)
			}
		})
	}
	requireRoutingWire(t, routingHeader(t, "From", "Alice <sip:a@example.net>"), "From: \"Alice\" <sip:a@example.net>")
	var diagnostics []*sip.ParseError
	p := sip.NewParser(sip.ParserOptions{Diagnostic: func(got *sip.ParseError) {
		diagnostics = append(diagnostics, got)
	}})
	input := []byte(frameTestStart +
		"X-Before: present\r\nm: <sip:a@example.net>,\r\n\t<sip:b@>\r\n" +
		"v: SIP/2.0/UDP one.example.net, INVALID\r\nX-After: present\r\n\r\n")
	m, err := p.Parse(input, nil)
	if err != nil || m.HeaderCount() != 2 || len(diagnostics) != 2 {
		t.Fatalf("malformed list row was partially applied or lost diagnostics: %v, %v", err, diagnostics)
	}
	for i, name := range []string{"X-Before", "X-After"} {
		h, _ := m.HeaderAt(i)
		if string(h.Name()) != name {
			t.Fatalf("generic survivor %d = %q", i, h.Name())
		}
	}
	for i, line := range []int{3, 5} {
		got := diagnostics[i]
		if got.Section != sip.ParseHeader || got.Line != line || got.Cause == nil {
			t.Fatalf("diagnostic %d = %+v", i, got)
		}
	}
}

func TestRoutingContactNumericMetadataAndWildcard(t *testing.T) {
	for _, tt := range []struct {
		name, suffix        string
		preference          uint16
		expires             uint32
		hasPref, hasExpires bool
	}{
		{name: "absent"},
		{name: "zero", suffix: ";q=0;expires=0", hasPref: true, hasExpires: true},
		{name: "thousandths", suffix: ";q=0.005", preference: 5, hasPref: true},
		{name: "normal", suffix: ";q=0.125;expires=60", preference: 125, expires: 60, hasPref: true, hasExpires: true},
		{name: "maximum", suffix: ";q=1.000;expires=4294967295", preference: 1000, expires: 4294967295, hasPref: true, hasExpires: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := routingHeader(t, "Contact", "<sip:a@example.net>"+tt.suffix)
			check := func(a *sip.AddressHeader) {
				t.Helper()
				q, hasQ := a.Preference()
				expires, hasExpires := a.Expires()
				if a.Wildcard() || q != tt.preference || hasQ != tt.hasPref || expires != tt.expires || hasExpires != tt.hasExpires {
					t.Fatalf("Contact metadata q=%d present %t; expires=%d present %t", q, hasQ, expires, hasExpires)
				}
			}
			check(routingAddress(t, h))
			var dst [256]byte
			n, err := h.WriteToBuffer(dst[:])
			if err != nil {
				t.Fatal(err)
			}
			name, value, found := bytes.Cut(dst[:n], []byte(": "))
			if !found || string(name) != "Contact" {
				t.Fatalf("invalid wire field %q", dst[:n])
			}
			check(routingAddress(t, routingHeader(t, "Contact", string(value))))
		})
	}
	for _, invalid := range []string{";q=-0.1", ";q=1.001", ";q=0.0001", ";expires=-1", ";expires=4294967296"} {
		if _, _, err := sip.ParseHeaderValue([]byte("Contact"), []byte("<sip:a@example.net>"+invalid)); err == nil {
			t.Errorf("invalid Contact numeric syntax accepted: %s", invalid)
		}
	}
	wildcard := routingHeader(t, "m", "*")
	address := routingAddress(t, wildcard)
	if !address.Wildcard() || address.URI() != nil {
		t.Fatal("wildcard Contact has an ordinary URI or no wildcard flag")
	}
	requireRoutingWire(t, wildcard, "Contact: *")

	mixed, err := sip.Parse([]byte(frameTestStart + "Contact: *\r\nm: <sip:a@example.net>\r\n\r\n"))
	if err != nil || mixed.HeaderCount() != 2 {
		t.Fatalf("separately supplied Contacts lost structural values: %v", err)
	}
	if _, err := mixed.RequiredCapacity(); err == nil {
		t.Error("capacity accepted a Contact wildcard and ordinary Contact")
	}
	if _, err := mixed.WriteToBuffer(make([]byte, 4096)); err == nil {
		t.Error("wire accepted a Contact wildcard and ordinary Contact")
	}
}

func TestRoutingViaTypedParametersAndResponsePort(t *testing.T) {
	h := routingHeader(t, "v", "sIp/2.0/X-Sample [2001:db8::1]:65535;"+
		"BRANCH=z9hG4bK-Ab;maddr=[ff02::1];ttl=255;received=2001:db8::2;x-ext=Yes")
	via := routingVia(t, h)
	port, hasPort := via.SentByPort()
	branch, hasBranch := via.Branch()
	ttl, hasTTL := via.TTL()
	if string(via.Transport()) != "X-Sample" || string(via.SentByHost()) != "2001:db8::1" ||
		port != 65535 || !hasPort || string(branch) != "z9hG4bK-Ab" || !hasBranch || ttl != 255 || !hasTTL ||
		string(via.Received()) != "2001:db8::2" || len(via.MAddr()) == 0 {
		t.Fatalf("Via typed projection: %q, %q, %d/%t, %q/%t, %d/%t, maddr %q, received %q",
			via.Transport(), via.SentByHost(), port, hasPort, branch, hasBranch, ttl, hasTTL, via.MAddr(), via.Received())
	}
	params := via.Parameters()
	if len(params) == 0 {
		t.Fatal("Via extension parameters missing")
	}
	if ext := params[len(params)-1]; string(ext.Name) != "x-ext" || !ext.HasValue || string(ext.Value) != "Yes" {
		t.Fatalf("Via extension value = %+v", ext)
	}
	var dst [512]byte
	n, err := h.WriteToBuffer(dst[:])
	if err != nil {
		t.Fatal(err)
	}
	wire := string(dst[:n])
	if !strings.HasPrefix(wire, "Via: SIP/2.0/X-SAMPLE [2001:db8::1]:65535;") ||
		!strings.Contains(wire, ";maddr=[ff02::1];") || !strings.Contains(wire, ";received=2001:db8::2;") ||
		!strings.HasSuffix(wire, ";x-ext=Yes") {
		t.Fatalf("Via output has incorrect protocol spelling or address form: %q", wire)
	}
	if n, err := h.WriteToBuffer(dst[:1:1]); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("Via short write = %d, %v", n, err)
	}

	for _, tt := range []struct {
		input, output string
		state         sip.ViaRPortState
		port          uint16
	}{
		{"", "", sip.ViaRPortAbsent, 0},
		{";rport", ";rport", sip.ViaRPortBare, 0},
		{";rport=65535", ";rport=65535", sip.ViaRPortNumbered, 65535},
	} {
		const value = "SIP/2.0/UDP proxy.example.net"
		h := routingHeader(t, "Via", value+tt.input)
		v := routingVia(t, h)
		state, got := v.RPort()
		_, hasPort := v.SentByPort()
		if state != tt.state || got != tt.port || hasPort {
			t.Errorf("Via %q response port = %v, %d; sent-by port present %t", tt.input, state, got, hasPort)
		}
		requireRoutingWire(t, h, "Via: "+value+tt.output)
	}
}

func TestRoutingViaInvalidProtocolAndParameters(t *testing.T) {
	for _, value := range []string{
		"OTHER/2.0/UDP proxy.example.net", "SIP/3.0/UDP proxy.example.net", "SIP/2.0/UDP",
		"SIP/2.0/UDP proxy.example.net:65536", "SIP/2.0/UDP 2001:db8::1",
		"SIP/2.0/UDP proxy.example.net;ttl=256", "SIP/2.0/UDP proxy.example.net;rport=65536",
		"SIP/2.0/UDP proxy.example.net;rport=0", "SIP/2.0/UDP proxy.example.net;rport=",
	} {
		if _, _, err := sip.ParseHeaderValue([]byte("Via"), []byte(value)); err == nil {
			t.Errorf("Via accepted %q", value)
		}
	}
}

func TestRoutingCallIDAndCSeqRoundTrip(t *testing.T) {
	for _, id := range []string{"AbC", "AbC@ExAmPlE"} {
		h := routingHeader(t, "i", id)
		got, ok := h.CallID()
		if !ok || string(got) != id || cap(got) != len(got) || h.Type() != sip.HeaderCallID ||
			string(h.Name()) != "Call-ID" || string(h.WireName()) != "i" {
			t.Fatalf("Call-ID primary/wire name or token wrong: %q %q %q", h.Name(), h.WireName(), got)
		}
		requireRoutingWire(t, h, "Call-ID: "+id)
	}
	for _, invalid := range []string{"", "@missing", "missing@", "a@b@c", "one two"} {
		if _, _, err := sip.ParseHeaderValue([]byte("Call-ID"), []byte(invalid)); err == nil {
			t.Errorf("accepted Call-ID %q", invalid)
		}
	}
	for _, tt := range []struct {
		input, method, encoded string
		sequence               uint32
		kind                   sip.MethodKind
	}{
		{"000 OPTIONS", "OPTIONS", "0 OPTIONS", 0, sip.MethodOptions},
		{"2147483647 Team.Sync", "Team.Sync", "2147483647 Team.Sync", 2147483647, sip.MethodExtension},
		{"001\r\n\tOPTIONS", "OPTIONS", "1 OPTIONS", 1, sip.MethodOptions},
	} {
		h := routingHeader(t, "cSeQ", tt.input)
		number, method, ok := h.CSeq()
		if !ok || number != tt.sequence || method.Kind() != tt.kind || string(method.Token()) != tt.method ||
			cap(method.Token()) != len(method.Token()) || string(h.Name()) != "CSeq" || string(h.WireName()) != "cSeQ" {
			t.Fatalf("CSeq for %q = %d %q %t", tt.input, number, method.Token(), ok)
		}
		requireRoutingWire(t, h, "CSeq: "+tt.encoded)
	}
	for _, invalid := range []string{"-1 OPTIONS", "2147483648 OPTIONS", "1", "1 OPTIONS extra"} {
		if _, _, err := sip.ParseHeaderValue([]byte("CSeq"), []byte(invalid)); err == nil {
			t.Errorf("accepted CSeq %q", invalid)
		}
	}
	const row = "AbC@ExAmPlE\r\n"
	input := []byte(row + "X-Next: untouched\r\n")
	h, count, err := sip.ParseHeaderValue([]byte("i"), input)
	if err != nil || count != len(row) || string(h.Value()) != "AbC@ExAmPlE" || string(input[count:]) != "X-Next: untouched\r\n" {
		t.Fatalf("standalone counted routing row = %q, %d, %v", h.Value(), count, err)
	}
	m, err := sip.Parse([]byte(frameTestStart + "X-Before: present\r\ni: AbC@ExAmPlE\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	index, found, ok := m.FindHeaderByName([]byte("CALL-ID"), nil, 1)
	if !ok || index != 1 || string(found.WireName()) != "i" || string(found.Value()) != "AbC@ExAmPlE" {
		t.Fatalf("primary lookup of compact Call-ID = %d, %q: %q, present %t", index, found.WireName(), found.Value(), ok)
	}
}

func TestRoutingContactDeepCloneAndSnapshots(t *testing.T) {
	const value = "\"A User\" <sip:a@example.net>;q=0.125;expires=60;x-ext=Yes"
	name := []byte("m")
	input := []byte(value)
	h, consumed, err := sip.ParseHeaderValue(name, input)
	if err != nil || consumed != len(input) {
		t.Fatalf("Contact parse = %d, %v", consumed, err)
	}
	cloned := h.Clone()
	// The original row is no longer used after its backing input is released.
	clear(name)
	clear(input)

	a := routingAddress(t, cloned)
	q, hasQ := a.Preference()
	expires, hasExpires := a.Expires()
	params := a.Parameters()
	u := routingSIPURI(t, a)
	if string(cloned.WireName()) != "m" || string(cloned.Value()) != value ||
		string(a.DisplayName()) != "A User" || !hasQ || q != 125 || !hasExpires || expires != 60 ||
		len(params) != 3 || string(params[2].Name) != "x-ext" || string(params[2].Value) != "Yes" ||
		string(u.Components().User) != "a" {
		t.Fatal("cloned Contact lost nested field data")
	}
	clear(params[2].Name)
	clear(params[2].Value)
	if err := u.SetScheme(sip.SchemeSIPS); err != nil {
		t.Fatal(err)
	}
	if a.URI().Scheme() != "sip" || string(a.Parameters()[2].Value) != "Yes" {
		t.Fatal("editing address snapshots modified the cloned typed header")
	}
	requireRoutingWire(t, cloned, "Contact: "+value)
}

func TestRoutingHeaderScratchReuseDetachesClonesAndIsolatesSiblings(t *testing.T) {
	const fromRow = "From: \"First\" <sip:a@example.net>;tag=Old"
	const contactRow = "Contact: <sip:b@example.net>;q=0.125;expires=60"
	const viaRow = "Via: SIP/2.0/UDP old.example.net:5070;branch=z9hG4bK-Old;ttl=255;rport=5071"
	const cseqRow = "CSeq: 99 Legacy.Sync"
	const rows = fromRow + "\r\n" + contactRow + "\r\n" + viaRow + "\r\n" + cseqRow + "\r\n"
	firstSource := []byte(frameTestStart + rows + "\r\n")
	var diagnostics []*sip.ParseError
	p := sip.NewParser(sip.ParserOptions{Diagnostic: func(got *sip.ParseError) {
		diagnostics = append(diagnostics, got)
	}})
	var shared, separate sip.Scratch
	first, err := p.Parse(firstSource, &shared)
	if err != nil {
		t.Fatal(err)
	}
	oldVia, ok := first.HeaderAt(2)
	if !ok {
		t.Fatal("first parse lost its Via")
	}
	retainedHeader := oldVia.Clone()
	retainedMessage, err := first.Clone()
	if err != nil {
		t.Fatal(err)
	}
	const siblingRows = "Contact: <sip:sibling@example.net>;expires=9\r\nVia: SIP/2.0/TLS sibling.example.net;rport\r\n"
	sibling, err := p.Parse([]byte(frameTestStart+siblingRows+"\r\n"), &separate)
	if err != nil {
		t.Fatal(err)
	}
	const secondRows = "CSeq: 1 ACK\r\nVia: SIP/2.0/TCP new.example.net\r\n" +
		"Contact: <sip:discard@example.net>;q=0.005, <sip:b@>\r\nTo: <sip:next@example.net>\r\n"
	second, err := p.Parse([]byte(frameTestStart+secondRows+"\r\n"), &shared)
	if err != nil || second.HeaderCount() != 3 || len(diagnostics) != 1 {
		t.Fatalf("reused scratch gave message %v, error %v and diagnostics %v", second, err, diagnostics)
	}
	clear(firstSource)
	if issue := diagnostics[0]; issue.Section != sip.ParseHeader || issue.Line != 4 {
		t.Fatalf("malformed grouped row diagnostic = %+v", issue)
	}
	sequence, ok := second.HeaderAt(0)
	if !ok || sequence.Type() != sip.HeaderCSeq {
		t.Fatalf("first row retained old type: %q", sequence.Name())
	}
	number, method, ok := sequence.CSeq()
	if !ok || number != 1 || method.Kind() != sip.MethodAck {
		t.Fatalf("reused CSeq metadata = %d, %q, present %t", number, method.Token(), ok)
	}
	h, _ := second.HeaderAt(1)
	via := routingVia(t, h)
	_, hasPort := via.SentByPort()
	_, hasTTL := via.TTL()
	_, hasBranch := via.Branch()
	rport, port := via.RPort()
	if string(via.SentByHost()) != "new.example.net" || hasPort || hasTTL || hasBranch || rport != sip.ViaRPortAbsent || port != 0 {
		t.Fatal("reused Via contains stale sent-by or response metadata")
	}
	h, _ = second.HeaderAt(2)
	to := routingAddress(t, h)
	_, hasTag := to.Tag()
	if h.Type() != sip.HeaderTo || string(routingSIPURI(t, to).Components().User) != "next" ||
		hasTag || len(to.DisplayName()) != 0 || len(to.Parameters()) != 0 {
		t.Fatal("reused address contains stale display, tag or parameters")
	}

	const thirdRows = "m: <sip:fresh@example.net>\r\nVia: SIP/2.0/UDP fresh.example.net;rport\r\n"
	third, err := p.Parse([]byte(frameTestStart+thirdRows+"\r\n"), &shared)
	if err != nil || third.HeaderCount() != 2 || len(diagnostics) != 1 {
		t.Fatalf("parse after rolled-back group = %v, %v; diagnostics %v", third, err, diagnostics)
	}
	h, _ = third.HeaderAt(0)
	contact := routingAddress(t, h)
	_, hasQ := contact.Preference()
	_, hasExpires := contact.Expires()
	if h.Type() != sip.HeaderContact || string(routingSIPURI(t, contact).Components().User) != "fresh" ||
		hasQ || hasExpires || len(contact.Parameters()) != 0 {
		t.Fatal("rolled-back Contact metadata leaked to the new Contact")
	}
	requireMessageWire(t, third, frameTestStart+"Contact: <sip:fresh@example.net>\r\nVia: SIP/2.0/UDP fresh.example.net;rport\r\nContent-Length: 0\r\n\r\n")
	requireRoutingWire(t, retainedHeader, viaRow)
	requireMessageWire(t, retainedMessage, frameTestStart+rows+"Content-Length: 0\r\n\r\n")
	requireMessageWire(t, sibling, frameTestStart+siblingRows+"Content-Length: 0\r\n\r\n")
}

func TestRoutingContactWireURIContext(t *testing.T) {
	const value = "<sip:a@example.net?subject=Hi>;expires=60"
	h := routingHeader(t, "Contact", value)
	requireRoutingWire(t, h, "Contact: "+value)

	for _, tt := range []struct{ start, contact string }{
		{"REGISTER sip:example.net SIP/2.0\r\n", value},
		{"SIP/2.0 302 Moved\r\n", value},
		{frameTestStart, "<sip:a@example.net>;expires=60"},
	} {
		msg, err := sip.Parse([]byte(tt.start + "Contact: " + value + "\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		requireMessageWire(t, msg, tt.start+"Contact: "+tt.contact+"\r\nContent-Length: 0\r\n\r\n")
	}
}

func TestRoutingGenericHeadersCannotBypassWireValidation(t *testing.T) {
	for _, tt := range []struct{ name, value string }{
		{"Route", "sip:proxy.example.net;lr"},
		{"Contact", "<sip:a@example.net>;q=0.1;Q=0.2"},
		{"f", "<sip:a@example.net>;tag=One, <sip:b@example.net>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, err := sip.NewGenericHeader([]byte(tt.name), []byte(tt.value))
			if err != nil || h.Type() != sip.HeaderGeneric || string(h.Name()) != tt.name || string(h.Value()) != tt.value {
				t.Fatalf("generic construction = %v %q: %q, %v", h.Type(), h.Name(), h.Value(), err)
			}
			dst := make([]byte, 4096)
			if n, err := h.WriteToBuffer(dst); n != 0 || err == nil {
				t.Fatalf("standalone wire validation accepted malformed routing field: %d, %v", n, err)
			}
			m, err := sip.Parse([]byte(frameTestStart + "\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.AppendHeader(h); err != nil {
				t.Fatal(err)
			}
			stored, ok := m.HeaderAt(0)
			if !ok || stored.Type() != sip.HeaderGeneric || string(stored.Name()) != tt.name {
				t.Fatal("appending changed the generic representation")
			}
			if n, err := m.RequiredCapacity(); n != 0 || err == nil {
				t.Fatalf("size check accepted malformed routing field: %d, %v", n, err)
			}
			if n, err := m.WriteToBuffer(dst); n != 0 || err == nil {
				t.Fatalf("message wire validation accepted malformed routing field: %d, %v", n, err)
			}
		})
	}
}

func TestRoutingGenericContactUsesDialogWireContext(t *testing.T) {
	const value = "<sip:a@example.net?subject=Hi>;expires=60"
	h, err := sip.NewGenericHeader([]byte("m"), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	requireRoutingWire(t, h, "Contact: "+value)
	m, err := sip.Parse([]byte(frameTestStart + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AppendHeader(h); err != nil {
		t.Fatal(err)
	}
	requireMessageWire(t, m, frameTestStart+"Contact: <sip:a@example.net>;expires=60\r\nContent-Length: 0\r\n\r\n")
	stored, ok := m.HeaderAt(0)
	if !ok || stored.Type() != sip.HeaderGeneric || string(stored.Name()) != "m" || string(stored.Value()) != value {
		t.Fatal("wire normalization mutated the caller's stored generic Contact")
	}
}

func FuzzRoutingHeaderValue(f *testing.F) {
	f.Add(uint8(0), []byte("<sip:a@example.net>;tag=AbC"))
	f.Add(uint8(2), []byte("\"Last, First\" <sip:a@example.net>;q=0.005;expires=0"))
	f.Add(uint8(3), []byte("<sip:proxy.example.net;lr>"))
	f.Add(uint8(5), []byte("SIP/2.0/UDP [2001:db8::1]:65535;rport;received=2001:db8::2"))
	f.Add(uint8(6), []byte("Case@Id\r\nX-Next: untouched"))
	f.Add(uint8(7), []byte("2147483647 Team.Sync"))
	f.Fuzz(func(t *testing.T, index uint8, value []byte) {
		const maximum = 2048
		if len(value) > maximum {
			t.Skip()
		}
		names := [...]string{"From", "To", "Contact", "Route", "Record-Route", "Via", "Call-ID", "CSeq"}
		name := []byte(names[int(index)%len(names)])
		const guard = 0xb7
		src := bytes.Repeat([]byte{guard}, len(value)+2)
		copy(src[1:], value)
		end := len(src) - 1
		h, consumed, err := sip.ParseHeaderValue(name, src[1:end:end])
		if src[0] != guard || src[end] != guard || !bytes.Equal(src[1:end], value) {
			t.Fatal("typed parse modified input or guards")
		}
		if err != nil {
			return
		}
		if consumed <= 0 || consumed > len(value) || cap(h.Value()) != len(h.Value()) {
			t.Fatalf("bad typed parse extent %d for %d bytes", consumed, len(value))
		}
		const output = 4 * maximum
		dst := bytes.Repeat([]byte{guard}, output+2)
		n, err := h.WriteToBuffer(dst[1 : output+1 : output+1])
		if dst[0] != guard || dst[output+1] != guard || !bytes.Equal(src[1:end], value) {
			t.Fatal("typed serialization modified source or output guards")
		}
		if err != nil {
			if n != 0 || errors.Is(err, io.ErrShortBuffer) {
				t.Fatalf("typed write = %d, %v in %d bytes of output space", n, err, output)
			}
			return
		}
		rowName, rowValue, found := bytes.Cut(dst[1:n+1], []byte(": "))
		if !found || !bytes.Equal(rowName, h.Name()) || bytes.ContainsAny(rowValue, "\r\n") {
			t.Fatalf("invalid single routing output %q", dst[1:n+1])
		}
		got, size, err := sip.ParseHeaderValue(rowName, rowValue)
		if err != nil || size != len(rowValue) || got.Type() != h.Type() {
			t.Fatalf("typed round trip of %q returned %d and %v", dst[1:n+1], size, err)
		}
	})
}
