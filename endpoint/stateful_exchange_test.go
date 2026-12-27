package endpoint

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatefulUDPOptionsExchangeRecoversLostFinal(t *testing.T) {
	cfg := Config{
		EnableTransactions: true,
		TransactionTimers:  TransactionTimers{T1: 100 * time.Millisecond, T2: 400 * time.Millisecond, TD: 3 * time.Second},
		Limits:             EndpointLimits{TimerWorkers: 2},
	}
	client := newEndpointTest(t, cfg)
	defer client.Close()
	server := newEndpointTest(t, cfg)
	defer server.Close()
	clientAddr := startEndpointUDPTest(t, client, udpEndpointTestBind, UDPOptions{}).LocalAddr()
	serverAddr := startEndpointUDPTest(t, server, udpEndpointTestBind, UDPOptions{}).LocalAddr()
	relay := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	var handled atomic.Int32
	served := make(chan error, 4)
	registerEndpointDispatchTest(t, server, Module{
		Name: "stateful-exchange-responder", Priority: 10,
		ReceiveRequest: func(in *ReceiveContext) bool {
			handled.Add(1)
			result, _, err := server.RespondStateful(context.Background(), in, 200, "Retained response", nil, nil, StatefulResponseOptions{})
			if err == nil {
				err = result.Err
			}
			served <- err
			return true
		},
	})
	type outcome struct {
		event TransactionEventKind
		code  int
		wire  []byte
		err   error
	}
	received := make(chan outcome, 4)
	request := statelessRequestFixture(t, client, "sip:"+udpEndpointTestAddr(relay).String(), []byte{'s', 0, 'f'})
	tx, err := client.SendStatefulRequest(t.Context(), request, StatefulRequestOptions{}, func(_ *Transaction, event TransactionEvent) {
		received <- outcome{event.Kind, event.StatusCode, bytes.Clone(event.Receive.FrameBytes()), event.Err}
	})
	if err != nil || tx != nil || request.Message() != nil {
		t.Fatalf("stateful submission = %v, %v, caller owns request %t", tx, err, request.Message() != nil)
	}
	firstRequest, peer := readEndpointUDPTest(t, relay)
	if peer != clientAddr {
		t.Fatalf("initial OPTIONS came from %v, want %v", peer, clientAddr)
	}
	writeEndpointUDPTest(t, relay, serverAddr, firstRequest)
	var discardedFinal, repeatedRequest []byte
	for range 8 {
		wire, peer := readEndpointUDPTest(t, relay)
		switch {
		case peer == serverAddr:
			discardedFinal = wire
		case peer == clientAddr && bytes.Equal(wire, firstRequest):
			repeatedRequest = wire
		default:
			t.Fatalf("unexpected relay packet from %v: %q", peer, wire)
		}
		if repeatedRequest != nil && discardedFinal != nil {
			break
		}
	}
	if repeatedRequest == nil || !bytes.HasPrefix(discardedFinal, []byte("SIP/2.0 200 Retained response\r\n")) {
		t.Fatalf("first final = %q, repeat observed %t", discardedFinal, repeatedRequest != nil)
	}
	if err := endpointAwait(t, served); err != nil {
		t.Fatal(err)
	}
	writeEndpointUDPTest(t, relay, serverAddr, repeatedRequest)
	var replayedFinal []byte
	for range 8 {
		wire, peer := readEndpointUDPTest(t, relay)
		if peer == serverAddr {
			replayedFinal = wire
			break
		}
		if peer != clientAddr || !bytes.Equal(wire, firstRequest) {
			t.Fatalf("unexpected packet from %v during replay: %q", peer, wire)
		}
	}
	if !bytes.Equal(replayedFinal, discardedFinal) {
		t.Fatalf("cached final = %q, want %q", replayedFinal, discardedFinal)
	}
	writeEndpointUDPTest(t, relay, clientAddr, replayedFinal)
	final := endpointAwait(t, received)
	if final.event != TransactionReceive || final.code != 200 || final.err != nil || !bytes.Equal(final.wire, replayedFinal) {
		t.Fatalf("stateful completion = %+v", final)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if got := handled.Load(); got != 1 {
		t.Fatalf("server application handled %d requests, want one", got)
	}
	endpointQuiet(t, received)
	endpointQuiet(t, served)
}
