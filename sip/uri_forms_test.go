package sip

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestOpaqueURIRepresentationAndProtocolFragment(t *testing.T) {
	const input = "HTTPS://Example.NET:443/a%2Fb?q=Hi#part"
	uri := parseURIFormFixture(t, input, false, false)
	if uri.scheme() != "HTTPS" || uri.underlying() != uri {
		t.Fatal("opaque URI lost its stored scheme or changed its underlying value")
	}
	if uri.opaque == nil || string(uri.opaque.content) != "//Example.NET:443/a%2Fb?q=Hi#part" {
		t.Fatal("opaque URI did not retain the counted content after its first colon")
	}
	for _, tt := range []struct {
		name    string
		context SIPURIContext
	}{
		{"request", SIPURIRequest},
		{"from or to", SIPURIFromTo},
		{"contact", SIPURIContact},
		{"route", SIPURIRoute},
		{"other", SIPURIOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkURIFormWire(t, uri, input, SIPURIWriteOptions{Context: tt.context})
		})
	}
	protocol := SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest}
	if _, err := uri.write(make([]byte, len(input)), protocol); err == nil {
		t.Fatal("protocol output accepted a raw fragment")
	}
	const escapedHash = "X-Plus.Example+v2:a:b;c%23part"
	uri = parseURIFormFixture(t, escapedHash, false, false)
	checkURIFormWire(t, uri, escapedHash, protocol)
}

func TestOpaqueURIProtocolAbsoluteSyntax(t *testing.T) {
	protocol := SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest}
	for _, tt := range []struct {
		name string
		wire string
	}{
		{"raw path bracket", "x:items/[one]"},
		{"raw query bracket", "x:items?name=[one]"},
		{"unclosed authority literal", "x://[2001:db8::7/route"},
		{"invalid authority literal", "x://[office]/route"},
		{"unexpected suffix after literal", "x://[2001:db8::7]office/route"},
		{"nonnumeric port", "x://example.net:service/route"},
		{"signed port after literal", "x://[2001:db8::7]:-1/route"},
		{"raw fragment", "x:items#part"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseURIFormFixture(t, tt.wire, false, false)
			checkURIFormWire(t, uri, tt.wire, SIPURIWriteOptions{})
			if n, err := uri.write(make([]byte, len(tt.wire)), protocol); err == nil || n != 0 {
				t.Fatalf("protocol rendering returned n=%d, err=%v for %q", n, err, tt.wire)
			}
		})
	}
	for _, tt := range []struct {
		name string
		wire string
	}{
		{"escaped path brackets", "x:items/%5Bone%5D"},
		{"bracketed IPv6 authority", "x://[2001:DB8::7]:5060/route?name=one"},
		{"bracketed IPvFuture authority", "x://user%40id@[vF.future:part!]:9/route"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseURIFormFixture(t, tt.wire, false, false)
			checkURIFormWire(t, uri, tt.wire, protocol)
		})
	}
}

func TestOpaqueURIUtilityAndProtocolComparison(t *testing.T) {
	uri := parseURIFormFixture(t, "x:Alice/a%2Eb", false, false)
	for _, tt := range []struct {
		name     string
		input    string
		utility  bool
		protocol bool
	}{
		{"scheme case", "X:Alice/a%2Eb", true, true},
		{"content and escape case", "X:alice/A%2eb", true, false},
		{"escaped versus literal", "x:Alice/a.b", false, false},
		{"dot segment", "x:Alice/./a%2Eb", false, false},
		{"scheme mismatch", "y:Alice/a%2Eb", false, false},
		{"different kind", "<x:Alice/a%2Eb>", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := parseURIFormFixture(t, tt.input, false, false)
			utility := SIPURIMatchOptions{Context: SIPURIRequest}
			if got := uri.match(other, utility); got != tt.utility || other.match(uri, utility) != tt.utility {
				t.Errorf("utility match = %t, want %t in both directions", got, tt.utility)
			}
			protocol := SIPURIMatchOptions{Protocol: true}
			if got := uri.match(other, protocol); got != tt.protocol || other.match(uri, protocol) != tt.protocol {
				t.Errorf("protocol match = %t, want %t in both directions", got, tt.protocol)
			}
		})
	}
}

func TestURIFormsRejectMalformedSyntax(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input string
	}{
		{"missing scheme delimiter", "opaque"},
		{"empty scheme", ":opaque"},
		{"invalid scheme", "9x:opaque"},
		{"empty opaque content", "x:"},
		{"opaque internal space", "x:a b"},
		{"opaque internal tab", "x:a\tb"},
		{"opaque control byte", "x:a\x00b"},
		{"invalid SIP has no fallback", "SiP:a@"},
		{"invalid TEL has no fallback", "tEl:+"},
		{"unmatched opening bracket", "<sip:a@example.net"},
		{"unmatched closing bracket", "sip:a@example.net>"},
		{"empty child", "<>"},
		{"nested wrapper", "<<sip:a@example.net>>"},
		{"unclosed quoted display", "\"Alice <sip:a@example.net>"},
		{"suffix after closing", "<sip:a@example.net>;tag=x"},
		{"extra wrapper", "<sip:a@example.net> <sip:b@example.net>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backing := []byte("!" + tt.input + "?")
			src := backing[1 : len(backing)-1 : len(backing)-1]
			for _, force := range []bool{false, true} {
				if got, err := parseURIValue(src, false, force); err == nil || got != nil {
					t.Errorf("malformed input returned value or no error with force=%t", force)
				}
			}
			if string(backing) != "!"+tt.input+"?" {
				t.Fatalf("parsing changed the supplied input or neighboring bytes: %q", backing)
			}
		})
	}
}

func TestNameAddressForceAndUnderlyingValue(t *testing.T) {
	for _, tt := range []struct {
		name    string
		input   string
		force   bool
		wrapped bool
		want    string
	}{
		{"bare", "tel:+1212", false, false, "tel:+1212"},
		{"force bare", "tel:+1212", true, true, "<tel:+1212>"},
		{"force already wrapped", "\"Alice\" <tel:+1212>", true, true, "\"Alice\" <tel:+1212>"},
		{"explicit wrapper", "<tel:+1212>", false, true, "<tel:+1212>"},
		{"empty quoted display", "\"\" <tel:+1212>", false, true, "<tel:+1212>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseURIFormFixture(t, tt.input, false, tt.force)
			underlying := uri.underlying()
			if underlying == nil || (underlying != uri) != tt.wrapped || (uri.nameAddress != nil) != tt.wrapped {
				t.Fatal("underlying URI did not distinguish a single wrapper from a bare value")
			}
			if underlying.underlying() != underlying || uri.scheme() != "tel" || underlying.scheme() != "tel" {
				t.Fatal("scheme or underlying lookup did not expose a bare TEL child")
			}
			checkURIFormWire(t, uri, tt.want, SIPURIWriteOptions{})
			checkURIFormWire(t, underlying, "tel:+1212", SIPURIWriteOptions{})
		})
	}
}

func TestNameAddressDisplaySpelling(t *testing.T) {
	for _, tt := range []struct {
		name    string
		input   string
		display string
		want    string
	}{
		{"quoted pair and UTF-8", `"A\"B É" <sip:a@example.net>`, `A\"B É`, `"A\"B É" <sip:a@example.net>`},
		{"literal replacement rune", `"A �" <sip:a@example.net>`, "A �", `"A �" <sip:a@example.net>`},
		{"brackets inside quoted display", `"A <B> C" <sip:a@example.net>`, "A <B> C", `"A <B> C" <sip:a@example.net>`},
		{"trim surrounding whitespace", " \t Alice  \tSmith \t <sip:a@example.net>\t ", "Alice  \tSmith", "\"Alice  \tSmith\" <sip:a@example.net>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseURIFormFixture(t, tt.input, false, false)
			if uri.nameAddress == nil || string(uri.nameAddress.display) != tt.display {
				t.Fatalf("wrapper did not expose display %q", tt.display)
			}
			checkURIFormWire(t, uri, tt.want, SIPURIWriteOptions{})
			checkURIFormWire(t, uri.underlying(), "sip:a@example.net", SIPURIWriteOptions{})
		})
	}
}

func TestNameAddressRejectsInvalidUTF8WithoutReplacingValue(t *testing.T) {
	const oldWire = `"Office" <tel:+1212>`
	wrapper := parseURIFormFixture(t, oldWire, false, false)
	child := parseURIFormFixture(t, "sip:other@example.net", false, false)
	for _, tt := range []struct {
		name    string
		display string
	}{
		{"invalid byte", "Office \xff"},
		{"invalid continuation", "Office \xc3("},
		{"truncated sequence", "Office \xe2\x82"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := `"` + tt.display + `" <sip:other@example.net>`
			backing := []byte("!" + input + "?")
			src := backing[1 : len(backing)-1 : len(backing)-1]
			if got, err := parseURIValue(src, false, false); err == nil || got != nil {
				t.Error("parsing invalid UTF-8 returned a value or no error")
			}
			if string(backing) != "!"+input+"?" {
				t.Fatal("rejecting invalid UTF-8 changed the input or neighboring bytes")
			}
			if err := wrapper.setNameAddress([]byte(tt.display), child); err == nil {
				t.Error("setting invalid UTF-8 returned no error")
			}
			checkURIFormWire(t, wrapper, oldWire, SIPURIWriteOptions{})
		})
	}
}

func TestNameAddressFromToChildScope(t *testing.T) {
	for _, input := range []string{
		"sip:a@example.net;transport=tcp",
		"tel:5550123;phone-context=example.net",
	} {
		t.Run(input, func(t *testing.T) {
			wrapped := parseURIFormFixture(t, "<"+input+">", true, false)
			checkURIFormWire(t, wrapped.underlying(), input, SIPURIWriteOptions{})
			if got, err := parseURIValue([]byte(input), true, false); err == nil || got != nil {
				t.Fatal("bare From or To accepted a parameterized URI")
			}
		})
	}
	const opaque = "x:opaque;tag=blue"
	wrapped := parseURIFormFixture(t, opaque, true, false)
	checkURIFormWire(t, wrapped, opaque, SIPURIWriteOptions{})
}

func TestNameAddressRenderingContexts(t *testing.T) {
	uri := parseURIFormFixture(t, `"Office" <tel:+1212>`, false, false)
	checkURIFormWire(t, uri, "tel:+1212", SIPURIWriteOptions{Context: SIPURIRequest})
	checkURIFormWire(t, uri, `"Office" <tel:+1212>`, SIPURIWriteOptions{})
	checkURIFormWire(t, uri, "tel:+1212", SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest})

	const address = "sip:a@example.net;transport=tcp"
	const input = `"Office" <` + address + `;method=OPTIONS?subject=demo>`
	uri = parseURIFormFixture(t, input, false, false)
	checkURIFormWire(t, uri, address, SIPURIWriteOptions{Context: SIPURIRequest})
	checkURIFormWire(t, uri, input, SIPURIWriteOptions{})
	checkURIFormWire(t, uri, address, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRequest})
	checkURIFormWire(t, uri, `"Office" <`+address+`?subject=demo>`, SIPURIWriteOptions{ProtocolField: SIPURIProtocolRegistrationContact})
}

func TestNameAddressMatchingUsesDisplayAndChildContext(t *testing.T) {
	uri := parseURIFormFixture(t, `"Office" <tel:+1-(212)>`, false, false)
	request := SIPURIMatchOptions{Context: SIPURIRequest}
	for _, tt := range []struct {
		input string
		want  bool
	}{
		{`"Office" <tel:+1212>`, true},
		{`"office" <tel:+1212>`, false},
		{`"Office" <tel:+1213>`, false},
		{"tel:+1212", false},
	} {
		other := parseURIFormFixture(t, tt.input, false, false)
		if got := uri.match(other, request); got != tt.want || other.match(uri, request) != tt.want {
			t.Errorf("Request-URI match with %q = %t, want %t in both directions", tt.input, got, tt.want)
		}
	}
	first := parseURIFormFixture(t, `"Office" <sip:a@example.net:5070>`, false, false)
	second := parseURIFormFixture(t, `"Office" <sip:a@example.net:5080>`, false, false)
	if first.match(second, request) {
		t.Fatal("wrappers matched despite a Request-URI port difference")
	}
	if !first.match(second, SIPURIMatchOptions{Context: SIPURIFromTo}) {
		t.Fatal("wrappers lost the child's From or To comparison context")
	}
}

func TestURIFormsCloneSurvivesInputReuse(t *testing.T) {
	for _, tt := range []struct {
		name  string
		wire  string
		inner string
	}{
		{"opaque", "HTTPS://Example.NET:443/a%2Fb?q=Hi#part", ""},
		{"telephone", "tel:+1-(212);ext=42;x=a%3Fb", ""},
		{"wrapped SIP", `"A\"B É" <sips:a%40b@example.net;transport=tcp?subject=demo>`, "sips:a%40b@example.net;transport=tcp?subject=demo"},
		{"wrapped TEL", `"Office" <tel:+1-(212);ext=42;x=a%3Fb>`, "tel:+1-(212);ext=42;x=a%3Fb"},
		{"wrapped opaque", `"Link" <HTTPS://Example.NET:443/a%2Fb?q=Hi#part>`, "HTTPS://Example.NET:443/a%2Fb?q=Hi#part"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const adjacent = "sip:next@example.net?subject=tail"
			backing := []byte("!" + tt.wire + adjacent)
			end := 1 + len(tt.wire)
			src := backing[1:end:end]
			uri, err := parseURIValue(src, false, false)
			if err != nil {
				t.Fatal(err)
			}
			scheme := uri.scheme()
			clone := uri.clone()
			if clone == nil || clone == uri {
				t.Fatal("clone did not create an independent URI")
			}
			if string(backing) != "!"+tt.wire+adjacent {
				t.Fatalf("parsing or cloning changed the backing storage: %q", backing)
			}
			for i := range src {
				src[i] = '!'
			}
			if clone.scheme() != scheme || string(backing[end:]) != adjacent {
				t.Fatal("reusing source storage changed the cloned scheme or adjacent URI")
			}
			checkURIFormWire(t, clone, tt.wire, SIPURIWriteOptions{})
			if tt.inner != "" {
				if clone.underlying() == nil || clone.underlying() == clone {
					t.Fatal("clone lost the wrapper's child")
				}
				checkURIFormWire(t, clone.underlying(), tt.inner, SIPURIWriteOptions{})
			}
		})
	}
}

func TestNameAddressRequiresAChild(t *testing.T) {
	value := newNameAddressValue()
	if value == nil || value.nameAddress == nil || len(value.nameAddress.display) != 0 ||
		value.underlying() != nil || value.scheme() != "" {
		t.Fatal("new wrapper has a display, child, or scheme")
	}
	for _, context := range []SIPURIContext{SIPURIRequest, SIPURIOther} {
		dst := bytes.Repeat([]byte{0xA5}, 32)
		n, err := value.write(dst, SIPURIWriteOptions{Context: context})
		if n != 0 || err == nil || bytes.Count(dst, []byte{0xA5}) != len(dst) {
			t.Errorf("empty wrapper in context %d returned n=%d, err=%v and destination %x", context, n, err, dst)
		}
	}
}

func TestNameAddressSetAndAssignOwnData(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		const childWire = "tel:+1-(212);ext=42;x=a%3Fb"
		const displayWire = `A\"B É`
		childInput := []byte(childWire)
		child, err := parseURIValue(childInput[:len(childInput):len(childInput)], false, false)
		if err != nil {
			t.Fatal(err)
		}
		display := []byte(displayWire)
		wrapper := newNameAddressValue()
		if err := wrapper.setNameAddress(display, child); err != nil {
			t.Fatal(err)
		}
		if wrapper.underlying() == child {
			t.Fatal("setting a wrapper reused the caller's child")
		}
		clear(display)
		clear(childInput)
		const want = `"` + displayWire + `" <` + childWire + ">"
		checkURIFormWire(t, wrapper, want, SIPURIWriteOptions{})
		checkURIFormWire(t, wrapper.underlying(), childWire, SIPURIWriteOptions{})

		bare := parseURIFormFixture(t, "sip:other@example.net", false, false)
		nested := parseURIFormFixture(t, "<sip:other@example.net>", false, false)
		for _, tt := range []struct {
			name    string
			display string
			child   *uriValue
		}{
			{"unescaped quote", `new"name`, bare},
			{"unfinished quoted pair", "new\\", bare},
			{"nested wrapper", "new", nested},
			{"missing child", "new", nil},
		} {
			t.Run(tt.name, func(t *testing.T) {
				if err := wrapper.setNameAddress([]byte(tt.display), tt.child); err == nil {
					t.Fatal("invalid update succeeded")
				}
				checkURIFormWire(t, wrapper, want, SIPURIWriteOptions{})
			})
		}
	})

	t.Run("assign", func(t *testing.T) {
		const wire = `"Office" <tel:+1212>`
		const childWire = "tel:+1212"
		input := []byte(wire)
		source, err := parseURIValue(input[:len(input):len(input)], false, false)
		if err != nil {
			t.Fatal(err)
		}
		destination := newNameAddressValue()
		if err := destination.assignNameAddress(source); err != nil {
			t.Fatal(err)
		}
		if destination.underlying() == source.underlying() {
			t.Fatal("assignment reused the source wrapper's child")
		}
		clear(input)
		checkURIFormWire(t, destination, wire, SIPURIWriteOptions{})
		checkURIFormWire(t, destination.underlying(), childWire, SIPURIWriteOptions{})

		bare := parseURIFormFixture(t, "tel:+1313", false, false)
		for _, invalid := range []*uriValue{nil, bare, newNameAddressValue()} {
			if err := destination.assignNameAddress(invalid); err == nil {
				t.Fatal("invalid assignment succeeded")
			}
			checkURIFormWire(t, destination, wire, SIPURIWriteOptions{})
		}
	})
}

func TestURIFormsCountedOutputBounds(t *testing.T) {
	for _, tt := range []struct {
		name string
		wire string
	}{
		{"opaque", "x:opaque"},
		{"wrapper", `"Office" <tel:+1212>`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uri := parseURIFormFixture(t, tt.wire, false, false)
			options := SIPURIWriteOptions{}
			checkURIFormWire(t, uri, tt.wire, options)
			checkURIRenderBuffer(t, tt.wire, 64-len(tt.wire), func(dst []byte) (int, error) {
				return uri.write(dst, options)
			})
			for _, limit := range []int{0, 4, len(tt.wire) - 1} {
				const guard = 0xA5
				backing := bytes.Repeat([]byte{guard}, len(tt.wire)+2)
				// Extra capacity represents neighboring data outside the supplied count.
				n, err := uri.write(backing[1:1+limit], options)
				if n != 0 || !errors.Is(err, io.ErrShortBuffer) {
					t.Errorf("render into %d bytes returned n=%d, err=%v, want zero and a short-buffer error", limit, n, err)
				}
				if backing[0] != guard || !bytes.Equal(backing[1+limit:], bytes.Repeat([]byte{guard}, len(backing)-1-limit)) {
					t.Errorf("render into %d bytes changed a byte outside the supplied slice: %x", limit, backing)
				}
			}
		})
	}
}

func FuzzURIFormsCountedRoundTrip(f *testing.F) {
	f.Add([]byte("HTTPS://Example.NET:443/a%2Fb?q=Hi#part"), false)
	f.Add([]byte("x:opaque;tag=blue"), true)
	f.Add([]byte(`"A\"B É" <sips:a%40b@example.net;transport=tcp?subject=demo>`), false)
	f.Add([]byte(" \t Alice  Smith  <tel:+1212;x=a%3Fb>\t "), true)
	f.Add([]byte("<x:opaque"), false)
	f.Add([]byte("\"A\xe2\x82\" <sip:a@example.net>"), false)
	f.Add([]byte{}, false)

	f.Fuzz(func(t *testing.T, data []byte, force bool) {
		if len(data) > 1024 {
			return
		}
		const neighbor = "sip:next@example.net?subject=tail"
		const guard = byte(0xA5)
		exact := bytes.Clone(data)
		exact = exact[:len(exact):len(exact)]
		backing := append([]byte{guard}, data...)
		end := len(backing)
		backing = append(backing, neighbor...)
		adjacent := backing[1:end]
		original, originalErr := parseURIValue(exact, false, force)
		nearby, nearbyErr := parseURIValue(adjacent, false, force)
		if (originalErr == nil) != (nearbyErr == nil) {
			t.Fatal("parsing changed when the input shared storage with a neighboring URI")
		}
		if !bytes.Equal(exact, data) || !bytes.Equal(adjacent, data) ||
			backing[0] != guard || string(backing[end:]) != neighbor {
			t.Fatal("parsing changed the supplied input or neighboring bytes")
		}
		if originalErr != nil {
			if original != nil || nearby != nil {
				t.Fatal("failed parse returned a partial URI")
			}
			return
		}
		if original == nil || nearby == nil {
			t.Fatal("successful parse returned no value")
		}
		if original.opaque == nil && original.nameAddress == nil {
			// The SIP and TEL parsers exercise bare values separately.
			return
		}
		matchOptions := SIPURIMatchOptions{Context: SIPURIOther}
		if !original.match(nearby, matchOptions) {
			t.Fatal("successful parses disagree on the URI value")
		}

		// Allow three bytes per input byte for escaping, plus wrapper punctuation.
		output := bytes.Repeat([]byte{guard}, 3*len(data)+10)
		dst := output[1 : len(output)-1 : len(output)-1]
		n, err := nearby.write(dst, SIPURIWriteOptions{Context: SIPURIOther})
		if err != nil || n <= 0 || n > len(dst) {
			t.Fatalf("utility writer returned n=%d, err=%v for accepted input", n, err)
		}
		if output[0] != guard || bytes.Count(output[1+n:], []byte{guard}) != len(output)-1-n {
			t.Fatal("utility writer touched bytes outside its returned count")
		}
		reparsed, err := parseURIValue(dst[:n:n], false, false)
		if err != nil || reparsed == nil || !original.match(reparsed, matchOptions) {
			t.Fatalf("utility output %q did not preserve the accepted URI value: %v", dst[:n], err)
		}
		if !bytes.Equal(exact, data) || !bytes.Equal(adjacent, data) ||
			backing[0] != guard || string(backing[end:]) != neighbor {
			t.Fatal("utility writing changed the borrowed input or neighboring bytes")
		}
	})
}

func BenchmarkURIFormsPrivateOperations(b *testing.B) {
	for _, fixture := range []struct {
		name   string
		wire   string
		scheme string
	}{
		{"telephone", "tel:555-0123;ext=42;phone-context=example.net;x=a%3Fb;y", "tel"},
		{"opaque", "HTTPS://Example.NET:443/a%2Fb?q=Hi#part", "HTTPS"},
		{"wrapped", `"A\"B É" <sips:a%40b@example.net;transport=tcp?subject=demo>`, "sips"},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			src := []byte(fixture.wire)
			src = src[:len(src):len(src)]
			uri, err := parseURIValue(src, false, false)
			if err != nil {
				b.Fatal(err)
			}

			b.Run("parse", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))
				var parsed *uriValue
				var err error
				for b.Loop() {
					parsed, err = parseURIValue(src, false, false)
				}
				if err != nil || parsed == nil || parsed.scheme() != fixture.scheme {
					b.Fatalf("parse failed to return scheme %q: %v", fixture.scheme, err)
				}
			})

			b.Run("write", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(src)))
				dst := make([]byte, len(src))
				var n int
				var err error
				for b.Loop() {
					n, err = uri.write(dst, SIPURIWriteOptions{})
				}
				if err != nil || n != len(src) || !bytes.Equal(dst, src) {
					b.Fatalf("write returned %d, %v and %q, want %q", n, err, dst, src)
				}
			})
		})
	}
}

func parseURIFormFixture(t *testing.T, wire string, fromTo, force bool) *uriValue {
	t.Helper()
	src := []byte(wire)
	uri, err := parseURIValue(src[:len(src):len(src)], fromTo, force)
	if err != nil || uri == nil {
		t.Fatalf("parse test URI %q returned an error or no value: %v", wire, err)
	}
	return uri
}

func checkURIFormWire(t *testing.T, uri *uriValue, want string, options SIPURIWriteOptions) {
	t.Helper()
	checkURIRenderBuffer(t, want, 0, func(dst []byte) (int, error) {
		return uri.write(dst, options)
	})
}

func TestNameAddressRejectsChildReplacedWithWrapper(t *testing.T) {
	u, err := parseURIValue([]byte("<tel:+1212>"), false, false)
	if err != nil {
		t.Fatal(err)
	}
	child := u.underlying()
	*child = *u

	if u.underlying() != nil || u.scheme() != "" || u.match(u, SIPURIMatchOptions{}) {
		t.Fatal("name-address still reports a usable child after replacement with a wrapper")
	}
	if _, err := u.write(make([]byte, 80), SIPURIWriteOptions{}); err == nil {
		t.Fatal("name-address with a replaced child was written")
	}
	if err := newNameAddressValue().assignNameAddress(u); err == nil {
		t.Fatal("name-address with a replaced child was assigned")
	}
	if cloned := u.clone(); cloned.underlying() != nil {
		t.Fatal("cloned name-address retained an invalid child")
	}
}
