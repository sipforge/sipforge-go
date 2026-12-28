package registration

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationWSSKeepsExplicitFlowForChallengeAndRefresh(t *testing.T) {
	certSource := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certSource.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certSource.Certificate())
	certSource.Close()

	clientEndpoint := newEndpointTest(t, sipforge.Config{EnableTransactions: true})
	defer clientEndpoint.Close()
	server := newEndpointTest(t, sipforge.Config{})
	defer server.Close()
	var connections atomic.Int32
	serverOptions := sipforge.WSSListenerOptions{Server: sipforge.TLSServerOptions{Certificate: certificate}}
	serverOptions.Path = "/registration"
	serverOptions.StateHandler = func(_ *sipforge.Transport, event sipforge.TransportStateEvent) {
		if event == sipforge.TransportStateConnected {
			connections.Add(1)
		}
	}
	listener, err := server.StartWSS(netip.MustParseAddrPort("127.0.0.1:0"), serverOptions)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{Roots: roots, ExpectedIdentity: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	flow, err := clientEndpoint.AcquireWebSocket(ctx, "wss://"+listener.LocalAddr().String()+"/registration", sipforge.WebSocketAcquireOptions{
		TLSClientPolicy: policy,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer flow.Release()
	var lookups atomic.Int32
	if err := clientEndpoint.SetLocationProvider(func(_ context.Context, _ sipforge.RouteTarget, done func([]sipforge.LocationCandidate, error)) {
		lookups.Add(1)
		done(nil, errors.New("pinned WebSocket unexpectedly requested location"))
	}); err != nil {
		t.Fatal(err)
	}

	type receivedRegistration struct {
		protocol   string
		authorized bool
	}
	requests := make(chan receivedRegistration, 8)
	count := 0 // This connection's receive callbacks are serialized.
	const contact = "<sip:device@example.test>"
	challenge := preparationHeader(t, "WWW-Authenticate", []byte(continuationOffer()))
	grant := preparationHeader(t, "Contact", []byte(contact+";expires=1"))
	_, err = server.RegisterModule(sipforge.Module{Name: "test-registrar", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		count++
		message := in.Message()
		var request receivedRegistration
		for i := range message.HeaderCount() {
			header, _ := message.HeaderAt(i)
			if via, ok := header.Via(); ok && request.protocol == "" {
				request.protocol = string(via.Transport())
			}
			if header.Type() == sip.HeaderAuthorization {
				request.authorized = true
			}
		}
		requests <- request
		code, extra := 200, []sip.Header(nil)
		switch count {
		case 1:
			code, extra = 401, []sip.Header{challenge}
		case 2:
			extra = []sip.Header{grant}
		}
		if _, _, err := server.Respond(ctx, in, code, "", extra, nil, sipforge.ResponseSendOptions{}, nil); err != nil {
			t.Errorf("respond to REGISTER %d: %v", count, err)
		}
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}

	options := registrationTestOptions(t, "sip:registrar.invalid")
	options.Contacts = registrationTestContacts(t, contact)
	options.Digest = registrationTestDigestClient(t, continuationCredential())
	client := registrationTestNew(t, clientEndpoint, options)
	send, results := registrationTestCompletion(t)
	send.AutoRefresh, send.Transport, send.TLSClientPolicy = true, flow, policy
	out := registrationTestPrepare(t, client, Update)
	if _, err := client.Send(ctx, out, send); err != nil {
		t.Fatal(err)
	}
	first := endpointAwait(t, requests)
	retry := endpointAwait(t, requests)
	if completion := endpointAwait(t, results); completion.result.Err != nil || completion.result.Code != 200 || !completion.state.RefreshScheduled {
		t.Fatalf("authenticated REGISTER result = %+v", completion)
	}
	refreshed := endpointAwait(t, requests)
	if completion := endpointAwait(t, results); completion.result.Err != nil || completion.result.Code != 200 {
		t.Fatalf("refreshed REGISTER result = %+v", completion)
	}
	if first.authorized || !retry.authorized || first.protocol != "WSS" || retry.protocol != "WSS" || refreshed.protocol != "WSS" ||
		connections.Load() != 1 || lookups.Load() != 0 {
		t.Fatalf("registration flow changed: initial %+v, challenge retry %+v, refresh %+v, connections %d, lookups %d",
			first, retry, refreshed, connections.Load(), lookups.Load())
	}
	if err := flow.ForceShutdown(); err != nil {
		t.Fatal(err)
	}
	out = registrationTestPrepare(t, client, Update)
	if _, err := client.Send(ctx, out, send); err == nil || out.Message() == nil || lookups.Load() != 0 {
		t.Fatalf("lost pin submission = %v, owned %t, lookups %d", err, out.Message() != nil, lookups.Load())
	}
}
