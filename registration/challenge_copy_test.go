package registration

import (
	"context"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
)

func TestRegistrationChallengeCopySurvivesWrapperOverwrite(t *testing.T) {
	var zero Challenge
	var missing *Challenge
	if zero.Ready() != nil || missing.Ready() != nil {
		t.Fatal("nil and zero challenges must return nil readiness channels")
	}
	for _, action := range []string{"resume", "abandon", "cancel", "cancel-before-arming", "decline"} {
		t.Run(action, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events := make(chan registrationTestEvent, 4)
			deferred := make(chan registrationDeferredTestInput, 1)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Digest = registrationTestDigestClient(t, continuationCredential())
			client := registrationTestNew(t, f.endpoint, options)
			send := registrationTestCallbacks(events, action)
			send.OnChallenge = func(_ *Client, challenge *Challenge, request *sipforge.SendContext, response sipforge.MessageView) bool {
				copied := *challenge
				if ready := challenge.Ready(); ready == nil || ready != copied.Ready() {
					t.Error("challenge and copy must share a readiness channel")
				}
				*challenge = Challenge{}
				select {
				case <-copied.Ready():
					t.Error("decision became ready before the challenge handler returned")
				default:
				}
				if err := copied.Resume(nil, nil); !errors.Is(err, sipforge.ErrDigestContinuationUnavailable) {
					t.Errorf("resume before handler return = %v", err)
				}
				if err := copied.Abandon(); !errors.Is(err, sipforge.ErrDigestContinuationUnavailable) {
					t.Errorf("abandon before handler return = %v", err)
				}
				input := registrationDeferredTestInput{challenge: &copied}
				if action == "resume" {
					var err error
					input.response, err = response.Clone()
					if err != nil {
						t.Errorf("clone challenge response: %v", err)
					}
					input.request = request.Retain()
				}
				if action == "cancel-before-arming" {
					cancel()
				}
				deferred <- input
				return action != "decline"
			}
			out := registrationTestPrepare(t, client, Update)
			if _, err := client.Send(ctx, out, send); err != nil {
				t.Fatalf("submit REGISTER: %v", err)
			}
			first := registrationTestRead(t, f)
			registrationTestReply(t, f, first, 401, "Unauthorized", "WWW-Authenticate: "+continuationOffer()+"\r\n")
			if observed := endpointAwait(t, events); observed.terminal || observed.result.Code != 401 {
				t.Fatalf("REGISTER challenge observer = %+v", observed)
			}
			input := endpointAwait(t, deferred)
			if input.request != nil {
				t.Cleanup(input.request.Release)
			}
			endpointAwait(t, input.challenge.Ready())
			if action != "cancel-before-arming" && !client.Info().Busy {
				t.Fatal("accepted challenge did not hold registration operation")
			}

			switch action {
			case "resume":
				if err := input.challenge.Resume(input.request, input.response); err != nil {
					t.Fatalf("resume copied decision: %v", err)
				}
			case "abandon":
				if err := input.challenge.Abandon(); err != nil {
					t.Fatalf("abandon copied decision: %v", err)
				}
			case "cancel":
				cancel()
			}
			if action == "resume" || action == "decline" {
				retry := registrationTestRead(t, f)
				registrationTestNewAttempt(t, first, retry)
				registrationTestReply(t, f, retry, 200, "OK", "")
				for _, terminal := range []bool{false, true} {
					got := endpointAwait(t, events)
					if got.terminal != terminal || got.result.Code != 200 || got.result.CSeq != retry.cseq || got.result.Err != nil {
						t.Fatalf("renewed REGISTER result = %+v", got)
					}
				}
			} else {
				got := endpointAwait(t, events)
				if !got.terminal || got.result.Code != 401 || got.result.CSeq != first.cseq || !errors.Is(got.result.Err, context.Canceled) {
					t.Fatalf("deferred REGISTER result = %+v", got)
				}
				requireEndpointUDPQuiet(t, f.first)
			}
			if err := input.challenge.Abandon(); !errors.Is(err, sipforge.ErrDigestContinuationUnavailable) {
				t.Fatalf("reused copied decision: %v", err)
			}
			endpointQuiet(t, events)
		})
	}
}
