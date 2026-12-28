package message_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/message"
	"github.com/sipforge/sipforge-go/sip"
)

type messageCompletion struct {
	kind      sipforge.TransactionEventKind
	state     sipforge.TransactionState
	status    int
	tx        sipforge.TransactionInfo
	response  *sip.Message
	wire      []byte
	hasDialog bool
	err       error
}

func beginMessage(t *testing.T, client messageWireEnd, draft *sipforge.SendContext) <-chan messageCompletion {
	t.Helper()
	finals := make(chan messageCompletion, 3)
	options := sipforge.StatefulRequestOptions{
		StatelessOptions:  sipforge.StatelessOptions{Transport: client.transport},
		ReturnTransaction: true,
	}
	tx, err := client.endpoint.SendStatefulRequest(t.Context(), draft, options,
		func(tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			got := messageCompletion{kind: change.Kind, state: change.State, status: change.StatusCode, err: change.Err}
			if tx != nil {
				got.tx = tx.Info()
			}
			if in := change.Receive; in != nil {
				got.wire = bytes.Clone(in.FrameBytes())
				response, err := in.Message().Clone()
				got.response = response
				got.err = errors.Join(got.err, err)
				if dialog := in.Dialog(); dialog != nil {
					got.hasDialog = true
					dialog.Release()
				}
			}
			finals <- got
		},
	)
	if err != nil {
		draft.Release()
		t.Fatal(err)
	}
	if tx == nil {
		t.Fatal("stateful MESSAGE did not return the requested owned transaction")
	}
	t.Cleanup(tx.Release)
	return finals
}

type applicationMessageDelivery struct {
	request   *sip.Message
	wire      []byte
	status    int
	hasDialog bool
	err       error
}

func installMessageApplication(t *testing.T, server messageWireEnd, textOnly bool) <-chan applicationMessageDelivery {
	t.Helper()
	e := server.endpoint
	if e.HasCapability(sip.HeaderAllow, []byte("MESSAGE")) {
		t.Fatal("endpoint advertised MESSAGE before application registration")
	}
	if err := e.AddCapabilities(sip.HeaderAllow, []byte("MESSAGE")); err != nil {
		t.Fatal(err)
	}
	if !e.HasCapability(sip.HeaderAllow, []byte("MESSAGE")) {
		t.Fatal("application MESSAGE registration did not appear in Allow")
	}
	accept, _, err := sip.ParseHeaderValue([]byte("Accept"), []byte("text/plain"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	deliveries := make(chan applicationMessageDelivery, 3)
	_, err = e.RegisterModule(sipforge.Module{
		Name: "test-message-application",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if string(in.Message().Method().Token()) != "MESSAGE" {
				return false
			}
			request, err := in.Message().Clone()
			got := applicationMessageDelivery{request: request, wire: bytes.Clone(in.FrameBytes()), err: err}
			if dialog := in.Dialog(); dialog != nil {
				got.hasDialog = true
				dialog.Release()
			}
			if err == nil {
				status, reason := 200, "OK"
				var headers []sip.Header
				if body := request.Body(); body != nil {
					media := body.MediaType()
					kind := string(media.Type) + "/" + string(media.Subtype)
					switch {
					case kind == "text/plain":
					case !textOnly && kind == "message/cpim":
						status, reason = 202, "Accepted"
					case !textOnly && kind == compositionRootMedia:
					default:
						status, reason = 415, "Unsupported Media Type"
						headers = []sip.Header{accept}
					}
				}
				result, _, err := e.RespondStateful(ctx, in, status, reason, headers, nil, sipforge.StatefulResponseOptions{})
				got.status = status
				got.err = errors.Join(err, result.Err)
			}
			deliveries <- got
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return deliveries
}

func requireIndependentMessage(t *testing.T, packet []byte, request *sip.Message, target string, cseq uint32, media string, content []byte) {
	t.Helper()
	if !request.IsRequest() || string(request.Method().Token()) != "MESSAGE" {
		t.Fatalf("wire request method/status = %q/%d", request.Method().Token(), request.StatusCode())
	}
	if !bytes.HasPrefix(packet, []byte("MESSAGE "+target+" SIP/2.0\r\n")) {
		t.Fatalf("wire start line changed supplied target: %q", packet)
	}
	actual, err := request.RequestTargetText()
	if err != nil || string(actual) != target {
		t.Fatalf("application Request-URI = %q, %v", actual, err)
	}
	sequence, method, ok := messageHeader(t, request, sip.HeaderCSeq).CSeq()
	if !ok || sequence != cseq || string(method.Token()) != "MESSAGE" {
		t.Fatalf("CSeq = %d %q, valid=%t", sequence, method.Token(), ok)
	}
	requireNoMessageHeader(t, request, sip.HeaderContact)
	requireMessageBody(t, request, media, content)
}

func requireMessageFinalResponse(t *testing.T, response, request *sip.Message, status int) {
	t.Helper()
	if response == nil || response.IsRequest() || response.StatusCode() != status {
		t.Fatalf("expected SIP final %d, got %v", status, response)
	}
	for _, kind := range []sip.HeaderType{sip.HeaderCallID, sip.HeaderCSeq} {
		got, want := messageHeader(t, response, kind).Value(), messageHeader(t, request, kind).Value()
		if !bytes.Equal(got, want) {
			t.Fatalf("response header %v = %q, want %q", kind, got, want)
		}
	}
	requireNoMessageHeader(t, response, sip.HeaderContact)
	requireMessageBody(t, response, "", nil)
	if status == 415 {
		values, ok := messageHeader(t, response, sip.HeaderAccept).ListValues()
		if !ok || len(values) != 1 || string(values[0]) != "text/plain" {
			t.Fatalf("415 Accept = %q", values)
		}
	}
}

func messageFinalDialogKey(t *testing.T, response *sip.Message) sipforge.DialogKey {
	t.Helper()
	tag := func(kind sip.HeaderType) string {
		address, ok := messageHeader(t, response, kind).Address()
		if !ok {
			t.Fatalf("invalid address header %v", kind)
		}
		value, ok := address.Tag()
		if !ok || len(value) == 0 {
			t.Fatalf("missing tag in response header %v", kind)
		}
		return string(value)
	}
	return sipforge.DialogKey{
		CallID:   string(messageHeader(t, response, sip.HeaderCallID).Value()),
		LocalTag: tag(sip.HeaderFrom), RemoteTag: tag(sip.HeaderTo),
	}
}

func requireNoMessageDialog(t *testing.T, end messageWireEnd, key sipforge.DialogKey) {
	t.Helper()
	if dialog := end.endpoint.FindDialog(key); dialog != nil {
		dialog.Release()
		t.Fatalf("independent MESSAGE unexpectedly installed dialog %+v", key)
	}
}

func TestIndependentMESSAGEWireExchangeAndApplicationFinals(t *testing.T) {
	const cpim = "From: <im:writer@example.test>\r\nTo: <im:reader@example.test>\r\n" +
		"DateTime: 2026-03-19T13:45:00Z\r\n\r\nContent-Type: text/plain\r\n\r\nOpaque body"
	for i, test := range []struct {
		name, media string
		content     string
		status      int
		replay      bool
	}{
		{"plain text at destination", "text/plain", "Hello, π\x00 end", 200, true},
		{"CPIM at intermediary", "message/cpim", cpim, 202, false},
		{"composing indication", compositionRootMedia, "", 200, false},
		{"no entity", "", "", 200, false},
		{"unsupported representation", "image/png", "opaque image octets", 415, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := newMessageWirePeer(t)
			timers := sipforge.TransactionTimers{T1: 2 * time.Second, TD: 4 * time.Second}
			client, server := newMessageWireEnd(t, timers), newMessageWireEnd(t, timers)
			deliveries := installMessageApplication(t, server, test.status == 415)

			cseq := uint32(41 + i)
			var text []byte
			if test.media == "text/plain" {
				text = []byte(test.content)
			}
			draft, target := peer.newRequest(t, client, "MESSAGE", cseq, text)
			requireNoMessageHeader(t, draft.Message(), sip.HeaderContact)
			content := []byte(test.content)
			var body *sip.Body
			switch test.media {
			case "message/cpim":
				var err error
				body, err = sip.NewBody(sip.MediaType{Type: []byte("message"), Subtype: []byte("cpim")}, content)
				if err != nil {
					draft.Release()
					t.Fatal(err)
				}
			case compositionRootMedia:
				value := message.Composition{Active: true, MediaHint: "text/plain", HasMediaHint: true, Refresh: "60"}
				var err error
				body, err = message.BuildCompositionBody(value)
				if err != nil {
					draft.Release()
					t.Fatal(err)
				}
				content = bytes.Clone(body.Bytes())
			case "image/png":
				var err error
				body, err = sip.NewBody(sip.MediaType{Type: []byte("image"), Subtype: []byte("png")}, content)
				if err != nil {
					draft.Release()
					t.Fatal(err)
				}
			}
			if body != nil {
				if err := draft.Message().SetBody(body); err != nil {
					draft.Release()
					t.Fatal(err)
				}
			}
			finals := beginMessage(t, client, draft)
			requestWire, request := peer.read(t, client)
			requireIndependentMessage(t, requestWire, request, target, cseq, test.media, content)
			peer.write(t, server, requestWire)
			app := awaitMessageValue(t, deliveries)
			if app.err != nil || app.status != test.status || app.hasDialog || !bytes.Equal(app.wire, requestWire) {
				t.Fatalf("application handling = %+v, want status %d and the same frame", app, test.status)
			}
			requireIndependentMessage(t, app.wire, app.request, target, cseq, test.media, content)
			if !bytes.Equal(messageHeader(t, app.request, sip.HeaderCallID).Value(), messageHeader(t, request, sip.HeaderCallID).Value()) {
				t.Fatal("application did not receive the transmitted Call-ID")
			}

			responseWire, response := peer.read(t, server)
			requireMessageFinalResponse(t, response, request, test.status)
			peer.write(t, client, responseWire)
			final := awaitMessageValue(t, finals)
			if final.kind != sipforge.TransactionReceive || final.state != sipforge.TransactionCompleted ||
				final.err != nil || final.status != test.status || final.tx.StatusCode != test.status ||
				final.tx.CSeq != cseq || final.tx.Role != sipforge.TransactionClient || final.hasDialog ||
				!bytes.Equal(final.wire, responseWire) {
				t.Fatalf("client outcome = %+v, want the actual wire response %d", final, test.status)
			}
			requireMessageFinalResponse(t, final.response, request, test.status)
			if test.status == 200 {
				key := messageFinalDialogKey(t, response)
				requireNoMessageDialog(t, client, key)
				key.LocalTag, key.RemoteTag = key.RemoteTag, key.LocalTag
				requireNoMessageDialog(t, server, key)
			}
			if test.replay {
				peer.write(t, server, requestWire)
				replay, replayed := peer.read(t, server)
				if !bytes.Equal(replay, responseWire) {
					t.Fatalf("retained final did not replay byte for byte:\n%s\n%s", responseWire, replay)
				}
				requireMessageFinalResponse(t, replayed, request, test.status)
				peer.write(t, client, replay)
			}
			peer.expectQuiet(t)
			select {
			case duplicate := <-deliveries:
				t.Fatalf("unexpected second application delivery: %+v", duplicate)
			case duplicate := <-finals:
				t.Fatalf("unexpected second client completion: %+v", duplicate)
			default:
			}
		})
	}
}

func TestMESSAGELocalTimeoutHasNoReceivedResponseOrACK(t *testing.T) {
	peer := newMessageWirePeer(t)
	client := newMessageWireEnd(t, sipforge.TransactionTimers{
		T1: time.Second, T2: time.Second, TD: 60 * time.Millisecond,
	})
	draft, target := peer.newRequest(t, client, "MESSAGE", 19, []byte("no final response"))
	finals := beginMessage(t, client, draft)
	wire, request := peer.read(t, client)
	requireIndependentMessage(t, wire, request, target, 19, "text/plain", []byte("no final response"))
	outcome := awaitMessageValue(t, finals)
	if outcome.kind != sipforge.TransactionProtocolTimer || outcome.state != sipforge.TransactionTerminated ||
		outcome.status != 408 || !errors.Is(outcome.err, sipforge.ErrTransactionTimeout) ||
		outcome.response != nil || len(outcome.wire) != 0 || outcome.tx.StatusCode != 408 || outcome.hasDialog {
		t.Fatalf("local MESSAGE outcome = %+v", outcome)
	}
	peer.expectQuiet(t)
	select {
	case duplicate := <-finals:
		t.Fatalf("unexpected second timeout completion: %+v", duplicate)
	default:
	}
}

func TestCoreOnlyMESSAGEHasNoAllowOrAutonomousResponse(t *testing.T) {
	p := newMessageWirePeer(t)
	server := newMessageWireEnd(t, sipforge.TransactionTimers{})
	if server.endpoint.HasCapability(sip.HeaderAllow, []byte("MESSAGE")) {
		t.Fatal("core-only endpoint advertised MESSAGE")
	}
	passed := make(chan string, 1)
	if _, err := server.endpoint.RegisterModule(sipforge.Module{
		Name: "test-message-ingress-barrier",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if string(in.Message().Method().Token()) != "OPTIONS" {
				return false
			}
			passed <- string(in.FrameBytes())
			return true
		},
	}); err != nil {
		t.Fatal(err)
	}
	send := func(method string, seq int) string {
		t.Helper()
		wire := fmt.Sprintf("%s sip:reader@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-core-%d;rport\r\n"+
			"Max-Forwards: 70\r\nFrom: <sip:writer@example.test>;tag=client\r\nTo: <sip:reader@example.test>\r\n"+
			"Call-ID: core-only-%d@example.test\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n",
			method, server.address, p.address, seq, seq, seq, method)
		p.write(t, server, []byte(wire))
		return wire
	}
	send("MESSAGE", 1)
	barrier := send("OPTIONS", 2)
	if got := awaitMessageValue(t, passed); got != barrier {
		t.Fatalf("unexpected receive barrier frame: %q", got)
	}
	p.expectQuiet(t)
	if server.endpoint.HasCapability(sip.HeaderAllow, []byte("MESSAGE")) {
		t.Fatal("unclaimed incoming MESSAGE caused a capability advertisement")
	}
}
