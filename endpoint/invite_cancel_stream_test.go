package endpoint

import (
	"context"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
)

type inviteCancelStreamWriter struct {
	*gatedSecureWriter
	completed chan socket.IOResult
}

func (w *inviteCancelStreamWriter) WriteStream(ctx context.Context, payload []byte) socket.IOResult {
	result := w.gatedSecureWriter.WriteStream(ctx, payload)
	w.completed <- result
	return result
}

func TestInviteCancelClientPreservesAdmittedTCPWriteAfterEarlyResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		profile := inviteClientTestProfile()
		e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: profile})
		t.Cleanup(func() { _ = e.Close() })
		writer := &inviteCancelStreamWriter{
			gatedSecureWriter: &gatedSecureWriter{
				calls: make(chan []byte, 2), release: make(chan struct{}, 1), closed: make(chan struct{}),
			},
			completed: make(chan socket.IOResult, 2),
		}
		local := netip.MustParseAddrPort("127.0.0.1:5092")
		address := netip.MustParseAddrPort("127.0.0.1:5090")
		state := &transportState{
			endpoint: e, info: TransportTCP.Info(), local: local,
			published: PublishedAddress{Host: local.Addr().String(), Port: local.Port()},
			stream: &streamState{
				StreamLifecycle: connectedTestStream(address, StreamOutbound),
				backend:         writer,
				terminalDone:    make(chan struct{}), options: TCPListenerOptions{WriteTimeout: 10 * time.Second},
			},
		}
		e.mu.Lock()
		e.publishTransportLocked(state)

		transport := state.retainTransportLocked()
		state.startStreamWorkerLocked("stream writer", state.runStreamSends)
		e.mu.Unlock()
		t.Cleanup(transport.Release)
		peer := inviteClientTestPeer{
			transport: transport, address: address,
			read: func() []byte { return endpointAwait(t, writer.calls) },
			write: func(wire []byte) {
				in := transactionIndexReceived(t, e, wire)
				in.transport, in.meta.peer = transport, address
				if !e.receiveTransaction(in) {
					t.Fatal("response did not reach transaction processing")
				}
			},
		}
		completeWrite := func(size int) {
			t.Helper()
			writer.release <- struct{}{}
			if result := endpointAwait(t, writer.completed); result.Count != size || result.Err != nil {
				t.Fatalf("TCP write returned %+v; want %d bytes without error", result, size)
			}
			synctest.Wait()
		}
		invite := newInviteClientTestTransaction(t, e, "stream-early-cancel-response")
		original, originalWire, _ := invite.submit(t, peer)
		completeWrite(len(originalWire))

		const tag = "stream-cancel-response"
		inviteClientTestReply(t, peer, original, 180, tag)
		invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, tag)
		generation := func() uint64 {
			e.mu.Lock()
			defer e.mu.Unlock()
			return invite.tx.record.Lane.Generation()
		}
		beforeCancel := generation()
		out := inviteCancelPrepared(t, invite.tx)
		cancelEvents := make(chan transactionIndexEvent, 8)
		cancel, err := invite.tx.StartCancel(t.Context(), out, TransactionClientOptions{}, transactionIndexOwner(cancelEvents))
		if cancel == nil || err != nil || out.Message() != nil {
			t.Fatalf("start TCP CANCEL = %v, %v; caller owns %t", cancel, err, out.Message() != nil)
		}
		t.Cleanup(cancel.Release)
		key := cancel.Info().Key
		requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
		cancelWire := peer.read()
		request := parseInviteACKFixture(t, cancelWire)
		if request.Method().Kind() != sip.MethodCancel || preparedCSeq(t, request) != preparedCSeq(t, original) {
			t.Fatalf("TCP writer received %q; want CANCEL with INVITE sequence", cancelWire)
		}
		if got := generation(); got != beforeCancel {
			t.Fatalf("CANCEL changed the INVITE timer before confirmed transmission: generation %d to %d", beforeCancel, got)
		}

		responseAt := time.Now()
		inviteClientTestReply(t, peer, request, 200, tag)
		requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
		requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), key, TransactionProtocolTimer, TransactionCompleted, TransactionTerminated, 200)
		requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), key, TransactionProtocolTimer, TransactionTerminated, TransactionDestroyed, 200)
		requireTransactionIndexMiss(t, e, key)
		if info := invite.tx.Info(); info.State != TransactionProceeding || info.StatusCode != 180 {
			t.Fatalf("INVITE after early CANCEL 200 = %+v; want original provisional", info)
		}
		deadline := inviteCancelProtocolDeadline(t, invite.tx)
		if want := responseAt.Add(64 * profile.T1); !deadline.Equal(want) {
			t.Fatalf("INVITE cancellation deadline = %v; want %v", deadline, want)
		}
		confirmed := generation()
		if confirmed != beforeCancel+1 {
			t.Fatalf("early response changed INVITE timer generation from %d to %d; want one arm", beforeCancel, confirmed)
		}

		duplicate := inviteCancelPrepared(t, invite.tx)
		unexpected, err := invite.tx.StartCancel(t.Context(), duplicate, TransactionClientOptions{}, nil)
		if unexpected != nil {
			unexpected.Release()
		}
		if unexpected != nil || err == nil || duplicate.Message() == nil {
			t.Fatalf("repeat CANCEL after early 200 = %v, %v; caller owns %t", unexpected, err, duplicate.Message() != nil)
		}
		synctest.Wait()
		endpointQuiet(t, writer.calls)
		endpointQuiet(t, writer.completed)
		// Advance only the synthetic clock so a second arm would have a
		// different deadline after the writer is released.
		<-time.After(time.Second)
		completeWrite(len(cancelWire))
		if got, arms := inviteCancelProtocolDeadline(t, invite.tx), generation(); !got.Equal(deadline) || arms != confirmed {
			t.Fatalf("local settlement changed deadline or generation to %v, %d; want %v, %d", got, arms, deadline, confirmed)
		}
		if stream, ok := transport.StreamInfo(); !ok || stream.State != StreamConnected {
			t.Fatalf("CANCEL write left the TCP stream as %+v, %t", stream, ok)
		}
		invite.requireNoEvent(t)
		endpointQuiet(t, cancelEvents)
	})
}
