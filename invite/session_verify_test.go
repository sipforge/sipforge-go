package invite_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

const sessionPCMAOffer = "v=0\r\no=caller 314159 1 IN IP4 192.0.2.10\r\ns=PCMA only\r\n" +
	"c=IN IP4 192.0.2.10\r\nt=0 0\r\nm=audio 44500 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"

func sessionVerifyFieldValues(message sessionHeaders, field string) []string {
	var values []string
	for start := 0; ; {
		index, header, found := message.FindHeaderByName([]byte(field), nil, start)
		if !found {
			return values
		}
		for value := range strings.SplitSeq(string(header.Value()), ",") {
			values = append(values, strings.TrimSpace(value))
		}
		start = index + 1
	}
}

func TestVerifyInitialInvitePreparesSpecificRejectionsWithoutSending(t *testing.T) {
	errUnsupportedMedia := errors.New("test accepts PCMU only")
	mixedOffer := mixedFixture("outer",
		mimeFixture{headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\nContent-Encoding: gzip\r\nContent-Language: da\r\n", content: []byte("optional entity")},
		mimeFixture{headers: sdpField + "Content-Encoding: identity\r\nContent-Language: en\r\n", content: []byte(fullDescription)},
	)
	mixedRequired := mixedFixture("outer",
		mimeFixture{headers: "Content-Type: text/plain\r\nContent-Disposition: session;handling=required\r\n", content: []byte("required entity")},
		mimeFixture{headers: sdpField, content: []byte(fullDescription)},
	)
	var manyRequired []string
	for i := range 40 {
		manyRequired = append(manyRequired, fmt.Sprintf("x-required-%02d", i))
	}
	manyRequireFields := "Require: x-supported, " + strings.Join(manyRequired[:20], ", ") + "\r\n" +
		"Require: " + strings.Join(manyRequired[20:], ", ") + "\r\n"
	for _, tc := range []struct {
		name       string
		fields     string
		body       []byte
		prepare    bool
		policy     bool
		wantPolicy bool
		code       int
		field      string
		values     []string
		offer      string
	}{
		{name: "supported requirements and optional mixed part", fields: "Require: x-supported\r\nSupported: x-discovery\r\n" + outerMixedField, body: mixedOffer, prepare: true, offer: fullDescription},
		{name: "all unknown required options before unsupported entity", fields: "Require: x-unknown-a, x-supported\r\nRequire: x-unknown-b\r\nContent-Type: application/example\r\n", body: []byte("unsupported"), prepare: true, policy: true, code: 420, field: "Unsupported", values: []string{"x-unknown-a", "x-unknown-b"}},
		{name: "more than thirty-two unknown options across Require rows", fields: manyRequireFields, prepare: true, code: 420, field: "Unsupported", values: manyRequired},
		{name: "validation without a rejection draft", fields: "Require: x-unknown-a\r\n", code: 420},
		{name: "required media", fields: "Content-Type: text/plain\r\nContent-Disposition: session;handling=required\r\n", body: []byte("unsupported"), prepare: true, code: 415, field: "Accept", values: []string{"application/sdp"}},
		{name: "required mixed media", fields: outerMixedField, body: mixedRequired, prepare: true, code: 415, field: "Accept", values: []string{"application/sdp"}},
		{name: "required encoding", fields: sdpField + "Content-Encoding: gzip\r\n", body: []byte("encoded"), prepare: true, code: 415, field: "Accept-Encoding", values: []string{"identity"}},
		{name: "required language", fields: sdpField + "Content-Language: da\r\n", body: []byte(fullDescription), prepare: true, code: 415, field: "Accept-Language", values: []string{"en"}},
		{name: "unacceptable valid PCMA-only offer", fields: sdpField, body: []byte(sessionPCMAOffer), prepare: true, policy: true, wantPolicy: true, code: 488, field: "Warning"},
		{name: "accepted offerless INVITE", prepare: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			transport, peer := sessionUDP(t, endpoint)
			policyOffers := make(chan *sdp.SessionDescription, 2)
			type verified struct {
				verification invite.Verification
				err          error
				received     *sipforge.ReceiveContext
				cloneErr     error
			}
			results := make(chan verified, 2)
			verifyOptions := invite.VerifyOptions{
				SupportedOptions: []string{"x-supported"}, Languages: []string{"en"}, PrepareRejection: tc.prepare,
			}
			if tc.policy {
				verifyOptions.AcceptOffer = func(offer *sdp.SessionDescription) error {
					policyOffers <- offer
					for _, media := range offer.MediaDescriptions {
						if slices.Contains(media.MediaName.Formats, "0") {
							return nil
						}
					}
					return errUnsupportedMedia
				}
			}
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "invite-session-test-verify",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					verification, err := service.VerifyInvite(in, verifyOptions)
					owned, cloneErr := in.Clone()
					results <- verified{verification, err, owned, cloneErr}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			address := sessionPeerAddress(peer).String()
			sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite("sip:callee@"+transport.LocalAddr().String(), "sip:caller@"+address, address, "UDP", tc.fields, tc.body))
			result := sessionEvent(t, results)
			if result.cloneErr != nil {
				t.Fatal(result.cloneErr)
			}
			defer result.received.Release()
			out := result.verification.Response
			if out != nil {
				defer func() {
					if out != nil {
						out.Release()
					}
				}()
			}
			if (result.err != nil) != (tc.code != 0) {
				t.Fatalf("verification error = %v, want rejection %v", result.err, tc.code != 0)
			}
			if tc.offer != "" {
				requireDescription(t, result.verification.Offer, []byte(tc.offer))
			} else if result.verification.Offer != nil {
				t.Fatal("verification exposed a rejected or absent offer")
			}
			if tc.wantPolicy {
				requireDescription(t, sessionEvent(t, policyOffers), []byte(sessionPCMAOffer))
			} else {
				sessionNoEvent(t, policyOffers)
			}
			sessionUDPQuiet(t, peer, 25*time.Millisecond)

			if tc.code == 0 || !tc.prepare {
				if out != nil {
					t.Fatal("verification returned an unrequested rejection draft")
				}
				return
			}
			if out == nil || out.Message().StatusCode() != tc.code {
				t.Fatalf("verification did not prepare owned %d response: %v", tc.code, result.err)
			}
			if tc.field == "Warning" {
				if warning := sessionHeader(out.Message(), tc.field); warning == "" {
					t.Fatal("488 has no explanatory Warning")
				}
			} else {
				values := sessionVerifyFieldValues(out.Message(), tc.field)
				for _, expected := range tc.values {
					if !slices.Contains(values, expected) {
						t.Fatalf("%s = %q, want %q", tc.field, values, expected)
					}
				}
				if tc.code == 420 && len(values) != len(tc.values) {
					t.Fatalf("Unsupported = %q, want precisely %q", values, tc.values)
				}
			}
			sent, pending, err := endpoint.SendResponse(t.Context(), out, result.received, sipforge.ResponseSendOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out = nil
			if !pending && sent.Err != nil {
				t.Fatal(sent.Err)
			}
			_, response := sessionUDPRead(t, peer)
			if response.StatusCode() != tc.code || sessionHeader(response, "Call-ID") != "initial-session@example.test" || sessionHeader(response, tc.field) == "" {
				t.Fatalf("wire rejection = %d, Call-ID %q, %s %q", response.StatusCode(), sessionHeader(response, "Call-ID"), tc.field, sessionHeader(response, tc.field))
			}
		})
	}
}

func TestVerifyInitialInviteAndAnswerSelectTheSameMixedOffer(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{T1: 120 * time.Millisecond})
	transport, peer := sessionUDP(t, endpoint)
	states := make(chan invite.StateEvent, 8)
	offers := make(chan *sdp.SessionDescription, 2)
	results := make(chan sessionServerResult, 2)
	languages := []string{"en"}
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "invite-session-test-verify-and-accept",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			verification, err := service.VerifyInvite(in, invite.VerifyOptions{Languages: languages, PrepareRejection: true})
			if verification.Response != nil {
				verification.Response.Release()
			}
			if err != nil {
				results <- sessionServerResult{err: err}
				return true
			}
			if verification.Offer == nil || verification.Offer.SessionName != "Description check" {
				results <- sessionServerResult{err: fmt.Errorf("verification selected an unexpected offer: %+v", verification.Offer)}
				return true
			}
			verification.Offer.SessionName = "Application's copy"
			session, err := service.NewServer(in, invite.ServerOptions{
				Languages: languages,
				SessionOptions: invite.SessionOptions{
					OnOffer: func(_ *invite.Session, offer *sdp.SessionDescription) { offers <- offer },
					OnState: func(_ *invite.Session, event invite.StateEvent) { states <- event },
				},
			})
			results <- sessionServerResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mixed := mixedFixture("outer",
		mimeFixture{headers: sdpField + "Content-Disposition: session;handling=optional\r\nContent-Language: da\r\n", content: []byte(sessionPCMAOffer)},
		mimeFixture{headers: "Content-Type: text/plain\r\nContent-Disposition: render;handling=optional\r\nContent-Encoding: gzip\r\n", content: []byte("optional entity")},
		mimeFixture{headers: sdpField + "Content-Language: en\r\n", content: []byte(fullDescription)},
	)
	address := sessionPeerAddress(peer).String()
	target := "sip:callee@" + transport.LocalAddr().String()
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireInvite(target, "sip:caller@"+address, address, "UDP", outerMixedField, mixed))
	session := sessionServer(t, results)
	requireDescription(t, sessionEvent(t, offers), []byte(fullDescription))
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
	sessionNoEvent(t, states)
	sessionSendResponse(t, session, invite.Null, 200, "OK", pionDescription(t, []byte(sessionAnswer)))
	_, response := sessionUDPRead(t, peer)
	if response.StatusCode() != 200 {
		t.Fatalf("verified and accepted invitation returned %d, want 200", response.StatusCode())
	}
	sessionBody(t, response, sessionAnswer)
	sessionState(t, states, invite.Null, invite.Connecting)
	sessionUDPWrite(t, peer, transport.LocalAddr(), sessionWireACK(target, address, "UDP", sessionHeader(response, "To"), sessionRequestSequence, ""))
	sessionState(t, states, invite.Connecting, invite.Confirmed)
}
