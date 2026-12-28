package invite

import (
	"fmt"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

const (
	trickleBranchLimit = 64
	trickleBranchBytes = 128 << 10
)

// The session mutex protects each exchange's evidence and committed sets.
type trickleSessionState struct {
	desired     InfoPackageSet
	committed   trickleCommit
	serverEarly trickleBranch
}

type trickleCommit struct {
	trickleBranch
	exchangeAt, peerAt, localAt, remoteAt time.Time
}

type trickleInviteState struct {
	sent       trickleWire
	branches   map[sipforge.DialogKey]trickleBranch
	bytes      int
	overflowed bool
}

type trickleBranch struct {
	key           sipforge.DialogKey
	peer          sipforge.CapabilitySupport
	local, remote InfoPackageSet
	err           error
	final         bool
}

type trickleServerExchange struct {
	request, reply trickleWire
	relevant       bool
}

func (b trickleBranch) info(policy TrickleICEPolicy) TrickleInfo {
	return TrickleInfo{
		Policy: policy, PeerSupport: b.peer, Consistent: b.err == nil,
		LocalRecvInfo: cloneInfoPackages(b.local), PeerRecvInfo: cloneInfoPackages(b.remote),
	}
}

func (r *sessionRecord) prepareTrickleInviteLocked(message *sip.Message) error {
	if err := writeRecvInfo(message, r.trickle.desired); err != nil {
		return err
	}
	return r.advertiseTrickleInvite(message)
}

func (r *sessionRecord) captureTrickleInviteLocked(message *sip.Message) (trickleWire, error) {
	if err := r.advertiseTrickleInvite(message); err != nil {
		return trickleWire{}, err
	}
	return parseTrickleWire(message)
}

func (r *sessionRecord) advertiseTrickleInvite(message *sip.Message) error {
	if r.options.OnInfo != nil || r.options.TrickleICE != TrickleICEDisabled || r.trickle.desired.Present {
		if err := advertiseInfoMethod(message); err != nil {
			return err
		}
	}
	required := r.options.TrickleICE == TrickleICERequired
	if r.service.trickleAdvertised.Load() || required {
		if err := setTrickleOption(message, sip.HeaderSupported, true); err != nil {
			return err
		}
	}
	if required {
		return setTrickleOption(message, sip.HeaderRequire, true)
	}
	return nil
}

func (r *sessionRecord) receiveTrickleInviteLocked(state *trickleInviteState, key sipforge.DialogKey, message sipforge.MessageView, reliable, final bool, at time.Time) error {
	if message == nil {
		return nil
	}
	branch, known := state.branches[key]
	original := branch
	if branch.final {
		return nil
	}
	wire, err := parseTrickleWire(message)
	if !known && err == nil && wire.peer == sipforge.CapabilityUnknown && !wire.recv.Present &&
		!state.sent.recv.Present && r.options.TrickleICE == TrickleICEDisabled &&
		!r.service.trickleAdvertised.Load() && r.trickle.committed.key != key {
		return nil
	}
	originalBytes := branch.storageBytes()
	branch.key, branch.local, branch.final = key, state.sent.recv, final
	if wire.peer != sipforge.CapabilityUnknown {
		branch.peer = wire.peer
	}
	if err == nil {
		err = branch.applyTrickleResponse(wire.recv, state.sent.recv.Present, message.StatusCode(), reliable, final)
	}
	if branch.err == nil {
		branch.err = err
	}
	currentBytes := branch.storageBytes()
	room := trickleBranchBytes - state.bytes + originalBytes
	if !known && len(state.branches) >= trickleBranchLimit || currentBytes > room {
		state.overflowed = true
		if branch.err == nil {
			branch.err = sipforge.ErrEndpointCapacity
		}
		if known {
			branch.remote = original.remote
			state.branches[key] = branch
		}
		if final && key == r.dialog.Info().Key {
			r.commitTrickleLocked(branch, at)
		}
		return branch.err
	}
	if !known && state.overflowed && branch.err == nil {
		branch.err = sipforge.ErrEndpointCapacity
	}
	if final && key == r.dialog.Info().Key {
		r.commitTrickleLocked(branch, at)
	}
	if state.branches == nil {
		state.branches = make(map[sipforge.DialogKey]trickleBranch)
	}
	state.branches[key] = branch
	state.bytes += currentBytes - originalBytes
	return branch.err
}

func (b *trickleBranch) applyTrickleResponse(receive InfoPackageSet, announced bool, code int, reliable, final bool) error {
	eligible := code >= 180 && code < 190 || final
	switch {
	case receive.Present && (!eligible || !announced):
		return fmt.Errorf("%w: unexpected Recv-Info in INVITE response", ErrInvalidTrickleICE)
	case !receive.Present && announced && eligible && (reliable || final):
		return fmt.Errorf("%w: INVITE response omitted the Recv-Info announcement", ErrInvalidTrickleICE)
	case receive.Present && b.remote.Present && !sameRecvInfo(b.remote, receive):
		return fmt.Errorf("%w: INVITE responses disagree on Recv-Info", ErrInvalidTrickleICE)
	case receive.Present && !b.remote.Present:
		b.remote = receive
	}
	return nil
}

func (b trickleBranch) storageBytes() int {
	size := len(b.key.CallID) + len(b.key.LocalTag) + len(b.key.RemoteTag)
	for _, name := range b.remote.Packages {
		size += len(name) + 2
	}
	return size
}

func (r *sessionRecord) commitTrickleLocked(next trickleBranch, at time.Time) {
	if next.key.RemoteTag == "" || next.key != r.dialog.Info().Key || r.state == Disconnected {
		return
	}
	r.trickle.committed.apply(next, at)
	if r.trickle.serverEarly.key == next.key {
		r.trickle.serverEarly = trickleBranch{}
	}
	r.kickTrickleQueueLocked()
}

func (c *trickleCommit) apply(next trickleBranch, at time.Time) {
	if c.key != next.key {
		*c = trickleCommit{trickleBranch: trickleBranch{key: next.key, final: true}}
	}
	// An omitted set carries no evidence. An earlier write that completes
	// its callback late can still be the latest announcement in that direction.
	if at.After(c.exchangeAt) {
		c.err, c.exchangeAt = next.err, at
	}
	if next.peer != sipforge.CapabilityUnknown && at.After(c.peerAt) {
		c.peer, c.peerAt = next.peer, at
	}
	if next.err != nil {
		return
	}
	if next.local.Present && at.After(c.localAt) {
		c.local, c.localAt = next.local, at
	}
	if next.remote.Present && at.After(c.remoteAt) {
		c.remote, c.remoteAt = next.remote, at
	}
}

func (r *sessionRecord) newTrickleServerExchangeLocked(request trickleWire) trickleServerExchange {
	advertised := r.service.trickleAdvertised.Load()
	exchange := trickleServerExchange{
		request: request,
		reply:   trickleWire{supported: advertised},
		relevant: advertised || request.recv.Present || request.peer != sipforge.CapabilityUnknown ||
			r.options.TrickleICE != TrickleICEDisabled || r.trickle.committed.key.RemoteTag != "",
	}
	if request.recv.Present {
		exchange.reply.recv = r.trickle.desired
		exchange.reply.recv.Present = true
	}
	return exchange
}

func (r *sessionRecord) prepareTrickleInviteResponse(message *sip.Message, exchange trickleServerExchange) (trickleWire, error) {
	if r.options.OnInfo != nil || r.options.TrickleICE != TrickleICEDisabled || exchange.reply.recv.Present {
		if err := advertiseInfoMethod(message); err != nil {
			return trickleWire{}, err
		}
	}
	if exchange.reply.supported || r.service.trickleAdvertised.Load() {
		if err := setTrickleOption(message, sip.HeaderSupported, true); err != nil {
			return trickleWire{}, err
		}
	}
	set := InfoPackageSet{}
	code := message.StatusCode()
	if code >= 180 && code < 190 || code >= 200 && code < 300 {
		set = exchange.reply.recv
	}
	if err := writeRecvInfo(message, set); err != nil {
		return trickleWire{}, err
	}
	return parseTrickleWire(message)
}

func (r *sessionRecord) noteTrickleServerProgressLocked(key sipforge.DialogKey, exchange trickleServerExchange, wire trickleWire) {
	if !exchange.relevant || r.trickle.committed.key == key || key != r.dialog.Info().Key {
		return
	}
	early := r.trickle.serverEarly
	early.key, early.peer, early.remote = key, exchange.request.peer, exchange.request.recv
	if wire.recv.Present {
		early.local = wire.recv
	}
	r.trickle.serverEarly = early
}

func (r *sessionRecord) confirmServerTrickleWrite(key sipforge.DialogKey, exchange trickleServerExchange) func(time.Time) {
	if !exchange.relevant {
		return nil
	}
	return func(at time.Time) {
		if !r.retain() {
			return
		}
		defer r.release(false)
		defer r.flushNotifications()
		r.mu.Lock()
		r.commitTrickleLocked(trickleBranch{
			key: key, peer: exchange.request.peer, local: exchange.reply.recv,
			remote: exchange.request.recv, final: true,
		}, at)
		r.mu.Unlock()
	}
}
