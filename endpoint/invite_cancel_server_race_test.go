package endpoint

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func replaceInviteCancelTestTo(out *SendContext, field sip.Header) error {
	message := out.Message()
	index, _, ok := message.FindHeaderByType(sip.HeaderTo, 0)
	if !ok {
		return errors.New("test response has no To field")
	}
	return message.ReplaceHeader(index, field)
}

func TestInviteCancelServerReservesEmittedTagBeforeWrite(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	longTo := preparationHeader(t, "To", []byte("<sip:server@example.test>;tag="+strings.Repeat("a", 1024)))
	_, err := e.RegisterModule(Module{Name: "cancel-tag-budget", TransmitResponse: func(out *SendContext) error {
		if out.Message().StatusCode() == 183 {
			return replaceInviteCancelTestTo(out, longTo)
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	peer := newInviteServerTestPeer(t, e, false)
	const branch, id = "z9hG4bK-cancel-tag-budget", "cancel-tag-budget@example.test"
	peer.write(peer.request("INVITE", branch, "", id, "", 27))
	invite := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", id),
		InviteServerOptions{EarlyResponseGuaranteed: true})
	prior, _, _ := invite.send(t, peer, TransactionTrying, TransactionProceeding, 180, "")
	tag := preparedTag(t, prior, sip.HeaderTo)
	e.mu.Lock()
	e.limits.TransactionBytes = e.transactions.Bytes() + 512
	e.mu.Unlock()
	out := nonInviteServerTestResponse(t, e, invite.in, 183, "")
	result, pending, err := invite.tx.SendInviteResponse(t.Context(), out)
	if pending || !errors.Is(err, ErrEndpointCapacity) || result != (TransportSendResult{}) || out.Message() == nil {
		t.Fatalf("unrecordable tag reached admission = %+v, pending %t, %v, caller live %t", result, pending, err, out.Message() != nil)
	}
	peer.quiet()
	peer.write(peer.request("CANCEL", branch, "", id, "", 27))
	in := requireInviteServerCoreRequest(t, requests, "CANCEL", id)
	t.Cleanup(in.Release)
	result, pending, err = e.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
	if err != nil || pending || result.Err != nil {
		t.Fatalf("respond to CANCEL after tag refusal = %+v, pending %t, %v", result, pending, err)
	}
	for _, expected := range []struct {
		method sip.MethodKind
		status int
	}{{sip.MethodCancel, 200}, {sip.MethodInvite, 487}} {
		reply, err := sip.Parse(peer.read())
		if err != nil || reply.StatusCode() != expected.status || preparedTag(t, reply, sip.HeaderTo) != tag {
			t.Fatalf("response after tag refusal = %v, %v; want %d with To tag %q", reply, err, expected.status, tag)
		}
		_, method, _ := preparedHeader(t, reply, sip.HeaderCSeq).CSeq()
		if method.Kind() != expected.method {
			t.Fatalf("response %d method = %v, want %v", expected.status, method.Kind(), expected.method)
		}
	}
}

func TestInviteCancelServerRejectsHookTagChangeOnAutomaticPair(t *testing.T) {
	for _, alterStatus := range []int{200, 487} {
		t.Run(sip.DefaultReasonPhrase(alterStatus), func(t *testing.T) {
			e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
			changedTo := preparationHeader(t, "To", []byte("<sip:server@example.test>;tag=changed-by-hook"))
			_, err := e.RegisterModule(Module{Name: "cancel-inconsistent-tag", TransmitResponse: func(out *SendContext) error {
				if out.Message().StatusCode() == alterStatus {
					return replaceInviteCancelTestTo(out, changedTo)
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			peer := newInviteServerTestPeer(t, e, false)
			const branch, id = "z9hG4bK-cancel-inconsistent-tag", "cancel-pair-tag@example.test"
			peer.write(peer.request("INVITE", branch, "", id, "", 27))
			invite := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", id),
				InviteServerOptions{EarlyResponseGuaranteed: true})
			prior, _, _ := invite.send(t, peer, TransactionTrying, TransactionProceeding, 180, "")
			tag := preparedTag(t, prior, sip.HeaderTo)
			peer.write(peer.request("CANCEL", branch, "", id, "", 27))
			in := requireInviteServerCoreRequest(t, requests, "CANCEL", id)
			t.Cleanup(in.Release)
			result, pending, err := e.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
			if alterStatus == 200 {
				if pending || result != (TransportSendResult{}) || !errors.Is(err, ErrInvalidTransaction) {
					t.Fatalf("invalid CANCEL 200 tag = %+v, pending %t, %v", result, pending, err)
				}
			} else {
				if err != nil || pending || result.Err != nil {
					t.Fatalf("valid CANCEL 200 = %+v, pending %t, %v", result, pending, err)
				}
				reply, err := sip.Parse(peer.read())
				if err != nil || reply.StatusCode() != 200 || preparedTag(t, reply, sip.HeaderTo) != tag {
					t.Fatalf("valid CANCEL 200 = %v, %v; want To tag %q", reply, err, tag)
				}
				failure := endpointAwait(t, invite.events)
				if failure.kind != TransactionTransportFailure || !errors.Is(failure.err, ErrInvalidTransaction) {
					t.Fatalf("invalid INVITE 487 tag was not reported, got %+v", failure)
				}
			}
			peer.quiet()
			invite.send(t, peer, TransactionProceeding, TransactionCompleted, 486, "")
		})
	}
}

func TestInviteCancelServerSharesFirstTagWithConcurrentProvisional(t *testing.T) {
	e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
	const tag = "first-custom-tag"
	customTo := preparationHeader(t, "To", []byte("<sip:server@example.test>;tag="+tag))
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	_, err := e.RegisterModule(Module{
		Name: "cancel-first-tag",
		TransmitResponse: func(out *SendContext) error {
			if out.Message().StatusCode() == 180 {
				return replaceInviteCancelTestTo(out, customTo)
			}
			return nil
		},
		EncodedResponse: func(out *SendContext) error {
			if out.Message().StatusCode() == 180 {
				close(entered)
				<-release
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	peer := newInviteServerTestPeer(t, e, false)
	const branch, id = "z9hG4bK-cancel-first-tag", "cancel-first-tag@example.test"
	peer.write(peer.request("INVITE", branch, "", id, "", 27))
	invite := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", id), InviteServerOptions{})
	read := func(want int) *sip.Message {
		t.Helper()
		wire := peer.read()
		message, err := sip.Parse(wire)
		if err != nil || message.StatusCode() != want {
			t.Fatalf("SIP response = %q, %v; want %d", wire, err, want)
		}
		return message
	}
	if got := preparedTag(t, read(100), sip.HeaderTo); got != "" {
		t.Fatalf("automatic 100 has To tag %q", got)
	}
	invite.requireState(t, endpointAwait(t, invite.events), TransactionTransmit, TransactionTrying, TransactionProceeding, 100)
	out := nonInviteServerTestResponse(t, e, invite.in, 180, "")
	done := make(chan struct{})
	var result TransportSendResult
	var pending bool
	var sendErr error
	go func() {
		defer close(done)
		result, pending, sendErr = invite.tx.SendInviteResponse(t.Context(), out)
	}()
	t.Cleanup(func() {
		unblock()
		<-done
	})
	endpointAwait(t, entered)
	peer.write(peer.request("CANCEL", branch, "", id, "", 27))
	in := requireInviteServerCoreRequest(t, requests, "CANCEL", id)
	t.Cleanup(in.Release)
	cResult, cPending, err := e.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
	if err != nil || cPending || cResult.Err != nil || preparedTag(t, read(200), sip.HeaderTo) != tag {
		t.Fatalf("CANCEL racing first tag = %+v, pending %t, %v; want 200 with staged tag %q", cResult, cPending, err, tag)
	}
	unblock()
	endpointAwait(t, done)
	if sendErr != nil || pending || result.Err != nil || preparedTag(t, read(180), sip.HeaderTo) != tag ||
		preparedTag(t, read(487), sip.HeaderTo) != tag {
		t.Fatalf("INVITE responses lost the agreed To tag %q, 180 result %+v, pending %t, %v", tag, result, pending, sendErr)
	}
	peer.quiet()
}

func TestInviteCancelServerWaitsForPriorFinalAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		preparedFirst, failFinal, failCancel bool
	}{
		{name: "prior-final-emitted"},
		{name: "prior-final-refused", failFinal: true},
		{name: "prepared-first-final", preparedFirst: true},
		{name: "prepared-final-cancel-refused", preparedFirst: true, failCancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, requests := nonInviteServerTestEndpoint(t, inviteClientTestProfile())
			entered := make(chan struct{})
			unblocked := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(unblocked) })
			t.Cleanup(unblock)
			refused := errors.New("test refused prior INVITE final")
			refusedCancel := errors.New("test refused CANCEL 200")
			blockFinal := func(out *SendContext) error {
				if out.Message().StatusCode() == 486 {
					close(entered)
					<-unblocked
					if tc.failFinal {
						return refused
					}
				}
				return nil
			}
			_, err := e.RegisterModule(Module{
				Name: "cancel-prior-final-gate",
				TransmitResponse: func(out *SendContext) error {
					if tc.failCancel && out.Message().StatusCode() == 200 {
						return refusedCancel
					}
					if tc.preparedFirst {
						return blockFinal(out)
					}
					return nil
				},
				EncodedResponse: func(out *SendContext) error {
					if !tc.preparedFirst {
						return blockFinal(out)
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			peer := newInviteServerTestPeer(t, e, false)
			const branch, id = "z9hG4bK-cancel-prior-final", "cancel-prior-final@example.test"
			peer.write(peer.request("INVITE", branch, "", id, "", 27))
			invite := registerInviteServerTestTransaction(t, e, requireInviteServerCoreRequest(t, requests, "INVITE", id),
				InviteServerOptions{EarlyResponseGuaranteed: true})
			out := nonInviteServerTestResponse(t, e, invite.in, 486, "")
			state := TransactionTrying
			tag := "prepared-custom-final"
			if tc.preparedFirst {
				customTo := preparationHeader(t, "To", []byte("<sip:server@example.test>;tag="+tag))
				if err := replaceInviteCancelTestTo(out, customTo); err != nil {
					t.Fatal(err)
				}
			} else {
				provisional, _, _ := invite.send(t, peer, TransactionTrying, TransactionProceeding, 180, "")
				tag, state = preparedTag(t, provisional, sip.HeaderTo), TransactionProceeding
			}
			done := make(chan struct{})
			var sendErr error
			var result TransportSendResult
			var pending bool
			go func() {
				defer close(done)
				result, pending, sendErr = invite.tx.SendInviteResponse(t.Context(), out)
			}()
			t.Cleanup(func() {
				unblock()
				<-done
			})
			endpointAwait(t, entered)
			peer.write(peer.request("CANCEL", branch, "", id, "", 27))
			in := requireInviteServerCoreRequest(t, requests, "CANCEL", id)
			t.Cleanup(in.Release)
			cResult, cPending, err := e.RespondToCancel(t.Context(), in, StatefulResponseOptions{})
			if tc.failCancel {
				if !errors.Is(err, refusedCancel) || cPending || cResult != (TransportSendResult{}) {
					t.Fatalf("refused CANCEL during prior final = %+v, pending %t, %v", cResult, cPending, err)
				}
			} else {
				if err != nil || cPending || cResult.Err != nil {
					t.Fatalf("respond to CANCEL during prior final = %+v, pending %t, %v", cResult, cPending, err)
				}
				wire := peer.read()
				reply, err := sip.Parse(wire)
				if err != nil || reply.StatusCode() != 200 {
					t.Fatalf("first response with prior final blocked = %q, %v", wire, err)
				}
				seq, method, _ := preparedHeader(t, reply, sip.HeaderCSeq).CSeq()
				if seq != 27 || method.Kind() != sip.MethodCancel || preparedTag(t, reply, sip.HeaderTo) != tag {
					t.Fatalf("CANCEL 200 did not preserve the separate method and INVITE tag: %q", wire)
				}
			}
			if invite.tx.Info().State != state {
				t.Fatal("CANCEL response advanced INVITE before the existing attempt settled")
			}
			unblock()
			endpointAwait(t, done)
			want := 486
			if tc.failFinal {
				want = 487
				if !errors.Is(sendErr, refused) || out.Message() == nil {
					t.Fatalf("refused application final = %+v, pending %t, %v, caller live %t", result, pending, sendErr, out.Message() != nil)
				}
			} else if sendErr != nil || result.Err != nil || pending || out.Message() != nil {
				t.Fatalf("admitted application final = %+v, pending %t, %v, caller live %t", result, pending, sendErr, out.Message() != nil)
			}
			wire := peer.read()
			reply, err := sip.Parse(wire)
			if err != nil || reply.StatusCode() != want {
				t.Fatalf("INVITE final = %q, %v; want %d", wire, err, want)
			}
			seq, method, _ := preparedHeader(t, reply, sip.HeaderCSeq).CSeq()
			if seq != 27 || method.Kind() != sip.MethodInvite || preparedTag(t, reply, sip.HeaderTo) != tag {
				t.Fatalf("winning final lost the INVITE identity or To tag: %q", wire)
			}
			got := endpointAwait(t, invite.events)
			invite.requireState(t, got, TransactionTransmit, state, TransactionCompleted, want)
			peer.quiet()
		})
	}
}
