package event_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestPublicationLifecycleDigestPreservesProjectedParties(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
		FromText: []byte("\"Publish Agent\" <sip:publisher@publisher.example.test:5077>"),
		ToText:   []byte("\"Event Resource\" <sip:recipient@recipient.example.test:5078>"),
	})
	if err := f.client.DigestClient().SetCredentials([]auth.DigestCredential{{
		Realm: "publication-party.test", Username: "publisher", Password: []byte("public-fixture-password"),
		Algorithm: auth.DigestSHA256,
	}}); err != nil {
		t.Fatal(err)
	}
	first := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	replyPublication(t, f.peer, f.transport, first, 401, "Authenticate",
		"WWW-Authenticate: Digest realm=\"publication-party.test\", nonce=\"party-fixture\", algorithm=SHA-256, qop=\"auth\"\r\n")
	_, retry := readPublication(t, f.peer, f.transport)
	for _, kind := range []sip.HeaderType{sip.HeaderFrom, sip.HeaderTo} {
		if got, want := eventValue(t, retry, kind), eventValue(t, first, kind); got != want {
			t.Fatalf("projected party on retry = %q, want %q", got, want)
		}
		for _, message := range []*sip.Message{first, retry} {
			party := publicationParty(t, message, kind)
			uri, _ := party.URI().AsSIPURI()
			if decoded := uri.Components(); decoded.HasPort {
				t.Fatalf("published party unexpectedly retained its URI port %d", decoded.Port)
			}
		}
	}
	f.grant(t, event.PublicationInitial, retry, "projected-party", 60)
}

func TestPublicationLifecycleAppliesInitialDigestFromAuthOptions(t *testing.T) {
	const realm = "publication-initial.test"
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{
		Digest: auth.DigestClientOptions{
			Initial: &auth.DigestInitialAuthorization{Realm: realm, Algorithm: auth.DigestSHA256},
		},
	})
	if err := f.client.DigestClient().SetCredentials([]auth.DigestCredential{{
		Realm: realm, Username: "publisher", Password: []byte("public-fixture-password"),
	}}); err != nil {
		t.Fatal(err)
	}

	request := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	_, row, found := request.FindHeaderByType(sip.HeaderAuthorization, 0)
	field, valid := row.Digest()
	if !found || !valid {
		t.Fatal("outgoing PUBLISH lacks an initial Digest Authorization field")
	}
	target, err := request.RequestTargetText()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"username": "publisher", "realm": realm, "algorithm": "SHA-256",
		"uri": string(target), "response": "",
	} {
		if got, present := field.Parameter(name); !present || got != want {
			t.Errorf("initial Digest %s = %q, present %t, want %q", name, got, present, want)
		}
	}
	f.grant(t, event.PublicationInitial, request, "initial-digest", 60)
}

func TestPublicationLifecycleRejectsHiddenRouteInsertedByTransmitHook(t *testing.T) {
	hop, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer hop.Close()
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	row, _, err := sip.ParseHeaderValue([]byte("Route"), fmt.Appendf(nil, "<sip:surprise@%s;lr;hide>", hop.LocalAddr()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.endpoint.RegisterModule(sipforge.Module{
		Name: "add-hidden-publication-route",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if err := out.Message().AppendHeader(row); err != nil {
				return err
			}
			return out.Message().HideFirstRoute()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	if err := f.client.SendPublish(t.Context(), draft, event.PublicationSendOptions{
		Transport: f.transport, EnableHiddenRoutes: true,
	}); err != nil {
		t.Fatal(err)
	}
	got := waitEventValue(t, f.completed).result
	if !errors.Is(got.Err, event.ErrInvalidPublication) || got.Response != nil {
		t.Fatalf("hidden route hook result = %+v", got)
	}
	requireQuietSubscribePeer(t, f.peer)
	requireQuietSubscribePeer(t, hop)
}

type publicationStopContext struct {
	context.Context
	done chan struct{}
	stop func()
}

func (ctx publicationStopContext) Done() <-chan struct{} { return ctx.done }

func (ctx publicationStopContext) AfterFunc(func()) func() bool {
	return func() bool {
		ctx.stop()
		return true
	}
}

func TestPublicationLifecycleCloseFromContextStopSuppressesCompletion(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{})
	closed := make(chan struct{})
	ctx := publicationStopContext{Context: t.Context(), done: make(chan struct{}), stop: func() {
		f.client.Close()
		close(closed)
	}}
	draft := preparePublication(t, f.client, event.PublicationInitial, "<presence/>")
	if err := f.client.SendPublish(ctx, draft, event.PublicationSendOptions{Transport: f.transport}); err != nil {
		t.Fatal(err)
	}
	_, request := readPublication(t, f.peer, f.transport)
	replyPublication(t, f.peer, f.transport, request, 200, "Published",
		"SIP-ETag: final-grant\r\nExpires: 60\r\n")
	waitEventValue(t, closed)
	requireQuietSubscribePeer(t, f.peer)
	select {
	case got := <-f.completed:
		t.Fatalf("completion started after reentrant Close: %+v", got)
	default:
	}
}

func TestPublicationLifecycleWrittenRenewalReportsCanceledContinuation(t *testing.T) {
	f := newPublicationFixture(t, sipforge.TransactionTimers{}, event.PublicationOptions{AutoRefresh: true})
	initial := f.send(t, preparePublication(t, f.client, event.PublicationInitial, "<presence/>"))
	f.grant(t, event.PublicationInitial, initial, "live-automatic", 1)
	_, refresh := readPublication(t, f.peer, f.transport)
	checkPublicationCondition(t, refresh, "live-automatic")
	removal := preparePublication(t, f.client, event.PublicationRemove, "")
	removal.Release()
	replyPublication(t, f.peer, f.transport, refresh, 401, "Authenticate",
		"WWW-Authenticate: Digest realm=\"publication-stop.test\", nonce=\"stop-fixture\", algorithm=SHA-256, qop=\"auth\"\r\n")
	result := waitEventValue(t, f.completed).result
	if !result.Automatic || result.Operation != event.PublicationRefresh || !errors.Is(result.Err, context.Canceled) ||
		result.Response != nil || result.HasRenewalInterval {
		t.Fatalf("written automatic refresh completion = %+v", result)
	}
	requireQuietSubscribePeer(t, f.peer)
}

func TestPublicationLifecycleHandledChallengeReportsLocalAdmissionFailure(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{Transactions: 1})
	peer, transport := newSubscribePeer(t, endpoint)
	completed := make(chan publicationCompletion, 1)
	client, err := event.NewPublicationClient(endpoint, event.PublicationOptions{
		Event: []byte("presence"), TargetText: fmt.Appendf(nil, "sip:resource@%s", peer.LocalAddr()),
		FromText: []byte("<sip:publisher@example.test>"), ToText: []byte("<sip:resource@example.test>"),
		OnComplete: func(client *event.PublicationClient, result event.PublicationResult) {
			completed <- publicationCompletion{client: client, result: result}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if err := client.DigestClient().SetCredentials([]auth.DigestCredential{{
		Realm: "publication-capacity.test", Username: "publisher", Password: []byte("public-fixture-password"),
		Algorithm: auth.DigestSHA256,
	}}); err != nil {
		t.Fatal(err)
	}
	f := &publicationFixture{endpoint: endpoint, peer: peer, transport: transport, client: client, completed: completed}
	initial := f.send(t, preparePublication(t, client, event.PublicationInitial, "<presence/>"))
	replyPublication(t, peer, transport, initial, 401, "Authenticate",
		"WWW-Authenticate: Digest realm=\"publication-capacity.test\", nonce=\"capacity-fixture\", algorithm=SHA-256, qop=\"auth\"\r\n")
	got := waitEventValue(t, completed)
	if got.client != client || !errors.Is(got.result.Err, sipforge.ErrEndpointCapacity) ||
		got.result.StatusCode != 0 || got.result.Response != nil || got.result.HasRenewalInterval {
		t.Fatalf("local continuation admission result = %+v", got)
	}
	requireQuietSubscribePeer(t, peer)
	select {
	case extra := <-completed:
		t.Fatalf("continuation failure completed more than once: %+v", extra)
	default:
	}
}
