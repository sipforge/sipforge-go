package registration

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	registrationRemovedFirst  = "sip:first-removed@example.test"
	registrationRemovedSecond = "sip:second-removed@example.test"
	registrationKeptContact   = "sip:kept@example.test"
)

func TestRegistrationRemovalsFollowSuccessfulWireAttempt(t *testing.T) {
	for _, retry := range []bool{false, true} {
		name := "first attempt"
		if retry {
			name = "retry"
		}
		t.Run(name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Contacts = registrationTestContacts(t, "<"+registrationRemovedFirst+">", "<"+registrationRemovedSecond+">")
			options.Expires = Expiry{Seconds: 30, Present: true}
			client := registrationTestNew(t, f.endpoint, options)
			kept := registrationTestContacts(t, "<"+registrationKeptContact+">")
			if err := client.SetContacts(kept...); err != nil {
				t.Fatal(err)
			}

			var sends atomic.Int32
			registerEndpointDispatchTest(t, f.endpoint, sipforge.Module{
				Name: "omit-first-registration-removal",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if sends.Add(1) == 1 && retry {
						return nil
					}
					msg := out.Message()
					_, err := removeRegistrationTestContact(msg, registrationRemovedFirst)
					return err
				},
			})
			events := make(chan registrationTestEvent, 1)
			submitRegistrationRemovalTest(t, client, Update, events)
			request := registrationTestRead(t, f)
			if retry {
				requireRegistrationTestTargets(t, request.message, registrationKeptContact, registrationRemovedFirst, registrationRemovedSecond)
				registrationTestReply(t, f, request, 423, "Interval Too Brief", "Min-Expires: 120\r\n")
				next := registrationTestRead(t, f)
				registrationTestNewAttempt(t, request, next)
				request = next
			}
			requireRegistrationTestTargets(t, request.message, registrationKeptContact, registrationRemovedSecond)
			registrationTestReply(t, f, request, 200, "OK", "")
			requireRegistrationRemovalResult(t, events, 200)
			pending := registrationTestPrepare(t, client, Update)
			requireRegistrationTestTargets(t, pending.Message(), registrationKeptContact, registrationRemovedFirst)
		})
	}
}

func TestRegistrationRemovalsRespectEffectiveWireExpiration(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<"+registrationRemovedFirst+";method=REGISTER>", "<"+registrationRemovedSecond+">")
	options.Expires = Expiry{Present: true}
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetContacts(); err != nil {
		t.Fatal(err)
	}
	generic, err := sip.NewGenericHeader([]byte("m"), []byte("<"+registrationRemovedFirst+">, <"+registrationRemovedSecond+">;expires=60"))
	if err != nil {
		t.Fatal(err)
	}
	registerEndpointDispatchTest(t, f.endpoint, sipforge.Module{
		Name: "rewrite-registration-removal-expiration",
		TransmitRequest: func(out *sipforge.SendContext) error {
			msg := out.Message()
			for range 2 {
				if _, _, err := msg.RemoveHeaderByType(sip.HeaderContact, 0); err != nil {
					return err
				}
			}
			return msg.AppendHeader(generic)
		},
	})
	events := make(chan registrationTestEvent, 1)
	submitRegistrationRemovalTest(t, client, Update, events)
	request := registrationTestRead(t, f)
	requireRegistrationTestTargets(t, request.message, registrationRemovedFirst, registrationRemovedSecond)
	bindings := registrationTestBindings(t, request.message)
	if bindings[0].expires.Present || bindings[1].expires.Seconds != 60 || registrationTestExpires(t, request.message) != (Expiry{Present: true}) {
		t.Fatalf("wire effective expiration fixture: %+v", bindings)
	}
	registrationTestReply(t, f, request, 200, "OK", "")
	requireRegistrationRemovalResult(t, events, 200)
	pending := registrationTestPrepare(t, client, Update)
	requireRegistrationTestTargets(t, pending.Message(), registrationRemovedSecond)
}

func TestRegistrationRemovalsWildcardKeepsNewGenerations(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:acknowledged-removal@example.test>",
		"<"+registrationRemovedFirst+">", "<"+registrationRemovedSecond+">", "<"+registrationKeptContact+">")
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetContacts(options.Contacts[2:]...); err != nil {
		t.Fatal(err)
	}
	events := make(chan registrationTestEvent, 1)
	submitRegistrationRemovalTest(t, client, UnregisterAll, events)
	request := registrationTestRead(t, f)
	bindings := registrationTestBindings(t, request.message)
	if len(bindings) != 1 || !bindings[0].wildcard || registrationTestExpires(t, request.message) != (Expiry{Present: true}) {
		t.Fatalf("wildcard request bindings = %+v", bindings)
	}
	// Re-adding and then removing the first Contact creates a new generation
	// at the same URI while the wildcard removal is in flight.
	if err := client.SetContacts(options.Contacts[1:]...); err != nil {
		t.Fatal(err)
	}
	if err := client.SetContacts(options.Contacts[3]); err != nil {
		t.Fatal(err)
	}
	registrationTestReply(t, f, request, 200, "OK", "")
	requireRegistrationRemovalResult(t, events, 200)
	pending := registrationTestPrepare(t, client, Update)
	requireRegistrationTestTargets(t, pending.Message(), registrationKeptContact, registrationRemovedFirst, registrationRemovedSecond)
}

func TestRegistrationRemovalsRequireReceivedSuccess(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<"+registrationRemovedFirst+">")
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetContacts(); err != nil {
		t.Fatal(err)
	}
	events := make(chan registrationTestEvent, 1)
	submitRegistrationRemovalTest(t, client, Update, events)
	request := registrationTestRead(t, f)
	requireRegistrationTestTargets(t, request.message, registrationRemovedFirst)
	type keyResult struct {
		key sipforge.TransactionKey
		err error
	}
	key := registrationIngress(t, request.wire, func(in *sipforge.ReceiveContext) keyResult {
		key, err := in.TransactionKey(sipforge.TransactionClient, request.message.Method())
		return keyResult{key: key, err: err}
	})
	if key.err != nil {
		t.Fatal(key.err)
	}
	tx := f.endpoint.FindTransaction(key.key)
	if tx == nil {
		t.Fatal("wire REGISTER transaction unavailable")
	}
	defer tx.Release()
	if err := tx.Terminate(200); err != nil {
		t.Fatal(err)
	}
	requireRegistrationRemovalResult(t, events, 0)
	pending := registrationTestPrepare(t, client, Update)
	requireRegistrationTestTargets(t, pending.Message(), registrationRemovedFirst)

	submitRegistrationRemovalTest(t, client, Update, events)
	request = registrationTestRead(t, f)
	registrationTestReply(t, f, request, 200, "OK", "")
	requireRegistrationRemovalResult(t, events, 200)
	pending = registrationTestPrepare(t, client, Update)
	requireRegistrationTestTargets(t, pending.Message())
}

func removeRegistrationTestContact(message *sip.Message, target string) (bool, error) {
	want, err := sip.ParseURI([]byte(target), sip.URIParseOptions{})
	if err != nil {
		return false, err
	}
	for i := range message.HeaderCount() {
		header, _ := message.HeaderAt(i)
		address, ok := header.Address()
		if header.Type() == sip.HeaderContact && ok && address.URI().Match(want, sip.SIPURIMatchOptions{Protocol: true}) {
			_, removed, err := message.RemoveHeaderByType(sip.HeaderContact, i)
			return removed, err
		}
	}
	return false, nil
}

func submitRegistrationRemovalTest(t *testing.T, client *Client, mode Mode, events chan<- registrationTestEvent) {
	t.Helper()
	send := SendOptions{OnComplete: registrationTestResultRecorder(events, "", true)}
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, mode), send)
}

func requireRegistrationRemovalResult(t *testing.T, events <-chan registrationTestEvent, responseCode int) {
	t.Helper()
	got := endpointAwait(t, events)
	if got.result.Err != nil || got.result.Code != 200 || got.responseCode != responseCode || got.state.Busy {
		t.Fatalf("registration completion = %+v", got)
	}
}

func requireRegistrationTestTargets(t *testing.T, message *sip.Message, want ...string) {
	t.Helper()
	var targets []string
	for _, binding := range registrationTestBindings(t, message) {
		targets = append(targets, binding.target)
	}
	if !slices.Equal(targets, want) {
		t.Fatalf("REGISTER Contact targets = %q, want %q", targets, want)
	}
}
