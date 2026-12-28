package endpoint

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestInviteServerReplayCapturePrecedesAccepted(t *testing.T) {
	for _, network := range []string{"UDP", "TCP"} {
		t.Run(network, func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			peer := newInviteServerTestPeer(t, e, network == "TCP")
			var hooks atomic.Int32
			added := preparationHeader(t, "X-Response-Marker", []byte("after-transmit-hook"))
			registerEndpointDispatchTest(t, e, Module{
				Name: "invite-success-replay-marker",
				TransmitResponse: func(out *SendContext) error {
					hooks.Add(1)
					return out.Message().AppendHeader(added)
				},
			})
			const id = "invite-replay-capture"
			wire := bytes.Replace(peer.request("INVITE", "z9hG4bK-replay-capture", "", id, "", 27), []byte("Content-Length:"),
				[]byte("Timestamp: 12345\r\nRecord-Route: <sip:proxy.example.test;lr>\r\nContact: <sip:caller@contact.example.test>\r\nContent-Length:"), 1)
			peer.write(wire)
			in := endpointAwait(t, requests)
			if in == nil {
				t.Fatal("could not clone received INVITE")
			}
			defer func() {
				if in.Message() != nil {
					in.Release()
				}
			}()
			type captureEvent struct {
				replay *InviteReplay
				at     time.Time
				timers TransactionTimers
				info   TransactionInfo
				l      time.Time
			}
			order := make(chan captureEvent, 4)
			tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(tx *Transaction, event TransactionEvent) {
				if event.Kind == TransactionTransmit && event.State == TransactionAccepted {
					order <- captureEvent{info: tx.Info(), l: inviteServerTestTimerSnapshot(tx).l}
				}
			})
			d, err := e.NewServerDialog(in, tx, ServerDialogOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer d.Release()
			template, err := d.CaptureInviteResponse(in)
			if err != nil || d.Endpoint() != e || tx.Info().State != TransactionNull {
				t.Fatalf("capture while Null: %v, endpoint %p, state %v", err, d.Endpoint(), tx.Info().State)
			}
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			in.Release()
			trying, err := template.Prepare(100, "")
			if err != nil {
				t.Fatal(err)
			}
			defer trying.Release()
			_, timestamp, hasTimestamp := trying.Message().FindHeaderByName([]byte("Timestamp"), nil, 0)
			if !hasTimestamp || string(timestamp.Value()) != "12345" || preparedTag(t, trying.Message(), sip.HeaderTo) != "" {
				t.Fatal("100 template lost original Timestamp or untagged To")
			}
			out, err := template.Prepare(200, "")
			if err != nil {
				t.Fatal(err)
			}
			defer releaseUnsentDialogUsageDraft(out)
			_, _, hasTimestamp = out.Message().FindHeaderByName([]byte("Timestamp"), nil, 0)
			_, _, hasContact := out.Message().FindHeaderByType(sip.HeaderContact, 0)
			_, _, hasRoute := out.Message().FindHeaderByType(sip.HeaderRecordRoute, 0)
			if hasTimestamp || !hasContact || !hasRoute || preparedTag(t, out.Message(), sip.HeaderTo) != d.Info().Key.LocalTag {
				t.Fatal("200 template has incorrect Timestamp, Contact, Record-Route or To")
			}
			result, pending, err := tx.SendInviteResponseWithReplay(t.Context(), out, func(replay *InviteReplay, at time.Time, timers TransactionTimers) {
				order <- captureEvent{replay: replay, at: at, timers: timers, info: tx.Info()}
			})
			if err != nil || result.Err != nil || pending != (network == "TCP") || out.Message() != nil {
				t.Fatalf("submit response: %+v, pending %t, %v, owned %t", result, pending, err, out.Message() != nil)
			}
			captured := endpointAwait(t, order)
			if captured.replay == nil || captured.info.State != TransactionAccepted {
				t.Fatalf("first notification lacks owned replay or Accepted state: %+v", captured)
			}
			defer captured.replay.Release()
			published := endpointAwait(t, order)
			if published.info.State != TransactionAccepted || !published.l.Equal(captured.at.Add(64*captured.timers.T1)) {
				t.Fatalf("Accepted timer L has a different anchor: %+v, captured %+v", published, captured)
			}
			first := peer.read()
			if err := captured.replay.Repeat(t.Context()); err != nil {
				t.Fatal(err)
			}
			if repeat := peer.read(); !bytes.Equal(repeat, first) || !bytes.Contains(first, added.Value()) || hooks.Load() != 1 {
				t.Fatalf("replay changed response bytes or invoked hooks again: first %q repeat %q hooks %d", first, repeat, hooks.Load())
			}
		})
	}
}

func TestSuccessACKReplayPinsUDPRegistration(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	defer e.Close()
	peer := newInviteClientTestPeer(t, e, false)
	var hooks atomic.Int32
	added := preparationHeader(t, "X-Method-Marker", []byte("ack-transmit-hook"))
	registerEndpointDispatchTest(t, e, Module{
		Name: "invite-ack-replay-marker",
		TransmitRequest: func(out *SendContext) error {
			if out.Message().Method().Kind() == sip.MethodAck {
				hooks.Add(1)
				return out.Message().AppendHeader(added)
			}
			return nil
		},
	})
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	(dialogIdentityReply{status: 200, tag: "ack-replay-peer", contact: "sip:service@contact.example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	out, err := d.PrepareSuccessACK(invite.tx)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseUnsentDialogUsageDraft(out)
	result, pending, replay, err := d.SendSuccessACKWithReplay(t.Context(), out, peer.transport, peer.address, nil)
	if err != nil || result.Err != nil || pending || replay == nil || out.Message() != nil {
		t.Fatalf("submit replayable ACK: %+v, pending %t, replay %p, %v, owned %t", result, pending, replay, err, out.Message() != nil)
	}
	defer replay.Release()
	first := peer.read()
	repeated := make(chan error, 1)
	if err := replay.After(0, func() {
		if err := replay.After(0, func() { repeated <- replay.Repeat(t.Context()) }); err != nil {
			repeated <- err
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := endpointAwait(t, repeated); err != nil {
		t.Fatal(err)
	}
	if repeat := peer.read(); !bytes.Equal(repeat, first) || !bytes.Contains(first, added.Value()) || hooks.Load() != 1 {
		t.Fatalf("replay changed ACK bytes or invoked hooks again: first %q repeat %q hooks %d", first, repeat, hooks.Load())
	}
	if err := peer.transport.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	if err := peer.transport.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := replay.Repeat(t.Context()); !errors.Is(err, ErrTransportUnavailable) {
		t.Fatalf("replay into a different UDP registration = %v", err)
	}
	if err := replay.After(time.Hour, func() { t.Error("canceled replay timer ran") }); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	before := e.transactionReplayBytes
	e.mu.Unlock()
	replay.Release()
	if replay.timer.Active() {
		t.Fatal("release left a replay timer pending")
	}
	e.mu.Lock()
	after := e.transactionReplayBytes
	e.mu.Unlock()
	if got := before - after; got != len(first) {
		t.Fatalf("replay release returned %d bytes; want %d", got, len(first))
	}
}
