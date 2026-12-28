package invite_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
)

func TestSessionTimerStopCancelsHeldRefreshLocationAndReleasesOffer(t *testing.T) {
	for _, useUpdate := range []bool{false, true} {
		t.Run(fmt.Sprintf("update=%t", useUpdate), func(t *testing.T) {
			f := openSessionTimerPeer(t, sipforge.TransactionTimers{T1: 150 * time.Millisecond},
				ninetySecondTimer(invite.SessionTimerSupported), sipforge.TransactionClient, "", false)
			var hold atomic.Bool
			type pendingLocation struct {
				ctx      context.Context
				target   sipforge.RouteTarget
				complete func([]sipforge.LocationCandidate, error)
			}
			started := make(chan pendingLocation, 2)
			address := sessionPeerAddress(f.peer)
			candidate := sipforge.LocationCandidate{Address: address, Transport: sipforge.TransportUDP}
			if err := f.endpoint.SetLocationProvider(func(ctx context.Context, target sipforge.RouteTarget, complete func([]sipforge.LocationCandidate, error)) {
				if !hold.Load() {
					complete([]sipforge.LocationCandidate{candidate}, nil)
					return
				}
				started <- pendingLocation{ctx, target, complete}
			}); err != nil {
				t.Fatal(err)
			}
			fields := "Session-Expires: 90;refresher=uac\r\n"
			if useUpdate {
				fields += timerAllowUpdate
			}
			f.confirmClient(t, fields)
			hold.Store(true)
			f.clock.advanceNext(t)
			lookup := sessionEvent(t, started)
			if lookup.target.Host != address.Addr().String() || lookup.target.Port != address.Port() {
				t.Fatalf("scheduled refresh lookup = %+v, want peer Contact %v", lookup.target, address)
			}
			prepare := func() (*sipforge.SendContext, error) {
				if useUpdate {
					return f.session.PrepareUpdate(nil)
				}
				return f.session.PrepareReinvite(pionDescription(t, []byte(fullDescription)))
			}
			draft, err := prepare()
			if !errors.Is(err, sipforge.ErrDialogState) || draft != nil {
				draft.Release()
				t.Fatalf("ordinary request during held timer lookup = %v, %v", draft, err)
			}
			if err := f.session.StopSessionTimers(); err != nil {
				t.Fatal(err)
			}
			draft, err = prepare()
			if err != nil || draft == nil {
				draft.Release()
				t.Fatalf("ordinary request immediately after timer stop = %v, %v", draft, err)
			}
			requireSessionTimerFields(t, draft.Message(), "", "", "")
			draft.Release()

			select {
			case <-lookup.ctx.Done():
				if err := context.Cause(lookup.ctx); !errors.Is(err, context.Canceled) {
					t.Fatalf("stopped provider cancellation = %v, want context cancellation", err)
				}
			case <-time.After(sessionTestWait):
				t.Fatal("stopping timers did not cancel the held location provider")
			}
			// A provider may finish after cancellation. That result cannot
			// reach the wire or occupy the released exact operation again.
			lookup.complete([]sipforge.LocationCandidate{candidate}, nil)
			f.clock.advanceTo(t, f.clock.getNow().Add(4*time.Minute))
			sessionUDPQuiet(t, f.peer, 35*time.Millisecond)
			f.clock.assertIdle(t)
			sessionNoEvent(t, started)
			sessionNoEvent(t, f.states)
			if info := f.session.Info(); info.State != invite.Confirmed || !info.Participating {
				t.Fatalf("stopped scheduled lookup changed confirmed session: %+v", info)
			}
		})
	}
}
