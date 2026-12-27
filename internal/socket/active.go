package socket

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
)

// ActiveCallbackPolicy selects callback concurrency for an active socket.
type ActiveCallbackPolicy uint8

const (
	// InheritActiveCallbacks uses the registration's policy.
	InheritActiveCallbacks ActiveCallbackPolicy = iota
	// SerialActiveCallbacks delivers at most one callback at a time.
	SerialActiveCallbacks
	// ConcurrentActiveCallbacks allows independent callbacks to overlap.
	ConcurrentActiveCallbacks
)

// ActiveOptions configures stream sends and callback claims. Whole TCP
// writes are the default and serialize callbacks regardless of the policy.
type ActiveOptions struct {
	PartialWrites  bool
	CallbackPolicy ActiveCallbackPolicy
}

// ActiveSendCompletion receives an asynchronous send result. The submitted
// buffer and operation stay in use through the callback.
type ActiveSendCompletion func(*Active, *Operation, IOResult)

// Active exclusively uses its attached registration. Use it by pointer and
// retain its callback state and buffers through the associated completions.
type Active struct {
	reg           *Registration
	partialWrites bool
	concurrent    bool

	// Acquire this lock before the registration's service lock when an
	// admission or callback claim needs to inspect both owners.
	mu         sync.Mutex
	ready      *sync.Cond
	closing    bool
	connecting bool
	callbacks  int
	sends      int
}

// Activate attaches an idle live registration. Success transfers its use
// to the active socket. The former owner must cease raw operations and
// deadline or policy changes.
func Activate(reg *Registration, options ActiveOptions) (*Active, error) {
	if reg == nil {
		return nil, errors.New("active socket requires an I/O registration")
	}
	if options.CallbackPolicy > ConcurrentActiveCallbacks {
		return nil, errors.New("invalid active socket callback policy")
	}
	concurrent, err := reg.claimActive()
	if err != nil {
		return nil, err
	}
	switch options.CallbackPolicy {
	case SerialActiveCallbacks:
		concurrent = false
	case ConcurrentActiveCallbacks:
		concurrent = true
	}
	if !options.PartialWrites && (reg.connect || reg.tcpConnection() != nil) {
		concurrent = false
	}
	a := &Active{reg: reg, partialWrites: options.PartialWrites, concurrent: concurrent}
	a.ready = sync.NewCond(&a.mu)
	return a, nil
}

// BindActiveUDP binds and attaches a UDP socket and returns its actual bound
// address. If attachment fails it releases the resources acquired here.
func BindActiveUDP(s *IOService, network string, local netip.AddrPort, options ActiveOptions) (*Active, netip.AddrPort, error) {
	if s == nil {
		return nil, netip.AddrPort{}, errors.New("bind active UDP requires an I/O service")
	}
	if options.CallbackPolicy > ConcurrentActiveCallbacks {
		return nil, netip.AddrPort{}, errors.New("invalid active socket callback policy")
	}
	conn, err := ListenUDP(network, local)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	bound := conn.LocalAddr().(*net.UDPAddr).AddrPort()
	reg, err := s.RegisterUDP(conn)
	if err != nil {
		return nil, netip.AddrPort{}, errors.Join(err, conn.Close())
	}
	a, err := Activate(reg, options)
	if err != nil {
		return nil, netip.AddrPort{}, errors.Join(err, reg.Close())
	}
	return a, bound, nil
}

// Done closes after the registration and its admitted work have retired.
// Wait for it outside callbacks of this socket.
func (a *Active) Done() <-chan struct{} {
	return a.reg.Done()
}

// Close stops admission and interrupts work. If no callback is running at
// the close claim, it waits for previously admitted asynchronous sends.
// A callback may call Close and then return.
func (a *Active) Close() error {
	a.mu.Lock()
	a.closing = true
	waitForSends := a.callbacks == 0
	a.ready.Broadcast()
	a.mu.Unlock()

	err := a.reg.Close()
	if waitForSends {
		a.mu.Lock()
		for a.sends > 0 {
			a.ready.Wait()
		}
		a.mu.Unlock()
	}
	return err
}

// dispatch claims an application callback. A nonterminal result loses to
// retirement. A terminal result remains eligible and observes that outcome.
func (a *Active) dispatch(terminal bool, invoke func(closing bool)) bool {
	a.mu.Lock()
	for {
		closing := a.closing || a.reg.retiring()
		if closing && !terminal {
			a.mu.Unlock()
			return false
		}
		if a.concurrent || a.callbacks == 0 {
			a.callbacks++
			a.mu.Unlock()
			defer a.finishCallback()
			invoke(closing)
			return true
		}
		a.ready.Wait()
	}
}

func (a *Active) finishCallback() {
	a.mu.Lock()
	a.callbacks--
	a.ready.Broadcast()
	a.mu.Unlock()
}

func (a *Active) reserveRead(ctx context.Context, charge int) (*ioOccurrence, error) {
	return a.reserveOperation(ctx, new(Operation), ioRead, charge, false)
}

func (a *Active) reserveOperation(ctx context.Context, op *Operation, lane ioLane, charge int, trackSend bool) (*ioOccurrence, error) {
	occ, err := a.reg.prepareOccurrence(ctx, op, lane, charge)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closing {
		err = net.ErrClosed
	} else if err = a.reg.admit(occ, true); err == nil && trackSend {
		a.sends++
	}
	a.mu.Unlock()
	if err != nil {
		occ.cancel(nil)
		return nil, err
	}
	return occ, nil
}

func (a *Active) submitSend(ctx context.Context, op *Operation, mode IOMode, charge int, done ActiveSendCompletion, run func(context.Context) IOResult) (IOResult, bool, error) {
	if op == nil || run == nil || (mode != IOInline && (mode != IOAsync || done == nil)) {
		return IOResult{}, false, errors.New("invalid active send arguments")
	}
	async := mode == IOAsync
	occ, err := a.reserveOperation(ctx, op, ioWrite, charge, async)
	if err != nil {
		return IOResult{}, false, err
	}
	if !async {
		return occ.execute(run, nil), false, nil
	}
	go func() {
		defer a.finishSend()
		occ.execute(run, func(_ *Registration, _ *Operation, result IOResult) {
			a.dispatch(true, func(closing bool) {
				// Parent context cleanup may reenter Close. Keep the
				// callback claim until that cleanup returns.
				defer occ.cancel(nil)
				if closing && !errors.Is(result.Err, net.ErrClosed) {
					result.Err = errors.Join(net.ErrClosed, result.Err)
				}
				done(a, op, result)
			})
		})
	}()
	return IOResult{}, true, nil
}

func (a *Active) finishSend() {
	a.mu.Lock()
	a.sends--
	a.ready.Broadcast()
	a.mu.Unlock()
}
