package invite_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSessionTimerInitialSettingsAndAdvertisement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		options   invite.SessionTimerOptions
		minimum   string
		interval  string
		supported bool
		required  bool
	}{
		{name: "disabled"},
		{name: "default", options: invite.SessionTimerOptions{Policy: invite.SessionTimerSupported}, minimum: "90", interval: "1800", supported: true},
		{name: "explicit default", options: invite.SessionTimerOptions{Policy: invite.SessionTimerSupported, Minimum: 90 * time.Second, Interval: 1800 * time.Second}, minimum: "90", interval: "1800", supported: true},
		{name: "required", options: invite.SessionTimerOptions{Policy: invite.SessionTimerRequired, Minimum: 120 * time.Second, Interval: 1800 * time.Second}, minimum: "120", interval: "1800", supported: true, required: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{}, tc.options, sipforge.TransactionClient, "", false)
			if got := reliableContains(f.initial, "Supported", "timer"); got != tc.supported {
				t.Fatalf("INVITE Supported timer = %t, want %t", got, tc.supported)
			}
			if got := reliableContains(f.initial, "Require", "timer"); got != tc.required {
				t.Fatalf("INVITE Require timer = %t, want %t", got, tc.required)
			}
			requireSessionTimerFields(t, f.initial, tc.interval, tc.minimum, "")
			if !f.endpoint.HasCapability(sip.HeaderSupported, []byte("timer")) || !f.endpoint.HasCapability(sip.HeaderAllow, []byte("UPDATE")) {
				t.Fatal("enabled service did not advertise timer and UPDATE support")
			}
			f.clock.assertIdle(t)
		})
	}
}

func TestSessionTimerRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		min  time.Duration
		prop time.Duration
	}{
		{name: "minimum below 90", min: 89 * time.Second},
		{name: "proposal below minimum", min: 120 * time.Second, prop: 100 * time.Second},
		{name: "fractional proposal", min: 90 * time.Second, prop: 120*time.Second + time.Millisecond},
		{name: "negative duration", min: -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			if err := service.EnableSessionTimers(); err != nil {
				t.Fatal(err)
			}
			dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
				LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:callee@example.test>"),
				ContactText: []byte("<sip:caller@127.0.0.1:5061>"), TargetText: []byte("sip:callee@127.0.0.1:5062"),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer dialog.Release()
			session, err := service.NewClient(dialog, invite.SessionOptions{SessionTimer: invite.SessionTimerOptions{
				Policy: invite.SessionTimerSupported, Minimum: tc.min, Interval: tc.prop,
			}})
			if session != nil {
				session.Release()
			}
			if err == nil || session != nil {
				t.Fatalf("invalid timer minimum=%v interval=%v opened session = %v, %v", tc.min, tc.prop, session, err)
			}
		})
	}
}

func TestSessionTimerVerifyReturnsUnsent421And420(t *testing.T) {
	for _, tc := range []struct {
		name, fields, responseField string
		policy                      invite.SessionTimerPolicy
		code                        int
	}{
		{"required local extension", "", "Require", invite.SessionTimerRequired, 421},
		{"required peer extension", "Supported: timer\r\nRequire: timer\r\n", "Unsupported", invite.SessionTimerDisabled, 420},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, service := sessionEndpoint(t, sipforge.TransactionTimers{})
			if err := service.EnableSessionTimers(); err != nil {
				t.Fatal(err)
			}
			transport, peer := sessionUDP(t, e)
			type result struct {
				value    invite.Verification
				err      error
				received *sipforge.ReceiveContext
				cloneErr error
			}
			results := make(chan result, 2)
			_, err := e.RegisterModule(sipforge.Module{
				Name: "test-session-timer-verification",
				ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
					value, err := service.VerifyInvite(in, invite.VerifyOptions{
						SessionTimer: ninetySecondTimer(tc.policy), PrepareRejection: true,
					})
					owned, cloneErr := in.Clone()
					results <- result{value: value, err: err, received: owned, cloneErr: cloneErr}
					return true
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			remote := sessionPeerAddress(peer).String()
			request := sessionWireInvite("sip:callee@"+transport.LocalAddr().String(), "sip:caller@"+remote, remote, "UDP", tc.fields, nil)
			sessionUDPWrite(t, peer, transport.LocalAddr(), request)
			verified := sessionEvent(t, results)
			out := verified.value.Response
			defer func() { out.Release() }()
			if verified.cloneErr != nil {
				t.Fatal(verified.cloneErr)
			}
			defer verified.received.Release()
			if verified.err == nil || out == nil || out.Message().StatusCode() != tc.code ||
				!reliableContains(out.Message(), tc.responseField, "timer") {
				t.Fatalf("verify result = %+v, want owned %d %s: timer", verified, tc.code, tc.responseField)
			}
			if dialog := out.Dialog(); dialog != nil {
				dialog.Release()
				t.Fatal("verification opened a timer dialog")
			}
			sessionUDPQuiet(t, peer, 25*time.Millisecond)
			sent, pending, err := e.SendResponse(t.Context(), out, verified.received, sipforge.ResponseSendOptions{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out = nil
			if !pending && sent.Err != nil {
				t.Fatal(sent.Err)
			}
			wire, response := sessionUDPRead(t, peer)
			if response.StatusCode() != tc.code || !reliableContains(response, tc.responseField, "timer") ||
				sessionHeader(response, "Call-ID") != "initial-session@example.test" {
				t.Fatalf("wire timer rejection = %q", wire)
			}
		})
	}
}

func TestSessionTimerUASInterpretsCompactAndRequesterEligibility(t *testing.T) {
	for _, tc := range []struct {
		name, fields, refresher string
		require                 bool
		delay                   time.Duration
	}{
		{"supported with open role", "Supported: timer\r\nx: 120\r\n", "uac", true, 88 * time.Second},
		{"supported with explicit responder", "Supported: timer\r\nx: 120;refresher=uas\r\n", "uas", true, 60 * time.Second},
		{"unsupported requester", "x: 120;refresher=uac\r\n", "uas", false, 60 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 170 * time.Millisecond},
				ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionServer, tc.fields, false)
			before := time.Now()
			response := f.sendServerSuccess(t, f.prepareServerSuccess(t))
			after := time.Now()
			requireSessionTimerFields(t, response, "120", "", tc.refresher)
			if got := reliableContains(response, "Require", "timer"); got != tc.require {
				t.Fatalf("2xx Require timer = %t, want %t", got, tc.require)
			}
			sessionState(t, f.states, invite.Null, invite.Connecting)
			f.ackServer(t)
			requireTimerAt(t, f.clock.next(t), before.Add(tc.delay), after.Add(tc.delay+100*time.Millisecond))
		})
	}
}

func TestSessionTimerUASReturnsOwnedUnsent422ForLowProposal(t *testing.T) {
	options := invite.SessionTimerOptions{Policy: invite.SessionTimerSupported, Minimum: 120 * time.Second, Interval: 180 * time.Second}
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, options, sipforge.TransactionServer,
		"Supported: timer\r\nMin-SE: 90\r\nSession-Expires: 90\r\n", false)
	rejection, err := f.session.PrepareResponse(180, "Ringing", nil)
	if err == nil || rejection == nil || rejection.Message().StatusCode() != 422 {
		rejection.Release()
		t.Fatalf("first response for low interval = %v, %v, want unsent 422 and rejection", rejection, err)
	}
	requireSessionTimerFields(t, rejection.Message(), "", "120", "")
	if f.session.Info().State != invite.Null {
		rejection.Release()
		t.Fatal("preparing 422 changed session state")
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	result, pending, err := f.session.SendResponse(t.Context(), rejection)
	if err != nil {
		rejection.Release()
		t.Fatal(err)
	}
	if !pending && result.Err != nil {
		t.Fatal(result.Err)
	}
	wire, response := sessionUDPRead(t, f.peer)
	if response.StatusCode() != 422 || sessionHeader(response, "CSeq") != "314 INVITE" {
		t.Fatalf("submitted timer rejection = %q", wire)
	}
	requireSessionTimerFields(t, response, "", "120", "")
	f.send(t, sessionWireDialogRequest(f.initial, f.contact, "ACK", sessionHeader(f.initial, "Via"),
		sessionHeader(response, "To"), sessionRequestSequence))
	if event := sessionState(t, f.states, invite.Null, invite.Disconnected); event.Cause.Code != 422 {
		t.Fatalf("low interval session termination cause = %+v", event.Cause)
	}
	f.clock.assertIdle(t)
}

func TestSessionTimerInitial422UsesOneFreshAttempt(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("again=%t", fail), func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
				ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
			requireSessionTimerFields(t, f.initial, "90", "90", "")
			oldDialog := f.session.Dialog()
			defer oldDialog.Release()
			f.send(t, reliableResponse(f.initial, 422, "initial-interval-too-small", "", "Min-SE: 120\r\n", ""))
			ack := f.read(t, "ACK")
			sessionACKIdentity(t, ack, f.initial, "initial-interval-too-small")
			if sessionHeader(ack, "Via") != sessionHeader(f.initial, "Via") {
				t.Fatal("422 ACK did not match original INVITE transaction")
			}
			retry := f.read(t, "INVITE")
			requireSessionTimerFields(t, retry, "120", "120", "")
			initialN, _, _ := strings.Cut(sessionHeader(f.initial, "CSeq"), " ")
			retryN, _, _ := strings.Cut(sessionHeader(retry, "CSeq"), " ")
			first, error1 := strconv.ParseUint(initialN, 10, 32)
			second, error2 := strconv.ParseUint(retryN, 10, 32)
			if error1 != nil || error2 != nil || second <= first || sessionHeader(retry, "Via") == sessionHeader(f.initial, "Via") ||
				sessionHeader(retry, "From") == sessionHeader(f.initial, "From") || sessionHeader(retry, "Call-ID") != sessionHeader(f.initial, "Call-ID") ||
				sessionHeader(retry, "To") != sessionHeader(f.initial, "To") || strings.Contains(sessionHeader(retry, "To"), ";tag=") {
				t.Fatalf("422 retry lacks fresh Via/From/CSeq or changed To / Call-ID: %+v", retry)
			}
			_, originalFrom, _ := f.initial.FindHeaderByType(sip.HeaderFrom, 0)
			_, replacedFrom, _ := retry.FindHeaderByType(sip.HeaderFrom, 0)
			originalAddress, _ := originalFrom.Address()
			replacedAddress, _ := replacedFrom.Address()
			oldTag, _ := originalAddress.Tag()
			tag, tagged := replacedAddress.Tag()
			if !tagged || len(tag) == 0 || string(tag) == string(oldTag) ||
				!originalAddress.URI().Match(replacedAddress.URI(), sip.SIPURIMatchOptions{Protocol: true}) {
				t.Fatal("retry failed to replace the From tag while preserving its party")
			}
			current := f.session.Dialog()
			defer current.Release()
			found := f.service.FindSession(current)
			if found == nil {
				t.Fatal("fresh timer retry dialog was absent from the session registry")
			}
			if info := found.Info(); info.Dialog.LocalTag != string(tag) || info.CSeq != uint32(second) {
				found.Release()
				t.Fatalf("fresh retry session registry identity = %+v", info)
			}
			found.Release()
			if obsolete := f.service.FindSession(oldDialog); obsolete != nil {
				obsolete.Release()
				t.Fatal("superseded attempt remained registered as the live timer session")
			}
			requireUpdateTarget(t, retry, f.peerContact, "")
			requireReinviteSDP(t, retry, fullDescription)
			if fail {
				f.send(t, reliableResponse(retry, 422, "still-too-small", "", "Min-SE: 150\r\n", ""))
				ack := f.read(t, "ACK")
				sessionACKIdentity(t, ack, retry, "still-too-small")
				event := sessionState(t, f.states, invite.Calling, invite.Disconnected)
				if event.Cause.Code != 422 || !event.Cause.Received {
					t.Fatalf("second 422 cause = %+v", event.Cause)
				}
				sessionUDPQuiet(t, f.peer, 30*time.Millisecond)
				return
			}

			f.clientFinal(t, retry, timerAllowUpdate+"Supported: timer\r\nx: 120;refresher=uac\r\n")
			sessionState(t, f.states, invite.Calling, invite.Connecting)
			f.acknowledgeClient(t, retry, false)
			sessionState(t, f.states, invite.Connecting, invite.Confirmed)
			requireReinviteSuccessfulMedia(t, f.media)
			f.clock.advanceNext(t)
			refresh := f.read(t, "UPDATE")
			requireSessionTimerFields(t, refresh, "120", "90", "uac")
		})
	}
}

func TestSessionTimerCancelAdvertisesSupportWithoutProposal(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerRequired), sipforge.TransactionClient, "", false)
	f.send(t, sessionResponse(f.initial, 100, "Trying", "", "", ""))
	f.expectRequestEvent(t, f.initial, 100, sipforge.TransactionReceive)
	end := sessionPrepareEnd(t, f.session, sip.MethodCancel, invite.Cause{})
	sessionSendEnd(t, end)
	cancel := f.read(t, "CANCEL")
	if !reliableContains(cancel, "Supported", "timer") || reliableContains(cancel, "Require", "timer") {
		t.Fatal("CANCEL did not carry its support-only timer advertisement")
	}
	requireSessionTimerFields(t, cancel, "", "", "")
	f.send(t, sessionResponse(cancel, 200, "OK", timerPeerTag, "", ""))
	f.send(t, sessionResponse(f.initial, 487, "Request Terminated", timerPeerTag, "", ""))
	ack := f.read(t, "ACK")
	sessionACKIdentity(t, ack, f.initial, timerPeerTag)
	if reliableContains(ack, "Supported", "timer") {
		t.Fatal("transaction failure ACK advertised a session timer")
	}
	sessionState(t, f.states, invite.Calling, invite.Disconnected)
	f.clock.assertIdle(t)
}

func TestSessionTimerInitialCorrectionSurvivesRedirect(t *testing.T) {
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false, func(options *invite.SessionOptions) {
			options.OnRedirect = func(*invite.Session, invite.RedirectEvent) invite.RedirectAction { return invite.RedirectFollow }
		})
	f.send(t, reliableResponse(f.initial, 422, "timer-minimum-before-redirect", "", "Min-SE: 120\r\n", ""))
	redirectReadACK(t, f.peer, f.initial, "timer-minimum-before-redirect")
	corrected := f.read(t, "INVITE")
	requireSessionTimerFields(t, corrected, "120", "120", "")
	target := "sip:redirected-timer@" + sessionPeerAddress(f.peer).String()
	f.send(t, redirectResponse(corrected, "timer-redirect", redirectContact(target, "")))
	redirectReadACK(t, f.peer, corrected, "timer-redirect")
	redirected := redirectReadInvite(t, f.peer, corrected, corrected, target, sessionHeader(corrected, "To"))
	requireSessionTimerFields(t, redirected, "120", "120", "")
	requireReinviteSDP(t, redirected, fullDescription)

	f.send(t, reliableResponse(redirected, 200, timerPeerTag, target, timerAllowUpdate+"Session-Expires: 120;refresher=uac\r\n", sessionAnswer))
	sessionState(t, f.states, invite.Calling, invite.Connecting)
	f.acknowledgeClient(t, redirected, false)
	sessionState(t, f.states, invite.Connecting, invite.Confirmed)
	requireReinviteSuccessfulMedia(t, f.media)
}

func TestSessionTimerNegotiatesBeyondTypedOptionListStorage(t *testing.T) {
	options := make([]string, 36)
	for i := range options {
		options[i] = fmt.Sprintf("extension-%d", i)
	}
	supported := "k: " + strings.Join(options, ", ") + ", TiMeR\r\n"
	f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
		ninetySecondTimer(invite.SessionTimerRequired), sipforge.TransactionServer, supported+"x: 120\r\n", false)
	success := f.sendServerSuccess(t, f.prepareServerSuccess(t))
	requireSessionTimerFields(t, success, "120", "", "uac")
	if !reliableContains(success, "Require", "timer") {
		t.Fatal("required responder did not negotiate timer at the end of a wide option list")
	}
	sessionState(t, f.states, invite.Null, invite.Connecting)
	f.ackServer(t)
}
