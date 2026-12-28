package transport

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"unicode"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// ErrUnavailable indicates that a transport cannot perform the requested
// operation in its current state.
var ErrUnavailable = errors.New("SIP transport is unavailable")

// PublishedAddress is the SIP transport host and numeric port advertised to
// peers. It is independent of the bound socket address.
type PublishedAddress = transportpolicy.PublishedAddress

// UDPOptions configures a UDP transport. An unspecified Family uses the bound
// address family. Empty publication fields default to the numeric bind host and
// actual port. ReadOperations defaults to one. MaxDatagramBytes limits ingress
// and defaults to the largest conventional UDP payload.
type UDPOptions struct {
	Published        PublishedAddress
	ReadOperations   int
	Family           AddressFamily
	MaxDatagramBytes int
}

// Normalize validates the options and fills in the default reader count and
// datagram limit. It does not open a socket.
func (options UDPOptions) Normalize() (UDPOptions, error) {
	if options.Family > AddressFamilyIPv6 {
		return UDPOptions{}, errors.New("invalid UDP address family")
	}
	if options.ReadOperations < 0 {
		return UDPOptions{}, errors.New("negative UDP receive operation count")
	}
	if options.ReadOperations == 0 {
		options.ReadOperations = 1
	}
	if options.MaxDatagramBytes < 0 || options.MaxDatagramBytes > socket.MaxDatagramPayload {
		return UDPOptions{}, errors.New("UDP datagram byte limit out of range")
	}
	if options.MaxDatagramBytes == 0 {
		options.MaxDatagramBytes = socket.MaxDatagramPayload
	}
	if options.Published.Host != "" && !ValidPublishedHost(options.Published.Host) {
		return UDPOptions{}, errors.New("invalid published UDP host")
	}
	return options, nil
}

// ValidPublishedHost reports whether host can appear in the SIP publication.
func ValidPublishedHost(host string) bool {
	if strings.IndexFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			b := label[i]
			if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '-' {
				return false
			}
		}
	}
	return true
}

// UDPAddressFamily derives the effective IPv4 or IPv6 family for addr and
// verifies it against the requested family, if specified.
func UDPAddressFamily(addr netip.Addr, wanted AddressFamily) (AddressFamily, error) {
	if !addr.IsValid() {
		return AddressFamilyAny, errors.New("invalid UDP IP address")
	}
	family := AddressFamilyIPv6
	if addr.Is4() || addr.Is4In6() {
		family = AddressFamilyIPv4
	}
	if wanted != AddressFamilyAny && wanted != family {
		return AddressFamilyAny, errors.New("UDP address does not match the transport family")
	}
	return family, nil
}

// ListenUDPSocket opens an unconnected UDP socket. The caller owns the
// returned socket and must close it unless ownership is transferred.
func ListenUDPSocket(local netip.AddrPort, family AddressFamily) (*net.UDPConn, error) {
	family, err := UDPAddressFamily(local.Addr(), family)
	if err != nil {
		return nil, err
	}
	network := "udp4"
	if family == AddressFamilyIPv6 {
		network = "udp6"
	}
	return socket.ListenUDP(network, local)
}

// BoundUDPSocket reports the bound address and effective family of an
// unconnected socket. Keep conn live and stable during the inspection.
func BoundUDPSocket(conn *net.UDPConn, wanted AddressFamily) (netip.AddrPort, AddressFamily, error) {
	if conn == nil || conn.RemoteAddr() != nil {
		return netip.AddrPort{}, AddressFamilyAny, errors.New("UDP attachment requires an unconnected socket")
	}
	address, _ := conn.LocalAddr().(*net.UDPAddr)
	if address == nil {
		return netip.AddrPort{}, AddressFamilyAny, errors.New("UDP attachment requires a bound socket")
	}
	local := address.AddrPort()
	if local.Port() == 0 {
		return netip.AddrPort{}, AddressFamilyAny, errors.New("UDP attachment requires a bound port")
	}
	family, err := UDPAddressFamily(local.Addr(), wanted)
	return local, family, err
}

// UDPPauseMode controls ownership of the socket after pausing UDP.
type UDPPauseMode uint8

const (
	// UDPPauseRetainSocket leaves the bound socket available to WithPausedUDP.
	UDPPauseRetainSocket UDPPauseMode = iota + 1
	// UDPPauseCloseSocket closes the socket and clears the local address.
	UDPPauseCloseSocket
)

// UDPRestartOptions chooses the next socket and its SIP publication.
// Leave both Local and Socket zero to reuse the retained socket. Set only
// Local to bind a new socket, or only Socket to give a bound unconnected
// socket to the transport on success. Keep a supplied socket stable until
// restart returns. To reuse a retained socket, leave Socket nil. A nil
// Published preserves publication on reuse, or uses the actual local address
// and port for a replacement.
type UDPRestartOptions struct {
	Local     netip.AddrPort
	Socket    *net.UDPConn
	Published *PublishedAddress
}

// UDPRestartPlan holds a checked, detached snapshot of a restart request.
type UDPRestartPlan struct {
	local        netip.AddrPort
	socket       *net.UDPConn
	published    PublishedAddress
	hasPublished bool
}

// PlanUDPRestart validates and snapshots the request without opening or
// taking ownership of any socket.
func PlanUDPRestart(options UDPRestartOptions) (UDPRestartPlan, error) {
	if options.Local != (netip.AddrPort{}) && options.Socket != nil {
		return UDPRestartPlan{}, errors.New("UDP restart accepts a bind address or a socket")
	}
	plan := UDPRestartPlan{local: options.Local, socket: options.Socket}
	if options.Published != nil {
		plan.published = *options.Published
		plan.hasPublished = true
		if plan.published.Host != "" && !ValidPublishedHost(plan.published.Host) {
			return UDPRestartPlan{}, errors.New("invalid published UDP host")
		}
	}
	return plan, nil
}

// PreparedUDPRestart carries the socket and addresses ready for registration.
// A newly opened socket belongs to the preparation caller. A retained or
// supplied socket keeps its previous owner until successful registration.
type PreparedUDPRestart struct {
	Socket    *net.UDPConn
	Local     netip.AddrPort
	Published PublishedAddress
	reuse     bool
	opened    *net.UDPConn
}

// Prepare chooses and validates the retained, newly bound or supplied socket.
// On failure it closes only sockets it opened. The caller must keep retained
// and supplied sockets stable until preparation and registration finish.
func (plan UDPRestartPlan) Prepare(family AddressFamily, retained *net.UDPConn, previous PublishedAddress) (PreparedUDPRestart, error) {
	conn := plan.socket
	opened := plan.local != (netip.AddrPort{})
	if opened {
		var err error
		conn, err = ListenUDPSocket(plan.local, family)
		if err != nil {
			return PreparedUDPRestart{}, err
		}
	} else if conn != nil && conn == retained {
		return PreparedUDPRestart{}, errors.New("UDP restart socket already belongs to this transport")
	}

	reuse := conn == nil
	if reuse {
		conn = retained
		if conn == nil {
			return PreparedUDPRestart{}, ErrUnavailable
		}
	}
	local, _, err := BoundUDPSocket(conn, family)
	if err != nil {
		if opened {
			err = errors.Join(err, conn.Close())
		}
		return PreparedUDPRestart{}, err
	}

	published := plan.published.WithBoundDefaults(local)
	if reuse && !plan.hasPublished {
		published = previous
	}
	prepared := PreparedUDPRestart{Socket: conn, Local: local, Published: published, reuse: reuse}
	if opened {
		prepared.opened = conn
	}
	return prepared, nil
}

// ReusesSocket reports whether this preparation retained the original socket.
func (prepared PreparedUDPRestart) ReusesSocket() bool { return prepared.reuse }

// Abort abandons this preparation and closes a socket it opened. It returns
// cause and any close error. Call it only once and before ownership transfer.
func (prepared PreparedUDPRestart) Abort(cause error) error {
	if prepared.opened != nil {
		return errors.Join(cause, prepared.opened.Close())
	}
	return cause
}
