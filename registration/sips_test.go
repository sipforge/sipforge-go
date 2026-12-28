package registration

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationValidatesContactSchemesBeforeAndAfterHooks(t *testing.T) {
	fixture := registrationTestRetryFixture(t)
	options := registrationTestOptions(t, registrationTestTarget)
	secure := "<sips:other@192.0.2.11>"
	options.Contacts = registrationTestContacts(t, "<sip:device@192.0.2.10>", secure)
	if _, err := NewClient(fixture.endpoint, options); !errors.Is(err, ErrInvalidURI) {
		t.Fatalf("mixed Contact configuration error = %v", err)
	}
	options.Contacts = registrationTestContacts(t, "<sip:device@192.0.2.10>", "<mailto:operator@example.test>")
	client := registrationTestNew(t, fixture.endpoint, options)
	out := registrationTestPrepare(t, client, Update)
	index, original, ok := out.Message().FindHeaderByType(sip.HeaderContact, 0)
	if !ok {
		t.Fatal("prepared request has no Contact")
	}
	generic, err := sip.NewGenericHeader([]byte("m"), []byte("<sip:device@192.0.2.10>, "+secure))
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().ReplaceHeader(index, generic); err != nil {
		t.Fatal(err)
	}
	sendOptions := SendOptions{StatelessOptions: sipforge.StatelessOptions{Transport: fixture.transport}}
	if _, err := client.Send(t.Context(), out, sendOptions); !errors.Is(err, ErrInvalidURI) || out.Message() == nil || client.Info().Busy {
		t.Fatalf("mixed draft error = %v, caller owns %t, state %+v", err, out.Message() != nil, client.Info())
	}
	if err := out.Message().ReplaceHeader(index, original); err != nil {
		t.Fatal(err)
	}
	bad := registrationTestContacts(t, secure)[0]
	registerEndpointDispatchTest(t, fixture.endpoint, sipforge.Module{Name: "change-registration-contact-profile", TransmitRequest: func(out *sipforge.SendContext) error {
		message := out.Message()
		index, _, present := message.FindHeaderByType(sip.HeaderContact, 0)
		if !present {
			return errors.New("registration fixture has no Contact")
		}
		return message.ReplaceHeader(index, bad)
	}})
	submission, err := client.Send(t.Context(), out, sendOptions)
	if err != nil || !submission.Inline || !errors.Is(submission.Err, ErrInvalidURI) || out.Message() != nil {
		t.Fatalf("mixed transmit hook submission = %+v, error %v, caller owns %t", submission, err, out.Message() != nil)
	}
	requireEndpointUDPQuiet(t, fixture.first)
}

func TestRegistrationConfigurationComparesWireBindingIdentity(t *testing.T) {
	endpoint := newEndpointTest(t, sipforge.Config{EnableTransactions: true})
	t.Cleanup(func() { _ = endpoint.Close() })
	options := registrationTestOptions(t, registrationTestTarget)
	options.Contacts = registrationTestContacts(t, "<sip:device@192.0.2.10;method=INVITE>;expires=40", "<sip:device@192.0.2.10>;expires=70")
	client := registrationTestNew(t, endpoint, options)
	initial := registrationTestPrepare(t, client, Update)
	if got := registrationTestBindings(t, initial.Message()); len(got) != 1 || got[0].expires.Seconds != 40 {
		t.Fatalf("prepared equivalent Contacts = %+v", got)
	}
	if err := client.SetContacts(options.Contacts[1]); err != nil {
		t.Fatal(err)
	}
	replacement := registrationTestPrepare(t, client, Update)
	if got := registrationTestBindings(t, replacement.Message()); len(got) != 1 || got[0].expires.Seconds != 70 {
		t.Fatalf("replacing equivalent Contact staged an incorrect removal: %+v", got)
	}
}

func TestRegistrationSIPSWildcardRemovalOverTLS(t *testing.T) {
	ca := newSIPTLSAuthority(t, "registration certificate authority")
	version := sipTLSVersionOptions(tls.VersionTLS12)
	certificate := ca.issue(t, 2, x509.ExtKeyUsageServerAuth, sipTLSIdentity)
	listenerOptions := sipforge.TLSListenerOptions{Server: sipforge.TLSServerOptions{TLSOptions: version, Certificate: certificate}}
	policy := sipTLSClientPolicy(t, ca, sipforge.TLSClientOptions{TLSOptions: version})
	server := newEndpointTest(t, sipforge.Config{})
	t.Cleanup(func() { _ = server.Close() })
	received := make(chan *sip.Message, 1)
	replyErrors := make(chan error, 1)
	registerEndpointDispatchTest(t, server, sipforge.Module{Name: "registration-wildcard-tls-registrar", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		request, err := in.Message().Clone()
		received <- request
		if err == nil {
			_, _, err = server.Respond(t.Context(), in, 200, "OK", nil, nil, sipforge.ResponseSendOptions{}, nil)
		}
		replyErrors <- err
		return true
	}})
	address := startEndpointTLSTest(t, server, tcpEndpointTestBind, listenerOptions).LocalAddr()
	endpoint := newEndpointTest(t, sipforge.Config{EnableTransactions: true})
	t.Cleanup(func() { _ = endpoint.Close() })
	connected := make(chan struct{}, 1)
	clientListenerOptions := listenerOptions
	clientListenerOptions.StateHandler = func(_ *sipforge.Transport, event sipforge.TransportStateEvent) {
		if event == sipforge.TransportStateConnected {
			connected <- struct{}{}
		}
	}
	startEndpointTLSTest(t, endpoint, tcpEndpointTestBind, clientListenerOptions)
	flow, err := endpoint.AcquireTLS(address, sipforge.TLSAcquireOptions{Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(flow.Release)
	endpointAwait(t, connected)

	target := "sips:" + address.String()
	client := registrationTestNew(t, endpoint, Options{
		RegistrarText: []byte(target),
		FromText:      []byte("<sips:subscriber@example.test>"),
		ToText:        []byte("<sips:subscriber@example.test>"),
		Contacts:      registrationTestContacts(t, "<sips:device@192.0.2.10>"),
	})
	out := registrationTestPrepare(t, client, UnregisterAll)
	results := make(chan Result, 1)
	registrationTestAdmit(t, client, out, SendOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: flow, TLSClientPolicy: policy},
		OnComplete: func(_ *Client, result Result) {
			result.Response = nil
			results <- result
		},
	})
	request := endpointAwait(t, received)
	if err := endpointAwait(t, replyErrors); err != nil {
		t.Fatalf("reply on TLS flow: %v", err)
	}
	requireDialogIdentityURI(t, request.RequestURI(), target)
	bindings := registrationTestBindings(t, request)
	expiry := registrationTestExpires(t, request)
	if request.Method().Kind() != sip.MethodRegister || len(bindings) != 1 || !bindings[0].wildcard || !expiry.Present || expiry.Seconds != 0 {
		t.Fatalf("wildcard TLS request has method %q, bindings %+v, expiry %+v", request.Method().Token(), bindings, expiry)
	}
	if result := endpointAwait(t, results); result.Code != 200 || result.Err != nil || !result.Unregister {
		t.Fatalf("wildcard TLS completion = %+v", result)
	}
}
