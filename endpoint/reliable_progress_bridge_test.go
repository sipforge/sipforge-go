package endpoint

import (
	"bufio"
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/sip"
)

func TestExtensionCapabilityAtomicAndIdempotent(t *testing.T) {
	prack := preparationMethod(t, []byte("PRACK"))
	t.Run("idempotent", func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{CapabilityItems: 2}})
		t.Cleanup(func() { _ = e.Close() })
		if err := e.AddCapabilities(sip.HeaderSupported, []byte("timer")); err != nil {
			t.Fatal(err)
		}
		if err := e.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS")); err != nil {
			t.Fatal(err)
		}
		option := []byte("100rel")
		if err := e.AddExtensionCapability(option, prack); err != nil {
			t.Fatal(err)
		}
		clear(option)
		if err := e.AddExtensionCapability([]byte("100REL"), prack); err != nil {
			t.Fatal(err)
		}
		supported, _ := e.Capability(sip.HeaderSupported)
		allow, _ := e.Capability(sip.HeaderAllow)
		if string(supported.Value()) != "timer, 100rel" || string(allow.Value()) != "OPTIONS, PRACK" {
			t.Fatalf("extension lists = Supported %q, Allow %q", supported.Value(), allow.Value())
		}
	})
	t.Run("capacity-rollback", func(t *testing.T) {
		e := newEndpointTest(t, Config{Limits: EndpointLimits{CapabilityItems: 1}})
		t.Cleanup(func() { _ = e.Close() })
		if err := e.AddCapabilities(sip.HeaderAllow, []byte("OPTIONS")); err != nil {
			t.Fatal(err)
		}
		if err := e.AddExtensionCapability([]byte("100rel"), prack); !errors.Is(err, ErrEndpointCapacity) {
			t.Fatalf("extension with full Allow = %v", err)
		}
		if _, present := e.Capability(sip.HeaderSupported); present || !e.HasCapability(sip.HeaderAllow, []byte("OPTIONS")) {
			t.Fatal("failed extension changed a capability list")
		}
	})
}

func TestDialogUsageMethodTokenAndOwnedPRACKResponse(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:caller@example.test>"), RemoteText: []byte("<sip:service@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	(dialogIdentityReply{status: 183, tag: "prack-peer", contact: "sip:early@example.test"}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionProceeding, 183)
	prackToken := []byte("PRACK")
	prack, err := sip.BorrowMethod(prackToken)
	if err != nil {
		t.Fatal(err)
	}
	type ownedResponse struct {
		tx  *Transaction
		out *SendContext
		err error
	}
	responses := make(chan ownedResponse, 1)
	trying := make(chan TransactionInfo, 1)
	unhandled := make(chan bool, 1)
	registerEndpointDispatchTest(t, e, Module{
		Name: "ordinary-extension-pass-through",
		ReceiveRequest: func(in *ReceiveContext) bool {
			unhandled <- string(in.Message().Method().Token()) == "prack" && in.Transaction() == nil
			return true
		},
	})
	usage, err := d.AddUsage(DialogUsageOptions{
		MethodToken: prack,
		Receive: func(_ *Dialog, in *ReceiveContext) bool {
			out, err := e.NewResponse(in, 200, "")
			responses <- ownedResponse{in.Transaction().Retain(), out, err}
			return true
		},
		OnTransaction: func(_ *Dialog, tx *Transaction, event TransactionEvent) {
			if event.Kind == TransactionReceive && event.Previous == TransactionNull {
				trying <- tx.Info()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer usage.Release()
	clear(prackToken)
	key := d.Info().Key
	peer.write(dialogUsageWireRequest(peer, key, "prack", "prack-lower", 57))
	if !endpointAwait(t, unhandled) {
		t.Fatal("exact PRACK usage intercepted lowercase extension request")
	}
	request := dialogUsageWireRequest(peer, key, "PRACK", "prack-upper", 58)
	peer.write(request)
	owned := endpointAwait(t, responses)
	if owned.err != nil || owned.out == nil || owned.tx == nil {
		t.Fatalf("owned PRACK response = %+v", owned)
	}
	defer owned.tx.Release()
	defer releaseUnsentDialogUsageDraft(owned.out)
	if got := endpointAwait(t, trying); got.Method.Kind() != sip.MethodExtension || string(got.Method.Token()) != "PRACK" || got.State != TransactionTrying {
		t.Fatalf("PRACK transaction = %+v", got)
	}
	result, _, err := owned.tx.SendResponse(t.Context(), owned.out)
	if err != nil || result.Err != nil || owned.out.Message() != nil {
		t.Fatalf("send retained PRACK response = %+v, %v, owned %t", result, err, owned.out.Message() != nil)
	}
	first := peer.read()
	if message := parseInviteACKFixture(t, first); message.StatusCode() != 200 {
		t.Fatalf("PRACK response = %q", first)
	}
	peer.write(request)
	if got := peer.read(); !bytes.Equal(got, first) {
		t.Fatalf("ordinary duplicate PRACK changed response: %q, want %q", got, first)
	}
	endpointQuiet(t, responses)
}

func TestInviteProvisionalReplayCaptureAndRelease(t *testing.T) {
	for _, network := range []string{"UDP", "TCP"} {
		t.Run(network, func(t *testing.T) {
			e, requests := newInviteServerTransportFixture(t)
			peer := newProgressReplayTestPeer(t, e, network)
			marker := preparationHeader(t, "X-Progress-Wire", []byte("transmit-hook"))
			registerEndpointDispatchTest(t, e, Module{
				Name: "progress-wire-marker",
				TransmitResponse: func(out *SendContext) error {
					return out.Message().AppendHeader(marker)
				},
			})
			request := peer.request("INVITE", "z9hG4bK-progress-replay", "", "progress-replay", "", 27)
			peer.write(request)
			in := inviteServerTransportReceive(t, requests)
			type notification struct {
				replay  *InviteReplay
				at      time.Time
				profile TransactionTimers
			}
			notes := make(chan notification, 4)
			tx := inviteServerTransportRegister(t, e, in, InviteServerOptions{EarlyResponseGuaranteed: true}, func(_ *Transaction, event TransactionEvent) {
				if event.Kind == TransactionTransmit && event.StatusCode == 183 {
					notes <- notification{}
				}
			})
			if err := tx.FeedRequest(in); err != nil {
				t.Fatal(err)
			}
			trying := nonInviteServerTestResponse(t, e, in, 100, "")
			capture := func(replay *InviteReplay, at time.Time, timers TransactionTimers) {
				notes <- notification{replay, at, timers}
			}
			if _, _, err := tx.SendInviteProvisionalWithReplay(t.Context(), trying, capture); !errors.Is(err, ErrInvalidTransaction) || trying.Message() == nil {
				t.Fatalf("100 replay admission = %v, owned %t", err, trying.Message() != nil)
			}
			out := nonInviteServerTestResponse(t, e, in, 183, "Reliable Progress")
			for _, row := range []sip.Header{
				preparationHeader(t, "Require", []byte("100rel")), preparationHeader(t, "RSeq", []byte("203")),
			} {
				if err := out.Message().AppendHeader(row); err != nil {
					t.Fatal(err)
				}
			}
			result, pending, err := tx.SendInviteProvisionalWithReplay(t.Context(), out, capture)
			if err != nil || result.Err != nil || pending != (network == "TCP") || out.Message() != nil {
				t.Fatalf("183 send = %+v, pending %t, %v, owned %t", result, pending, err, out.Message() != nil)
			}
			got := endpointAwait(t, notes)
			if got.replay == nil || got.at.IsZero() || got.profile.T1 != e.TransactionTimers().T1 {
				t.Fatalf("first notification does not provide provisional replay and admission: %+v", got)
			}
			defer got.replay.Release()
			if second := endpointAwait(t, notes); second.replay != nil {
				t.Fatal("duplicate provisional capture notification")
			}
			first := peer.read()
			if !bytes.Contains(first, marker.Value()) {
				t.Fatalf("initial provisional omitted transmit hook result: %q", first)
			}
			if err := got.replay.Repeat(t.Context()); err != nil {
				t.Fatal(err)
			}
			if repeat := peer.read(); !bytes.Equal(repeat, first) {
				t.Fatalf("session replay changed provisional: %q, want %q", repeat, first)
			}
			peer.write(request)
			if repeat := peer.read(); !bytes.Equal(repeat, first) {
				t.Fatalf("transaction duplicate changed provisional: %q, want %q", repeat, first)
			}
			got.replay.Release()
			peer.write(request)
			peer.quiet()
			if tx.Info().State != TransactionProceeding {
				t.Fatal("replay release settled the INVITE transaction")
			}
			if network == "TCP" {
				// Capture runs before the first stream write can settle on the
				// event lane. A final triggered by PRACK must be allowed to wait.
				second := nonInviteServerTestResponse(t, e, in, 180, "Second Progress")
				final := nonInviteServerTestResponse(t, e, in, 486, "Declined")
				queued := make(chan inviteServerTransportSubmission, 1)
				result, pending, err = tx.SendInviteProvisionalWithReplay(t.Context(), second, func(replay *InviteReplay, _ time.Time, _ TransactionTimers) {
					replay.Release()
					result, pending, err := tx.SendInviteResponse(t.Context(), final)
					queued <- inviteServerTransportSubmission{result, pending, final.Message() != nil, err}
				})
				if err != nil || result.Err != nil || !pending {
					t.Fatalf("second progress = %+v, pending %t, %v", result, pending, err)
				}
				if submitted := endpointAwait(t, queued); submitted.err != nil || !submitted.pending || submitted.owned {
					t.Fatalf("final during active captured provisional = %+v", submitted)
				}
				for _, code := range []int{180, 486} {
					if actual := parseInviteACKFixture(t, peer.read()).StatusCode(); actual != code {
						t.Fatalf("queued stream response = %d, want %d", actual, code)
					}
				}
			}
		})
	}
}

func newProgressReplayTestPeer(t *testing.T, e *Endpoint, network string) inviteServerTestPeer {
	t.Helper()
	if network == "UDP" {
		return newInviteServerTestPeer(t, e, false)
	}
	listener := startEndpointTCPTest(t, e, tcpEndpointTestBind, TCPListenerOptions{})
	conn := tcpEndpointRawDial(t, "tcp4", listener.LocalAddr())
	reader := bufio.NewReader(conn)
	return inviteServerTestPeer{
		protocol: "TCP", sentBy: conn.LocalAddr().String(),
		read: func() []byte {
			if err := conn.SetReadDeadline(time.Now().Add(endpointTestWait)); err != nil {
				t.Fatal(err)
			}
			return readBufferedSIPTestMessage(t, reader)
		},
		write: func(wire []byte) { tcpEndpointRawWrite(t, conn, wire) },
		quiet: func() {
			if reader.Buffered() != 0 {
				t.Fatalf("unexpected buffered SIP data: %d bytes", reader.Buffered())
			}
			requireNonInviteClientTCPQuiet(t, conn, 25*time.Millisecond)
		},
	}
}
