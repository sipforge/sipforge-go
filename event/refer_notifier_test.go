package event_test

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReferNotifierNativeLeaseAndRefreshIdentity(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true, ReferenceDiagnostics: &sipforge.ReferenceDiagnosticsOptions{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	peer, transport := newSubscribePeer(t, endpoint)
	remote := peer.LocalAddr().String()
	local := transport.LocalAddr().String()
	contact := "<sip:notifier@" + local + ";gr=refer-test>"
	body, err := sip.NewBody(sip.MediaType{Type: []byte("message"), Subtype: []byte("sipfrag")}, []byte("SIP/2.0 100 Trying\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "refer", DefaultExpires: 300, MediaTypes: []string{"message/sipfrag"}, Notifier: true, ImplicitOnly: true})
	validated := make(chan string, 1)
	var validatedFirst atomic.Bool
	type allocation struct {
		notifier *event.Notifier
		dialog   *sipforge.Dialog
		tx       *sipforge.Transaction
		err      error
	}
	created := make(chan allocation, 2)
	if _, err := endpoint.RegisterModule(sipforge.Module{Name: "native-refer-notifier-fixture", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		if string(in.Message().Method().Token()) != "REFER" {
			return false
		}
		var result allocation
		result.tx, result.err = endpoint.NewServerTransaction(in, nil)
		if result.err == nil {
			result.err = result.tx.FeedRequest(in)
		}
		if result.err == nil {
			result.dialog = in.Dialog()
			if result.dialog == nil {
				result.dialog, result.err = endpoint.NewServerReferDialog(in, result.tx, sipforge.ServerDialogOptions{ContactText: []byte(contact)})
			}
		}
		if result.err == nil {
			result.notifier, result.err = service.NewReferNotifier(result.dialog, in, result.tx, event.ReferNotifierOptions{
				ProgressInterval: time.Second,
				ValidateFragment: func(fragment *sip.Body) error {
					if content := string(fragment.Bytes()); strings.Contains(content, "X-Trace:") && validatedFirst.CompareAndSwap(false, true) {
						validated <- content
					}
					return nil
				},
				Expires: 90, OmitEventID: true, NotifierOptions: event.NotifierOptions{
					NotifySend: event.NotifySendOptions{Transport: transport},
				},
			})
		}
		created <- result
		return true
	}}); err != nil {
		t.Fatal(err)
	}
	request := func(method string, seq int, to, target, fields string) {
		t.Helper()
		wire := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-refer-native-%d;rport\r\nFrom: <sip:subscriber@%s>;tag=subscriber\r\nTo: %s\r\nCall-ID: native-refer-subscription@example.test\r\nCSeq: %d %s\r\nContact: <sip:subscriber@%s>\r\nMax-Forwards: 70\r\n%sContent-Length: 0\r\n\r\n",
			method, target, remote, seq, remote, to, seq, method, remote, fields)
		subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
	}
	allocate := func() allocation {
		t.Helper()
		result := waitEventValue(t, created)
		if result.tx != nil {
			t.Cleanup(result.tx.Release)
		}
		if result.dialog != nil {
			t.Cleanup(result.dialog.Release)
		}
		if result.notifier != nil {
			t.Cleanup(result.notifier.Close)
		}
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result
	}
	read := func(methodOrCode string) *sip.Message {
		t.Helper()
		for {
			wire, message := subscribePeerRead(t, peer, transport.LocalAddr())
			if !message.IsRequest() && message.StatusCode() < 200 {
				continue
			}
			got := string(message.Method().Token())
			if !message.IsRequest() {
				got = fmt.Sprint(message.StatusCode())
			}
			if got != methodOrCode {
				t.Fatalf("got %q, want %s", wire, methodOrCode)
			}
			return message
		}
	}
	reply := func(notification *sip.Message) {
		t.Helper()
		wire := fmt.Appendf(nil, "SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\nContent-Length: 0\r\n\r\n",
			eventValue(t, notification, sip.HeaderVia), eventValue(t, notification, sip.HeaderFrom), eventValue(t, notification, sip.HeaderTo),
			eventValue(t, notification, sip.HeaderCallID), eventValue(t, notification, sip.HeaderCSeq))
		subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
	}
	checkReport := func(notification *sip.Message, identity string, expected *sip.Body) {
		t.Helper()
		if got := eventValue(t, notification, sip.HeaderEvent); got != identity {
			t.Fatalf("NOTIFY Event = %q, want %q", got, identity)
		}
		if got := notification.Body(); string(got.Bytes()) != string(expected.Bytes()) || !got.MediaType().Match(expected.MediaType(), sip.MediaAllParameters) {
			t.Fatalf("unexpected SIP fragment %q", got.Bytes())
		}
	}
	request("REFER", 0, "<sip:notifier@"+local+">", "sip:notifier@"+local,
		"Refer-To: <sip:target@example.test>\r\nExpires: 600\r\n")
	first := allocate()
	if got := first.notifier.Info(); got.State != event.Null || got.Expires != 90 || !got.Deadline.IsZero() {
		t.Fatalf("configured initial refer grant = %+v", got)
	}
	if err := first.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); !errors.Is(err, sipforge.ErrDialogState) {
		t.Fatalf("generic SUBSCRIBE response on REFER returned %v", err)
	}
	rewritten, err := sip.NewBody(body.MediaType(), []byte("SIP/2.0 180 Ringing\r\nX-Trace: transmitted\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	mismatched, err := sip.NewBody(body.MediaType(), []byte("SIP/2.0 200 OK\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	var hookBody atomic.Pointer[sip.Body]
	hookBody.Store(mismatched)
	rewrite, err := endpoint.RegisterModule(sipforge.Module{Name: "rewrite-refer-native-report", TransmitRequest: func(out *sipforge.SendContext) error {
		if string(out.Message().Method().Token()) == "NOTIFY" {
			return out.Message().SetBody(hookBody.Load())
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := first.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport}); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("active NOTIFY with a hook-replaced final report returned %v", err)
	}
	draft.Release()
	if last, at := first.notifier.LastReferReport(); last != nil || !at.IsZero() {
		t.Fatalf("vetoed report stored %v at %v", last, at)
	}
	hookBody.Store(rewritten)
	draft, err = first.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
	if err != nil {
		t.Fatal(err)
	}
	type notice struct {
		state      event.State
		body, last *sip.Body
		at         time.Time
	}
	written := make(chan notice, 1)
	if err := first.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport,
		OnWritten: func(snapshot *sip.Body) {
			last, at := first.notifier.LastReferReport()
			written <- notice{first.notifier.Info().State, snapshot, last, at}
		},
	}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	early := read("NOTIFY")
	checkReport(early, "refer", rewritten)
	if value := requireNotifierStateField(t, early, "active", "", true); value.Expires != 90 {
		t.Fatalf("early NOTIFY expiry = %d", value.Expires)
	}
	if got := waitEventValue(t, written); got.state != event.Active || got.at.IsZero() ||
		string(got.body.Bytes()) != string(rewritten.Bytes()) || string(got.last.Bytes()) != string(rewritten.Bytes()) {
		t.Fatalf("write hook saw state %v, body %q and committed body %q at %v", got.state, got.body.Bytes(), got.last.Bytes(), got.at)
	}
	if got := waitEventValue(t, validated); got != string(rewritten.Bytes()) {
		t.Fatalf("validator saw %q", got)
	}
	if err := endpoint.RemoveModule(rewrite); err != nil {
		t.Fatal(err)
	}
	reply(early)
	if err := first.notifier.RespondRefer(t.Context(), event.SubscribeResponse{HasExpires: true, Expires: 20}); err != nil {
		t.Fatal(err)
	}
	accept := read("200")
	if _, _, exists := accept.FindHeaderByType(sip.HeaderExpires, 0); exists || eventValue(t, accept, sip.HeaderContact) != contact {
		t.Fatal("REFER response negotiated expiry or changed its Contact")
	}
	draft, err = first.notifier.PrepareNotify(event.NotifyOptions{State: event.Active})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Peer: netip.MustParseAddrPort(remote)}); !errors.Is(err, sipforge.ErrUnsuitableTransport) {
		t.Fatalf("progress coalescing accepted invalid routing options: %v", err)
	}
	if err := first.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport,
		OnWritten: func(snapshot *sip.Body) { written <- notice{body: snapshot} },
	}); err != nil || draft.Message() != nil {
		t.Fatalf("coalesced progress did not consume the draft: %v", err)
	}
	requireQuietSubscribePeer(t, peer)
	select {
	case got := <-written:
		t.Fatalf("coalesced progress invoked OnWritten with %q", got.body.Bytes())
	default:
	}
	if last, _ := first.notifier.LastReferReport(); string(last.Bytes()) != string(rewritten.Bytes()) {
		t.Fatalf("coalescing changed the last written report to %q", last.Bytes())
	}
	to := eventValue(t, accept, sip.HeaderTo)
	target := strings.Trim(contact, "<>")
	request("SUBSCRIBE", 42, to, target, "Event: refer\r\nExpires: 60\r\n")
	read("403")
	request("SUBSCRIBE", 43, to, target, "Event: refer;id=0\r\nExpires: 60\r\nAccept: message/sipfrag;version=2.0\r\n")
	read("200")
	refresh := read("NOTIFY")
	checkReport(refresh, "refer", rewritten)
	requireNotifierStateField(t, refresh, "active", "", true)
	reply(refresh)
	request("SUBSCRIBE", 44, to, target, "Event: refer;id=0\r\nExpires: 0\r\n")
	read("200")
	terminal := read("NOTIFY")
	checkReport(terminal, "refer", rewritten)
	requireNotifierStateField(t, terminal, "terminated", "timeout", false)
	reply(terminal)
	request("REFER", 49, to, target, "Refer-To: <sip:second@example.test>\r\n")
	second := allocate()
	if err := second.notifier.RespondRefer(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	read("200")
	draft, err = second.notifier.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "noresource"})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport}); !errors.Is(err, sipforge.ErrInvalidTransaction) {
		t.Fatalf("noresource report with a provisional status returned %v", err)
	}
	draft.Release()
	draft, err = second.notifier.PrepareNotify(event.NotifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	report := read("NOTIFY")
	checkReport(report, "refer;id=49", body)
	reply(report)
	failed, err := sip.NewBody(body.MediaType(), []byte("SIP/2.0 486 Busy Here\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	draft, err = second.notifier.PrepareNotify(event.NotifyOptions{State: event.Terminated, Reason: "noresource", Body: failed})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: transport}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	ending := read("NOTIFY")
	checkReport(ending, "refer;id=49", failed)
	requireNotifierStateField(t, ending, "terminated", "noresource", false)
	reply(ending)
}

func TestReferServerRejectsObsoleteAcceptance(t *testing.T) {
	for _, path := range []string{"transaction", "stateful", "stateless"} {
		t.Run(path, func(t *testing.T) {
			endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: path != "stateless"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := endpoint.Close(); err != nil {
					t.Error(err)
				}
			})
			peer, transport := newSubscribePeer(t, endpoint)
			received := make(chan *sipforge.ReceiveContext, 1)
			_, err = endpoint.RegisterModule(sipforge.Module{Name: "receive-refer-acceptance", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
				retained, _ := in.Clone()
				received <- retained
				return true
			}})
			if err != nil {
				t.Fatal(err)
			}
			remote, local := peer.LocalAddr().String(), transport.LocalAddr().String()
			wire := fmt.Appendf(nil, "REFER sip:recipient@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-acceptance;rport\r\nFrom: <sip:sender@%s>;tag=sender\r\nTo: <sip:recipient@%s>\r\nCall-ID: acceptance-refer@example.test\r\nCSeq: 37 REFER\r\nMax-Forwards: 70\r\nContact: <sip:sender@%s>\r\nRefer-To: <sip:consult@example.test>\r\nContent-Length: 0\r\n\r\n",
				local, remote, remote, local, remote)
			subscribePeerWrite(t, peer, transport.LocalAddr(), wire)
			in := waitEventValue(t, received)
			if in == nil {
				t.Fatal("could not retain REFER")
			}
			defer in.Release()

			contact, _, err := sip.ParseHeaderValue([]byte("Contact"), fmt.Appendf(nil, "<sip:recipient@%s;gr=notifier>", local))
			if err != nil {
				t.Fatal(err)
			}
			var tx *sipforge.Transaction
			if path == "transaction" {
				tx, err = endpoint.NewServerTransaction(in, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Release()
				if err := tx.FeedRequest(in); err != nil {
					t.Fatal(err)
				}
			}
			respond := func(code int) (sipforge.TransportSendResult, bool, error) {
				if path == "stateful" {
					return endpoint.RespondStateful(t.Context(), in, code, "", []sip.Header{contact}, nil, sipforge.StatefulResponseOptions{})
				}
				out, err := endpoint.NewResponse(in, code, "")
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if out.Message() != nil {
						out.Release()
					}
				}()
				if err := out.Message().AppendHeader(contact); err != nil {
					t.Fatal(err)
				}
				var result sipforge.TransportSendResult
				var pending bool
				if tx != nil {
					result, pending, err = tx.SendResponse(t.Context(), out)
				} else {
					result, pending, err = endpoint.SendResponse(t.Context(), out, in, sipforge.ResponseSendOptions{}, nil)
				}
				if code == 202 && err != nil && out.Message() == nil {
					t.Error("rejected 202 consumed the draft")
				}
				return result, pending, err
			}
			if result, pending, err := respond(202); !errors.Is(err, sipforge.ErrInvalidTransaction) || pending || result != (sipforge.TransportSendResult{}) {
				t.Fatalf("local 202 result = %+v, pending %t, %v", result, pending, err)
			}
			if _, _, err := respond(200); err != nil {
				t.Fatalf("ordinary 200 after refusal: %v", err)
			}
			for {
				_, response := subscribePeerRead(t, peer, transport.LocalAddr())
				if response.StatusCode() < 200 {
					continue
				}
				if response.StatusCode() != 200 {
					t.Fatalf("wire final status = %d, want 200", response.StatusCode())
				}
				break
			}
		})
	}
}
