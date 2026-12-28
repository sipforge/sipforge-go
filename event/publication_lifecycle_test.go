package event_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func submitLifecyclePublication(t *testing.T, f *publicationFixture, draft *event.PublicationRequest, token any, want ...event.PublicationAdmission) {
	t.Helper()
	got, err := f.client.SubmitPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport, Token: token})
	if err != nil || !slices.Contains(want, got) || draft.Message() != nil {
		t.Fatalf("publication admission=%v err=%v live draft=%t, want admission=%v", got, err, draft.Message() != nil, want)
	}
}

func lifecyclePublicationResult(t *testing.T, f *publicationFixture, operation event.PublicationOperation, token any) event.PublicationResult {
	t.Helper()
	got := waitEventValue(t, f.completed)
	if token == nil {
		token = f.token
	}
	if got.client != f.client || got.result.Operation != operation || got.result.Token != token {
		t.Fatalf("publication completion context = %+v, want operation=%v token=%v", got, operation, token)
	}
	return got.result
}

func lifecyclePublicationFinal(t *testing.T, f *publicationFixture, operation event.PublicationOperation, token any, status int, reason string) event.PublicationResult {
	t.Helper()
	got := lifecyclePublicationResult(t, f, operation, token)
	if got.Err != nil || got.Response == nil || got.Response.StatusCode() != status || got.StatusCode != status || got.Reason != reason {
		t.Fatalf("received final %d %q recorded as %+v", status, reason, got)
	}
	return got
}

func lifecycleGrant(t *testing.T, f *publicationFixture, request *sip.Message, operation event.PublicationOperation, token any, tag string, expiry uint32) event.PublicationResult {
	t.Helper()
	replyPublication(t, f.peer, f.transport, request, 200, "Granted",
		fmt.Sprintf("Expires: %d\r\nSIP-ETag: %s\r\n", expiry, tag))
	return lifecyclePublicationFinal(t, f, operation, token, 200, "Granted")
}

func lifecycleSetPreference(t *testing.T, client *event.PublicationClient, expires uint32, policy string) {
	t.Helper()
	if err := client.SetExpires(expires, true); err != nil {
		t.Fatal(err)
	}
	row, err := sip.NewGenericHeader([]byte("X-Publication-Policy"), []byte(policy))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetHeaders([]sip.Header{row}); err != nil {
		t.Fatal(err)
	}
}

func lifecycleCheckPolicy(t *testing.T, request *sip.Message, want string) {
	t.Helper()
	if got := publicationHeaderValues(request, "X-Publication-Policy"); len(got) != 1 || got[0] != want {
		t.Fatalf("wire publication policy=%q, want %q", got, want)
	}
}

func TestPublicationLifecycleFIFOAfterProvisionalAndReentrantCompletion(t *testing.T) {
	const leadToken, firstToken, secondToken, reentrantToken = "leader", "first queued", "second queued", "callback queued"
	firstCallback := make(chan error, 1)
	resume := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	ctx := t.Context()
	var transport *sipforge.Transport
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
		Expires: 90, HasExpires: true,
		OnComplete: func(client *event.PublicationClient, result event.PublicationResult) {
			if result.Token != leadToken {
				return
			}
			draft, err := client.PreparePublish(event.PublicationRefresh)
			if err == nil {
				var admission event.PublicationAdmission
				admission, err = client.SubmitPublish(ctx, draft, event.PublicationSendOptions{Transport: transport, Token: reentrantToken})
				if err != nil {
					draft.Release()
				} else if admission != event.PublicationQueued || draft.Message() != nil {
					if draft.Message() != nil {
						draft.Release()
					}
					err = fmt.Errorf("callback admission=%v, want queued transfer", admission)
				}
			}
			firstCallback <- err
			<-resume
		},
	})
	transport = f.transport
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence>first</presence>"))
	lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "first-tag", 60)
	waitPublicationLifecycleIdle(t, f.client)
	lead := preparePublication(t, f.client, event.PublicationRefresh, "")
	submitLifecyclePublication(t, f, lead, leadToken, event.PublicationStarted, event.PublicationQueued)
	_, request := readPublication(t, f.peer, f.transport)
	checkPublicationCondition(t, request, "first-tag")
	replyPublication(t, f.peer, f.transport, request, 180, "Working", "")

	lifecycleSetPreference(t, f.client, 75, "at first preparation")
	first := preparePublication(t, f.client, event.PublicationModify, "<presence>queued-a</presence>")
	retained := first.Retain()
	if retained == nil {
		t.Fatal("could not retain queued draft independently")
	}
	defer retained.Release()
	submitLifecyclePublication(t, f, first, firstToken, event.PublicationQueued)
	lifecycleSetPreference(t, f.client, 68, "at second preparation")
	second := preparePublication(t, f.client, event.PublicationModify, "<presence>queued-b</presence>")
	if err := f.client.SendPublish(t.Context(), second, event.PublicationSendOptions{Transport: transport, Token: secondToken}); err != nil ||
		second.Message() != nil {
		t.Fatalf("SendPublish convenience did not queue and transfer the second draft: err=%v live=%t", err, second.Message() != nil)
	}
	lifecycleSetPreference(t, f.client, 111, "at callback preparation")

	requireQuietSubscribePeer(t, f.peer)
	select {
	case premature := <-f.completed:
		t.Fatalf("provisional response completed an operation: %+v", premature)
	default:
	}
	replyPublication(t, f.peer, f.transport, request, 200, "Granted", "Expires: 60\r\nSIP-ETag: From-Leader.x\r\n")
	lifecyclePublicationFinal(t, f, event.PublicationRefresh, leadToken, 200, "Granted")
	if err := waitEventValue(t, firstCallback); err != nil {
		t.Fatal(err)
	}
	requireQuietSubscribePeer(t, f.peer)
	unblock()

	for _, tc := range []struct {
		operation              event.PublicationOperation
		token, content, policy string
		tag, selected          string
		expires                uint32
	}{
		{event.PublicationModify, firstToken, "<presence>queued-a</presence>", "at first preparation", "From-Leader.x", "From-A.x", 75},
		{event.PublicationModify, secondToken, "<presence>queued-b</presence>", "at second preparation", "From-A.x", "From-B.x", 68},
		{event.PublicationRefresh, reentrantToken, "", "at callback preparation", "From-B.x", "From-Callback.x", 111},
	} {
		_, wire := readPublication(t, f.peer, f.transport)
		checkPublicationCondition(t, wire, tc.tag)
		checkPublicationBody(t, wire, tc.content)
		requireSubscribeExpiry(t, wire, tc.expires)
		lifecycleCheckPolicy(t, wire, tc.policy)
		lifecycleGrant(t, f, wire, tc.operation, tc.token, tc.selected, 45)
		if tc.token == firstToken {
			if retained.Message() == nil {
				t.Fatal("completion released the caller's independent reference")
			}
			body := retained.Message().Body()
			if body == nil || string(body.Bytes()) != tc.content {
				t.Fatalf("retained queued draft lost its content: %v", body)
			}
			media := body.MediaType()
			if string(media.Type)+"/"+string(media.Subtype) != publicationMedia {
				t.Fatalf("retained queued draft lost its media type: %+v", media)
			}
		}
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleQueuedRemovalFailsLocallyAfter412(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "obsolete", 60)
	waitPublicationLifecycleIdle(t, f.client)
	leader := preparePublication(t, f.client, event.PublicationModify, "<presence>new</presence>")
	submitLifecyclePublication(t, f, leader, "leader", event.PublicationStarted, event.PublicationQueued)
	_, wire := readPublication(t, f.peer, f.transport)
	queued := preparePublication(t, f.client, event.PublicationRemove, "")
	retained := queued.Retain()
	if retained == nil {
		t.Fatal("could not retain an independently owned removal reference")
	}
	defer retained.Release()
	submitLifecyclePublication(t, f, queued, "waiting removal", event.PublicationQueued)
	replyPublication(t, f.peer, f.transport, wire, 412, "Rejected condition", "")
	lifecyclePublicationFinal(t, f, event.PublicationModify, "leader", 412, "Rejected condition")
	failed := lifecyclePublicationResult(t, f, event.PublicationRemove, "waiting removal")
	if !errors.Is(failed.Err, event.ErrPublicationCondition) || failed.StatusCode != 0 || failed.Response != nil ||
		failed.HasRenewalInterval || retained.Message() == nil {
		t.Fatalf("queued invalidated removal reported %+v, retained=%t", failed, retained.Message() != nil)
	}
	waitPublicationLifecycleIdle(t, f.client)
	requireSubscribeExpiry(t, retained.Message(), 0)
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleDisabledAndFullQueueKeepRejectedOwnership(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("queue disabled=%t", disabled), func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{DisableQueue: disabled, QueueCapacity: 1})
			first := preparePublication(t, f.client, event.PublicationInitial, "<presence>first</presence>")
			submitLifecyclePublication(t, f, first, "first", event.PublicationStarted)
			_, wire := readPublication(t, f.peer, f.transport)
			if !disabled {
				queued := preparePublication(t, f.client, event.PublicationInitial, "<presence>accepted</presence>")
				submitLifecyclePublication(t, f, queued, "queued", event.PublicationQueued)
			}
			rejected := preparePublication(t, f.client, event.PublicationInitial, "<presence>rejected</presence>")
			kept := rejected.Retain()
			if kept == nil {
				t.Fatal("retain rejected draft")
			}
			defer kept.Release()
			admission, err := f.client.SubmitPublish(t.Context(), rejected, event.PublicationSendOptions{Transport: f.transport, Token: "rejected"})
			if err == nil || (disabled && !errors.Is(err, event.ErrPublicationBusy)) || rejected.Message() == nil || kept.Message() == nil {
				t.Fatalf("rejected admission=%v err=%v draft=%t sibling=%t", admission, err, rejected.Message() != nil, kept.Message() != nil)
			}
			requireQuietSubscribePeer(t, f.peer)
			lifecycleGrant(t, f, wire, event.PublicationInitial, "first", "first-tag", 60)
			if !disabled {
				_, waiting := readPublication(t, f.peer, f.transport)
				checkPublicationBody(t, waiting, "<presence>accepted</presence>")
				lifecycleGrant(t, f, waiting, event.PublicationInitial, "queued", "next-tag", 60)
			}
			select {
			case unexpected := <-f.completed:
				t.Fatalf("rejected operation invoked a callback: %+v", unexpected)
			default:
			}
			requireQuietSubscribePeer(t, f.peer)
		})
	}
}

func waitPublicationLifecycleIdle(t *testing.T, client *event.PublicationClient) {
	t.Helper()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	deadline := time.NewTimer(eventPeerWait)
	defer deadline.Stop()
	for client.Info().Busy {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("publication remained busy after completion returned")
		}
	}
}

func allowOnlyPublicationReplay(t *testing.T, peer *net.UDPConn, original []byte, until time.Time) {
	t.Helper()
	if err := peer.SetReadDeadline(until); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	for {
		n, _, err := peer.ReadFromUDPAddrPort(buffer)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return
		}
		if err != nil || len(original) == 0 || !bytes.Equal(buffer[:n], original) {
			t.Fatalf("unexpected SIP packet %q, read error=%v", buffer[:n], err)
		}
	}
}

func TestPublicationLifecycleDistinguishesTimerFFromReceived408(t *testing.T) {
	for _, received := range []bool{false, true} {
		t.Run(fmt.Sprintf("peer 408=%t", received), func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{T1: 25 * time.Millisecond, TD: 130 * time.Millisecond},
				event.PublicationOptions{Expires: 90, HasExpires: true})
			submitLifecyclePublication(t, f, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"),
				"timeout operation", event.PublicationStarted)
			wire, request := readPublication(t, f.peer, f.transport)
			if received {
				replyPublication(t, f.peer, f.transport, request, 408, "Peer Deadline", "")
			}
			got := lifecyclePublicationResult(t, f, event.PublicationInitial, "timeout operation")
			if got.StatusCode != 408 || got.Err != nil || got.HasRenewalInterval || got.HasGrant {
				t.Fatalf("408 completion = %+v", got)
			}
			if received {
				if got.Response == nil || got.Response.StatusCode() != 408 || got.Reason != "Peer Deadline" {
					t.Fatalf("received 408 lost its response: %+v", got)
				}
			} else if got.Response != nil {
				t.Fatalf("Timer F produced a received response: %+v", got)
			}
			allowOnlyPublicationReplay(t, f.peer, wire, time.Now().Add(40*time.Millisecond))
		})
	}
}

func TestPublicationLifecycleReportsPeerRejectionsAndLeaves423RetryToCaller(t *testing.T) {
	for _, status := range []int{403, 423, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 30, HasExpires: true})
			request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			var headers string
			if status == 423 {
				headers = "Min-Expires: 60\r\n"
			}
			replyPublication(t, f.peer, f.transport, request, status, "Peer Policy", headers)
			got := lifecyclePublicationFinal(t, f, event.PublicationInitial, nil, status, "Peer Policy")
			if got.HasRenewalInterval || got.HasGrant || f.client.Info().Expires != 30 {
				t.Fatalf("peer rejection altered expiry preference or confirmed a lease: %+v info=%+v", got, f.client.Info())
			}
			requireQuietSubscribePeer(t, f.peer)
			if status != 423 {
				return
			}
			received, err := got.Response.Clone()
			if err != nil {
				t.Fatal(err)
			}
			if value := eventValue(t, received, sip.HeaderMinExpires); value != "60" {
				t.Fatalf("received 423 lost Min-Expires: %q", value)
			}
			if err := f.client.SetExpires(60, true); err != nil {
				t.Fatal(err)
			}
			waitPublicationLifecycleIdle(t, f.client)
			retry := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence>retry</presence>"))
			requireSubscribeExpiry(t, retry, 60)
			checkPublicationCondition(t, retry, "")
			lifecycleGrant(t, f, retry, event.PublicationInitial, nil, "after-423", 60)
		})
	}
}

func TestPublicationLifecycleReportsLocalTransmitFailureOnce(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	transmitError := errors.New("publication send rejected by local fixture")
	_, err := f.endpoint.RegisterModule(sipforge.Module{
		Name: "reject-publication-transmit",
		TransmitRequest: func(*sipforge.SendContext) error {
			return transmitError
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	admission, err := f.client.SubmitPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport, Token: "local-failure"})
	check := func(failure publicationCompletion) {
		t.Helper()
		got := failure.result
		if failure.client != f.client || got.Operation != event.PublicationInitial || got.Token != "local-failure" ||
			!errors.Is(got.Err, transmitError) || got.Response != nil || got.HasRenewalInterval {
			t.Fatalf("local error completion = %+v", failure)
		}
	}
	if err != nil {
		if !errors.Is(err, transmitError) || draft.Message() == nil {
			t.Fatalf("synchronous local failure error=%v draft=%t", err, draft.Message() != nil)
		}
		requireQuietSubscribePeer(t, f.peer)
		select {
		case failure := <-f.completed:
			check(failure)
		default:
		}
	} else {
		if admission != event.PublicationStarted || draft.Message() != nil {
			t.Fatalf("local failure admission=%v live draft=%t", admission, draft.Message() != nil)
		}
		check(waitEventValue(t, f.completed))
		requireQuietSubscribePeer(t, f.peer)
	}
	select {
	case duplicate := <-f.completed:
		t.Fatalf("local failure completed repeatedly: %+v", duplicate)
	default:
	}
}

func TestPublicationLifecycleCloseDiscardsOutstandingAndQueuedWork(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	method, err := sip.NewMethod([]byte("PUBLISH"))
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan error, 1)
	_, err = f.endpoint.RegisterModule(sipforge.Module{
		Name: "observe-publication-final-after-close", Priority: -1,
		ReceiveResponse: func(in *sipforge.ReceiveContext) bool {
			if in.Message().StatusCode() == 200 {
				_, err := in.TransactionKey(sipforge.TransactionClient, method)
				received <- err
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	first := preparePublication(t, f.client, event.PublicationInitial, "<presence>before shutdown</presence>")
	submitLifecyclePublication(t, f, first, "first", event.PublicationStarted)
	_, wire := readPublication(t, f.peer, f.transport)
	second := preparePublication(t, f.client, event.PublicationModify, "<presence>queued</presence>")
	submitLifecyclePublication(t, f, second, "queued", event.PublicationQueued)
	f.client.Close()
	replyPublication(t, f.peer, f.transport, wire, 200, "Too Late", "Expires: 60\r\nSIP-ETag: after-close\r\n")
	if err := waitEventValue(t, received); err != nil {
		t.Fatal(err)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.completed:
		t.Fatalf("closed publication invoked completion: %+v", unexpected)
	default:
	}
	if draft, err := f.client.PreparePublish(event.PublicationRemove); !errors.Is(err, event.ErrPublicationClosed) || draft != nil {
		if draft != nil {
			draft.Release()
		}
		t.Fatalf("closed publication prepared a removal: %v", err)
	}
}

func TestPublicationLifecycleAutomaticRefreshUsesLatestPreferenceAndNewGrant(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: true})
	lifecycleSetPreference(t, f.client, 90, "initial policy")
	initial := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	oneOff, err := sip.NewGenericHeader([]byte("X-Only-This-Publish"), []byte("application supplied"))
	if err != nil {
		t.Fatal(err)
	}
	if err := initial.Message().AppendHeader(oneOff); err != nil {
		t.Fatal(err)
	}
	submitLifecyclePublication(t, f, initial, "initial application token", event.PublicationStarted)
	_, first := readPublication(t, f.peer, f.transport)
	grant := lifecycleGrant(t, f, first, event.PublicationInitial, "initial application token", "first-auto", 1)
	if grant.Automatic || !grant.HasRenewalInterval || grant.RenewalInterval != 1 || grant.Deadline.IsZero() {
		t.Fatalf("initial automatic-maintenance grant = %+v", grant)
	}
	lifecycleSetPreference(t, f.client, 120, "policy after initial")
	if info := f.client.Info(); !info.Deadline.Equal(grant.Deadline) || info.Grant != 1 || info.Expires != 120 {
		t.Fatalf("setting next preference changed the live lease: %+v", info)
	}
	_, renewed := readPublication(t, f.peer, f.transport)
	if !time.Now().Before(grant.Deadline) {
		t.Fatalf("automatic PUBLISH missed deadline %v", grant.Deadline)
	}
	checkPublicationBody(t, renewed, "")
	checkPublicationCondition(t, renewed, "first-auto")
	requireSubscribeExpiry(t, renewed, 120)
	lifecycleCheckPolicy(t, renewed, "policy after initial")
	if got := publicationHeaderValues(renewed, "X-Only-This-Publish"); len(got) != 0 {
		t.Fatalf("draft-only header carried into automatic refresh: %v", got)
	}
	firstVia, _ := publicationVia(t, first).Branch()
	renewedVia, _ := publicationVia(t, renewed).Branch()
	if eventValue(t, first, sip.HeaderCallID) == eventValue(t, renewed, sip.HeaderCallID) || bytes.Equal(firstVia, renewedVia) {
		t.Fatal("automatic refresh reused initial transaction identity")
	}
	next := lifecycleGrant(t, f, renewed, event.PublicationRefresh, nil, "second-auto", 1)
	if !next.Automatic || !next.HasRenewalInterval || next.RenewalInterval != 1 || !next.Deadline.After(grant.Deadline) {
		t.Fatalf("successful automatic refresh did not renew lease: %+v", next)
	}
	_, repeated := readPublication(t, f.peer, f.transport)
	checkPublicationCondition(t, repeated, "second-auto")
	checkPublicationBody(t, repeated, "")
	requireSubscribeExpiry(t, repeated, 120)
	zero := lifecycleGrant(t, f, repeated, event.PublicationRefresh, nil, "unused", 0)
	if !zero.Automatic || !zero.HasRenewalInterval || zero.RenewalInterval != 0 || !zero.Deadline.IsZero() {
		t.Fatalf("automatic refresh zero grant = %+v", zero)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleRenewalIntervalDistinguishesZeroFromOmission(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		for _, removing := range []bool{false, true} {
			t.Run(fmt.Sprintf("auto=%t remove=%t", automatic, removing), func(t *testing.T) {
				f := newPublicationFixture(t, sipforge.TransactionTimers{},
					event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: automatic})
				initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
				request, operation := initial, event.PublicationInitial
				if removing {
					positive := lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "active", 60)
					if positive.HasRenewalInterval != automatic || automatic && positive.RenewalInterval != 60 {
						t.Fatalf("ordinary positive grant maintenance interval=%+v", positive)
					}
					waitPublicationLifecycleIdle(t, f.client)
					operation = event.PublicationRemove
					request = f.send(t, preparePublication(t, f.client, operation, ""))
					checkPublicationCondition(t, request, "active")
					requireSubscribeExpiry(t, request, 0)
				}
				zero := lifecycleGrant(t, f, request, operation, nil, "unusable-at-zero", 0)
				if zero.Automatic || zero.HasRenewalInterval != automatic || zero.RenewalInterval != 0 ||
					!zero.HasGrant || zero.Grant != 0 || len(zero.EntityTag) != 0 {
					t.Fatalf("zero result did not preserve automatic/manual presence: %+v", zero)
				}
				requireQuietSubscribePeer(t, f.peer)
			})
		}
	}
}

func TestPublicationLifecycleDiscardedManualOrRemovalDraftAndCloseStopRenewal(t *testing.T) {
	for _, action := range []string{"manual preparation", "removal preparation", "close"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: true})
			request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			grant := lifecycleGrant(t, f, request, event.PublicationInitial, nil, "active", 1)
			switch action {
			case "manual preparation":
				draft, err := f.client.PreparePublishWithOptions(event.PublicationRefresh, event.PublicationPrepareOptions{AutoRefresh: false})
				if err != nil {
					t.Fatal(err)
				}
				draft.Release()
			case "removal preparation":
				draft, err := f.client.PreparePublish(event.PublicationRemove)
				if err != nil {
					t.Fatal(err)
				}
				draft.Release()
			case "close":
				f.client.Close()
			}
			if action != "close" {
				info := f.client.Info()
				if string(info.EntityTag) != "active" || !info.Deadline.Equal(grant.Deadline) {
					t.Fatalf("local maintenance cancellation changed peer grant: %+v", info)
				}
			}
			allowOnlyPublicationReplay(t, f.peer, nil, grant.Deadline.Add(65*time.Millisecond))
			select {
			case unexpected := <-f.completed:
				t.Fatalf("canceled renewal completed another operation: %+v", unexpected)
			default:
			}
		})
	}
}

func TestPublicationLifecycleAutomaticFailureDoesNotScheduleAnotherRefresh(t *testing.T) {
	for _, status := range []int{423, 503, 0} {
		t.Run(fmt.Sprintf("peer status=%d", status), func(t *testing.T) {
			t.Parallel()
			f := newPublicationFixture(t, sipforge.TransactionTimers{T1: 60 * time.Millisecond, TD: 180 * time.Millisecond},
				event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: true})
			initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			lease := lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "auto-before-failure", 1)
			wire, refresh := readPublication(t, f.peer, f.transport)
			checkPublicationCondition(t, refresh, "auto-before-failure")
			if status != 0 {
				replyPublication(t, f.peer, f.transport, refresh, status, "Automatic Failure", "")
			}
			got := lifecyclePublicationResult(t, f, event.PublicationRefresh, nil)
			wantStatus := status
			if status == 0 {
				wantStatus = 408
			}
			if got.StatusCode != wantStatus || !got.Automatic || got.Err != nil || got.HasRenewalInterval ||
				got.HasGrant || (got.Response != nil) != (status != 0) {
				t.Fatalf("automatic failure completion = %+v want status=%d", got, wantStatus)
			}
			allowOnlyPublicationReplay(t, f.peer, wire, lease.Deadline.Add(65*time.Millisecond))
			select {
			case unexpected := <-f.completed:
				t.Fatalf("automatic failure scheduled another operation: %+v", unexpected)
			default:
			}
		})
	}
}

func TestPublicationLifecycleDigestContinuationKeepsOperationIdentityAndDelegation(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	own := f.client.DigestClient()
	if own == nil {
		t.Fatal("publication client has no Digest session")
	}
	parent, err := auth.NewDigestClient(auth.DigestClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, entry := range []*auth.DigestClient{own, parent} {
		names := []string{"local-publisher", "delegated-publisher"}
		if err := entry.SetCredentials([]auth.DigestCredential{
			{Realm: "publication.test", Username: names[i], Password: []byte("public-fixture-password"), Algorithm: auth.DigestSHA256},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.client.SetDigestParent(parent); err != nil {
		t.Fatal(err)
	}
	if f.client.DigestClient() != own {
		t.Fatal("delegating credentials replaced the application's own Digest session")
	}
	for _, tc := range []struct {
		operation        event.PublicationOperation
		token, content   string
		proof, offer     string
		username, nonce  string
		condition, grant string
		status           int
	}{
		{event.PublicationInitial, "origin", "<presence>first</presence>", "Authorization", "WWW-Authenticate",
			"delegated-publisher", "origin-fixture", "", "after-origin", 401},
		{event.PublicationModify, "proxy", "<presence>changed</presence>", "Proxy-Authorization", "Proxy-Authenticate",
			"local-publisher", "proxy-fixture", "after-origin", "after-proxy", 407},
	} {
		if tc.status == 407 {
			if err := f.client.SetDigestParent(nil); err != nil {
				t.Fatal(err)
			}
			if f.client.DigestClient() != own {
				t.Fatal("detaching credentials replaced the application's own Digest session")
			}
			waitPublicationLifecycleIdle(t, f.client)
		}
		submitLifecyclePublication(t, f, preparePublication(t, f.client, tc.operation, tc.content), tc.token, event.PublicationStarted, event.PublicationQueued)
		_, original := readPublication(t, f.peer, f.transport)
		checkPublicationCondition(t, original, tc.condition)
		if got := publicationHeaderValues(original, tc.proof); len(got) != 0 {
			t.Fatalf("fresh transaction leaked Digest proof: %q", got)
		}
		replyPublication(t, f.peer, f.transport, original, tc.status, "Digest Challenge",
			fmt.Sprintf("%s: Digest realm=\"publication.test\", nonce=\"%s\", algorithm=SHA-256, qop=\"auth\"\r\n", tc.offer, tc.nonce))
		_, retry := readPublication(t, f.peer, f.transport)
		proof := publicationHeaderValues(retry, tc.proof)
		if len(proof) != 1 || !strings.HasPrefix(proof[0], "Digest ") ||
			!strings.Contains(proof[0], `username="`+tc.username+`"`) || !strings.Contains(proof[0], `nonce="`+tc.nonce+`"`) {
			t.Fatalf("authenticated continuation used wrong credential or challenge: %q", proof)
		}
		otherProof := "Proxy-Authorization"
		if tc.status == 407 {
			otherProof = "Authorization"
		}
		if got := publicationHeaderValues(retry, otherProof); len(got) != 0 {
			t.Fatalf("authenticated continuation used the wrong header role: %q", got)
		}
		for _, field := range []sip.HeaderType{sip.HeaderCallID, sip.HeaderFrom, sip.HeaderTo, sip.HeaderEvent, sip.HeaderExpires} {
			if got, want := eventValue(t, retry, field), eventValue(t, original, field); got != want {
				t.Fatalf("authenticated continuation changed field %v: got=%q want=%q", field, got, want)
			}
		}
		if got, want := subscriberTarget(t, retry.RequestURI()), subscriberTarget(t, original.RequestURI()); got != want {
			t.Fatalf("authenticated continuation target=%q want=%q", got, want)
		}
		checkPublicationBody(t, retry, tc.content)
		checkPublicationCondition(t, retry, tc.condition)
		_, firstCSeq, _ := original.FindHeaderByType(sip.HeaderCSeq, 0)
		_, retryCSeq, _ := retry.FindHeaderByType(sip.HeaderCSeq, 0)
		firstNumber, _, _ := firstCSeq.CSeq()
		retryNumber, _, _ := retryCSeq.CSeq()
		firstBranch, _ := publicationVia(t, original).Branch()
		retryBranch, _ := publicationVia(t, retry).Branch()
		if retryNumber != firstNumber+1 || bytes.Equal(firstBranch, retryBranch) {
			t.Fatalf("Digest continuation did not advance CSeq and Via: initial=%d/%q retry=%d/%q",
				firstNumber, firstBranch, retryNumber, retryBranch)
		}
		select {
		case premature := <-f.completed:
			t.Fatalf("handled challenge completed the operation: %+v", premature)
		default:
		}
		lifecycleGrant(t, f, retry, tc.operation, tc.token, tc.grant, 60)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleUnusableDigestChallengePreservesPeerResult(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	replyPublication(t, f.peer, f.transport, request, 407, "Credential Unavailable",
		"Proxy-Authenticate: Digest realm=\"no-credential.test\", nonce=\"proxy-unhandled\", algorithm=SHA-256, qop=\"auth\"\r\n")
	got := lifecyclePublicationResult(t, f, event.PublicationInitial, nil)
	if got.StatusCode != 407 || got.Reason != "Credential Unavailable" || got.Response == nil ||
		got.Response.StatusCode() != 407 || !errors.Is(got.Err, auth.ErrDigestUnavailableCredentials) || got.HasRenewalInterval {
		t.Fatalf("unhandled Digest challenge = %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleDiscardedManualDraftPreventsEarlierResultFromRearming(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: true})
	older := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	manual, err := f.client.PreparePublishWithOptions(event.PublicationInitial, event.PublicationPrepareOptions{AutoRefresh: false})
	if err != nil {
		t.Fatal(err)
	}
	manual.Release()
	received := lifecycleGrant(t, f, older, event.PublicationInitial, nil, "older-auto-result", 1)
	if !received.HasGrant || received.Grant != 1 || received.Deadline.IsZero() {
		t.Fatalf("local maintenance cancellation altered peer's positive grant: %+v", received)
	}
	allowOnlyPublicationReplay(t, f.peer, nil, received.Deadline.Add(65*time.Millisecond))
	select {
	case unexpected := <-f.completed:
		t.Fatalf("older success rearmed automatic renewal: %+v", unexpected)
	default:
	}
}

func TestPublicationLifecycleDigestContinuationReusesEncodedApplicationBody(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	if err := f.client.DigestClient().SetCredentials([]auth.DigestCredential{
		{Realm: "publication-body.test", Username: "fixture-publisher", Password: []byte("public-fixture-password"),
			Algorithm: auth.DigestSHA256},
	}); err != nil {
		t.Fatal(err)
	}
	const content = "<presence>application writer snapshot</presence>"
	var writes atomic.Int32
	var application func() sip.ApplicationBody
	application = func() sip.ApplicationBody {
		return sip.ApplicationBody{
			Write: func(dst []byte) (int, error) {
				if len(dst) < len(content) {
					return 0, io.ErrShortBuffer
				}
				writes.Add(1)
				return copy(dst, content), nil
			},
			Duplicate:   func() (sip.ApplicationBody, error) { return application(), nil },
			HasMaxBytes: true,
			MaxBytes:    len(content),
		}
	}
	body, err := sip.NewApplicationBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, application())
	if err != nil {
		t.Fatal(err)
	}
	draft := preparePublication(t, f.client, event.PublicationInitial, "")
	if err := draft.Message().SetBody(body); err != nil {
		t.Fatal(err)
	}
	original := f.send(t, draft)
	checkPublicationBody(t, original, content)
	firstWrites := writes.Load()
	if firstWrites != 1 {
		t.Fatalf("original wire PUBLISH invoked its application body writer %d times", firstWrites)
	}
	replyPublication(t, f.peer, f.transport, original, 401, "Authenticate",
		"WWW-Authenticate: Digest realm=\"publication-body.test\", nonce=\"body-fixture\", algorithm=SHA-256, qop=\"auth\"\r\n")
	_, retry := readPublication(t, f.peer, f.transport)
	checkPublicationBody(t, retry, content)
	if got := writes.Load(); got != firstWrites {
		t.Fatalf("authenticated continuation reran the body writer: before=%d after=%d", firstWrites, got)
	}
	if len(publicationHeaderValues(retry, "Authorization")) != 1 {
		t.Fatal("body replay was not an authenticated continuation")
	}
	lifecycleGrant(t, f, retry, event.PublicationInitial, nil, "body-frozen", 60)
}

func TestPublicationLifecycleRemovalReportsActualLeaseMode(t *testing.T) {
	for _, automaticLease := range []bool{false, true} {
		t.Run(fmt.Sprintf("client default auto=%t lease auto=%t", !automaticLease, automaticLease), func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{},
				event.PublicationOptions{Expires: 90, HasExpires: true, AutoRefresh: !automaticLease})
			draft, err := f.client.PreparePublishWithOptions(event.PublicationInitial, event.PublicationPrepareOptions{AutoRefresh: automaticLease})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if draft.Message() != nil {
					draft.Release()
				}
			}()
			body, err := sip.NewBody(sip.MediaType{Type: []byte("application"), Subtype: []byte("pidf+xml")}, []byte("<presence/>"))
			if err != nil {
				t.Fatal(err)
			}
			if err := draft.Message().SetBody(body); err != nil {
				t.Fatal(err)
			}
			initial := f.send(t, draft)
			positive := lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "explicit-lease-mode", 60)
			if positive.HasRenewalInterval != automaticLease || automaticLease && positive.RenewalInterval != 60 {
				t.Fatalf("explicit draft lease mode was not applied: %+v", positive)
			}
			waitPublicationLifecycleIdle(t, f.client)
			remove := f.send(t, preparePublication(t, f.client, event.PublicationRemove, ""))
			checkPublicationCondition(t, remove, "explicit-lease-mode")
			requireSubscribeExpiry(t, remove, 0)
			final := lifecycleGrant(t, f, remove, event.PublicationRemove, nil, "retired-condition", 0)
			if final.Automatic || final.HasRenewalInterval != automaticLease || final.RenewalInterval != 0 ||
				len(final.EntityTag) != 0 || !final.HasGrant || final.Grant != 0 {
				t.Fatalf("removal completion used the client default instead of the prior lease mode: %+v", final)
			}
			requireQuietSubscribePeer(t, f.peer)
		})
	}
}

func TestPublicationLifecycleDueRenewalWaitsForCallbackWithQueueDisabled(t *testing.T) {
	entered, resume := make(chan struct{}, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
		Expires: 90, HasExpires: true, AutoRefresh: true, DisableQueue: true,
		OnComplete: func(_ *event.PublicationClient, result event.PublicationResult) {
			if result.Operation == event.PublicationInitial {
				entered <- struct{}{}
				<-resume
			}
		},
	})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	grant := lifecycleGrant(t, f, initial, event.PublicationInitial, nil, "held-callback", 1)
	waitEventValue(t, entered)
	if grant.Deadline.IsZero() || !f.client.Info().Busy {
		t.Fatalf("short grant callback did not keep its send slot: grant=%+v info=%+v", grant, f.client.Info())
	}

	// The half-interval renewal is due while OnComplete still holds the
	// client, with time remaining for dispatch after the callback returns.
	allowOnlyPublicationReplay(t, f.peer, nil, grant.Deadline.Add(-350*time.Millisecond))
	overlap := preparePublication(t, f.client, event.PublicationInitial, "<presence>overlap</presence>")
	if err := f.client.SendPublish(t.Context(), overlap, event.PublicationSendOptions{Transport: f.transport}); !errors.Is(err, event.ErrPublicationBusy) || overlap.Message() == nil {
		t.Fatalf("disabled queue admitted an operation during completion: err=%v live=%t", err, overlap.Message() != nil)
	}
	unblock()

	_, refresh := readPublication(t, f.peer, f.transport)
	if !time.Now().Before(grant.Deadline) {
		t.Fatalf("renewal released after lease deadline %v", grant.Deadline)
	}
	checkPublicationCondition(t, refresh, "held-callback")
	checkPublicationBody(t, refresh, "")
	requireSubscribeExpiry(t, refresh, 90)
	if got := lifecycleGrant(t, f, refresh, event.PublicationRefresh, nil, "retired", 0); !got.Automatic {
		t.Fatalf("request after callback was not the due automatic renewal: %+v", got)
	}
}
