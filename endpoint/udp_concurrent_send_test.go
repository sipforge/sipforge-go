package endpoint

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestEndpointConcurrentStructuredAndRawUDPSends(t *testing.T) {
	const workers = 24
	const rounds = 4
	e := newEndpointTest(t, Config{Limits: EndpointLimits{
		SocketOperations:    workers + 2,
		SocketBytes:         1 << 20,
		TransportOperations: workers + 2,
		TransportBytes:      1 << 20,
		StatelessOperations: workers + 2,
	}})
	t.Cleanup(func() { _ = e.Close() })
	tr := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	defer tr.Release()
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	peerAddr := udpEndpointTestAddr(peer)
	requestURI := "sip:" + peerAddr.String() + ";transport=udp"

	type submission struct {
		marker string
		out    *SendContext
		raw    []byte
	}
	type outcome struct {
		marker      string
		result      TransportSendResult
		pending     bool
		err         error
		transferred bool
	}
	for round := range rounds {
		requests := make([]submission, workers)
		for i := range requests {
			marker := fmt.Sprintf("udp-%d-%d@example.test", round, i)
			requests[i].marker = marker
			if i%2 == 0 {
				spec := preparationRequest(t)
				spec.TargetText = []byte(requestURI)
				spec.FromText = []byte("<sip:sender@example.test>;tag=concurrent")
				spec.ToText = []byte("<sip:receiver@example.test>")
				spec.CallIDText = []byte(marker)
				spec.CSeq, spec.HasCSeq = 37, true
				spec.TextBody = []byte(marker)
				requests[i].out = preparationSend(t, e, spec)
			} else {
				requests[i].raw = []byte("OPTIONS " + requestURI + " SIP/2.0\r\n" +
					fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1;branch=z9hG4bK-%d-%d\r\n", round, i) +
					"From: <sip:sender@example.test>;tag=concurrent\r\nTo: <sip:receiver@example.test>\r\n" +
					"Call-ID: " + marker + "\r\nCSeq: 37 OPTIONS\r\nMax-Forwards: 70\r\nContent-Type: text/plain\r\n" +
					fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(marker), marker))
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), endpointTestWait)
		start := make(chan struct{})
		results := make(chan outcome, workers)
		var ready sync.WaitGroup
		ready.Add(workers)
		for _, req := range requests {
			go func() {
				ready.Done()
				<-start
				got := outcome{marker: req.marker}
				if req.out != nil {
					got.result, got.pending, got.err = e.SendRequest(ctx, req.out, StatelessOptions{Transport: tr}, nil)
					got.transferred = req.out.Message() == nil
					if !got.transferred {
						req.out.Release()
					}
				} else {
					got.result, got.pending, got.err = e.SendRaw(ctx, req.raw, peerAddr, RawSendOptions{Transport: tr}, nil)
					got.transferred = true
				}
				results <- got
			}()
		}
		ready.Wait()
		close(start)

		counts := make(map[string]int, workers)
		for range workers {
			got := endpointAwait(t, results)
			if got.err != nil || got.pending || got.result.Err != nil || got.result.Count <= 0 || !got.transferred {
				t.Errorf("send %q = %+v, pending %t, admission error %v, ownership transferred %t", got.marker, got.result, got.pending, got.err, got.transferred)
			} else {
				counts[got.marker] = got.result.Count
			}
		}
		cancel()
		// Check admission failures first, so a failed submission never leaves
		// the receiver waiting for a datagram that could not have been sent.
		if len(counts) != workers {
			t.Fatalf("round %d admitted %d/%d sends with available budgets", round, len(counts), workers)
		}
		byMarker := make(map[string]submission, workers)
		for _, req := range requests {
			byMarker[req.marker] = req
		}
		if err := peer.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
			t.Fatal(err)
		}
		var packet [2048]byte
		for range workers {
			n, from, err := peer.ReadFromUDPAddrPort(packet[:])
			if err != nil {
				t.Fatalf("round %d receive with %d datagrams outstanding: %v", round, len(byMarker), err)
			}
			wire := packet[:n]
			headers, body, found := bytes.Cut(wire, []byte("\r\n\r\n"))
			marker := string(body)
			req, expected := byMarker[marker]
			if !found || !expected || from != tr.LocalAddr() || counts[marker] != n {
				t.Fatalf("unexpected datagram from %v, count %d (send returned %d for %q): %q", from, n, counts[marker], marker, wire)
			}
			if req.raw != nil {
				if !bytes.Equal(wire, req.raw) {
					t.Fatalf("raw datagram = %q; want %q", wire, req.raw)
				}
			} else if !bytes.HasPrefix(headers, []byte("OPTIONS "+requestURI+" SIP/2.0\r\n")) ||
				!bytes.Contains(headers, []byte("\r\nCall-ID: "+marker+"\r\n")) ||
				!bytes.HasSuffix(headers, []byte(fmt.Sprintf("\r\nContent-Length: %d", len(marker)))) {
				t.Fatalf("structured datagram with body %q has incorrect headers: %q", marker, headers)
			}
			delete(byMarker, marker)
		}
		if len(byMarker) != 0 {
			t.Fatalf("missing datagrams: %v", byMarker)
		}
	}
	requireEndpointUDPQuiet(t, peer)
}
