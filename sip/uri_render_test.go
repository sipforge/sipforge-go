package sip

import (
	"bytes"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestSIPURICloneKeepsIndependentComponents(t *testing.T) {
	const input = "sips:a%40b:p%3Ass@[2001:DB8::7]:5071;transport=tcp;x=%3B;y?subject=demo&priority="
	source := []byte(input)
	uri, err := parseSIPURI(source[:len(source):len(source)], false)
	if err != nil {
		t.Fatal(err)
	}
	clone := uri.clone()
	if clone == nil || clone == uri {
		t.Fatal("clone did not create an independent URI")
	}
	for i := range source {
		source[i] = '!'
	}

	if !clone.secure || !clone.portPresent || clone.port != 5071 ||
		string(clone.host.text) != "2001:DB8::7" || clone.host.ip != netip.MustParseAddr("2001:db8::7") {
		t.Fatal("cloned scheme, host, or port changed after overwriting input")
	}
	if string(clone.user.raw) != "a%40b" || string(clone.user.value) != "a@b" ||
		string(clone.password.raw) != "p%3Ass" || string(clone.password.value) != "p:ss" {
		t.Fatal("cloned user information changed after overwriting input")
	}
	if len(clone.parameters) != 3 || len(clone.headers) != 2 {
		t.Fatalf("clone has %d parameters and %d headers, want 3 and 2", len(clone.parameters), len(clone.headers))
	}
	parameter := clone.parameters[1]
	if string(parameter.name.value) != "x" || !parameter.hasValue ||
		string(parameter.value.raw) != "%3B" || string(parameter.value.value) != ";" {
		t.Fatal("cloned escaped parameter changed after overwriting input")
	}
	header := clone.headers[1]
	if string(header.name.value) != "priority" || !header.hasValue || len(header.value.value) != 0 {
		t.Fatal("cloned empty header changed after overwriting input")
	}
	checkURIRenderBuffer(t, input, 0, func(dst []byte) (int, error) {
		return clone.writeSIPURI(dst, uriOther, false)
	})
}

func TestSIPURIWriteUtilityContexts(t *testing.T) {
	const address = "sips:alice:secret@[2001:DB8::7]"
	const query = "subject=demo&priority=urgent"
	uri := parseRenderTestURI(t, address+":5071;transport=tcp;user=phone;method=OPTIONS;maddr=239.1.2.3;ttl=255;lr;x;y=b?"+query)

	tests := []struct {
		name        string
		context     uriContext
		includePort bool
		address     string
		parameters  []string
		query       string
	}{
		{"request", uriRequest, false, address + ":5071", []string{"transport=tcp", "maddr=239.1.2.3", "ttl=255", "lr"}, ""},
		{"from or to", uriFromTo, false, address, nil, ""},
		{"from or to with port", uriFromTo, true, address + ":5071", nil, ""},
		{"from or to remains local", uriFromTo, false, address, nil, ""},
		{"contact", uriContact, false, address + ":5071", []string{"transport=tcp", "maddr=239.1.2.3", "ttl=255"}, query},
		{"route", uriRoute, false, address + ":5071", []string{"transport=tcp", "maddr=239.1.2.3", "lr"}, ""},
		{"other", uriOther, false, address + ":5071", []string{"transport=tcp", "method=OPTIONS", "maddr=239.1.2.3", "ttl=255", "lr"}, query},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := valueOfURIRender(t, func(dst []byte) (int, error) {
				return uri.writeSIPURI(dst, tt.context, tt.includePort)
			})
			checkURIContextRendering(t, got, tt.address, tt.query, append([]string{"user=phone", "x", "y=b"}, tt.parameters...))
			if first := strings.Index(got, ";x;"); first < 0 || !strings.Contains(got[first:], ";y=b") {
				t.Fatalf("extensions lost their encounter order in %q", got)
			}
		})
	}

	t.Run("ordered extension flags and headers", func(t *testing.T) {
		const input = "sip:a@example.net;x;y=b?subject=demo&priority=urgent"
		uri := parseRenderTestURI(t, input)
		checkURIRenderBuffer(t, input, 0, func(dst []byte) (int, error) {
			return uri.writeSIPURI(dst, uriOther, false)
		})
	})
	t.Run("omit port zero", func(t *testing.T) {
		uri := parseRenderTestURI(t, "sip:a@example.net:0")
		for _, context := range []uriContext{uriOther, uriRequest, uriFromTo, uriContact, uriRoute} {
			checkURIRenderBuffer(t, "sip:a@example.net", 0, func(dst []byte) (int, error) {
				return uri.writeSIPURI(dst, context, true)
			})
		}
	})
}

func TestSIPURIWriteProtocolContactFields(t *testing.T) {
	const address = "sip:a@example.net:5071"
	uri := parseRenderTestURI(t, address+";transport=udp;maddr=239.1.2.3;ttl=10;lr;method=OPTIONS;x?subject=")

	tests := []struct {
		name       string
		field      uriProtocolField
		parameters []string
		query      string
	}{
		{"registration contact", uriProtocolRegistrationContact, []string{"transport=udp", "maddr=239.1.2.3", "ttl=10", "x"}, "subject="},
		{"redirection contact", uriProtocolRedirectionContact, []string{"transport=udp", "maddr=239.1.2.3", "ttl=10", "x"}, "subject="},
		{"dialog contact", uriProtocolDialogContact, []string{"transport=udp", "maddr=239.1.2.3", "lr", "x"}, ""},
		{"route", uriProtocolRoute, []string{"transport=udp", "maddr=239.1.2.3", "lr", "x"}, ""},
		{"record-route", uriProtocolRecordRoute, []string{"transport=udp", "maddr=239.1.2.3", "lr", "x"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := valueOfURIRender(t, func(dst []byte) (int, error) {
				return uri.writeProtocolSIPURI(dst, tt.field)
			})
			checkURIContextRendering(t, got, address, tt.query, tt.parameters)
		})
	}
}

func TestSIPURIWritePreservesEscapedReservedBytes(t *testing.T) {
	// A semicolon is legal in userinfo even when unescaped, so a writer
	// must retain the escape when it was explicitly present in the URI.
	const input = "sip:al%3Bice+tag:p%3Ass@example.net;x=%3B?subject=a%26b%3Dc"
	uri := parseRenderTestURI(t, input)
	checkURIRenderBuffer(t, input, 0, func(dst []byte) (int, error) {
		return uri.writeProtocolSIPURI(dst, uriProtocolRedirectionContact)
	})
}

func TestSIPURIWriteRejectsRepeatedProtocolParameterNames(t *testing.T) {
	for _, input := range []string{
		"sip:a@example.net;transport=udp;%74ransport=tcp",
		"sip:a@example.net;x=first;X=second",
	} {
		t.Run(input, func(t *testing.T) {
			uri := parseRenderTestURI(t, input)
			if _, err := uri.writeProtocolSIPURI(make([]byte, 128), uriProtocolRequest); err == nil {
				t.Fatal("protocol output accepted repeated URI parameter names")
			}
		})
	}
}

func TestSIPURIWriteBoundedOutput(t *testing.T) {
	const input = "sip:a@example.net"
	uri := parseRenderTestURI(t, input)
	for _, tt := range []struct {
		name   string
		render func([]byte) (int, error)
	}{
		{"utility", func(dst []byte) (int, error) { return uri.writeSIPURI(dst, uriRequest, false) }},
		{"protocol", func(dst []byte) (int, error) { return uri.writeProtocolSIPURI(dst, uriProtocolRequest) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("exact", func(t *testing.T) {
				checkURIRenderBuffer(t, input, 0, tt.render)
			})
			t.Run("ample", func(t *testing.T) {
				checkURIRenderBuffer(t, input, 64-len(input), tt.render)
			})
			for _, limit := range []int{0, 4, len(input) - 1} {
				const guard = 0xA5
				backing := bytes.Repeat([]byte{guard}, len(input)+2)
				// Extra capacity models neighboring data. The writer may
				// touch only the supplied length, even on failure.
				_, err := tt.render(backing[1 : 1+limit])
				if err == nil {
					t.Errorf("rendering into %d bytes succeeded", limit)
				}
				if backing[0] != guard || !bytes.Equal(backing[1+limit:], bytes.Repeat([]byte{guard}, len(backing)-limit-1)) {
					t.Errorf("rendering into %d bytes wrote outside the supplied slice: %x", limit, backing)
				}
			}
		})
	}
}

func TestSIPURISelectedTransportRestrictions(t *testing.T) {
	multicast := netip.MustParseAddr("239.1.2.3")
	unicast := netip.MustParseAddr("192.0.2.7")
	tests := []struct {
		name      string
		input     string
		transport string
		reliable  bool
		maddr     netip.Addr
		wantErr   bool
	}{
		{"sips reliable", "sips:a@example.net", "tcp", true, netip.Addr{}, false},
		{"sips unreliable", "sips:a@example.net", "udp", false, netip.Addr{}, true},
		{"sip udp without ttl", "sip:a@example.net", "udp", false, netip.Addr{}, false},
		{"ttl with udp multicast", "sip:a@example.net;maddr=239.1.2.3;ttl=255", "UDP", false, multicast, false},
		{"ttl with udp unicast", "sip:a@example.net;maddr=192.0.2.7;ttl=0", "udp", false, unicast, true},
		{"ttl with tcp multicast", "sip:a@example.net;maddr=239.1.2.3;ttl=10", "tcp", true, multicast, true},
		{"ttl without maddr", "sip:a@example.net;ttl=10", "udp", false, netip.Addr{}, true},
		{"ttl with resolved maddr", "sip:a@example.net;maddr=relay.example.net;ttl=0", "udp", false, multicast, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseRenderTestURI(t, tt.input)
			err := uri.validateSIPURITransport(tt.transport, tt.reliable, tt.maddr)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validation error = %v, want error %t", err, tt.wantErr)
			}
		})
	}
}

func BenchmarkSIPURIPrivateOperations(b *testing.B) {
	fixtures := []struct {
		name string
		wire string
		host string
	}{
		{"bare", "sip:alice@example.net", "example.net"},
		{
			"extended",
			"sips:al%40ice+tag:p%3Ass@[2001:DB8::7]:5071;transport=tcp;user=phone;x=%3B;y?subject=a%26b%3Dc&priority=urgent",
			"2001:DB8::7",
		},
	}
	for _, fixture := range fixtures {
		b.Run(fixture.name, func(b *testing.B) {
			src := []byte(fixture.wire)
			src = src[:len(src):len(src)]
			uri, err := parseSIPURI(src, false)
			if err != nil {
				b.Fatal(err)
			}

			b.Run("parse", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))
				var parsed *sipURI
				var err error
				for b.Loop() {
					parsed, err = parseSIPURI(src, false)
				}
				if err != nil || parsed == nil || string(parsed.host.text) != fixture.host {
					b.Fatalf("parse returned %+v, %v, want host %q", parsed, err, fixture.host)
				}
			})

			b.Run("write", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))
				dst := make([]byte, len(src))
				var n int
				var err error
				for b.Loop() {
					n, err = uri.writeSIPURI(dst, uriOther, false)
				}
				if err != nil || n != len(src) || !bytes.Equal(dst, src) {
					b.Fatalf("write returned %d, %v and %q, want %q", n, err, dst, src)
				}
			})

			b.Run("clone", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))
				var cloned *sipURI
				for b.Loop() {
					cloned = uri.clone()
				}
				if cloned == nil || cloned == uri {
					b.Fatal("clone did not produce an independent URI")
				}
				dst := make([]byte, len(src))
				n, err := cloned.writeSIPURI(dst, uriOther, false)
				if err != nil || n != len(src) || !bytes.Equal(dst, src) {
					b.Fatalf("clone rendered %q with n=%d and err=%v, want %q", dst, n, err, src)
				}
			})
		})
	}
}

func parseRenderTestURI(t *testing.T, input string) *sipURI {
	t.Helper()
	src := []byte(input)
	uri, err := parseSIPURI(src[:len(src):len(src)], false)
	if err != nil {
		t.Fatalf("parse test URI %q: %v", input, err)
	}
	return uri
}

func checkURIRenderBuffer(t *testing.T, want string, spare int, render func([]byte) (int, error)) {
	t.Helper()
	const guard = 0xA5
	backing := bytes.Repeat([]byte{guard}, len(want)+spare+2)
	dst := backing[1 : len(backing)-1 : len(backing)-1]
	n, err := render(dst)
	if err != nil || n != len(want) {
		t.Fatalf("render returned n=%d, err=%v, want n=%d with no error", n, err, len(want))
	}
	if string(dst[:n]) != want {
		t.Fatalf("rendered bytes = %q, want %q", dst[:n], want)
	}
	if backing[0] != guard || !bytes.Equal(backing[1+n:], bytes.Repeat([]byte{guard}, spare+1)) {
		t.Fatalf("render touched a guard or bytes beyond its returned count: %x", backing)
	}
}

func valueOfURIRender(t *testing.T, render func([]byte) (int, error)) string {
	t.Helper()
	dst := make([]byte, 256)
	n, err := render(dst)
	if err != nil || n < 0 || n > len(dst) {
		t.Fatalf("render returned n=%d, err=%v", n, err)
	}
	return string(dst[:n])
}

func checkURIContextRendering(t *testing.T, got, wantAddress, wantQuery string, wantParams []string) {
	t.Helper()
	uri, query, hasQuery := strings.Cut(got, "?")
	if query != wantQuery || hasQuery != (wantQuery != "") {
		t.Errorf("rendered query = %q (present %t), want %q", query, hasQuery, wantQuery)
	}
	address, parameters, _ := strings.Cut(uri, ";")
	if address != wantAddress {
		t.Errorf("rendered address = %q, want %q", address, wantAddress)
	}
	parametersInOutput := strings.Split(parameters, ";")
	if !slices.Equal(slices.Sorted(slices.Values(parametersInOutput)), slices.Sorted(slices.Values(wantParams))) {
		t.Errorf("rendered parameters = %q, want %q", parametersInOutput, wantParams)
	}
}

func TestSIPURIProtocolWriteRejectsInvalidKnownParameters(t *testing.T) {
	for _, raw := range []string{
		"sip:a@example.net;transport",
		"sip:a@example.net;transport=a/b",
		"sip:a@example.net;maddr=Relay%2EExample",
		"sip:a@example.net;lr=on",
	} {
		u, err := parseSIPURI([]byte(raw), false)
		if err != nil {
			t.Fatalf("parse utility URI %q: %v", raw, err)
		}
		var dst [80]byte
		if n, err := u.writeProtocolSIPURI(dst[:], uriProtocolRoute); n != 0 || err == nil {
			t.Errorf("protocol write of %q returned (%d, %v)", raw, n, err)
		}
		if n, err := u.writeSIPURI(dst[:], uriOther, false); n == 0 || err != nil {
			t.Errorf("utility write of %q returned (%d, %v)", raw, n, err)
		}
	}
}
