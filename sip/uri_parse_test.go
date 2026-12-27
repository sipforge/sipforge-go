package sip

import (
	"bytes"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
)

func TestParseSIPURIExactCountedInput(t *testing.T) {
	const input = "sip:a@example.net"
	for _, tc := range []struct {
		name, prefix, suffix string
		limitCapacity        bool
	}{
		{"exact allocation", "", "", true},
		{"nonzero guard", "^", "\xFF", false},
		{"excluded terminator and adjacent data", "^", "\x00unrelated", true},
		{"adjacent valid suffix", "^", ";transport=tcp?subject=tail", false},
		{"adjacent SIP frame", "^", "SIP/2.0 200 OK\r\n\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantBacking := tc.prefix + input + tc.suffix
			backing := make([]byte, len(wantBacking))
			copy(backing, wantBacking)
			end := len(tc.prefix) + len(input)
			src := backing[len(tc.prefix):end]
			if tc.limitCapacity {
				src = backing[len(tc.prefix):end:end]
			}
			uri := requirePrivateSIPURI(t, src, false)
			requireURIComponent(t, uri.user, "a", "a")
			requireAbsentURIComponent(t, uri.password)
			if uri.secure || string(uri.host.text) != "example.net" || uri.host.ip.IsValid() ||
				uri.port != 0 || uri.portPresent || uri.ttlPresent || len(uri.parameters) != 0 || len(uri.headers) != 0 {
				t.Fatalf("unexpected URI components: %+v", uri)
			}
			requireBorrowedURIBytes(t, src, uri.user.raw, "a", len("sip:"))
			requireBorrowedURIBytes(t, src, uri.user.value, "a", len("sip:"))
			requireBorrowedURIBytes(t, src, uri.host.text, "example.net", len("sip:a@"))
			if string(backing) != wantBacking {
				t.Fatalf("input and adjacent bytes changed to %q", backing)
			}
		})
	}
}

func TestParseSIPURISchemeUserInfoAndHost(t *testing.T) {
	for _, tc := range []struct {
		name, input, user, password, host string
		ip                                netip.Addr
		secure, hasPassword, hasPort      bool
		port                              uint16
	}{
		{
			name: "case-insensitive SIPS", input: "SiPs:Alice:secret@Example.NET:5061",
			user: "Alice", password: "secret", host: "Example.NET", secure: true, hasPassword: true, hasPort: true, port: 5061,
		},
		{
			name: "SIP hostname with root dot", input: "SIP:123.Example.NET.",
			host: "123.Example.NET.",
		},
		{
			name: "IPv4 address", input: "sip:192.0.2.7",
			host: "192.0.2.7", ip: netip.AddrFrom4([4]byte{192, 0, 2, 7}),
		},
		{
			name: "IPv6 spelling and bits", input: "sip:[2001:DB8::1]:5070",
			host: "2001:DB8::1", ip: netip.MustParseAddr("2001:db8::1"), hasPort: true, port: 5070,
		},
		{
			name: "IPv6 with embedded IPv4", input: "sip:[::ffff:192.0.2.7]",
			host: "::ffff:192.0.2.7", ip: netip.MustParseAddr("::ffff:c000:207"),
		},
		{
			name: "explicit empty password", input: "sip:a:@example.net",
			user: "a", host: "example.net", hasPassword: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.input)
			uri := requirePrivateSIPURI(t, src[:len(src):len(src)], false)
			if tc.user == "" {
				requireAbsentURIComponent(t, uri.user)
			} else {
				requireURIComponent(t, uri.user, tc.user, tc.user)
			}
			if tc.hasPassword {
				requireURIComponent(t, uri.password, tc.password, tc.password)
			} else {
				requireAbsentURIComponent(t, uri.password)
			}
			if uri.secure != tc.secure || uri.portPresent != tc.hasPort || uri.port != tc.port || uri.host.ip != tc.ip {
				t.Fatalf("scheme, port or host bits differ: secure %t, port %d (present %t), IP %v, want %t, %d (present %t), %v",
					uri.secure, uri.port, uri.portPresent, uri.host.ip, tc.secure, tc.port, tc.hasPort, tc.ip)
			}
			requireBorrowedURIBytes(t, src, uri.host.text, tc.host, bytes.Index(src, []byte(tc.host)))
			if string(src) != tc.input {
				t.Fatalf("parsing changed input to %q", src)
			}
		})
	}
}

func TestParseSIPURIUserPunctuationPrecedesSuffix(t *testing.T) {
	const input = "sip:a;b?c/d@host.example;transport=tcp?subject=x"
	src := []byte(input)
	uri := requirePrivateSIPURI(t, src, false)
	requireURIComponent(t, uri.user, "a;b?c/d", "a;b?c/d")
	requireBorrowedURIBytes(t, src, uri.user.raw, "a;b?c/d", len("sip:"))
	requireBorrowedURIBytes(t, src, uri.host.text, "host.example", len("sip:a;b?c/d@"))
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"transport", "transport", "tcp", "tcp", true},
	})
	requireURIPairs(t, uri.headers, []expectedURIPair{
		{"subject", "subject", "x", "x", true},
	})
	if string(src) != input {
		t.Fatalf("parsing changed input to %q", src)
	}
}

func TestParseSIPURIEscapedComponents(t *testing.T) {
	const input = "sip:al%40ice+tag:p%3Ass@example.net;x=%3b?sub%6Aect=a%26b%3Dc%00&empty="
	src := []byte(input)
	uri := requirePrivateSIPURI(t, src[:len(src):len(src)], false)
	requireURIComponent(t, uri.user, "al%40ice+tag", "al@ice+tag")
	requireURIComponent(t, uri.password, "p%3Ass", "p:ss")
	requireBorrowedURIBytes(t, src, uri.user.raw, "al%40ice+tag", len("sip:"))
	requireBorrowedURIBytes(t, src, uri.password.raw, "p%3Ass", len("sip:al%40ice+tag:"))
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"x", "x", "%3b", ";", true},
	})
	requireURIPairs(t, uri.headers, []expectedURIPair{
		{"sub%6Aect", "subject", "a%26b%3Dc%00", "a&b=c\x00", true},
		{"empty", "empty", "", "", true},
	})
	if string(src) != input {
		t.Fatalf("decoding mutated source to %q", src)
	}
	once := requirePrivateSIPURI(t, []byte("sip:a%2540@example.net"), false)
	requireURIComponent(t, once.user, "a%2540", "a%40")
}

func TestParseSIPURIOrderedParametersAndHeaders(t *testing.T) {
	uri := requirePrivateSIPURI(t, []byte("sip:555@example.net;transport=udp;user=phone;method=OPTIONS;maddr=224.0.1.75;ttl=255;lr;x=blue?subject=demo"), false)
	if string(uri.host.text) != "example.net" || uri.ttl != 255 || !uri.ttlPresent {
		t.Fatalf("host or typed TTL = (%q, %d, %t), want example.net and a present 255", uri.host.text, uri.ttl, uri.ttlPresent)
	}
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"transport", "transport", "udp", "udp", true},
		{"user", "user", "phone", "phone", true},
		{"method", "method", "OPTIONS", "OPTIONS", true},
		{"maddr", "maddr", "224.0.1.75", "224.0.1.75", true},
		{"ttl", "ttl", "255", "255", true},
		{"lr", "lr", "", "", false},
		{"x", "x", "blue", "blue", true},
	})
	requireURIPairs(t, uri.headers, []expectedURIPair{
		{"subject", "subject", "demo", "demo", true},
	})

	decoded := requirePrivateSIPURI(t, []byte("sip:a@example.net;%74RANSPORT=TCP;x;y=b?subject=&priority=urgent"), false)
	requireURIPairs(t, decoded.parameters, []expectedURIPair{
		{"%74RANSPORT", "tRANSPORT", "TCP", "TCP", true},
		{"x", "x", "", "", false},
		{"y", "y", "b", "b", true},
	})
	requireURIPairs(t, decoded.headers, []expectedURIPair{
		{"subject", "subject", "", "", true},
		{"priority", "priority", "urgent", "urgent", true},
	})
}

func TestParseSIPURINumericPresence(t *testing.T) {
	for _, tc := range []struct {
		input                   string
		port                    uint16
		ttl                     uint8
		portPresent, ttlPresent bool
	}{
		{"sip:a@example.net", 0, 0, false, false},
		{"sip:a@example.net:0", 0, 0, true, false},
		{"sip:example.net:65535;ttl=255", 65535, 255, true, true},
		{"sip:example.net:1;ttl=0", 1, 0, true, true},
		{"sip:example.net;%74TL=0", 0, 0, false, true},
		{"sip:example.net:005061;TTL=002", 5061, 2, true, true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			uri := requirePrivateSIPURI(t, []byte(tc.input), false)
			if uri.port != tc.port || uri.ttl != tc.ttl || uri.portPresent != tc.portPresent || uri.ttlPresent != tc.ttlPresent {
				t.Fatalf("got port (%d, %t), TTL (%d, %t), want port (%d, %t), TTL (%d, %t)",
					uri.port, uri.portPresent, uri.ttl, uri.ttlPresent, tc.port, tc.portPresent, tc.ttl, tc.ttlPresent)
			}
		})
	}
}

func TestParseSIPURIFromToProfile(t *testing.T) {
	for _, input := range []string{"sip:a@example.net", "sip:a;b?c/d@example.net:5070"} {
		t.Run(input, func(t *testing.T) {
			uri := requirePrivateSIPURI(t, []byte(input), true)
			if len(uri.parameters) != 0 || len(uri.headers) != 0 {
				t.Fatal("bare address gained a suffix")
			}
		})
	}
	for _, input := range []string{"sip:a@example.net;transport=tcp", "sip:a@example.net?subject=Hi"} {
		t.Run(input, func(t *testing.T) {
			src := []byte(input)
			if got, err := parseSIPURI(src, true); got != nil || err == nil || string(src) != input {
				t.Fatalf("From/To parse = (%+v, %v), input = %q", got, err, src)
			}
			requirePrivateSIPURI(t, src, false)
		})
	}
}

func TestParseSIPURIFailurePreservesInputAndPriorValue(t *testing.T) {
	const good = "sip:before@example.net:5070;ttl=4?subject=keep"
	for _, bad := range []string{
		"",
		"tel:+12025550123",
		"sip:a@",
		"sip:@example.net",
		"sip:example.net:",
		"sip:example.net:65536",
		"sip:example.net:+1",
		"sip:example.net:1a",
		"sip:example.net;ttl=256",
		"sip:example.net;ttl=-1",
		"sip:example.net;ttl=0x1",
		"sip:example.net;ttl=",
		"sip:example.net;ttl",
		"sip:2001:db8::1",
		"sip:[2001:db8::1",
		"sip:[2001:db8::1]]",
		"sip:[192.0.2.7]",
		"sip:[fe80::1%1]",
		"sip:192.0.2.256",
		"sip:192.000.2.7",
		"sip:[::ffff:192.000.2.7]",
		"sip:label..example.net",
		"sip:bad_host.example",
		"sip:a@example.net unexpected",
		"sip:a@example.net\x00",
		"sip:a%QZ@example.net",
		"sip:a%4@example.net",
		"sip:a:p%ZZ@example.net",
		"sip:a:p:ss@example.net",
		"sip:a@example.net;x=%GG",
		"sip:a@example.net?subject=%",
		"sip:a@example.net?subject",
		"sip:a@example.net?=x",
		"sip:a@example.net?subject=x&",
	} {
		t.Run(fmt.Sprintf("%q", bad), func(t *testing.T) {
			const guard = "\x00unrelated"
			wantBacking := good + bad + guard
			backing := []byte(wantBacking)
			before := requirePrivateSIPURI(t, backing[:len(good)], false)
			end := len(good) + len(bad)
			for _, src := range [][]byte{backing[len(good):end], backing[len(good):end:end]} {
				got, err := parseSIPURI(src, false)
				if got != nil || err == nil {
					t.Errorf("malformed parse = (%+v, %v), want no partial URI and an error", got, err)
				}
				if string(backing) != wantBacking {
					t.Fatalf("parse failure changed input or its neighbors to %q", backing)
				}
			}
			requireURIComponent(t, before.user, "before", "before")
			if string(before.host.text) != "example.net" || !before.portPresent || before.port != 5070 || !before.ttlPresent || before.ttl != 4 {
				t.Fatal("failure changed the previous successful parse")
			}
			requireURIPairs(t, before.headers, []expectedURIPair{{"subject", "subject", "keep", "keep", true}})
		})
	}
}

func TestParseSIPURIIndependentConcurrentParses(t *testing.T) {
	type fixture struct {
		src        []byte
		user, host string
		port       uint16
		secure     bool
	}
	shared := fixture{[]byte("sip:a%40b@example.net:5070;ttl=4?subject=Hi"), "a@b", "example.net", 5070, false}
	distinct := []fixture{
		{[]byte("sips:alice@First.example:5061"), "alice", "First.example", 5061, true},
		{[]byte("SIP:b+tag@[2001:DB8::2]:0;x?subject="), "b+tag", "2001:DB8::2", 0, false},
	}
	all := append(slices.Clone(distinct), shared)
	before := make([]string, len(all))
	for i, fixture := range all {
		before[i] = string(fixture.src)
	}
	check := func(f fixture) (*sipURI, error) {
		uri, err := parseSIPURI(f.src[:len(f.src):len(f.src)], false)
		if err != nil {
			return nil, err
		}
		if uri == nil || string(uri.user.value) != f.user || string(uri.host.text) != f.host ||
			!uri.portPresent || uri.port != f.port || uri.secure != f.secure {
			return nil, fmt.Errorf("unexpected URI components for %q: %+v", f.src, uri)
		}
		return uri, nil
	}

	ready := make(chan struct{}, len(distinct))
	begin := make(chan struct{})
	failures := make(chan error, len(distinct))
	var workers sync.WaitGroup
	for _, own := range distinct {
		workers.Go(func() {
			ready <- struct{}{}
			<-begin
			first, err := check(own)
			if err != nil {
				failures <- err
				return
			}
			for range 64 {
				if _, err := check(shared); err != nil {
					failures <- err
					return
				}
				next, err := check(own)
				if err != nil {
					failures <- err
					return
				}
				if first == next || !samePrivateSIPURI(first, next) {
					failures <- fmt.Errorf("parse reused or changed a prior result for %q", own.src)
					return
				}
			}
		})
	}
	for range distinct {
		<-ready
	}
	close(begin)
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	for i, fixture := range all {
		if string(fixture.src) != before[i] {
			t.Errorf("concurrent parses changed input to %q", fixture.src)
		}
	}
}

func FuzzParseSIPURICountedInput(f *testing.F) {
	f.Add([]byte("sip:a@example.net"), false)
	f.Add([]byte("SiPs:Alice:p%3Ass@[2001:DB8::1]:5061;x?subject="), false)
	f.Add([]byte("sip:a;b?c/d@host.example;transport=tcp?subject=x"), false)
	f.Add([]byte("sip:a@example.net;%74TL=0?subject=x%00"), false)
	f.Add([]byte("sip:a@example.net?subject=%"), false)
	f.Add([]byte("sip:a@example.net;transport=tcp"), true)
	f.Add([]byte("sip:example.net:65536"), false)
	f.Add([]byte{}, false)
	f.Fuzz(func(t *testing.T, data []byte, fromTo bool) {
		if len(data) > 1024 {
			return
		}
		const neighbor = ";transport=tcp?subject=second"
		exact := make([]byte, len(data))
		copy(exact, data)
		adjacent := append(bytes.Clone(data), neighbor...)
		exactURI, exactErr := parseSIPURI(exact, fromTo)
		adjacentURI, adjacentErr := parseSIPURI(adjacent[:len(data)], fromTo)
		if (exactErr == nil) != (adjacentErr == nil) {
			t.Fatalf("counted parses differ: exact error %v, adjacent error %v", exactErr, adjacentErr)
		}
		if !bytes.Equal(exact, data) || !bytes.Equal(adjacent[:len(data)], data) || string(adjacent[len(data):]) != neighbor {
			t.Fatal("parsing changed the supplied input or adjacent bytes")
		}
		if exactErr != nil {
			if exactURI != nil || adjacentURI != nil {
				t.Fatal("parse failure exposed a partial URI")
			}
			return
		}
		if exactURI == nil || adjacentURI == nil || !samePrivateSIPURI(exactURI, adjacentURI) {
			t.Fatal("successful counted parses yielded different URI components")
		}
		if len(exactURI.host.text) == 0 || cap(exactURI.host.text) != len(exactURI.host.text) {
			t.Fatalf("host length = %d, capacity = %d", len(exactURI.host.text), cap(exactURI.host.text))
		}
		if fromTo && (len(exactURI.parameters) != 0 || len(exactURI.headers) != 0) {
			t.Fatal("bare From/To parse retained a suffix")
		}
	})
}

type expectedURIPair struct {
	rawName, name, rawValue, value string
	hasValue                       bool
}

func requireURIPairs(t *testing.T, got []uriPair, want []expectedURIPair) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("pair count = %d, want %d", len(got), len(want))
	}
	for i, pair := range got {
		expected := want[i]
		if pair.hasValue != expected.hasValue {
			t.Fatalf("pair %d hasValue = %t, want %t", i, pair.hasValue, expected.hasValue)
		}
		requireURIComponent(t, pair.name, expected.rawName, expected.name)
		if expected.hasValue {
			requireURIComponent(t, pair.value, expected.rawValue, expected.value)
		} else {
			requireAbsentURIComponent(t, pair.value)
		}
	}
}

func requirePrivateSIPURI(t *testing.T, src []byte, fromTo bool) *sipURI {
	t.Helper()
	uri, err := parseSIPURI(src, fromTo)
	if err != nil || uri == nil {
		t.Fatalf("parse of %q = (%+v, %v)", src, uri, err)
	}
	return uri
}

func requireURIComponent(t *testing.T, got uriComponent, expectedRaw, expectedValue string) {
	t.Helper()
	if got.raw == nil || string(got.raw) != expectedRaw || string(got.value) != expectedValue ||
		cap(got.raw) != len(got.raw) || cap(got.value) != len(got.value) {
		t.Fatalf("component raw = %q (cap %d), value = %q (cap %d), want %q and %q with counted capacity",
			got.raw, cap(got.raw), got.value, cap(got.value), expectedRaw, expectedValue)
	}
}

func requireAbsentURIComponent(t *testing.T, got uriComponent) {
	t.Helper()
	if got.raw != nil || len(got.value) != 0 {
		t.Fatalf("absent component exposed raw %v and value %q", got.raw, got.value)
	}
}

func requireBorrowedURIBytes(t *testing.T, src, got []byte, want string, offset int) {
	t.Helper()
	if offset < 0 || len(got) == 0 || string(got) != want || cap(got) != len(got) || &got[0] != &src[offset] {
		t.Fatalf("counted borrow at %d = %q (cap %d), want %q from input", offset, got, cap(got), want)
	}
}

func samePrivateSIPURI(a, b *sipURI) bool {
	sameComponent := func(a, b uriComponent) bool {
		return (a.raw == nil) == (b.raw == nil) && bytes.Equal(a.raw, b.raw) && bytes.Equal(a.value, b.value)
	}
	samePair := func(a, b uriPair) bool {
		return a.hasValue == b.hasValue && sameComponent(a.name, b.name) && sameComponent(a.value, b.value)
	}
	return a.secure == b.secure && a.host.ip == b.host.ip && bytes.Equal(a.host.text, b.host.text) &&
		a.port == b.port && a.portPresent == b.portPresent && a.ttl == b.ttl && a.ttlPresent == b.ttlPresent &&
		sameComponent(a.user, b.user) && sameComponent(a.password, b.password) &&
		slices.EqualFunc(a.parameters, b.parameters, samePair) && slices.EqualFunc(a.headers, b.headers, samePair)
}
