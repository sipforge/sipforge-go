package endpoint

import (
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

const dialogServerRegressionURI = "sip:service@example.test"

func dialogServerRegressionRequest(method, sentBy string) []byte {
	wire := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-dialog-response-test;rport\r\n"+
		"From: <sip:caller@example.test>;tag=original-caller\r\nTo: <%s>\r\n"+
		"Call-ID: dialog-response-test@example.test\r\nCSeq: 37 %s\r\nMax-Forwards: 70\r\n",
		method, dialogServerRegressionURI, sentBy, dialogServerRegressionURI, method)
	if method == "INVITE" {
		wire = append(wire, "Contact: <sip:device@remote.example.test>\r\n"...)
	}
	return append(wire, "Content-Length: 0\r\n\r\n"...)
}

type dialogServerResponseFixture struct {
	endpoint  *Endpoint
	transport *Transport
	peer      *net.UDPConn
	requests  <-chan *ReceiveContext
	invite    *ReceiveContext
	tx        *Transaction
	dialog    *Dialog
	events    chan transactionIndexEvent
}

func newDialogServerResponseFixture(t *testing.T, automatic bool, hook func(*SendContext) error) dialogServerResponseFixture {
	t.Helper()
	e, requests := newInviteServerTransportFixture(t)
	registerEndpointDispatchTest(t, e, Module{Name: "dialog-server-response-test", TransmitResponse: hook})
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	request := dialogServerRegressionRequest("INVITE", udpEndpointTestAddr(peer).String())
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), request)
	in := inviteServerTransportReceive(t, requests)
	events := make(chan transactionIndexEvent, 16)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: !automatic}, transactionIndexOwner(events))
	dialog, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
	if err != nil || dialog == nil {
		t.Fatalf("attach server dialog = %v, %v", dialog, err)
	}
	t.Cleanup(dialog.Release)
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)
	return dialogServerResponseFixture{
		endpoint: e, transport: transport, peer: peer, requests: requests,
		invite: in, tx: tx, dialog: dialog, events: events,
	}
}

func TestDialogIdentityServerRejectsChangedPartyURIAfterTransmitHook(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		kind sip.HeaderType
	}{
		{name: "provisional-to", code: 183, kind: sip.HeaderTo},
		{name: "success-from", code: 200, kind: sip.HeaderFrom},
		{name: "trying-from", code: 100, kind: sip.HeaderFrom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := make(chan struct{}, 1)
			fixture := newDialogServerResponseFixture(t, false, func(out *SendContext) error {
				message := out.Message()
				if message.StatusCode() != tc.code {
					return nil
				}
				index, field, found := message.FindHeaderByType(tc.kind, 0)
				address, valid := field.Address()
				if !found || !valid {
					return errors.New("test response is missing its dialog party")
				}
				tag, _ := address.Tag()
				value := fmt.Appendf(nil, "<sip:different@changed.example.test>;tag=%s", tag)
				row, _, err := sip.ParseHeaderValue(field.Name(), value)
				if err != nil {
					return err
				}
				if err := message.ReplaceHeader(index, row); err != nil {
					return err
				}
				changed <- struct{}{}
				return nil
			})
			out, err := fixture.dialog.PrepareInviteResponse(fixture.invite, tc.code, "")
			if out == nil || err != nil {
				t.Fatalf("prepare response %d = %v, %v", tc.code, out, err)
			}
			t.Cleanup(func() {
				if out.Message() != nil {
					out.Release()
				}
			})
			original := fixture.dialog.Info().Key
			result, pending, err := fixture.tx.SendInviteResponse(t.Context(), out)
			endpointAwait(t, changed)
			if !errors.Is(err, ErrInvalidDialog) || result != (TransportSendResult{}) || pending || out.Message() == nil {
				t.Fatalf("response %d with changed party URI = %+v, pending %t, %v; caller owns %t",
					tc.code, result, pending, err, out.Message() != nil)
			}
			if info := fixture.dialog.Info(); info.Key != original || info.State != DialogInitial {
				t.Fatalf("rejected response changed dialog to %+v", info)
			}
			if info := fixture.tx.Info(); info.State != TransactionTrying || info.StatusCode != 0 {
				t.Fatalf("rejected response changed INVITE to %+v", info)
			}
			requireEndpointUDPQuiet(t, fixture.peer)
			endpointQuiet(t, fixture.events)
		})
	}
}

func TestDialogIdentityServerAutomaticTryingDoesNotSelectCancelTag(t *testing.T) {
	const tryingTag = "wire-only-trying-tag"
	tryingTo := preparationHeader(t, "To", []byte("<"+dialogServerRegressionURI+">;tag="+tryingTag))
	fixture := newDialogServerResponseFixture(t, true, func(out *SendContext) error {
		message := out.Message()
		if message.StatusCode() != 100 {
			return nil
		}
		index, _, _ := message.FindHeaderByType(sip.HeaderTo, 0)
		return message.ReplaceHeader(index, tryingTo)
	})
	read := func(code int, method sip.MethodKind) *sip.Message {
		t.Helper()
		return requireInviteCancelResponse(t, readInviteServerTransportUDP(t, fixture.peer, fixture.transport), code, method, 37)
	}
	trying := read(100, sip.MethodInvite)
	if got := preparedTag(t, trying, sip.HeaderTo); got != tryingTag {
		t.Fatalf("automatic 100 To tag = %q; want hook tag %q", got, tryingTag)
	}
	inviteServerTransportEvent(t, fixture.tx, fixture.events, TransactionTransmit, TransactionTrying, TransactionProceeding, 100)
	info := fixture.dialog.Info()
	if info.State != DialogInitial || info.Key.LocalTag == tryingTag || info.Key.LocalTag == "" {
		t.Fatalf("automatic 100 selected a dialog branch: %+v", info)
	}
	cancel := dialogServerRegressionRequest("CANCEL", udpEndpointTestAddr(fixture.peer).String())
	writeEndpointUDPTest(t, fixture.peer, fixture.transport.LocalAddr(), cancel)
	in := inviteServerTransportReceive(t, fixture.requests)
	result, pending, err := fixture.endpoint.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
	if err != nil || result.Err != nil || pending {
		t.Fatalf("respond to CANCEL = %+v, pending %t, %v", result, pending, err)
	}
	for _, response := range []*sip.Message{read(200, sip.MethodCancel), read(487, sip.MethodInvite)} {
		if got := preparedTag(t, response, sip.HeaderTo); got != info.Key.LocalTag {
			t.Errorf("response %d To tag = %q; want dialog tag %q", response.StatusCode(), got, info.Key.LocalTag)
		}
	}
	inviteServerTransportEvent(t, fixture.tx, fixture.events, TransactionTransmit, TransactionProceeding, TransactionCompleted, 487)
}
