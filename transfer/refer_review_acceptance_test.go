package transfer_test

import (
	"bytes"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transfer"
)

func TestREFERRejectionVetoAllowsRetry(t *testing.T) {
	p := newReferWirePeer(t)
	var vetoed atomic.Bool
	entered := make(chan struct{})
	keys := make(chan sipforge.TransactionKey, 2)
	_, err := p.endpoint.RegisterModule(sipforge.Module{
		Name:     "capture-refer-rejection",
		Priority: -1,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			method := in.Message().Method()
			if string(method.Token()) == "REFER" {
				key, err := in.TransactionKey(sipforge.TransactionServer, method)
				if err != nil {
					t.Error(err)
				}
				keys <- key
			}
			return false
		},
		TransmitResponse: func(out *sipforge.SendContext) error {
			if out.Message().StatusCode() == 400 && vetoed.CompareAndSwap(false, true) {
				close(entered)
				return errors.New("test refusal veto")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.register(t, transfer.ServiceOptions{})
	p.inboundTransfer(t, "REFER", "refusal-veto", 41, "", "", "")
	key := awaitValue(t, keys)
	awaitValue(t, entered)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(peerWait)
	defer deadline.Stop()
	for p.endpoint.WithTransaction(key, func(*sipforge.Transaction) {}) {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("ownerless rejection transaction remained registered")
		}
	}
	p.inboundTransfer(t, "REFER", "refusal-veto", 41, "", "", "")
	p.final(t, 400, "41 REFER")
}

func TestREFERRegistrationFailurePreservesCapabilities(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{"Accept capacity", sipforge.ErrEndpointCapacity},
		{"duplicate package", event.ErrDuplicatePackage},
	} {
		t.Run(test.name, func(t *testing.T) {
			ep, err := sipforge.NewEndpoint(sipforge.Config{
				Limits: sipforge.EndpointLimits{CapabilityItems: 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := ep.Close(); err != nil {
					t.Error(err)
				}
			})
			events, err := event.NewService(ep, event.ServiceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			duplicate := errors.Is(test.err, event.ErrDuplicatePackage)
			if duplicate {
				if err := events.RegisterPackage(event.Package{Name: "refer", MediaTypes: []string{"text/plain"}}); err != nil {
					t.Fatal(err)
				}
			} else if err := ep.AddCapabilities(sip.HeaderAccept, []byte("text/plain")); err != nil {
				t.Fatal(err)
			}
			svc, err := transfer.Register(events, transfer.ServiceOptions{})
			if svc != nil || !errors.Is(err, test.err) {
				t.Fatalf("register REFER = %v, %v, want %v", svc, err, test.err)
			}
			if ep.HasCapability(sip.HeaderAllow, []byte("REFER")) || ep.HasCapability(sip.HeaderSupported, []byte("tdialog")) ||
				ep.HasCapability(sip.HeaderAccept, []byte("message/sipfrag")) || !ep.HasCapability(sip.HeaderAccept, []byte("text/plain")) {
				t.Fatal("failed REFER registration changed the endpoint capabilities")
			}
			pkg, exists := events.Package("refer")
			if exists != duplicate || duplicate && (len(pkg.MediaTypes) != 1 || pkg.MediaTypes[0] != "text/plain") {
				t.Fatalf("failed REFER registration changed the event package: %+v, exists=%t", pkg, exists)
			}
		})
	}
}

func TestREFERAdmissionValidatesOpaqueURIAndAllowsGenericParameters(t *testing.T) {
	p := newReferWirePeer(t)
	type admission struct {
		resource *sip.URI
		call     sipforge.DialogKey
	}
	delivered := make(chan admission, 4)
	p.register(t, transfer.ServiceOptions{OnRefer: func(_ *transfer.Service, ev transfer.ReferEvent) bool {
		delivered <- admission{ev.ReferTo, ev.TargetDialog}
		return true
	}})
	call := p.confirmedDialog(t, false)
	key := call.Info().Key
	for _, test := range []struct{ name, field string }{
		{"malformed-bare-uri", "Refer-To: https://resource.example.test/%GG"},
		{"malformed-bracketed-uri", "Refer-To: <https://resource.example.test/%GG>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p.inboundTransfer(t, "REFER", test.name, 71, "", test.field+"\r\n", "")
			p.final(t, 400, "71 REFER")
			select {
			case got := <-delivered:
				t.Fatalf("malformed REFER reached application: %+v", got)
			default:
			}
		})
	}
	const resource = "sip:consult@example.test"
	for _, test := range []struct{ name, field string }{
		{"bare", resource + `;tag="note, retained"`},
		{"bracketed", `"Consultation" <` + resource + `>;tag="note, retained"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := fmt.Sprintf("Refer-To: %s\r\nTarget-Dialog: %s;local-tag=%s;id=\"call note\";remote-tag=%s\r\n",
				test.field, key.CallID, key.LocalTag, key.RemoteTag)
			p.inboundTransfer(t, "REFER", test.name, 71, "", fields, "")
			got := awaitValue(t, delivered)
			if got.call != key || got.resource == nil || !got.resource.Match(referURI(t, resource), sip.SIPURIMatchOptions{}) {
				t.Fatalf("valid REFER did not retain the resource and matched dialog: %+v", got)
			}
			uri, ok := got.resource.AsSIPURI()
			if !ok {
				t.Fatal("Refer-To did not expose a bare SIP URI")
			}
			if _, found := uri.Parameter("tag"); found {
				t.Fatal("Refer-To field parameter became a resource URI parameter")
			}
		})
	}
}

func TestREFERAdmissionRejectsAndReplaysOnAttachedTransaction(t *testing.T) {
	p := newReferWirePeer(t)
	delivered := make(chan struct{}, 2)
	p.register(t, transfer.ServiceOptions{OnRefer: func(*transfer.Service, transfer.ReferEvent) bool {
		delivered <- struct{}{}
		return true
	}})
	call := p.confirmedDialog(t, false)
	info := call.Info()
	method, err := sip.NewMethod([]byte("REFER"))
	if err != nil {
		t.Fatal(err)
	}
	usageDispatch := make(chan bool, 2)
	usage, err := call.AddUsage(sipforge.DialogUsageOptions{
		MethodToken:   method,
		ConfirmedOnly: true,
		Receive: func(_ *sipforge.Dialog, in *sipforge.ReceiveContext) bool {
			usageDispatch <- in.Transaction() != nil
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	wire := fmt.Appendf(nil, "REFER sip:sender@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-usage-fallthrough;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 49 REFER\r\n"+
		"Contact: <sip:recipient@%s>\r\nRefer-To: <sip:one@example.test>\r\nr: <sip:two@example.test>\r\nContent-Length: 0\r\n\r\n",
		p.transport.LocalAddr(), p.address(), info.Remote.Value(), info.Local.Value(), info.Key.CallID, p.address())
	p.write(t, wire)
	if !awaitValue(t, usageDispatch) {
		t.Fatal("declining dialog usage did not receive a transaction")
	}
	response := p.final(t, 400, "49 REFER")
	p.write(t, wire)
	replay := p.final(t, 400, "49 REFER")
	for _, kind := range []sip.HeaderType{sip.HeaderVia, sip.HeaderFrom, sip.HeaderTo, sip.HeaderCallID} {
		if got, want := headerValue(t, replay, kind), headerValue(t, response, kind); got != want {
			t.Fatalf("replayed header %v = %q, want %q", kind, got, want)
		}
	}
	if len(usageDispatch) != 0 || len(delivered) != 0 {
		t.Fatal("rejected original request or duplicate was redelivered")
	}
	if got := call.Info(); got.Key != info.Key || got.State != sipforge.DialogConfirmed {
		t.Fatalf("rejection changed the original call: %+v", got)
	}
}

func TestREFERPreparationUsesExactExplicitGRUU(t *testing.T) {
	p := newReferWirePeer(t)
	_, service := p.register(t, transfer.ServiceOptions{})
	dialog := p.dialog(t)
	t.Run("empty name address", func(t *testing.T) {
		sub, err := service.NewSubscriber(dialog, transfer.SubscriberOptions{Recipient: sip.NewNameAddress()})
		if sub != nil {
			t.Cleanup(sub.Close)
		}
		if sub != nil || err == nil {
			t.Fatalf("empty explicit recipient = %v, %v", sub, err)
		}
	})
	t.Run("GRUU-only difference", func(t *testing.T) {
		want := fmt.Sprintf("sip:recipient@%s;gr=desk", p.address())
		sub := newReferSubscriber(t, service, dialog, transfer.SubscriberOptions{Recipient: referURI(t, want)})
		draft := prepareRefer(t, sub, "sip:consult@example.test", transfer.ReferOptions{})
		if got := referTarget(t, draft.Message()); got != want {
			draft.Release()
			t.Fatalf("prepared recipient = %q, want %q", got, want)
		}
		wire := p.sendRefer(t, sub, draft)
		requireReferEnvelope(t, wire, want, "<sip:consult@example.test>")
	})
}

func TestREFERStatusFragmentRejectsInvalidSingletons(t *testing.T) {
	const start = "SIP/2.0 400 Invalid Request\r\n"
	for _, test := range []struct {
		name, rows string
		valid      bool
	}{
		{"duplicate case-folded From tag", "From: <sip:sender@example.test>;tag=one;TAG=two\r\n", false},
		{"duplicate compact From", "From: <sip:sender@example.test>;tag=one\r\nf: <sip:sender@example.test>;tag=two\r\n", false},
		{"duplicate compact To", "To: <sip:receiver@example.test>;tag=one\r\nt: <sip:receiver@example.test>;tag=two\r\n", false},
		{"duplicate compact Call-ID", "Call-ID: one@example.test\r\ni: two@example.test\r\n", false},
		{"duplicate CSeq", "CSeq: 19 INVITE\r\nCSeq: 20 INVITE\r\n", false},
		{"valid extra fields", "From: <sip:sender@example.test>;tag=one\r\nRetry-After: 6\r\n", true},
		{"valid compact metadata and counted body", "c: text/plain\r\nl: 3\r\n\r\na\x00b", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fragment := []byte(start + test.rows)
			body, err := sip.NewBody(sip.MediaType{Type: []byte("message"), Subtype: []byte("sipfrag")}, fragment)
			if err != nil {
				t.Fatal(err)
			}
			got, err := transfer.ParseStatusFragment(body)
			if !test.valid {
				if err == nil || got.StatusCode != 0 || len(got.Bytes) != 0 {
					t.Fatalf("invalid fragment produced %+v, %v", got, err)
				}
				return
			}
			if err != nil || got.StatusCode != 400 || got.Reason != "Invalid Request" || !bytes.Equal(got.Bytes, fragment) {
				t.Fatalf("valid fragment = %+v, %v, want %q", got, err, fragment)
			}
		})
	}
}
