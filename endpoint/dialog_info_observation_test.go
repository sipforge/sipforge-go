package endpoint

import (
	"errors"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogObserveRequestOnlyAdvancingSequence(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	dialog := establishDialogForTrafficTest(t, e, peer)
	key := dialog.Info().Key

	type observation struct {
		source      string
		dialog      DialogKey
		cseq        uint32
		remoteCSeq  uint32
		hasNativeTx bool
	}
	events := make(chan observation, 8)
	snapshot := func(source string, d *Dialog, in *ReceiveContext) observation {
		message := in.Message().(*sip.Message)
		sequence := preparedCSeq(t, message)
		info := d.Info()
		return observation{source, info.Key, sequence, info.RemoteCSeq, in.Transaction() != nil}
	}
	usage, err := dialog.AddUsage(DialogUsageOptions{
		Method: sip.MethodOptions, // Request observation is independent of this filter.
		ObserveRequest: func(d *Dialog, in *ReceiveContext) {
			events <- snapshot("observer", d, in)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(usage.Release)
	registerEndpointDispatchTest(t, e, Module{
		Name: "test-request-observer-endpoint-dispatch", Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			associated := in.Dialog()
			defer associated.Release()
			events <- snapshot("endpoint", associated, in)
			return true
		},
	})

	want := func(source string, cseq uint32) {
		t.Helper()
		expected := observation{source: source, dialog: key, cseq: cseq, remoteCSeq: cseq}
		if got := endpointAwait(t, events); got != expected {
			t.Fatalf("dispatch observation = %+v, want %+v", got, expected)
		}
	}
	peer.write(dialogUsageWireRequest(peer, key, "INFO", "observer-info-first", 53))
	want("observer", 53)
	want("endpoint", 53)

	peer.write(dialogUsageWireRequest(peer, key, "INFO", "observer-info-equal", 53))
	want("endpoint", 53)

	peer.write(dialogUsageWireRequest(peer, key, "INFO", "observer-info-older", 51))
	response := parseInviteACKFixture(t, peer.read())
	seq, method, _ := preparedHeader(t, response, sip.HeaderCSeq).CSeq()
	if response.StatusCode() != 500 || seq != 51 || string(method.Token()) != "INFO" {
		t.Fatalf("out-of-order request response = %d, CSeq %d %s; want 500, CSeq 51 INFO", response.StatusCode(), seq, method.Token())
	}

	peer.write(dialogUsageWireRequest(peer, key, "INFO", "observer-info-advances", 54))
	want("observer", 54)
	want("endpoint", 54)
}

func TestDialogOrdinaryWrittenConfirmsPendingStreamOnce(t *testing.T) {
	for _, tc := range []struct {
		name      string
		peerFirst bool
	}{
		{name: "local write first"},
		{name: "matching peer response first", peerFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{EnableTransactions: true})
				t.Cleanup(func() { _ = e.Close() })
				transport, writer, peer := newDialogWriteObservationStream(t, e)
				dispatch := func(wire []byte) {
					t.Helper()
					in := transactionIndexReceived(t, e, wire)
					in.transport, in.meta.peer = transport, peer
					if handled, err := e.DispatchReceive(in, ReceiveDispatchOptions{}); !handled || err != nil {
						t.Fatalf("dispatch response: handled = %t, error = %v", handled, err)
					}
				}
				dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
					LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
				})
				inviteDraft, err := dialog.PrepareInvite()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { releaseUnsentDialogUsageDraft(inviteDraft) })
				inviteEvents := make(chan transactionIndexEvent, 8)
				inviteTx, err := dialog.NewInviteTransaction(inviteDraft, transactionIndexOwner(inviteEvents))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(inviteTx.Release)
				result, pending, err := inviteTx.SendInvite(t.Context(), inviteDraft, transport, peer, InviteClientOptions{})
				requireLoopPending(t, result, pending, err)
				inviteWire := parseInviteACKFixture(t, endpointAwait(t, writer.calls))
				writer.release <- struct{}{}
				synctest.Wait()
				(dialogIdentityReply{status: 200, tag: "stream-proof", contact: "sip:service@contact.example.test;transport=tcp"}).send(
					t, inviteClientTestPeer{write: dispatch}, dialogIdentityInvite{message: inviteWire},
				)
				requireTransactionIndexEvent(t, endpointAwait(t, inviteEvents), inviteTx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
				requireTransactionIndexEvent(t, endpointAwait(t, inviteEvents), inviteTx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)

				veto := errors.New("stop INFO before encoding completes")
				var vetoNext atomic.Bool
				vetoNext.Store(true)
				_, err = e.RegisterModule(Module{Name: "test-info-written-veto",
					EncodedRequest: func(*SendContext) error {
						if vetoNext.Swap(false) {
							return veto
						}
						return nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				method := preparationMethod(t, []byte("INFO"))
				draft, err := dialog.PrepareRequest(method, DialogRequestOptions{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { releaseUnsentDialogUsageDraft(draft) })
				written := make(chan struct{}, 4)
				options := DialogSendOptions{Transport: transport, Peer: peer, OnWritten: func() { written <- struct{}{} }}
				if tx, err := dialog.SendRequest(t.Context(), draft, options, nil); tx != nil || !errors.Is(err, veto) {
					tx.Release()
					t.Fatalf("vetoed request transaction = %v, %v; want veto", tx, err)
				}
				requireNoDialogWriteObservation(t, written)
				events := make(chan transactionIndexEvent, 8)
				tx, err := dialog.SendRequest(t.Context(), draft, options, transactionIndexOwner(events))
				if err != nil || tx == nil {
					t.Fatalf("submit INFO = %v, %v", tx, err)
				}
				defer tx.Release()
				request := parseInviteACKFixture(t, endpointAwait(t, writer.calls))
				requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
				requireNoDialogWriteObservation(t, written)
				via := preparedHeader(t, request, sip.HeaderVia).Value()
				from := preparedHeader(t, request, sip.HeaderFrom).Value()
				to := preparedHeader(t, request, sip.HeaderTo).Value()
				seq := preparedCSeq(t, request)
				reply := dialogUsageReply(via, from, to, dialog.Info().Key.CallID, seq, "INFO")
				foreign := dialogUsageReply(via, from, to, "wrong-dialog", seq, "INFO")
				dispatch(foreign)
				if rejected := endpointAwait(t, events); !errors.Is(rejected.event.Err, ErrInvalidDialog) || rejected.event.State != TransactionCalling {
					t.Fatalf("foreign final while write pending = %+v", rejected)
				}
				requireNoDialogWriteObservation(t, written)

				if tc.peerFirst {
					dispatch(reply)
					endpointAwait(t, written)
					writer.release <- struct{}{}
				} else {
					writer.release <- struct{}{}
					endpointAwait(t, written)
					dispatch(reply)
				}
				requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
				requireNoDialogWriteObservation(t, written)
			})
		})
	}
}

func requireNoDialogWriteObservation(t *testing.T, events <-chan struct{}) {
	t.Helper()
	synctest.Wait()
	select {
	case <-events:
		t.Fatal("unexpected write confirmation")
	default:
	}
}

func newDialogWriteObservationStream(t *testing.T, e *Endpoint) (*Transport, *gatedSecureWriter, netip.AddrPort) {
	t.Helper()
	peer := netip.MustParseAddrPort("127.0.0.1:5090")
	local := netip.MustParseAddrPort("127.0.0.1:5091")
	writer := &gatedSecureWriter{
		calls: make(chan []byte, 4), release: make(chan struct{}, 1), closed: make(chan struct{}),
	}
	state := &transportState{
		endpoint: e, info: TransportTCP.Info(), local: local,
		published: PublishedAddress{Host: local.Addr().String(), Port: local.Port()},
		stream: &streamState{
			StreamLifecycle: connectedTestStream(peer, StreamOutbound),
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
	return transport, writer, peer
}
