package invite

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestTrickleInfoLatchesPRACKBeforeReliableProgressPublication(t *testing.T) {
	const inviteCSeq, prackCSeq = 51, 52
	const callID = "early-prack-capture@example.test"
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{
		EnableTransactions: true, TransactionTimers: sipforge.TransactionTimers{T1: 500 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := NewService(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.EnableReliableProgress(); err != nil {
		t.Fatal(err)
	}
	if err := service.AdvertiseTrickleICE(); err != nil {
		t.Fatal(err)
	}
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	peerAddress := peer.LocalAddr().(*net.UDPAddr).AddrPort()
	target := "sip:callee@" + transport.LocalAddr().String()
	from := "<sip:caller@example.test>;tag=peer"
	send := func(method string, cseq int, branch, to, fields string, body []byte) {
		t.Helper()
		wire := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s;rport\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n%sContent-Length: %d\r\n\r\n",
			method, target, peerAddress, branch, from, to, callID, cseq, method, fields, len(body))
		wire = append(wire, body...)
		if n, err := peer.WriteToUDPAddrPort(wire, transport.LocalAddr()); err != nil || n != len(wire) {
			t.Fatalf("write %s: %d/%d, %v", method, n, len(wire), err)
		}
	}
	read := func() *sip.Message {
		t.Helper()
		if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, 8192)
		n, _, err := peer.ReadFromUDPAddrPort(buffer)
		if err != nil {
			t.Fatal(err)
		}
		message, err := sip.Parse(buffer[:n])
		if err != nil {
			t.Fatalf("parse %q: %v", buffer[:n], err)
		}
		return message
	}

	type sessionResult struct {
		session *Session
		err     error
	}
	sessions := make(chan sessionResult, 1)
	prackSent := make(chan struct{}, 1)
	_, err = endpoint.RegisterModule(sipforge.Module{
		Name: "trickle-info-prack-before-progress",
		ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
			if in.Message().Method().Kind() != sip.MethodInvite {
				return false
			}
			session, err := service.NewServer(in, ServerOptions{
				SessionOptions: SessionOptions{
					Reliability: ReliabilitySupported, TrickleICE: TrickleICESupported,
					RecvInfo: []string{trickleOption},
					OnTransaction: func(_ *Session, tx *sipforge.Transaction, event sipforge.TransactionEvent) {
						info := tx.Info()
						if info.Role == sipforge.TransactionServer && string(info.Method.Token()) == "PRACK" && info.CSeq == prackCSeq &&
							event.Kind == sipforge.TransactionTransmit && event.StatusCode == 200 && !event.TransmittedAt.IsZero() {
							prackSent <- struct{}{}
						}
					},
				},
				Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<" + target + ">")},
			})
			sessions <- sessionResult{session, err}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := PrepareTrickleICE(trickleMediaTestSDP(t, trickleMediaInitialCandidate), TrickleICEFull)
	if err != nil {
		t.Fatal(err)
	}
	body, err := answer.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	fields := fmt.Sprintf("Contact: <sip:caller@%s>\r\nRequire: 100rel\r\nSupported: trickle-ice\r\nRecv-Info: trickle-ice\r\nContent-Type: application/sdp\r\n", peerAddress)
	send("INVITE", inviteCSeq, "initial", "<sip:callee@example.test>", fields, body)
	result := tricklePRACKTestValue(t, sessions)
	if result.err != nil {
		t.Fatal(result.err)
	}
	session := result.session
	t.Cleanup(func() { session.Release() })
	record, err := session.session()
	if err != nil {
		t.Fatal(err)
	}
	out, err := session.PrepareResponse(183, "Session Progress", answer)
	if err != nil {
		t.Fatal(err)
	}
	attempt := &serverSubmission{code: 183, description: answer}
	record.mu.Lock()
	inv := record.server.reliable
	attempt.trickle, err = parseTrickleWire(out.Message().ReadOnlyView())
	var progress *serverReliableProgress
	if err == nil {
		progress, err = record.stageReliableServerLocked(inv, out, attempt, record.pendingRemoteOffer)
	}
	if err != nil || progress == nil {
		record.mu.Unlock()
		out.Release()
		t.Fatalf("stage reliable response: %v", err)
	}
	record.server.submission = attempt
	tx := record.server.tx.Retain()
	record.mu.Unlock()
	t.Cleanup(tx.Release)

	// The core capture runs after accepting the provisional response and before
	// publishing its transmit event. Hold only that callback so the independent
	// PRACK server transaction exercises the real delivery and matching path.
	captured, unblock := make(chan struct{}), make(chan struct{})
	var release sync.Once
	responseDone, sendReturned := make(chan error, 1), make(chan struct{})
	defer func() {
		release.Do(func() { close(unblock) })
		tricklePRACKTestValue(t, sendReturned)
	}()
	go func() {
		defer close(sendReturned)
		result, _, err := tx.SendInviteProvisionalWithReplay(t.Context(), out, func(replay *sipforge.InviteReplay, admitted time.Time, timers sipforge.TransactionTimers) {
			record.captureReliableServerProgress(inv, progress, replay, admitted, timers)
			close(captured)
			<-unblock
		})
		if err != nil {
			out.Release()
		} else {
			err = result.Err
		}
		responseDone <- err
	}()
	tricklePRACKTestValue(t, captured)
	provisional := read()
	to, rseq := tricklePRACKHeader(provisional, "To"), tricklePRACKHeader(provisional, "RSeq")
	if provisional.StatusCode() != 183 || rseq != strconv.FormatUint(uint64(attempt.rseq), 10) || to == "" {
		t.Fatalf("initial provisional status %d, To %q, RSeq %q", provisional.StatusCode(), to, rseq)
	}
	key := session.Info().Dialog
	if info := session.TrickleInfo(); info.LocalRecvInfo.Present || session.CanTrickle(key) {
		t.Fatalf("unpublished response already enabled trickling: %+v", info)
	}
	fields = fmt.Sprintf("RAck: %s %d INVITE\r\n", rseq, inviteCSeq)
	send("PRACK", prackCSeq, "exact-prack", to, fields, nil)
	prack := read()
	if prack.StatusCode() != 200 || tricklePRACKHeader(prack, "CSeq") != fmt.Sprintf("%d PRACK", prackCSeq) {
		t.Fatalf("exact PRACK status %d, CSeq %q", prack.StatusCode(), tricklePRACKHeader(prack, "CSeq"))
	}
	tricklePRACKTestValue(t, prackSent)
	if info := session.TrickleInfo(); info.LocalRecvInfo.Present {
		t.Fatalf("PRACK unexpectedly published INVITE progress: %+v", info)
	}
	record.mu.Lock()
	branch := record.infoProgress[key]
	latched := branch != nil && branch.reliableReady && inv.pending == nil
	record.mu.Unlock()
	if !latched {
		t.Fatal("exact PRACK was accepted before progress publication without recording branch readiness")
	}

	release.Do(func() { close(unblock) })
	if err := tricklePRACKTestValue(t, responseDone); err != nil {
		t.Fatal(err)
	}
	if info := session.TrickleInfo(); !info.LocalRecvInfo.Present || !session.CanTrickle(key) {
		t.Fatalf("publishing 183 after exact PRACK did not establish Trickle ICE readiness: %+v", info)
	}
	fragment := TrickleFragment{
		Credentials: trickleMediaTestCredentials,
		Media:       []TrickleMediaFragment{{MID: "one", Candidates: []string{trickleMediaSecondCandidate}}},
	}
	if err := session.QueueTrickle(t.Context(), key, fragment); err != nil {
		t.Fatal(err)
	}
	report := read()
	if string(report.Method().Token()) != "INFO" || tricklePRACKHeader(report, "Call-ID") != callID ||
		tricklePRACKHeader(report, "From") != to || tricklePRACKHeader(report, "To") != from ||
		tricklePRACKHeader(report, "Info-Package") != trickleOption || report.Body() == nil {
		t.Fatal("queued report did not use the exact early dialog and managed INFO package")
	}
	wireFragment, err := ParseTrickleFragment(report.Body().Bytes())
	if err != nil || len(wireFragment.Media) == 0 || wireFragment.Media[0].MID != "one" ||
		!slices.Equal(wireFragment.Media[0].Candidates, []string{trickleMediaInitialCandidate, trickleMediaSecondCandidate}) {
		t.Fatalf("early INFO fragment = %+v, %v", wireFragment, err)
	}
}

func tricklePRACKHeader(message *sip.Message, name string) string {
	_, header, _ := message.FindHeaderByName([]byte(name), nil, 0)
	return string(header.Value())
}

func tricklePRACKTestValue[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fixture event")
		var zero T
		return zero
	}
}
