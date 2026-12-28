package registration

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

func registrationTestCompletion(t *testing.T) (SendOptions, <-chan registrationTestEvent) {
	t.Helper()
	events := make(chan registrationTestEvent, 4)
	return SendOptions{OnComplete: registrationTestResultRecorder(events, "", true)}, events
}

func TestRegistrationGrantsUseSentContactsAndEachResponseExpiry(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:first@example.test>", "<sip:configured@example.test>")
	client := registrationTestNew(t, f.endpoint, options)
	sent := registrationTestContacts(t, "<sip:changed@example.test>")[0]
	registerEndpointDispatchTest(t, f.endpoint, sipforge.Module{Name: "registration-edit-contact", TransmitRequest: func(out *sipforge.SendContext) error {
		m := out.Message()
		first, _, found := m.FindHeaderByType(sip.HeaderContact, 0)
		if !found {
			return errors.New("registration test expected a first Contact")
		}
		second, _, found := m.FindHeaderByType(sip.HeaderContact, first+1)
		if !found {
			return errors.New("registration test expected a second Contact")
		}
		return m.ReplaceHeader(second, sent)
	}})
	send, done := registrationTestCompletion(t)
	observed := make(chan Result, 1)
	send.OnTransaction = func(_ *Client, result Result) {
		result.Response = nil
		if len(result.Bindings) == 2 && len(result.Contacts) == 4 {
			result.Bindings[0].Expires = Expiry{Seconds: 1, Present: true}
			result.Contacts[0] = sip.Header{}
		}
		observed <- result
	}
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	request := registrationTestRead(t, f)
	if got := registrationTestBindings(t, request.message); len(got) != 2 || got[1].target != "sip:changed@example.test" {
		t.Fatalf("outgoing Contact set = %+v", got)
	}
	registrationTestReply(t, f, request, 200, "OK",
		"Contact: <sip:changed@example.test>, <sip:unrelated@example.test>;expires=2\r\n"+
			"m: <sip:first@example.test>;expires=28, <sip:configured@example.test>;expires=3\r\n"+
			"Expires: 8\r\n")
	seen := endpointAwait(t, observed)
	if len(seen.Bindings) != 2 || len(seen.Contacts) != 4 || seen.Bindings[0].Expires.Seconds != 1 {
		t.Fatalf("transaction observer did not get independent binding results: %+v", seen)
	}
	completion := endpointAwait(t, done)
	r := completion.result
	wantGrant := Expiry{Seconds: 8, Present: true}
	if r.Code != 200 || r.Err != nil || len(r.Contacts) != 4 || r.Contacts[0].Type() != sip.HeaderContact ||
		r.Expires != wantGrant || r.Granted != wantGrant || completion.state.Granted != wantGrant || completion.state.RefreshScheduled {
		t.Fatalf("completion = %+v, info %+v", r, completion.state)
	}
	if len(r.Bindings) != 2 {
		t.Fatalf("matched results = %+v, want the two actual outgoing Contacts", r.Bindings)
	}
	for i, want := range []struct {
		uri     string
		seconds uint32
	}{{"sip:first@example.test", 28}, {"sip:changed@example.test", 8}} {
		binding := r.Bindings[i]
		if binding.Expires != (Expiry{Seconds: want.seconds, Present: true}) {
			t.Fatalf("binding %d expiry = %+v", i, binding)
		}
		for _, header := range []sip.Header{binding.Request, binding.Response} {
			if got := registrationTestURI(t, registrationTestAddress(t, header).URI()); got != want.uri {
				t.Fatalf("binding %d Contact = %q, want %q", i, got, want.uri)
			}
		}
	}
}

func TestRegistrationGrantsDoNotInferAbsentOrRemovedBindings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		contact    string
		response   string
		bindings   []Expiry
		raw        Expiry
		rawContact string
	}{
		{name: "missing contact", contact: "<sip:device@example.test>", response: "Expires: 8\r\n", raw: Expiry{8, true}},
		{name: "unrelated contact", contact: "<sip:device@example.test>", response: "Contact: <sip:other@example.test>;expires=2\r\n"},
		{name: "no granted interval", contact: "<sip:device@example.test>", response: "Contact: <sip:device@example.test>\r\n", bindings: []Expiry{{}}},
		{name: "returned removal takes precedence", contact: "<sip:device@example.test>", response: "Contact: <sip:device@example.test>;expires=0\r\nExpires: 8\r\n", raw: Expiry{8, true}, bindings: []Expiry{{Present: true}}},
		{name: "ambiguous expiry positive first", contact: "<sip:device@example.test>", response: "Contact: <sip:device@example.test>;expires=28;Expires=0\r\nExpires: 8\r\n", bindings: []Expiry{{}}, raw: Expiry{8, true}, rawContact: "<sip:device@example.test>;expires=28;Expires=0"},
		{name: "ambiguous expiry removal first", contact: "<sip:device@example.test>", response: "Contact: <sip:device@example.test>;expires=0;Expires=28\r\nExpires: 8\r\n", bindings: []Expiry{{}}, raw: Expiry{8, true}, rawContact: "<sip:device@example.test>;expires=0;Expires=28"},
		{name: "sent removal cannot gain a grant", contact: "<sip:device@example.test>;expires=0", response: "Contact: <sip:device@example.test>;expires=7\r\n"},
		{name: "query does not claim another binding", response: "Contact: <sip:device@example.test>;expires=7\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			if tc.contact == "" {
				options.Contacts = nil
			} else {
				options.Contacts = registrationTestContacts(t, tc.contact)
				options.Expires = Expiry{Seconds: 30, Present: true}
			}
			client := registrationTestNew(t, f.endpoint, options)
			send, events := registrationTestCompletion(t)
			send.AutoRefresh = true
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			request := registrationTestRead(t, f)
			registrationTestReply(t, f, request, 200, "OK", tc.response)
			completion := endpointAwait(t, events)
			r := completion.result
			if r.Code != 200 || r.Err != nil || r.Granted.Present || r.Expires != tc.raw || completion.state.Granted.Present || completion.state.RefreshScheduled {
				t.Fatalf("completion = %+v, info %+v", r, completion.state)
			}
			if tc.rawContact != "" && (len(r.Contacts) != 1 || string(r.Contacts[0].Value()) != tc.rawContact) {
				t.Fatalf("ambiguous response Contact was lost: %+v", r.Contacts)
			}
			var intervals []Expiry
			for _, binding := range r.Bindings {
				intervals = append(intervals, binding.Expires)
			}
			if !slices.Equal(intervals, tc.bindings) {
				t.Fatalf("matched intervals = %+v, want %+v", intervals, tc.bindings)
			}
		})
	}
}

func TestRegistrationGrantsReportShortestExplicitDuration(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:first@example.test>", "<sip:second@example.test>")
	client := registrationTestNew(t, f.endpoint, options)
	send, events := registrationTestCompletion(t)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	request := registrationTestRead(t, f)
	registrationTestReply(t, f, request, 200, "OK",
		"Contact: <sip:first@example.test>;expires=30, <sip:unrelated@example.test>;expires=2, <sip:second@example.test>;expires=19\r\n")
	completion := endpointAwait(t, events)
	want := Expiry{Seconds: 19, Present: true}
	if r := completion.result; r.Code != 200 || r.Err != nil || r.Expires.Present || r.Granted != want || completion.state.Granted != want {
		t.Fatalf("completion = %+v, info %+v, want 19s and absent raw Expires", r, completion.state)
	}
}

func TestRegistrationMarkerPreservesBindingsAndQualifiesChangedPort(t *testing.T) {
	for _, tc := range []struct {
		name   string
		enable bool
		host   string
		grant  Expiry
	}{
		{name: "enabled", enable: true, host: "example.test", grant: Expiry{23, true}},
		{name: "disabled", host: "example.test"},
		{name: "enabled but different host", enable: true, host: "unrelated.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.ContactMarker = tc.enable
			options.Contacts = registrationTestContacts(t,
				"<sip:generated@example.test:5070>;q=0.5",
				"<sip:supplied@example.test:5070;x-uid=retained>")
			client := registrationTestNew(t, f.endpoint, options)
			send, events := registrationTestCompletion(t)
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			request := registrationTestRead(t, f)
			bindings := registrationTestBindings(t, request.message)
			if len(bindings) != 2 || !bindings[0].qPresent || bindings[0].q != 500 {
				t.Fatalf("outgoing Contacts = %+v", bindings)
			}
			generated, supplied := bindings[0].target, bindings[1].target
			if token, found := strings.CutPrefix(generated, "sip:generated@example.test:5070;x-uid="); tc.enable && (!found || token == "" || token == "retained") {
				t.Fatalf("generated marker in Contact %q", generated)
			}
			if !tc.enable && generated != "sip:generated@example.test:5070" {
				t.Fatalf("disabled profile changed Contact: %q", generated)
			}
			if supplied != "sip:supplied@example.test:5070;x-uid=retained" {
				t.Fatalf("caller marker changed: %q", supplied)
			}
			registrationTestReply(t, f, request, 200, "OK",
				fmt.Sprintf("Contact: <sip:supplied@%s:6090;x-uid=retained>;expires=23\r\nExpires: 11\r\n", tc.host))
			completion := endpointAwait(t, events)
			if r := completion.result; r.Code != 200 || r.Err != nil || r.Granted != tc.grant || completion.state.Granted != tc.grant {
				t.Fatalf("completion = %+v, info %+v, want grant %+v", r, completion.state, tc.grant)
			}
			if err := client.SetContacts(options.Contacts...); err != nil {
				t.Fatal(err)
			}
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			next := registrationTestRead(t, f)
			registrationTestNewAttempt(t, request, next)
			got := registrationTestBindings(t, next.message)
			if !slices.Equal(got, bindings) {
				t.Fatalf("editing equivalent Contacts changed markers: next %+v, initial %+v", got, bindings)
			}
			registrationTestReply(t, f, next, 200, "OK", "")
			endpointAwait(t, events)
		})
	}
}

func TestRegistrationServiceRouteRemainsInReceivedResponse(t *testing.T) {
	f := registrationTestRetryFixture(t)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	routes := make(chan []string, 1)
	send, events := registrationTestCompletion(t)
	finish := send.OnComplete
	send.OnComplete = func(client *Client, result Result) {
		var values []string
		if result.Response != nil {
			for i := range result.Response.HeaderCount() {
				header, ok := result.Response.HeaderAt(i)
				if ok && bytes.EqualFold(header.WireName(), []byte("Service-Route")) {
					values = append(values, string(header.Value()))
				}
			}
		}
		routes <- values
		finish(client, result)
	}
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	request := registrationTestRead(t, f)
	registrationTestReply(t, f, request, 200, "OK",
		"Service-Route: <sip:first.example.test;lr>, <sip:second.example.test;lr>\r\n"+
			"Service-Route: <sips:last.example.test;lr>\r\n")
	want := []string{"<sip:first.example.test;lr>, <sip:second.example.test;lr>", "<sips:last.example.test;lr>"}
	if got := endpointAwait(t, routes); !slices.Equal(got, want) {
		t.Fatalf("received Service-Route rows = %q, want %q", got, want)
	}
	if got := endpointAwait(t, events); got.result.Code != 200 || got.result.Err != nil {
		t.Fatalf("completion = %+v", got)
	}
	nextSend, nextDone := registrationTestCompletion(t)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), nextSend)
	next := registrationTestRead(t, f)
	registrationTestNewAttempt(t, request, next)
	if _, route, found := next.message.FindHeaderByType(sip.HeaderRoute, 0); found {
		t.Fatalf("following REGISTER adopted received Service-Route as %q", route.Value())
	}
	registrationTestReply(t, f, next, 200, "OK", "")
	endpointAwait(t, nextDone)
}

func TestRegistrationMarkerRetainsEscapesAndRequiresUniquePortOverride(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.ContactMarker = true
	options.Contacts = registrationTestContacts(t,
		"<sip:first@example.test:5070;x-uid=a%2Fb>",
		"<sip:second@example.test:5070;x-uid=a%2Fb>")
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetContacts(registrationTestContacts(t,
		"<sip:first@example.test:5070>",
		"<sip:second@example.test:5070;x-uid=a%2Fb>")...); err != nil {
		t.Fatal(err)
	}
	send, events := registrationTestCompletion(t)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	request := registrationTestRead(t, f)
	if got := registrationTestBindings(t, request.message); len(got) != 2 ||
		got[0].target != "sip:first@example.test:5070;x-uid=a%2Fb" ||
		got[1].target != "sip:second@example.test:5070;x-uid=a%2Fb" {
		t.Fatalf("equivalent Contact edit changed retained escaped marker: %+v", got)
	}
	registrationTestReply(t, f, request, 200, "OK",
		"Contact: <sip:first@example.test:6090;x-uid=a%2Fb>;expires=23\r\n")
	completion := endpointAwait(t, events)
	if r := completion.result; r.Code != 200 || r.Err != nil || r.Granted.Present || len(r.Bindings) != 0 || len(r.Contacts) != 1 {
		t.Fatalf("nonunique marker was used for port override: %+v", r)
	}
}
