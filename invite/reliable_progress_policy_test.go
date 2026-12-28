package invite_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReliableProgressEndpointAndClientPolicies(t *testing.T) {
	endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
	if endpoint.HasCapability(sip.HeaderSupported, []byte(reliableOption)) || endpoint.HasCapability(sip.HeaderAllow, []byte("PRACK")) {
		t.Fatal("reliable progress was advertised before initialization")
	}
	if err := endpoint.AddCapabilities(sip.HeaderSupported, []byte("x-existing")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.EnableReliableProgress(); err != nil {
			t.Fatal(err)
		}
	}
	if !endpoint.HasCapability(sip.HeaderSupported, []byte(reliableOption)) ||
		!endpoint.HasCapability(sip.HeaderAllow, []byte("PRACK")) ||
		!endpoint.HasCapability(sip.HeaderSupported, []byte("x-existing")) {
		t.Fatal("initialization did not merge both reliability capabilities with the old list")
	}
	transport, peer := sessionUDP(t, endpoint)
	for _, tc := range []struct {
		policy   invite.ReliabilityPolicy
		support  bool
		requires bool
	}{
		{policy: invite.ReliabilityDisabled},
		{policy: invite.ReliabilitySupported, support: true},
		{policy: invite.ReliabilityRequired, support: true, requires: true},
	} {
		t.Run(fmt.Sprint(tc.policy), func(t *testing.T) {
			session, _, _ := sessionClient(t, endpoint, service, transport, peer, invite.SessionOptions{Reliability: tc.policy})
			draft, err := session.PrepareInvite(nil)
			if err != nil {
				t.Fatal(err)
			}
			defer draft.Release()
			message := draft.Message()
			if supported := reliableContains(message, "Supported", reliableOption); supported != tc.support {
				t.Fatalf("INVITE Supported: 100rel = %t, want %t", supported, tc.support)
			}
			if prack := reliableContains(message, "Allow", "PRACK"); prack != tc.support {
				t.Fatalf("INVITE Allow: PRACK = %t, want %t", prack, tc.support)
			}
			if required := reliableContains(message, "Require", reliableOption); required != tc.requires {
				t.Fatalf("INVITE Require: 100rel = %t, want %t", required, tc.requires)
			}
		})
	}
	sessionUDPQuiet(t, peer, 25*time.Millisecond)
}

func TestReliableProgressCapabilityFailureIsAtomic(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, Limits: sipforge.EndpointLimits{CapabilityItems: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := invite.NewService(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := endpoint.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS")); err != nil {
		t.Fatal(err)
	}
	if err := service.EnableReliableProgress(); !errors.Is(err, sipforge.ErrEndpointCapacity) {
		t.Fatalf("reliability initialization with a full Allow list = %v, want capacity error", err)
	}
	if endpoint.HasCapability(sip.HeaderSupported, []byte(reliableOption)) ||
		endpoint.HasCapability(sip.HeaderAllow, []byte("PRACK")) ||
		!endpoint.HasCapability(sip.HeaderAllow, []byte("OPTIONS")) {
		t.Fatal("unsuccessful initialization changed endpoint advertisements")
	}
}

func TestReliableProgressVerificationPrepares421And420(t *testing.T) {
	for _, tc := range []struct {
		name, fields, replyHeader string
		policy                    invite.ReliabilityPolicy
		code                      int
	}{
		{"missing peer support", "", "Require", invite.ReliabilityRequired, 421},
		{"disabled peer requirement", "Require: 100rel\r\nSupported: 100rel\r\n", "Unsupported", invite.ReliabilityDisabled, 420},
		{"required with support", "Supported: 100rel\r\n", "", invite.ReliabilityRequired, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			if err := service.EnableReliableProgress(); err != nil {
				t.Fatal(err)
			}
			transport, peer := sessionUDP(t, endpoint)
			type result struct {
				verification invite.Verification
				err          error
			}
			verified := make(chan result, 2)
			_, err := endpoint.RegisterModule(sipforge.Module{
				Name: "reliable-progress-test-verify",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					v, err := service.VerifyInvite(in, invite.VerifyOptions{Reliability: tc.policy, PrepareRejection: true})
					verified <- result{v, err}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			address := sessionPeerAddress(peer).String()
			request := sessionWireInvite("sip:callee@"+transport.LocalAddr().String(), "sip:caller@"+address, address, "UDP", tc.fields, nil)
			sessionUDPWrite(t, peer, transport.LocalAddr(), request)
			got := sessionEvent(t, verified)
			if tc.code == 0 {
				if got.err != nil || got.verification.Response != nil {
					t.Fatalf("supported INVITE verification = %+v", got)
				}
			} else {
				out := got.verification.Response
				if out != nil {
					defer out.Release()
				}
				if got.err == nil || out == nil || out.Message().StatusCode() != tc.code ||
					!reliableContains(out.Message(), tc.replyHeader, reliableOption) {
					t.Fatalf("verification = %+v, want owned %d %s: 100rel", got, tc.code, tc.replyHeader)
				}
				if dialog := out.Dialog(); dialog != nil {
					dialog.Release()
					t.Fatal("verification created a dialog")
				}
			}
			sessionUDPQuiet(t, peer, 25*time.Millisecond)
		})
	}
}

func TestReliableProgressServerPolicySelectsOnly101Through199(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		policy       invite.ReliabilityPolicy
		reliable     bool
	}{
		{"optional with no option", "", invite.ReliabilitySupported, false},
		{"optional with peer support", "Supported: 100rel\r\n", invite.ReliabilitySupported, false},
		{"optional with peer requirement", "Require: 100rel\r\nSupported: 100rel\r\n", invite.ReliabilitySupported, true},
		{"required with peer support", "Supported: 100rel\r\n", invite.ReliabilityRequired, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
				invite.SessionOptions{Reliability: tc.policy}, tc.fields, fullDescription)
			f.respond(t, 100, nil)
			f.readInitialProgress(t, 100, false)
			sessionState(t, f.states, invite.Null, invite.Incoming)
			f.respond(t, 183, nil)
			_, _, rseq := f.readInitialProgress(t, 183, tc.reliable)
			if rseq > 2147483647 {
				t.Fatalf("first reliable sequence = %d, want initial range", rseq)
			}
			sessionState(t, f.states, invite.Incoming, invite.Early)
		})
	}
}

func TestReliableProgressOrdinaryPreviewRetainsSDPInFinal(t *testing.T) {
	f := newReliableProgressServer(t, sipforge.TransactionTimers{T1: 160 * time.Millisecond},
		invite.SessionOptions{Reliability: invite.ReliabilitySupported}, "Supported: 100rel\r\n", fullDescription)
	f.respond(t, 183, pionDescription(t, []byte(sessionAnswer)))
	_, preview, _ := f.readInitialProgress(t, 183, false)
	requireReinviteSDP(t, preview, sessionAnswer)
	sessionState(t, f.states, invite.Null, invite.Incoming)
	sessionState(t, f.states, invite.Incoming, invite.Early)
	f.respond(t, 200, nil)
	_, final := sessionUDPRead(t, f.peer)
	if final.StatusCode() != 200 || sessionHeader(final, "CSeq") != sessionHeader(f.initial, "CSeq") {
		t.Fatalf("ordinary exchange final = %+v, want 200 to INVITE", final)
	}
	requireReinviteSDP(t, final, sessionAnswer)
	sessionState(t, f.states, invite.Early, invite.Connecting)
	f.ackInitial(t)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
}
