package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func requireInviteCancelRequest(t *testing.T, cancel, invite *sip.Message) {
	t.Helper()
	if cancel == nil || !cancel.IsRequest() || cancel.Method().Kind() != sip.MethodCancel {
		t.Fatalf("derived message = %v; want CANCEL request", cancel)
	}
	sequence, method, ok := preparedHeader(t, cancel, sip.HeaderCSeq).CSeq()
	if want := preparedCSeq(t, invite); !ok || sequence != want || method.Kind() != sip.MethodCancel {
		t.Fatalf("CANCEL CSeq = %d %q; want %d CANCEL", sequence, method.Token(), want)
	}
	wantTarget, err := invite.RequestTargetText()
	if err != nil {
		t.Fatal(err)
	}
	if target, err := cancel.RequestTargetText(); err != nil || !bytes.Equal(target, wantTarget) {
		t.Errorf("CANCEL target = %q, %v; want %q", target, err, wantTarget)
	}
	via := inviteACKValues(invite, "Via")
	if got := inviteACKValues(cancel, "Via"); len(via) != 2 || !slices.Equal(got, via[:1]) {
		t.Errorf("CANCEL Via = %q; want the single top value of %q", got, via)
	}
	for _, name := range []string{"From", "To", "Call-ID", "Route"} {
		if got, want := inviteACKValues(cancel, name), inviteACKValues(invite, name); !slices.Equal(got, want) {
			t.Errorf("CANCEL %s = %q; want %q", name, got, want)
		}
	}
	if tag := preparedTag(t, cancel, sip.HeaderTo); tag != "" {
		t.Errorf("CANCEL To tag = %q; want the original tagless To", tag)
	}
	for _, name := range []string{"Contact", "Require", "Proxy-Require", "Authorization", "Proxy-Authorization"} {
		if fields := inviteACKValues(cancel, name); len(fields) != 0 {
			t.Errorf("CANCEL contains inherited %s values %q", name, fields)
		}
	}
	if limit := inviteACKValues(cancel, "Max-Forwards"); !slices.Equal(limit, []string{"70"}) {
		t.Errorf("CANCEL Max-Forwards = %q; want 70", limit)
	}
	if body := cancel.Body(); body != nil && len(body.Bytes()) != 0 {
		t.Errorf("CANCEL body = %q; want empty", body.Bytes())
	}
}

func TestInviteCancelClientPreservesWireIdentityAndSeparatesFinalResponses(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	const callID = "cancel-client@fixture.example.test"
	out := preparationSend(t, e, RequestSpec{
		Method:     preparationMethod(t, []byte("INVITE")),
		TargetText: []byte("sip:destination.example.test"),
		FromText:   []byte("Caller <sip:caller@example.test>;tag=cancel-client"),
		ToText:     []byte("Service <sip:destination.example.test>"),
		CallIDText: []byte(callID), ContactText: []byte("<sip:caller@edge.example.test>"),
		CSeq: 37, HasCSeq: true, TextBody: []byte{'x', 0, 'y'},
	})
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	for _, row := range []sip.Header{
		preparationHeader(t, "Via", []byte("SIP/2.0/UDP older.example.test:5090;branch=z9hG4bK-older")),
		preparationHeader(t, "Route", []byte("<sip:strict.cancel.example.test>")),
		preparationHeader(t, "Route", []byte("<sip:edge.cancel.example.test;lr>")),
		preparationHeader(t, "Require", []byte("100rel")),
		preparationHeader(t, "Proxy-Require", []byte("fixture-route")),
		preparationHeader(t, "Authorization", []byte("Bearer fictional.cancel.token")),
	} {
		if err := out.Message().AppendHeader(row); err != nil {
			t.Fatal(err)
		}
	}
	index, _, _ := out.Message().FindHeaderByType(sip.HeaderMaxForwards, 0)
	if err := out.Message().ReplaceHeader(index, preparationHeader(t, "Max-Forwards", []byte("41"))); err != nil {
		t.Fatal(err)
	}
	inviteEvents := make(chan transactionIndexEvent, 16)
	invite, err := e.NewInviteClientTransaction(out, transactionIndexOwner(inviteEvents))
	if err != nil || invite == nil {
		t.Fatalf("register INVITE client = %v, %v", invite, err)
	}
	t.Cleanup(invite.Release)
	key := invite.Info().Key
	result, pending, err := invite.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{})
	if err != nil || result.Err != nil || pending || out.Message() != nil {
		t.Fatalf("send INVITE = %+v, pending %t, %v, caller owns %t", result, pending, err, out.Message() != nil)
	}
	sent := parseInviteACKFixture(t, peer.read())
	if target, err := sent.RequestTargetText(); err != nil || string(target) != "sip:strict.cancel.example.test" {
		t.Fatalf("sent INVITE target = %q, %v; want the strict route", target, err)
	}
	requireTransactionIndexEvent(t, endpointAwait(t, inviteEvents), key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	early, err := invite.PrepareCancel()
	if err != nil || early == nil {
		t.Fatalf("prepare CANCEL in Calling = %v, %v", early, err)
	}
	t.Cleanup(func() {
		if early.Message() != nil {
			early.Release()
		}
	})
	if tx, err := invite.StartCancel(t.Context(), early, TransactionClientOptions{}, nil); err == nil || tx != nil || early.Message() == nil {
		if tx != nil {
			tx.Release()
		}
		t.Fatalf("submit before provisional = %v, %v; caller owns %t", tx, err, early.Message() != nil)
	}
	peer.requireQuiet()
	inviteClientTestReply(t, peer, sent, 180, "provisional-cancel-tag")
	requireTransactionIndexEvent(t, endpointAwait(t, inviteEvents), key, TransactionReceive, TransactionCalling, TransactionProceeding, 180)

	independent, err := invite.PrepareCancel()
	if err != nil || independent == nil || independent.Message() == early.Message() {
		t.Fatalf("prepare independent CANCEL after tagged provisional = %v, %v", independent, err)
	}
	t.Cleanup(independent.Release)
	requireInviteCancelRequest(t, independent.Message(), sent)
	if destination, ok := independent.Destination(); !ok || destination != peer.address {
		t.Fatalf("prepared CANCEL destination = %v, %t; want original peer %v", destination, ok, peer.address)
	}
	peer.requireQuiet()
	cancelEvents := make(chan transactionIndexEvent, 16)
	cancel, err := invite.StartCancel(t.Context(), early, TransactionClientOptions{}, transactionIndexOwner(cancelEvents))
	if err != nil || cancel == nil || early.Message() != nil {
		t.Fatalf("submit after provisional = %v, %v; caller owns %t", cancel, err, early.Message() != nil)
	}
	t.Cleanup(cancel.Release)
	cancelInfo := cancel.Info()
	if cancelInfo.Key == key || cancelInfo.Role != TransactionClient || cancelInfo.Method.Kind() != sip.MethodCancel ||
		cancelInfo.Branch != invite.Info().Branch || cancelInfo.CSeq != 37 {
		t.Fatalf("CANCEL registration = %+v; want independent client identity with INVITE branch and CSeq", cancelInfo)
	}
	cancelWire := parseInviteACKFixture(t, peer.read())
	requireInviteCancelRequest(t, cancelWire, sent)
	requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), cancelInfo.Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
	if tx, err := invite.StartCancel(t.Context(), independent, TransactionClientOptions{}, nil); err == nil || tx != nil || independent.Message() == nil {
		if tx != nil {
			tx.Release()
		}
		t.Fatalf("submit second CANCEL = %v, %v; caller owns %t", tx, err, independent.Message() != nil)
	}
	peer.requireQuiet()
	inviteClientTestReply(t, peer, cancelWire, 200, "provisional-cancel-tag")
	requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), cancelInfo.Key, TransactionReceive, TransactionCalling, TransactionCompleted, 200)
	if info := invite.Info(); info.State != TransactionProceeding || info.StatusCode != 180 {
		t.Fatalf("INVITE after CANCEL 200 = %+v; want original provisional", info)
	}
	endpointQuiet(t, inviteEvents)

	inviteClientTestReply(t, peer, sent, 487, "provisional-cancel-tag")
	ack := parseInviteACKFixture(t, peer.read())
	number, ackMethod, _ := preparedHeader(t, ack, sip.HeaderCSeq).CSeq()
	if !ack.IsRequest() || ack.Method().Kind() != sip.MethodAck || ackMethod.Kind() != sip.MethodAck || number != 37 ||
		preparedTag(t, ack, sip.HeaderTo) != "provisional-cancel-tag" {
		t.Fatalf("INVITE final elicited %q; want transaction ACK with final tag and original sequence", encodePrepared(t, ack))
	}
	requireTransactionIndexEvent(t, endpointAwait(t, inviteEvents), key, TransactionReceive, TransactionProceeding, TransactionCompleted, 487)
	if tx, err := invite.StartCancel(t.Context(), independent, TransactionClientOptions{}, nil); err == nil || tx != nil || independent.Message() == nil {
		if tx != nil {
			tx.Release()
		}
		t.Fatalf("submit after INVITE final = %v, %v; caller owns %t", tx, err, independent.Message() != nil)
	}
	peer.requireQuiet()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	requireInviteCancelRequest(t, parseInviteACKFixture(t, encodePrepared(t, independent.Message())), sent)
}

func TestInviteCancelClientRefusesAfterSuccess(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	invite := newInviteClientTestTransaction(t, e, "success-before-cancel")
	sent, _, _ := invite.submit(t, peer)
	inviteClientTestReply(t, peer, sent, 180, "success-before-cancel")
	invite.requireReceived(t, TransactionCalling, TransactionProceeding, 180, "success-before-cancel")
	out, err := invite.tx.PrepareCancel()
	if err != nil || out == nil {
		t.Fatalf("prepare CANCEL while Proceeding = %v, %v", out, err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	inviteClientTestReply(t, peer, sent, 200, "success-before-cancel")
	invite.requireReceived(t, TransactionProceeding, TransactionAccepted, 200, "success-before-cancel")
	cancel, err := invite.tx.StartCancel(t.Context(), out, TransactionClientOptions{}, nil)
	if cancel != nil {
		cancel.Release()
	}
	if err == nil || cancel != nil || out.Message() == nil {
		t.Fatalf("submit first CANCEL after 200 INVITE = %v, %v; caller owns %t", cancel, err, out.Message() != nil)
	}
	peer.requireQuiet()
}

func inviteCancelServerRequest(method, branch, sentBy string, sequence uint32) []byte {
	const target = "sip:service@cancel.example.test"
	wire := fmt.Appendf(nil, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=%s;rport\r\n", method, target, sentBy, branch)
	if method == "INVITE" {
		wire = append(wire, "Via: SIP/2.0/UDP previous.example.test:5092;branch=z9hG4bK-previous\r\n"...)
		wire = append(wire, "Record-Route: <sip:edge.cancel.example.test;lr>\r\n"...)
	}
	return fmt.Appendf(wire, "Max-Forwards: 70\r\nFrom: <sip:caller@example.test>;tag=cancel-source\r\nTo: <%s>\r\n"+
		"Call-ID: cancel-server@fixture.example.test\r\nCSeq: %d %s\r\nContent-Length: 0\r\n\r\n", target, sequence, method)
}

func requireInviteCancelResponse(t *testing.T, wire []byte, code int, method sip.MethodKind, sequence uint32) *sip.Message {
	t.Helper()
	response := parseInviteACKFixture(t, wire)
	number, cseqMethod, ok := preparedHeader(t, response, sip.HeaderCSeq).CSeq()
	if response.StatusCode() != code || !ok || number != sequence || cseqMethod.Kind() != method {
		t.Fatalf("response = %d with CSeq %d %q; want status %d and sequence %d for method kind %v",
			response.StatusCode(), number, cseqMethod.Token(), code, sequence, method)
	}
	return response
}

func TestInviteCancelServerUsesIndependentTransactionsAndReplaysUDP(t *testing.T) {
	const branch, tag = "z9hG4bK-cancel-server", "emitted-cancel-server-tag"
	for _, prior := range []int{100, 183, 200, 486} {
		t.Run(fmt.Sprint(prior), func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			taggedTo := preparationHeader(t, "To", []byte("<sip:service@cancel.example.test>;tag="+tag))
			registerEndpointDispatchTest(t, e, Module{
				Name: "cancel-actual-to-tag-fixture",
				TransmitResponse: func(out *SendContext) error {
					m := out.Message()
					if prior == 100 || m.StatusCode() != prior {
						return nil
					}
					_, cseq, _ := m.FindHeaderByType(sip.HeaderCSeq, 0)
					_, method, _ := cseq.CSeq()
					if method.Kind() != sip.MethodInvite {
						return nil
					}
					index, _, _ := m.FindHeaderByType(sip.HeaderTo, 0)
					return m.ReplaceHeader(index, taggedTo)
				},
			})
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			sentBy := udpEndpointTestAddr(peer).String()
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), inviteCancelServerRequest("INVITE", branch, sentBy, 37))
			in := endpointAwait(t, requests)
			if in == nil {
				t.Fatal("missing received INVITE")
			}
			t.Cleanup(func() {
				if in != nil {
					in.Release()
				}
			})
			inviteEvents := make(chan transactionIndexEvent, 16)
			invite := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, transactionIndexOwner(inviteEvents))
			if err := invite.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			inviteServerTransportEvent(t, invite, inviteEvents, TransactionReceive, TransactionNull, TransactionTrying, 0)
			out := nonInviteServerTestResponse(t, e, in, prior, "")
			if prior == 200 {
				addInviteServerTransportContact(t, out)
			}
			result, pending, err := invite.SendInviteResponse(t.Context(), out)
			if err != nil || result.Err != nil || pending {
				t.Fatalf("send prior INVITE %d = %+v, pending %t, %v", prior, result, pending, err)
			}
			before := requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), prior, sip.MethodInvite, 37)
			wantTag := tag
			if prior == 100 {
				wantTag = ""
			}
			if got := preparedTag(t, before, sip.HeaderTo); got != wantTag {
				t.Fatalf("sent INVITE %d tag = %q; want %q", prior, got, wantTag)
			}
			state := TransactionProceeding
			if prior == 200 {
				state = TransactionAccepted
			} else if prior >= 300 {
				state = TransactionCompleted
			}
			inviteServerTransportEvent(t, invite, inviteEvents, TransactionTransmit, TransactionTrying, state, prior)
			in.Release()
			in = nil

			request := inviteCancelServerRequest("CANCEL", branch, sentBy, 37)
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), request)
			cancel := inviteServerTransportReceive(t, requests)
			inviteKey := invite.Info().Key
			target := e.FindCancelTarget(cancel)
			if target == nil || target.Info().Key != inviteKey {
				t.Fatalf("FindCancelTarget = %v; want registered INVITE", target)
			}
			target.Release()
			cancelKey, err := cancel.TransactionKey(TransactionServer, preparationMethod(t, []byte("CANCEL")))
			if err != nil || cancelKey == inviteKey {
				t.Fatalf("CANCEL key = %+v, %v; want independent key", cancelKey, err)
			}
			requireTransactionIndexMiss(t, e, cancelKey)
			cancelEvents := make(chan transactionIndexEvent, 16)
			result, pending, err = e.RespondToCancel(t.Context(), cancel, StatefulResponseOptions{OnEvent: transactionIndexOwner(cancelEvents)})
			if err != nil || result.Err != nil || pending {
				t.Fatalf("respond to CANCEL = %+v, pending %t, %v", result, pending, err)
			}
			wire := readInviteServerTransportUDP(t, peer, transport)
			response := requireInviteCancelResponse(t, wire, 200, sip.MethodCancel, 37)
			cancelTag := preparedTag(t, response, sip.HeaderTo)
			if cancelTag == "" || (wantTag != "" && cancelTag != wantTag) {
				t.Errorf("200 CANCEL To tag = %q; want a tag consistent with the INVITE tag %q", cancelTag, wantTag)
			}
			if got := inviteACKValues(response, "Via"); len(got) != 1 {
				t.Errorf("CANCEL response Via values = %q; want only its own Via", got)
			}
			requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), cancelKey, TransactionReceive, TransactionNull, TransactionTrying, 0)
			requireTransactionIndexEvent(t, endpointAwait(t, cancelEvents), cancelKey, TransactionTransmit, TransactionTrying, TransactionCompleted, 200)
			cancelTx := e.FindTransaction(cancelKey)
			if cancelTx == nil {
				t.Fatal("CANCEL is absent from the transaction registry after its UDP final")
			}
			defer cancelTx.Release()
			if info := cancelTx.Info(); info.State != TransactionCompleted || info.StatusCode != 200 {
				t.Fatalf("registered CANCEL = %+v; want retained 200", info)
			}
			if prior < 200 {
				terminated := requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 487, sip.MethodInvite, 37)
				if got := preparedTag(t, terminated, sip.HeaderTo); got != cancelTag {
					t.Errorf("487 INVITE To tag = %q; want %q", got, cancelTag)
				}
				for _, name := range []string{"Via", "Record-Route"} {
					if got, want := inviteACKValues(terminated, name), inviteACKValues(before, name); !slices.Equal(got, want) {
						t.Errorf("487 INVITE %s = %q; want original %q", name, got, want)
					}
				}
				inviteServerTransportEvent(t, invite, inviteEvents, TransactionTransmit, TransactionProceeding, TransactionCompleted, 487)
			} else if info := invite.Info(); info.State != state || info.StatusCode != prior {
				t.Fatalf("CANCEL modified an existing INVITE result: %+v", info)
			}

			writeEndpointUDPTest(t, peer, transport.LocalAddr(), request)
			if replay := readInviteServerTransportUDP(t, peer, transport); !bytes.Equal(replay, wire) {
				t.Fatalf("CANCEL repeat got %q; want exact 200 replay %q", replay, wire)
			}
			inviteServerTransportUDPBarrier(t, peer, transport, requests)
			endpointQuiet(t, cancelEvents)
			endpointQuiet(t, inviteEvents)
			requireEndpointUDPQuiet(t, peer)
		})
	}
}

func TestInviteCancelServerRefusesMismatchedTarget(t *testing.T) {
	const branch = "z9hG4bK-cancel-match"
	for _, field := range []string{"branch", "sent-by", "CSeq"} {
		t.Run(field, func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
			transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
			sentBy := udpEndpointTestAddr(peer).String()
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), inviteCancelServerRequest("INVITE", branch, sentBy, 37))
			in := inviteServerTransportReceive(t, requests)
			invite := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, nil)
			if err := invite.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			cancelBranch, cancelSentBy, sequence := branch, sentBy, uint32(37)
			switch field {
			case "branch":
				cancelBranch = "z9hG4bK-unmatched-cancel"
			case "sent-by":
				cancelSentBy = "different.cancel.example.test:5099"
			case "CSeq":
				sequence++
			}
			writeEndpointUDPTest(t, peer, transport.LocalAddr(), inviteCancelServerRequest("CANCEL", cancelBranch, cancelSentBy, sequence))
			cancel := inviteServerTransportReceive(t, requests)
			if target := e.FindCancelTarget(cancel); target != nil {
				target.Release()
				t.Fatal("mismatched CANCEL found the pending INVITE")
			}
			result, pending, err := e.RespondToCancel(t.Context(), cancel, StatefulResponseOptions{})
			if err != nil || result.Err != nil || pending {
				t.Fatalf("respond to unmatched CANCEL = %+v, pending %t, %v", result, pending, err)
			}
			requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 481, sip.MethodCancel, sequence)
			if info := invite.Info(); info.State != TransactionTrying || info.StatusCode != 0 {
				t.Fatalf("unmatched CANCEL changed INVITE to %+v", info)
			}
			requireEndpointUDPQuiet(t, peer)
		})
	}
}

func TestInviteCancelServerRefusesAuthenticationChallenges(t *testing.T) {
	e, requests := newInviteServerTransportFixture(t)
	peer := udpEndpointTestSocket(t, "udp4", udpEndpointTestBind)
	transport := startEndpointUDPTest(t, e, udpEndpointTestBind, UDPOptions{})
	request := inviteCancelServerRequest("CANCEL", "z9hG4bK-cancel-no-challenge", udpEndpointTestAddr(peer).String(), 37)
	writeEndpointUDPTest(t, peer, transport.LocalAddr(), request)
	in := inviteServerTransportReceive(t, requests)
	cancel, err := e.NewServerTransaction(in, nil)
	if err != nil || cancel == nil {
		t.Fatalf("register CANCEL server transaction = %v, %v", cancel, err)
	}
	t.Cleanup(cancel.Release)
	if err := cancel.FeedRequest(in); err != nil {
		t.Fatal(err)
	}
	final := nonInviteServerTestResponse(t, e, in, 481, "")
	t.Cleanup(func() {
		if final.Message() != nil {
			final.Release()
		}
	})
	for _, tc := range []struct {
		code int
		name string
	}{
		{401, "WWW-Authenticate"},
		{407, "Proxy-Authenticate"},
	} {
		out, err := e.NewResponse(in, tc.code, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if out.Message() != nil {
				out.Release()
			}
		})
		field := preparationHeader(t, tc.name, []byte(`Digest realm="cancel.example.test", nonce="public-fixture", algorithm=SHA-256`))
		if err := out.Message().AppendHeader(field); err != nil {
			t.Fatal(err)
		}
		result, pending, err := cancel.SendResponse(t.Context(), out)
		owned := out.Message() != nil
		if err == nil || pending || result != (TransportSendResult{}) || !owned {
			t.Fatalf("send CANCEL challenge %d = %+v, pending %t, %v, caller owns %t; want refusal", tc.code, result, pending, err, owned)
		}
		result, pending, err = e.SendResponse(t.Context(), out, in, ResponseSendOptions{}, nil)
		if !errors.Is(err, ErrInvalidTransaction) || pending || result != (TransportSendResult{}) || out.Message() == nil {
			t.Fatalf("send stateless CANCEL challenge %d = %+v, pending %t, %v, caller owns %t; want refusal", tc.code, result, pending, err, out.Message() != nil)
		}
		result, pending, err = transport.Send(t.Context(), out, udpEndpointTestAddr(peer), nil)
		if !errors.Is(err, ErrInvalidTransaction) || pending || result != (TransportSendResult{}) || out.Message() == nil {
			t.Fatalf("send CANCEL challenge %d on transport = %+v, pending %t, %v, caller owns %t; want refusal", tc.code, result, pending, err, out.Message() != nil)
		}
	}
	requireEndpointUDPQuiet(t, peer)
	result, pending, err := cancel.SendResponse(t.Context(), final)
	if err != nil || result.Err != nil || pending {
		t.Fatalf("send ordinary CANCEL final = %+v, pending %t, %v", result, pending, err)
	}
	requireInviteCancelResponse(t, readInviteServerTransportUDP(t, peer, transport), 481, sip.MethodCancel, 37)
}
