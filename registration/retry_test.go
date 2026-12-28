package registration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/sip"
)

func registrationTestDigestClient(t *testing.T, credentials ...auth.DigestCredential) *auth.DigestClient {
	t.Helper()
	client, err := auth.NewDigestClient(auth.DigestClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetCredentials(credentials); err != nil {
		t.Fatal(err)
	}
	return client
}

func registrationTestRetryFixture(t *testing.T) statefulRequestFixture {
	t.Helper()
	f := newStatefulRequestFixture(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, T4: 100 * time.Millisecond, TD: 2 * time.Second,
	})
	f.installCandidates(t, f.first)
	return f
}

func registrationTestNewAttempt(t *testing.T, previous, next registrationWireRequest) {
	t.Helper()
	if next.cseq != previous.cseq+1 || next.callID != previous.callID || next.branch == previous.branch {
		t.Fatalf("new REGISTER lost successive CSeq, Call-ID or Via: previous %d %q %q, next %d %q %q",
			previous.cseq, previous.callID, previous.branch, next.cseq, next.callID, next.branch)
	}
}

func TestRegistrationDigestRetriesPreserveWireIdentity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		code       int
		offer      string
		header     sip.HeaderType
		credential bool
	}{
		{"origin", 401, "WWW-Authenticate", sip.HeaderAuthorization, true},
		{"proxy", 407, "Proxy-Authenticate", sip.HeaderProxyAuthorization, true},
		{"unavailable", 401, "WWW-Authenticate", sip.HeaderAuthorization, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			events := make(chan registrationTestEvent, 8)
			options := registrationTestOptions(t, registrationTestTarget)
			if tc.credential {
				options.Digest = registrationTestDigestClient(t, continuationCredential())
			} else {
				options.Digest = registrationTestDigestClient(t)
			}
			client := registrationTestNew(t, f.endpoint, options)
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), registrationTestCallbacks(events, tc.name))
			first := registrationTestRead(t, f)
			if _, _, present := first.message.FindHeaderByType(tc.header, 0); present {
				t.Fatal("ordinary initial REGISTER contains an authorization field")
			}
			registrationTestReply(t, f, first, tc.code, sip.DefaultReasonPhrase(tc.code), tc.offer+": "+continuationOffer()+"\r\n")
			observed := endpointAwait(t, events)
			if observed.terminal || observed.token != tc.name || observed.result.Code != tc.code || observed.responseCode != tc.code || observed.result.CSeq != first.cseq {
				t.Fatalf("challenge observer = %+v", observed)
			}
			if !tc.credential {
				result := endpointAwait(t, events)
				if !result.terminal || result.result.Code != 401 || result.responseCode != 401 ||
					!errors.Is(result.result.Err, auth.ErrDigestUnavailableCredentials) || result.state.Busy {
					t.Fatalf("unavailable credential result = %+v", result)
				}
				requireEndpointUDPQuiet(t, f.first)
				return
			}
			next := registrationTestRead(t, f)
			registrationTestNewAttempt(t, first, next)
			digest := testDigestField(t, next.message, tc.header)
			requireReferenceDigestProof(t, digest, auth.DigestSHA256, continuationUser, continuationRealm, continuationSecret, "REGISTER", registrationTestTarget, continuationNonce, false)
			registrationTestReply(t, f, next, 200, "OK", "")
			for _, terminal := range []bool{false, true} {
				got := endpointAwait(t, events)
				if got.client != client || got.terminal != terminal || got.token != tc.name || got.result.Code != 200 || got.result.CSeq != next.cseq || got.result.Err != nil {
					t.Fatalf("authenticated REGISTER result = %+v", got)
				}
			}
			endpointQuiet(t, events)
		})
	}
}

type registrationDeferredTestInput struct {
	challenge *Challenge
	request   *sipforge.SendContext
	response  *sip.Message
}

func TestRegistrationDeferredDigestResolution(t *testing.T) {
	for _, action := range []string{"resume", "abandon", "invalid-resume"} {
		t.Run(action, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			events := make(chan registrationTestEvent, 8)
			deferred := make(chan registrationDeferredTestInput, 1)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Digest = registrationTestDigestClient(t, continuationCredential())
			client := registrationTestNew(t, f.endpoint, options)
			send := registrationTestCallbacks(events, action)
			send.OnChallenge = func(owner *Client, challenge *Challenge, request *sipforge.SendContext, response sipforge.MessageView) bool {
				copied, err := response.Clone()
				if err != nil || owner != client || challenge == nil || response.StatusCode() != 401 {
					t.Errorf("deferred challenge = %v, %v, %v", owner, challenge, err)
				}
				deferred <- registrationDeferredTestInput{challenge: challenge, request: request.Retain(), response: copied}
				return true
			}
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			first := registrationTestRead(t, f)
			registrationTestReply(t, f, first, 401, "Unauthorized", "WWW-Authenticate: "+continuationOffer()+"\r\n")
			got := endpointAwait(t, events)
			if got.terminal || got.result.Code != 401 || got.result.CSeq != first.cseq {
				t.Fatalf("deferred final order = %+v", got)
			}
			pending := endpointAwait(t, deferred)
			if pending.request == nil || pending.response == nil || pending.challenge == nil {
				t.Fatal("callback failed to retain continuation inputs")
			}
			t.Cleanup(pending.request.Release)
			f.drainIngress(t, f.first)
			endpointQuiet(t, events)
			if !client.Info().Busy {
				t.Fatal("deferred challenge did not hold registration operation")
			}

			switch action {
			case "resume":
				if err := pending.challenge.Resume(pending.request, pending.response); err != nil {
					t.Fatal(err)
				}
				next := registrationTestRead(t, f)
				registrationTestNewAttempt(t, first, next)
				requireReferenceDigestProof(t, testDigestField(t, next.message, sip.HeaderAuthorization), auth.DigestSHA256, continuationUser, continuationRealm, continuationSecret, "REGISTER", registrationTestTarget, continuationNonce, false)
				if err := pending.challenge.Abandon(); !errors.Is(err, sipforge.ErrDigestContinuationUnavailable) {
					t.Fatalf("second decision after accepted resume = %v", err)
				}
				registrationTestReply(t, f, next, 200, "OK", "")
				for _, terminal := range []bool{false, true} {
					result := endpointAwait(t, events)
					if result.terminal != terminal || result.result.Code != 200 || result.result.CSeq != next.cseq || result.result.Err != nil {
						t.Fatalf("resumed final result = %+v", result)
					}
				}
			case "abandon", "invalid-resume":
				want := context.Canceled
				if action == "abandon" {
					if err := pending.challenge.Abandon(); err != nil {
						t.Fatal(err)
					}
				} else {
					want = auth.ErrInvalidDigestChallenge
					if err := pending.challenge.Resume(pending.request, nil); !errors.Is(err, want) {
						t.Fatalf("invalid resume = %v", err)
					}
				}
				result := endpointAwait(t, events)
				if !result.terminal || result.result.Code != 401 || result.result.CSeq != first.cseq ||
					!errors.Is(result.result.Err, want) || result.state.Busy {
					t.Fatalf("deferred terminal result = %+v", result)
				}
				if err := pending.challenge.Resume(pending.request, pending.response); !errors.Is(err, sipforge.ErrDigestContinuationUnavailable) {
					t.Fatalf("second decision = %v", err)
				}
				requireEndpointUDPQuiet(t, f.first)
			}
			endpointQuiet(t, events)
		})
	}
}

func TestRegistrationIntervalRetriesCorrectEveryPositiveContact(t *testing.T) {
	f := registrationTestRetryFixture(t)
	events := make(chan registrationTestEvent, 8)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Expires = Expiry{Seconds: 60, Present: true}
	options.Contacts = registrationTestContacts(t, "<sip:first@example.test>;expires=30;q=0.3", "<sip:second@example.test>", "<sip:removed@example.test>;expires=0")
	client := registrationTestNew(t, f.endpoint, options)
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), registrationTestCallbacks(events, "423"))
	request := registrationTestRead(t, f)
	for _, minimum := range []uint32{120, 180} {
		registrationTestReply(t, f, request, 423, "Interval Too Brief", fmt.Sprintf("Min-Expires: %d\r\n", minimum))
		before := endpointAwait(t, events)
		if before.terminal || before.result.Code != 423 || before.result.CSeq != request.cseq {
			t.Fatalf("423 observer before retry = %+v", before)
		}
		next := registrationTestRead(t, f)
		registrationTestNewAttempt(t, request, next)
		if got := registrationTestExpires(t, next.message); !got.Present || got.Seconds != minimum {
			t.Fatalf("retry Expires = %+v, want %d", got, minimum)
		}
		bindings := registrationTestBindings(t, next.message)
		if len(bindings) != 3 || bindings[0].target != "sip:first@example.test" || !bindings[0].qPresent ||
			bindings[0].q != 300 || bindings[1].target != "sip:second@example.test" ||
			bindings[2].target != "sip:removed@example.test" || bindings[2].expires != (Expiry{Present: true}) {
			t.Fatalf("retry Contact fields = %+v", bindings)
		}
		for _, contact := range bindings[:2] {
			effective := registrationTestExpires(t, next.message).Seconds
			if contact.expires.Present {
				effective = contact.expires.Seconds
			}
			if effective < minimum {
				t.Fatalf("retry Contact %s has duration %d below %d", contact.target, effective, minimum)
			}
		}
		request = next
	}
	registrationTestReply(t, f, request, 423, "No Higher Interval", "Min-Expires: 180\r\n")
	for _, terminal := range []bool{false, true} {
		result := endpointAwait(t, events)
		if result.terminal != terminal || result.result.Code != 423 || result.result.CSeq != request.cseq ||
			result.result.Reason != "No Higher Interval" || result.responseCode != 423 {
			t.Fatalf("equal-minimum result = %+v", result)
		}
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}

func TestRegistrationIntervalCorrectionRespectsRetryBudget(t *testing.T) {
	f := registrationTestRetryFixture(t)
	events := make(chan registrationTestEvent, 6)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Expires = Expiry{Seconds: 30, Present: true}
	client := registrationTestNew(t, f.endpoint, options)
	send := registrationTestCallbacks(events, "one retry")
	send.MaxRetries = 1
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	first := registrationTestRead(t, f)
	registrationTestReply(t, f, first, 423, "First Minimum", "Min-Expires: 120\r\n")
	if got := endpointAwait(t, events); got.terminal || got.result.CSeq != first.cseq || got.result.Code != 423 {
		t.Fatalf("first 423 observation = %+v", got)
	}
	retry := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, retry)
	registrationTestReply(t, f, retry, 423, "Second Minimum", "Min-Expires: 180\r\n")
	for _, terminal := range []bool{false, true} {
		got := endpointAwait(t, events)
		if got.terminal != terminal || got.result.CSeq != retry.cseq || got.result.Code != 423 {
			t.Fatalf("bounded retry result = %+v", got)
		}
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}
