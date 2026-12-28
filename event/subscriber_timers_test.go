package event_test

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func (f *liveSubscriberFixture) establish(t *testing.T, grant uint32, state string) *sip.Message {
	t.Helper()
	request := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.respond(t, request, 200, "same", fmt.Sprintf("Expires: %d\r\n", grant))
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	f.state(t, event.Accepted)
	f.notify(t, request, "same", 1, f.earlyFields(t, request, state), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	return request
}

func TestSubscriberKeepsShorterNotificationDeadlineAndSeparateGrant(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond, T4: 20 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{RefreshLead: 25 * time.Millisecond})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	notifiedAt := time.Now()
	f.notify(t, req, "same", 1, f.earlyFields(t, req, "active;expires=2"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	early := f.sub.Info()
	if early.Deadline.Before(notifiedAt.Add(time.Second)) || early.Deadline.After(time.Now().Add(2*time.Second)) {
		t.Fatalf("short notification deadline = %v, sent at %v", early.Deadline, notifiedAt)
	}
	f.respond(t, req, 200, "same", "Expires: 11\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionProtocolTimer, 200)
	if got := f.sub.Info(); got.State != event.Active || !got.Deadline.Equal(early.Deadline) || got.Expires != 11 {
		t.Fatalf("late SUBSCRIBE response changed the effective deadline or lost the grant: early=%+v late=%+v", early, got)
	}
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "active"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	f.notifyTransmitted(t, "same", 2)
	out, err := f.sub.PrepareSubscribe(event.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	requireSubscribeExpiry(t, out.Message(), 11)
	if got := f.sub.Info(); !got.Deadline.Equal(early.Deadline) {
		t.Fatalf("omitted NOTIFY expiry changed the deadline: got=%v want=%v", got.Deadline, early.Deadline)
	}
}

func TestSubscriberRefreshFailurePreservesOrEndsItsGrant(t *testing.T) {
	for _, code := range []int{408, 481, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond, T4: 20 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{})
			f.establish(t, 30, "active;expires=20")
			before := f.sub.Info()
			if before.Deadline.IsZero() {
				t.Fatal("established subscription has no deadline")
			}
			refresh := f.send(t, event.SubscribeOptions{Expires: 40, HasExpires: true})
			requireSubscribeExpiry(t, refresh, 40)
			f.respond(t, refresh, code, "same", "")
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, code)
			if code == 481 {
				f.state(t, event.Terminated)
				if got := f.sub.Info(); got.State != event.Terminated || !got.Deadline.IsZero() {
					t.Fatalf("fatal refresh response spent the wrong grant: %+v", got)
				}
				return
			}
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionProtocolTimer, code)
			if got := f.sub.Info(); got.State != event.Active || !got.Deadline.Equal(before.Deadline) {
				t.Fatalf("rejected refresh altered the previous lease: before=%+v after=%+v", before, got)
			}
			again := f.send(t, event.SubscribeOptions{})
			requireSubscribeExpiry(t, again, 30)
			f.respond(t, again, 200, "same", "Expires: 30\r\n")
		})
	}
}

func TestSubscriberTimerNTerminatesUnconfirmedAttempts(t *testing.T) {
	for _, phase := range []string{"initial", "refresh", "unsubscribe"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			const t1 = 20 * time.Millisecond
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1, T4: 20 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{FinalWait: 5 * time.Second})
			if phase != "initial" {
				f.establish(t, 90, "active;expires=60")
			}
			expiry := uint32(80)
			if phase == "unsubscribe" {
				expiry = 0
			}
			start := time.Now()
			request := f.send(t, event.SubscribeOptions{Expires: expiry, HasExpires: true})
			requireSubscribeExpiry(t, request, expiry)
			if phase == "initial" {
				f.state(t, event.Sent)
			}
			f.respond(t, request, 200, "same", fmt.Sprintf("Expires: %d\r\n", expiry))
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
			if phase == "initial" {
				f.state(t, event.Accepted)
			} else if info := f.sub.Info(); info.State != event.Active {
				t.Fatalf("success without a NOTIFY ended the active usage: %+v", info)
			}
			stopped := f.state(t, event.Terminated)
			if elapsed := time.Since(start); elapsed < 63*t1 || stopped.Reason != "timeout" {
				t.Fatalf("Timer N termination at %v: %+v", elapsed, stopped)
			}
			if got := f.sub.Info(); got.State != event.Terminated || got.Reason != "timeout" || !got.Deadline.IsZero() {
				t.Fatalf("unconfirmed usage retained activity: %+v", got)
			}
		})
	}
}

func TestSubscriberFetchAllowsTerminalNotificationBeforeOrAfterResponse(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprintf("notification early=%t", early), func(t *testing.T) {
			type observed struct {
				body  string
				prior event.State
				retry uint32
				err   error
			}
			notification := make(chan observed, 1)
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond, T4: 20 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90, MediaTypes: []string{"text/plain"}},
				event.SubscriberOptions{
					OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
						request, err := incoming.Request.Clone()
						var body string
						if err == nil && request.Body() != nil {
							body = string(request.Body().Bytes())
						}
						notification <- observed{body: body, prior: incoming.Prior, retry: incoming.Subscription.RetryAfter, err: err}
						return event.NotifyResponse{}
					},
				})
			request := f.send(t, event.SubscribeOptions{HasExpires: true})
			requireSubscribeExpiry(t, request, 0)
			f.state(t, event.Sent)
			answer := func() { f.respond(t, request, 200, "same", "Expires: 0\r\n") }
			prior := event.Sent
			if !early {
				answer()
				f.state(t, event.Accepted)
				prior = event.Accepted
			}
			fields := f.earlyFields(t, request, "terminated;reason=probation;expires=60;retry-after=15")
			var body string
			if early {
				fields += "Content-Type: text/plain\r\n"
				body = "resource state"
			}
			f.notify(t, request, "same", 1, fields, body)
			f.readFinal(t, 200, "1 NOTIFY")
			if got := waitEventValue(t, notification); got != (observed{body: body, prior: prior, retry: 15}) {
				t.Fatalf("terminal NOTIFY callback = %+v", got)
			}
			if got := f.state(t, event.Terminated); got.Reason != "probation" {
				t.Fatalf("terminal NOTIFY reason = %q", got.Reason)
			}
			if early {
				answer()
			}
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionProtocolTimer, 200)
			info := f.sub.Info()
			if info.State != event.Terminated || info.Reason != "probation" || !info.Deadline.IsZero() || len(f.sub.Branches()) != 0 {
				t.Fatalf("fetch left a persistent usage: %+v branches=%+v", info, f.sub.Branches())
			}
		})
	}
}

func TestSubscriberRejectedNotifyTriggersUnsubscribe(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{
			RejectedWait: 80 * time.Millisecond,
			OnNotify: func(_ *event.Subscriber, incoming event.NotifyEvent) event.NotifyResponse {
				if string(incoming.Subscription.State) == "terminated" {
					return event.NotifyResponse{StatusCode: 403}
				}
				return event.NotifyResponse{}
			},
		})
	req := f.establish(t, 90, "active;expires=60")
	seed := f.sub.Info()
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "terminated;reason=deactivated"), "")
	f.readFinal(t, 403, "2 NOTIFY")
	if got := f.sub.Info(); got.State != event.Active || !got.Deadline.Equal(seed.Deadline) {
		t.Fatalf("rejected NOTIFY altered live grant: before=%+v after=%+v", seed, got)
	}
	unsubscribe := f.readMethod(t, "SUBSCRIBE")
	requireSubscribeExpiry(t, unsubscribe, 0)
	if to := eventValue(t, unsubscribe, sip.HeaderTo); !strings.HasSuffix(to, ";tag=same") {
		t.Fatalf("automatic unsubscribe To = %q", to)
	}
	if got := eventValue(t, unsubscribe, sip.HeaderEvent); got != eventValue(t, req, sip.HeaderEvent) {
		t.Fatalf("automatic unsubscribe Event = %s", got)
	}
	f.respond(t, unsubscribe, 200, "same", "Expires: 0\r\n")
}

func TestSubscriberRenewsWithStoredGrantBeforeShortExpiry(t *testing.T) {
	for _, callback := range []bool{false, true} {
		t.Run(fmt.Sprintf("application callback=%t", callback), func(t *testing.T) {
			t.Parallel()
			type renewal struct {
				change event.RenewalEvent
				err    error
			}
			observed := make(chan renewal, 2)
			options := event.SubscriberOptions{}
			var send event.SubscribeSendOptions
			ctx := t.Context()
			if callback {
				options.OnRenew = func(sub *event.Subscriber, change event.RenewalEvent) {
					out, err := sub.PrepareSubscribe(event.SubscribeOptions{Dialog: change.Dialog})
					if err == nil {
						err = sub.SendSubscribe(ctx, out, send)
						if err != nil {
							out.Release()
						}
					}
					observed <- renewal{change, err}
				}
			}
			f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
				event.Package{Name: "example", DefaultExpires: 90}, options)
			send.Transport = f.transport
			send.Peer = f.peer.LocalAddr().(*net.UDPAddr).AddrPort()
			f.establish(t, 11, "active;expires=2")
			original := f.sub.Info()
			if callback {
				got := waitEventValue(t, observed)
				if got.err != nil || got.change.Dialog != original.Dialog || got.change.Expires != 11 ||
					!got.change.Deadline.Equal(original.Deadline) {
					t.Fatalf("renewal callback = %+v lease=%+v", got, original)
				}
			}
			refresh := f.readMethod(t, "SUBSCRIBE")
			if !time.Now().Before(original.Deadline) {
				t.Fatalf("renewal request missed the original deadline %v", original.Deadline)
			}
			requireSubscribeExpiry(t, refresh, 11)
			f.respond(t, refresh, 200, "same", "Expires: 11\r\n")
			f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
			f.notify(t, refresh, "same", 2, f.earlyFields(t, refresh, "active;expires=10"), "")
			f.readFinal(t, 200, "2 NOTIFY")
			requireQuietSubscribePeer(t, f.peer)
			select {
			case repeated := <-observed:
				t.Fatalf("duplicate renewal callback: %+v", repeated)
			default:
			}
		})
	}
}

func TestSubscriberTimerNClosesOriginalForkWindowOnly(t *testing.T) {
	const t1 = 20 * time.Millisecond
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: t1, T4: 20 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90, AllowForks: true}, event.SubscriberOptions{})
	req := f.send(t, event.SubscribeOptions{})
	sentAt := time.Now()
	f.state(t, event.Sent)
	f.respond(t, req, 200, "a", "Expires: 90\r\n")
	f.state(t, event.Accepted)

	// A confirmation substantially later than submission cannot restart the
	// original admission window. Its lease outlives that window.
	first := time.NewTimer(time.Until(sentAt.Add(500 * time.Millisecond)))
	defer first.Stop()
	<-first.C
	f.notify(t, req, "a", 1, f.earlyFields(t, req, "active;expires=60"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	f.notify(t, req, "b", 1, f.earlyFields(t, req, "pending;expires=60"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Pending)

	window := time.NewTimer(time.Until(sentAt.Add(64*t1 + 100*time.Millisecond)))
	defer window.Stop()
	<-window.C
	f.notify(t, req, "c", 1, f.earlyFields(t, req, "active;expires=60"), "")
	f.readFinal(t, 481, "1 NOTIFY")
	for _, tag := range []string{"a", "b"} {
		if got, found := f.sub.InfoFor(subscriptionKey(f, tag)); !found || (got.State != event.Active && got.State != event.Pending) {
			t.Fatalf("Timer N spent a confirmed branch %q: %+v present=%t", tag, got, found)
		}
	}
	f.notify(t, req, "a", 2, f.earlyFields(t, req, "active"), "")
	f.readFinal(t, 200, "2 NOTIFY")
}

func TestSubscriberAdmitsLiveForkAfterEarlyTerminatedFork(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90, AllowForks: true}, event.SubscriberOptions{})
	req := f.send(t, event.SubscribeOptions{})
	f.state(t, event.Sent)
	f.notify(t, req, "a", 1, f.earlyFields(t, req, "terminated;reason=rejected"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Terminated)
	if got := f.sub.Branches(); len(got) != 0 {
		t.Fatalf("initially terminated fork created an ongoing usage: %+v", got)
	}
	f.respond(t, req, 200, "a", "Expires: 50\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	f.notify(t, req, "b", 1, f.earlyFields(t, req, "active;expires=60"), "")
	f.readFinal(t, 200, "1 NOTIFY")
	f.state(t, event.Active)
	if got := f.sub.Branches(); len(got) != 1 || got[0].Dialog != subscriptionKey(f, "b") || got[0].Expires == 50 {
		t.Fatalf("live fork inherited terminated state or matched grant: %+v", got)
	}
}

func TestSubscriberUnsubscribeRemainsTerminatedAfterLateSuccess(t *testing.T) {
	f := newLiveSubscriber(t, sipforge.TransactionTimers{T1: 500 * time.Millisecond, T4: 20 * time.Millisecond},
		event.Package{Name: "example", DefaultExpires: 90}, event.SubscriberOptions{FinalWait: 50 * time.Millisecond})
	req := f.establish(t, 90, "active;expires=60")
	unsubscribe := f.send(t, event.SubscribeOptions{HasExpires: true})
	requireSubscribeExpiry(t, unsubscribe, 0)
	f.notify(t, req, "same", 2, f.earlyFields(t, req, "terminated;reason=deactivated"), "")
	f.readFinal(t, 200, "2 NOTIFY")
	if got := f.state(t, event.Terminated); got.Reason != "deactivated" {
		t.Fatalf("unsubscribe termination cause = %q", got.Reason)
	}
	f.respond(t, unsubscribe, 200, "same", "Expires: 0\r\n")
	f.txEvent(t, sipforge.TransactionClient, "SUBSCRIBE", sipforge.TransactionReceive, 200)
	if got := f.sub.Info(); got.State != event.Terminated || got.Reason != "deactivated" || !got.Deadline.IsZero() {
		t.Fatalf("late unsubscribe response changed the outcome: %+v", got)
	}
	unexpectedWait := time.NewTimer(80 * time.Millisecond)
	defer unexpectedWait.Stop()
	select {
	case changed := <-f.states:
		t.Fatalf("unsubscribe reported another state after late success: %+v", changed)
	case <-unexpectedWait.C:
	}
}
