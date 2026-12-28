package invite

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestTrickleHeaderHelpersParseIndependentWireEvidence(t *testing.T) {
	options := trickleHelperOptions(36)
	wire := []byte("SIP/2.0 200 OK\r\n" +
		"k: " + strings.Join(options, ", ") + ",TrIcKlE-Ice\r\nRequire: timer\r\nAllow: INFO\r\n" +
		"Recv-Info: b;flag;label=\"quoted \\\" text, with; separators\";address=[2001:db8::1], A\r\n" +
		"rEcV-iNfO: a, A;version=1, trickle-ice\r\nRecv-Info:\r\nContent-Length: 0\r\n\r\n")
	message, err := sip.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseTrickleWire(message)
	clear(wire)
	want := InfoPackageSet{Present: true, Packages: []string{"A", "a", "b", "trickle-ice"}}
	if err != nil || !got.supported || got.required || got.peer != sipforge.CapabilitySupported || !sameRecvInfo(got.recv, want) {
		t.Fatalf("parsed evidence = %+v, %v; want supported and owned package set %+v", got, err, want)
	}

	for _, tc := range []struct {
		rows string
		want sipforge.CapabilitySupport
	}{
		{rows: "Require: timer\r\nAllow: INFO\r\nRecv-Info: trickle-ice\r\n", want: sipforge.CapabilityUnknown},
		{rows: "Supported:\r\nRecv-Info: trickle-ice\r\n", want: sipforge.CapabilityUnsupported},
		{rows: "Unsupported: trickle-ice\r\n", want: sipforge.CapabilityUnsupported},
		{rows: "Require: timer, TRICKLE-ICE\r\n", want: sipforge.CapabilitySupported},
	} {
		message := trickleHelperMessage(t, tc.rows)
		wire, err := parseTrickleWire(message)
		if err != nil || wire.peer != tc.want {
			t.Fatalf("support for %q = %+v, %v; want %v", tc.rows, wire, err, tc.want)
		}
	}
}

func TestTrickleHeaderHelpersRejectMalformedRecvInfo(t *testing.T) {
	for _, value := range []string{
		"package,",
		",package",
		"not a token",
		"package;extension=",
		"package;extension=\"unterminated, next",
		"package;extension=one;EXTENSION=two",
		"package;host=[2001::bad::1]",
		strings.Repeat("a", recvInfoSetBytes+1),
	} {
		message := trickleHelperMessage(t, "Recv-Info: "+value+"\r\n")
		if _, err := parseTrickleWire(message); !errors.Is(err, ErrInvalidTrickleICE) {
			t.Fatalf("accepted malformed Recv-Info of length %d: %v", len(value), err)
		}
	}
	for _, invalid := range []string{"invalid,", strings.Repeat("a", recvInfoSetBytes+1)} {
		malformed := trickleHelperMessage(t, "Recv-Info: "+invalid+"\r\nRequire: TRICKLE-ICE\r\n")
		wire, err := parseTrickleWire(malformed)
		if !errors.Is(err, ErrInvalidTrickleICE) || !wire.required || wire.peer != sipforge.CapabilitySupported || wire.recv.Present {
			t.Fatalf("malformed package announcement affected SIP option evidence: %+v, %v", wire, err)
		}
	}
	if _, err := normalizeRecvInfo([]string{"valid", "spaced package"}); !errors.Is(err, ErrInvalidTrickleICE) {
		t.Fatalf("configuration accepted an invalid package: %v", err)
	}
}

func TestTrickleHeaderHelpersWriteCanonicalRecvInfo(t *testing.T) {
	message := trickleHelperMessage(t, "Recv-Info: Old\r\nRecv-Info: other\r\nX-Keep: unchanged\r\n")
	set, err := normalizeRecvInfo([]string{"Trickle-ICE", "trickle-ice", "meter", "meter"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		packages InfoPackageSet
		present  bool
		want     []string
	}{
		{packages: set, present: true, want: []string{"Trickle-ICE", "meter", "trickle-ice"}},
		{packages: InfoPackageSet{Present: true}, present: true, want: []string{}},
		{packages: InfoPackageSet{}, present: false},
	}
	for _, tc := range cases {
		if err := writeRecvInfo(message, tc.packages); err != nil {
			t.Fatal(err)
		}
		decoded := trickleHelperWire(t, message)
		_, _, present := decoded.FindHeaderByName([]byte("Recv-Info"), nil, 0)
		wire, err := parseTrickleWire(decoded)
		if err != nil || present != tc.present || wire.recv.Present != tc.present || !slices.Equal(wire.recv.Packages, tc.want) {
			t.Fatalf("rewritten Recv-Info = %+v, on wire %t, %v; want presence %t and %q", wire.recv, present, err, tc.present, tc.want)
		}
		if _, row, _ := decoded.FindHeaderByName([]byte("X-Keep"), nil, 0); string(row.Value()) != "unchanged" {
			t.Fatal("rewriting Recv-Info changed unrelated row")
		}
	}
}

func FuzzRecvInfoPackageSet(f *testing.F) {
	for _, row := range []string{"", "trickle-ice", "b;a=\"quoted, parameter\", A, b", "a;host=[2001:db8::1]", "broken,"} {
		f.Add(row)
	}
	f.Fuzz(func(t *testing.T, row string) {
		if len(row) > recvInfoSetBytes {
			return
		}
		names := make(map[string]struct{})
		if !parseRecvInfoRow([]byte(row), names) {
			return
		}
		want, err := canonicalRecvInfo(names)
		if err != nil {
			return
		}
		message := trickleHelperMessage(t, "")
		if err := writeRecvInfo(message, want); err != nil {
			t.Fatal(err)
		}
		actual, err := parseTrickleWire(trickleHelperWire(t, message))
		if err != nil || !sameRecvInfo(actual.recv, want) {
			t.Fatalf("canonical round trip = %+v, %v; want %+v", actual.recv, err, want)
		}
	})
}

func TestTrickleOptionHelperPreservesOversizedTypedWireRows(t *testing.T) {
	options := trickleHelperOptions(36)
	message := trickleHelperMessage(t, "k: "+strings.Join(options, ", ")+", TRICKLE-ICE\r\n"+
		"Supported: timer, trickle-ice\r\nRequire: 100rel\r\n")
	for _, enabled := range []bool{true, false} {
		if err := setTrickleOption(message, sip.HeaderSupported, enabled); err != nil {
			t.Fatal(err)
		}
		decoded := trickleHelperWire(t, message)
		var got []string
		for i := range decoded.HeaderCount() {
			row, _ := decoded.HeaderAt(i)
			if row.Type() == sip.HeaderSupported {
				values, _ := row.ListValues()
				for _, value := range values {
					got = append(got, string(value))
				}
			}
		}
		want := append(slices.Clone(options), "timer")
		if enabled {
			want = append(want, trickleOption)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("enabled=%t: wire Supported = %q; want %q", enabled, got, want)
		}
		if _, row, _ := decoded.FindHeaderByType(sip.HeaderRequire, 0); string(row.Value()) != "100rel" {
			t.Fatal("rewriting Supported disturbed Require")
		}
	}
}

func TestTrickleDescriptionHelperPreservesMediaAndAppliesPlaceholders(t *testing.T) {
	const credentials = "a=ice-ufrag:Base\r\na=ice-pwd:ExampleICEPasswordForTrickle01\r\n"
	const candidate = "11 1 UDP 2113937151 192.0.2.41 5006 typ host generation 0"
	description := iceInspectionDocument(t,
		"a=ice-options:ice2\r\na=ice-options:extension\r\n"+
			"m=audio 5004 RTP/AVP 0\r\na=mid:first\r\n"+credentials+"a=rtcp:5005 IN IP4 192.0.2.41\r\na=rtcp-mux\r\n"+
			"m=audio 5006 RTP/AVP 0\r\na=mid:second\r\n"+credentials+"a=rtcp:5007\r\na=candidate:"+candidate+"\r\na=end-of-candidates\r\n"+
			"m=audio 5008 RTP/AVP 0\r\na=mid:ordinary\r\na=rtcp:5009\r\n",
	)
	original, err := description.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareTrickleICE(description, TrickleICEFull)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := InspectICE(prepared)
	if err != nil {
		t.Fatal(err)
	}
	first, second, ordinary := prepared.MediaDescriptions[0], prepared.MediaDescriptions[1], prepared.MediaDescriptions[2]
	if first.MediaName.Port.Value != 9 || second.MediaName.Port.Value != 5006 || ordinary.MediaName.Port.Value != 5008 {
		t.Fatalf("unexpected media ports: %v, %v, %v", first.MediaName.Port, second.MediaName.Port, ordinary.MediaName.Port)
	}
	if _, exists := first.Attribute("rtcp"); exists {
		t.Fatal("full trickle placeholder advertised an RTCP destination")
	}
	if _, exists := first.Attribute("rtcp-mux"); !exists || sections[0].Mismatch {
		t.Fatal("placeholder lost RTCP multiplexing or acquired ice-mismatch")
	}
	if rtcp, _ := second.Attribute("rtcp"); rtcp != "5007" || !sections[1].EndOfCandidates ||
		!slices.Equal(sections[1].Candidates, []string{candidate}) {
		t.Fatal("candidate-bearing media changed")
	}
	if rtcp, _ := ordinary.Attribute("rtcp"); rtcp != "5009" || sections[2].Enabled() {
		t.Fatal("non-ICE media changed")
	}
	if prepared.ConnectionInformation == nil || prepared.ConnectionInformation.Address.Address != "192.0.2.41" {
		t.Fatal("connection address changed")
	}
	if len(prepared.Attributes) != 2 || prepared.Attributes[0].Value != "ice2 trickle" || prepared.Attributes[1].Value != "extension" {
		t.Fatalf("ICE option rows changed unexpectedly: %v", prepared.Attributes)
	}
	if _, err := PrepareTrickleICE(description, TrickleICEHalf); !errors.Is(err, ErrInvalidTrickleICE) {
		t.Fatalf("half trickle accepted candidate-less active ICE: %v", err)
	}
	prepared.Attributes[0].Value = "edited"
	wire, err := description.Marshal()
	if err != nil || !bytes.Equal(wire, original) {
		t.Fatalf("Trickle ICE preparation changed the source: %v", err)
	}
}

func trickleHelperOptions(n int) []string {
	options := make([]string, n)
	for i := range options {
		options[i] = fmt.Sprintf("extension-%d", i)
	}
	return options
}

func trickleHelperMessage(t *testing.T, headers string) *sip.Message {
	t.Helper()
	message, err := sip.Parse([]byte("SIP/2.0 200 OK\r\n" + headers + "Content-Length: 0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func trickleHelperWire(t *testing.T, message *sip.Message) *sip.Message {
	t.Helper()
	size, err := message.RequiredCapacity()
	if err != nil {
		t.Fatal(err)
	}
	wire := make([]byte, size)
	n, err := message.WriteToBuffer(wire)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := sip.Parse(wire[:n])
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}
