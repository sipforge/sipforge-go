package registration

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
)

func TestRegistrationRefreshDelayMatchesLeadBounds(t *testing.T) {
	for _, tc := range []struct {
		name        string
		grant, lead time.Duration
		delay       time.Duration
	}{
		{"ordinary lead", 28 * time.Second, 5 * time.Second, 23 * time.Second},
		{"shorter lead", 8 * time.Second, 2 * time.Second, 6 * time.Second},
		{"bounded five seconds", 8 * time.Second, 5 * time.Second, 5 * time.Second},
		{"lead exceeding grant", 8 * time.Second, 10 * time.Second, 5 * time.Second},
		{"short grant", 3 * time.Second, time.Second, 2 * time.Second},
		{"default keeps a positive lead", 8 * time.Second, 0, 5 * time.Second},
		{"one-second grant", time.Second, 0, 500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := registrationRefreshDelay(tc.grant, tc.lead); got != tc.delay || got >= tc.grant {
				t.Fatalf("grant %v and lead %v: delay = %v, want %v before expiry", tc.grant, tc.lead, got, tc.delay)
			}
		})
	}
}

func TestRegistrationRefreshInfoReportsBoundedScheduledDelay(t *testing.T) {
	for _, tc := range []struct {
		name        string
		grant       uint32
		lead, delay time.Duration
	}{
		{"ordinary lead", 28, 5 * time.Second, 23 * time.Second},
		{"bounded five seconds", 8, 5 * time.Second, 5 * time.Second},
		{"lead exceeding grant", 8, 10 * time.Second, 5 * time.Second},
		{"short grant", 3, time.Second, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Contacts = registrationTestContacts(t, "<sip:device@example.test>")
			client := registrationTestNew(t, f.endpoint, options)
			send, events := registrationTestCompletion(t)
			send.AutoRefresh, send.RefreshLead = true, tc.lead
			registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
			request := registrationTestRead(t, f)
			beforeReply := time.Now()
			registrationTestReply(t, f, request, 200, "OK",
				fmt.Sprintf("Contact: <sip:device@example.test>;expires=%d\r\n", tc.grant))
			completion := endpointAwait(t, events)
			info := completion.state
			if completion.result.Err != nil || !info.AutoRefresh || !info.RefreshScheduled ||
				info.Granted != (Expiry{Seconds: tc.grant, Present: true}) || info.RefreshIn > tc.delay ||
				info.RefreshIn < tc.delay-time.Since(beforeReply) {
				t.Fatalf("grant %ds with lead %v: info %+v, want scheduled delay near %v", tc.grant, tc.lead, info, tc.delay)
			}
		})
	}
}

func TestRegistrationRefreshRenewsGroupedGrantsOnEarliestDeadline(t *testing.T) {
	f := registrationTestRetryFixture(t)
	bound := startEndpointUDPTest(t, f.endpoint, udpEndpointTestBind, sipforge.UDPOptions{})
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:first@example.test>;q=0.5", "<sip:second@example.test>")
	options.Expires = Expiry{Seconds: 40, Present: true}
	client := registrationTestNew(t, f.endpoint, options)
	if err := client.SetUDPTransport(bound); err != nil {
		t.Fatal(err)
	}
	selected := f.transport.Retain()
	if selected == nil {
		t.Fatal("could not retain explicit registration transport")
	}
	t.Cleanup(func() {
		if selected != nil {
			selected.Release()
		}
	})
	send, events := registrationTestCompletion(t)
	send.AutoRefresh = true
	send.Transport = selected
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	selected.Release()
	selected = nil
	first := registrationTestRead(t, f)
	registrationTestReply(t, f, first, 200, "OK",
		"Contact: <sip:first@example.test>;expires=28, <sip:second@example.test>, <sip:another@example.test>;expires=0\r\n"+
			"Expires: 1\r\n")
	installed := endpointAwait(t, events)
	wantGrant := Expiry{Seconds: 1, Present: true}
	if installed.result.Err != nil || installed.result.Granted != wantGrant || !installed.state.AutoRefresh ||
		!installed.state.RefreshScheduled || installed.state.RefreshIn <= 0 || installed.state.RefreshIn > 500*time.Millisecond {
		t.Fatalf("first completion = %+v, info %+v", installed.result, installed.state)
	}
	client.ReleaseLastTransport()
	second := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, second)
	if !slices.Equal(registrationTestBindings(t, first.message), registrationTestBindings(t, second.message)) ||
		registrationTestExpires(t, second.message) != options.Expires {
		t.Fatalf("refresh altered the requested Contacts or expiration: %q", second.wire)
	}
	registrationTestReply(t, f, second, 200, "OK", "")
	renewed := endpointAwait(t, events)
	if renewed.result.Err != nil || renewed.result.Code != 200 || renewed.result.CSeq != second.cseq ||
		renewed.result.Granted.Present || renewed.state.RefreshScheduled {
		t.Fatalf("second completion = %+v, info %+v", renewed.result, renewed.state)
	}
}

func TestRegistrationRefreshStopsBeforeItsFormerDeadline(t *testing.T) {
	for _, name := range []string{"explicit removal", "caller cancellation", "client destruction", "endpoint shutdown", "manual update disables refresh"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := registrationTestRetryFixture(t)
			options := registrationTestOptions(t, registrationTestTarget)
			options.Contacts = registrationTestContacts(t, "<sip:device@example.test>")
			options.Expires = Expiry{Seconds: 40, Present: true}
			client := registrationTestNew(t, f.endpoint, options)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			send, events := registrationTestCompletion(t)
			send.AutoRefresh = true
			out := registrationTestPrepare(t, client, Update)
			if _, err := client.Send(ctx, out, send); err != nil || out.Message() != nil {
				t.Fatalf("initial REGISTER admission = %v, caller owned %t", err, out.Message() != nil)
			}
			first := registrationTestRead(t, f)
			const positiveGrant = "Contact: <sip:device@example.test>;expires=1\r\n"
			registrationTestReply(t, f, first, 200, "OK", positiveGrant)
			firstResult := endpointAwait(t, events)
			if firstResult.result.Err != nil || !firstResult.state.RefreshScheduled {
				t.Fatalf("initial refresh not scheduled: %+v", firstResult)
			}
			noWireUntil := time.Now().Add(firstResult.state.RefreshIn + 120*time.Millisecond)
			switch name {
			case "explicit removal", "manual update disables refresh":
				mode, response := Update, positiveGrant
				want := Expiry{Seconds: 1, Present: true}
				if name == "explicit removal" {
					mode, response = UnregisterAll, "Expires: 30\r\n"
					want.Seconds = 0
				}
				manual, done := registrationTestCompletion(t)
				pending := registrationTestPrepare(t, client, mode)
				if mode == Update {
					rejected := manual
					rejected.RefreshLead = -time.Second
					if _, err := client.Send(t.Context(), pending, rejected); !errors.Is(err, ErrInvalidRequest) || pending.Message() == nil {
						t.Fatalf("rejected update = %v, caller owns %t", err, pending.Message() != nil)
					}
					if info := client.Info(); info.Busy || !info.AutoRefresh || !info.RefreshScheduled {
						t.Fatalf("rejected update replaced the automatic plan: %+v", info)
					}
				}
				registrationTestAdmit(t, client, pending, manual)
				keepSchedule := mode == UnregisterAll
				if info := client.Info(); !info.Busy || info.AutoRefresh != keepSchedule || info.RefreshScheduled != keepSchedule {
					t.Fatalf("pending mode %v left wrong automatic plan: %+v", mode, info)
				}
				next := registrationTestRead(t, f)
				registrationTestNewAttempt(t, first, next)
				if mode == UnregisterAll {
					if got := registrationTestExpires(t, next.message); got != (Expiry{Present: true}) {
						t.Fatalf("unregistration request expiry: %+v", got)
					}
				}
				registrationTestReply(t, f, next, 200, "OK", response)
				ended := endpointAwait(t, done)
				if r := ended.result; r.Code != 200 || r.Err != nil || r.Unregister != (mode == UnregisterAll) || r.Granted != want || ended.state.RefreshScheduled {
					t.Fatalf("manual operation = %+v, info %+v", r, ended.state)
				}
				if mode == UnregisterAll && ended.result.Expires != (Expiry{Seconds: 30, Present: true}) {
					t.Fatalf("unregistration must preserve raw response interval: %+v", ended.result)
				}
			case "caller cancellation":
				cancel()
			case "client destruction":
				if err := client.Destroy(false); err != nil {
					t.Fatal(err)
				}
			case "endpoint shutdown":
				if err := f.endpoint.Close(); err != nil {
					t.Fatal(err)
				}
			}
			requireNonInviteServerUDPQuietUntil(t, f.first, noWireUntil)
			if info := client.Info(); info.RefreshScheduled || info.Busy {
				t.Fatalf("canceled refresh kept an active operation or schedule: %+v", info)
			}
			endpointQuiet(t, events)
		})
	}
}

func TestRegistrationRefreshParksBehindReservation(t *testing.T) {
	f := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:device@example.test>")
	options.Expires = Expiry{Seconds: 40, Present: true}
	client := registrationTestNew(t, f.endpoint, options)
	send, events := registrationTestCompletion(t)
	send.AutoRefresh = true
	registrationTestAdmit(t, client, registrationTestPrepare(t, client, Update), send)
	first := registrationTestRead(t, f)
	registrationTestReply(t, f, first, 200, "OK", "Contact: <sip:device@example.test>;expires=1\r\n")
	firstResult := endpointAwait(t, events)
	if firstResult.result.Err != nil || !firstResult.state.RefreshScheduled || firstResult.state.RefreshIn <= 0 {
		t.Fatalf("initial refresh not scheduled: %+v", firstResult)
	}
	reserved := registrationTestPrepare(t, client, Update)
	if err := client.Reserve(reserved); err != nil {
		t.Fatal(err)
	}
	requireNonInviteServerUDPQuietUntil(t, f.first, time.Now().Add(firstResult.state.RefreshIn+100*time.Millisecond))
	info := client.Info()
	if !info.Busy || !info.RefreshScheduled || info.RefreshIn != 0 {
		t.Fatalf("due refresh was lost behind reservation: %+v", info)
	}
	client.CancelReservation()
	next := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, next)
	registrationTestReply(t, f, next, 200, "OK", "")
	endpointAwait(t, events)
}

func TestRegistrationRefreshRejectsNegativeLeadBeforeAdmission(t *testing.T) {
	f := registrationTestRetryFixture(t)
	client := registrationTestNew(t, f.endpoint, registrationTestOptions(t, registrationTestTarget))
	out := registrationTestPrepare(t, client, Update)
	send, events := registrationTestCompletion(t)
	send.AutoRefresh = true
	send.RefreshLead = -time.Second
	if _, err := client.Send(t.Context(), out, send); !errors.Is(err, ErrInvalidRequest) || out.Message() == nil || client.Info().Busy {
		t.Fatalf("negative lead error = %v, caller owned %t, state %+v", err, out.Message() != nil, client.Info())
	}
	requireEndpointUDPQuiet(t, f.first)
	endpointQuiet(t, events)
}
