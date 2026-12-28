package invite_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteUASQueuedResponseSurvivesFailedTrying(t *testing.T) {
	const sequence = sessionRequestSequence + 1
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	answer := pionDescription(t, []byte(reinviteChangedAnswer))
	replacement, err := invite.NewDescriptionBody(pionDescription(t, []byte(sessionAnswer)))
	if err != nil {
		t.Fatal(err)
	}
	vetoTrying := errors.New("test rejected automatic Trying")
	submitted := make(chan error, 1)
	failures := make(chan sipforge.TransactionEvent, 4)
	ctx := t.Context()
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(session *invite.Session, _ invite.ReinviteEvent) invite.ReinviteMode {
			out, err := session.PrepareReinviteResponse(183, "", answer)
			if err == nil {
				err = session.SendReinviteResponse(ctx, out)
			}
			if err != nil {
				out.Release()
			}
			submitted <- err
			return invite.ReinviteManual
		},
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if tx.Info().CSeq == sequence && event.Kind == sipforge.TransactionTransportFailure {
				failures <- event
			}
		},
	})
	dialog := f.session.Dialog()
	defer dialog.Release()
	if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
		Name: "reinvite-test-response-admission",
		TransmitResponse: func(out *sipforge.SendContext) error {
			switch out.Message().StatusCode() {
			case 100:
				return vetoTrying
			case 183:
				return out.Message().SetBody(replacement)
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	f.send(t, f.request("INVITE", "admission", sequence, sdpField, marshalDescription(t, offer)))
	if err := sessionEvent(t, submitted); err != nil {
		t.Fatalf("queue provisional response: %v", err)
	}
	trying := sessionEvent(t, failures)
	if trying.AttemptedStatusCode != 100 || !errors.Is(trying.Err, vetoTrying) {
		t.Fatalf("automatic Trying failure = %+v", trying)
	}
	provisional := sessionEvent(t, failures)
	if provisional.AttemptedStatusCode != 183 || !errors.Is(provisional.Err, invite.ErrInvalidDescription) {
		t.Fatalf("provisional SDP veto = %+v", provisional)
	}
	f.answer(t, 200, "", answer)
	_, success := f.response(t, sequence, 200)
	requireReinviteSDP(t, success, reinviteChangedAnswer)
	f.send(t, f.request("ACK", "admission-ack", sequence, "", nil))
	requireReinviteSuccessfulMedia(t, f.media)
}

func TestReinviteUASBYESettlesPendingInboundExchange(t *testing.T) {
	for _, test := range []struct {
		name                          string
		localBYE, executed, busyWrite bool
	}{
		{name: "peer BYE before execution"},
		{name: "local BYE before execution", localBYE: true},
		{name: "peer BYE after execution", executed: true},
		{name: "local BYE after execution", localBYE: true, executed: true},
		{name: "peer BYE retries 487 after write capacity", busyWrite: true},
		{name: "local BYE retries executed success after write capacity", localBYE: true, executed: true, busyWrite: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const sequence = sessionRequestSequence + 1
			controls := make(chan struct{}, 1)
			f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
				OnReinvite: func(_ *invite.Session, _ invite.ReinviteEvent) invite.ReinviteMode {
					controls <- struct{}{}
					return invite.ReinviteManual
				},
			})
			f.send(t, f.request("INVITE", "pending-at-end", sequence, sdpField, []byte(reinviteChangedOffer)))
			sessionEvent(t, controls)
			f.response(t, sequence, 100)
			want := 487
			if test.executed {
				if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
					t.Fatal(err)
				}
				if err := f.session.MarkReinviteExecuted(); err != nil {
					t.Fatal(err)
				}
				want = 200
			}
			var saturated atomic.Bool
			if test.busyWrite {
				dialog := f.session.Dialog()
				defer dialog.Release()
				if _, err := dialog.Endpoint().RegisterModule(sipforge.Module{
					Name: "reinvite-test-end-write-capacity",
					TransmitResponse: func(out *sipforge.SendContext) error {
						message := out.Message()
						if message.StatusCode() == want && strings.HasSuffix(sessionHeader(message, "CSeq"), " INVITE") &&
							saturated.CompareAndSwap(false, true) {
							return sipforge.ErrEndpointCapacity
						}
						return nil
					},
				}); err != nil {
					t.Fatal(err)
				}
			}
			if test.localBYE {
				end, err := f.session.PrepareEnd(invite.Cause{})
				if err != nil {
					t.Fatal(err)
				}
				defer end.Release()
				if err := end.Send(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				f.send(t, f.request("BYE", "ending-bye", sequence+1, "", nil))
			}

			bye, final := false, false
			for !bye || !final {
				wire, message := sessionUDPRead(t, f.peer)
				switch {
				case test.localBYE && message.Method().Kind() == sip.MethodBye:
					bye = true
					f.send(t, sessionResponse(message, 200, "OK", "", "", ""))
				case !test.localBYE && message.StatusCode() == 200 && strings.HasSuffix(sessionHeader(message, "CSeq"), " BYE"):
					bye = true
				case !message.IsRequest() && message.StatusCode() == want && strings.HasSuffix(sessionHeader(message, "CSeq"), " INVITE"):
					final = true
					branch := "pending-at-end"
					if test.executed {
						requireReinviteSDP(t, message, reinviteChangedAnswer)
						branch = "ending-success-ack"
					}
					f.send(t, f.request("ACK", branch, sequence, "", nil))
				default:
					t.Fatalf("unexpected SIP after BYE %q", wire)
				}
			}
			sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
			f.checkMedia(t, sessionAnswer, fullDescription)
			sessionNoEvent(t, f.media)
			if test.busyWrite && !saturated.Load() {
				t.Fatal("terminal response did not exercise the capacity failure")
			}
		})
	}
}

func TestReinviteUASRefusalOutlivesBYEAndLastApplicationHandle(t *testing.T) {
	const sequence = sessionRequestSequence + 1
	destroyed := make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond, T4: 20 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.State == sipforge.TransactionDestroyed && tx.Info().CSeq == sequence &&
				tx.Info().Method.Kind() == sip.MethodInvite {
				destroyed <- struct{}{}
			}
		},
	})
	dialog := f.session.Dialog()
	defer dialog.Release()
	endpoint := dialog.Endpoint()
	ingress, err := endpoint.StartUDP(sessionLoopback, sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ingress.Release()
	trying, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	fencedBYE := make(chan struct{}, 1)
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name: "reinvite-test-refusal-lifetime",
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 100 && strings.HasSuffix(sessionHeader(out.Message(), "CSeq"), " INVITE") {
				close(trying)
				<-unblock
			}
			return nil
		},
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() == sip.MethodOptions {
				fencedBYE <- struct{}{}
				return true
			}
			return false
		},
	}); err != nil {
		t.Fatal(err)
	}

	end, err := f.session.PrepareEnd(invite.Cause{})
	if err != nil {
		t.Fatal(err)
	}
	defer end.Release()
	if err := end.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	// Use a second ingress lane for the blocked Trying so the original
	// transport can finish processing the successful BYE independently.
	sessionUDPWrite(t, f.peer, ingress.LocalAddr(), f.request("INVITE", "refused-after-bye", sequence, "", nil))
	sessionEvent(t, trying)
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	f.session.Release()
	f.send(t, f.request("OPTIONS", "fence-bye-lane", sequence+1, "", nil))
	sessionEvent(t, fencedBYE)

	release()
	f.response(t, sequence, 481)
	sessionUDPWrite(t, f.peer, ingress.LocalAddr(), f.request("ACK", "refused-after-bye", sequence, "", nil))
	sessionEvent(t, destroyed)
}

func TestReinviteUASRefusalRetiresDeferredResponseRoute(t *testing.T) {
	const sequence = sessionRequestSequence + 1
	destroyed := make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 50 * time.Millisecond, TD: 140 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnTransaction: func(_ *invite.Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.State == sipforge.TransactionDestroyed && tx.Info().CSeq == sequence &&
				tx.Info().Method.Kind() == sip.MethodInvite {
				destroyed <- struct{}{}
			}
		},
	})
	end, err := f.session.PrepareEnd(invite.Cause{})
	if err != nil {
		t.Fatal(err)
	}
	defer end.Release()
	if err := end.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, bye := sessionUDPRequest(t, f.peer, sip.MethodBye)
	dialog := f.session.Dialog()
	defer dialog.Release()
	locations := make(chan sipforge.RouteTarget, 2)
	canceled := make(chan error, 2)
	if err := dialog.Endpoint().SetLocationProvider(func(ctx context.Context, target sipforge.RouteTarget, _ func([]sipforge.LocationCandidate, error)) {
		locations <- target
		context.AfterFunc(ctx, func() { canceled <- context.Cause(ctx) })
	}); err != nil {
		t.Fatal(err)
	}
	request := f.request("INVITE", "refused-deferred-via", sequence, "", nil)
	request = []byte(strings.Replace(string(request), ";rport", ";maddr=responses.example.test", 1))
	f.send(t, request)
	if route := sessionEvent(t, locations); route.Host != "responses.example.test" {
		t.Fatalf("refused re-INVITE used route %+v", route)
	}
	f.send(t, sessionResponse(bye, 200, "OK", "", "", ""))
	sessionState(t, f.states, invite.Confirmed, invite.Disconnected)
	f.session.Release()
	sessionEvent(t, destroyed)
	if err := sessionEvent(t, canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("deferred response route cancellation = %v", err)
	}
}

func TestReinviteUASAutomaticSuccessAfterBusyDialogLane(t *testing.T) {
	const sequence = sessionRequestSequence + 1
	controls := make(chan struct{}, 1)
	f := establishReinvite(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond}, sipforge.TransactionServer, invite.SessionOptions{
		OnReinvite: func(_ *invite.Session, _ invite.ReinviteEvent) invite.ReinviteMode {
			controls <- struct{}{}
			return invite.ReinviteAutomatic
		},
	})
	dialog := f.session.Dialog()
	defer dialog.Release()
	entered, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	usage, err := dialog.AddUsage(sipforge.DialogUsageOptions{
		Method: sip.MethodOptions,
		Receive: func(_ *sipforge.Dialog, _ *sipforge.ReceiveContext) bool {
			close(entered)
			<-unblock
			return true
		},
		OnTransaction: func(_ *sipforge.Dialog, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
			if event.Kind == sipforge.TransactionReceive {
				_ = tx.TerminateAfter(time.Nanosecond, 0)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()

	request := f.request("INVITE", "wait-for-answer", sequence, sdpField, []byte(reinviteChangedOffer))
	f.send(t, request)
	sessionEvent(t, controls)
	f.response(t, sequence, 100)
	// A repeated Trying establishes that the original transaction lane
	// processed its first request before the separate OPTIONS enters.
	f.send(t, request)
	f.response(t, sequence, 100)
	f.send(t, f.request("OPTIONS", "occupy-dialog-usage", sequence+1, "", nil))
	sessionEvent(t, entered)
	if err := f.session.SetAnswer(pionDescription(t, []byte(reinviteChangedAnswer))); err != nil {
		t.Fatal(err)
	}
	release()
	_, success := f.response(t, sequence, 200)
	requireReinviteSDP(t, success, reinviteChangedAnswer)
	f.send(t, f.request("ACK", "ack-after-busy-dialog-usage", sequence, "", nil))
	requireReinviteSuccessfulMedia(t, f.media)
}
