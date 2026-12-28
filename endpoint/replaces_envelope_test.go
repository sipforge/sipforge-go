package endpoint

import (
	"errors"
	"testing"

	"github.com/sipforge/sipforge-go/sip"
)

func TestReplacesIndependentInviteWithholdsInvalidEnvelopeAfterTransmitEdit(t *testing.T) {
	for _, field := range []struct {
		name string
		kind sip.HeaderType
	}{
		{"contact", sip.HeaderContact},
		{"max-forwards", sip.HeaderMaxForwards},
		{"call-id", sip.HeaderCallID},
	} {
		t.Run(field.name, func(t *testing.T) {
			e := newEndpointTest(t, Config{EnableTransactions: true})
			t.Cleanup(func() { _ = e.Close() })
			if err := e.EnableReplaces(); err != nil {
				t.Fatal(err)
			}
			peer := newInviteClientTestPeer(t, e, false)
			registerEndpointDispatchTest(t, e, Module{
				Name: "remove-mandatory-replacement-field",
				TransmitRequest: func(out *SendContext) error {
					_, removed, err := out.Message().RemoveHeaderByType(field.kind, 0)
					if err != nil {
						return err
					}
					if !removed {
						return errors.New("mandatory replacement field absent before hook")
					}
					return nil
				},
			})
			out, err := e.NewRequest(RequestSpec{
				Method:      preparationMethod(t, []byte("INVITE")),
				TargetText:  attendedReplacesFixtureURI(peer.address.String(), "INVITE"),
				FromText:    []byte("<sip:sender@example.test>"),
				ToText:      []byte("<sip:receiver@example.test>"),
				ContactText: []byte("<sip:sender@local-device.example.test>"),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer releaseUnsentDialogUsageDraft(out)
			result, pending, err := e.SendRequest(t.Context(), out, StatelessOptions{Transport: peer.transport}, nil)
			if err != nil || pending || !errors.Is(result.Err, ErrInvalidReplacementRequest) || result.Count != 0 {
				t.Fatalf("invalid replacement envelope = %+v, pending %t, %v", result, pending, err)
			}
			peer.requireQuiet()
		})
	}
}
