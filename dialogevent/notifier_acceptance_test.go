package dialogevent_test

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/dialogevent"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

type dialogNotifierAllocation struct {
	notifier *event.Notifier
	dialog   *sipforge.Dialog
	tx       *sipforge.Transaction
	response chan int
	acks     chan uint32
	err      error
}

func installDialogNotifier(t *testing.T, peer *dialogWirePeer) <-chan dialogNotifierAllocation {
	t.Helper()
	created := make(chan dialogNotifierAllocation, 4)
	peer.service(t, event.ServiceOptions{OnSubscribe: func(service *event.Service, in *sipforge.ReceiveContext) bool {
		result := dialogNotifierAllocation{response: make(chan int, 2), acks: make(chan uint32, 4)}
		result.err = func() error {
			var err error
			result.tx, err = peer.endpoint.NewServerTransaction(in, func(_ *sipforge.Transaction, change sipforge.TransactionEvent) {
				if change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 {
					result.response <- change.StatusCode
				}
			})
			if err != nil {
				return err
			}
			if err = result.tx.FeedRequest(in); err != nil {
				return err
			}
			result.dialog, err = peer.endpoint.NewServerSubscribeDialog(in, result.tx, sipforge.ServerDialogOptions{
				ContactText: fmt.Appendf(nil, "<sip:observer@%s;gr=dialog-wire>", peer.transport.LocalAddr()),
			})
			if err != nil {
				return err
			}
			result.notifier, err = service.NewNotifier(result.dialog, in, result.tx, event.NotifierOptions{
				OnTransaction: func(_ *event.Notifier, tx *sipforge.Transaction, change sipforge.TransactionEvent) {
					if tx != nil && change.Kind == sipforge.TransactionReceive && change.StatusCode == 200 {
						result.acks <- tx.Info().CSeq
					}
				},
			})
			return err
		}()
		created <- result
		return true
	}}, dialogevent.PackageOptions{})
	return created
}

func admitDialogNotifier(t *testing.T, peer *dialogWirePeer, created <-chan dialogNotifierAllocation, id, accept string) dialogNotifierAllocation {
	t.Helper()
	peer.write(t, fmt.Appendf(nil, "SUBSCRIBE sip:observer@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-dialog-server-%s;rport\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:remote@%s>;tag=subscriber-%s\r\nTo: <sip:observer@%s>\r\n"+
		"Call-ID: dialog-server-%s@example.test\r\nCSeq: 1 SUBSCRIBE\r\nContact: <sip:remote@%s>\r\n"+
		"Event: dialog;id=%s\r\nExpires: 60\r\n%sContent-Length: 0\r\n\r\n",
		peer.transport.LocalAddr(), peer.address(), id, peer.address(), id, peer.transport.LocalAddr(), id, peer.address(), id, accept))
	result := awaitValue(t, created)
	if result.tx != nil {
		t.Cleanup(result.tx.Release)
	}
	if result.dialog != nil {
		t.Cleanup(result.dialog.Release)
	}
	if result.notifier != nil {
		t.Cleanup(result.notifier.Close)
	}
	if result.err != nil || result.notifier == nil {
		t.Fatalf("allocate generic dialog notifier: %v", result.err)
	}
	if err := result.notifier.RespondSubscribe(t.Context(), event.SubscribeResponse{}); err != nil {
		t.Fatal(err)
	}
	peer.final(t, 200, "1 SUBSCRIBE")
	if got := awaitValue(t, result.response); got != 200 {
		t.Fatalf("response write status = %d", got)
	}
	return result
}

func sendDialogNotification(t *testing.T, peer *dialogWirePeer, result dialogNotifierAllocation, id string, body *sip.Body) *dialogevent.Document {
	t.Helper()
	draft, err := result.notifier.PrepareNotify(event.NotifyOptions{State: event.Active, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if err := result.notifier.SendNotify(t.Context(), draft, event.NotifySendOptions{Transport: peer.transport, Peer: peer.address()}); err != nil {
		draft.Release()
		t.Fatal(err)
	}
	message := peer.read(t)
	if !message.IsRequest() || string(message.Method().Token()) != "NOTIFY" ||
		headerValue(t, message, sip.HeaderEvent) != "dialog;id="+id ||
		headerValue(t, message, sip.HeaderContentType) != dialogInfoMedia || message.Body() == nil {
		t.Fatalf("notification envelope = method %q, status %d, body %v", message.Method().Token(), message.StatusCode(), message.Body())
	}
	if wire := message.Body().Bytes(); !bytes.Equal(wire, body.Bytes()) {
		t.Fatalf("generic notifier changed application body: %q, want %q", wire, body.Bytes())
	}
	peer.reply(t, message, headerValue(t, message, sip.HeaderTo), "")
	awaitValue(t, result.acks)
	return parseDocument(t, string(message.Body().Bytes()))
}

func TestDialogApplicationComposedNotificationVersionStreams(t *testing.T) {
	peer := newDialogWirePeer(t)
	created := installDialogNotifier(t, peer)
	first := admitDialogNotifier(t, peer, created, "visible", "")
	second := admitDialogNotifier(t, peer, created, "empty", "Accept: application/dialog-info+xml\r\n")
	media := sip.MediaType{Type: []byte("application"), Subtype: []byte("dialog-info+xml")}

	visible := dialogXML("disclosed-a", "early") + dialogXML("disclosed-b", "confirmed")
	fullBody, err := sip.NewBody(media, []byte(documentXML(dialogInfoEntity, "0", "full", visible)))
	if err != nil {
		t.Fatal(err)
	}
	full := sendDialogNotification(t, peer, first, "visible", fullBody)
	if data := full.Data(); data.State != "full" || data.Version != 0 ||
		!slices.Equal(data.Dialogs, []dialogevent.DialogInfo{{ID: "disclosed-a", State: "early"}, {ID: "disclosed-b", State: "confirmed"}}) {
		t.Fatalf("initial visible full document = %+v", data)
	}

	emptyBody, err := dialogevent.BuildBody(dialogevent.DocumentData{State: "full", Entity: dialogInfoEntity, Version: 0})
	if err != nil {
		t.Fatal(err)
	}
	empty := sendDialogNotification(t, peer, second, "empty", emptyBody)
	if data := empty.Data(); data.State != "full" || data.Entity != dialogInfoEntity || data.Version != 0 || len(data.Dialogs) != 0 ||
		lexicalAttribute(t, empty.Root(), "xmlns") != dialogInfoNS {
		t.Fatalf("initial empty full document = %+v", data)
	}

	// The application suppresses a private change and spends no version.
	peer.expectQuiet(t)
	changed := dialogevent.DialogInfo{
		ID: "disclosed-a", State: "confirmed", Direction: "recipient",
		Remote: dialogevent.Participant{Identity: "sip:remote@example.test", Display: `Remote & "Outside"`, Target: "sip:remote@phone.example.test"},
	}
	partialBody, err := dialogevent.BuildBody(dialogevent.DocumentData{
		State: "partial", Entity: dialogInfoEntity, Version: 1, Dialogs: []dialogevent.DialogInfo{changed},
	})
	if err != nil {
		t.Fatal(err)
	}
	partial := sendDialogNotification(t, peer, first, "visible", partialBody)
	if data := partial.Data(); data.State != "partial" || data.Version != 1 || !slices.Equal(data.Dialogs, []dialogevent.DialogInfo{changed}) {
		t.Fatalf("next visible partial document = %+v", data)
	}
}
