package dialog_test

import (
	"testing"

	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRefreshSetSelectsHighestEligibleSequenceAndTracksLocalGeneration(t *testing.T) {
	var pending dialog.RefreshSet[string]
	if pending.Latest(nil) != "" || pending.LocalContactGeneration() != 0 {
		t.Fatal("fresh refresh set has pending work or a recorded contact generation")
	}
	pending.Track("latest", 17)
	pending.Track("previous", 9)
	pending.Track("initial", 0)
	if got := pending.Latest(nil); got != "latest" {
		t.Fatalf("latest refresh = %q, want highest CSeq", got)
	}
	if got := pending.Latest(func(id string) bool { return id != "latest" }); got != "previous" {
		t.Fatalf("latest eligible refresh = %q, want previous live sequence", got)
	}
	pending.AdvanceLocalContact()
	generation := pending.LocalContactGeneration()
	if generation != 1 || pending.Latest(nil) != "latest" {
		t.Fatal("local Contact update did not advance an independent generation")
	}
	pending.Forget("latest")
	pending.Forget("absent")
	if pending.Latest(nil) != "previous" || pending.LocalContactGeneration() != generation {
		t.Fatal("retiring a pending transaction changed the local Contact generation")
	}
	pending.Forget("previous")
	if got := pending.Latest(nil); got != "initial" {
		t.Fatalf("zero CSeq should remain eligible, got %q", got)
	}
	pending.Forget("initial")
	pending.AdvanceLocalContact()
	if pending.Latest(nil) != "" || pending.LocalContactGeneration() != generation+1 {
		t.Fatal("final refresh retirement or second local Contact update left incorrect state")
	}
}

func TestCanRefreshRequiresEstablishedBranchAndAllowedMethod(t *testing.T) {
	for _, tc := range []struct {
		name      string
		state     dialog.State
		nonInvite bool
		want      bool
	}{
		{name: "initial UPDATE", state: dialog.Initial, nonInvite: true},
		{name: "early UPDATE", state: dialog.Early, nonInvite: true, want: true},
		{name: "early INVITE", state: dialog.Early},
		{name: "confirmed UPDATE", state: dialog.Confirmed, nonInvite: true, want: true},
		{name: "confirmed INVITE", state: dialog.Confirmed, want: true},
		{name: "terminated UPDATE", state: dialog.Terminated, nonInvite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := dialog.CanRefresh(tc.state, tc.nonInvite); got != tc.want {
				t.Fatalf("refresh eligible = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestRefreshPolicyPreservesSecureRouteTargetAndContact(t *testing.T) {
	oldPlain := refreshURI(t, "sip:old.example.test")
	oldSecure := refreshURI(t, "sips:old.example.test")
	plain := refreshURI(t, "sip:next.example.test")
	secure := refreshURI(t, "sips:next.example.test")
	plainContact := refreshHeader(t, "Contact: <sip:local@next.example.test>\r\n")
	secureContact := refreshHeader(t, "Contact: <sips:local@next.example.test>\r\n")
	oldPlainContact := refreshHeader(t, "Contact: <sip:local@old.example.test>\r\n")
	oldSecureContact := refreshHeader(t, "Contact: <sips:local@old.example.test>\r\n")
	plainRoute := refreshHeader(t, "Route: <sip:first.example.test;lr>\r\n")
	secureRoute := refreshHeader(t, "Route: <sips:secure.example.test;lr>\r\n")
	for _, tc := range []struct {
		name          string
		info          dialog.Info
		secureRefresh bool
		targetPlain   bool
		contactPlain  bool
	}{
		{name: "ordinary branch", info: dialog.Info{Target: oldPlain, Contact: oldPlainContact}, targetPlain: true, contactPlain: true},
		{name: "secure target", info: dialog.Info{Target: oldSecure, Contact: oldPlainContact}},
		{name: "secure first Route", info: dialog.Info{Target: oldPlain, Contact: oldPlainContact, Routes: []sip.Header{secureRoute, plainRoute}}},
		{name: "secure second Route", info: dialog.Info{Target: oldPlain, Contact: oldPlainContact, Routes: []sip.Header{plainRoute, secureRoute}}, targetPlain: true, contactPlain: true},
		{name: "secure current local Contact", info: dialog.Info{Target: oldPlain, Contact: oldSecureContact}, targetPlain: true},
		{name: "refresh requires SIPS", info: dialog.Info{Target: oldPlain, Contact: oldPlainContact}, secureRefresh: true, targetPlain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := dialog.AllowsRefreshTarget(tc.info, plain); got != tc.targetPlain {
				t.Fatalf("ordinary target allowed = %t, want %t", got, tc.targetPlain)
			}
			if got := dialog.AllowsRefreshContact(tc.info, plainContact, tc.secureRefresh); got != tc.contactPlain {
				t.Fatalf("ordinary local Contact allowed = %t, want %t", got, tc.contactPlain)
			}
			if !dialog.AllowsRefreshTarget(tc.info, secure) || dialog.AllowsRefreshTarget(tc.info, nil) ||
				!dialog.AllowsRefreshContact(tc.info, secureContact, tc.secureRefresh) ||
				!dialog.AllowsRefreshContact(tc.info, sip.Header{}, tc.secureRefresh) {
				t.Fatal("policy rejected a secure refresh or misclassified optional fields")
			}
		})
	}
}

func TestProjectRefreshOnlyReportsChangedNonInviteContact(t *testing.T) {
	initial := dialog.Info{
		Key:     dialog.Key{CallID: "refresh@example.test", LocalTag: "local", RemoteTag: "remote"},
		State:   dialog.Confirmed,
		Target:  refreshURI(t, "sip:original.example.test"),
		Contact: refreshHeader(t, "Contact: <sip:local@original.example.test>\r\n"),
	}
	target := refreshURI(t, "sip:replacement.example.test")
	contact := refreshHeader(t, "Contact: <sip:local@replacement.example.test>\r\n")
	if got, changed := dialog.ProjectRefresh(initial, target, contact, true); !changed || got.Target != target ||
		string(got.Contact.Value()) != string(contact.Value()) || got.State != initial.State || got.Key != initial.Key {
		t.Fatalf("non-INVITE projection = %+v, Contact changed = %t", got, changed)
	}
	if got, changed := dialog.ProjectRefresh(initial, target, contact, false); changed ||
		got.Target != target || string(got.Contact.Value()) != string(contact.Value()) {
		t.Fatalf("INVITE projection = %+v, non-INVITE Contact changed = %t", got, changed)
	}
	if got, changed := dialog.ProjectRefresh(initial, nil, initial.Contact.Clone(), true); changed ||
		got.Target != initial.Target || string(got.Contact.Value()) != string(initial.Contact.Value()) {
		t.Fatalf("equal Contact changed the projected state: %+v, changed %t", got, changed)
	}
	if got, changed := dialog.ProjectRefresh(initial, target, sip.Header{}, true); changed ||
		got.Target != target || string(got.Contact.Value()) != string(initial.Contact.Value()) {
		t.Fatalf("missing Contact changed the local binding: %+v, changed %t", got, changed)
	}
}

func refreshURI(t *testing.T, value string) *sip.URI {
	t.Helper()
	uri, err := sip.ParseURI([]byte(value), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

func refreshHeader(t *testing.T, line string) sip.Header {
	t.Helper()
	headers, err := sip.ParseHeaderList(nil, []byte(line), sip.HeaderListOptions{StopOnError: true})
	if err != nil || len(headers) != 1 {
		t.Fatalf("parse test header = (%v, %v)", headers, err)
	}
	return headers[0]
}
