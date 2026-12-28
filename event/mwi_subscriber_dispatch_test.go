package event_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

func TestMessageWaitingUnsolicitedNotifyContinuesEndpointDispatch(t *testing.T) {
	endpoint := newEventEndpoint(t, sipforge.EndpointLimits{})
	service := newEventService(t, endpoint, event.ServiceOptions{})
	registerEventPackage(t, service, event.Package{Name: "message-summary", UnsolicitedNotify: true})
	registerEventPackage(t, service, event.Package{Name: "dialog"})
	peer, transport := newSubscribePeer(t, endpoint)

	type delivery struct {
		key        sipforge.TransactionKey
		err        error
		associated bool
		body       []byte
		media      sip.MediaType
	}
	received := make(chan delivery, 8)
	if _, err := endpoint.RegisterModule(sipforge.Module{
		Name:     "message-summary-endpoint-handler",
		Priority: 10,
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			message, ok := in.Message().(*sip.Message)
			if !ok || string(message.Method().Token()) != "NOTIFY" {
				return false
			}
			key, err := in.TransactionKey(sipforge.TransactionServer, message.Method())
			dialog := in.Dialog()
			defer dialog.Release()
			body := message.Body()
			received <- delivery{key: key, err: err, associated: dialog != nil || in.Transaction() != nil,
				body: bytes.Clone(body.Bytes()), media: body.MediaType()}
			return true
		},
	}); err != nil {
		t.Fatal(err)
	}
	const payload = "Messages-Waiting: yes\r\nVoice-Message: 2/0\r\n"
	for i, test := range []struct {
		name, to, fields string
		status           int
	}{
		{name: "unsolicited summary", fields: "Event: message-summary\r\nSubscription-State: terminated\r\n"},
		{name: "tagged summary", to: ";tag=unknown", fields: "Event: message-summary\r\nSubscription-State: active;expires=60\r\n", status: 481},
		{name: "package without unsolicited dispatch", fields: "Event: dialog\r\nSubscription-State: terminated\r\n", status: 481},
		{name: "missing state", fields: "Event: message-summary\r\n", status: 481},
		{name: "duplicate Event", fields: "Event: message-summary\r\no: message-summary\r\nSubscription-State: terminated\r\n", status: 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := fmt.Sprintf("NOTIFY sip:user@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-mwi-%d\r\n"+
				"Max-Forwards: 70\r\nFrom: <sip:mailbox@example.test>;tag=mailbox\r\n"+
				"To: <sip:user@example.test>%s\r\nCall-ID: mwi-dispatch-%d@example.test\r\n"+
				"CSeq: 1 NOTIFY\r\n%sContent-Type: application/simple-message-summary\r\nContent-Length: %d\r\n\r\n%s",
				transport.LocalAddr(), peer.LocalAddr(), i, test.to, i, test.fields, len(payload), payload)
			subscribePeerWrite(t, peer, transport.LocalAddr(), []byte(wire))
			if test.status != 0 {
				_, got := subscribePeerRead(t, peer, transport.LocalAddr())
				if got.StatusCode() != test.status {
					t.Fatalf("response status = %d, want %d", got.StatusCode(), test.status)
				}
				select {
				case got := <-received:
					t.Fatalf("subscription routing let an invalid request continue: %+v", got)
				default:
				}
				return
			}
			got := waitEventValue(t, received)
			if got.err != nil || got.associated || string(got.body) != payload ||
				string(got.media.Type) != "application" || string(got.media.Subtype) != "simple-message-summary" {
				t.Fatalf("downstream notification = %+v", got)
			}
			if tx := endpoint.FindTransaction(got.key); tx != nil {
				tx.Release()
				t.Fatal("event dispatch registered a transaction for the unsolicited notification")
			}
			if err := peer.SetReadDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			buffer := make([]byte, 4096)
			n, _, err := peer.ReadFromUDPAddrPort(buffer)
			var timeout net.Error
			if !errors.As(err, &timeout) || !timeout.Timeout() {
				t.Fatalf("event dispatch sent %q or read failed without a deadline: %v", buffer[:n], err)
			}
		})
	}
}
