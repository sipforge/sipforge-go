package endpoint

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestInviteServerResponseWriteConfirmationPendingStream(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport TransportType
		cancel    bool
		retire    bool
	}{
		{name: "TCP", transport: TransportTCP},
		{name: "TCP canceled", transport: TransportTCP, cancel: true},
		{name: "TCP retired", transport: TransportTCP, retire: true},
		{name: "TLS queued", transport: TransportTLS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{EnableTransactions: true})
				t.Cleanup(func() { _ = e.Close() })
				peer := netip.MustParseAddrPort("127.0.0.1:5090")
				writer := &gatedSecureWriter{
					calls: make(chan []byte, 4), release: make(chan struct{}, 1), closed: make(chan struct{}),
				}
				state := &transportState{
					endpoint: e, info: tc.transport.Info(),
					stream: &streamState{
						StreamLifecycle: connectedTestStream(peer, StreamInbound),
						backend:         writer,
						terminalDone:    make(chan struct{}), options: TCPListenerOptions{WriteTimeout: 10 * time.Second},
					},
				}
				// TLS normally writes inline on an idle flow. Keep its send
				// lane busy through admission to exercise the queued path.
				laneHeld := tc.transport == TransportTLS
				if laneHeld && !state.stream.sends.Admit(&streamSend{}, true) {
					t.Fatal("could not reserve writer lane")
				}
				e.mu.Lock()
				e.publishTransportLocked(state)

				transport := state.retainTransportLocked()
				state.startStreamWorkerLocked("stream writer", state.runStreamSends)
				e.mu.Unlock()
				t.Cleanup(transport.Release)
				releaseLane := func() {
					if laneHeld {
						laneHeld = false
						e.mu.Lock()
						state.stream.sends.FinishWrite()
						e.changed.Broadcast()
						e.mu.Unlock()
					}
				}
				t.Cleanup(releaseLane)

				const callID, branch = "invite-response-write", "z9hG4bK-invite-response-write"
				request := func(method, tag string) *ReceiveContext {
					wire := inviteServerTransportRequest("TCP", method, branch, peer.String(), callID, tag)
					if tc.transport == TransportTLS {
						wire = bytes.Replace(wire, []byte("SIP/2.0/TCP"), []byte("SIP/2.0/TLS"), 1)
					}
					in := transactionIndexReceived(t, e, wire)
					in.transport, in.meta.peer = transport, peer
					return in
				}
				in := request("INVITE", "")
				events := make(chan transactionIndexEvent, 16)
				tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(events))
				if err := tx.FeedRequest(in); err != nil {
					t.Fatal(err)
				}
				inviteServerTransportEvent(t, tx, events, TransactionReceive, TransactionNull, TransactionTrying, 0)
				final := nonInviteServerTestResponse(t, e, in, 200, "")
				addInviteServerTransportContact(t, final)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				captures, writes := make(chan time.Time, 2), make(chan time.Time, 2)
				result, pending, err := tx.SendInviteResponseWithReplayAndWriteConfirmation(ctx, final,
					func(replay *InviteReplay, admitted time.Time, _ TransactionTimers) {
						defer replay.Release()
						captures <- admitted
					},
					func(written time.Time) { writes <- written },
				)
				requireLoopPending(t, result, pending, err)
				admitted := endpointAwait(t, captures)
				early := inviteServerTransportEvent(t, tx, events, TransactionTransmit, TransactionTrying, TransactionAccepted, 200)
				if admitted.IsZero() || !early.event.TransmittedAt.IsZero() {
					t.Fatalf("admission time %v, early transmit timestamp %v", admitted, early.event.TransmittedAt)
				}
				releaseLane()
				wire := endpointAwait(t, writer.calls)
				response := inviteServerTransportWire(t, wire, 200, sip.DefaultReasonPhrase(200), callID, nil)
				synctest.Wait()
				select {
				case wrote := <-writes:
					t.Fatalf("confirmed pending write prematurely at %v", wrote)
				default:
				}
				switch {
				case tc.retire:
					if err := tx.Terminate(0); err != nil {
						t.Fatalf("retire transaction with pending write: %v", err)
					}
				case tc.cancel:
					cancel()
					failed := inviteServerTransportEvent(t, tx, events, TransactionTransportFailure, TransactionAccepted, TransactionAccepted, 200)
					if !errors.Is(failed.event.Err, context.Canceled) || !failed.event.TransmittedAt.IsZero() {
						t.Fatalf("canceled write reported %+v", failed.event)
					}
				default:
					ack := request("ACK", preparedTag(t, response, sip.HeaderTo))
					if err := tx.FeedRequest(ack); err != nil {
						t.Fatalf("ACK rejected while write was pending: %v", err)
					}
					seen := endpointAwait(t, events)
					if seen.event.Kind != TransactionReceive || seen.event.State != TransactionAccepted ||
						seen.info.StatusCode != 200 || seen.event.Err != nil {
						t.Fatalf("ACK event before local write completion = %+v", seen)
					}
					time.Sleep(2 * time.Second) // Advance synctest's clock while the writer remains gated.
					want := time.Now()
					writer.release <- struct{}{}
					if got := endpointAwait(t, writes); !got.Equal(want) || !got.After(admitted) {
						t.Fatalf("write confirmation = %v, want %v after admission at %v", got, want, admitted)
					}
				}
				synctest.Wait()
				select {
				case wrote := <-writes:
					t.Fatalf("unexpected additional write confirmation at %v", wrote)
				default:
				}
			})
		})
	}
}

func TestInviteServerResponseWriteConfirmationInlineUDP(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := newInviteServerTestPeer(t, e, false)
	peer.write(peer.request("INVITE", "z9hG4bK-udp-written-side", "", "invite-udp-written-side", "", 27))
	in := inviteServerTransportReceive(t, requests)

	type notice struct {
		source string
		at     time.Time
	}
	notices := make(chan notice, 4)
	tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(_ *Transaction, event TransactionEvent) {
		if event.Kind == TransactionTransmit && event.StatusCode == 200 {
			notices <- notice{"transmit", event.TransmittedAt}
		}
	})
	if err := tx.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	out := nonInviteServerTestResponse(t, e, in, 200, "")
	addInviteServerTransportContact(t, out)
	result, pending, err := tx.SendInviteResponseWithReplayAndWriteConfirmation(t.Context(), out,
		func(replay *InviteReplay, admitted time.Time, _ TransactionTimers) {
			defer replay.Release()
			notices <- notice{"capture", admitted}
		},
		func(written time.Time) { notices <- notice{"written", written} },
	)
	if err != nil || result.Err != nil || pending {
		t.Fatalf("submit inline UDP INVITE response: %+v, %t, %v", result, pending, err)
	}
	requireInviteCancelResponse(t, peer.read(), 200, sip.MethodInvite, 27)
	capture := endpointAwait(t, notices)
	event := endpointAwait(t, notices)
	written := endpointAwait(t, notices)
	if capture.source != "capture" || event.source != "transmit" || written.source != "written" ||
		capture.at.IsZero() || !written.at.Equal(event.at) {
		t.Fatalf("inline UDP notifications are %+v, %+v, %+v", capture, event, written)
	}
}
