package registration

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRegistrationReservedRemovalRemainsZeroAtTransmission(t *testing.T) {
	e := newEndpointTest(t, sipforge.Config{
		EnableTransactions:   true,
		ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{MaxEntries: 128},
	})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, sipforge.UDPOptions{})
	client, err := NewClient(e, Options{
		RegistrarText: []byte("sip:" + udpEndpointTestAddr(peer).String()),
		FromText:      []byte("<sip:caller@example.test>"),
		ToText:        []byte("<sip:caller@example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.PrepareRegister(UnregisterAll)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	if err := client.Reserve(out); err != nil {
		t.Fatal(err)
	}
	if err := client.Destroy(false); err != nil {
		t.Fatalf("destroy with only a reserved removal = %v", err)
	}

	if _, _, err := e.SendRequest(t.Context(), out, sipforge.StatelessOptions{Transport: transport}, nil); !errors.Is(err, sipforge.ErrInvalidTransaction) || out.Message() == nil {
		t.Fatalf("generic stateless send = %v, caller owns draft %t", err, out.Message() != nil)
	}
	if _, _, err := transport.Send(t.Context(), out, udpEndpointTestAddr(peer), nil); !errors.Is(err, sipforge.ErrInvalidTransaction) || out.Message() == nil {
		t.Fatalf("raw transport draft send = %v, caller owns draft %t", err, out.Message() != nil)
	}

	edited := make(chan struct{}, 1)
	expires := preparationHeader(t, "Expires", []byte("90"))
	registerEndpointDispatchTest(t, e, sipforge.Module{
		Name: "change-reserved-registration-expiry",
		TransmitRequest: func(out *sipforge.SendContext) error {
			index, _, present := out.Message().FindHeaderByType(sip.HeaderExpires, 0)
			if !present {
				return errors.New("wildcard removal fixture has no Expires")
			}
			edited <- struct{}{}
			return out.Message().ReplaceHeader(index, expires)
		},
	})
	callback := make(chan Result, 2)
	observe := func(_ *Client, result Result) { callback <- result }
	submission, err := client.Send(t.Context(), out, SendOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: transport},
		OnTransaction:    observe,
		OnComplete:       observe,
	})
	if err != nil || !submission.Inline || submission.Code != 503 || submission.Err == nil || out.Message() != nil {
		t.Fatalf("accepted removal with refused wire edit = %+v, error %v, caller owns draft %t", submission, err, out.Message() != nil)
	}
	endpointAwait(t, edited)
	requireEndpointUDPQuiet(t, peer)
	endpointQuiet(t, callback)
	if info := client.Info(); info.Busy || !info.Destroyed {
		t.Fatalf("registration after refused reserved removal = %+v", info)
	}
}

func TestRegistrationSubmitPreservesConfiguredRegistrar(t *testing.T) {
	e := newEndpointTest(t, sipforge.Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	other := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, sipforge.UDPOptions{})
	registrar := "sip:" + udpEndpointTestAddr(peer).String()
	client, err := NewClient(e, Options{
		RegistrarText: []byte(registrar),
		FromText:      []byte("<sip:caller@example.test>"),
		ToText:        []byte("<sip:caller@example.test>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.PrepareRegister(Update)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	want := out.Message().RequestURI()
	alternate, err := sip.ParseURI([]byte("sip:"+udpEndpointTestAddr(other).String()), sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Message().SetRequestURI(alternate); err != nil {
		t.Fatal(err)
	}
	options := SendOptions{StatelessOptions: sipforge.StatelessOptions{Transport: transport}}
	if _, err := client.Send(t.Context(), out, options); !errors.Is(err, ErrInvalidRequest) || out.Message() == nil || client.Info().Busy {
		t.Fatalf("edited draft submission = %v, live %t, state %+v", err, out.Message() != nil, client.Info())
	}
	if err := out.Message().SetRequestURI(want); err != nil {
		t.Fatal(err)
	}

	registerEndpointDispatchTest(t, e, sipforge.Module{
		Name: "change-registrar-before-encoding",
		TransmitRequest: func(out *sipforge.SendContext) error {
			return out.Message().SetRequestURI(alternate)
		},
	})
	submission, err := client.Send(t.Context(), out, options)
	if err != nil || !submission.Inline || !errors.Is(submission.Err, ErrInvalidRequest) || out.Message() != nil {
		t.Fatalf("hook-edited registration = %+v, error %v, live %t", submission, err, out.Message() != nil)
	}
	requireEndpointUDPQuiet(t, peer)
	requireEndpointUDPQuiet(t, other)
}

func TestRegistrationRetryRetainsSelectedTransport(t *testing.T) {
	f := registrationTestRetryFixture(t)
	config := registrationTestOptions(t, registrationTestTarget)
	config.Expires = Expiry{Seconds: 60, Present: true}
	config.Contacts = registrationTestContacts(t, "<sip:caller@example.test>")
	client := registrationTestNew(t, f.endpoint, config)
	selected := f.transport.Retain()
	if selected == nil {
		t.Fatal("could not retain the selected UDP transport")
	}
	results := make(chan Result, 1)
	options := SendOptions{
		StatelessOptions: sipforge.StatelessOptions{Transport: selected},
		OnComplete: func(_ *Client, result Result) {
			result.Response = nil
			results <- result
		},
	}
	out := registrationTestPrepare(t, client, Update)
	registrationTestAdmit(t, client, out, options)
	selected.Release()

	first := registrationTestRead(t, f)
	registrationTestReply(t, f, first, 423, "Interval Too Brief", "Min-Expires: 120\r\n")
	next := registrationTestRead(t, f)
	registrationTestNewAttempt(t, first, next)
	if got := registrationTestExpires(t, next.message); !got.Present || got.Seconds != 120 {
		t.Fatalf("corrected Expires = %+v, want 120", got)
	}
	registrationTestReply(t, f, next, 200, "OK", "")
	if result := endpointAwait(t, results); result.Code != 200 || result.Err != nil || result.CSeq != next.cseq {
		t.Fatalf("terminal registration result = %+v", result)
	}
}
