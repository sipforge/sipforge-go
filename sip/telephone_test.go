package sip

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestTelephoneParseCountedGlobalAndLocalNumbers(t *testing.T) {
	for _, tc := range []struct {
		name, input, number, context string
	}{
		{"global spelling", "+1-(212)-555-0123", "+1-(212)-555-0123", ""},
		{"domain context", "555-0123;phone-context=Example.NET", "555-0123", "Example.NET"},
		{"numeric phone context", "555-0123;PHONE-CONTEXT=+1-212", "555-0123", "+1-212"},
		{"local hexadecimal and dial characters", "A.f-*(#)9;phone-context=region.example.", "A.f-*(#)9", "region.example."},
		{"local character rather than digit", "#;phone-context=region.example", "#", "region.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const neighbor = ";z=next\x00"
			exact := make([]byte, len(tc.input))
			copy(exact, tc.input)
			adjacent := []byte(tc.input + neighbor)
			for _, body := range [][]byte{exact, adjacent[:len(tc.input)], adjacent[:len(tc.input):len(tc.input)]} {
				got := requireTelephoneURI(t, body)
				requireBorrowedURIBytes(t, body, got.number, tc.number, 0)
				if tc.context == "" {
					requireAbsentURIComponent(t, got.context)
				} else {
					requireURIComponent(t, got.context, tc.context, tc.context)
					requireBorrowedURIBytes(t, body, got.context.raw, tc.context, len(tc.input)-len(tc.context))
				}
				requireAbsentURIComponent(t, got.extension)
				requireAbsentURIComponent(t, got.isub)
				if len(got.parameters) != 0 {
					t.Fatalf("attached neighboring parameters: %+v", got.parameters)
				}
			}
			if string(exact) != tc.input || string(adjacent) != tc.input+neighbor {
				t.Fatal("parsing changed the counted subscriber or adjacent bytes")
			}
		})
	}
}

func TestTelephoneParseRawAndDecodedParameters(t *testing.T) {
	t.Run("extension and ordered flags", func(t *testing.T) {
		const input = "+12125550123;z=a%3fb;EXT=4-2;Y;first=%253B;after=a%00b%00"
		body := []byte(input)
		uri := requireTelephoneURI(t, body)
		requireURIComponent(t, uri.extension, "4-2", "4-2")
		requireAbsentURIComponent(t, uri.isub)
		requireAbsentURIComponent(t, uri.context)
		requireURIPairs(t, uri.parameters, []expectedURIPair{
			{"z", "z", "a%3fb", "a?b", true},
			{"Y", "Y", "", "", false},
			{"first", "first", "%253B", "%3B", true},
			{"after", "after", "a%00b%00", "a\x00b\x00", true},
		})
		if string(body) != input {
			t.Fatalf("decoding changed the original parameter spelling to %q", body)
		}
	})
	t.Run("ISDN subaddress and numeric scope", func(t *testing.T) {
		const input = "555-0123;Phone-Context=+1-(212);IsUb=AB%3B12"
		body := []byte(input)
		uri := requireTelephoneURI(t, body)
		requireAbsentURIComponent(t, uri.extension)
		requireURIComponent(t, uri.isub, "AB%3B12", "AB;12")
		requireURIComponent(t, uri.context, "+1-(212)", "+1-(212)")
		if len(uri.parameters) != 0 || string(body) != input {
			t.Fatal("recognized parameters remained in the extension list or source bytes changed")
		}
	})
}

func TestTelephoneISDNSubaddressErratum203(t *testing.T) {
	const prefix = "+1212;isub="
	for _, tc := range []struct {
		name, encoded, decoded string
	}{
		{"literal brackets", "[a]", "[a]"},
		{"escaped at sign", "a%40b", "a@b"},
		{"escaped comma", "a%2Cb", "a,b"},
		{"escaped plus", "a%2Bb", "a+b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := requireTelephoneURI(t, []byte(prefix+tc.encoded))
			requireURIComponent(t, uri.isub, tc.encoded, tc.decoded)
			for _, protocol := range []bool{false, true} {
				requireCountedTelephoneWrite(t, uri, protocol, "tel:"+prefix+tc.encoded)
			}
		})
	}
	for _, tc := range []struct{ name, literal string }{
		{"literal at sign", "a@b"},
		{"literal comma", "a,b"},
		{"literal plus", "a+b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := prefix + tc.literal
			body := []byte(input)
			if uri, err := parseTelephoneURI(body); uri != nil || err == nil || string(body) != input {
				t.Fatalf("parse of unescaped ISDN subaddress = (%+v, %v), input %q", uri, err, body)
			}
		})
	}
}

func TestTelephoneRejectsMalformedNumbersAndParameters(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"empty subscriber", ""},
		{"unsupported local letters", "xyz;phone-context=example.net"},
		{"unsupported global letters", "+12Af"},
		{"global hash", "+1212#"},
		{"global star", "+1212*"},
		{"global number needs a digit", "+.(-)"},
		{"local number needs a significant character", "(-.);phone-context=example.net"},
		{"local number without context", "555-0123"},
		{"global number with local scope", "+1212;phone-context=example.net"},
		{"spaces are not visual separators", "+1 212"},
		{"plus in middle of subscriber", "55+12;phone-context=example.net"},
		{"escaped digit in subscriber", "+%31212"},
		{"raw NUL in subscriber", "+1212\x00"},
		{"empty explicit parameter value", "+1212;x="},
		{"dangling semicolon", "+1212;"},
		{"empty parameter name", "+1212;=value"},
		{"invalid parameter name alphabet", "+1212;invalid_name=value"},
		{"escaped parameter name", "+1212;%78=value"},
		{"parameter value invalid hex", "+1212;x=%QZ"},
		{"parameter value incomplete escape", "+1212;x=%4"},
		{"raw reserved plus in parameter value", "+1212;x=a+b"},
		{"raw reserved query mark in parameter value", "+1212;x=a?b"},
		{"raw reserved equals in parameter value", "+1212;x=a=b"},
		{"subaddress incomplete escape", "+1212;isub=AB%"},
		{"empty ISDN subaddress", "+1212;isub="},
		{"nondecimal extension", "+1212;ext=AB"},
		{"bare extension", "+1212;ext"},
		{"bare phone context", "555-0123;phone-context"},
		{"numeric context lacks digits", "555-0123;phone-context=+.()"},
		{"invalid domain context", "555-0123;phone-context=bad..example"},
		{"context is not an IPv4 literal", "555-0123;phone-context=192.0.2.7"},
		{"extension conflicts with subaddress", "+1212;Ext=42;Isub=AB"},
		{"subaddress conflicts with extension", "+1212;isub=AB;ext=42"},
		{"duplicate extension case fold", "+1212;ext=42;EXT=43"},
		{"duplicate subaddress case fold", "+1212;isub=AB;ISUB=CD"},
		{"duplicate phone context case fold", "555-0123;phone-context=example.net;PHONE-CONTEXT=+1212"},
		{"duplicate ordinary name case fold", "+1212;x=blue;X=red"},
		{"duplicate bare parameter", "+1212;x;X"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const neighbor = ";p=neighbor"
			backing := []byte(tc.input + neighbor)
			for _, body := range [][]byte{backing[:len(tc.input)], backing[:len(tc.input):len(tc.input)]} {
				got, err := parseTelephoneURI(body)
				if got != nil || err == nil {
					t.Errorf("malformed parse = (%+v, %v), want no result and an error", got, err)
				}
				if string(backing) != tc.input+neighbor {
					t.Fatal("failure changed the counted input or adjacent bytes")
				}
			}
		})
	}
}

func TestTelephoneWriteUtilityAndStandardOrder(t *testing.T) {
	const input = "555-0123;z=a%3Fb;PHONE-CONTEXT=example.net;y;EXT=42"
	uri := requireTelephoneURI(t, []byte(input))
	const utility = "tel:555-0123;ext=42;phone-context=example.net;z=a%3Fb;y"
	const standard = "tel:555-0123;ext=42;phone-context=example.net;y;z=a%3Fb"
	requireCountedTelephoneWrite(t, uri, false, utility)
	requireCountedTelephoneWrite(t, uri, true, standard)
	requireCountedTelephoneWrite(t, uri, false, utility)
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"z", "z", "a%3Fb", "a?b", true},
		{"y", "y", "", "", false},
	})

	t.Run("case folded lexical sort", func(t *testing.T) {
		mixed := requireTelephoneURI(t, []byte("+1212;Z=one;a=two;M=three"))
		dst := make([]byte, len("tel:+1212;a=two;m=three;z=one"))
		n, err := mixed.write(dst, true)
		if err != nil || n != len(dst) || !strings.EqualFold(string(dst), "tel:+1212;a=two;m=three;z=one") {
			t.Fatalf("standard sort = %q (%d, %v), want a, m, z in that order", dst, n, err)
		}
	})

	t.Run("component escaping retains numeric context delimiter", func(t *testing.T) {
		mixed := requireTelephoneURI(t, []byte("555-0123;PHONE-CONTEXT=+1-212;ISUB=AB%3B12;z=a%2B%3F%3D%3Bb;y"))
		requireCountedTelephoneWrite(t, mixed, false, "tel:555-0123;isub=AB%3B12;phone-context=+1-212;z=a%2B%3F%3D%3Bb;y")
		requireCountedTelephoneWrite(t, mixed, true, "tel:555-0123;isub=AB%3B12;phone-context=+1-212;y;z=a%2B%3F%3D%3Bb")
	})
}

func TestTelephoneConstructStandardLocalNumber(t *testing.T) {
	number := []byte("555-0123")
	extension := []byte("42")
	context := []byte("example.net")
	uri, err := constructTelephoneURI(number, extension, []byte{}, context, nil)
	if err != nil || uri == nil {
		t.Fatalf("constructing the local telephone URI = (%+v, %v)", uri, err)
	}

	clear(number)
	clear(extension)
	clear(context)
	if string(uri.number) != "555-0123" || len(uri.parameters) != 0 {
		t.Fatalf("constructed local URI changed after input reuse: %+v", uri)
	}
	requireURIComponent(t, uri.extension, "42", "42")
	requireAbsentURIComponent(t, uri.isub)
	requireURIComponent(t, uri.context, "example.net", "example.net")
	for _, protocol := range []bool{false, true} {
		requireCountedTelephoneWrite(t, uri, protocol, "tel:555-0123;ext=42;phone-context=example.net")
	}
}

func TestTelephoneConstructEscapesAndSortsOwnedParameters(t *testing.T) {
	const decodedISUB = "[a]@,+?=;\x00"
	const decodedExtension = "a+?=;b%\x00"
	number := []byte("A-42")
	isub := []byte(decodedISUB)
	context := []byte("+1-(212)")
	extensionPairs := []uriPair{
		telephoneConstructorPair("z", decodedExtension, true),
		telephoneConstructorPair("a", "", false),
	}
	uri, err := constructTelephoneURI(number, nil, isub, context, extensionPairs)
	if err != nil || uri == nil {
		t.Fatalf("constructing decoded telephone components = (%+v, %v)", uri, err)
	}
	if string(number) != "A-42" || string(isub) != decodedISUB || string(context) != "+1-(212)" ||
		string(extensionPairs[0].name.value) != "z" || string(extensionPairs[0].value.value) != decodedExtension ||
		!extensionPairs[0].hasValue || string(extensionPairs[1].name.value) != "a" || extensionPairs[1].hasValue {
		t.Fatal("construction modified caller-owned component bytes or parameter order")
	}

	clear(number)
	clear(isub)
	clear(context)
	for i := range extensionPairs {
		clear(extensionPairs[i].name.value)
		clear(extensionPairs[i].value.value)
		extensionPairs[i] = uriPair{}
	}

	requireURIComponent(t, uri.isub, "[a]%40%2C%2B%3F%3D%3B%00", decodedISUB)
	requireURIComponent(t, uri.context, "+1-(212)", "+1-(212)")
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"a", "a", "", "", false},
		{"z", "z", "a%2B%3F%3D%3Bb%25%00", decodedExtension, true},
	})
	const wire = "tel:A-42;isub=[a]%40%2C%2B%3F%3D%3B%00;phone-context=+1-(212);a;z=a%2B%3F%3D%3Bb%25%00"
	for _, protocol := range []bool{false, true} {
		requireCountedTelephoneWrite(t, uri, protocol, wire)
	}
	parsed := requireTelephoneURI(t, []byte(wire[len("tel:"):]))
	if !uri.match(parsed) || !parsed.match(uri) {
		t.Fatal("constructed URI does not match the parsed standard output")
	}
}

func TestTelephoneConstructRejectsInvalidComponents(t *testing.T) {
	for _, tc := range []struct {
		name, number, extension, isub, context string
		pairs                                  []uriPair
	}{
		{name: "subscriber contains component delimiter", number: "+1212;ext=42"},
		{name: "extension contains component delimiter", number: "+1212", extension: "42;flag"},
		{name: "context contains component delimiter", number: "555-0123", context: "example.net;flag"},
		{name: "local number without context", number: "555-0123"},
		{name: "global number with local context", number: "+1212", context: "example.net"},
		{name: "both ext and isub", number: "+1212", extension: "42", isub: "AB"},
		{name: "empty name", number: "+1212", pairs: []uriPair{telephoneConstructorPair("", "data", true)}},
		{name: "invalid name byte", number: "+1212", pairs: []uriPair{telephoneConstructorPair("x_y", "data", true)}},
		{name: "parameter name contains delimiter", number: "+1212", pairs: []uriPair{telephoneConstructorPair("x;flag", "", false)}},
		{name: "recognized ext in extension list", number: "+1212", pairs: []uriPair{telephoneConstructorPair("EXT", "42", true)}},
		{name: "recognized isub in extension list", number: "+1212", pairs: []uriPair{telephoneConstructorPair("Isub", "AB", true)}},
		{name: "recognized context in extension list", number: "+1212", pairs: []uriPair{telephoneConstructorPair("Phone-Context", "example.net", true)}},
		{name: "unknown mandatory name", number: "+1212", pairs: []uriPair{telephoneConstructorPair("M-future", "data", true)}},
		{name: "duplicate extension names", number: "+1212", pairs: []uriPair{telephoneConstructorPair("x", "", false), telephoneConstructorPair("X", "", false)}},
		{name: "empty explicit extension value", number: "+1212", pairs: []uriPair{telephoneConstructorPair("x", "", true)}},
		{name: "implicit value with no delimiter", number: "+1212", pairs: []uriPair{telephoneConstructorPair("x", "data", false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri, err := constructTelephoneURI([]byte(tc.number), []byte(tc.extension), []byte(tc.isub), []byte(tc.context), tc.pairs)
			if uri != nil || err == nil {
				t.Fatalf("invalid construction returned (%+v, %v)", uri, err)
			}
		})
	}
}

func telephoneConstructorPair(name, value string, hasValue bool) uriPair {
	return uriPair{name: uriComponent{value: []byte(name)}, value: uriComponent{value: []byte(value)}, hasValue: hasValue}
}

func TestTelephoneUnknownMandatoryParameterIsInspectable(t *testing.T) {
	const input = "+1212;m-future=on;ordinary"
	uri := requireTelephoneURI(t, []byte(input))
	requireURIPairs(t, uri.parameters, []expectedURIPair{
		{"m-future", "m-future", "on", "on", true},
		{"ordinary", "ordinary", "", "", false},
	})
	requireCountedTelephoneWrite(t, uri, false, "tel:"+input)
	for _, body := range []string{input, "+1212;M-Future"} {
		value := requireTelephoneURI(t, []byte(body))
		dst := make([]byte, len(body)+len("tel:")+10)
		if n, err := value.write(dst, true); n != 0 || err == nil {
			t.Fatalf("standard write with unknown mandatory parameter = (%d, %v)", n, err)
		}
	}
}

func TestTelephoneMatchNumberScopeAndFullParameterSet(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		want              bool
	}{
		{"global visual separators ignored", "+1-(212)", "+1212", true},
		{"different global numbers", "+1212", "+1213", false},
		{"different global and local interpretation", "+1212", "1212;phone-context=+1", false},
		{"local visual separators and case ignored", "A.f-*(#)9;phone-context=example.net", "af*#9;phone-context=example.net", true},
		{"significant local dial characters", "Af*#9;phone-context=example.net", "Af#9;phone-context=example.net", false},
		{"numeric context and extension normalize", "555-0123;ext=4-2;phone-context=+1-(212)", "5550123;ext=42;phone-context=+1212", true},
		{"numeric context differs", "555-0123;ext=4-2;phone-context=+1-(212)", "5550123;ext=42;phone-context=+1213", false},
		{"domain context case fold", "5550123;phone-context=EXAMPLE.NET", "5550123;phone-context=example.net", true},
		{"different domain context", "5550123;phone-context=example.net", "5550123;phone-context=other.example", false},
		{"extension value differs", "+1212;ext=4-2", "+1212;ext=4-3", false},
		{"extension presence differs", "+1212;ext=42", "+1212", false},
		{"subaddress case folds", "+1212;isub=AB-12", "+1212;isub=ab-12", true},
		{"subaddress keeps visual separators", "+1212;isub=AB-12", "+1212;isub=ab12", false},
		{"subaddress differs from extension", "+1212;isub=42", "+1212;ext=42", false},
		{"ordered extensions folded and compared as a set", "+1212;x=Blue;y=Red", "+1212;Y=red;X=blue", true},
		{"a missing extension prevents equality", "+1212;x=Blue;y=Red", "+1212;X=blue", false},
		{"a different extension value prevents equality", "+1212;x=Blue;y=Red", "+1212;Y=black;X=blue", false},
		{"bare parameter has a bare counterpart", "+1212;x", "+1212;X", true},
		{"bare parameter differs from explicit value", "+1212;x", "+1212;X=on", false},
		{"escaped extension values decode once", "+1212;x=a%3Fb", "+1212;X=A%3fB", true},
		{"decoded percent sequence is not decoded again", "+1212;x=%253B", "+1212;x=%3B", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := requireTelephoneURI(t, []byte(tc.left))
			b := requireTelephoneURI(t, []byte(tc.right))
			ab, ba := a.match(b), b.match(a)
			if ab != tc.want || ba != tc.want {
				t.Fatalf("match in both directions = (%t, %t), want %t", ab, ba, tc.want)
			}
		})
	}
}

func TestTelephoneNumberOrdering(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		sign int
	}{
		{"+1-(212)", "+1212", 0},
		{"a.(F)-9", "Af9", 0},
		{"+1212", "+1213", -1},
		{"+1213", "+1212", 1},
		{"12", "123", -1},
	} {
		if got := compareTelephoneNumber([]byte(tc.a), []byte(tc.b)); (got > 0) != (tc.sign > 0) || (got < 0) != (tc.sign < 0) {
			t.Errorf("compareTelephoneNumber(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.sign)
		}
	}
	if compareTelephoneNumber([]byte("+1212"), []byte("1212")) == 0 {
		t.Fatal("number comparison discarded the significant leading plus")
	}
}

func TestTelephoneCloneOwnsNumberAndComponents(t *testing.T) {
	const input = "555-0123;isub=AB%3B12;phone-context=+1-212;z=a%3Fb;y"
	const neighbor = "other"
	storage := []byte(input + neighbor)
	uri := requireTelephoneURI(t, storage[:len(input):len(input)])
	cloned := uri.clone()
	if cloned == nil || cloned == uri || !cloned.match(uri) {
		t.Fatal("cloned value changed subscriber identity or ownership")
	}
	uri = nil
	clear(storage[:len(input)])
	if string(storage[len(input):]) != neighbor {
		t.Fatal("source reuse changed adjacent storage")
	}

	if string(cloned.number) != "555-0123" {
		t.Fatalf("cloned subscriber changed to %q", cloned.number)
	}
	if string(cloned.isub.raw) != "AB%3B12" || string(cloned.isub.value) != "AB;12" ||
		string(cloned.context.raw) != "+1-212" || string(cloned.context.value) != "+1-212" {
		t.Fatal("cloned ISDN subaddress or context changed after source reuse")
	}
	if len(cloned.parameters) != 2 || string(cloned.parameters[0].name.value) != "z" ||
		string(cloned.parameters[0].value.raw) != "a%3Fb" || string(cloned.parameters[0].value.value) != "a?b" ||
		!cloned.parameters[0].hasValue || string(cloned.parameters[1].name.value) != "y" || cloned.parameters[1].hasValue {
		t.Fatal("cloned extensions changed after source reuse")
	}
	requireCountedTelephoneWrite(t, cloned, false, "tel:"+input)
	requireCountedTelephoneWrite(t, cloned, true, "tel:555-0123;isub=AB%3B12;phone-context=+1-212;y;z=a%3Fb")
}

func FuzzTelephoneURIExactCount(f *testing.F) {
	f.Add([]byte("+1-(212)-555-0123"))
	f.Add([]byte("555-0123;phone-context=+1-212;ext=4-2"))
	f.Add([]byte("A*#;phone-context=example.net;z=%00;Y"))
	f.Add([]byte("+1212;x=a%3Fb;y;m-test"))
	f.Add([]byte("+1212;x=%4"))
	f.Add([]byte("+1212;ext=42;isub=AB"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1024 {
			return
		}
		const neighbor = ";x=next\x00"
		exact := make([]byte, len(data))
		copy(exact, data)
		adjacent := append(bytes.Clone(data), neighbor...)
		exactURI, exactErr := parseTelephoneURI(exact)
		adjacentURI, adjacentErr := parseTelephoneURI(adjacent[:len(data)])
		if (exactErr == nil) != (adjacentErr == nil) ||
			!bytes.Equal(exact, data) || !bytes.Equal(adjacent[:len(data)], data) || string(adjacent[len(data):]) != neighbor {
			t.Fatal("counted parses disagreed or modified input storage")
		}
		if exactErr != nil {
			if exactURI != nil || adjacentURI != nil {
				t.Fatal("failed parse returned a partial telephone URI")
			}
			return
		}
		if exactURI == nil || adjacentURI == nil || !exactURI.match(adjacentURI) ||
			!bytes.Equal(exactURI.number, adjacentURI.number) || cap(exactURI.number) != len(exactURI.number) ||
			cap(adjacentURI.number) != len(adjacentURI.number) {
			t.Fatal("successful parses changed counted telephone components")
		}
		dst := make([]byte, len(data)*3+len("tel:"))
		n, err := exactURI.write(dst, false)
		if err != nil || n < len("tel:") || n > len(dst) || !bytes.HasPrefix(dst[:n], []byte("tel:")) {
			t.Fatalf("utility writer rejected a parsed URI or reported invalid bounds: (%d, %v)", n, err)
		}
		reparsed, err := parseTelephoneURI(dst[len("tel:"):n:n])
		if err != nil || reparsed == nil || !exactURI.match(reparsed) {
			t.Fatalf("utility output %q did not preserve parsed telephone identity: %v", dst[:n], err)
		}
	})
}

func requireTelephoneURI(t *testing.T, body []byte) *telephoneURI {
	t.Helper()
	uri, err := parseTelephoneURI(body)
	if err != nil || uri == nil {
		t.Fatalf("telephone parse of %q = (%+v, %v)", body, uri, err)
	}
	return uri
}

func requireCountedTelephoneWrite(t *testing.T, uri *telephoneURI, protocol bool, want string) {
	t.Helper()
	const guard = byte(0xB7)
	for _, spare := range []int{0, 7} {
		n := len(want) + spare
		backing := bytes.Repeat([]byte{guard}, n+2)
		dst := backing[1 : 1+n : 1+n]
		count, err := uri.write(dst, protocol)
		wantBacking := bytes.Repeat([]byte{guard}, n+2)
		copy(wantBacking[1:], want)
		if err != nil || count != len(want) || !bytes.Equal(backing, wantBacking) {
			t.Fatalf("write (%t, %d spare) = (%d, %v) into %q, want %q with intact guards", protocol, spare, count, err, backing, wantBacking)
		}
	}
	for _, limit := range []int{0, len(want) - 1} {
		backing := bytes.Repeat([]byte{guard}, len(want)+2)
		count, err := uri.write(backing[1:1+limit], protocol)
		if count != 0 || !errors.Is(err, io.ErrShortBuffer) {
			t.Fatalf("short write (%t, limit %d) = (%d, %v), want zero and ErrShortBuffer", protocol, limit, count, err)
		}
		if backing[0] != guard || !bytes.Equal(backing[1+limit:], bytes.Repeat([]byte{guard}, len(backing)-limit-1)) {
			t.Fatalf("short write with limit %d changed guards: %x", limit, backing)
		}
	}
}
