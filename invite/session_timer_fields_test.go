package invite

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionTimerFieldsParse(t *testing.T) {
	maximum := time.Duration(math.MaxUint32) * time.Second
	tests := []struct {
		name, rows string
		want       timerFields
	}{
		{name: "absent", rows: "Max-Forwards: 70\r\n"},
		{name: "advertisement only", rows: "k: 100rel, TiMeR\r\nRequire: path\r\n", want: timerFields{supported: true}},
		{name: "required only", rows: "Supported: 100rel\r\nRequire: path, TIMER\r\n", want: timerFields{required: true}},
		{name: "lookalike token", rows: "k: session-timer\r\nRequire: timer-extra\r\n"},
		{
			name: "compact with generic parameters",
			rows: "X: 000120 ; foo = \"semi; escaped \\\" text\";flag ; duration=fast; target=[2001:db8::1]; rEfReShEr = UAc\r\n" +
				"mIn-Se: 90; iface = edge.example.test; empty=\"\"\r\n",
			want: timerFields{interval: 120 * time.Second, minimum: 90 * time.Second, refresher: SessionRefresherRequester},
		},
		{
			name: "maximum delta-seconds",
			rows: "Session-Expires: 4294967295;refresher=UAS\r\nMin-SE: 4294967295\r\n",
			want: timerFields{interval: maximum, minimum: maximum, refresher: SessionRefresherResponder},
		},
		{name: "open role and absent minimum", rows: "Session-Expires: 90\r\n", want: timerFields{interval: 90 * time.Second}},
		{name: "positive proposal below the floor", rows: "Session-Expires: 89\r\n", want: timerFields{interval: 89 * time.Second}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTimerFields(timerTestMessage(t, tc.rows))
			if err != nil || got != tc.want {
				t.Fatalf("parse = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSessionTimerFieldsRejectsInvalid(t *testing.T) {
	tests := []struct {
		name, rows string
	}{
		{"duplicate long and compact", "Session-Expires: 180\r\nx: 180\r\n"},
		{"duplicate compact", "x: 180\r\nX: 180\r\n"},
		{"duplicate minimum", "Min-SE: 90\r\nmIn-sE: 90\r\n"},
		{"empty minimum", "Min-SE:\r\n"},
		{"minimum below 90", "Min-SE: 89\r\n"},
		{"zero interval", "Session-Expires: 0\r\n"},
		{"interval overflow", "x: 4294967296\r\n"},
		{"minimum overflow", "Min-SE: 4294967296\r\n"},
		{"signed seconds", "x: +90\r\n"},
		{"fractional seconds", "x: 90.0\r\n"},
		{"nondecimal seconds", "Min-SE: 0x90\r\n"},
		{"embedded separator", "x: 9_0\r\n"},
		{"multiple comma values", "x: 90, 90\r\n"},
		{"duplicate role", "x: 90;refresher=uas;REFRESHER=uac\r\n"},
		{"valueless role", "x: 90;refresher\r\n"},
		{"quoted role", "x: 90;refresher=\"uas\"\r\n"},
		{"unknown role", "x: 90;refresher=server\r\n"},
		{"duplicate generic parameter", "Min-SE: 90;ext=one;EXT=two\r\n"},
		{"empty extension", "x: 90;extension=\r\n"},
		{"extra token", "x: 90;extension=foo bar\r\n"},
		{"unterminated quoted value", "x: 90;extension=\"semicolon;role\r\n"},
		{"trailing separator", "x: 90;foo=bar;\r\n"},
		{"invalid host", "x: 90;host=[2001::bad::1]\r\n"},
		{"empty generic param", "Min-SE: 90; ;foo=bar\r\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTimerFields(timerTestMessage(t, tc.rows))
			if !errors.Is(err, ErrInvalidSessionTimer) || got != (timerFields{}) {
				t.Fatalf("invalid input parsed as %+v, %v", got, err)
			}
		})
	}
}

func TestSessionTimerFieldsNormalizeWithoutRemovingOtherOptions(t *testing.T) {
	message := timerTestMessage(t, "x: 180\r\nSession-Expires: 300\r\nmin-se: 120\r\n"+
		"k: 100rel, TIMER\r\nRequire: timer, path\r\nSupported: outbound\r\nRequire: TiMeR\r\nX-Trace: keep\r\n")
	generic, err := sip.NewGenericHeader([]byte("K"), []byte("timer, update-hint"))
	if err != nil {
		t.Fatal(err)
	}
	if err := message.AppendHeader(generic); err != nil {
		t.Fatal(err)
	}
	fields := timerFields{supported: true, required: true, minimum: 90 * time.Second, interval: 180 * time.Second, refresher: SessionRefresherResponder}
	if err := writeTimerFields(message, fields); err != nil {
		t.Fatal(err)
	}
	if got, err := parseTimerFields(message); err != nil || got != fields {
		t.Fatalf("rewritten fields = %+v, %v; want %+v", got, err, fields)
	}
	assertTimerHeaderRows(t, message, []string{
		"k: 100rel", "Require: path", "Supported: outbound", "X-Trace: keep", "K: update-hint",
		"Supported: timer", "Require: timer", "Min-SE: 90", "Session-Expires: 180;refresher=uas",
	})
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
	if got, err := parseTimerFields(decoded); err != nil || got != fields {
		t.Fatalf("wire fields = %+v, %v; want %+v", got, err, fields)
	}
	if err := writeTimerFields(message, fields); err != nil {
		t.Fatal(err)
	}
	assertTimerHeaderRows(t, message, []string{
		"k: 100rel", "Require: path", "Supported: outbound", "X-Trace: keep", "K: update-hint",
		"Supported: timer", "Require: timer", "Min-SE: 90", "Session-Expires: 180;refresher=uas",
	})
	if err := writeTimerFields(message, timerFields{}); err != nil {
		t.Fatal(err)
	}
	assertTimerHeaderRows(t, message, []string{
		"k: 100rel", "Require: path", "Supported: outbound", "X-Trace: keep", "K: update-hint",
	})
}

func TestSessionTimerFieldsPreservesFullOptionLists(t *testing.T) {
	entries := make([]string, 36)
	for i := range entries {
		entries[i] = fmt.Sprintf("extension-%d", i)
	}
	others := strings.Join(entries, ", ")
	message := timerTestMessage(t, "Supported: "+others+", timer\r\n")
	got, err := parseTimerFields(message)
	if err != nil || !got.supported {
		t.Fatalf("timer beyond typed list storage = %+v, %v", got, err)
	}
	if err := writeTimerFields(message, timerFields{}); err != nil {
		t.Fatal(err)
	}
	assertTimerHeaderRows(t, message, []string{"Supported: " + others})
}

func TestSessionTimerFieldsInvalidWritesDoNotChangeMessage(t *testing.T) {
	message := timerTestMessage(t, "Supported: path, timer\r\nx: 90\r\n")
	tests := []timerFields{
		{minimum: 89 * time.Second},
		{minimum: 90*time.Second + time.Millisecond},
		{interval: -time.Second},
		{interval: 89 * time.Second},
		{interval: (time.Duration(math.MaxUint32) + 1) * time.Second},
		{refresher: SessionRefresherResponder},
		{interval: 90 * time.Second, refresher: SessionRefresher(255)},
	}
	for _, fields := range tests {
		if err := writeTimerFields(message, fields); !errors.Is(err, ErrInvalidSessionTimer) {
			t.Fatalf("write invalid fields %+v: %v", fields, err)
		}
		assertTimerHeaderRows(t, message, []string{"Supported: path, timer", "x: 90"})
	}
}

func timerTestMessage(t *testing.T, rows string) *sip.Message {
	t.Helper()
	m, err := sip.Parse([]byte("SIP/2.0 200 OK\r\n" + rows + "Content-Length: 0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func assertTimerHeaderRows(t *testing.T, message *sip.Message, want []string) {
	t.Helper()
	var got []string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if bytes.EqualFold(row.WireName(), []byte("Content-Length")) {
			continue
		}
		got = append(got, fmt.Sprintf("%s: %s", row.WireName(), row.Value()))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q; want %q", got, want)
	}
}

func FuzzSessionTimerFieldValue(f *testing.F) {
	for _, value := range []string{"90", "120;refresher=uac", "180;target=\"host;name\";refresher=uas", "4294967296", "\x00"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 1024 {
			t.Skip()
		}
		interval, refresher, ok := parseTimerInterval([]byte(value), true)
		if !ok {
			return
		}
		message := timerTestMessage(t, "")
		want := timerFields{interval: interval, refresher: refresher}
		err := writeTimerFields(message, want)
		if interval < defaultTimerMinimum {
			if !errors.Is(err, ErrInvalidSessionTimer) {
				t.Fatalf("wrote proposal below the local floor %+v: %v", want, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("write parsed timer fields %+v: %v", want, err)
		}
		if got, err := parseTimerFields(message); err != nil || got != want {
			t.Fatalf("round trip = %+v, %v; want %+v", got, err, want)
		}
	})
}
