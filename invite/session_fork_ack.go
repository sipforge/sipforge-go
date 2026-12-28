package invite

import (
	"context"
	"net/netip"
	"sync"

	"github.com/pion/sdp/v3"
	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

// The session mutex protects each fork while its attempt is attached. The
// detached attempt cancels repeats and releases replay storage at Timer M.
type clientForkACK struct {
	ctx         context.Context
	cancel      context.CancelFunc
	answer      *sdp.SessionDescription
	initialized bool
	busy        bool
	repeats     uint64
	replay      *sipforge.InviteReplay
}

func (attempt *initialClientAttempt) releaseForkACKs() {
	for _, fork := range attempt.forks {
		if fork.cancel != nil {
			fork.cancel()
		}
		fork.replay.Release()
	}
	attempt.forks = nil
}

func (r *sessionRecord) ackUnwantedFork(attempt *initialClientAttempt, tx *sipforge.Transaction, branch *sipforge.Dialog, in *sipforge.ReceiveContext) {
	message := in.Message()
	if message == nil || message.IsRequest() {
		return
	}
	info := branch.Info()
	status := message.StatusCode()
	key, cseq, method := invitationWireIdentity(message, false)
	txInfo := tx.Info()
	if status < 200 || status >= 300 || info.State != sipforge.DialogConfirmed || info.Key != key || key.RemoteTag == "" ||
		cseq != txInfo.CSeq || method != sip.MethodInvite ||
		txInfo.State != sipforge.TransactionAccepted || in.InviteForkClaimed() {
		return
	}
	r.mu.Lock()
	if sessionKeyFor(key) != r.key || r.client.attempt != attempt || attempt.tx == nil || attempt.tx.Info().Key != txInfo.Key ||
		attempt.selected == key {
		r.mu.Unlock()
		return
	}
	fork := attempt.forks[key]
	if fork == nil {
		if attempt.forks == nil {
			attempt.forks = make(map[sipforge.DialogKey]*clientForkACK)
		}
		fork = &clientForkACK{}
		attempt.forks[key] = fork
		r.dropInfoProgressLocked(key)
	}
	if fork.busy {
		fork.repeats++
		r.mu.Unlock()
		return
	}
	if fork.replay != nil {
		replay, ctx := fork.replay, fork.ctx
		r.mu.Unlock()
		_ = replay.Repeat(ctx)
		return
	}
	if !r.retain() {
		r.mu.Unlock()
		return
	}
	fork.busy = true
	op := &forkACKSend{
		r: r, attempt: attempt, key: key, fork: fork, dialog: branch.Retain(),
		preferred: attempt.transport.Retain(), tls: attempt.tls,
		byeCode: 200,
	}
	reliable := r.reliableClientMediaLocked(txInfo.Key, key) != nil
	answer, parseOffer := fork.answer, !fork.initialized && attempt.offer == nil && !reliable
	if attempt.offer == nil && !reliable {
		op.byeCode = 488
	}
	r.mu.Unlock()
	out, err := op.dialog.PrepareSuccessACK(tx)
	if err != nil {
		op.finish(nil, err)
		return
	}
	if parseOffer {
		// A usable delayed offer receives a complete rejecting answer. If
		// the peer supplied no usable offer, acknowledge and clear the fork.
		offer, err := InspectDescription(message)
		if err == nil && offer != nil {
			answer = rejectingDescription(offer)
		}
	}
	r.mu.Lock()
	active := r.client.attempt == attempt
	if active {
		fork.answer, fork.initialized = answer, true
		op.answer = answer
		if r.client.pendingForkACKs == nil {
			r.client.pendingForkACKs = make(map[sipforge.DialogKey]*forkACKSend)
		}
		r.client.pendingForkACKs[key] = op
	}
	r.mu.Unlock()
	if !active {
		out.Release()
		op.finish(nil, sipforge.ErrDialogState)
		return
	}
	op.start(out)
}

type forkACKSend struct {
	r         *sessionRecord
	attempt   *initialClientAttempt
	key       sipforge.DialogKey
	fork      *clientForkACK
	dialog    *sipforge.Dialog
	preferred *sipforge.Transport
	tls       *sipforge.TLSClientPolicy
	stopSend  context.CancelFunc
	answer    *sdp.SessionDescription
	byeCode   int
	byeFlow   *sipforge.Transport

	mu        sync.Mutex
	returned  bool
	completed bool
	result    sipforge.TransportSendResult
	replay    *sipforge.InviteReplay
}

func (op *forkACKSend) start(out *sipforge.SendContext) {
	if op.answer != nil {
		body, err := NewDescriptionBody(op.answer)
		if err == nil {
			err = out.Message().SetBody(body)
		}
		if err != nil {
			out.Release()
			op.finish(nil, err)
			return
		}
	}
	// This first ACK has its own routing and write lifetime. Endpoint.Close
	// cancels those operations directly, and Timer M only ends replay.
	ctx, stop := context.WithTimeout(context.Background(), op.r.service.endpoint.TransactionTimers().TD)
	op.stopSend = stop
	if err := op.r.locateDialogRequest(ctx, out, op.preferred, op.tls, func(transport *sipforge.Transport, peer netip.AddrPort, err error) {
		if err != nil {
			out.Release()
			op.finish(nil, err)
			return
		}
		op.dispatch(ctx, out, transport, peer)
	}); err != nil {
		out.Release()
		op.finish(nil, err)
	}
}

func (op *forkACKSend) dispatch(ctx context.Context, out *sipforge.SendContext, transport *sipforge.Transport, peer netip.AddrPort) {
	op.r.mu.Lock()
	keepReplay := op.mayReplayLocked()
	op.r.mu.Unlock()
	op.byeFlow = transport.Retain()
	var result sipforge.TransportSendResult
	var pending bool
	var replay *sipforge.InviteReplay
	var err error
	if keepReplay {
		result, pending, replay, err = op.dialog.SendSuccessACKWithReplay(ctx, out, transport, peer, op.complete)
	} else {
		result, pending, err = op.dialog.SendSuccessACK(ctx, out, transport, peer, op.complete)
	}
	if err != nil {
		out.Release()
		op.finish(replay, err)
		return
	}
	if !pending {
		op.finish(replay, result.Err)
		return
	}
	if replay != nil {
		// Expose the retained bytes to Timer M cleanup while the original
		// transport operation continues to own its write independently.
		op.r.mu.Lock()
		keepReplay := op.mayReplayLocked()
		if keepReplay {
			op.fork.replay = replay
		}
		op.r.mu.Unlock()
		if !keepReplay {
			replay.Release()
			replay = nil
		}
	}
	// An accepted stream write can complete before the transport call
	// returns its replay. Only the last side owns settlement.
	op.mu.Lock()
	op.returned, op.replay = true, replay
	completed, delivered := op.completed, op.result
	op.mu.Unlock()
	if completed {
		op.finish(replay, delivered.Err)
	}
}

func (op *forkACKSend) mayReplayLocked() bool {
	return op.r.client.attempt == op.attempt && op.attempt.tx.Info().State == sipforge.TransactionAccepted
}

func (op *forkACKSend) complete(_ *sipforge.SendContext, result sipforge.TransportSendResult) {
	op.mu.Lock()
	op.completed, op.result = true, result
	returned, replay := op.returned, op.replay
	op.mu.Unlock()
	if returned {
		op.finish(replay, result.Err)
	}
}

func (op *forkACKSend) finish(replay *sipforge.InviteReplay, err error) {
	defer op.r.release(false)
	defer op.dialog.Release()
	defer op.preferred.Release()
	defer func() { op.byeFlow.Release() }()
	if op.stopSend != nil {
		op.stopSend()
	}
	r, fork := op.r, op.fork
	r.mu.Lock()
	if r.client.pendingForkACKs[op.key] == op {
		delete(r.client.pendingForkACKs, op.key)
		if len(r.client.pendingForkACKs) == 0 {
			r.client.pendingForkACKs = nil
		}
	}
	var repeats uint64
	var repeatContext context.Context
	if r.client.attempt == op.attempt {
		fork.replay = nil
		if err == nil && replay != nil && op.mayReplayLocked() {
			repeatContext, fork.cancel = context.WithCancel(context.Background())
			fork.ctx, fork.replay, fork.answer = repeatContext, replay, nil
			repeats = fork.repeats
		}
		fork.busy, fork.repeats = false, 0
	}
	r.mu.Unlock()
	if repeatContext == nil {
		replay.Release()
	}
	if err != nil {
		return
	}

	flow := op.byeFlow
	op.byeFlow = nil
	r.sendDialogBYE(op.dialog, flow, op.tls, op.byeCode, false, func(error) {})
	for range repeats {
		r.mu.Lock()
		keepReplay := op.mayReplayLocked()
		r.mu.Unlock()
		if !keepReplay || replay.Repeat(repeatContext) != nil {
			break
		}
	}
}
