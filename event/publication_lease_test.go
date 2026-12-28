package event_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestPublicationShortGrantIsIndependentOfPreferenceAndResponseDelay(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	submitted := time.Now()
	request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	received := time.Now()
	requireSubscribeExpiry(t, request, 90)
	// Model compositor processing after receipt. The response delay must
	// consume part of the grant instead of extending its local lifetime.
	responseDelay := time.NewTimer(100 * time.Millisecond)
	defer responseDelay.Stop()
	<-responseDelay.C
	grant := f.grant(t, event.PublicationInitial, request, "AbC-7.x", 60)
	const lifetime = 60 * time.Second
	if !grant.HasGrant || grant.Grant != 60 || string(grant.EntityTag) != "AbC-7.x" ||
		grant.Deadline.Before(submitted.Add(lifetime)) || grant.Deadline.After(received.Add(lifetime+60*time.Millisecond)) {
		t.Fatalf("short grant = %+v, sent between %v and %v", grant, submitted, received)
	}
	first := f.client.Info()
	if !first.HasGrant || first.Grant != 60 || !first.HasExpires || first.Expires != 90 || !first.Deadline.Equal(grant.Deadline) {
		t.Fatalf("grant altered next preference or disagrees with completion: %+v", first)
	}
	clear(grant.EntityTag)
	clear(first.EntityTag)
	if err := f.client.SetExpires(120, true); err != nil {
		t.Fatal(err)
	}
	info := f.client.Info()
	if string(info.EntityTag) != "AbC-7.x" || info.Grant != 60 || info.Expires != 120 || !info.Deadline.Equal(grant.Deadline) {
		t.Fatalf("expiry update or caller's snapshots changed the live lease: %+v", info)
	}
	next := preparePublication(t, f.client, event.PublicationRefresh, "")
	requireSubscribeExpiry(t, next.Message(), 120)
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationAcceptsMaximumRequestedExpiryAndOmittedPreference(t *testing.T) {
	const maximum = uint32(1<<32 - 1)
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: maximum, HasExpires: true})
	first := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	requireSubscribeExpiry(t, first, maximum)
	f.grant(t, event.PublicationInitial, first, "counted", 30)
	if err := f.client.SetExpires(0, false); err != nil {
		t.Fatal(err)
	}
	next := f.send(t, preparePublication(t, f.client, event.PublicationRefresh, ""))
	if _, _, found := next.FindHeaderByType(sip.HeaderExpires, 0); found {
		t.Fatal("omitted publication preference became a counted expiry")
	}
	checkPublicationCondition(t, next, "counted")
	f.grant(t, event.PublicationRefresh, next, "chosen-by-peer", 40)
}

func TestPublicationIncompleteOrAmbiguousSuccessIsObservableWithoutLease(t *testing.T) {
	for _, tc := range []struct {
		name, headers string
	}{
		{name: "missing condition", headers: "Expires: 60\r\n"},
		{name: "missing expiry", headers: "SIP-ETag: candidate\r\n"},
		{name: "duplicate condition", headers: "SIP-ETag: candidate\r\nSIP-ETag: second\r\nExpires: 60\r\n"},
		{name: "duplicate expiry", headers: "SIP-ETag: candidate\r\nExpires: 60\r\nExpires: 60\r\n"},
		{name: "invalid condition", headers: "SIP-ETag: \"quoted\"\r\nExpires: 60\r\n"},
		{name: "invalid expiry", headers: "SIP-ETag: candidate\r\nExpires: unknown\r\n"},
		{name: "expiry exceeds request", headers: "SIP-ETag: candidate\r\nExpires: 91\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
			request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			replyPublication(t, f.peer, f.transport, request, 200, "Inspectable Success", tc.headers)
			outcome := f.complete(t, event.PublicationInitial, 200)
			received, err := outcome.Response.Clone()
			if err != nil {
				t.Fatal(err)
			}
			if string(received.ReasonPhrase()) != "Inspectable Success" || outcome.HasGrant || !outcome.Deadline.IsZero() {
				t.Fatalf("ambiguous response lost SIP outcome or established a grant: %+v", outcome)
			}
			info := f.client.Info()
			if info.HasGrant || len(info.EntityTag) != 0 || !info.Deadline.IsZero() || info.Busy {
				t.Fatalf("ambiguous response established a usable lease: %+v", info)
			}
			requireQuietSubscribePeer(t, f.peer)
		})
	}
}

func TestPublicationZeroInitialGrantIsExposedWithoutCondition(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	result := f.grant(t, event.PublicationInitial, initial, "single-use", 0)
	if !result.HasGrant || result.Grant != 0 || len(result.EntityTag) != 0 || !result.Deadline.IsZero() {
		t.Fatalf("zero lease was not exposed or left usable condition: %+v", result)
	}
	if got := f.client.Info(); got.HasGrant || len(got.EntityTag) != 0 || !got.Deadline.IsZero() {
		t.Fatalf("zero grant kept an active lease: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationExpiredPreparedConditionIsRejectedAtDispatch(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	grant := f.grant(t, event.PublicationInitial, initial, "time-limited", 1)
	old := preparePublication(t, f.client, event.PublicationRefresh, "")
	expired := time.NewTimer(time.Until(grant.Deadline.Add(40 * time.Millisecond)))
	defer expired.Stop()
	<-expired.C
	if err := f.client.SendPublish(t.Context(), old, event.PublicationSendOptions{Transport: f.transport}); !errors.Is(err, event.ErrPublicationCondition) {
		t.Fatalf("expired conditional draft dispatch error = %v", err)
	}
	if got := f.client.Info(); old.Message() == nil || got.HasGrant || len(got.EntityTag) != 0 {
		t.Fatalf("expired dispatch consumed caller reference or retained condition: live draft=%t info=%+v", old.Message() != nil, got)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case unexpected := <-f.completed:
		t.Fatalf("rejected dispatch completed an operation: %+v", unexpected)
	default:
	}
}

func TestPublicationFailedOrMissingConditionRequiresExplicitNewInitial(t *testing.T) {
	for _, tc := range []struct {
		name      string
		operation event.PublicationOperation
		content   string
		code      int
		extra     string
	}{
		{name: "412 modification", operation: event.PublicationModify, content: "<presence>modified</presence>", code: 412},
		{name: "412 removal", operation: event.PublicationRemove, code: 412},
		{name: "success missing tag", operation: event.PublicationRefresh, code: 200, extra: "Expires: 60\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
			initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
			previous := f.grant(t, event.PublicationInitial, initial, "obsolete-7.x", 60)
			stale := preparePublication(t, f.client, event.PublicationRefresh, "")
			conditional := f.send(t, preparePublication(t, f.client, tc.operation, tc.content))
			checkPublicationCondition(t, conditional, "obsolete-7.x")
			replyPublication(t, f.peer, f.transport, conditional, tc.code, "Peer Outcome", tc.extra)
			failed := f.complete(t, tc.operation, tc.code)
			if len(failed.EntityTag) != 0 || failed.HasGrant || !failed.Deadline.IsZero() {
				t.Fatalf("failure or missing tag left a usable lease: %+v", failed)
			}
			if err := f.client.SendPublish(t.Context(), stale, event.PublicationSendOptions{Transport: f.transport}); !errors.Is(err, event.ErrPublicationCondition) {
				t.Fatalf("prepared request with invalidated condition dispatch error = %v", err)
			}
			if stale.Message() == nil {
				t.Fatal("local condition rejection consumed the prepared request")
			}
			requireQuietSubscribePeer(t, f.peer)
			if info := f.client.Info(); len(info.EntityTag) != 0 || info.HasGrant {
				t.Fatalf("client retained obsolete publication condition: %+v", info)
			}
			if response, err := previous.Response.Clone(); err != nil || string(response.ReasonPhrase()) != "Published" {
				t.Fatalf("previous received response could not be inspected after later completion: %v, %v", response, err)
			}
			fresh := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence>new</presence>"))
			checkPublicationCondition(t, fresh, "")
			checkPublicationBody(t, fresh, "<presence>new</presence>")
			f.grant(t, event.PublicationInitial, fresh, "new-condition", 50)
		})
	}
}

func TestPublicationKeepsConditionsSeparateAtTheSameResource(t *testing.T) {
	first := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	second := &publicationFixture{
		endpoint: first.endpoint, transport: first.transport, peer: first.peer,
		token: &struct{ name string }{"second publication"}, completed: make(chan publicationCompletion, 2),
	}
	client, err := event.NewPublicationClient(second.endpoint, event.PublicationOptions{
		Event: []byte("presence"), TargetText: []byte(fmt.Sprintf("sip:resource@%s", first.peer.LocalAddr())),
		FromText: []byte("<sip:publisher@publisher.example.test>"), ToText: []byte("<sip:recipient@recipient.example.test>"),
		Expires: 90, HasExpires: true, Token: second.token,
		OnComplete: func(client *event.PublicationClient, result event.PublicationResult) {
			second.completed <- publicationCompletion{client, result}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	second.client = client
	defer second.client.Close()
	for _, tc := range []struct {
		f   *publicationFixture
		tag string
	}{
		{first, "First.x"}, {second, "Second.y"},
	} {
		initial := tc.f.send(t, preparePublication(t, tc.f.client, event.PublicationInitial, "<presence/>"))
		tc.f.grant(t, event.PublicationInitial, initial, tc.tag, 60)
	}
	for _, tc := range []struct {
		f   *publicationFixture
		tag string
	}{
		{first, "First.x"}, {second, "Second.y"},
	} {
		refresh := tc.f.send(t, preparePublication(t, tc.f.client, event.PublicationRefresh, ""))
		checkPublicationCondition(t, refresh, tc.tag)
		tc.f.grant(t, event.PublicationRefresh, refresh, tc.tag+"-new", 40)
	}
}

func TestPublicationExpiredConditionCancelsDeferredLocationWithoutSending(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{Expires: 90, HasExpires: true})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	grant := f.grant(t, event.PublicationInitial, initial, "expires-while-locating", 1)
	if !grant.HasGrant || grant.Deadline.IsZero() {
		t.Fatalf("initial one-second lease was not accepted: %+v", grant)
	}
	type heldLocation struct {
		ctx      context.Context
		complete func([]sipforge.LocationCandidate, error)
	}
	waiting := make(chan heldLocation, 1)
	if err := f.endpoint.SetLocationProvider(func(ctx context.Context, _ sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
		waiting <- heldLocation{ctx, complete}
	}); err != nil {
		t.Fatal(err)
	}
	draft := preparePublication(t, f.client, event.PublicationRefresh, "")
	if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	location := waitEventValue(t, waiting)
	if draft.Message() != nil || location.ctx.Err() != nil || !f.client.Info().Busy {
		t.Fatalf("conditional dispatch was not held while the lease was active: live draft=%t, location=%v, info=%+v",
			draft.Message() != nil, location.ctx.Err(), f.client.Info())
	}

	expired := time.NewTimer(eventPeerWait)
	defer expired.Stop()
	select {
	case <-location.ctx.Done():
		if time.Now().Before(grant.Deadline) {
			t.Fatal("deferred publication canceled before its granted lease expired")
		}
	case <-expired.C:
		t.Fatal("expired publication left its deferred routing alive")
	}
	location.complete([]sipforge.LocationCandidate{{
		Address: f.peer.LocalAddr().(*net.UDPAddr).AddrPort(), Transport: sipforge.TransportUDP,
	}}, nil)
	failure := waitEventValue(t, f.completed)
	if failure.client != f.client || failure.result.Token != f.token || failure.result.Operation != event.PublicationRefresh ||
		!errors.Is(failure.result.Err, event.ErrPublicationCondition) || failure.result.Response != nil || failure.result.StatusCode != 0 {
		t.Fatalf("expired deferred publication completion did not expose a local condition failure: %+v", failure)
	}
	if got := f.client.Info(); got.Busy || got.HasGrant || len(got.EntityTag) != 0 {
		t.Fatalf("expired deferred publication left a running operation or reusable tag: %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
	select {
	case duplicate := <-f.completed:
		t.Fatalf("late location completion reported a second outcome: %+v", duplicate)
	default:
	}
}
