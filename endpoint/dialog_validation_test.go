package endpoint

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestDialogRemoteCapabilityUpdateIsAtomicOnError(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, Limits: EndpointLimits{DialogBytes: 512}})
	t.Cleanup(func() { _ = e.Close() })
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:local@example.test>"), RemoteText: []byte("<sip:remote@example.test>"),
	})
	if err := d.SetRemoteCapability(preparationHeader(t, "Allow", []byte("OPTIONS"))); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRemoteCapability(preparationHeader(t, "Supported", []byte("original"))); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	before := e.dialogs.Bytes()
	e.mu.Unlock()
	for _, tc := range []struct {
		name, secondValue string
		want              error
	}{
		{name: "invalid field", secondValue: "invalid value"},
		{name: "dialog quota", secondValue: strings.Repeat("x", 480), want: ErrEndpointCapacity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := preparationSend(t, e, preparationRequest(t))
			t.Cleanup(out.Release)
			message := out.Message()
			for _, row := range []struct{ name, value string }{{"Supported", "timer"}, {"Accept", "application/sdp"}, {"Supported", tc.secondValue}} {
				h, err := sip.NewGenericHeader([]byte(row.name), []byte(row.value))
				if err != nil {
					t.Fatal(err)
				}
				if err := message.AppendHeader(h); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.UpdateRemoteCapabilities(message, true); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("strict atomic update = %v, want refusal matching %v", err, tc.want)
			}
			if d.RemoteCapability(sip.HeaderAllow, []byte("OPTIONS")) != CapabilitySupported ||
				d.RemoteCapability(sip.HeaderSupported, []byte("original")) != CapabilitySupported ||
				d.RemoteCapability(sip.HeaderSupported, []byte("timer")) != CapabilityUnsupported ||
				d.RemoteCapability(sip.HeaderAccept, []byte("application/sdp")) != CapabilityUnknown {
				t.Fatal("a rejected strict update changed stored capabilities")
			}
			e.mu.Lock()
			after := e.dialogs.Bytes()
			e.mu.Unlock()
			if after != before {
				t.Fatalf("rejected update changed dialog charge from %d to %d", before, after)
			}
		})
	}
}

func TestDialogSuccessACKKeepsWireCredentialsAndRejectsOtherSendOwners(t *testing.T) {
	e := newEndpointTest(t, Config{EnableTransactions: true, TransactionTimers: inviteClientTestProfile()})
	t.Cleanup(func() { _ = e.Close() })
	const credential = inviteACKTestOrigin
	header := preparationHeader(t, "Authorization", []byte(credential))
	var removeCredential atomic.Bool
	removeCredential.Store(true)
	registerEndpointDispatchTest(t, e, Module{Name: "dialog-ack-credential-overwrite", TransmitRequest: func(out *SendContext) error {
		switch out.Message().Method().Kind() {
		case sip.MethodInvite:
			return out.Message().AppendHeader(header)
		case sip.MethodAck:
			if !removeCredential.Swap(false) {
				return nil
			}
			_, removed, err := out.Message().RemoveHeaderByType(sip.HeaderAuthorization, 0)
			if err == nil && !removed {
				err = errors.New("test hook could not remove Authorization")
			}
			return err
		}
		return nil
	}})
	peer := newInviteClientTestPeer(t, e, false)
	d := createClientIdentityDialog(t, e, ClientDialogOptions{
		LocalText: []byte("<sip:local@example.test>"), RemoteText: []byte("<sip:remote@example.test>"),
	})
	invite := sendDialogIdentityInvite(t, d, peer)
	const strict = "sip:strict.example.test"
	(dialogIdentityReply{status: 200, tag: "remote-credential", contact: "sip:remote@target.example.test", recordRoute: []string{"<" + strict + ">"}}).send(t, peer, invite)
	requireTransactionIndexEvent(t, endpointAwait(t, invite.events), invite.tx.Info().Key, TransactionReceive, TransactionCalling, TransactionAccepted, 200)
	out, err := d.PrepareSuccessACK(invite.tx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	if got := inviteACKValues(out.Message(), "Authorization"); len(got) != 1 || got[0] != credential {
		t.Fatalf("prepared ACK Authorization = %q, want %q", got, credential)
	}
	for _, attempt := range []struct {
		name string
		send func() error
	}{
		{"transport", func() error {
			_, _, err := peer.transport.Send(t.Context(), out, peer.address, nil)
			return err
		}},
		{"stateless endpoint", func() error {
			_, _, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: peer.transport}, nil)
			return err
		}},
		{"stateful endpoint", func() error {
			tx, err := e.SendStatefulRequest(t.Context(), out, StatefulRequestOptions{}, nil)
			if tx != nil {
				tx.Release()
			}
			return err
		}},
	} {
		if err := attempt.send(); !errors.Is(err, ErrInvalidTransaction) || out.Message() == nil {
			t.Fatalf("%s attempt error = %v, caller owns ACK = %t", attempt.name, err, out.Message() != nil)
		}
	}
	if _, pending, err := d.SendSuccessACK(t.Context(), out, peer.transport, peer.address, nil); !errors.Is(err, ErrInvalidTransaction) || pending || out.Message() == nil {
		t.Fatalf("credential removal error = %v, pending = %t, caller owns ACK = %t", err, pending, out.Message() != nil)
	}
	peer.requireQuiet()
	if err := out.Message().AppendHeader(header); err != nil {
		t.Fatal(err)
	}
	if result, pending, err := d.SendSuccessACK(t.Context(), out, peer.transport, peer.address, nil); err != nil || pending || result.Err != nil || out.Message() != nil {
		t.Fatalf("retry after restoring credentials = %+v, pending %t, %v, caller owns ACK %t", result, pending, err, out.Message() != nil)
	}
	ack := parseInviteACKFixture(t, peer.read())
	requireDialogIdentityURI(t, ack.RequestURI(), strict)
	if got := inviteACKValues(ack, "Authorization"); len(got) != 1 || got[0] != credential {
		t.Fatalf("retried ACK Authorization = %q, want %q", got, credential)
	}
}
