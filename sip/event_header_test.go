package sip_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func FuzzSIPEventFieldValue(f *testing.F) {
	f.Add(byte(0), `Presence.Dialog;id=One;hint="value,with;separators"`)
	f.Add(byte(1), `active;expires=0;Retry-After=0;extension`)
	f.Add(byte(2), `presence, dialog.winfo`)
	f.Add(byte(0), `..bad;id=`)
	f.Fuzz(func(t *testing.T, kind byte, value string) {
		if len(value) > 4096 {
			return
		}
		names := [...]string{"o", "Subscription-State", "u"}
		header, consumed, err := sip.ParseHeaderValue([]byte(names[kind%3]), []byte(value))
		if err != nil || consumed != len(value) {
			return
		}
		first, second := make([]byte, len(value)*2+128), make([]byte, len(value)*2+128)
		n, err := header.Clone().WriteToBuffer(first)
		if err != nil {
			t.Fatal(err)
		}
		name, body, ok := bytes.Cut(first[:n], []byte(":"))
		if !ok {
			t.Fatal("event field omitted its delimiter")
		}
		decoded, _, err := sip.ParseHeaderValue(name, body)
		if err != nil || decoded.Type() != header.Type() {
			t.Fatalf("reparse of %q changed type or failed: %v", first[:n], err)
		}
		m, err := decoded.WriteToBuffer(second)
		if err != nil || !bytes.Equal(first[:n], second[:m]) {
			t.Fatalf("event field changed on second encoding: %q, %q, %v", first[:n], second[:m], err)
		}
	})
}

func TestEventHeaderCloneAndProfiles(t *testing.T) {
	alias := []byte("O")
	raw := []byte(`Presence.WInfo;Flag;ID=Exact123;Name="a;b,c"`)
	row, consumed, err := sip.ParseHeaderValue(alias, raw)
	if err != nil || consumed != len(raw) || row.Type() != sip.HeaderEvent || string(row.WireName()) != "O" {
		t.Fatalf("parse compact Event = %v, %d, %v", row.Type(), consumed, err)
	}
	snapshot, ok := row.Event()
	if !ok || string(snapshot.Name) != "Presence.WInfo" || string(snapshot.ID) != "Exact123" ||
		len(snapshot.Parameters) != 2 || string(snapshot.Parameters[0].Name) != "Flag" ||
		snapshot.Parameters[0].HasValue || string(snapshot.Parameters[1].Name) != "Name" ||
		!snapshot.Parameters[1].HasValue || string(snapshot.Parameters[1].Value) != `"a;b,c"` {
		t.Fatalf("wrong Event snapshot: %+v", snapshot)
	}
	cloned := row.Clone()
	clear(alias)
	clear(raw)
	expectEntityHeaderProfile(t, cloned, sip.HeaderWriteOptions{},
		`Event: Presence.WInfo;Flag;ID=Exact123;Name="a;b,c"`)
	expectEntityHeaderProfile(t, cloned, sip.HeaderWriteOptions{CompactNames: true},
		`o: Presence.WInfo;Flag;ID=Exact123;Name="a;b,c"`)
	constructed, err := sip.NewEventHeader(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	clear(snapshot.Name)
	clear(snapshot.ID)
	clear(snapshot.Parameters[1].Value)
	expectEntityHeaderProfile(t, constructed, sip.HeaderWriteOptions{},
		`Event: Presence.WInfo;id=Exact123;Flag;Name="a;b,c"`)
}

func TestSubscriptionStateExplicitZeroAndOmission(t *testing.T) {
	row := routingHeader(t, "Subscription-State", `Terminated;Reason=Probation;expires=0;Retry-After=0;Ext="still here";flag`)
	clone := row.Clone()
	got, ok := clone.SubscriptionState()
	if !ok || string(got.State) != "Terminated" || string(got.Reason) != "Probation" ||
		!got.HasExpires || got.Expires != 0 || !got.HasRetryAfter || got.RetryAfter != 0 ||
		len(got.Parameters) != 2 || string(got.Parameters[0].Name) != "Ext" ||
		string(got.Parameters[0].Value) != `"still here"` || got.Parameters[1].HasValue {
		t.Fatalf("wrong Subscription-State snapshot: %+v", got)
	}
	expectEntityHeaderProfile(t, clone, sip.HeaderWriteOptions{CompactNames: true},
		`Subscription-State: Terminated;Reason=Probation;expires=0;Retry-After=0;Ext="still here";flag`)
	constructed, err := sip.NewSubscriptionStateHeader(got)
	if err != nil {
		t.Fatal(err)
	}
	clear(got.State)
	clear(got.Reason)
	clear(got.Parameters[0].Value)
	expectEntityHeaderProfile(t, constructed, sip.HeaderWriteOptions{},
		`Subscription-State: Terminated;reason=Probation;expires=0;retry-after=0;Ext="still here";flag`)
	omitted, ok := routingHeader(t, "Subscription-State", "active").SubscriptionState()
	if !ok || omitted.HasExpires || omitted.HasRetryAfter || omitted.Reason != nil || len(omitted.Parameters) != 0 {
		t.Fatalf("omitted state has synthetic fields: %+v", omitted)
	}
}

func TestAllowEventsRetainsCompleteOrderedList(t *testing.T) {
	var values [][]byte
	var names []string
	for i := range 40 {
		token := fmt.Sprintf("Event-%d.Template", i)
		values = append(values, []byte(token))
		names = append(names, token)
	}
	raw := []byte(strings.Join(names, ","))
	parsed, _, err := sip.ParseHeaderValue([]byte("u"), raw)
	if err != nil {
		t.Fatal(err)
	}
	constructed, err := sip.NewAllowEventsHeader(values...)
	if err != nil {
		t.Fatal(err)
	}
	parsed = parsed.Clone()
	clear(raw)
	clear(values[0])
	for _, row := range []sip.Header{parsed, constructed} {
		expectEntityList(t, row, sip.HeaderAllowEvents, names)
		expectEntityHeaderProfile(t, row, sip.HeaderWriteOptions{CompactNames: true}, "u: "+strings.Join(names, ", "))
	}
}

func TestEventHeadersInSIPEnvelopeAndCompactRoundTrip(t *testing.T) {
	const start = "NOTIFY sip:b@example.net SIP/2.0\r\n"
	const input = start +
		"o: Presence;id=CaseSensitive;flag\r\n" +
		"Subscription-State: active;expires=0\r\n" +
		"u: presence, dialog;value=invalid\r\n" +
		"Allow-Events: Presence, dialog\r\n" +
		"Content-Length: 0\r\n\r\n"
	msg, err := sip.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	_, event, found := msg.FindHeaderByType(sip.HeaderEvent, 0)
	value, ok := event.Event()
	if !found || !ok || string(value.Name) != "Presence" || string(value.ID) != "CaseSensitive" {
		t.Fatalf("message Event = %+v, %t", value, found)
	}
	_, state, found := msg.FindHeaderByType(sip.HeaderSubscriptionState, 0)
	stateValue, ok := state.SubscriptionState()
	if !found || !ok || !stateValue.HasExpires || stateValue.Expires != 0 {
		t.Fatalf("message Subscription-State = %+v, %t", stateValue, found)
	}
	_, allowed, found := msg.FindHeaderByType(sip.HeaderAllowEvents, 0)
	if !found {
		t.Fatal("message Allow-Events missing after malformed row")
	}
	expectEntityList(t, allowed, sip.HeaderAllowEvents, []string{"Presence", "dialog"})
	expectEntityMessageProfile(t, msg, sip.HeaderWriteOptions{CompactNames: true}, start+
		"o: Presence;id=CaseSensitive;flag\r\n"+
		"Subscription-State: active;expires=0\r\n"+
		"u: Presence, dialog\r\nl: 0\r\n\r\n")

	if err := msg.AppendHeader(event); err != nil {
		t.Fatal(err)
	}
	if _, err := msg.RequiredCapacity(); err == nil {
		t.Fatal("wire sizing accepted repeated Event")
	}
}

func TestEventHeadersRejectMalformedFields(t *testing.T) {
	for name, values := range map[string][]string{
		"Event":              {"", "presence, dialog", ".presence", "presence..dialog", "presence.", "presence;id", "presence;id=\"x\"", "presence;id=x;ID=y"},
		"Subscription-State": {"", "active, pending", "active;expires", "active;expires=-1", "active;retry-after=+0", "active;expires=4294967296", "active;reason=\"bad\"", "active;expires=0;Expires=2"},
		"Allow-Events":       {"", ".presence", "presence,", "presence,,dialog", "presence;flag"},
	} {
		for _, raw := range values {
			if _, _, err := sip.ParseHeaderValue([]byte(name), []byte(raw)); err == nil {
				t.Errorf("accepted %s: %q", name, raw)
			}
		}
	}
	for _, param := range []sip.HeaderParameter{
		{Name: []byte("id"), HasValue: true, Value: []byte("smuggled")},
		{Name: []byte("x;y")},
		{Name: []byte("x"), HasValue: true, Value: []byte("a;y=b")},
		{Name: []byte("x"), HasValue: true, Value: []byte(`"v"; y`)},
		{Name: []byte("x"), HasValue: true, Value: bytes.Repeat([]byte{'\r'}, 1)},
	} {
		if _, err := sip.NewEventHeader(sip.EventValue{Name: []byte("presence"), Parameters: []sip.HeaderParameter{param}}); err == nil {
			t.Errorf("accepted invalid constructor parameter %q=%q", param.Name, param.Value)
		}
	}
}

func TestEventHeaderURIAliasesUseCanonicalComparatorNames(t *testing.T) {
	left := publicURI(t, []byte("sip:a@example.net?o=Presence&u=dialog&Subscription-State=active"))
	right := publicURI(t, []byte("sip:a@example.net?allow-events=dialog&Event=Presence&subscription-state=active"))
	for _, protocol := range []bool{false, true} {
		options := sip.SIPURIMatchOptions{
			Protocol: protocol,
			HeaderEqual: func(name, a, b []byte) bool {
				switch string(name) {
				case "Event", "Subscription-State", "Allow-Events":
					return bytes.Equal(a, b)
				default:
					t.Errorf("unexpected comparator name: %q", name)
					return false
				}
			},
		}
		if !left.Match(right, options) || !right.Match(left, options) {
			t.Errorf("Event URI aliases failed with protocol mode %t", protocol)
		}
	}
}
