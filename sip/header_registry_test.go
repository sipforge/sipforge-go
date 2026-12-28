package sip_test

import (
	"errors"
	"strconv"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func configuredHeaderTestParser(t *testing.T, registrations []sip.HeaderParserRegistration, diagnostic func(*sip.ParseError)) *sip.Parser {
	t.Helper()
	r, err := sip.NewHeaderRegistry(registrations)
	if err != nil || r == nil {
		t.Fatalf("NewHeaderRegistry = %v, %v", r, err)
	}
	return sip.NewParser(sip.ParserOptions{HeaderRegistry: r, Diagnostic: diagnostic})
}

func expectRegisteredHeader(t *testing.T, h sip.Header, name, wire, value string) {
	t.Helper()
	if h.Type() != sip.HeaderGeneric || string(h.Name()) != name || string(h.WireName()) != wire || string(h.Value()) != value {
		t.Fatalf("registered header = %q: %q, wire %q, type %v; want %q: %q, wire %q",
			h.Name(), h.Value(), h.WireName(), h.Type(), name, value, wire)
	}
}

func TestHeaderRegistryFrozenAliasDispatchAcrossEntryPoints(t *testing.T) {
	var seen [][]byte
	parseCount := func(v []byte) (sip.Header, int, error) {
		if cap(v) != len(v) {
			t.Errorf("registered callback received %d bytes with capacity %d", len(v), cap(v))
		}
		seen = append(seen, v)
		count, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return sip.Header{}, 0, err
		}
		h, err := sip.NewGenericUintHeader([]byte("X-Callback-Returned"), count)
		return h, len(v), err
	}
	registrations := []sip.HeaderParserRegistration{
		{Name: "X-Example-Count", Alias: "xc", Parse: parseCount},
		{Name: "X-Example-Mode", Parse: func(v []byte) (sip.Header, int, error) {
			h, err := sip.NewGenericHeader([]byte("X-Result"), v)
			return h, len(v), err
		}},
	}
	parser := configuredHeaderTestParser(t, registrations, nil)
	clear(registrations)
	for _, name := range []string{"x-example-count", "XC"} {
		t.Run(name, func(t *testing.T) {
			const prefix = " \t"
			const standalone = prefix + "0017\r\n"
			input := []byte(standalone + "X-Following: next\r\n")
			seen = nil
			h, consumed, err := parser.ParseHeaderValue([]byte(name), input)
			if err != nil || consumed != len(standalone) || len(seen) != 1 || string(seen[0]) != "0017" ||
				&seen[0][0] != &input[len(prefix)] || string(input) != standalone+"X-Following: next\r\n" {
				t.Fatalf("registered standalone parse: consumed %d, error %v, borrowed values %q", consumed, err, seen)
			}
			expectRegisteredHeader(t, h, "X-Example-Count", name, "17")

			seen = nil
			rows, err := parser.ParseHeaderList(nil, []byte(name+": 0018&X-Following: present"), sip.HeaderListOptions{})
			if err != nil || len(rows) != 2 || len(seen) != 1 || string(seen[0]) != "0018" ||
				string(rows[1].Name()) != "X-Following" || string(rows[1].Value()) != "present" {
				t.Fatalf("custom ampersand list = %v, error %v, received values %q", rows, err, seen)
			}
			expectRegisteredHeader(t, rows[0], "X-Example-Count", name, "18")

			seen = nil
			m, err := parser.Parse([]byte(frameTestStart+name+": 0019\r\n\r\n"), nil)
			if err != nil || m.HeaderCount() != 1 || len(seen) != 1 || string(seen[0]) != "0019" {
				t.Fatalf("registered full-message parse: error %v, observed values %q", err, seen)
			}
			h, _ = m.HeaderAt(0)
			expectRegisteredHeader(t, h, "X-Example-Count", name, "19")
		})
	}
	noAlias, n, err := parser.ParseHeaderValue([]byte("x-example-mode"), []byte("chosen"))
	if err != nil || n != len("chosen") {
		t.Fatalf("full name without alias returned %d, %v", n, err)
	}
	expectRegisteredHeader(t, noAlias, "X-Example-Mode", "x-example-mode", "chosen")

	const quoted = "\"one&X-Inner: literal\""
	rows, err := parser.ParseHeaderList(nil, []byte("X-Example-Mode: "+quoted+"&X-Next: real"), sip.HeaderListOptions{})
	if err != nil || len(rows) != 2 || string(rows[1].Name()) != "X-Next" {
		t.Fatalf("custom separator split quoted data or ignored real row: %v, %v", rows, err)
	}
	expectRegisteredHeader(t, rows[0], "X-Example-Mode", "X-Example-Mode", quoted)

	defaultHeader, _, err := sip.ParseHeaderValue([]byte("XC"), []byte("0017"))
	if err != nil {
		t.Fatal(err)
	}
	expectRegisteredHeader(t, defaultHeader, "XC", "XC", "0017")
}

func TestHeaderRegistryRejectsInvalidConfigurations(t *testing.T) {
	parse := func(v []byte) (sip.Header, int, error) {
		h, err := sip.NewGenericHeader([]byte("X-Result"), v)
		return h, len(v), err
	}
	reg := func(name, alias string) sip.HeaderParserRegistration {
		return sip.HeaderParserRegistration{Name: name, Alias: alias, Parse: parse}
	}
	for _, tt := range []struct {
		name string
		regs []sip.HeaderParserRegistration
	}{
		{"missing callback", []sip.HeaderParserRegistration{{Name: "X-Custom"}}},
		{"missing name", []sip.HeaderParserRegistration{reg("", "xc")}},
		{"malformed name", []sip.HeaderParserRegistration{reg("X Custom", "xc")}},
		{"malformed alias", []sip.HeaderParserRegistration{reg("X-Custom", "x:")}},
		{"full names equal", []sip.HeaderParserRegistration{reg("X-Custom", ""), reg("x-custom", "")}},
		{"name and own alias equal", []sip.HeaderParserRegistration{reg("X-Custom", "x-custom")}},
		{"name and foreign alias equal", []sip.HeaderParserRegistration{reg("X-Custom", ""), reg("X-Other", "x-CUSTOM")}},
		{"aliases equal", []sip.HeaderParserRegistration{reg("X-Custom", "XC"), reg("X-Other", "xc")}},
		{"built-in full name", []sip.HeaderParserRegistration{reg("vIa", "xc")}},
		{"built-in name in custom alias", []sip.HeaderParserRegistration{reg("X-Custom", "SUPPORTED")}},
		{"built-in compact name", []sip.HeaderParserRegistration{reg("C", "xc")}},
		{"built-in compact alias", []sip.HeaderParserRegistration{reg("X-Custom", "l")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if registry, err := sip.NewHeaderRegistry(tt.regs); err == nil || registry != nil {
				t.Fatalf("NewHeaderRegistry = %v, %v; want rejected configuration", registry, err)
			}
		})
	}

	registry, err := sip.NewHeaderRegistry([]sip.HeaderParserRegistration{reg("X-Custom", "xc")})
	if err != nil {
		t.Fatal(err)
	}
	p := sip.NewParser(sip.ParserOptions{HeaderRegistry: registry})
	replacement, err := sip.NewHeaderRegistry([]sip.HeaderParserRegistration{reg("X-Other", "xc")})
	if err != nil {
		t.Fatal(err)
	}
	*registry = *replacement
	h, _, err := p.ParseHeaderValue([]byte("XC"), []byte("selected"))
	if err != nil {
		t.Fatal(err)
	}
	expectRegisteredHeader(t, h, "X-Custom", "XC", "selected")
	other := sip.NewParser(sip.ParserOptions{HeaderRegistry: registry})
	h, _, err = other.ParseHeaderValue([]byte("XC"), []byte("selected"))
	if err != nil {
		t.Fatal(err)
	}
	expectRegisteredHeader(t, h, "X-Other", "XC", "selected")
}

func TestHeaderRegistryMalformedUnconsumedValueRecovery(t *testing.T) {
	badNumber := errors.New("custom parser rejected the number")
	var diagnostics []*sip.ParseError
	collect := func(err *sip.ParseError) { diagnostics = append(diagnostics, err) }
	parser := configuredHeaderTestParser(t, []sip.HeaderParserRegistration{{
		Name: "X-Example-Count", Alias: "xc",
		Parse: func(v []byte) (sip.Header, int, error) {
			h, err := sip.NewGenericHeader([]byte("X-Result"), v)
			if err != nil {
				return sip.Header{}, 0, err
			}
			switch string(v) {
			case "many":
				return h, len(v), badNumber
			case "partial":
				return h, len(v) - 1, nil
			case "excess":
				return h, len(v) + 1, nil
			case "negative":
				return h, -1, nil
			case "empty-result":
				return sip.Header{}, len(v), nil
			case "typed-result":
				typed, _, err := sip.ParseHeaderValue([]byte("CSeq"), []byte("4 OPTIONS"))
				return typed, len(v), err
			default:
				return h, len(v), nil
			}
		},
	}}, collect)
	for _, value := range []string{"many", "partial", "excess", "negative", "empty-result", "typed-result"} {
		t.Run(value, func(t *testing.T) {
			h, _, err := parser.ParseHeaderValue([]byte("XC"), []byte(value))
			if err == nil || h.Type() != sip.HeaderInvalid || value == "many" && !errors.Is(err, badNumber) {
				t.Fatalf("custom standalone %q returned header type %v and error %v", value, h.Type(), err)
			}
		})
	}

	assertDiagnostics := func(t *testing.T, firstLine int) {
		t.Helper()
		if len(diagnostics) != 2 {
			t.Fatalf("custom error diagnostics = %v; want two rows", diagnostics)
		}
		for i, name := range []string{"XC", "X-Example-Count"} {
			d := diagnostics[i]
			if d.Kind != sip.ParseSyntax || d.Section != sip.ParseHeader || d.Header != name || d.Line != firstLine+i || d.Cause == nil {
				t.Fatalf("diagnostic %d = %+v (%#v)", i, d, d)
			}
		}
		if !errors.Is(diagnostics[0], badNumber) {
			t.Fatalf("diagnostic lost callback cause: %v", diagnostics[0])
		}
	}
	const fields = "X-Before: first\r\nXC: many\r\nX-Example-Count: partial\r\nX-After: last\r\n"
	diagnostics = nil
	messageInput := []byte(frameTestStart + fields + "\r\n")
	m, err := parser.Parse(messageInput, nil)
	if err != nil || m.HeaderCount() != 2 {
		t.Fatalf("recovering message parse = %d fields, %v", m.HeaderCount(), err)
	}
	for i, name := range []string{"X-Before", "X-After"} {
		h, _ := m.HeaderAt(i)
		if string(h.Name()) != name {
			t.Fatalf("recovered field %d = %q; want %q", i, h.Name(), name)
		}
	}
	clear(messageInput)
	assertDiagnostics(t, 3)

	diagnostics = nil
	rows, err := parser.ParseHeaderList(nil, []byte(fields), sip.HeaderListOptions{Diagnostic: collect})
	if err != nil || len(rows) != 2 || string(rows[0].Name()) != "X-Before" || string(rows[1].Name()) != "X-After" {
		t.Fatalf("recovering list parse = %+v, %v", rows, err)
	}
	assertDiagnostics(t, 2)

	diagnostics = nil
	prior, err := sip.NewGenericHeader([]byte("X-Prior"), []byte("kept"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err = parser.ParseHeaderList([]sip.Header{prior}, []byte(fields), sip.HeaderListOptions{StopOnError: true, Diagnostic: collect})
	var d *sip.ParseError
	if !errors.Is(err, badNumber) || !errors.As(err, &d) || d.Header != "XC" || len(diagnostics) != 1 || diagnostics[0] != d ||
		len(rows) != 2 || string(rows[0].Name()) != "X-Prior" || string(rows[1].Name()) != "X-Before" {
		t.Fatalf("stop-on-error list parse = %+v, %v, diagnostics %v", rows, err, diagnostics)
	}

	diagnostics = nil
	rows, err = parser.ParseHeaderList(nil, []byte("XC: partial&X-After: kept"), sip.HeaderListOptions{})
	if err != nil || len(rows) != 1 || string(rows[0].Name()) != "X-After" {
		t.Fatalf("recovery from malformed ampersand field = %+v, %v", rows, err)
	}
}

func TestHeaderRegistryWarmParserDoesNotAllocateForOrdinaryRows(t *testing.T) {
	parse := func(v []byte) (sip.Header, int, error) {
		t.Error("an unmatched registry entry handled a normal SIP field")
		return sip.Header{}, 0, errors.New("unexpected custom dispatch")
	}
	for _, tt := range []struct {
		name   string
		parser *sip.Parser
	}{
		{"default", &sip.Parser{}},
		{"unmatched custom registry", configuredHeaderTestParser(t, []sip.HeaderParserRegistration{{Name: "X-Custom", Alias: "xc", Parse: parse}}, nil)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := []byte(benchmarkOptionsEnvelope)
			var scratch sip.Scratch
			m, err := tt.parser.Parse(input, &scratch)
			if err != nil || m.HeaderCount() == 0 {
				t.Fatalf("warm initializer = %d fields, %v", m.HeaderCount(), err)
			}
			wantHeaders := m.HeaderCount()
			allocations := testing.AllocsPerRun(100, func() {
				got, err := tt.parser.Parse(input, &scratch)
				if err != nil || got.HeaderCount() != wantHeaders || !got.IsRequest() {
					t.Fatalf("warm parse changed: %d fields, %v", got.HeaderCount(), err)
				}
			})
			if allocations != 0 {
				t.Fatalf("warm ordinary envelope allocates %.2f times per parse", allocations)
			}
		})
	}
}
