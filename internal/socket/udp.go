package socket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
)

// DatagramBufferSize is the writable storage required to read one datagram.
const DatagramBufferSize = 1 << 16

// MaxDatagramPayload is the largest conventional UDP payload, given the
// 16-bit UDP length field and the eight-byte UDP header. IP may limit it further.
const MaxDatagramPayload = (1 << 16) - 1 - 8

var errInvalidUDPDatagram = errors.New("invalid received UDP datagram")

type udpQuiesceState uint8

const (
	udpRunning udpQuiesceState = iota
	udpQuiescing
	udpQuiesced
)

// Datagram records the admitted prefix count, full wire payload size and peer
// of one consumed UDP datagram. A zero-byte packet still has a valid peer.
type Datagram struct {
	Count int
	Size  int
	Peer  netip.AddrPort
}

// Truncated reports that only a prefix of the consumed packet was admitted.
func (d Datagram) Truncated() bool { return d.Count < d.Size }

// ListenUDP binds a UDP socket whose ownership passes to the caller. Port zero
// selects an available local port, and an unspecified address requests a
// wildcard bind. The udp4 network accepts IPv4 and IPv4-mapped addresses,
// udp6 requires native IPv6, and udp uses the standard library's family selection.
func ListenUDP(network string, local netip.AddrPort) (*net.UDPConn, error) {
	if err := validateUDPEndpoint(network, local); err != nil {
		return nil, err
	}
	return net.ListenUDP(network, net.UDPAddrFromAddrPort(local))
}

func validateUDPEndpoint(network string, endpoint netip.AddrPort) error {
	switch network {
	case "udp", "udp4", "udp6":
	default:
		return net.UnknownNetworkError(network)
	}
	if !endpoint.IsValid() {
		return &net.AddrError{Err: "invalid UDP address", Addr: endpoint.String()}
	}
	addr := endpoint.Addr()
	ipv4 := addr.Is4() || addr.Is4In6()
	if (network == "udp4" && !ipv4) || (network == "udp6" && ipv4) {
		return &net.AddrError{Err: "UDP address does not match the requested family", Addr: endpoint.String()}
	}
	return nil
}

// WriteDatagram submits one datagram and returns the payload byte count accepted
// locally. It uses the socket's write deadline and accepts empty payloads.
func WriteDatagram(conn *net.UDPConn, payload []byte, peer netip.AddrPort) (int, error) {
	if conn == nil {
		return 0, errors.New("missing UDP socket")
	}
	if err := validateDatagramPayload(payload); err != nil {
		return 0, err
	}
	if err := validateDatagramPeer(peer); err != nil {
		return 0, err
	}
	return conn.WriteToUDPAddrPort(payload, peer)
}

func validateDatagramPayload(payload []byte) error {
	if len(payload) > MaxDatagramPayload {
		return fmt.Errorf("UDP payload length %d exceeds %d bytes", len(payload), MaxDatagramPayload)
	}
	return nil
}

func validateDatagramPeer(peer netip.AddrPort) error {
	if !peer.IsValid() {
		return &net.AddrError{Err: "invalid UDP peer address", Addr: peer.String()}
	}
	return nil
}

// ReadDatagram reads into caller-owned storage of at least DatagramBufferSize
// bytes using the socket's read deadline. A limit from zero to
// MaxDatagramPayload selects the admitted prefix. On success, use only
// storage[:Count]. The call may change any byte in storage[:DatagramBufferSize]
// and leaves subsequent bytes untouched. Concurrent readers each require
// separate storage.
func ReadDatagram(conn *net.UDPConn, storage []byte, limit int) (Datagram, error) {
	if conn == nil {
		return Datagram{}, errors.New("missing UDP socket")
	}
	if err := validateDatagramStorage(storage, limit); err != nil {
		return Datagram{}, err
	}
	n, peer, err := conn.ReadFromUDPAddrPort(storage[:DatagramBufferSize:DatagramBufferSize])
	if err != nil {
		return Datagram{}, err
	}
	if n > MaxDatagramPayload {
		return Datagram{}, fmt.Errorf("%w: payload exceeds conventional datagram size", errInvalidUDPDatagram)
	}
	if !peer.IsValid() {
		return Datagram{}, fmt.Errorf("%w: missing valid peer address", errInvalidUDPDatagram)
	}
	return Datagram{Count: min(n, limit), Size: n, Peer: peer}, nil
}

// UDPReadCallback receives one datagram and its receive time. Return true to
// reuse the backing slab or false to detach it and continue with a new one.
// Only the admitted Count bytes contain the result.
type UDPReadCallback func(storage []byte, packet Datagram, receivedAt time.Time) (reuse bool)

// RegisterUDPReaders atomically attaches a validated bound UDP socket and
// reserves count independently charged read workers. It takes ownership only
// on success. Each worker calls factory once for its private callback state.
// The registration owns the socket deadlines and Close interrupts all readers.
func (s *IOService) RegisterUDPReaders(conn *net.UDPConn, count, limit int, factory func(int) UDPReadCallback) (*Registration, error) {
	if conn == nil || count <= 0 || limit < 0 || limit > MaxDatagramPayload || factory == nil {
		return nil, errors.New("invalid UDP reader group")
	}
	r := &Registration{udp: conn, udpReaders: true}
	s.mu.Lock()
	if err := s.checkRegistrationLocked(r); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if count > s.limits.Operations-s.operations || count > (s.limits.Bytes-s.bytes)/DatagramBufferSize {
		s.mu.Unlock()
		return nil, ErrIOCapacity
	}
	// Clearing the previous owner's poll deadlines also rejects a closed socket.
	// Apply it only when every other admission check has passed.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.publishRegistrationLocked(r)
	r.operations = count
	s.operations += count
	s.bytes += count * DatagramBufferSize
	s.mu.Unlock()

	// A socket failure can wake every registered reader. One diagnostic
	// belongs to the failing registration, with no error text or peer data.
	var reportFailure func()
	if logger := s.limits.Logger; logger.Permits(logging.Error) {
		var reported atomic.Bool
		reportFailure = func() {
			if reported.CompareAndSwap(false, true) && logger.Enabled(logging.Error) {
				logger.LogUntraced(logging.Error, "transport", "receive", "UDP reception failed",
					logging.String("transport", "UDP"), logging.ErrorCategory("error", "udp_receive"))
			}
		}
	}
	for i := range count {
		go r.runUDPReader(i, limit, factory, reportFailure)
	}
	return r, nil
}

// QuiesceUDP stops new operations and waits for the UDP reader group and
// existing writes to retire. Success retains the socket and registration.
// Call outside this registration's callbacks and without locks they need.
func (r *Registration) QuiesceUDP() error {
	if r == nil || !r.udpReaders {
		return errors.New("UDP quiescence requires a reader registration")
	}
	s := r.service
	s.mu.Lock()
	if s.closing || r.closing {
		s.mu.Unlock()
		return net.ErrClosed
	}
	switch r.udpQuiesce {
	case udpQuiesced:
		s.mu.Unlock()
		return nil
	case udpQuiescing:
		s.mu.Unlock()
		return errors.New("UDP registration is already quiescing")
	}
	r.udpQuiesce = udpQuiescing
	r.stopPreparedWritesLocked()
	var write ioCancellation
	if occ := r.lanes[ioWrite]; occ != nil && occ.cancellationLocked() == nil {
		occ.cancelReason = context.Canceled
		write = ioCancellation{cancel: occ.cancel, cause: occ.cancelReason}
	}
	s.mu.Unlock()

	readErr := r.udp.SetReadDeadline(time.Now())
	write.wake()
	if readErr != nil {
		// Without a working deadline, closing the owned socket ensures blocked
		// readers still retire. A failed quiesce cannot transfer the socket.
		_ = r.Close()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for r.operations != 0 {
		r.ready.Wait()
	}
	if readErr != nil {
		return readErr
	}
	if s.closing || r.closing {
		return net.ErrClosed
	}
	r.udpQuiesce = udpQuiesced
	return nil
}

// DetachQuiescedUDP clears both deadlines and transfers the open socket from a
// successfully quiesced registration to the caller. Success retires the old
// registration synchronously. A failure leaves ownership with the service.
func (r *Registration) DetachQuiescedUDP() (*net.UDPConn, error) {
	if r == nil || !r.udpReaders {
		return nil, errors.New("UDP detachment requires a reader registration")
	}
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || r.closing {
		return nil, net.ErrClosed
	}
	if r.udpQuiesce != udpQuiesced || r.operations != 0 {
		return nil, errors.New("UDP detachment requires a quiesced registration")
	}
	if err := r.udp.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	r.closing = true
	r.socketReleased = true
	close(r.closeComplete)
	r.finishRetirementLocked()
	return r.udp, nil
}

func (r *Registration) runUDPReader(slot, limit int, factory func(int) UDPReadCallback, reportFailure func()) {
	defer r.releaseUDPReader()
	if r.retiring() {
		return
	}
	receive := factory(slot)
	if receive == nil {
		if !r.retiring() {
			_ = r.Close()
		}
		return
	}
	var storage []byte
	for !r.retiring() {
		if storage == nil {
			storage = make([]byte, DatagramBufferSize)
		}
		packet, err := ReadDatagram(r.udp, storage, limit)
		if errors.Is(err, errInvalidUDPDatagram) {
			continue
		}
		if err != nil {
			if !r.retiring() {
				_ = r.Close()
				if reportFailure != nil {
					reportFailure()
				}
			}
			return
		}
		receivedAt := time.Now()
		if r.retiring() {
			return
		}
		if !receive(storage, packet, receivedAt) {
			storage = nil
		}
	}
}

func (r *Registration) releaseUDPReader() {
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	r.operations--
	s.operations--
	s.bytes -= DatagramBufferSize
	r.finishRetirementLocked()
}

func validateDatagramStorage(storage []byte, limit int) error {
	if len(storage) < DatagramBufferSize {
		return fmt.Errorf("UDP receive storage has %d bytes, need %d", len(storage), DatagramBufferSize)
	}
	if limit < 0 || limit > MaxDatagramPayload {
		return fmt.Errorf("UDP receive limit %d is outside [0, %d]", limit, MaxDatagramPayload)
	}
	return nil
}
