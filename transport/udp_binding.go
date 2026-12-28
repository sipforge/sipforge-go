package transport

import (
	"errors"
	"net"

	"github.com/sipforge/sipforge-go/internal/socket"
)

// UDPPhase describes a UDP socket transition. A zero phase is active.
type UDPPhase uint8

const (
	UDPActive     UDPPhase = iota // The installed socket can admit SIP I/O.
	UDPPausing                    // The owner is draining or closing the registration.
	UDPPaused                     // SIP I/O is paused, with or without a retained socket.
	UDPRestarting                 // The owner is preparing or restoring a registration.
)

// UDPBinding owns the current registration, its physical socket generation
// and any detached paused socket. The owner serializes its operations under
// the endpoint lock. The zero value contains no socket.
type UDPBinding struct {
	registration *socket.Registration
	generation   uint64
	phase        UDPPhase
	paused       *net.UDPConn
	borrowed     bool
	pausedClose  <-chan struct{}
}

// Active reports whether the binding currently accepts SIP I/O.
func (u *UDPBinding) Active() bool { return u.phase == UDPActive && u.registration != nil }

// Registration returns the current registration, including during pause.
func (u *UDPBinding) Registration() *socket.Registration { return u.registration }

// Generation identifies the physical socket across retained restarts.
func (u *UDPBinding) Generation() uint64 { return u.generation }

// Matches reports whether a socket generation selects this binding. A zero
// generation selects the current socket without a pin.
func (u *UDPBinding) Matches(generation uint64) bool {
	return generation == 0 || generation == u.generation
}

// Phase returns the current transition phase.
func (u *UDPBinding) Phase() UDPPhase { return u.phase }

// StartTransition publishes a pause or restart after the owner has acquired
// the corresponding work hold and checked the previous phase.
func (u *UDPBinding) StartTransition(to UDPPhase) { u.phase = to }

// Install publishes a registered socket after admission has succeeded. It
// advances the generation on the first install or a replacement.
func (u *UDPBinding) Install(registration *socket.Registration, reuse bool) {
	if !reuse {
		u.generation++
	}
	u.registration = registration
	u.paused = nil
	u.phase = UDPActive
}

// RetainPausedSocket detaches the quiesced registration's socket and records
// it as paused. A failure leaves the registration intact for retirement.
func (u *UDPBinding) RetainPausedSocket() error {
	paused, err := u.registration.DetachQuiescedUDP()
	if err != nil {
		return err
	}
	u.registration = nil
	u.paused = paused
	u.phase = UDPPaused
	return nil
}

// PauseClosed records the completion of a pause that closed the socket.
func (u *UDPBinding) PauseClosed() {
	u.registration = nil
	u.phase = UDPPaused
}

// RestartFailed restores the paused phase after rejected restart admission.
func (u *UDPBinding) RestartFailed() { u.phase = UDPPaused }

// PausedSocket returns the detached socket for restart preparation.
func (u *UDPBinding) PausedSocket() *net.UDPConn { return u.paused }

// Borrowable reports whether direct paused socket use can be admitted.
func (u *UDPBinding) Borrowable() bool {
	return u.phase == UDPPaused && u.paused != nil && !u.borrowed
}

// BeginBorrow marks an admitted socket borrow. The owner must first acquire
// a work hold while the socket is borrowable.
func (u *UDPBinding) BeginBorrow() *net.UDPConn {
	u.borrowed = true
	return u.paused
}

// EndBorrow releases the direct socket borrow.
func (u *UDPBinding) EndBorrow() { u.borrowed = false }

// Borrowed reports whether the owner must wait before restarting.
func (u *UDPBinding) Borrowed() bool { return u.borrowed }

// CloseUDPRegistration drains a registration being closed for a UDP pause.
// Call it outside the endpoint lock.
func CloseUDPRegistration(registration *socket.Registration) error {
	err := registration.Close()
	<-registration.Done()
	return err
}

// UDPPausedRetirement owns one paused socket claimed by endpoint shutdown.
type UDPPausedRetirement struct {
	socket *net.UDPConn
	done   chan struct{}
}

// Socket returns the socket scheduled for closing without transferring ownership.
func (r UDPPausedRetirement) Socket() *net.UDPConn { return r.socket }

// ClaimPausedRetirement detaches a socket for endpoint shutdown. Its
// physical close must complete before concurrent final destruction.
func (u *UDPBinding) ClaimPausedRetirement() (UDPPausedRetirement, bool) {
	if u.paused == nil {
		return UDPPausedRetirement{}, false
	}
	retirement := UDPPausedRetirement{socket: u.paused, done: make(chan struct{})}
	u.paused, u.pausedClose = nil, retirement.done
	return retirement, true
}

// ClosePausedUDP closes the sockets claimed for shutdown in the given order.
// Call it outside the endpoint lock, exactly once per claimed retirement.
func ClosePausedUDP(retirements []UDPPausedRetirement) error {
	var failures []error
	for _, retirement := range retirements {
		if err := retirement.socket.Close(); err != nil {
			failures = append(failures, err)
		}
		close(retirement.done)
	}
	return errors.Join(failures...)
}

// UDPRetirement owns the sockets detached by the final transport release.
type UDPRetirement struct {
	registration *socket.Registration
	paused       *net.UDPConn
	pausedClose  <-chan struct{}
}

// Retire detaches the binding's sockets and any endpoint-owned close signal.
func (u *UDPBinding) Retire() UDPRetirement {
	retirement := UDPRetirement{registration: u.registration, paused: u.paused, pausedClose: u.pausedClose}
	u.registration, u.paused, u.pausedClose = nil, nil, nil
	return retirement
}

// Close retires the detached sockets and waits for an endpoint-owned paused
// close before allowing destruction. Call it outside the endpoint lock.
func (r UDPRetirement) Close() {
	if r.registration != nil {
		_ = r.registration.Close()
	}
	if r.paused != nil {
		_ = r.paused.Close()
	}
	if r.pausedClose != nil {
		<-r.pausedClose
	}
}
