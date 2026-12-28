package endpoint

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestReplacesEligibilitySurvivesDialogInviteRetry(t *testing.T) {
	for _, candidate := range []struct {
		name   string
		status int
		marked bool
	}{
		{"redirected URI-derived request", 302, true},
		{"interval retry URI-derived request", 422, true},
		{"redirected explicit header", 302, false},
		{"interval retry explicit header", 422, false},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			peer := newInviteClientTestPeer(t, e, false)
			const field = "fixture@replacement.example.test;to-tag=near;from-tag=far"
			target := "sip:callee@replacement.example.test"
			if candidate.marked {
				target += "?Replaces=fixture%40replacement.example.test%3Bto-tag%3Dnear%3Bfrom-tag%3Dfar"
			}
			dialog := createClientIdentityDialog(t, e, ClientDialogOptions{
				LocalText:  []byte("<sip:caller@replacement.example.test>"),
				RemoteText: []byte("<sip:callee@replacement.example.test>"),
				TargetText: []byte(target),
			})
			out, err := dialog.PrepareInvite()
			if err != nil {
				t.Fatal(err)
			}
			defer releaseUnsentDialogUsageDraft(out)
			if !candidate.marked {
				if err := out.Message().AppendHeader(preparationHeader(t, "Replaces", []byte(field))); err != nil {
					t.Fatal(err)
				}
			}
			template, err := out.CloneLogicalRequest()
			if err != nil {
				t.Fatal(err)
			}
			events := make(chan transactionIndexEvent, 16)
			tx, err := dialog.NewInviteTransaction(out, transactionIndexOwner(events))
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Release()
			result, pending, err := tx.SendInvite(t.Context(), out, peer.transport, peer.address, InviteClientOptions{})
			if err != nil || pending || result.Err != nil {
				t.Fatalf("initial INVITE = %+v, %t, %v", result, pending, err)
			}
			invite := dialogIdentityInvite{message: parseInviteACKFixture(t, peer.read()), tx: tx}
			requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionTransmit, TransactionNull, TransactionCalling, 0)
			(dialogIdentityReply{status: candidate.status, tag: "previous", contact: "sip:alternate@replacement.example.test"}).send(t, peer, invite)
			if ack := parseInviteACKFixture(t, peer.read()); ack.Method().Kind() != sip.MethodAck {
				t.Fatal("original final response was not acknowledged")
			}
			requireTransactionIndexEvent(t, endpointAwait(t, events), tx.Info().Key, TransactionReceive, TransactionCalling, TransactionCompleted, candidate.status)

			var next *Dialog
			var retry *SendContext
			if candidate.status == 302 {
				uri, parseErr := sip.ParseURI([]byte("sip:alternate@replacement.example.test"), sip.URIParseOptions{})
				if parseErr != nil {
					t.Fatal(parseErr)
				}
				next, retry, err = dialog.PrepareRedirectInvite(template, uri, false)
			} else {
				next, retry, err = dialog.PrepareIntervalRetryInvite(template)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			defer releaseUnsentDialogUsageDraft(retry)
			if values := inviteACKValues(retry.Message(), "Replaces"); len(values) != 1 || values[0] != field {
				t.Fatalf("retry Replaces = %q, want %q", values, field)
			}
			unknown := preparationHeader(t, "Require", []byte("fixture-unsupported"))
			registerEndpointDispatchTest(t, e, Module{
				Name: "replacement-retry-requirement",
				TransmitRequest: func(out *SendContext) error {
					return out.Message().AppendHeader(unknown)
				},
			})
			retryTx, err := next.NewInviteTransaction(retry, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer retryTx.Release()
			result, pending, err = retryTx.SendInvite(t.Context(), retry, peer.transport, peer.address, InviteClientOptions{})
			if candidate.marked {
				if !errors.Is(err, ErrUnsupportedRequestExtension) || pending || result != (TransportSendResult{}) || retry.Message() == nil {
					t.Fatalf("unsupported URI-derived retry = %+v, %t, %v, caller owns %t", result, pending, err, retry.Message() != nil)
				}
				peer.requireQuiet()
				return
			}
			if err != nil || pending || result.Err != nil || retry.Message() != nil {
				t.Fatalf("ordinary retry = %+v, %t, %v, caller owns %t", result, pending, err, retry.Message() != nil)
			}
			sent := parseInviteACKFixture(t, peer.read())
			if values := inviteACKValues(sent, "Require"); len(values) != 1 || values[0] != "fixture-unsupported" {
				t.Fatalf("ordinary retry Require = %q", values)
			}
		})
	}
}
