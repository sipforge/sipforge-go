package performance_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/sip"
)

func workloadDescription(payload int, answer bool) (*sdp.SessionDescription, error) {
	origin, port, direction := "caller", 40000, "sendrecv"
	if answer {
		origin, port, direction = "callee", 40002, "sendrecv"
	}
	wire := fmt.Sprintf("v=0\r\no=%s 1 1 IN IP4 127.0.0.1\r\ns=Performance\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio %d RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=%s\r\n", origin, port, direction)
	for payload > 0 {
		n := min(128, payload)
		wire += "a=x-performance:" + strings.Repeat("a", n) + "\r\n"
		payload -= n
	}
	d := new(sdp.SessionDescription)
	if err := d.Unmarshal([]byte(wire)); err != nil {
		return nil, err
	}
	return d, nil
}

func (w *workloadEndpoint) callStateHandler(confirmed, ended chan<- invite.StateEvent) func(*invite.Session, invite.StateEvent) {
	var live, disconnected atomic.Bool
	return func(_ *invite.Session, event invite.StateEvent) {
		switch event.State {
		case invite.Confirmed:
			if !live.Swap(true) {
				w.counters.establishedCalls.Add(1)
				w.counters.dialogs.Add(1)
				if confirmed != nil {
					confirmed <- event
				}
			}
		case invite.Disconnected:
			if disconnected.Swap(true) {
				w.counters.duplicateCompletions.Add(1)
				return
			}
			if live.Swap(false) {
				w.counters.endedCalls.Add(1)
				w.counters.dialogs.Add(-1)
			}
			if ended != nil {
				select {
				case ended <- event:
				default:
					w.counters.duplicateCompletions.Add(1)
				}
			}
		}
		w.counters.error(event.Cause.Err)
	}
}

func (w *workloadEndpoint) respondCall(ctx context.Context, in *sipforge.ReceiveContext, p runPlan) bool {
	if in.Message().Method().Kind() != sip.MethodInvite {
		return false
	}
	session, err := w.shared.service.NewServer(in, invite.ServerOptions{Dialog: sipforge.ServerDialogOptions{ContactText: []byte("<" + workloadURI(w.local, p.Transport) + ">")}, SessionOptions: invite.SessionOptions{OnState: w.callStateHandler(nil, nil)}})
	if err != nil {
		w.counters.error(err)
		return true
	}
	defer session.Release()
	answer, err := workloadDescription(p.Payload, true)
	if err != nil {
		w.counters.error(err)
		return true
	}
	out, err := session.PrepareResponse(200, "", answer)
	if err != nil {
		w.counters.error(err)
		return true
	}
	result, pending, err := session.SendResponse(ctx, out)
	if err != nil {
		out.Release()
		w.counters.error(err)
	} else if !pending {
		w.counters.error(result.Err)
	}
	return true
}

func (w *workloadEndpoint) runCall(ctx context.Context, _ int, p runPlan) outcome {
	dialog, err := w.ep.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:   []byte("<" + workloadURI(w.local, p.Transport) + ">"),
		RemoteText:  []byte("<" + w.uri + ">"),
		ContactText: []byte("<" + workloadURI(w.local, p.Transport) + ">"),
	})
	if err != nil {
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	defer dialog.Release()
	confirmed, ended := make(chan invite.StateEvent, 1), make(chan invite.StateEvent, 1)
	session, err := w.shared.service.NewClient(dialog, invite.SessionOptions{OnState: w.callStateHandler(confirmed, ended)})
	if err != nil {
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	defer session.Release()
	offer, err := workloadDescription(p.Payload, false)
	if err != nil {
		w.counters.error(err)
		return outcomeFailed
	}
	out, err := session.PrepareInvite(offer)
	if err != nil {
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	result, pending, err := session.SendInvite(ctx, out, w.transport, w.peer, invite.ClientSendOptions{TLSClientPolicy: w.policy})
	if err != nil {
		out.Release()
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	if !pending && result.Err != nil {
		w.counters.error(result.Err)
		return workloadFailure(result.Err, false)
	}
	select {
	case <-confirmed:
	case event := <-ended:
		if event.Cause.Err != nil {
			return workloadFailure(event.Cause.Err, false)
		}
		return outcomeFailed
	case <-ctx.Done():
		return workloadFailure(ctx.Err(), false)
	}
	if p.Hold > 0 {
		timer := time.NewTimer(p.Hold)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ended:
			return outcomeFailed
		case <-ctx.Done():
			return workloadFailure(ctx.Err(), false)
		}
	}
	end, err := session.PrepareEnd(invite.Cause{})
	if err != nil || end == nil {
		w.counters.error(err)
		return outcomeFailed
	}
	defer end.Release()
	if err = end.Send(ctx); err != nil {
		w.counters.error(err)
		return workloadFailure(err, true)
	}
	select {
	case event := <-ended:
		info := session.Info()
		if info.EndStatus == 200 && event.Cause.Err == nil {
			return outcomeSuccess
		}
		if event.Cause.Err != nil {
			return workloadFailure(event.Cause.Err, false)
		}
		return outcomeFailed
	case <-ctx.Done():
		return workloadFailure(ctx.Err(), false)
	}
}
