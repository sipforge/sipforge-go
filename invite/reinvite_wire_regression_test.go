package invite_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func TestReinviteTransmitHookCannotReplaceOffer(t *testing.T) {
	f := establishReinvite(t, sipforge.TransactionTimers{}, sipforge.TransactionClient, invite.SessionOptions{})
	altered, err := invite.NewDescriptionBody(pionDescription(t, []byte(fullDescription)))
	if err != nil {
		t.Fatal(err)
	}
	var replace atomic.Bool
	replace.Store(true)
	_, err = f.endpoint.RegisterModule(sipforge.Module{
		Name: "reinvite-replace-outgoing-offer",
		TransmitRequest: func(out *sipforge.SendContext) error {
			if out.Message().Method().Kind() == sip.MethodInvite && replace.Swap(false) {
				return out.Message().SetBody(altered)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	offer := pionDescription(t, []byte(reinviteChangedOffer))
	out, err := f.session.PrepareReinvite(offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.session.SendReinvite(t.Context(), out, invite.ReinviteOptions{}); err != nil {
		out.Release()
		if !errors.Is(err, invite.ErrInvalidDescription) {
			t.Fatalf("changed offer rejection = %v, want invalid description", err)
		}
	} else if event := sessionEvent(t, f.media); !errors.Is(event.Err, invite.ErrInvalidDescription) {
		t.Fatalf("changed offer outcome = %+v, want invalid description", event)
	}
	sessionUDPQuiet(t, f.peer, 25*time.Millisecond)
	f.checkMedia(t, fullDescription, sessionAnswer)
	replacement := f.outgoing(t, offer, invite.ReinviteOptions{})
	requireReinviteSDP(t, replacement, reinviteChangedOffer)
}
