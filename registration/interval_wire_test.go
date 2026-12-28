package registration

import (
	"bytes"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationIntervalCorrectsGroupedWireContacts(t *testing.T) {
	for _, name := range []string{"m", "Contact"} {
		t.Run(name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Expires = Expiry{Seconds: 300, Present: true}
			options.Contacts = registrationTestContacts(t, "<sip:before@example.test>", "<sip:placeholder@example.test>", "<sip:after@example.test>")
			client := registrationTestNew(t, f.endpoint, options)
			group, err := sip.NewGenericHeader([]byte(name), []byte(`"First, Contact" <sip:short@example.test>;expires=25;q=0.3;custom="x,y", <sip:removed@example.test>;expires=0, <sip:default@example.test>`))
			if err != nil {
				t.Fatal(err)
			}
			var edited atomic.Bool
			registerEndpointDispatchTest(t, f.endpoint, sipforge.Module{
				Name: "group-register-contacts",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if edited.Swap(true) {
						return nil
					}
					m := out.Message()
					first, _, _ := m.FindHeaderByType(sip.HeaderContact, 0)
					second, _, found := m.FindHeaderByType(sip.HeaderContact, first+1)
					if !found {
						return errors.New("fixture has no second REGISTER Contact")
					}
					return m.ReplaceHeader(second, group)
				},
			})
			events := make(chan registrationTestEvent, 4)
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), registrationTestCallbacks(events, name))
			first := registrationTestRead(t, f)
			want := []registrationTestBinding{
				{target: "sip:before@example.test"},
				{target: "sip:short@example.test", expires: Expiry{Seconds: 25, Present: true}, q: 300, qPresent: true},
				{target: "sip:removed@example.test", expires: Expiry{Present: true}},
				{target: "sip:default@example.test"},
				{target: "sip:after@example.test"},
			}
			if got := registrationTestBindings(t, first.message); !slices.Equal(got, want) {
				t.Fatalf("initial wire Contacts = %+v, want %+v", got, want)
			}
			registrationTestReply(t, f, first, 423, "Interval Too Brief", "Min-Expires: 120\r\n")
			if got := endpointAwait(t, events); got.terminal || got.result.Code != 423 || got.result.CSeq != first.cseq {
				t.Fatalf("first 423 observation = %+v", got)
			}
			retry := registrationTestRead(t, f)
			registrationTestNewAttempt(t, first, retry)
			want[1].expires.Seconds = 120
			if got := registrationTestBindings(t, retry.message); !slices.Equal(got, want) {
				t.Fatalf("corrected wire Contacts = %+v, want %+v", got, want)
			}
			if got := registrationTestExpires(t, retry.message); got != options.Expires {
				t.Fatalf("corrected default expiration = %+v, want %+v", got, options.Expires)
			}
			wireContact := []byte(`"First, Contact" <sip:short@example.test>;expires=120;q=0.3;custom="x,y"`)
			if !bytes.Contains(retry.wire, wireContact) {
				t.Fatalf("retry lost the Contact display name or parameters: want %q", wireContact)
			}
			registrationTestReply(t, f, retry, 423, "Equal Minimum", "Min-Expires: 120\r\n")
			for _, terminal := range []bool{false, true} {
				got := endpointAwait(t, events)
				if got.terminal != terminal || got.result.CSeq != retry.cseq || got.result.Code != 423 || got.result.Err != nil {
					t.Fatalf("equal minimum result = %+v", got)
				}
			}
			requireEndpointUDPQuiet(t, f.first)
			endpointQuiet(t, events)
		})
	}
}

func TestRegistrationIntervalRejectsHookChangesBelowLearnedMinimum(t *testing.T) {
	for _, tc := range []struct {
		name       string
		digest     bool
		dropExpiry bool
	}{
		{name: "short interval"},
		{name: "short interval after Digest", digest: true},
		{name: "missing effective interval", dropExpiry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Expires = Expiry{Seconds: 300, Present: true}
			options.Contacts = registrationTestContacts(t, "<sip:short@example.test>;expires=30", "<sip:removed@example.test>;expires=0")
			editFrom, editedContact := int32(2), options.Contacts[0]
			if tc.digest {
				options.Digest = registrationTestDigestClient(t, continuationCredential())
				editFrom = 4
				editedContact = registrationTestContacts(t, "<sip:short@example.test>;expires=150")[0]
			}
			if tc.dropExpiry {
				editedContact = registrationTestContacts(t, "<sip:short@example.test>")[0]
			}
			client := registrationTestNew(t, f.endpoint, options)
			var sends atomic.Int32
			registerEndpointDispatchTest(t, f.endpoint, sipforge.Module{
				Name: "edit-register-interval-before-transmit",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if sends.Add(1) < editFrom {
						return nil
					}
					message := out.Message()
					if tc.dropExpiry {
						if _, _, err := message.RemoveHeaderByType(sip.HeaderExpires, 0); err != nil {
							return err
						}
					}
					index, _, found := message.FindHeaderByType(sip.HeaderContact, 0)
					if !found {
						return errors.New("fixture has no REGISTER Contact")
					}
					return message.ReplaceHeader(index, editedContact)
				},
			})
			events := make(chan registrationTestEvent, 1)
			send := SendOptions{OnComplete: registrationTestResultRecorder(events, tc.name, true)}
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			first := registrationTestRead(t, f)
			registrationTestReply(t, f, first, 423, "Interval Too Brief", "Min-Expires: 120\r\n")
			last := first
			if tc.digest {
				second := registrationTestRead(t, f)
				registrationTestNewAttempt(t, first, second)
				registrationTestReply(t, f, second, 423, "Interval Too Brief", "Min-Expires: 180\r\n")
				third := registrationTestRead(t, f)
				registrationTestNewAttempt(t, second, third)
				want := []registrationTestBinding{
					{target: "sip:short@example.test", expires: Expiry{Seconds: 180, Present: true}},
					{target: "sip:removed@example.test", expires: Expiry{Present: true}},
				}
				if got := registrationTestBindings(t, third.message); !slices.Equal(got, want) {
					t.Fatalf("corrected bindings = %+v, want %+v", got, want)
				}
				registrationTestReply(t, f, third, 401, "Unauthorized", "WWW-Authenticate: "+continuationOffer()+"\r\n")
				last = third
			}
			got := endpointAwait(t, events)
			if got.result.Code != 503 || got.result.CSeq != last.cseq+1 || got.responseCode != 0 || got.state.Busy ||
				!errors.Is(got.result.Err, ErrInvalidRequest) {
				t.Fatalf("rejected follow-up result = %+v", got)
			}
			if calls := sends.Load(); calls != editFrom {
				t.Fatalf("transmit hook ran %d times, want %d", calls, editFrom)
			}
			requireEndpointUDPQuiet(t, f.first)
			endpointQuiet(t, events)
		})
	}
}
