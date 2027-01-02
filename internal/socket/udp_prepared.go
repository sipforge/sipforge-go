package socket

import (
	"context"
	"net"
)

type preparedUDPWaiter struct {
	occ   *ioOccurrence
	ready chan struct{}
}

// reservePreparedUDP charges a prepared write before any wait. The queue is
// ordered by admission and each waiter is covered by the existing I/O limits.
func (r *Registration) reservePreparedUDP(ctx context.Context, charge int) (*ioOccurrence, error) {
	occ, err := r.prepareOccurrence(ctx, new(Operation), ioWrite, charge)
	if err != nil {
		return nil, err
	}
	occ.preparedUDP = true
	s := r.service
	s.mu.Lock()
	if err := r.checkAdmissionLocked(occ, false); err != nil {
		s.mu.Unlock()
		occ.cancel(nil)
		return nil, err
	}
	if err := r.chargeOccurrenceLocked(occ); err != nil {
		s.mu.Unlock()
		occ.cancel(nil)
		return nil, err
	}
	if r.lanes[ioWrite] == nil {
		r.lanes[ioWrite] = occ
		s.mu.Unlock()
		return occ, nil
	}
	waiter := &preparedUDPWaiter{occ: occ, ready: make(chan struct{})}
	element := r.preparedWrites.PushBack(waiter)
	s.mu.Unlock()

	select {
	case <-waiter.ready:
	case <-occ.ctx.Done():
	}

	s.mu.Lock()
	// Either the lane was handed directly to this occurrence, retirement
	// removed it, or cancellation woke it while it was still in the queue.
	r.preparedWrites.Remove(element)
	err = occ.preparedWriteErrorLocked()
	s.mu.Unlock()
	if err != nil {
		occ.cancel(nil)
		occ.release()
		return nil, err
	}
	return occ, nil
}

func (occ *ioOccurrence) preparedWriteError() error {
	s := occ.reg.service
	s.mu.Lock()
	defer s.mu.Unlock()
	return occ.preparedWriteErrorLocked()
}

func (occ *ioOccurrence) preparedWriteErrorLocked() error {
	if cause := occ.cancellationLocked(); cause != nil {
		return cause
	}
	if occ.reg.udpQuiesce != udpRunning {
		return net.ErrClosed
	}
	return nil
}

// releaseLaneLocked hands the write lane to the oldest admitted prepared
// write without a gap in ownership. The preceding operation has finished
// its syscall and deadline cleanup before handing it off. A canceled or
// retired recipient releases the lane without committing.
func (r *Registration) releaseLaneLocked(lane ioLane) {
	r.lanes[lane] = nil
	if lane != ioWrite || r.service.closing || r.closing || r.udpQuiesce != udpRunning {
		return
	}
	if element := r.preparedWrites.Front(); element != nil {
		waiter := r.preparedWrites.Remove(element).(*preparedUDPWaiter)
		r.lanes[ioWrite] = waiter.occ
		close(waiter.ready)
	}
}

// stopPreparedWritesLocked wakes every queued caller on quiesce or retirement.
// Each caller still owns its operation charge until it leaves the wait.
func (r *Registration) stopPreparedWritesLocked() {
	for element := r.preparedWrites.Front(); element != nil; element = r.preparedWrites.Front() {
		waiter := r.preparedWrites.Remove(element).(*preparedUDPWaiter)
		close(waiter.ready)
	}
}
