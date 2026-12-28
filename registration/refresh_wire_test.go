package registration

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationRefreshPreservesAcknowledgedRequestedExpiry(t *testing.T) {
	fixture := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:device@example.test>")
	options.Expires = Expiry{Present: true}
	client := registrationTestNew(t, fixture.endpoint, options)
	corrected := preparationHeader(t, "Expires", []byte("40"))
	var sent atomic.Bool
	registerEndpointDispatchTest(t, fixture.endpoint, sipforge.Module{Name: "change-first-registration-expiry", TransmitRequest: func(out *sipforge.SendContext) error {
		if sent.Swap(true) {
			return nil
		}
		message := out.Message()
		index, _, present := message.FindHeaderByType(sip.HeaderExpires, 0)
		if !present {
			return errors.New("registration fixture has no Expires")
		}
		return message.ReplaceHeader(index, corrected)
	}})
	sendOptions, results := registrationTestCompletion(t)
	sendOptions.AutoRefresh = true
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), sendOptions)
	initial := registrationTestRead(t, fixture)
	requested := Expiry{Seconds: 40, Present: true}
	if got := registrationTestExpires(t, initial.message); got != requested {
		t.Fatalf("initial wire Expires = %+v, want %+v", got, requested)
	}
	registrationTestReply(t, fixture, initial, 200, "OK", "Contact: <sip:device@example.test>;expires=1\r\n")
	if got := endpointAwait(t, results); got.result.Err != nil || !got.state.RefreshScheduled {
		t.Fatalf("registration did not establish the refresh plan: %+v", got)
	}
	next := registrationTestRead(t, fixture)
	registrationTestNewAttempt(t, initial, next)
	if got := registrationTestExpires(t, next.message); got != requested {
		t.Fatalf("refresh wire Expires = %+v, want acknowledged request interval %+v", got, requested)
	}
	registrationTestReply(t, fixture, next, 200, "OK", "")
	if got := endpointAwait(t, results); got.result.Err != nil || got.result.Code != 200 {
		t.Fatalf("refresh result = %+v", got)
	}
}

func TestRegistrationRefreshBoundsRetainedContactBeforeProjection(t *testing.T) {
	raw := "REGISTER sip:registrar.example.test SIP/2.0\r\n" +
		"Contact: <sip:device@example.test;method=" + strings.Repeat("X", 2048) + ">\r\n\r\n"
	message, err := sip.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	const limit = 512
	if size, err := message.RequiredCapacity(); err != nil || size > limit {
		t.Fatalf("wire fixture should fit the limit after projection, got %d, %v", size, err)
	}
	if _, err := snapshotRegistrationBindings(message, false, limit); !errors.Is(err, sipforge.ErrEndpointCapacity) {
		t.Fatalf("retaining the larger logical Contact = %v, want capacity error", err)
	}
}
