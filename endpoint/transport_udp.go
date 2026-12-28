package endpoint

import (
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/sipforge/sipforge-go/internal/logging"
	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transport"
)

// PublishedAddress is the SIP transport host and numeric port advertised to peers.
type PublishedAddress = transport.PublishedAddress

// UDPOptions configures a UDP transport.
type UDPOptions = transport.UDPOptions

// StartUDP binds a UDP socket and returns its endpoint-owned transport borrow.
// Port zero selects an available local port. An invalid local value is rejected.
func (e *Endpoint) StartUDP(local netip.AddrPort, options UDPOptions) (*Transport, error) {
	const op = "start UDP transport"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	options, err := options.Normalize()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	family, err := transport.UDPAddressFamily(local.Addr(), options.Family)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	conn, err := transport.ListenUDPSocket(local, family)
	if err != nil {
		e.logUntracedDiagnosticError(LogError, "transport", "start", "transport start failed", err)
		return nil, endpointError(op, "", err)
	}
	transport, err := e.attachUDP(conn, options)
	if err != nil {
		e.logUntracedDiagnosticError(LogWarn, "transport", "start", "transport registration refused", err)
		return nil, endpointError(op, "", errors.Join(err, conn.Close()))
	}
	e.logTransportLifecycle(LogInfo, transport.Info().Type, "start", "transport started")
	return transport, nil
}

// AttachUDP takes ownership of a bound unconnected UDP socket on success and
// returns its endpoint-owned transport borrow. Keep conn stable until the call
// returns. A failure leaves its socket and deadlines with the caller.
func (e *Endpoint) AttachUDP(conn *net.UDPConn, options UDPOptions) (*Transport, error) {
	const op = "attach UDP transport"
	if err := e.prepareMessage(); err != nil {
		return nil, endpointError(op, "", err)
	}
	options, err := options.Normalize()
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	transport, err := e.attachUDP(conn, options)
	if err == nil {
		e.logTransportLifecycle(LogInfo, transport.Info().Type, "attach", "transport attached")
	} else {
		e.logUntracedDiagnosticError(LogWarn, "transport", "attach", "transport attachment refused", err)
	}
	return transport, endpointError(op, "", err)
}

func validUDPPublishedHost(host string) bool { return transport.ValidPublishedHost(host) }

func (e *Endpoint) attachUDP(conn *net.UDPConn, options UDPOptions) (*Transport, error) {
	local, family, err := transport.BoundUDPSocket(conn, options.Family)
	if err != nil {
		return nil, err
	}
	transportType := TransportUDP
	if family == AddressFamilyIPv6 {
		transportType = TransportUDP6
	}
	state := &transportState{
		endpoint: e, info: transportType.Info(), local: local,
		published: udpPublication(options.Published, local), udpOptions: options,
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkTransportCapacityLocked(); err != nil {
		return nil, err
	}
	reg, err := state.registerUDPReadersLocked(conn)
	if err != nil {
		return nil, err
	}
	state.datagram.Install(reg, false)
	// Readers claim under e.mu, after we publish the transport and its socket.
	return e.publishTransportLocked(state), nil
}

func udpPublication(published PublishedAddress, local netip.AddrPort) PublishedAddress {
	return published.WithBoundDefaults(local)
}

func (state *transportState) registerUDPReadersLocked(conn *net.UDPConn) (*socket.Registration, error) {
	e := state.endpoint
	parser, options := e.parser, state.udpOptions
	reg, err := e.io.RegisterUDPReaders(conn, options.ReadOperations, options.MaxDatagramBytes, func(int) socket.UDPReadCallback {
		scratch := new(sip.Scratch)
		return func(slab []byte, packet socket.Datagram, receivedAt time.Time) bool {
			reuse := state.receiveUDP(parser, slab, scratch, packet, receivedAt)
			if !reuse {
				scratch = new(sip.Scratch)
			}
			return reuse
		}
	})
	if errors.Is(err, socket.ErrIOCapacity) {
		err = &logging.OwnedError{Primary: ErrEndpointCapacity, Secondary: err}
	}
	return reg, err
}

// LocalAddr returns a snapshot of the actual network bind. An outbound
// stream pending establishment or a UDP pause with socket closure has an
// invalid address. Local transports and invalid handles have an invalid address.
func (t *Transport) LocalAddr() netip.AddrPort {
	if t == nil || t.state == nil {
		return netip.AddrPort{}
	}
	e := t.state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	return t.state.local
}

// PublishedAddr returns a snapshot of the advertised network host and port.
// Publication stays available while a UDP transport is paused. Local
// transports and invalid handles have an empty publication.
func (t *Transport) PublishedAddr() PublishedAddress {
	if t == nil || t.state == nil {
		return PublishedAddress{}
	}
	e := t.state.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	return t.state.published
}

func (state *transportState) receiveUDP(parser *sip.Parser, slab []byte, scratch *sip.Scratch, packet socket.Datagram, receivedAt time.Time) bool {
	e := state.endpoint
	if packet.Truncated() || packet.Count <= 0 || packet.Count > len(slab) {
		if e.logger.Enabled(LogDebug) {
			e.logger.LogUntraced(LogDebug, "sip", "frame", "SIP datagram rejected",
				LogBool("truncated", packet.Truncated()), LogInt64("bytes", int64(packet.Size)))
		}
		return true
	}
	if _, err := transport.UDPAddressFamily(packet.Peer.Addr(), state.info.Family); err != nil {
		if e.logger.Enabled(LogDebug) {
			e.logger.LogUntraced(LogDebug, "transport", "receive", "transport datagram rejected",
				LogString("transport", state.info.Protocol), LogErrorCategory("error", "address_family"))
		}
		return true
	}
	frame, err := sip.DatagramMessageLength(slab[:packet.Count:packet.Count], sip.Limits{})
	if err != nil {
		state.endpoint.logUntracedDiagnosticError(LogDebug, "sip", "frame", "SIP frame rejected", err)
		return true
	}
	e.mu.Lock()
	if e.closing || state.retired || !state.datagram.Active() ||
		(!state.registration.Valid() && state.externalHolds == 0) {
		e.mu.Unlock()
		return true
	}
	ref, ok := state.resource.Retain("receive")
	binding := state.datagram.Generation()
	e.mu.Unlock()
	if !ok {
		return true
	}
	defer ref.Release()
	metadata := receiveMetadata{peer: packet.Peer, udpBinding: binding, datagramSize: packet.Size, receivedAt: receivedAt}
	return e.receiveFrame(parser, slab[:frame:frame], scratch, state.borrowed, metadata, cap(slab), nil)
}
