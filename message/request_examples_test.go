package message_test

import (
	"fmt"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

type messagePolicyDatagramPeer struct {
	peer   messageWirePeer
	sender messageWireEnd
	target string
}

func newMessagePolicyDatagramPeer(t *testing.T, endpoint *sipforge.Endpoint) messagePolicyDatagramPeer {
	t.Helper()
	peer := newMessageWirePeer(t)
	transport := messagePolicyUDP(t, endpoint)
	return messagePolicyDatagramPeer{peer, messageWireEnd{endpoint: endpoint, address: transport.LocalAddr(), transport: transport},
		"sip:recipient@" + peer.address.String()}
}

func (peer messagePolicyDatagramPeer) receive(t *testing.T, method string) *sip.Message {
	t.Helper()
	wire, msg := peer.peer.read(t, peer.sender)
	if !msg.IsRequest() || string(msg.Method().Token()) != method {
		t.Fatalf("got %q, want %s request", wire, method)
	}
	return msg
}

func (peer messagePolicyDatagramPeer) reply(t *testing.T, request *sip.Message, code int, extra string) {
	t.Helper()
	field := func(kind sip.HeaderType) sip.Header {
		t.Helper()
		return messageHeader(t, request, kind)
	}
	to := field(sip.HeaderTo)
	toValue := string(to.Value())
	party, _ := to.Address()
	if _, tagged := party.Tag(); code != 100 && !tagged {
		toValue += ";tag=policy-remote"
	}
	wire := fmt.Appendf(nil, "SIP/2.0 %d Test\r\nVia: %s\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
		code, field(sip.HeaderVia).Value(), field(sip.HeaderFrom).Value(), toValue, field(sip.HeaderCallID).Value(), field(sip.HeaderCSeq).Value(), extra)
	peer.peer.write(t, peer.sender, wire)
}

func messagePolicyConfirmedDialog(t *testing.T, endpoint *sipforge.Endpoint, peer messagePolicyDatagramPeer) *sipforge.Dialog {
	t.Helper()
	dialog, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText: []byte("<sip:sender@example.test>"), RemoteText: []byte("<sip:recipient@example.test>"), TargetText: []byte(peer.target),
		ContactText: []byte("<sip:sender@" + peer.sender.address.String() + ">"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dialog.Release)
	invite, err := dialog.PrepareInvite()
	if err != nil {
		t.Fatal(err)
	}
	final := make(chan messagePolicyFinal, 1)
	tx, err := dialog.NewInviteTransaction(invite, func(tx *sipforge.Transaction, change sipforge.TransactionEvent) {
		if change.Kind == sipforge.TransactionReceive && change.StatusCode >= 200 {
			recordMessagePolicyFinal(final)(tx, change)
		}
	})
	if err != nil {
		invite.Release()
		t.Fatal(err)
	}
	defer tx.Release()
	result, _, err := tx.SendInvite(t.Context(), invite, peer.sender.transport, peer.peer.address, sipforge.InviteClientOptions{})
	if err != nil {
		invite.Release()
		t.Fatal(err)
	}
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	peer.reply(t, peer.receive(t, "INVITE"), 200, "Contact: <"+peer.target+">\r\n")
	assertMessagePolicyResponse(t, awaitMessageValue(t, final), 200)
	if info := dialog.Info(); info.State != sipforge.DialogConfirmed || info.Key.RemoteTag == "" {
		t.Fatalf("dialog was not confirmed: %+v", info)
	}
	ack, err := dialog.PrepareSuccessACK(tx)
	if err != nil {
		t.Fatal(err)
	}
	result, _, err = dialog.SendSuccessACK(t.Context(), ack, peer.sender.transport, peer.peer.address, nil)
	if err != nil {
		ack.Release()
		t.Fatal(err)
	}
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	peer.receive(t, "ACK")
	return dialog
}

func TestMessageApplicationDefersPendingURIsAndDialogs(t *testing.T) {
	for _, test := range []struct {
		name               string
		inDialog, endLocal bool
	}{
		{name: "same Request-URI"},
		{name: "same dialog with unknown downstream", inDialog: true},
		{name: "same Request-URI after local termination", endLocal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint := messagePolicyEndpoint(t)
			peer := newMessagePolicyDatagramPeer(t, endpoint)
			var dialog *sipforge.Dialog
			if test.inDialog {
				dialog = messagePolicyConfirmedDialog(t, endpoint, peer)
			}
			outcomes := make(chan messagePolicyFinal, 4)
			observe := func(tx *sipforge.Transaction, change sipforge.TransactionEvent) {
				if change.Kind == sipforge.TransactionReceive || change.State == sipforge.TransactionTerminated {
					recordMessagePolicyFinal(outcomes)(tx, change)
				}
			}
			send := func(number int) *sipforge.Transaction {
				var tx *sipforge.Transaction
				var err error
				body := []byte(fmt.Sprintf("message %d", number))
				if dialog == nil {
					draft := messagePolicyDraft(t, endpoint, peer.target, fmt.Sprintf("pending-%d@example.test", number), body)
					tx, err = endpoint.StartClientTransaction(t.Context(), draft, observe)
				} else {
					draft, prepareErr := dialog.PrepareRequest(messagePolicyMethod(t, "MESSAGE"), sipforge.DialogRequestOptions{})
					if prepareErr != nil {
						t.Fatal(prepareErr)
					}
					media := sip.MediaType{Type: []byte("text"), Subtype: []byte("plain")}
					payload, bodyErr := sip.NewBody(media, body)
					if bodyErr == nil {
						bodyErr = draft.Message().SetBody(payload)
					}
					if bodyErr != nil {
						draft.Release()
						t.Fatal(bodyErr)
					}
					tx, err = dialog.SendRequest(t.Context(), draft, sipforge.DialogSendOptions{Transport: peer.sender.transport, Peer: peer.peer.address}, observe)
					if err != nil {
						draft.Release()
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(tx.Release)
				return tx
			}
			// The application keeps a single queue for this target (or dialog).
			// Provisional outcomes leave it occupied; a final or local failure
			// lets it advance.
			var pending *sipforge.Transaction
			var queued []int
			enqueue := func(number int) {
				if pending != nil {
					queued = append(queued, number)
					return
				}
				pending = send(number)
			}
			advance := func(result messagePolicyFinal) {
				if result.actual < 200 && result.state != sipforge.TransactionTerminated {
					return
				}
				pending = nil
				if len(queued) != 0 {
					next := queued[0]
					queued = queued[1:]
					enqueue(next)
				}
			}
			enqueue(1)
			first := peer.receive(t, "MESSAGE")
			enqueue(2)
			peer.peer.expectQuiet(t)
			peer.reply(t, first, 100, "")
			provisional := awaitMessageValue(t, outcomes)
			assertMessagePolicyResponse(t, provisional, 100)
			advance(provisional)
			peer.peer.expectQuiet(t)
			if test.endLocal {
				if err := pending.Terminate(0); err != nil {
					t.Fatal(err)
				}
			} else {
				peer.reply(t, first, 200, "")
			}
			final := awaitMessageValue(t, outcomes)
			if test.endLocal {
				if final.kind != sipforge.TransactionLocalTermination || final.actual != 0 || final.state != sipforge.TransactionTerminated {
					t.Fatalf("application received no local terminal outcome: %+v", final)
				}
			} else {
				assertMessagePolicyResponse(t, final, 200)
			}
			advance(final)
			second := peer.receive(t, "MESSAGE")
			if !first.RequestURI().Match(second.RequestURI(), sip.SIPURIMatchOptions{Protocol: true}) ||
				string(first.Body().Bytes()) != "message 1" || string(second.Body().Bytes()) != "message 2" {
				t.Fatal("deferred MESSAGE did not preserve the target and application order")
			}
			peer.reply(t, second, 200, "")
			final = awaitMessageValue(t, outcomes)
			assertMessagePolicyResponse(t, final, 200)
			advance(final)
			if pending != nil || len(queued) != 0 {
				t.Fatal("application queue did not return to idle")
			}
		})
	}
}
