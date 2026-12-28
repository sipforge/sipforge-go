package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
)

func nativePublicationRequest(t *testing.T, e *Endpoint, target string) *SendContext {
	t.Helper()
	return preparationSend(t, e, RequestSpec{
		Method: preparationMethod(t, []byte("PUBLISH")), TargetText: []byte(target),
		FromText: []byte("<sip:publisher@example.test>"), ToText: []byte("<sip:presentity@example.test>"),
		CSeq: 37, HasCSeq: true,
	})
}

func TestStatefulRequestPublicationViaAndValidation(t *testing.T) {
	f := newStatefulRequestFixture(t, inviteClientTestProfile())
	e := f.endpoint
	other := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	f.installCandidates(t, f.first)
	override := ViaSentByOverride{
		Transport: f.transport, Address: PublishedAddress{Host: "publication-via.example.test", Port: 5095},
	}
	if err := e.CheckViaSentByOverride(override); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []ViaSentByOverride{
		{Address: override.Address},
		{Transport: f.transport, Address: PublishedAddress{Host: "not a host", Port: 5095}},
		{Transport: f.transport, Address: PublishedAddress{Host: override.Address.Host}},
	} {
		if err := e.CheckViaSentByOverride(bad); !errors.Is(err, ErrUnsuitableTransport) {
			t.Fatalf("check invalid override = %v", err)
		}
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "publication-native-wire-marker",
		TransmitRequest: func(out *SendContext) error {
			return out.Message().AppendHeader(preparationHeader(t, "X-Native-Order", []byte("transmit-hook")))
		},
	})
	veto := errors.New("publication encoded guard rejected request")
	for _, tt := range []struct {
		selected *Transport
		override *ViaSentByOverride
		want     PublishedAddress
		veto     bool
	}{
		{selected: f.transport, override: &override, want: override.Address},
		{selected: other, override: &override, want: other.PublishedAddr()},
		{selected: f.transport, want: f.transport.PublishedAddr()},
		{selected: f.transport, override: &override, want: override.Address, veto: true},
	} {
		out := nativePublicationRequest(t, e, statefulTestURI)
		written := make(chan time.Time, 2)
		done := make(chan TransactionEvent, 2)
		checked := make(chan []byte, 1)
		begin := time.Now()
		tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{
			StatelessOptions: StatelessOptions{Transport: tt.selected},
			ViaSentBy:        tt.override, ReturnTransaction: true,
			OnWritten: func(at time.Time) { written <- at },
			ValidateRequest: func(message MessageView) error {
				if values := inviteACKValues(message, "X-Native-Order"); len(values) != 1 || values[0] != "transmit-hook" {
					return fmt.Errorf("mutable transmit hook has not run: %q", values)
				}
				return nil
			},
			ValidateEncodedRequest: func(wire []byte) error {
				checked <- bytes.Clone(wire)
				if tt.veto {
					return veto
				}
				return nil
			},
		}, func(_ *Transaction, event TransactionEvent) { done <- event })
		defer out.Release()
		if tx != nil {
			defer tx.Release()
		}
		if err != nil || tx == nil || out.Message() != nil {
			t.Fatalf("native publication admission = %v, %v", tx, err)
		}
		checkedWire := endpointAwait(t, checked)
		statelessWireVia(t, checkedWire, "UDP", tt.want.Host, tt.want.Port, sip.ViaRPortBare)
		if tt.veto {
			if event := endpointAwait(t, done); event.Kind != TransactionTransportFailure || !errors.Is(event.Err, veto) {
				t.Fatalf("encoded validation failure = %+v", event)
			}
			endpointQuiet(t, written)
			requireEndpointUDPQuiet(t, f.first)
			continue
		}
		wire, from := readEndpointUDPTest(t, f.first)
		if !bytes.Equal(checkedWire, wire) || from != tt.selected.LocalAddr() {
			t.Fatalf("validation examined different wire or socket: from=%v", from)
		}
		if at := endpointAwait(t, written); at.Before(begin) || at.After(time.Now()) {
			t.Fatalf("write confirmation time = %v, admission began %v", at, begin)
		}
		request := parseInviteACKFixture(t, wire)
		reply := subscriptionDialogReply(t, request, 200, "tagged-compositor", "", "")
		writeEndpointUDPTest(t, f.first, tt.selected.LocalAddr(), reply)
		if event := endpointAwait(t, done); event.Kind != TransactionReceive || event.StatusCode != 200 {
			t.Fatalf("native publication final = %+v", event)
		}
		endpointQuiet(t, written)
	}
}

func TestStatefulRequestPublicationViaStaysOnOriginalUDPBinding(t *testing.T) {
	f := newStatefulRequestFixture(t, inviteClientTestProfile())
	e := f.endpoint
	location := locationTestDeferred(t, e, 1)
	out := nativePublicationRequest(t, e, statefulTestURI)
	defer out.Release()
	override := ViaSentByOverride{Transport: f.transport, Address: PublishedAddress{Host: "old-socket.example.test", Port: 5090}}
	tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{
		ViaSentBy: &override, ReturnTransaction: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Release()
	call := endpointAwait(t, location)
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	if err := f.transport.PauseUDP(UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	restored := PublishedAddress{Host: "replacement.example.test", Port: 5098}
	if err := f.transport.RestartUDP(UDPRestartOptions{Socket: replacement, Published: &restored}); err != nil {
		t.Fatal(err)
	}
	call.complete([]LocationCandidate{{Address: udpEndpointTestAddr(f.first), Transport: TransportUDP}}, nil)
	wire, from := readEndpointUDPTest(t, f.first)
	if from != f.transport.LocalAddr() {
		t.Fatalf("request source = %v, want replacement %v", from, f.transport.LocalAddr())
	}
	statelessWireVia(t, wire, "UDP", restored.Host, restored.Port, sip.ViaRPortBare)
}

func TestStatefulRequestPublicationBoundViaSurvivesOnlyRetainedUDP(t *testing.T) {
	f := newStatefulRequestFixture(t, inviteClientTestProfile())
	e := f.endpoint
	other := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	f.installCandidates(t, f.first)
	address := PublishedAddress{Host: "configured-socket.example.test", Port: 5095}
	source := f.transport.Retain()
	if source == nil {
		t.Fatal("could not retain UDP for binding")
	}
	bound, err := e.BindViaSentByOverride(ViaSentByOverride{Transport: source, Address: address})
	source.Release()
	if err != nil {
		t.Fatal(err)
	}
	foreign := newEndpointTest(t, Config{EnableTransactions: true})
	t.Cleanup(func() { _ = foreign.Close() })
	if err := foreign.CheckViaSentByOverride(*bound); !errors.Is(err, ErrUnsuitableTransport) {
		t.Fatalf("cross-endpoint binding check = %v", err)
	}
	send := func(selected *Transport, want PublishedAddress) {
		t.Helper()
		out := nativePublicationRequest(t, e, statefulTestURI)
		defer out.Release()
		done := make(chan TransactionEvent, 1)
		_, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{
			StatelessOptions: StatelessOptions{Transport: selected},
			ViaSentBy:        bound,
		}, func(_ *Transaction, event TransactionEvent) { done <- event })
		if err != nil {
			t.Fatal(err)
		}
		wire, from := readEndpointUDPTest(t, f.first)
		if from != selected.LocalAddr() {
			t.Fatalf("Via fixture source = %v, want %v", from, selected.LocalAddr())
		}
		statelessWireVia(t, wire, "UDP", want.Host, want.Port, sip.ViaRPortBare)
		request := parseInviteACKFixture(t, wire)
		writeEndpointUDPTest(t, f.first, selected.LocalAddr(), subscriptionDialogReply(t, request, 200, "compositor", "", ""))
		if event := endpointAwait(t, done); event.Kind != TransactionReceive || event.StatusCode != 200 {
			t.Fatalf("bound override operation completed with %+v", event)
		}
	}
	send(f.transport, address)
	if err := f.transport.PauseUDP(UDPPauseRetainSocket); err != nil {
		t.Fatal(err)
	}
	send(other, other.PublishedAddr())
	if err := f.transport.RestartUDP(UDPRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	send(f.transport, address)
	if err := f.transport.PauseUDP(UDPPauseCloseSocket); err != nil {
		t.Fatal(err)
	}
	replacement := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	published := PublishedAddress{Host: "new-socket.example.test", Port: 5098}
	if err := f.transport.RestartUDP(UDPRestartOptions{Socket: replacement, Published: &published}); err != nil {
		t.Fatal(err)
	}
	send(f.transport, published)
}

func TestStatefulRequestPublicationOverrideProtectsGeneratedVia(t *testing.T) {
	f := newStatefulRequestFixture(t, inviteClientTestProfile())
	e := f.endpoint
	other := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	f.installCandidates(t, f.first)
	bound, err := e.BindViaSentByOverride(ViaSentByOverride{
		Transport: f.transport, Address: PublishedAddress{Host: "bound.example.test", Port: 5090},
	})
	if err != nil {
		t.Fatal(err)
	}
	registerEndpointDispatchTest(t, e, Module{
		Name: "try-rewriting-stateful-via",
		TransmitRequest: func(out *SendContext) error {
			message := out.Message()
			via, err := transaction.TopVia(message)
			if err != nil {
				return err
			}
			branch, _ := via.Branch()
			return writeRequestViaWithBranch(message, TransportUDP.Info(), PublishedAddress{Host: "changed.example.test", Port: 5091}, false, branch)
		},
	})
	for _, transport := range []*Transport{f.transport, other} {
		out := nativePublicationRequest(t, e, statefulTestURI)
		defer out.Release()
		written := make(chan time.Time, 1)
		done := make(chan TransactionEvent, 1)
		_, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{
			StatelessOptions: StatelessOptions{Transport: transport},
			ViaSentBy:        bound,
			OnWritten:        func(at time.Time) { written <- at },
		}, func(_ *Transaction, event TransactionEvent) { done <- event })
		if err != nil {
			t.Fatal(err)
		}
		if event := endpointAwait(t, done); event.Kind != TransactionTransportFailure || !errors.Is(event.Err, ErrInvalidTransaction) {
			t.Fatalf("changed Via completed with %+v", event)
		}
		endpointQuiet(t, written)
	}
	requireEndpointUDPQuiet(t, f.first)
}

func TestStatefulRequestPublicationNativeWriteOrExactResponseProof(t *testing.T) {
	for _, peerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("peer_first_%t", peerFirst), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEndpointTest(t, Config{EnableTransactions: true})
				t.Cleanup(func() { _ = e.Close() })
				transport, writer, peer := newDialogWriteObservationStream(t, e)
				out := nativePublicationRequest(t, e, "sip:"+peer.String()+";transport=tcp")
				defer out.Release()
				written := make(chan time.Time, 2)
				done := make(chan TransactionEvent, 2)
				tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{
					StatelessOptions:  StatelessOptions{Transport: transport},
					ReturnTransaction: true, OnWritten: func(at time.Time) { written <- at },
				}, func(_ *Transaction, event TransactionEvent) { done <- event })
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Release()
				request := parseInviteACKFixture(t, endpointAwait(t, writer.calls))
				if info := tx.Info(); info.State != TransactionCalling {
					t.Fatalf("pending write = %+v", info)
				}
				at := time.Now().Add(-time.Millisecond)
				dispatch := func(wire []byte) {
					t.Helper()
					in := transactionIndexReceived(t, e, wire)
					in.transport, in.meta.peer, in.meta.receivedAt = transport, peer, at
					if handled, err := e.DispatchReceive(in, ReceiveDispatchOptions{}); !handled || err != nil {
						t.Fatalf("dispatch response: handled %t, %v", handled, err)
					}
				}
				reply := subscriptionDialogReply(t, request, 200, "not-a-dialog", "", "")
				for _, field := range []struct{ old, changed string }{
					{"CSeq: 37 PUBLISH", "CSeq: 38 PUBLISH"},
					{string(preparedHeader(t, request, sip.HeaderCallID).Value()), "unrelated@example.test"},
					{"tag=" + preparedTag(t, request, sip.HeaderFrom), "tag=unrelated"},
				} {
					dispatch(bytes.Replace(reply, []byte(field.old), []byte(field.changed), 1))
					if state := tx.Info().State; state != TransactionCalling {
						t.Fatalf("wrong response field %q changed state to %v", field.changed, state)
					}
				}
				endpointQuiet(t, written)
				endpointQuiet(t, done)
				if peerFirst {
					dispatch(reply)
					if got := endpointAwait(t, written); !got.Equal(at) {
						t.Fatalf("earliest proof = %v, want receive time %v", got, at)
					}
					writer.release <- struct{}{}
				} else {
					writer.release <- struct{}{}
					if got := endpointAwait(t, written); !got.Equal(time.Now()) {
						t.Fatalf("write proof = %v, want native write time %v", got, time.Now())
					}
					dispatch(reply)
				}
				if event := endpointAwait(t, done); event.Kind != TransactionReceive || event.StatusCode != 200 {
					t.Fatalf("publication completion = %+v", event)
				}
				synctest.Wait()
				endpointQuiet(t, written)
			})
		})
	}
}
